//go:build windows

package w32

import (
	"syscall"
	"unsafe"
)

// Реестр: значения в HKEY_CURRENT_USER — всё, что приложению можно писать без
// прав администратора.

var (
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	regCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	regSetValueExW  = advapi32.NewProc("RegSetValueExW")
	regDeleteValueW = advapi32.NewProc("RegDeleteValueW")
	regDeleteTreeW  = advapi32.NewProc("RegDeleteTreeW")
)

const (
	regString    = 1
	regExpandStr = 2
	regBinary    = 3
	regAllAccess = 0xF003F
)

// RegKey — открытый ключ. Закрывает Close.
type RegKey syscall.Handle

// RegCreate открывает ключ, заводя недостающие.
func RegCreate(path string) (RegKey, error) {
	var key syscall.Handle
	r, _, _ := regCreateKeyExW.Call(uintptr(syscall.HKEY_CURRENT_USER), uintptr(unsafe.Pointer(Str(path))),
		0, 0, 0, regAllAccess, 0, uintptr(unsafe.Pointer(&key)), 0)
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return RegKey(key), nil
}

func (k RegKey) Close() { syscall.RegCloseKey(syscall.Handle(k)) }

// SetString пишет строку; пустое имя — значение по умолчанию.
func (k RegKey) SetString(name, value string) error {
	data, _ := syscall.UTF16FromString(value)
	var namePtr uintptr
	if name != "" {
		namePtr = uintptr(unsafe.Pointer(Str(name)))
	}
	r, _, _ := regSetValueExW.Call(uintptr(k), namePtr, 0, regString,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func (k RegKey) SetBinary(name string, value []byte) error {
	r, _, _ := regSetValueExW.Call(uintptr(k), uintptr(unsafe.Pointer(Str(name))), 0, regBinary,
		uintptr(unsafe.Pointer(&value[0])), uintptr(len(value)))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func (k RegKey) Delete(name string) {
	regDeleteValueW.Call(uintptr(k), uintptr(unsafe.Pointer(Str(name))))
}

// DeleteTree удаляет подключ со всем содержимым. Нет такого — не ошибка.
func (k RegKey) DeleteTree(name string) error {
	r, _, _ := regDeleteTreeW.Call(uintptr(k), uintptr(unsafe.Pointer(Str(name))))
	if r != 0 && r != 2 {
		return syscall.Errno(r)
	}
	return nil
}

// RegRead — сырое значение и его тип.
func RegRead(path, name string) ([]byte, uint32, bool) {
	var key syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, Str(path), 0, syscall.KEY_READ, &key) != nil {
		return nil, 0, false
	}
	defer syscall.RegCloseKey(key)
	var typ, size uint32
	if syscall.RegQueryValueEx(key, Str(name), nil, &typ, nil, &size) != nil {
		return nil, 0, false
	}
	buf := make([]byte, size+2)
	if size > 0 && syscall.RegQueryValueEx(key, Str(name), nil, &typ, &buf[0], &size) != nil {
		return nil, 0, false
	}
	return buf[:size], typ, true
}

// RegReadString — строковое значение. ok — значение есть, даже если не строка.
func RegReadString(path, name string) (string, bool) {
	raw, typ, ok := RegRead(path, name)
	if !ok || (typ != regString && typ != regExpandStr) || len(raw) < 2 {
		return "", ok
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&raw[0])), len(raw)/2)), true
}
