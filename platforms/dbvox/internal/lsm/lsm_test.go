package lsm

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ошибка LSM — потерянные или «воскресшие» записи, глазами не видно: сверяем с
// эталоном-словарём при случайных записях, удалениях, сбросах, слияниях и переоткрытиях.

// openLSM — журнал сбрасывается пачкой, как у истории метрик (fsync на пакет проверяет
// TestLSMTornWAL); Close сбрасывает всё, так что переоткрытие видит каждую запись.
func openLSM(t *testing.T, dir string, mem int) *DB {
	t.Helper()
	l, err := Open(dir, Options{MemBytes: mem, SyncEvery: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// waitCompaction — дождаться фонового слияния.
func waitCompaction(l *DB) {
	for {
		l.mu.RLock()
		busy := l.compacting
		l.mu.RUnlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func checkModel(t *testing.T, l *DB, model map[string]string, stage string) {
	t.Helper()
	var got []string
	if err := l.Scan("", "", func(k string, v []byte) bool {
		got = append(got, k+"="+string(v))
		return true
	}); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, k := range slices.Sorted(maps.Keys(model)) {
		want = append(want, k+"="+model[k])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: обход не совпал: %d записей, ждали %d", stage, len(got), len(want))
	}
	for k, v := range model {
		b, ok, err := l.Get(k)
		if err != nil || !ok || string(b) != v {
			t.Fatalf("%s: Get(%q) = %q %v %v, ждали %q", stage, k, b, ok, err, v)
		}
	}
	if _, ok, _ := l.Get("нет-такого"); ok {
		t.Fatalf("%s: найден несуществующий ключ", stage)
	}
	// префикс: как у длинных похожих ключей — «W\x00слово\x00…»
	var pref []string
	l.ScanPrefix("k1", func(k string, _ []byte) bool { pref = append(pref, k); return true })
	var wantPref []string
	for _, k := range slices.Sorted(maps.Keys(model)) {
		if strings.HasPrefix(k, "k1") {
			wantPref = append(wantPref, k)
		}
	}
	if !slices.Equal(pref, wantPref) {
		t.Fatalf("%s: префикс не совпал: %d, ждали %d", stage, len(pref), len(wantPref))
	}
}

func TestLSMModel(t *testing.T) {
	dir := t.TempDir()
	l := openLSM(t, dir, 4<<10) // маленькая таблица — много сбросов и слияний
	model := map[string]string{}
	rnd := rand.New(rand.NewPCG(7, 9))
	for i := range 6000 {
		var b Batch
		for range 1 + rnd.IntN(5) {
			k := fmt.Sprintf("k%04d", rnd.IntN(1500))
			if rnd.IntN(4) == 0 {
				b.Delete(k)
				delete(model, k)
			} else {
				v := fmt.Sprintf("v%d-%s", i, strings.Repeat("x", rnd.IntN(40)))
				b.Put(k, []byte(v))
				model[k] = v
			}
		}
		if err := l.Apply(&b); err != nil {
			t.Fatal(err)
		}
		if i%1500 == 1499 {
			waitCompaction(l)
			checkModel(t, l, model, fmt.Sprintf("шаг %d", i))
			l.Close()
			l = openLSM(t, dir, 4<<10)
			checkModel(t, l, model, fmt.Sprintf("шаг %d после переоткрытия", i))
		}
	}
	waitCompaction(l)
	if st := l.Stats(); st.Segments >= lsmCompactAt+2 {
		t.Fatalf("сегменты не сливаются: %d", st.Segments)
	}
	checkModel(t, l, model, "конец")
}

// Оборванный журнал: прежние пакеты целы, последний — целиком или никак.
func TestLSMTornWAL(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, Options{MemBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		var b Batch
		b.Put(fmt.Sprintf("a%d", i), []byte("1"))
		b.Put(fmt.Sprintf("b%d", i), []byte("2"))
		l.Apply(&b)
	}
	l.Close()
	wal := filepath.Join(dir, lsmWAL)
	full, _ := os.ReadFile(wal)
	for cut := len(full) - 1; cut > len(full)-40; cut-- {
		os.WriteFile(wal, full[:cut], 0o600)
		l, err := Open(dir, Options{MemBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		_, a, _ := l.Get("a2")
		_, b, _ := l.Get("b2")
		_, prev, _ := l.Get("b1")
		l.Close()
		if a != b || !prev {
			t.Fatalf("обрыв на %d: половина пакета (%v %v) или потерян прежний (%v)", cut, a, b, prev)
		}
	}
}

// Прерванный сброс или слияние: лишние файлы удаляются, данные — из MANIFEST и журнала.
func TestLSMLeftovers(t *testing.T) {
	dir := t.TempDir()
	l := openLSM(t, dir, 1<<10)
	model := map[string]string{}
	for i := range 300 {
		var b Batch
		k := fmt.Sprintf("k%03d", i)
		b.Put(k, []byte(strings.Repeat("v", 20)))
		model[k] = strings.Repeat("v", 20)
		l.Apply(&b)
	}
	waitCompaction(l)
	l.Close()
	os.WriteFile(filepath.Join(dir, "seg-999999.sst"), []byte("мусор"), 0o600)
	os.WriteFile(filepath.Join(dir, "seg-000001.sst.tmp"), []byte("мусор"), 0o600)
	l = openLSM(t, dir, 1<<10)
	for _, n := range []string{"seg-999999.sst", "seg-000001.sst.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			t.Fatalf("%s не удалён", n)
		}
	}
	checkModel(t, l, model, "после открытия")
}

// Испорченный сегмент — ошибка чтения, а не тихо неверные данные.
func TestLSMCorruptSegment(t *testing.T) {
	dir := t.TempDir()
	l := openLSM(t, dir, 1<<20)
	var b Batch
	for i := range 2000 {
		b.Put(fmt.Sprintf("k%05d", i), []byte("значение"))
	}
	l.Apply(&b)
	l.Flush()
	name := l.segs[0].name
	l.Close()
	path := filepath.Join(dir, name)
	raw, _ := os.ReadFile(path)
	raw[100] ^= 0xff
	os.WriteFile(path, raw, 0o600)
	l = openLSM(t, dir, 1<<20)
	err := l.Scan("", "", func(string, []byte) bool { return true })
	if err == nil {
		t.Fatal("битый блок не обнаружен")
	}
}
