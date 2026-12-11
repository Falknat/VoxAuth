//go:build linux && (amd64 || arm64)

package system

import (
	"encoding/json"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vwebview/engine/domain"
)

// IdleSeconds — общего способа узнать простой всей системы в Linux нет (X11 и
// каждый композитор Wayland — свой): 0, простой считает само приложение.
func IdleSeconds() int { return 0 }

// OSVersion — версия ядра: 6.8.12 — Major 6, Minor 8, Build 12.
func OSVersion() Version {
	var u syscall.Utsname
	if syscall.Uname(&u) != nil {
		return Version{}
	}
	var b strings.Builder
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		b.WriteByte(byte(c))
	}
	var v [3]int
	for i, part := range strings.SplitN(b.String(), ".", 3) {
		end := 0
		for end < len(part) && part[end] >= '0' && part[end] <= '9' {
			end++
		}
		v[i], _ = strconv.Atoi(part[:end])
	}
	return Version{Major: v[0], Minor: v[1], Build: v[2]}
}

// WaitProcess ждёт выхода процесса не дольше timeoutMs (0xFFFFFFFF — без
// срока). true — вышел или его уже нет.
func WaitProcess(pid int, timeoutMs uint32) bool {
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
		if timeoutMs != 0xFFFFFFFF && time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Остального в Linux пока нет.

func RegisterScheme(string, string) error      { return domain.ErrUnsupported }
func UnregisterScheme(string) error            { return domain.ErrUnsupported }
func PrivacyStatus(string) string              { return PrivacyUnknown }
func RequestNotifications() string             { return PrivacyUnknown }
func Notify(string, string, string) error      { return domain.ErrUnsupported }
func WatchNotifications(func(json.RawMessage)) {}
func SetBadge(int)                             {}
func RemoveDelivered([]string)                 {}
func OpenPrivacySettings(string) error         { return domain.ErrUnsupported }
