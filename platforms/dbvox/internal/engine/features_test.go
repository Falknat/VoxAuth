package engine

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

type doc struct {
	Title string `json:"title"`
	N     int    `json:"n"`
}

func TestRevUpdateIf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	docs := NewTable[doc](d, "docs")
	must(t, docs.UpdateIf("a", 0, doc{Title: "первая"}))
	if err := docs.UpdateIf("a", 0, doc{Title: "снова"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateIf(0) по существующей: %v, ждали ErrConflict", err)
	}
	v, rev, ok, err := docs.GetRev("a")
	if err != nil || !ok || v.Title != "первая" || rev == 0 {
		t.Fatalf("GetRev: %v %d %v %v", v, rev, ok, err)
	}
	must(t, docs.UpdateIf("a", rev, doc{Title: "вторая"}))
	err = docs.UpdateIf("a", rev, doc{Title: "устаревшая"})
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Coll != "docs" || ce.Key != "a" || ce.Want != rev || ce.Have <= rev {
		t.Fatalf("устаревшая ревизия: %v", err)
	}
	if v, _, _ := docs.Get("a"); v.Title != "вторая" {
		t.Fatalf("конфликтный пакет записался: %v", v)
	}
	_, rev2, _, _ := docs.GetRev("a")
	must(t, docs.Put("b", doc{Title: "другая"}))
	if _, r, _, _ := docs.GetRev("a"); r != rev2 {
		t.Fatal("запись другой записи сменила ревизию")
	}
	must(t, d.Compact(context.Background()))
	if _, r, _, _ := docs.GetRev("a"); r != rev2 {
		t.Fatalf("уплотнение сменило ревизию: %d → %d", rev2, r)
	}
	d.Close()
	d = open(t, path)
	docs = NewTable[doc](d, "docs")
	if _, r, _, _ := docs.GetRev("a"); r != rev2 {
		t.Fatalf("переоткрытие сменило ревизию: %d → %d", rev2, r)
	}
	must(t, docs.UpdateIf("a", rev2, doc{Title: "после переоткрытия"}))
	if r, _ := d.Rev("a", "нет"); r != 0 {
		t.Fatal("ревизия несуществующей записи")
	}
}

// Параллельные «прочитал — изменил — записал» через UpdateIf: ни одно увеличение не теряется.
func TestRevCounter(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	docs := NewTable[doc](d, "docs").Lazy()
	must(t, docs.Put("c", doc{}))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 25 {
				for {
					v, rev, _, err := docs.GetRev("c")
					if err != nil {
						t.Error(err)
						return
					}
					v.N++
					if err := docs.UpdateIf("c", rev, v); err == nil {
						break
					} else if !errors.Is(err, ErrConflict) {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	wg.Wait()
	if v, _, _ := docs.Get("c"); v.N != 200 {
		t.Fatalf("счётчик %d, ждали 200", v.N)
	}
}

type gobCodec struct{}

func (gobCodec) Name() string { return "gob" }
func (gobCodec) Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	err := gob.NewEncoder(&b).Encode(v)
	return b.Bytes(), err
}
func (gobCodec) Unmarshal(data []byte, v any) error {
	return gob.NewDecoder(bytes.NewReader(data)).Decode(v)
}

func TestCodec(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	bin := NewTable[doc](d, "bin").Codec(gobCodec{}).IndexFunc("title", func(v doc) []string { return []string{v.Title} })
	must(t, bin.Put("1", doc{Title: "x", N: 7}))
	must(t, bin.Put("2", doc{Title: "y", N: 8}))
	d.Close()

	d = open(t, path)
	bin = NewTable[doc](d, "bin").Codec(gobCodec{}).IndexFunc("title", func(v doc) []string { return []string{v.Title} })
	if v, ok, err := bin.Get("1"); err != nil || !ok || v.N != 7 {
		t.Fatalf("gob после переоткрытия: %v %v %v", v, ok, err)
	}
	if got, err := bin.Query().Eq("title", "y").All(); err != nil || len(got) != 1 || got[0].N != 8 {
		t.Fatalf("IndexFunc с кодеком: %v %v", got, err)
	}
	asJSON := NewTable[doc](d, "bin")
	if _, _, err := asJSON.Get("1"); !errors.Is(err, ErrCodec) {
		t.Fatalf("чтение JSON-таблицей gob-записей: %v, ждали ErrCodec", err)
	}
	if err := asJSON.Put("3", doc{}); !errors.Is(err, ErrCodec) {
		t.Fatalf("запись JSON в gob-коллекцию: %v, ждали ErrCodec", err)
	}
	if slices.Contains(d.Collections(), codecColl) {
		t.Fatal("служебная коллекция видна в Collections")
	}
	// индекс по полю, Unique, Serial, Secret читают JSON — с другим кодеком таблица отказывает
	for name, tab := range map[string]Table[doc]{
		"Codec, Index": NewTable[doc](d, "other").Codec(gobCodec{}).Index("title"),
		"Index, Codec": NewTable[doc](d, "other2").Index("title").Codec(gobCodec{}),
		"Unique":       NewTable[doc](d, "other3").Codec(gobCodec{}).Unique("title"),
	} {
		if err := tab.Put("1", doc{}); !errors.Is(err, ErrCodec) {
			t.Fatalf("%s: Put = %v, ждали ErrCodec", name, err)
		}
		if _, _, err := tab.Get("1"); !errors.Is(err, ErrCodec) {
			t.Fatalf("%s: Get = %v, ждали ErrCodec", name, err)
		}
	}
	// пустую коллекцию можно перевести на другой кодек
	must(t, d.Tx(func(tx *Tx) error { bin.clearIn(tx); return nil }))
	must(t, asJSON.Put("1", doc{Title: "json"}))
	if v, _, err := asJSON.Get("1"); err != nil || v.Title != "json" {
		t.Fatalf("после смены кодека: %v %v", v, err)
	}
}

func TestRange(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	docs := NewTable[doc](d, "docs").Index("n")
	must(t, d.Tx(func(tx *Tx) error {
		for i := range 10 {
			docs.putIn(tx, "k"+strconv.Itoa(i), doc{N: 10 - i})
		}
		return nil
	}))
	var keys []string
	for r, err := range docs.Range("k3", "k7") {
		must(t, err)
		keys = append(keys, r.Key)
		if r.Key == "k4" {
			must(t, docs.Delete("k5")) // запись из цикла не ждёт, удалённая пропускается
		}
	}
	if fmt.Sprint(keys) != "[k3 k4 k6]" {
		t.Fatalf("Range: %v", keys)
	}
	var ns []int
	for r, err := range docs.Query().Gte("n", "5").OrderBy("n").Iter() {
		must(t, err)
		ns = append(ns, r.Value.N)
		if len(ns) == 3 {
			break
		}
	}
	if fmt.Sprint(ns) != "[6 7 8]" {
		t.Fatalf("Query.Iter: %v", ns)
	}
	for _, err := range docs.Query().Eq("нет", "1").Iter() {
		if !errors.Is(err, ErrNoIndex) {
			t.Fatalf("Iter по неизвестному индексу: %v", err)
		}
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.vdb")
	d := open(t, path)
	docs := NewTable[doc](d, "docs")
	must(t, d.Tx(func(tx *Tx) error {
		for i := range 200 {
			docs.putIn(tx, strconv.Itoa(i), doc{N: i})
		}
		return nil
	}))
	writes := NewTable[doc](d, "writes").Lazy()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 1000; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if err := writes.Put(strconv.Itoa(i), doc{N: i}); err != nil {
				t.Error(err)
				return
			}
		}
	})
	var buf bytes.Buffer
	n, err := d.Backup(context.Background(), &buf)
	close(stop)
	wg.Wait()
	must(t, err)
	if n != int64(buf.Len()) {
		t.Fatalf("Backup вернул %d, записал %d", n, buf.Len())
	}
	rep, err := VerifyBackup(bytes.NewReader(buf.Bytes()))
	if err != nil || !rep.OK() {
		t.Fatalf("бэкап под записью не цел: %+v %v", rep, err)
	}

	if _, err := RestoreBackup(path, bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrLocked) {
		t.Fatalf("восстановление поверх открытой базы: %v, ждали ErrLocked", err)
	}
	other := filepath.Join(dir, "restored.vdb")
	must(t, os.WriteFile(other, []byte("старое"), 0o600))
	snap, err := RestoreBackup(other, bytes.NewReader(buf.Bytes()))
	must(t, err)
	if b, _ := os.ReadFile(snap); string(b) != "старое" {
		t.Fatal("нет копии прежнего файла перед восстановлением")
	}
	r := open(t, other)
	for i := range 200 {
		if v, ok, _ := NewTable[doc](r, "docs").Get(strconv.Itoa(i)); !ok || v.N != i {
			t.Fatalf("в восстановленной базе нет записи %d", i)
		}
	}

	bad := slices.Clone(buf.Bytes())
	bad[len(bad)/2] ^= 0xff
	if _, err := RestoreBackup(filepath.Join(dir, "bad.vdb"), bytes.NewReader(bad)); err == nil {
		t.Fatal("битый бэкап восстановлен")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.Backup(ctx, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Backup с отменённым ctx: %v", err)
	}
}

func TestMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	docs := NewTable[doc](d, "docs")
	if err := d.Migrate(2, func(*Tx) error { return nil }); err == nil {
		t.Fatal("миграция 2 раньше 1 выполнилась")
	}
	runs := 0
	m1 := func(tx *Tx) error {
		runs++
		docs.putIn(tx, "seed", doc{Title: "из миграции"})
		return nil
	}
	must(t, d.Migrate(1, m1))
	must(t, d.Migrate(1, m1))
	if runs != 1 {
		t.Fatalf("миграция 1 выполнена %d раз", runs)
	}
	boom := errors.New("сбой")
	if err := d.Migrate(2, func(tx *Tx) error { docs.putIn(tx, "x", doc{}); return boom }); !errors.Is(err, boom) {
		t.Fatalf("ошибка миграции: %v", err)
	}
	if v, _ := d.SchemaVersion(); v != 1 || d.Has("docs", "x") {
		t.Fatalf("неудачная миграция оставила следы: версия %d", v)
	}
	must(t, d.Migrate(2, func(tx *Tx) error { docs.deleteIn(tx, "seed"); return nil }))
	d.Close()

	d = open(t, path)
	if v, _ := d.SchemaVersion(); v != 2 {
		t.Fatalf("версия после переоткрытия %d", v)
	}
	data, err := d.Export(context.Background())
	must(t, err)
	d2 := open(t, filepath.Join(t.TempDir(), "b.vdb"))
	_, err = d2.Replace(context.Background(), data)
	must(t, err)
	if v, _ := d2.SchemaVersion(); v != 2 {
		t.Fatalf("версия схемы не перенеслась выгрузкой: %d", v)
	}
}

func TestDir(t *testing.T) {
	root := t.TempDir()
	r, err := OpenDir(root, Options{})
	must(t, err)
	for _, n := range []string{"users", "audit"} {
		d, err := r.DB(n)
		must(t, err)
		must(t, NewTable[doc](d, "docs").Put("1", doc{Title: n}))
	}
	if d1, _ := r.DB("users"); d1 == nil {
		t.Fatal("повторное DB")
	} else if d2, _ := r.DB("users"); d1 != d2 {
		t.Fatal("DB открыл базу второй раз")
	}
	for _, bad := range []string{"", "..", "a/b", `a\b`, "$x", "nul", "CON.db", "com1", ".hidden", "trail.", "a\x00b"} {
		if _, err := r.DB(bad); !errors.Is(err, ErrName) {
			t.Fatalf("имя %q: %v", bad, err)
		}
	}
	names, err := r.Names()
	must(t, err)
	if fmt.Sprint(names) != "[audit users]" {
		t.Fatalf("Names: %v", names)
	}
	all, err := r.Export(context.Background())
	must(t, err)
	must(t, r.Close())
	if _, err := r.DB("users"); !errors.Is(err, ErrDirClosed) {
		t.Fatalf("DB после Close: %v", err)
	}

	r2, err := OpenDir(filepath.Join(root, "copy"), Options{})
	must(t, err)
	defer r2.Close()
	_, err = r2.Restore(context.Background(), all)
	must(t, err)
	d, err := r2.DB("audit")
	must(t, err)
	if v, _, _ := NewTable[doc](d, "docs").Get("1"); v.Title != "audit" {
		t.Fatalf("восстановленная база: %v", v)
	}
}

func TestCompactCancel(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	docs := NewTable[doc](d, "docs")
	must(t, docs.Put("a", doc{N: 1}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.Compact(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Compact с отменённым ctx: %v", err)
	}
	if v, _, _ := docs.Get("a"); v.N != 1 {
		t.Fatal("прерванное уплотнение испортило данные")
	}
	must(t, docs.Put("b", doc{N: 2}))
}

// Close посреди фонового уплотнения: дожидается его, файл цел, временного не остаётся.
func TestCloseDuringCompact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	for round := range 5 {
		d, err := Open(path, Options{CompactMin: 1})
		must(t, err)
		docs := NewTable[doc](d, "docs").Lazy()
		for i := range 50 {
			must(t, docs.Put("k"+strconv.Itoa(i%5), doc{N: round*100 + i}))
		}
		must(t, d.Close())
		if _, err := os.Stat(path + compactSuffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("раунд %d: остался временный файл уплотнения", round)
		}
		d = open(t, path)
		if v, _, _ := NewTable[doc](d, "docs").Get("k4"); v.N != round*100+49 {
			t.Fatalf("раунд %d: k4 = %d", round, v.N)
		}
		d.Close()
	}
}

// Чтение не ждёт fsync записи: самое долгое чтение под непрерывной записью короче fsync.
func TestReadNotBlockedByFsync(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	docs := NewTable[doc](d, "docs")
	must(t, docs.Put("r", doc{N: 1}))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if err := docs.Put("w", doc{N: i}); err != nil {
				t.Error(err)
				return
			}
		}
	})
	var worst time.Duration
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		start := time.Now()
		if _, _, err := docs.Get("r"); err != nil {
			t.Fatal(err)
		}
		worst = max(worst, time.Since(start))
	}
	close(stop)
	wg.Wait()
	st := d.Stats()
	if st.Syncs < 5 {
		t.Skip("за время теста почти не было записей")
	}
	avgSync := st.SyncTime / time.Duration(st.Syncs)
	if avgSync < 2*time.Millisecond {
		t.Skipf("fsync слишком быстрый (%v), чтобы отличить ожидание", avgSync)
	}
	if worst >= avgSync {
		t.Fatalf("чтение ждало запись: самое долгое %v, fsync в среднем %v", worst, avgSync)
	}
}

func TestStatsMetrics(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	docs := NewTable[doc](d, "docs").Index("title")
	must(t, docs.Put("a", doc{Title: "x"}))
	must(t, docs.Put("b", doc{Title: "y"}))
	must(t, docs.Delete("a"))
	must(t, d.Compact(context.Background()))
	st := d.Stats()
	if st.Commits != 3 || st.Puts != 2 || st.Deletes != 1 || st.Syncs < 3 || st.SyncTime <= 0 || st.Compactions != 1 || st.LastCompact <= 0 || st.IndexBytes <= 0 {
		t.Fatalf("метрики: %+v", st)
	}
}
