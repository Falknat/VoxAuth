//go:build windows

package storage

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// Блокировка на Windows — LockFileEx на байт далеко за концом файла: блокировка диапазона
// на Windows обязательная (мешает чтению и записи этого диапазона), а за концом файла данных
// нет — копия базы (резервная, снимок перед исправлением) читается свободно.
const (
	lockfileFailImmediately = 0x1
	lockfileExclusiveLock   = 0x2
	errorLockViolation      = syscall.Errno(33)
	lockOffsetHigh          = 0x7fffffff
)

var procLockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func LockFile(f *os.File) error {
	ol := syscall.Overlapped{OffsetHigh: lockOffsetHigh}
	r, _, err := procLockFileEx.Call(f.Fd(), lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r != 0 {
		return nil
	}
	if errors.Is(err, errorLockViolation) {
		return ErrLocked
	}
	return err
}

// syncDir — на Windows каталоги не синхронизируются: NTFS журналирует метаданные сама.
func SyncDir(string) error { return nil }

// replaceFile — Windows не даёт переименовать поверх открытого файла, поэтому оба файла
// закрываются до переименования, а новый открывается и блокируется заново. Между закрытием и
// блокировкой есть миг без блокировки: второй процесс в этот момент получил бы файл, но
// уплотнение идёт под блокировкой открытой базы, а второй процесс отсечён ещё при открытии.
func ReplaceFile(old, tmp *os.File, tmpPath, path string) (*os.File, error) {
	old.Close()
	tmp.Close()
	renameErr := os.Rename(tmpPath, path)
	if renameErr != nil {
		os.Remove(tmpPath)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, errors.Join(renameErr, err)
	}
	if err := LockFile(f); err != nil {
		f.Close()
		return nil, errors.Join(renameErr, err)
	}
	return f, renameErr
}
