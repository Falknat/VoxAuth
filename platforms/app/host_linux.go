//go:build !vauthandroid

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"vauth-app/core"

	"vwebview"
	"vwebview/engine/system"
)

const platform = "linux"

// appDir — data/ рядом с программой, как в Windows; писать туда нельзя (/opt, /usr/bin) —
// $XDG_DATA_HOME/vAuth (обычно ~/.local/share/vAuth).
func appDir() (string, error) {
	if near := exeDir(); near != "" && writable(near) {
		return near, nil
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(base, title)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("не создать папку %s: %w", dir, err)
	}
	return dir, nil
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".vauth-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

func exeDir() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Dir(p)
}

// inDock, quitHides — macOS: у окна в трее нет значка в панели задач и так.
func inDock(*vwebview.App, bool) {}
func quitHides()                 {}

// noRuntime — нет WebKitGTK (или GTK 3).
func noRuntime() {
	msg := core.T("Не найден WebKitGTK: установите пакет webkit2gtk-4.1 (Arch: webkit2gtk-4.1, Debian и Ubuntu: libwebkit2gtk-4.1-0, Fedora: webkit2gtk4.1).")
	fmt.Fprintln(os.Stderr, msg)
	system.Ask(0, title, msg)
}

func noWindow(err error) {
	fmt.Fprintln(os.Stderr, "vAuth:", err)
	system.Ask(0, title, core.T("Не удалось открыть окно vAuth:\n"+err.Error()))
}
