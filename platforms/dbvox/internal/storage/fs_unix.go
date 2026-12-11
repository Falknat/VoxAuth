//go:build linux || darwin || freebsd || openbsd || netbsd

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func LockFile(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrLocked
	}
	return err
}

// syncDir — fsync каталога: без него создание или переименование файла может не
// пережить сбой питания.
func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// replaceFile ставит tmp (уже захваченный flock) на место path и возвращает его как файл
// базы. Старый файл закрывается после переименования — нет момента, когда файл базы никем
// не заблокирован. Ошибка переименования — возвращается old, он не тронут.
func ReplaceFile(old, tmp *os.File, tmpPath, path string) (*os.File, error) {
	if err := os.Rename(tmpPath, path); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return old, err
	}
	old.Close()
	// сбой fsync каталога не ошибка: после сбоя питания вернётся старый файл, а в нём те же
	// данные, только с мусором
	_ = SyncDir(filepath.Dir(path))
	return tmp, nil
}
