package engine

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	open(t, path)
	if _, err := Open(path, Options{}); !errors.Is(err, ErrLocked) {
		t.Fatalf("второе открытие: %v, ждали ErrLocked", err)
	}
	mine := errors.New("сервис уже запущен")
	_, err := Open(path, Options{OnLocked: func(p string) error {
		if p != path {
			t.Errorf("OnLocked получил %q", p)
		}
		return mine
	}})
	if err != mine {
		t.Fatalf("ждали ошибку OnLocked, получили %v", err)
	}
	ro, err := Open(path, Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("только чтение при занятой базе: %v", err)
	}
	ro.Close()
}
