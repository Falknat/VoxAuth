// Package engine — ядро dbVox: журнал пакетов в одном файле и индекс ключей в памяти.
// Для больших упорядоченных наборов (история метрик, аудит) — второй движок, пакет lsm.
//
// Изменение — кадр, дописанный в конец файла базы; старое не перезаписывается, поэтому сбой
// питания портит только хвост.
//
// Ключевые решения:
//   - Кадр = пакет. Всё, что записано в одном Tx, — один кадр с одной CRC32C: после сбоя
//     пакет применён целиком или отброшен. Отдельного маркера «пакет завершён» нет.
//   - Индекс «коллекция → ключ → смещение значения» — в памяти, значение читается с диска
//     по запросу; кэш значений — кэш ОС.
//   - Значения — байты; Table и Value пишут JSON (или Codec): базу можно выгрузить и
//     прочитать глазами (выгрузка — dump.go).
//   - fsync на каждый пакет. Коллекции, отмеченные Lazy (сессии, «последний раз в сети»),
//     пишутся без него и сбрасываются раз в Options.LazySync.
//   - Запись не мешает чтению: fsync идёт под блокировкой писателей, индекс обновляется
//     после подтверждения диском (commit).
//   - Уплотнение: живые записи — в <файл>.compact, fsync, переименование поверх. Запись на
//     это время ждёт, чтение — только миг подмены файла.
//   - Файл захвачен блокировкой (flock на Unix, LockFileEx за концом файла на Windows):
//     второй процесс получит ErrLocked, а не испортит данные. Только чтение (ReadOnly)
//     блокировки не требует: файл только дописывается, недописанный хвост отбрасывается по CRC.
//   - Свойства таблиц (schema.go) — Serial, Unique, индексы, Lazy, секреты — объявляет код;
//     в файл пишется только то, что из записей не восстановить: последний выданный номер
//     коллекции (в том же кадре, что и запись с ним), кодеки и версия схемы.
//   - Без внешних зависимостей: только стандартная библиотека Go.
//
// Пакеты — в пределах одной базы. Вторичные индексы (index.go) — производные, в памяти, в файл
// не пишутся.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dbvox/internal/storage"
)

// Options — настройки базы; нулевые поля — значения по умолчанию.
type Options struct {
	// ReadOnly — снимок базы на момент открытия, без блокировки: работает при открытой другим
	// процессом базе (выгрузка, проверка). Писать нельзя — ErrReadOnly. Нет файла — ошибка ФС.
	ReadOnly bool
	// LazySync — как часто сбрасываются на диск пакеты Lazy-коллекций; 0 — 500 мс.
	LazySync time.Duration
	// CompactMin — мусор меньше этого не уплотняется; 0 — 1 МБ.
	CompactMin int64
	// Logger — журнал сбоев и восстановлений; nil — slog.Default().
	Logger *slog.Logger
	// OnLocked — ошибка Open, когда файл занят другим процессом; nil — ErrLocked.
	OnLocked func(path string) error
}

func (o Options) withDefaults() Options {
	if o.LazySync <= 0 {
		o.LazySync = 500 * time.Millisecond
	}
	if o.CompactMin <= 0 {
		o.CompactMin = 1 << 20
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

const (
	// compactFrame — сколько байт операций в кадре при уплотнении.
	compactFrame = 1 << 20
	maxName      = storage.MaxName
)

var (
	ErrNotFound = errors.New("dbvox: запись не найдена")
	ErrReadOnly = errors.New("dbvox: база открыта только для чтения")
	ErrLocked   = storage.ErrLocked
	ErrClosed   = storage.ErrClosed
	ErrFormat   = storage.ErrFormat
	ErrTooLarge = storage.ErrTooLarge
	ErrName     = storage.ErrName
)

// entry — где лежит значение записи. size — вся операция в файле: из суммы size живых
// записей считается мусор для уплотнения.
type entry struct {
	off  int64
	n    uint32
	size uint32
	rev  uint64
}

// collIndex — записи коллекции. keys — ключи по возрастанию для чтения по порядку и
// постранично (курсор — бинарный поиск, а не сортировка на каждый запрос). Строятся при
// первом упорядоченном чтении и дальше поддерживаются при записи; nil — ещё не нужны: при
// открытии базы сортировать всё незачем.
type collIndex struct {
	m     map[string]entry
	bytes int64 // сумма size записей — для Stats без обхода
	// keysMu — только для ленивого построения keys под RLock базы (читателей может быть
	// несколько); запись в базу держит Lock и правит keys без него.
	keysMu sync.Mutex
	keys   []string
	cmp    func(a, b string) int // порядок ключей (key.go); nil — строковый
}

func (c *collIndex) compare() func(a, b string) int {
	if c == nil || c.cmp == nil {
		return strings.Compare
	}
	return c.cmp
}

// setCmp — сменить порядок ключей. Вызывающий держит d.mu на запись.
func (c *collIndex) setCmp(cmp func(a, b string) int) {
	c.cmp, c.keys = cmp, nil
}

// sorted — ключи по возрастанию. Вызывающий держит d.mu (RLock достаточно); срез не
// менять и не держать после отпускания d.mu.
func (c *collIndex) sorted() []string {
	c.keysMu.Lock()
	defer c.keysMu.Unlock()
	if c.keys == nil {
		c.keys = slices.SortedFunc(maps.Keys(c.m), c.compare())
	}
	return c.keys
}

// get — запись коллекции; нет коллекции или ключа — false. Вызывающий держит d.mu.
func (d *DB) get(coll, key string) (entry, bool) {
	c := d.index[coll]
	if c == nil {
		return entry{}, false
	}
	e, ok := c.m[key]
	return e, ok
}

type DB struct {
	path     string
	readOnly bool
	opt      Options
	log      *slog.Logger
	version  int // версия формата файла при открытии

	// wmu — путь записи (пакеты, уплотнение, сброс Lazy): писатели по одному, fsync — под
	// ним, а не под mu. mu: чтение индекса и файла — RLock; применение пакета к индексу и
	// подмена файла уплотнением — Lock. Порядок взятия — wmu, fileMu, mu.
	wmu        sync.Mutex
	mu         sync.RWMutex
	f          *os.File // nil — база закрыта
	size       int64    // конец последнего целого кадра: сюда пишется следующий
	live       int64
	seq        uint64
	index      map[string]*collIndex
	lazy       map[string]bool
	dirty      bool // есть пакеты Lazy-коллекций без fsync
	compacting bool // фоновое уплотнение уже запланировано
	// damaged — пропущенные битые участки (только у OpenReadOnly: Open сразу переписывает файл)
	damaged []storage.Damage
	secrets map[secretKey][][]string        // объявленные секретные поля (inspect.go)
	idx     map[string]map[string]*secIndex // коллекция → имя → вторичный индекс (index.go)
	uniq    map[string][]*uniqueIndex       // коллекция → ограничения уникальности (schema.go)
	serial  map[string]string               // коллекция → поле Serial (schema.go)
	pk      map[string]primaryKey           // коллекция → объявленный Key (key.go)
	pkBad   map[string]map[string]struct{}  // коллекция → ключи записей, не совпавшие с Key

	// Номера коллекций (Serial): seqs — записанные в файл (только растут), seqSize — размер
	// последней операции номера (живые байты). next — выданные пакетам, в том числе ещё не
	// записанным; под seqMu, а не mu: номер берут из fn пакета, без блокировки базы.
	codecs  map[string]string // коллекция → записанный кодек, кэш codecColl (codec.go)
	cipher  *Cipher           // шифр значений в файле (cipher.go); меняется под wmu и mu
	seqs    map[string]uint64
	seqSize map[string]uint32
	seqMu   sync.Mutex
	next    map[string]uint64

	// fileMu — замена и закрытие файла (Lock) против онлайн-бэкапа (RLock): бэкап копирует
	// файл без d.mu, и уплотнение не должно подменить файл посреди копии.
	keyMem    int64 // оценка памяти основного индекса (ключи и entry) для Stats
	fileMu    sync.RWMutex
	backups   atomic.Int32 // идущие Backup: автоуплотнение их не ждёт, а откладывается
	migrateMu sync.Mutex   // Migrate по одной
	met       metrics

	closing   bool // Close начат: фоновых задач больше не запускать
	bg        sync.WaitGroup
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// metrics — счётчики для Stats; атомарные: меняются писателем под wmu, читаются под mu.
type metrics struct {
	commits, puts, deletes, syncs, compactions atomic.Uint64
	syncTime, compactTime, lastCompact         atomic.Int64 // time.Duration
}

func newDB(path string, f *os.File, opt Options) *DB {
	ctx, cancel := context.WithCancel(context.Background())
	return &DB{bgCtx: ctx, bgCancel: cancel, path: path, f: f, opt: opt, log: opt.Logger, index: map[string]*collIndex{}, lazy: map[string]bool{}, codecs: map[string]string{},
		seqs: map[string]uint64{}, seqSize: map[string]uint32{}, next: map[string]uint64{}}
}

// Open открывает базу, создавая файл при необходимости. Файл занят другим процессом —
// ErrLocked. Оборванный хвост (сбой во время записи) отбрасывается; битые пакеты посреди
// файла (порча диска) пропускаются, пакеты после них читаются, и файл тут же переписывается
// без дыры. Файл старой версии формата переписывается в текущую. Во всех случаях исходный
// файл сначала копируется в snapshots/.
func Open(path string, opts ...Options) (*DB, error) {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	opt = opt.withDefaults()
	if opt.ReadOnly {
		return openReadOnly(path, opt)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := storage.LockFile(f); err != nil {
		f.Close()
		if errors.Is(err, ErrLocked) && opt.OnLocked != nil {
			return nil, opt.OnLocked(path)
		}
		return nil, err
	}
	// остаток прерванного уплотнения: основной файл цел — переименование атомарно
	_ = os.Remove(path + compactSuffix)
	d := newDB(path, f, opt)
	if err := d.load(); err != nil {
		f.Close()
		return nil, fmt.Errorf("dbvox %s: %w", d.name(), err)
	}
	if d.version < storage.Version {
		if err := d.upgrade(); err != nil {
			d.f.Close()
			return nil, fmt.Errorf("dbvox %s: перевод в формат %d: %w", d.name(), storage.Version, err)
		}
	} else if d.needCompact() {
		if err := d.compactLocked(context.Background()); err != nil {
			d.log.Warn("база: не удалось уплотнить файл при открытии", "база", d.name(), "ошибка", err)
		}
	}
	d.stop, d.done = make(chan struct{}), make(chan struct{})
	go d.syncLoop()
	return d, nil
}

// upgrade переписывает файл старой версии формата в текущую, сначала сняв копию.
func (d *DB) upgrade() error {
	from := d.version
	p, err := d.snapshot(d.size, fmt.Sprintf("upgrade-v%d", from))
	if err != nil {
		return fmt.Errorf("снимок: %w", err)
	}
	if err := d.compactLocked(context.Background()); err != nil {
		return err
	}
	d.version = storage.Version
	d.log.Info("база: файл переведён в новый формат", "база", d.name(), "было", from, "стало", storage.Version, "снимок", p)
	return nil
}

func openReadOnly(path string, opt Options) (*DB, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	d := newDB(path, f, opt)
	d.readOnly = true
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if err := d.readHeader(st.Size()); err != nil {
		f.Close()
		return nil, fmt.Errorf("dbvox %s: %w", d.name(), err)
	}
	res, err := d.scanInto(st.Size())
	if err != nil {
		f.Close()
		return nil, err
	}
	d.size, d.damaged = res.End, res.Damaged
	return d, nil
}

// name — имя базы по файлу: data/db/main.vdb → main.
func (d *DB) name() string {
	return strings.TrimSuffix(filepath.Base(d.path), filepath.Ext(d.path))
}

func (d *DB) readHeader(size int64) error {
	if size < storage.HeaderSize {
		return ErrFormat
	}
	b := make([]byte, storage.HeaderSize)
	if _, err := d.f.ReadAt(b, 0); err != nil {
		return err
	}
	if d.version = storage.ReadHeader(b); d.version == 0 {
		return ErrFormat
	}
	return nil
}

func (d *DB) load() error {
	st, err := d.f.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	if size < storage.HeaderSize {
		// пустой файл или сбой при его создании: данных в нём ещё не было
		if size > 0 {
			if _, err := d.snapshot(size, "broken"); err != nil {
				return err
			}
		}
		if err := d.f.Truncate(0); err != nil {
			return err
		}
		if _, err := d.f.WriteAt(storage.Header(), 0); err != nil {
			return err
		}
		if err := d.f.Sync(); err != nil {
			return err
		}
		d.size, d.version = storage.HeaderSize, storage.Version
		return storage.SyncDir(filepath.Dir(d.path))
	}
	if err := d.readHeader(size); err != nil {
		return err
	}
	res, err := d.scanInto(size)
	if err != nil {
		return err
	}
	d.size = res.End
	switch {
	case len(res.Damaged) > 0:
		// порча посреди файла: пакеты после неё прочитаны, но дописывать файл с дырой нельзя —
		// переписываем живыми записями
		p, err := d.snapshot(size, "damaged")
		if err != nil {
			return fmt.Errorf("копия повреждённого файла: %w", err)
		}
		var lost int64
		for _, dm := range res.Damaged {
			lost += dm.Bytes
		}
		d.log.Error("база: файл повреждён посередине — битые записи пропущены, остальные прочитаны",
			"база", d.name(), "участков", len(res.Damaged), "потеряно байт", lost, "хвост байт", size-res.End, "копия до исправления", p)
		return d.compactLocked(context.Background())
	case res.End < size:
		p, err := d.snapshot(size, "tail")
		if err != nil {
			return fmt.Errorf("копия перед обрезкой хвоста: %w", err)
		}
		d.log.Warn("база: отброшена недописанная последняя запись (сбой при прошлой остановке)",
			"база", d.name(), "байт", size-res.End, "копия до исправления", p)
		if err := d.f.Truncate(res.End); err != nil {
			return err
		}
		return d.f.Sync()
	}
	return nil
}

func (d *DB) scanInto(size int64) (storage.ScanResult, error) {
	res, err := storage.ScanAll(d.f, size, d.version, func(frameOff int64, seq uint64, ops []storage.RawOp) {
		d.seq = max(d.seq, seq)
		for _, o := range ops {
			if o.Kind == storage.OpSeq {
				d.applySeq(o.Coll, o.Num, uint32(o.Size))
				continue
			}
			rev := o.Rev
			if rev == 0 {
				rev = seq
			}
			d.apply(o.Kind, o.Coll, o.Key, entry{off: frameOff + int64(o.ValOff), n: uint32(o.ValLen), size: uint32(o.Size), rev: rev})
		}
	})
	if err != nil {
		return res, err
	}
	return res, d.loadMeta()
}

// applySeq — номер коллекции из файла или пакета: берётся наибольший, живой — последняя
// операция. Вызывающий держит d.mu на запись (или база ещё не отдана наружу).
func (d *DB) applySeq(coll string, n uint64, size uint32) {
	if old, ok := d.seqSize[coll]; ok {
		d.live -= int64(old)
	}
	d.seqSize[coll] = size
	d.live += int64(size)
	if n <= d.seqs[coll] {
		return
	}
	d.seqs[coll] = n
	d.seqMu.Lock()
	d.next[coll] = max(d.next[coll], n)
	d.seqMu.Unlock()
}

// apply — операция в индексе. Вызывающий держит d.mu на запись (или база ещё не отдана
// наружу): keys правится без keysMu.
func (d *DB) apply(kind byte, coll, key string, e entry) {
	c := d.index[coll]
	var old entry
	had := false
	if c != nil {
		old, had = c.m[key]
	}
	if had {
		d.live -= int64(old.size)
		c.bytes -= int64(old.size)
	}
	if kind == storage.OpDel {
		if !had {
			return
		}
		d.keyMem -= memPrimary + int64(len(key))
		delete(c.m, key)
		if len(c.m) == 0 {
			delete(d.index, coll)
		} else if c.keys != nil {
			if i, ok := slices.BinarySearchFunc(c.keys, key, c.compare()); ok {
				c.keys = slices.Delete(c.keys, i, i+1)
			}
		}
		return
	}
	if c == nil {
		c = &collIndex{m: map[string]entry{}, cmp: d.keyCmp(coll)}
		d.index[coll] = c
	}
	if !had {
		d.keyMem += memPrimary + int64(len(key))
	}
	c.m[key] = e
	d.live += int64(e.size)
	c.bytes += int64(e.size)
	if !had && c.keys != nil {
		i, _ := slices.BinarySearchFunc(c.keys, key, c.compare())
		c.keys = slices.Insert(c.keys, i, key)
	}
}

// Lazy отмечает коллекции, пакеты которых пишутся без fsync и сбрасываются на диск раз в
// lazySync. Пакет, где есть хоть одна обычная коллекция, пишется с fsync (и заодно сбрасывает
// накопленное).
func (d *DB) Lazy(colls ...string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range colls {
		d.lazy[c] = true
	}
}

func (d *DB) syncLoop() {
	defer close(d.done)
	t := time.NewTicker(d.opt.LazySync)
	defer t.Stop()
	for {
		select {
		case <-d.stop:
			return
		case <-t.C:
		}
		d.wmu.Lock()
		if d.dirty && d.f != nil {
			if err := d.syncFile(); err != nil {
				d.log.Error("база: не удалось сбросить изменения на диск", "база", d.name(), "ошибка", err)
			} else {
				d.dirty = false
			}
		}
		d.wmu.Unlock()
	}
}

// syncFile — fsync файла базы с учётом в метриках. Вызывающий держит wmu.
func (d *DB) syncFile() error {
	start := time.Now()
	err := d.f.Sync()
	d.met.syncs.Add(1)
	d.met.syncTime.Add(int64(time.Since(start)))
	return err
}

// Close дожидается фоновых задач (уплотнение прерывается), сбрасывает несохранённое на диск
// и освобождает файл. Повторный вызов — nil.
func (d *DB) Close() error {
	d.closeOnce.Do(func() {
		d.wmu.Lock()
		d.mu.Lock()
		d.closing = true
		d.mu.Unlock()
		d.wmu.Unlock()
		if d.bgCancel != nil {
			d.bgCancel()
		}
		if d.stop != nil {
			close(d.stop)
			<-d.done
		}
		d.bg.Wait()
	})
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.fileMu.Lock()
	defer d.fileMu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.f == nil {
		return nil
	}
	var err error
	if !d.readOnly {
		err = d.f.Sync()
	}
	if e := d.f.Close(); err == nil {
		err = e
	}
	d.f = nil
	return err
}

// ---- запись ----

// Tx — пакет операций. Put и Delete только копятся; ошибка (неверное имя, не
// сериализовалось значение) запоминается и возвращается из Update. seqs — номера коллекций,
// выданные пакету (NextID) или поднятые им (raiseSeq): пишутся в тот же кадр.
type Tx struct {
	db      *DB
	ops     []storage.Op
	seqs    map[string]uint64
	expects []expect
	codecs  map[string]string // коллекция → кодек, которым пакет её пишет (Table)
	err     error
}

func (tx *Tx) useCodec(coll, name string) {
	if tx.codecs == nil {
		tx.codecs = map[string]string{}
	}
	tx.codecs[coll] = name
}

type expect struct {
	coll, key string
	rev       uint64
}

// ErrConflict — запись изменилась после чтения: ревизия не та, что ждал Expect или UpdateIf.
var ErrConflict = errors.New("dbvox: запись изменена другим пакетом")

// ConflictError — подробности ErrConflict; errors.Is(err, ErrConflict) — true.
type ConflictError struct {
	Coll, Key string
	Want      uint64 // ожидалась ревизия; 0 — записи не должно было быть
	Have      uint64 // ревизия в базе; 0 — записи нет
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("dbvox: %s/%s: ревизия %d, ожидалась %d — запись изменена другим пакетом", e.Coll, e.Key, e.Have, e.Want)
}

func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// Expect — пакет записывается, только если у записи coll/key ревизия rev (0 — записи нет);
// иначе Update вернёт *ConflictError и ничего не запишет. Оптимистичная блокировка:
// прочитать с ревизией (Rev, Table.GetRev), изменить, записать с Expect.
func (tx *Tx) Expect(coll, key string, rev uint64) {
	tx.expects = append(tx.expects, expect{coll, key, rev})
}

func checkName(coll, key string) error {
	if coll == "" || len(coll) > maxName || len(key) > maxName || strings.HasPrefix(coll, reservedPrefix) {
		return ErrName
	}
	return nil
}

// reservedPrefix — имена коллекций с ним заняты базой (номера в выгрузке — «$seq»).
const reservedPrefix = "$"

func (tx *Tx) fail(err error) {
	if tx.err == nil {
		tx.err = err
	}
}

// Put — записать значение (копируется).
func (tx *Tx) Put(coll, key string, val []byte) {
	if err := checkName(coll, key); err != nil {
		tx.fail(err)
		return
	}
	tx.ops = append(tx.ops, storage.Op{Kind: storage.OpPut, Coll: coll, Key: key, Val: bytes.Clone(val)})
}

// Delete — удалить запись; нет такой — ничего не пишется.
func (tx *Tx) Delete(coll, key string) {
	if err := checkName(coll, key); err != nil {
		tx.fail(err)
		return
	}
	tx.ops = append(tx.ops, storage.Op{Kind: storage.OpDel, Coll: coll, Key: key})
}

// NextID — следующий номер коллекции coll. Выдаётся сразу: параллельные пакеты получат
// разные номера, хотя ни один ещё не записан. В файл номер попадает вместе с пакетом; пакет
// не записался — номер пропущен, а не выдан снова. Пропуски бывают, повторов нет: номер
// удалённой записи не достанется новой.
func (tx *Tx) NextID(coll string) uint64 {
	if err := checkName(coll, ""); err != nil {
		tx.fail(err)
		return 0
	}
	d := tx.db
	d.seqMu.Lock()
	d.next[coll]++
	n := d.next[coll]
	d.seqMu.Unlock()
	tx.raiseSeq(coll, n)
	return n
}

// raiseSeq — номер коллекции не меньше n (восстановление из выгрузки). Меньше записанного —
// ничего: номер не уменьшается.
func (tx *Tx) raiseSeq(coll string, n uint64) {
	if tx.seqs == nil {
		tx.seqs = map[string]uint64{}
	}
	tx.seqs[coll] = max(tx.seqs[coll], n)
}

// Update записывает пакет: всё, что fn положил в tx, — одним кадром, после сбоя целиком
// или никак. Ошибка fn или tx — ничего не пишется. fn выполняется без блокировки базы и
// видит её до пакета (свои Put — нет). Пустой пакет — nil без записи. Нарушена уникальность
// (Unique) — ErrUnique, ничего не пишется.
func (d *DB) Tx(fn func(tx *Tx) error) error {
	tx := Tx{db: d}
	if err := fn(&tx); err != nil {
		return err
	}
	if tx.err != nil {
		return tx.err
	}
	return d.commit(tx.ops, tx.seqs, tx.expects, tx.codecs)
}

// commit записывает пакет. Блокировки (порядок взятия — wmu, fileMu, mu):
//   - wmu — весь путь записи: проверки, запись в файл, fsync. Писатели идут по одному;
//     состояние базы (индекс, конец файла, номера) меняет только держащий wmu;
//   - mu на чтение — пока пакет проверяется по индексу (объявления таблиц меняют схему под mu);
//   - mu на запись — только применить подтверждённый диском пакет к индексу: микросекунды.
//
// Читатели берут только mu на чтение и ждут писателя не дольше применения к индексу, а не
// fsync. Неподтверждённый диском пакет читателям не виден.
func (d *DB) commit(ops []storage.Op, seqs map[string]uint64, expects []expect, codecs map[string]string) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	ops, lazy, err := d.prepare(ops, seqs, expects, codecs)
	if err != nil || len(ops) == 0 {
		return err
	}
	plain, err := d.sealOps(ops)
	if err != nil {
		return fmt.Errorf("dbvox %s: шифр: %w", d.name(), err)
	}
	if storage.FrameSize(ops) > storage.MaxFrame {
		return ErrTooLarge
	}
	rev := d.seq + 1
	for i := range ops {
		if ops[i].Kind == storage.OpPut {
			ops[i].Rev = rev
		}
	}
	frame, valOff := storage.EncodeFrame(rev, ops)
	// за d.size никто не читает: читатели — только записи из индекса, бэкап — до d.size
	if _, err := d.f.WriteAt(frame, d.size); err != nil {
		_ = d.f.Truncate(d.size)
		return fmt.Errorf("dbvox %s: запись: %w", d.name(), err)
	}
	if lazy {
		d.dirty = true
	} else {
		if err := d.syncFile(); err != nil {
			_ = d.f.Truncate(d.size)
			return fmt.Errorf("dbvox %s: fsync: %w", d.name(), err)
		}
		d.dirty = false
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	d.met.commits.Add(1)
	for i, o := range ops {
		if o.Kind == storage.OpSeq {
			d.applySeq(o.Coll, storage.LE.Uint64(o.Val), uint32(o.Size()))
			continue
		}
		d.apply(o.Kind, o.Coll, o.Key, entry{off: d.size + int64(valOff[i]), n: uint32(len(o.Val)), size: uint32(o.Size()), rev: o.Rev})
		val := o.Val
		if plain != nil {
			val = plain[i]
		}
		d.indexApply(o.Kind, o.Coll, o.Key, val)
		d.keyApply(o.Coll, o.Key)
		d.noteMeta(o.Kind, o.Coll, o.Key, val)
		if o.Kind == storage.OpPut {
			d.met.puts.Add(1)
		} else {
			d.met.deletes.Add(1)
		}
	}
	d.size += int64(len(frame))
	if !d.compacting && !d.closing && d.needCompact() {
		d.compacting = true
		d.bg.Add(1)
		go d.autoCompact()
	}
	return nil
}

// prepare — проверки пакета по индексу и схеме и итоговые операции; lazy — все коллекции
// пакета Lazy (без fsync). Вызывающий держит wmu.
func (d *DB) prepare(ops []storage.Op, seqs map[string]uint64, expects []expect, codecs map[string]string) ([]storage.Op, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.f == nil {
		return nil, false, ErrClosed
	}
	if d.readOnly {
		return nil, false, ErrReadOnly
	}
	for _, x := range expects {
		e, _ := d.get(x.coll, x.key)
		if e.rev != x.rev {
			return nil, false, &ConflictError{Coll: x.coll, Key: x.key, Want: x.rev, Have: e.rev}
		}
	}
	ops = d.prune(ops)
	if err := d.checkKeys(ops); err != nil {
		return nil, false, err
	}
	if err := d.checkUnique(ops); err != nil {
		return nil, false, err
	}
	var err error
	if ops, err = d.codecMeta(ops, codecs); err != nil {
		return nil, false, err
	}
	ops = append(ops, d.seqOps(ops, seqs)...)
	lazy := true
	for _, o := range ops {
		if !d.lazy[o.Coll] {
			lazy = false
			break
		}
	}
	return ops, lazy, nil
}

// prune убирает удаления записей, которых нет ни в базе, ни раньше в этом пакете: они
// только добавили бы мусора. Вызывающий держит d.mu.
func (d *DB) prune(ops []storage.Op) []storage.Op {
	out := ops[:0]
	var put map[string]bool
	for _, o := range ops {
		k := o.Coll + "\x00" + o.Key
		if o.Kind == storage.OpDel && !put[k] {
			if _, ok := d.get(o.Coll, o.Key); !ok {
				continue
			}
		}
		if o.Kind == storage.OpPut {
			if put == nil {
				put = map[string]bool{}
			}
			put[k] = true
		}
		out = append(out, o)
	}
	return out
}

// ---- чтение ----

// Get — значение записи; нет — ErrNotFound.
func (d *DB) Get(coll, key string) ([]byte, error) {
	b, _, err := d.getRev(coll, key)
	return b, err
}

func (d *DB) getRev(coll, key string) ([]byte, uint64, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.f == nil {
		return nil, 0, ErrClosed
	}
	e, ok := d.get(coll, key)
	if !ok {
		return nil, 0, ErrNotFound
	}
	b, err := d.read(e)
	return b, e.rev, err
}

// read — открытое значение; вызывающий держит d.mu.
func (d *DB) read(e entry) ([]byte, error) {
	b, err := d.readRaw(e)
	if err != nil {
		return nil, err
	}
	return d.open(b)
}

// readRaw — значение как в файле (уплотнение переносит шифр, не открывая его); вызывающий
// держит d.mu или wmu.
func (d *DB) readRaw(e entry) ([]byte, error) {
	b := make([]byte, e.n)
	if _, err := d.f.ReadAt(b, e.off); err != nil {
		return nil, fmt.Errorf("dbvox %s: чтение: %w", d.name(), err)
	}
	return b, nil
}

// Rev — ревизия записи: номер пакета, последним её записавшего; растёт с каждой записью.
// false — записи нет.
func (d *DB) Rev(coll, key string) (uint64, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok := d.get(coll, key)
	return e.rev, ok
}

func (d *DB) Has(coll, key string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, ok := d.get(coll, key)
	return ok
}

// Len — число записей коллекции.
func (d *DB) Len(coll string) int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if c := d.index[coll]; c != nil {
		return len(c.m)
	}
	return 0
}

// Keys — ключи коллекции по возрастанию (копия).
func (d *DB) Keys(coll string) []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if c := d.index[coll]; c != nil {
		return slices.Clone(c.sorted())
	}
	return nil
}

// Collections — непустые коллекции по имени (без служебных).
func (d *DB) Collections() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.userCollsLocked()
}

func (d *DB) userCollsLocked() []string {
	var out []string
	for _, c := range slices.Sorted(maps.Keys(d.index)) {
		if !strings.HasPrefix(c, reservedPrefix) {
			out = append(out, c)
		}
	}
	return out
}

// Range — записи коллекции с ключами в [start, end) по возрастанию (пусто — без границы).
// Ключи берутся на момент начала обхода, каждое значение читается отдельно под короткой
// блокировкой: в памяти не копится вся выборка, а запись в базу между шагами не ждёт.
// Запись, удалённая во время обхода, пропускается. У числовой коллекции (Key по целому полю)
// границы — ID и сравниваются как числа.
func (d *DB) Range(coll, start, end string) iter.Seq2[Row[[]byte], error] {
	return func(yield func(Row[[]byte], error) bool) {
		d.mu.RLock()
		if d.f == nil {
			d.mu.RUnlock()
			yield(Row[[]byte]{}, ErrClosed)
			return
		}
		if d.pk[coll].numeric {
			for _, b := range []string{start, end} {
				if b != "" && !validID(b) {
					d.mu.RUnlock()
					yield(Row[[]byte]{}, fmt.Errorf("%w: %s: граница %q — не dbvox.ID", ErrName, coll, b))
					return
				}
			}
		}
		var keys []string
		if c := d.index[coll]; c != nil {
			all := c.sorted()
			i, j := 0, len(all)
			if start != "" {
				i, _ = slices.BinarySearchFunc(all, start, c.compare())
			}
			if end != "" {
				j, _ = slices.BinarySearchFunc(all, end, c.compare())
			}
			if i < j {
				keys = slices.Clone(all[i:j])
			}
		}
		d.mu.RUnlock()
		d.rows(coll, keys, yield)
	}
}

// rows — значения записей keys по одному; удалённые к этому моменту пропускаются.
func (d *DB) rows(coll string, keys []string, yield func(Row[[]byte], error) bool) {
	for _, k := range keys {
		d.mu.RLock()
		if d.f == nil {
			d.mu.RUnlock()
			yield(Row[[]byte]{}, ErrClosed)
			return
		}
		e, ok := d.get(coll, k)
		var b []byte
		var err error
		if ok {
			b, err = d.read(e)
		}
		d.mu.RUnlock()
		if !ok {
			continue
		}
		if !yield(Row[[]byte]{Key: k, Value: b, Rev: e.rev}, err) || err != nil {
			return
		}
	}
}

// Stats — размеры базы. Garbage — старые версии, удалённое и заголовки кадров: уплотнение
// уберёт всё, кроме заголовков своих кадров.
type Stats struct {
	Size        int64       `json:"size"`
	Live        int64       `json:"live"`
	Garbage     int64       `json:"garbage"`
	Collections []CollStats `json:"collections"`

	// Счётчики с открытия базы: пакеты, операции в них, fsync и уплотнения.
	Commits     uint64        `json:"commits"`
	Puts        uint64        `json:"puts"`
	Deletes     uint64        `json:"deletes"`
	Syncs       uint64        `json:"syncs"`
	SyncTime    time.Duration `json:"sync_time"`
	Compactions uint64        `json:"compactions"`
	CompactTime time.Duration `json:"compact_time"`
	LastCompact time.Duration `json:"last_compact"`
	// IndexBytes — оценка памяти индексов: ключи и смещения записей, вторичные индексы, Unique.
	IndexBytes int64 `json:"index_bytes"`
}

// CollStats — коллекция и её свойства (schema.go). Пустая коллекция показывается, если у неё
// есть номер или объявлены свойства: номер переживает удаление всех записей.
type CollStats struct {
	Name    string      `json:"name"`
	Records int         `json:"records"`
	Bytes   int64       `json:"bytes"`
	Indexes []IndexInfo `json:"indexes"`
	Serial  string      `json:"serial,omitempty"` // поле номера
	Seq     uint64      `json:"seq,omitempty"`    // последний выданный номер (записанный)
	Unique  []string    `json:"unique,omitempty"` // поля через «+»
	Secrets []string    `json:"secrets,omitempty"`
	Lazy    bool        `json:"lazy,omitempty"`
	// Key — поле-ключ записей (Table.Key); KeyNumeric — поле целое, ключи — числа
	Key        string `json:"key,omitempty"`
	KeyNumeric bool   `json:"key_numeric,omitempty"`
}

func (d *DB) Stats() Stats {
	d.mu.RLock()
	defer d.mu.RUnlock()
	m := &d.met
	st := Stats{Size: d.size, Live: d.live, Garbage: d.size - storage.HeaderSize - d.live, Collections: []CollStats{},
		Commits: m.commits.Load(), Puts: m.puts.Load(), Deletes: m.deletes.Load(),
		Syncs: m.syncs.Load(), SyncTime: time.Duration(m.syncTime.Load()),
		Compactions: m.compactions.Load(), CompactTime: time.Duration(m.compactTime.Load()),
		LastCompact: time.Duration(m.lastCompact.Load()), IndexBytes: d.indexBytesLocked()}
	for _, name := range d.knownLocked() {
		cs := d.schemaLocked(name)
		if c := d.index[name]; c != nil {
			cs.Records, cs.Bytes = len(c.m), c.bytes
		}
		st.Collections = append(st.Collections, cs)
	}
	return st
}

// Оценка памяти индексов (Stats.IndexBytes): элемент map с заголовком строки, ссылка в срезе,
// элемент основного индекса с entry. Считается по ходу записи, а не обходом.
const (
	memEntry   = 48
	memRef     = 16
	memPrimary = memEntry + 32
)

// indexBytesLocked — оценка памяти индексов. Вызывающий держит d.mu.
func (d *DB) indexBytesLocked() int64 {
	n := d.keyMem
	for _, ixs := range d.idx {
		for _, ix := range ixs {
			n += ix.mem
		}
	}
	for _, us := range d.uniq {
		for _, u := range us {
			n += u.mem
		}
	}
	return n
}
