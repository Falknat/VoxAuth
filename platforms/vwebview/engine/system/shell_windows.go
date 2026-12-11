//go:build windows

package system

import (
	"os/exec"
	"syscall"
	"unsafe"
)

var shellExecuteW = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

// OpenURL открывает адрес системным обработчиком (браузер, почта).
func OpenURL(target string) error {
	op, _ := syscall.UTF16PtrFromString("open")
	t, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, err := shellExecuteW.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(t)), 0, 0, 1)
	if r <= 32 {
		return err
	}
	return nil
}

// Reveal открывает папку с файлом и выделяет его в ней.
func Reveal(path string) error {
	if path == "" {
		return nil
	}
	return exec.Command("explorer", "/select,"+path).Start()
}
