//go:build linux && (amd64 || arm64)

package system

import (
	"os"
	"os/exec"
	"path/filepath"
)

// OpenURL открывает адрес в программе по умолчанию (xdg-open).
func OpenURL(url string) error { return xdgOpen(url) }

// Reveal показывает файл в файловом менеджере. Выделить его xdg-open не умеет —
// открывается папка с ним.
func Reveal(path string) error {
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		path = filepath.Dir(path)
	}
	return xdgOpen(path)
}

func xdgOpen(target string) error {
	cmd := exec.Command("xdg-open", target)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
