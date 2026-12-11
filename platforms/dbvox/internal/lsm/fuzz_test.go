package lsm

import (
	"os"
	"path/filepath"
	"testing"
)

// Любые байты вместо сегмента — отказ при открытии или ошибка при чтении блока, но не паника
// и не чтение за пределами файла.
func FuzzSegment(f *testing.F) {
	for _, v := range []string{"v1", "v2", "v3"} {
		if b, err := os.ReadFile(filepath.Join("testdata", v, "seg-000001.sst")); err == nil {
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		path := filepath.Join(t.TempDir(), "seg.sst")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := openSegment(path, "seg.sst", newBlockCache(1<<20))
		if err != nil {
			return
		}
		defer s.close()
		prev, n := "", 0
		it := s.iter("")
		for ; it.valid; it.next() {
			e := it.cur()
			if n > 0 && e.key < prev {
				// битый сегмент может прочитаться не по порядку — главное, без паники
				break
			}
			prev = e.key
			if _, _, _, err := s.get(e.key); err != nil {
				break
			}
			n++
		}
	})
}
