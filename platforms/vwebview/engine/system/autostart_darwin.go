//go:build darwin && arm64 && !vwvios

package system

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"

	"vwebview/platform/darwin/objc"
)

// Автозапуск в macOS — агент launchd пользователя: plist в
// ~/Library/LaunchAgents, его запускают при входе в систему. macOS 13+
// показывает его в «Объекты входа» как фоновый объект приложения.

func agentPath(name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel(name)+".plist"), nil
}

// agentLabel — имя агента: только буквы, цифры, точка, дефис и подчёркивание.
func agentLabel(name string) string {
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
	path, err := agentPath(name)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// SetAutostart включает или выключает запуск при входе. args — ключи, с
// которыми запускать (например --hidden).
func SetAutostart(name string, enabled bool, args ...string) error {
	path, err := agentPath(name)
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

	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>`)
	xml.EscapeText(&b, []byte(agentLabel(name)))
	b.WriteString("</string>\n\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append([]string{exe}, args...) {
		b.WriteString("\t\t<string>")
		xml.EscapeText(&b, []byte(a))
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</array>\n\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>\n")
	b.WriteString("\t<key>ProcessType</key>\n\t<string>Interactive</string>\n")
	if id := bundleID(); id != "" {
		// Так «Объекты входа» показывают имя и значок приложения.
		b.WriteString("\t<key>AssociatedBundleIdentifiers</key>\n\t<array>\n\t\t<string>")
		xml.EscapeText(&b, []byte(id))
		b.WriteString("</string>\n\t</array>\n")
	}
	b.WriteString("</dict>\n</plist>\n")

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

func bundleID() (id string) {
	objc.Pool(func() {
		id = objc.GoStr(objc.Class("NSBundle").Get("mainBundle").Get("bundleIdentifier"))
	})
	return id
}
