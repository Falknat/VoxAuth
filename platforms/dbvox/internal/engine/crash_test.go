package engine

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"dbvox/internal/storage"
)

// Обрыв записи в любой точке файла: база открывается, и теряется только пакет, на котором
// оборвалась запись, — все целые до него на месте, ничего от него не применено.
func TestCrashEveryByte(t *testing.T) {
	type item struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "t.vdb")
	quiet := Options{Logger: slog.New(slog.DiscardHandler)}
	d, err := Open(path, quiet)
	if err != nil {
		t.Fatal(err)
	}
	items := NewTable[item](d, "items").Serial("id")
	ends := []int64{d.size}
	states := []string{exportJSON(t, d)}
	for i := range 24 {
		err := d.Tx(func(tx *Tx) error {
			switch i % 4 {
			case 0, 1:
				items.insertIn(tx, "", &item{Name: "запись " + strconv.Itoa(i)})
			case 2:
				items.deleteIn(tx, strconv.Itoa(i/2))
				tx.Put("kv", "k"+strconv.Itoa(i), []byte(`"`+strconv.Itoa(i)+`"`))
			case 3:
				items.putIn(tx, "1", item{ID: 1, Name: "правка " + strconv.Itoa(i)})
				tx.Delete("kv", "k"+strconv.Itoa(i-1))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		ends = append(ends, d.size)
		states = append(states, exportJSON(t, d))
	}
	must(t, d.Close())
	full, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// чтение — на каждом байте (быстро: без fsync); починка файла при открытии на запись (снимок,
	// обрезка, fsync) — на каждом repairStep-м
	repairStep := int64(7)
	if testing.Short() {
		repairStep = 61
	}
	roOpt := quiet
	roOpt.ReadOnly = true
	k := 0
	for cut := int64(0); cut <= int64(len(full)); cut++ {
		for k+1 < len(ends) && ends[k+1] <= cut {
			k++
		}
		must(t, os.WriteFile(path, full[:cut], 0o600))
		if cut >= storage.HeaderSize {
			checkCut(t, path, roOpt, cut, k, states[k])
		}
		if cut%repairStep == 0 || cut == int64(len(full)) {
			checkCut(t, path, quiet, cut, k, states[k])
		}
	}
}

func checkCut(t *testing.T, path string, opt Options, cut int64, k int, want string) {
	t.Helper()
	d, err := Open(path, opt)
	if err != nil {
		t.Fatalf("обрыв на %d (только чтение: %v): %v", cut, opt.ReadOnly, err)
	}
	defer d.Close()
	if got := exportJSON(t, d); got != want {
		t.Fatalf("обрыв на %d (только чтение: %v): ждали состояние после пакета %d\nесть  %s\nждали %s", cut, opt.ReadOnly, k, got, want)
	}
}

func exportJSON(t *testing.T, d *DB) string {
	t.Helper()
	data, err := d.Export(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
