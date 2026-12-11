//go:build windows

package system

import (
	"syscall"
	"unsafe"
)

var (
	cryptProtectData   = syscall.NewLazyDLL("crypt32.dll").NewProc("CryptProtectData")
	cryptUnprotectData = syscall.NewLazyDLL("crypt32.dll").NewProc("CryptUnprotectData")
	localFree          = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")
)

const uiForbidden = 0x1

type blob struct {
	Size uint32
	Data *byte
}

func newBlob(b []byte) *blob {
	if len(b) == 0 {
		return &blob{}
	}
	return &blob{Size: uint32(len(b)), Data: &b[0]}
}

// take забирает результат и освобождает буфер: его выделяет система.
func (b *blob) take() []byte {
	if b.Data == nil {
		return nil
	}
	out := make([]byte, b.Size)
	copy(out, unsafe.Slice(b.Data, b.Size))
	localFree.Call(uintptr(unsafe.Pointer(b.Data)))
	return out
}

// Protect шифрует данные.
func Protect(data []byte) ([]byte, error) {
	var out blob
	r, _, err := cryptProtectData.Call(uintptr(unsafe.Pointer(newBlob(data))), 0, 0, 0, 0, uiForbidden, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, err
	}
	return out.take(), nil
}

// Unprotect расшифровывает то, что зашифровал Protect.
func Unprotect(data []byte) ([]byte, error) {
	var out blob
	r, _, err := cryptUnprotectData.Call(uintptr(unsafe.Pointer(newBlob(data))), 0, 0, 0, 0, uiForbidden, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, err
	}
	return out.take(), nil
}
