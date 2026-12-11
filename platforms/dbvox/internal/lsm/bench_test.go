package lsm

import (
	"fmt"
	"log/slog"
	"testing"
	"time"
)

// go test ./internal/lsm -run '^$' -bench . -benchmem

func benchLSM(b *testing.B, opt Options) *DB {
	b.Helper()
	opt.Logger = slog.New(slog.DiscardHandler)
	l, err := Open(b.TempDir(), opt)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { l.Close() })
	return l
}

func lsmFill(b *testing.B, l *DB, n int) {
	b.Helper()
	for i := 0; i < n; {
		batch := &Batch{}
		for j := 0; j < 10_000 && i < n; j, i = j+1, i+1 {
			batch.Put(fmt.Sprintf("agent/%03d/%010d", i%100, i), []byte(`{"cpu":12.5,"mem":4096}`))
		}
		if err := l.Apply(batch); err != nil {
			b.Fatal(err)
		}
	}
	if err := l.Flush(); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkLSMApplySync(b *testing.B) {
	l := benchLSM(b, Options{})
	b.ResetTimer()
	for i := range b.N {
		batch := &Batch{}
		batch.Put(fmt.Sprintf("k%010d", i), []byte("значение"))
		if err := l.Apply(batch); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLSMApplyLazy(b *testing.B) {
	l := benchLSM(b, Options{SyncEvery: 500 * time.Millisecond})
	b.ResetTimer()
	for i := range b.N {
		batch := &Batch{}
		batch.Put(fmt.Sprintf("k%010d", i), []byte("значение"))
		if err := l.Apply(batch); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLSMGet(b *testing.B) {
	l := benchLSM(b, Options{SyncEvery: time.Second})
	lsmFill(b, l, 200_000)
	b.ResetTimer()
	for i := range b.N {
		k := i % 200_000
		if _, ok, err := l.Get(fmt.Sprintf("agent/%03d/%010d", k%100, k)); !ok || err != nil {
			b.Fatal(ok, err)
		}
	}
}

func BenchmarkLSMRangePrefix100(b *testing.B) {
	l := benchLSM(b, Options{SyncEvery: time.Second})
	lsmFill(b, l, 200_000)
	b.ResetTimer()
	for i := range b.N {
		n := 0
		for _, err := range l.RangePrefix(fmt.Sprintf("agent/%03d/", i%100)) {
			if err != nil {
				b.Fatal(err)
			}
			if n++; n == 100 {
				break
			}
		}
	}
}

func BenchmarkLSMOpen(b *testing.B) {
	l := benchLSM(b, Options{SyncEvery: time.Second})
	lsmFill(b, l, 200_000)
	dir := l.Dir()
	l.Close()
	b.ResetTimer()
	for range b.N {
		l, err := Open(dir, Options{Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			b.Fatal(err)
		}
		l.Close()
	}
}
