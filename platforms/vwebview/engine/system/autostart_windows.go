//go:build windows

package system

import (
	"os"

	"vwebview/platform/windows/w32"
)

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

// AutostartEnabled — включён ли запуск. Учитывает и выключение из диспетчера задач:
// Windows помечает его отдельно и запись Run не трогает.
func AutostartEnabled(name string) bool {
	if _, ok := w32.RegReadString(runKey, name); !ok {
		return false
	}
	if raw, _, ok := w32.RegRead(approvedKey, name); ok && len(raw) > 0 && raw[0]&1 == 1 {
		return false
	}
	return true
}

// SetAutostart включает или выключает запуск. args — ключи, с которыми запускать
// (например --hidden).
func SetAutostart(name string, enabled bool, args ...string) error {
	key, err := w32.RegCreate(runKey)
	if err != nil {
		return err
	}
	defer key.Close()

	if !enabled {
		key.Delete(name)
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	command := `"` + exe + `"`
	for _, a := range args {
		command += " " + a
	}
	if err := key.SetString(name, command); err != nil {
		return err
	}
	// Снятую в диспетчере задач отметку возвращаем: человек включил сам.
	if approved, err := w32.RegCreate(approvedKey); err == nil {
		approved.SetBinary(name, append([]byte{2}, make([]byte, 11)...))
		approved.Close()
	}
	return nil
}
