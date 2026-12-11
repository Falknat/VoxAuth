package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"dbvox/internal/storage"
)

// Эталоны testdata/v<N>.vdb записаны кодом своей версии формата и не перезаписываются: тест ловит случайную поломку чтения старого формата.
// Новая версия формата — новый эталон: DBVOX_GOLDEN=1 go test -run TestWriteGolden.

type goldenUser struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type goldenOrder struct {
	ID  int64  `json:"id"`
	Sum string `json:"sum"`
}

// goldenData — содержимое эталона версии v.
func goldenData(v int) Data {
	d := Data{
		"users": {
			"u1": json.RawMessage(`{"name":"Анна","email":"anna@x"}`),
			"u3": json.RawMessage(`{"name":"Вера","email":"v@x"}`),
		},
		"settings": {"app": json.RawMessage(`{"theme":"dark"}`)},
	}
	if v >= 2 {
		d["orders"] = map[string]json.RawMessage{"1": json.RawMessage(`{"id":1,"sum":"10"}`)}
		d[SeqData] = map[string]json.RawMessage{"orders": json.RawMessage(`2`)}
	}
	return d
}

func TestWriteGolden(t *testing.T) {
	if os.Getenv("DBVOX_GOLDEN") == "" {
		t.Skip("DBVOX_GOLDEN не задан")
	}
	path := filepath.Join("testdata", "v"+strconv.Itoa(storage.Version)+".vdb")
	os.Remove(path)
	d, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	users := NewTable[goldenUser](d, "users")
	must(t, users.Put("u1", goldenUser{"Анна", "a@x"}))
	must(t, users.Put("u2", goldenUser{"Борис", "b@x"}))
	must(t, users.Put("u3", goldenUser{"Вера", "v@x"}))
	must(t, users.Delete("u2"))
	must(t, users.Put("u1", goldenUser{"Анна", "anna@x"}))
	must(t, d.Tx(func(tx *Tx) error { tx.Put("settings", "app", []byte(`{"theme":"dark"}`)); return nil }))
	orders := NewTable[goldenOrder](d, "orders").Serial("id")
	for _, s := range []string{"10", "20"} {
		must(t, d.Tx(func(tx *Tx) error { orders.insertIn(tx, "", &goldenOrder{Sum: s}); return nil }))
	}
	must(t, orders.Delete("2"))
	must(t, d.Close())
}

func TestGolden(t *testing.T) {
	for v := 1; v <= storage.Version; v++ {
		t.Run("v"+strconv.Itoa(v), func(t *testing.T) {
			src := filepath.Join("testdata", "v"+strconv.Itoa(v)+".vdb")
			orig, err := os.ReadFile(src)
			if err != nil {
				t.Fatalf("нет эталона версии %d: %v", v, err)
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "golden.vdb")
			must(t, os.WriteFile(path, orig, 0o600))
			want := goldenData(v)

			ro, err := Open(path, Options{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			checkData(t, "только чтение", ro, want)
			ro.Close()
			if now, _ := os.ReadFile(path); !bytes.Equal(now, orig) {
				t.Fatal("открытие только на чтение изменило файл")
			}

			d := open(t, path)
			checkData(t, "на запись", d, want)
			d.Close()
			head := make([]byte, storage.HeaderSize)
			f, _ := os.Open(path)
			f.ReadAt(head, 0)
			f.Close()
			if got := storage.ReadHeader(head); got != storage.Version {
				t.Fatalf("после открытия на запись версия %d, ждали %d", got, storage.Version)
			}
			snaps, _ := os.ReadDir(filepath.Join(dir, "snapshots"))
			if v < storage.Version {
				if len(snaps) != 1 || !strings.Contains(snaps[0].Name(), "upgrade-v"+strconv.Itoa(v)) {
					t.Fatalf("нет снимка перед переводом формата: %v", snaps)
				}
				snap, _ := os.ReadFile(filepath.Join(dir, "snapshots", snaps[0].Name()))
				if !bytes.Equal(snap, orig) {
					t.Fatal("снимок не совпадает с исходным файлом")
				}
			} else if len(snaps) != 0 {
				t.Fatalf("файл текущей версии не должен копироваться: %v", snaps)
			}

			d = open(t, path)
			checkData(t, "после перевода", d, want)
			if v >= 2 {
				var n uint64
				must(t, d.Tx(func(tx *Tx) error { n = tx.NextID("orders"); return nil }))
				if n != 3 {
					t.Fatalf("номер после перевода %d, ждали 3", n)
				}
			}
		})
	}
}

func checkData(t *testing.T, stage string, d *DB, want Data) {
	t.Helper()
	got, err := d.Export(context.Background())
	if err != nil {
		t.Fatalf("%s: %v", stage, err)
	}
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if !bytes.Equal(g, w) {
		t.Fatalf("%s:\nесть  %s\nждали %s", stage, g, w)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
