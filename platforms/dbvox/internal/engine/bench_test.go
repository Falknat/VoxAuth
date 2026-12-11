package engine

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"
)

// Бенчмарки — чтобы при развитии было видно, что стало медленнее:
//
//	go test ./internal/engine -run '^$' -bench . -benchmem
//
// Open1M долго готовит файл; в коротком прогоне (-short) пропускается.

type benchRec struct {
	ID      int64  `json:"id"`
	Country string `json:"country"`
	Num     int    `json:"num"`
	Name    string `json:"name"`
}

var benchOpt = Options{Logger: slog.New(slog.DiscardHandler)}

func benchDB(b *testing.B) *DB {
	b.Helper()
	d, err := Open(filepath.Join(b.TempDir(), "b.vdb"), benchOpt)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { d.Close() })
	return d
}

// fill — n записей пакетами по 10 000.
func fill(b *testing.B, d *DB, n int) Table[benchRec] {
	b.Helper()
	tab := NewTable[benchRec](d, "recs")
	countries := []string{"ru", "de", "us", "fr", "nl"}
	for i := 0; i < n; {
		err := d.Tx(func(tx *Tx) error {
			for j := 0; j < 10_000 && i < n; j, i = j+1, i+1 {
				tab.putIn(tx, fmt.Sprintf("%08d", i), benchRec{ID: int64(i), Country: countries[i%len(countries)], Num: i % 1000, Name: "сервер " + strconv.Itoa(i)})
			}
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
	}
	return tab
}

func BenchmarkPutSync(b *testing.B) {
	d := benchDB(b)
	tab := NewTable[benchRec](d, "recs")
	b.ResetTimer()
	for i := range b.N {
		if err := tab.Put(strconv.Itoa(i), benchRec{ID: int64(i), Name: "запись"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPutLazy(b *testing.B) {
	d := benchDB(b)
	tab := NewTable[benchRec](d, "recs").Lazy()
	b.ResetTimer()
	for i := range b.N {
		if err := tab.Put(strconv.Itoa(i), benchRec{ID: int64(i), Name: "запись"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPutBatch100(b *testing.B) {
	d := benchDB(b)
	tab := NewTable[benchRec](d, "recs")
	b.ResetTimer()
	for i := range b.N {
		err := d.Tx(func(tx *Tx) error {
			for j := range 100 {
				tab.putIn(tx, strconv.Itoa(i*100+j), benchRec{ID: int64(j), Name: "запись"})
			}
			return nil
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGet(b *testing.B) {
	d := benchDB(b)
	tab := fill(b, d, 100_000)
	b.ResetTimer()
	for i := range b.N {
		if _, ok, err := tab.Get(fmt.Sprintf("%08d", i%100_000)); !ok || err != nil {
			b.Fatal(ok, err)
		}
	}
}

func benchOpen(b *testing.B, n int) {
	if n > 100_000 && testing.Short() {
		b.Skip("долгая подготовка")
	}
	d := benchDB(b)
	fill(b, d, n)
	path := d.path
	d.Close()
	b.ResetTimer()
	for range b.N {
		d, err := Open(path, benchOpt)
		if err != nil {
			b.Fatal(err)
		}
		d.Close()
	}
}

func BenchmarkOpen100k(b *testing.B) { benchOpen(b, 100_000) }
func BenchmarkOpen1M(b *testing.B)   { benchOpen(b, 1_000_000) }

func benchQueryDB(b *testing.B) Table[benchRec] {
	d := benchDB(b)
	fill(b, d, 100_000)
	return NewTable[benchRec](d, "recs").Index("country").Index("num").Search("name")
}

func BenchmarkQueryEq(b *testing.B) {
	tab := benchQueryDB(b)
	b.ResetTimer()
	for range b.N {
		if _, err := tab.Query().Eq("country", "de").Limit(50).All(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkQueryRangeOrder(b *testing.B) {
	tab := benchQueryDB(b)
	b.ResetTimer()
	for range b.N {
		if _, err := tab.Query().Eq("country", "ru").Gte("num", "500").OrderByDesc("num").Limit(50).All(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkQueryLike(b *testing.B) {
	tab := benchQueryDB(b)
	b.ResetTimer()
	for range b.N {
		if _, err := tab.Query().Contains("name", "ер 123").Limit(50).All(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCount(b *testing.B) {
	tab := benchQueryDB(b)
	b.ResetTimer()
	for range b.N {
		if _, err := tab.Query().Eq("country", "us").Count(); err != nil {
			b.Fatal(err)
		}
	}
}
