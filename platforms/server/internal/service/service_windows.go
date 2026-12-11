package service

import (
	"fmt"
	"os/exec"
	"strings"
)

func installed() bool {
	return exec.Command("schtasks", "/query", "/tn", Name).Run() == nil
}

// Start — задание планировщика «при старте системы» от SYSTEM, и сразу запуск. Нужна
// командная строка администратора.
func Start(args []string) error {
	exe, dir, err := self()
	if err != nil {
		return err
	}
	tr := `"` + exe + `"`
	for _, a := range args {
		tr += ` "` + a + `"`
	}
	if err := run("schtasks", "/create", "/tn", Name, "/tr", tr, "/sc", "onstart", "/ru", "SYSTEM",
		"/rl", "highest", "/f"); err != nil {
		return err
	}
	// без ограничения в 72 часа, которое планировщик ставит заданиям по умолчанию
	_ = exec.Command("powershell", "-NoProfile", "-Command",
		"$s = New-ScheduledTaskSettingsSet -ExecutionTimeLimit 0 -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1); "+
			"Set-ScheduledTask -TaskName '"+Name+"' -Settings $s | Out-Null").Run()
	if err := run("schtasks", "/run", "/tn", Name); err != nil {
		return err
	}
	fmt.Printf("✓ Служба %s установлена и запущена (планировщик заданий)\n  Dir: %s\n", Name, dir)
	return nil
}

// Stop — остановить и удалить задание. Файлы сервера не трогаются.
func Stop() error {
	if !installed() {
		fmt.Printf("● %s не установлен\n", Name)
		return nil
	}
	_ = exec.Command("schtasks", "/end", "/tn", Name).Run()
	if err := run("schtasks", "/delete", "/tn", Name, "/f"); err != nil {
		return err
	}
	fmt.Printf("✓ %s остановлен, служба удалена\n", Name)
	return nil
}

// Restart — остановить и снова запустить задание.
func Restart() error {
	if !installed() {
		return fmt.Errorf("%s не установлен (сначала --start)", Name)
	}
	_ = exec.Command("schtasks", "/end", "/tn", Name).Run()
	if err := run("schtasks", "/run", "/tn", Name); err != nil {
		return fmt.Errorf("запуск: %s", strings.TrimSpace(err.Error()))
	}
	fmt.Printf("✓ %s перезапущен\n", Name)
	return nil
}
