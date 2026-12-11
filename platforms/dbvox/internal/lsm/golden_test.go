package lsm

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"dbvox/internal/storage"
)

// Эталоны testdata/v<N>/ записаны кодом своей версии формата:
// сегмент с ключами m/001…m/005 и журнал с m/006 и удалением m/002. Новая версия формата —
// новый эталон: DBVOX_GOLDEN=1 go test -run TestWriteGolden.

var goldenModel = map[string]string{"m/001": "v001", "m/003": "v003", "m/004": "v004", "m/005": "v005", "m/006": "v006"}

func TestWriteGolden(t *testing.T) {
	if os.Getenv("DBVOX_GOLDEN") == "" {
		t.Skip("DBVOX_GOLDEN не задан")
	}
	dir := filepath.Join("testdata", "v"+strconv.Itoa(storage.Version))
	os.RemoveAll(dir)
	l, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	b := &Batch{}
	for _, k := range []string{"m/001", "m/002", "m/003", "m/004", "m/005"} {
		b.Put(k, []byte("v"+k[2:]))
	}
	mustOK(t, l.Apply(b))
	mustOK(t, l.Flush())
	b = &Batch{}
	b.Put("m/006", []byte("v006"))
	b.Delete("m/002")
	mustOK(t, l.Apply(b))
	mustOK(t, l.Close())
	os.Remove(filepath.Join(dir, lsmLock))
}

func TestGolden(t *testing.T) {
	for v := 1; v <= storage.Version; v++ {
		t.Run("v"+strconv.Itoa(v), func(t *testing.T) {
			src := filepath.Join("testdata", "v"+strconv.Itoa(v))
			ents, err := os.ReadDir(src)
			if err != nil {
				t.Fatalf("нет эталона версии %d: %v", v, err)
			}
			root := t.TempDir()
			dir := filepath.Join(root, "lsm")
			mustOK(t, os.MkdirAll(dir, 0o700))
			for _, e := range ents {
				b, err := os.ReadFile(filepath.Join(src, e.Name()))
				mustOK(t, err)
				mustOK(t, os.WriteFile(filepath.Join(dir, e.Name()), b, 0o600))
			}

			l := openLSM(t, dir, 1<<20)
			checkModel(t, l, goldenModel, "открытие")
			for _, s := range l.segs {
				if s.old {
					t.Fatalf("сегмент %s остался в старом формате", s.name)
				}
			}
			mustOK(t, l.Close())

			head := make([]byte, storage.HeaderSize)
			f, err := os.Open(filepath.Join(dir, lsmWAL))
			mustOK(t, err)
			f.ReadAt(head, 0)
			f.Close()
			if got := storage.ReadHeader(head); got != storage.Version {
				t.Fatalf("журнал в версии %d, ждали %d", got, storage.Version)
			}
			snaps, _ := os.ReadDir(filepath.Join(root, "snapshots"))
			if v < storage.Version {
				if len(snaps) != 1 || !strings.Contains(snaps[0].Name(), "upgrade-v"+strconv.Itoa(v)) {
					t.Fatalf("нет снимка перед переводом формата: %v", snaps)
				}
			} else if len(snaps) != 0 {
				t.Fatalf("каталог текущей версии не должен копироваться: %v", snaps)
			}

			l = openLSM(t, dir, 1<<20)
			checkModel(t, l, goldenModel, "после перевода")
		})
	}
}

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
