package service

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

var unitPath = "/etc/systemd/system/" + Name + ".service"

func isActive() bool {
	return exec.Command("systemctl", "is-active", "--quiet", Name).Run() == nil
}

func installed() bool {
	_, err := os.Stat(unitPath)
	return err == nil
}

// Start — записать unit, включить автозапуск, запустить. args — аргументы запуска сервера
// (--config путь), как их передали --start.
func Start(args []string) error {
	if isActive() {
		fmt.Printf("● %s уже запущен\n", Name)
		return nil
	}
	exe, dir, err := self()
	if err != nil {
		return err
	}
	cmd := strconv.Quote(exe)
	for _, a := range args {
		cmd += " " + strconv.Quote(a)
	}
	unit := fmt.Sprintf(`[Unit]
Description=vAuth server
After=network.target

[Service]
Type=simple
WorkingDirectory=%s
ExecStart=%s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
`, dir, cmd)
	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("запись unit-файла: %w", err)
	}
	for _, a := range [][]string{
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", Name},
		{"systemctl", "start", Name},
	} {
		if err := run(a...); err != nil {
			return err
		}
	}
	fmt.Printf("✓ Служба %s установлена и запущена\n  Unit: %s\n  Dir:  %s\n", Name, unitPath, dir)
	return nil
}

// Stop — остановить, отключить автозапуск, удалить unit. Файлы сервера не трогаются.
func Stop() error {
	if !installed() {
		fmt.Printf("● %s не установлен\n", Name)
		return nil
	}
	_ = exec.Command("systemctl", "stop", Name).Run()
	_ = exec.Command("systemctl", "disable", Name).Run()
	_ = exec.Command("systemctl", "reset-failed", Name).Run()
	if err := os.Remove(unitPath); err != nil {
		return fmt.Errorf("удаление unit-файла: %w", err)
	}
	_ = exec.Command("systemctl", "daemon-reload").Run()
	fmt.Printf("✓ %s остановлен, служба удалена\n", Name)
	return nil
}

// Restart — перезапуск службы.
func Restart() error {
	if !installed() {
		return fmt.Errorf("%s не установлен (сначала --start)", Name)
	}
	if err := run("systemctl", "restart", Name); err != nil {
		return err
	}
	fmt.Printf("✓ %s перезапущен\n", Name)
	return nil
}
