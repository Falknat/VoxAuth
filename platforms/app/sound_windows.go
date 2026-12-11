//go:build !vauthandroid

package main

import (
	"syscall"
	"unsafe"
)

var playSound = syscall.NewLazyDLL("winmm.dll").NewProc("PlaySoundW")

// notifySound — звук уведомления из звуковой схемы Windows: выключен в системе — тишина.
func notifySound() {
	const sndAsync, sndNoDefault, sndAlias, sndSystem = 0x1, 0x2, 0x10000, 0x200000
	name, _ := syscall.UTF16PtrFromString("Notification.SMS")
	playSound.Call(uintptr(unsafe.Pointer(name)), 0, sndAsync|sndNoDefault|sndAlias|sndSystem)
}
