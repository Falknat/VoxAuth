package lsm

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"dbvox/internal/storage"
)

// DB — второй движок dbVox: для больших наборов упорядоченных ключей (история метрик — миллионы
// записей), где держать все ключи в памяти, как у DB, нельзя.
//
// Устройство (LSM-дерево):
//   - запись — в журнал (тот же кадр с CRC, что у DB: пакет целиком или никак) и в таблицу в
//     памяти (skiplist);
//   - таблица больше MemBytes — сбрасывается в неизменяемый сегмент на диске (lsm_sst.go):
//     ключи по порядку, общие начала сжаты, в памяти — только индекс блоков;
//   - чтение и обход — слиянием таблицы и сегментов, свежее перекрывает старое, удаление —
//     отметкой (tombstone);
//   - сегментов набралось — фоном сливаются: маленькие свежие в один, а когда набралось не
//     меньше старого большого — все вместе (тогда же выбрасываются отметки удаления).
//   - список сегментов — в MANIFEST (запись через временный файл и переименование): сбой
//     посреди сброса или слияния оставляет прежний список, лишние файлы удаляются при открытии.
//
// Пакетов между LSM и DB нет; вторичных индексов у LSM нет — порядок ключей и есть индекс
// (ключи строит вызывающий: «папка/дата/номер»).

const (
	lsmMemDefault   = 8 << 20
	lsmCacheDefault = 8 << 20
	lsmCompactAt    = 6 // сегментов — пора сливать
	lsmWAL          = "wal.log"
	lsmManifest     = "MANIFEST"
	lsmLock         = "LOCK"
	lsmColl         = "l" // имя «коллекции» в кадре журнала: формат кадра общий с DB
)

var (
	ErrLocked   = storage.ErrLocked
	ErrClosed   = storage.ErrClosed
	ErrFormat   = storage.ErrFormat
	ErrTooLarge = storage.ErrTooLarge
	ErrName     = storage.ErrName
)

type Options struct {
	// MemBytes — порог сброса таблицы в сегмент; 0 — 8 МБ. Больше — реже сбросы и слияния
	// при массовой загрузке, но дольше восстановление журнала после сбоя.
	MemBytes int
	// SyncEvery — как часто сбрасывать журнал на диск; 0 — fsync на каждый пакет. Для данных,
	// которые можно пересобрать (метрики: потеря последних долей секунды не страшна), хватает раз в полсекунды.
	SyncEvery time.Duration
	// CacheBytes — кэш разобранных блоков сегментов; 0 — 8 МБ.
	CacheBytes int
	// Logger — журнал сбоев и восстановлений; nil — slog.Default().
	Logger *slog.Logger
	// OnLocked — ошибка Open, когда каталог занят другим процессом; nil — ErrLocked.
	OnLocked func(dir string) error
}

type DB struct {
	dir   string
	opt   Options
	lock  *os.File
	cache *blockCache

	// wmu — запись в журнал и fsync, сброс таблицы (Apply, Flush, сброс по таймеру): писатели по
	// одному. mu: чтение — RLock; таблица в памяти и список сегментов — Lock. Порядок — wmu, mu.
	wmu     sync.Mutex
	mu      sync.RWMutex
	mem     *skiplist
	wal     *os.File // nil — закрыта
	walSize int64
	seq     uint64
	dirty   bool
	segs    []*segment // свежие первыми
	next    int        // номер следующего файла сегмента

	compacting bool
	met        metrics
	bg         sync.WaitGroup
	stop       chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
}

type manifestFile struct {
	Version  int      `json:"version"`
	Next     int      `json:"next"`
	Segments []string `json:"segments"` // свежие первыми
}

// Open открывает (создаёт) каталог LSM. Занят другим процессом — ErrLocked. Оборванный хвост
// журнала отбрасывается, файлы, которых нет в MANIFEST (прерванный сброс или слияние), — удаляются.
func Open(dir string, opts ...Options) (*DB, error) {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.MemBytes <= 0 {
		opt.MemBytes = lsmMemDefault
	}
	if opt.CacheBytes <= 0 {
		opt.CacheBytes = lsmCacheDefault
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lf, err := os.OpenFile(filepath.Join(dir, lsmLock), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := storage.LockFile(lf); err != nil {
		lf.Close()
		if errors.Is(err, ErrLocked) && opt.OnLocked != nil {
			return nil, opt.OnLocked(dir)
		}
		return nil, err
	}
	l := &DB{dir: dir, opt: opt, lock: lf, mem: newSkiplist(), cache: newBlockCache(opt.CacheBytes)}
	fail := func(err error) (*DB, error) {
		for _, s := range l.segs {
			s.close()
		}
		if l.wal != nil {
			l.wal.Close()
		}
		lf.Close()
		return nil, fmt.Errorf("lsm %s: %w", dir, err)
	}
	var man manifestFile
	if b, err := os.ReadFile(filepath.Join(dir, lsmManifest)); err == nil {
		if err := json.Unmarshal(b, &man); err != nil {
			return fail(fmt.Errorf("MANIFEST: %w", err))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	l.next = max(man.Next, 1)
	keep := map[string]bool{lsmWAL: true, lsmManifest: true, lsmLock: true}
	for _, name := range man.Segments {
		s, err := openSegment(filepath.Join(dir, name), name, l.cache)
		if err != nil {
			return fail(err)
		}
		l.segs = append(l.segs, s)
		keep[name] = true
	}
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if !keep[e.Name()] {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	l.stop, l.done = make(chan struct{}), make(chan struct{})
	walVersion, err := l.openWAL()
	if err != nil {
		return fail(err)
	}
	if err := l.upgrade(walVersion); err != nil {
		return fail(fmt.Errorf("перевод в формат %d: %w", storage.Version, err))
	}
	go l.syncLoop()
	return l, nil
}

// upgrade переводит каталог старой версии в текущую: снимок, таблица — в сегмент, все
// сегменты — в один новый, журнал — с новым заголовком.
func (l *DB) upgrade(walVersion int) error {
	old := walVersion < storage.Version
	for _, s := range l.segs {
		old = old || s.old
	}
	if !old {
		return nil
	}
	snap, err := l.snapshot(fmt.Sprintf("upgrade-v%d", walVersion))
	if err != nil {
		return fmt.Errorf("снимок: %w", err)
	}
	// фоновое слияние не должно начаться посреди перевода
	l.compacting = true
	defer func() { l.compacting = false }()
	if err := l.flushLocked(); err != nil {
		return err
	}
	run := l.segs
	var segs []*segment
	if len(run) > 0 {
		name := fmt.Sprintf("seg-%06d.sst", l.next)
		l.next++
		empty := true
		err := l.writeSegment(name, func(w *sstWriter) error {
			return mergeSegments(run, func(e sstEntry) error {
				if e.del {
					return nil
				}
				empty = false
				return w.add(e.key, e.val, false)
			})
		})
		if err != nil {
			return err
		}
		if empty {
			_ = os.Remove(filepath.Join(l.dir, name))
		} else {
			ns, err := openSegment(filepath.Join(l.dir, name), name, l.cache)
			if err != nil {
				return err
			}
			segs = append(segs, ns)
		}
	}
	if err := l.writeManifest(segs); err != nil {
		for _, s := range segs {
			s.close()
		}
		return err
	}
	l.segs = segs
	for _, s := range run {
		s.close()
		_ = os.Remove(filepath.Join(l.dir, s.name))
	}
	if _, err := l.wal.WriteAt(storage.Header(), 0); err != nil {
		return err
	}
	if err := l.wal.Sync(); err != nil {
		return err
	}
	l.opt.Logger.Info("lsm: каталог переведён в новый формат", "папка", l.dir, "было", walVersion, "стало", storage.Version, "снимок", snap)
	return nil
}

// snapshot копирует файлы каталога в snapshots/<каталог>-<reason>-<время>/ рядом с ним.
func (l *DB) snapshot(reason string) (string, error) {
	dst := filepath.Join(filepath.Dir(l.dir), "snapshots",
		fmt.Sprintf("%s-%s-%s", filepath.Base(l.dir), reason, time.Now().Format("20060102-150405.000")))
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return "", err
	}
	names := []string{lsmWAL, lsmManifest}
	for _, s := range l.segs {
		names = append(names, s.name)
	}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(l.dir, n))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dst, n), b, 0o600); err != nil {
			return "", err
		}
	}
	return dst, storage.SyncDir(dst)
}

// openWAL читает журнал в таблицу; оборванный хвост обрезается. Возвращает версию формата журнала.
func (l *DB) openWAL() (int, error) {
	path := filepath.Join(l.dir, lsmWAL)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return 0, err
	}
	l.wal = f
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := st.Size()
	if size < storage.HeaderSize {
		if err := f.Truncate(0); err != nil {
			return 0, err
		}
		if _, err := f.WriteAt(storage.Header(), 0); err != nil {
			return 0, err
		}
		l.walSize = storage.HeaderSize
		return storage.Version, f.Sync()
	}
	b := make([]byte, storage.HeaderSize)
	if _, err := f.ReadAt(b, 0); err != nil {
		return 0, err
	}
	version := storage.ReadHeader(b)
	if version == 0 {
		return 0, ErrFormat
	}
	good, err := storage.Scan(f, storage.HeaderSize, size, version, func(frameOff int64, seq uint64, ops []storage.RawOp) {
		l.seq = max(l.seq, seq)
		for _, o := range ops {
			if o.Kind == storage.OpSeq {
				continue // журнал LSM номеров не пишет
			}
			var val []byte
			if o.Kind == storage.OpPut {
				val = make([]byte, o.ValLen)
				_, _ = f.ReadAt(val, frameOff+int64(o.ValOff))
			}
			l.mem.set(o.Key, val, o.Kind == storage.OpDel)
		}
	})
	if err != nil {
		return 0, err
	}
	if good < size {
		l.opt.Logger.Warn("lsm: отброшена недописанная запись журнала (сбой при прошлой остановке)", "папка", l.dir, "байт", size-good)
		if err := f.Truncate(good); err != nil {
			return 0, err
		}
	}
	l.walSize = good
	return version, nil
}

func (l *DB) syncLoop() {
	defer close(l.done)
	if l.opt.SyncEvery <= 0 {
		<-l.stop
		return
	}
	t := time.NewTicker(l.opt.SyncEvery)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
		}
		l.wmu.Lock()
		if l.dirty && l.wal != nil {
			if err := l.syncWAL(); err == nil {
				l.dirty = false
			}
		}
		l.wmu.Unlock()
	}
}

// Batch — пакет записей: применяется целиком или никак.
type Batch struct {
	ops []storage.Op
}

func (b *Batch) Put(key string, val []byte) {
	b.ops = append(b.ops, storage.Op{Kind: storage.OpPut, Coll: lsmColl, Key: key, Val: slices.Clone(val)})
}

func (b *Batch) Delete(key string) {
	b.ops = append(b.ops, storage.Op{Kind: storage.OpDel, Coll: lsmColl, Key: key})
}

func (b *Batch) Len() int { return len(b.ops) }

// Apply записывает пакет. Пустой — nil. Ключ длиннее 64 КБ — ErrName.
func (l *DB) Apply(b *Batch) error {
	if len(b.ops) == 0 {
		return nil
	}
	for _, o := range b.ops {
		if len(o.Key) > storage.MaxName {
			return ErrName
		}
	}
	if storage.FrameSize(b.ops) > storage.MaxFrame {
		return ErrTooLarge
	}
	// запись в журнал и fsync — под wmu: читатели (mu на чтение) их не ждут; таблица в памяти
	// меняется под mu — уже после того, как диск подтвердил пакет
	l.wmu.Lock()
	defer l.wmu.Unlock()
	if l.wal == nil {
		return ErrClosed
	}
	frame, _ := storage.EncodeFrame(l.seq+1, b.ops)
	if _, err := l.wal.WriteAt(frame, l.walSize); err != nil {
		_ = l.wal.Truncate(l.walSize)
		return fmt.Errorf("lsm: журнал: %w", err)
	}
	if l.opt.SyncEvery <= 0 {
		if err := l.syncWAL(); err != nil {
			_ = l.wal.Truncate(l.walSize)
			return fmt.Errorf("lsm: fsync: %w", err)
		}
	} else {
		l.dirty = true
	}
	l.seq++
	l.mu.Lock()
	defer l.mu.Unlock()
	l.walSize += int64(len(frame)) // Stats читает под mu
	l.met.batches.Add(1)
	for _, o := range b.ops {
		if o.Kind == storage.OpDel {
			l.met.deletes.Add(1)
		} else {
			l.met.puts.Add(1)
		}
		l.mem.set(o.Key, o.Val, o.Kind == storage.OpDel)
	}
	if l.mem.bytes >= l.opt.MemBytes {
		if err := l.flushLocked(); err != nil {
			// данные целы в журнале и таблице — попробуем при следующей записи
			l.opt.Logger.Error("lsm: не удалось сбросить таблицу на диск", "папка", l.dir, "ошибка", err)
		}
	}
	return nil
}

// Flush — сбросить таблицу в сегмент сейчас (после массовой загрузки, перед бэкапом).
func (l *DB) Flush() error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.wal == nil {
		return ErrClosed
	}
	return l.flushLocked()
}

// flushLocked — таблица → новый сегмент, MANIFEST, журнал с нуля. Вызывающий держит wmu и mu.
func (l *DB) flushLocked() error {
	if l.mem.n == 0 {
		return nil
	}
	name := fmt.Sprintf("seg-%06d.sst", l.next)
	err := l.writeSegment(name, func(w *sstWriter) error {
		for n := l.mem.head.next[0]; n != nil; n = n.next[0] {
			if err := w.add(n.key, n.val, n.del); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s, err := openSegment(filepath.Join(l.dir, name), name, l.cache)
	if err != nil {
		return err
	}
	l.next++
	segs := append([]*segment{s}, l.segs...)
	if err := l.writeManifest(segs); err != nil {
		s.close()
		_ = os.Remove(filepath.Join(l.dir, name))
		return err
	}
	l.segs = segs
	// сегмент уже в MANIFEST — журнал можно начинать заново (повтор его же при сбое безвреден)
	if err := l.wal.Truncate(storage.HeaderSize); err != nil {
		return err
	}
	_ = l.wal.Sync()
	l.met.flushes.Add(1)
	l.walSize = storage.HeaderSize
	l.dirty = false
	l.mem = newSkiplist()
	if !l.compacting && len(l.segs) >= lsmCompactAt {
		l.compacting = true
		l.bg.Add(1)
		go l.compact()
	}
	return nil
}

// writeSegment пишет сегмент через временный файл: fill добавляет записи по порядку.
func (l *DB) writeSegment(name string, fill func(*sstWriter) error) error {
	path := filepath.Join(l.dir, name)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := newSSTWriter(f)
	if err := fill(w); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := w.finish(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return storage.SyncDir(l.dir)
}

func (l *DB) writeManifest(segs []*segment) error {
	man := manifestFile{Version: 1, Next: l.next}
	for _, s := range segs {
		man.Segments = append(man.Segments, s.name)
	}
	b, err := json.Marshal(man)
	if err != nil {
		return err
	}
	path := filepath.Join(l.dir, lsmManifest)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return storage.SyncDir(l.dir)
}

// compact сливает свежие сегменты фоном (выбор — ярусами по размеру, ниже). Дошло до самого
// старого — отметки удаления выбрасываются.
func (l *DB) compact() {
	defer l.bg.Done()
	// пока шло слияние, сбросы могли накопить новые сегменты — слить и их, не дожидаясь
	// следующей записи (её может и не быть: загрузка закончилась, а чтения идут по всем)
	defer func() {
		l.mu.Lock()
		l.compacting = false
		if l.wal != nil && !l.stopped() && len(l.segs) >= lsmCompactAt {
			l.compacting = true
			l.bg.Add(1)
			go l.compact()
		}
		l.mu.Unlock()
	}()
	l.mu.Lock()
	if l.wal == nil || len(l.segs) < 2 {
		l.mu.Unlock()
		return
	}
	// ярусы по размеру: свежие сегменты сливаются, а следующий, более старый, берётся, только
	// если он не больше чем вдвое крупнее уже набранного. Мелкие сливаются часто и быстро,
	// крупные — редко: каждая запись переписывается O(log n) раз, и сегментов остаётся
	// немного даже под непрерывной загрузкой (слияние «всех, кроме старого» переписывало бы
	// сотни мегабайт, пока сбросы копят новые сегменты)
	var sum int64
	n := 0
	for n < len(l.segs) {
		if n >= 2 && l.segs[n].size > 2*sum {
			break
		}
		sum += l.segs[n].size
		n++
	}
	if n < 2 {
		l.mu.Unlock()
		return
	}
	run := slices.Clone(l.segs[:n])
	// в слияние попал самый старый сегмент — под ним ничего нет, отметки удаления не нужны
	all := len(run) == len(l.segs)
	name := fmt.Sprintf("seg-%06d.sst", l.next)
	l.next++
	l.mu.Unlock()
	started := time.Now()

	empty := true
	entries := 0
	err := l.writeSegment(name, func(w *sstWriter) error {
		return mergeSegments(run, func(e sstEntry) error {
			// закрытие не ждёт слияния сотен мегабайт: недописанный сегмент выбрасывается,
			// старые остаются как были
			if entries++; entries%4096 == 0 && l.stopped() {
				return errStopped
			}
			if e.del && all {
				return nil // перекрывать больше нечего
			}
			empty = false
			return w.add(e.key, e.val, e.del)
		})
	})
	if err != nil {
		if !errors.Is(err, errStopped) {
			l.opt.Logger.Error("lsm: не удалось слить сегменты", "папка", l.dir, "ошибка", err)
		}
		return
	}
	var ns *segment
	if !empty {
		if ns, err = openSegment(filepath.Join(l.dir, name), name, l.cache); err != nil {
			l.opt.Logger.Error("lsm: не удалось слить сегменты", "папка", l.dir, "ошибка", err)
			return
		}
	} else {
		_ = os.Remove(filepath.Join(l.dir, name))
	}

	l.mu.Lock()
	i := slices.Index(l.segs, run[0])
	if l.wal == nil || i < 0 || i+len(run) > len(l.segs) || !slices.Equal(l.segs[i:i+len(run)], run) {
		l.mu.Unlock()
		if ns != nil {
			ns.close()
			_ = os.Remove(filepath.Join(l.dir, name))
		}
		return
	}
	segs := slices.Clone(l.segs[:i])
	if ns != nil {
		segs = append(segs, ns)
	}
	segs = append(segs, l.segs[i+len(run):]...)
	if err := l.writeManifest(segs); err != nil {
		l.mu.Unlock()
		l.opt.Logger.Error("lsm: не удалось записать MANIFEST после слияния", "папка", l.dir, "ошибка", err)
		if ns != nil {
			ns.close()
			_ = os.Remove(filepath.Join(l.dir, name))
		}
		return
	}
	l.segs = segs
	l.met.compactions.Add(1)
	l.met.compactTime.Add(int64(time.Since(started)))
	l.mu.Unlock()
	// старые сегменты больше никто не читает: чтения идут под RLock, а замена была под Lock
	for _, s := range run {
		s.close()
		_ = os.Remove(filepath.Join(l.dir, s.name))
	}
}

// mergeSegments — записи сегментов по порядку ключей, свежее (раньше в списке) перекрывает.
func mergeSegments(segs []*segment, fn func(sstEntry) error) error {
	its := make([]*sstIter, len(segs))
	for i, s := range segs {
		// мимо кэша: слияние читает сегменты целиком и вытеснило бы из кэша всё нужное
		its[i] = &sstIter{s: s, raw: true}
		its[i].load()
	}
	for {
		best := -1
		for i, it := range its {
			if it.err != nil {
				return it.err
			}
			if it.valid && (best < 0 || it.cur().key < its[best].cur().key) {
				best = i
			}
		}
		if best < 0 {
			return nil
		}
		e := its[best].cur()
		for _, it := range its {
			if it.valid && it.cur().key == e.key {
				it.next()
			}
		}
		if err := fn(e); err != nil {
			return err
		}
	}
}

// Get — значение ключа (копия); false — нет или удалён.
func (l *DB) Get(key string) ([]byte, bool, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.wal == nil {
		return nil, false, ErrClosed
	}
	if n := l.mem.get(key); n != nil {
		if n.del {
			return nil, false, nil
		}
		return slices.Clone(n.val), true, nil
	}
	for _, s := range l.segs {
		val, del, found, err := s.get(key)
		if err != nil {
			return nil, false, err
		}
		if found {
			if del {
				return nil, false, nil
			}
			return slices.Clone(val), true, nil
		}
	}
	return nil, false, nil
}

// Scan — записи с ключами в [start, end) по порядку; end "" — до конца. fn вернул false —
// обход прекращается. Во время обхода база не меняется (держится блокировка чтения): из fn
// писать в этот же LSM нельзя. val действителен только внутри fn.
func (l *DB) Scan(start, end string, fn func(key string, val []byte) bool) error {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.wal == nil {
		return ErrClosed
	}
	mem := l.mem.seek(start)
	its := make([]*sstIter, len(l.segs))
	for i, s := range l.segs {
		its[i] = s.iter(start)
	}
	for {
		// минимальный ключ среди таблицы и сегментов; при равных — таблица, затем свежие
		var key string
		have := false
		if mem != nil {
			key, have = mem.key, true
		}
		for _, it := range its {
			if it.err != nil {
				return it.err
			}
			if it.valid && (!have || it.cur().key < key) {
				key, have = it.cur().key, true
			}
		}
		if !have || (end != "" && key >= end) {
			return nil
		}
		var val []byte
		del, taken := false, false
		if mem != nil && mem.key == key {
			val, del, taken = mem.val, mem.del, true
			mem = mem.next[0]
		}
		for _, it := range its {
			if it.valid && it.cur().key == key {
				if !taken {
					e := it.cur()
					val, del, taken = e.val, e.del, true
				}
				it.next()
			}
		}
		if !del && !fn(key, val) {
			return nil
		}
	}
}

// Estimate — примерно сколько ключей с префиксом, без чтения данных: по оглавлению блоков
// сегментов (узкий диапазон — точно по блоку из кэша) и по таблице в памяти. Удалённые
// ключи в старых сегментах тоже считаются — для выбора порядка обхода это неважно.
func (l *DB) Estimate(prefix string) int {
	end := prefixEnd(prefix)
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.wal == nil {
		return 0
	}
	n := 0
	for m := l.mem.seek(prefix); m != nil && (end == "" || m.key < end); m = m.next[0] {
		n++
	}
	for _, s := range l.segs {
		if len(s.index) == 0 {
			continue
		}
		i := s.seekBlock(prefix)
		if i == len(s.index) {
			continue
		}
		j := len(s.index) - 1
		if end != "" {
			j = min(s.seekBlock(end), len(s.index)-1)
		}
		if j-i >= 2 {
			n += (j - i + 1) * int(s.count) / len(s.index)
			continue
		}
		for b := i; b <= j; b++ {
			es, err := s.block(b)
			if err != nil {
				break
			}
			for _, e := range es {
				if e.key >= prefix && (end == "" || e.key < end) {
					n++
				}
			}
		}
	}
	return n
}

// ScanPrefix — Scan по всем ключам, начинающимся с prefix.
func (l *DB) ScanPrefix(prefix string, fn func(key string, val []byte) bool) error {
	return l.Scan(prefix, prefixEnd(prefix), fn)
}

// Entry — запись при обходе Range.
type Entry struct {
	Key   string
	Value []byte
}

// Range — записи с ключами в [start, end) итератором (end "" — до конца); значение — копия.
// Как и в Scan, во время обхода держится блокировка чтения: писать в этот LSM внутри цикла
// нельзя. Ошибка — последний шаг обхода.
func (l *DB) Range(start, end string) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		stopped := false
		err := l.Scan(start, end, func(k string, v []byte) bool {
			if !yield(Entry{Key: k, Value: slices.Clone(v)}, nil) {
				stopped = true
				return false
			}
			return true
		})
		if err != nil && !stopped {
			yield(Entry{}, err)
		}
	}
}

// RangePrefix — записи с префиксом prefix итератором.
func (l *DB) RangePrefix(prefix string) iter.Seq2[Entry, error] {
	return l.Range(prefix, prefixEnd(prefix))
}

// prefixEnd — наименьшая строка больше всех строк с префиксом p ("" — таких нет: p из 0xff).
func prefixEnd(p string) string {
	b := []byte(p)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1])
		}
	}
	return ""
}

// Stats — размеры (сегменты на диске, таблица в памяти) и счётчики с открытия.
type Stats struct {
	Segments  int   `json:"segments"`
	DiskBytes int64 `json:"disk_bytes"`
	MemBytes  int   `json:"mem_bytes"`
	MemKeys   int   `json:"mem_keys"`

	Batches     uint64        `json:"batches"`
	Puts        uint64        `json:"puts"`
	Deletes     uint64        `json:"deletes"`
	Syncs       uint64        `json:"syncs"`
	SyncTime    time.Duration `json:"sync_time"`
	Flushes     uint64        `json:"flushes"`
	Compactions uint64        `json:"compactions"`
	CompactTime time.Duration `json:"compact_time"`
}

// metrics — счётчики для Stats; атомарные: fsync считается под wmu, остальное — под mu.
type metrics struct {
	batches, puts, deletes, syncs, flushes, compactions atomic.Uint64
	syncTime, compactTime                               atomic.Int64 // time.Duration
}

// syncWAL — fsync журнала с учётом в метриках. Вызывающий держит wmu.
func (l *DB) syncWAL() error {
	start := time.Now()
	err := l.wal.Sync()
	l.met.syncs.Add(1)
	l.met.syncTime.Add(int64(time.Since(start)))
	return err
}

func (l *DB) Stats() Stats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	m := &l.met
	st := Stats{Segments: len(l.segs), MemBytes: l.mem.bytes, MemKeys: l.mem.n,
		Batches: m.batches.Load(), Puts: m.puts.Load(), Deletes: m.deletes.Load(),
		Syncs: m.syncs.Load(), SyncTime: time.Duration(m.syncTime.Load()),
		Flushes: m.flushes.Load(), Compactions: m.compactions.Load(), CompactTime: time.Duration(m.compactTime.Load())}
	for _, s := range l.segs {
		st.DiskBytes += s.size
	}
	st.DiskBytes += l.walSize
	return st
}

var errStopped = errors.New("lsm: закрывается")

// stopped — начато закрытие.
func (l *DB) stopped() bool {
	select {
	case <-l.stop:
		return true
	default:
		return false
	}
}

// Close прерывает фоновое слияние, сбрасывает журнал на диск и освобождает каталог. Повтор — nil.
func (l *DB) Close() error {
	l.closeOnce.Do(func() {
		close(l.stop)
		<-l.done
	})
	l.bg.Wait()
	l.wmu.Lock()
	defer l.wmu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.wal == nil {
		return nil
	}
	err := l.wal.Sync()
	if e := l.wal.Close(); err == nil {
		err = e
	}
	l.wal = nil
	for _, s := range l.segs {
		s.close()
	}
	l.segs = nil
	l.lock.Close()
	return err
}

// Dir — каталог LSM.
func (l *DB) Dir() string { return l.dir }
