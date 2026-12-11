//go:build !(linux || darwin || freebsd || openbsd || netbsd || windows)

package storage

import (
	"errors"
	"os"
)

// Прочие ОС: блокировки нет, файлы перед переименованием закрываются.

func LockFile(*os.File) error { return nil }

func SyncDir(string) error { return nil }

func ReplaceFile(old, tmp *os.File, tmpPath, path string) (*os.File, error) {
	old.Close()
	tmp.Close()
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		f, e := os.OpenFile(path, os.O_RDWR, 0)
		if e != nil {
			return nil, errors.Join(err, e)
		}
		return f, err
	}
	return os.OpenFile(path, os.O_RDWR, 0)
}
