// Package service — установка сервера службой системы (--start, --stop, --restart): systemd
// в Linux, launchd в macOS, планировщик заданий в Windows (запуск при старте системы от SYSTEM —
// настоящая служба Windows требует протокола SCM, а это не stdlib).
//
// Start ставит службу с автозапуском и запускает; Stop останавливает и удаляет службу, файлы
// сервера (конфиг, data) не трогает.
package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Name — имя службы.
const Name = "vauth"

func run(args ...string) error {
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

// self — абсолютный путь бинарника и его папка (рабочая папка службы).
func self() (exe, dir string, err error) {
	exe, err = os.Executable()
	if err != nil {
		return "", "", fmt.Errorf("путь к бинарнику: %w", err)
	}
	exe, _ = filepath.Abs(exe)
	return exe, filepath.Dir(exe), nil
}
