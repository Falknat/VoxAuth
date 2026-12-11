//go:build windows

package system

import (
	"syscall"
	"unsafe"
)

var (
	getLastInputInfo = syscall.NewLazyDLL("user32.dll").NewProc("GetLastInputInfo")
	getTickCount     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetTickCount")
	openProcess      = syscall.NewLazyDLL("kernel32.dll").NewProc("OpenProcess")
	rtlGetVersion    = syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")
)

// IdleSeconds — сколько секунд человек не трогал мышь и клавиатуру во всей
// системе, а не только в окне приложения.
func IdleSeconds() int {
	last := struct{ Size, Time uint32 }{Size: 8}
	if r, _, _ := getLastInputInfo.Call(uintptr(unsafe.Pointer(&last))); r == 0 {
		return 0
	}
	now, _, _ := getTickCount.Call()
	// Счётчик переполняется раз в 49 суток; вычитание без знака переживает это.
	return int((uint32(now) - last.Time) / 1000)
}

// OSVersion — настоящая версия Windows, без совместимых подмен.
func OSVersion() Version {
	var v struct {
		Size, Major, Minor, Build, Platform uint32
		CSD                                 [128]uint16
	}
	v.Size = uint32(unsafe.Sizeof(v))
	rtlGetVersion.Call(uintptr(unsafe.Pointer(&v)))
	return Version{Major: int(v.Major), Minor: int(v.Minor), Build: int(v.Build)}
}

// WaitProcess ждёт выхода процесса не дольше timeoutMs. true — вышел или его
// уже нет.
func WaitProcess(pid int, timeoutMs uint32) bool {
	const synchronize = 0x00100000
	h, _, _ := openProcess.Call(synchronize, 0, uintptr(pid))
	if h == 0 {
		return true
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	r, _ := syscall.WaitForSingleObject(syscall.Handle(h), timeoutMs)
	return r != syscall.WAIT_TIMEOUT
}
