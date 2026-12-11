//go:build !vauthandroid

package main

import "os/exec"

// notifySound — звук сообщения из звуковой темы рабочего стола (libcanberra); нет её — тишина.
func notifySound() {
	cmd := exec.Command("canberra-gtk-play", "-i", "message-new-instant")
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
