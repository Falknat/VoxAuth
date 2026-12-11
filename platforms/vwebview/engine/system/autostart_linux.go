//go:build linux && (amd64 || arm64)

package system

import (
	"os"
	"path/filepath"
	"strings"
)

// Автозапуск в Linux — файл .desktop в ~/.config/autostart (XDG Autostart): его
// запускают GNOME, KDE, XFCE и прочие столы при входе. Hyprland и другие
// голые композиторы этот каталог сами не читают — там автозапуск в их
// настройках (exec-once).

func autostartPath(name string) (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", fileName(name)+".desktop"), nil
}

// fileName — имя файла: только буквы, цифры, точка, дефис и подчёркивание.
func fileName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, name)
}

// AutostartEnabled — включён ли запуск при входе.
func AutostartEnabled(name string) bool {
	path, err := autostartPath(name)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// SetAutostart включает или выключает запуск при входе. args — ключи, с
// которыми запускать (например --hidden).
func SetAutostart(name string, enabled bool, args ...string) error {
	path, err := autostartPath(name)
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	cmd := make([]string, 0, len(args)+1)
	for _, a := range append([]string{exe}, args...) {
		cmd = append(cmd, execQuote(a))
	}
	var b strings.Builder
	b.WriteString("[Desktop Entry]\nType=Application\nName=")
	b.WriteString(strings.NewReplacer("\n", " ", "\r", " ").Replace(name))
	b.WriteString("\nExec=")
	b.WriteString(strings.Join(cmd, " "))
	b.WriteString("\nTerminal=false\nX-GNOME-Autostart-enabled=true\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// execQuote — аргумент строки Exec: в кавычках, с экранированием по
// Desktop Entry Specification (и % — удвоением).
func execQuote(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if s != "" && !strings.ContainsAny(s, " \t\n\"'\\><~|&;$*?#()`") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`)
	return `"` + r.Replace(s) + `"`
}
