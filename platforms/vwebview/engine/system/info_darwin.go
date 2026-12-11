//go:build darwin && arm64 && !vwvios

package system

import (
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"vwebview/platform/darwin/objc"
)

var secondsSinceInput = sync.OnceValue(func() uintptr {
	return objc.Symbol(objc.Framework("CoreGraphics"), "CGEventSourceSecondsSinceLastEventType")
})

// IdleSeconds — сколько секунд человек не трогал мышь и клавиатуру во всей
// системе.
func IdleSeconds() int {
	fn := secondsSinceInput()
	if fn == 0 {
		return 0
	}
	// kCGEventSourceStateHIDSystemState, kCGAnyInputEventType
	return int(objc.Call(fn, 1, uint32(0xFFFFFFFF)).Float())
}

// OSVersion — версия macOS: 14.5.1 — Major 14, Minor 5, Build 1 (номер
// исправления; сборка вида 23F79 числом не бывает).
func OSVersion() Version {
	s, err := syscall.Sysctl("kern.osproductversion")
	if err != nil {
		return Version{}
	}
	var n [3]int
	for i, part := range strings.SplitN(s, ".", 3) {
		n[i], _ = strconv.Atoi(part)
	}
	return Version{Major: n[0], Minor: n[1], Build: n[2]}
}

// WaitProcess ждёт выхода процесса не дольше timeoutMs (0xFFFFFFFF — без
// срока). true — вышел или его уже нет.
func WaitProcess(pid int, timeoutMs uint32) bool {
	kq, err := syscall.Kqueue()
	if err != nil {
		return syscall.Kill(pid, 0) == syscall.ESRCH
	}
	defer syscall.Close(kq)

	change := []syscall.Kevent_t{{
		Ident:  uint64(pid),
		Filter: syscall.EVFILT_PROC,
		Flags:  syscall.EV_ADD | syscall.EV_ONESHOT,
		Fflags: syscall.NOTE_EXIT,
	}}
	var timeout *syscall.Timespec
	if timeoutMs != 0xFFFFFFFF {
		ts := syscall.NsecToTimespec(int64(time.Duration(timeoutMs) * time.Millisecond))
		timeout = &ts
	}
	events := make([]syscall.Kevent_t, 1)
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		n, err := syscall.Kevent(kq, change, events, timeout)
		switch {
		case err == syscall.ESRCH:
			return true
		case err == syscall.EINTR:
			change = nil
			if timeout != nil {
				left := time.Until(deadline)
				if left <= 0 {
					return false
				}
				ts := syscall.NsecToTimespec(int64(left))
				timeout = &ts
			}
			continue
		case err != nil:
			return syscall.Kill(pid, 0) == syscall.ESRCH
		}
		if n > 0 && events[0].Flags&syscall.EV_ERROR != 0 {
			return syscall.Errno(events[0].Data) == syscall.ESRCH
		}
		return n > 0
	}
}
