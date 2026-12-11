package service

import (
	"fmt"
	"html"
	"os"
	"os/exec"
)

const label = "ru.voxsel." + Name

var plistPath = "/Library/LaunchDaemons/" + label + ".plist"

func installed() bool {
	_, err := os.Stat(plistPath)
	return err == nil
}

// Start — LaunchDaemon с автозапуском и перезапуском при падении. Нужен sudo.
func Start(args []string) error {
	if installed() {
		fmt.Printf("● %s уже установлен\n", Name)
		return nil
	}
	exe, dir, err := self()
	if err != nil {
		return err
	}
	prog := "<string>" + html.EscapeString(exe) + "</string>"
	for _, a := range args {
		prog += "<string>" + html.EscapeString(a) + "</string>"
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array>%s</array>
<key>WorkingDirectory</key><string>%s</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
`, label, prog, html.EscapeString(dir))
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return fmt.Errorf("запись plist: %w", err)
	}
	if err := run("launchctl", "load", "-w", plistPath); err != nil {
		return err
	}
	fmt.Printf("✓ Служба %s установлена и запущена\n  Plist: %s\n  Dir:   %s\n", Name, plistPath, dir)
	return nil
}

// Stop — выгрузить и удалить LaunchDaemon. Файлы сервера не трогаются.
func Stop() error {
	if !installed() {
		fmt.Printf("● %s не установлен\n", Name)
		return nil
	}
	_ = exec.Command("launchctl", "unload", "-w", plistPath).Run()
	if err := os.Remove(plistPath); err != nil {
		return fmt.Errorf("удаление plist: %w", err)
	}
	fmt.Printf("✓ %s остановлен, служба удалена\n", Name)
	return nil
}

// Restart — перезапуск службы.
func Restart() error {
	if !installed() {
		return fmt.Errorf("%s не установлен (сначала --start)", Name)
	}
	if err := run("launchctl", "kickstart", "-k", "system/"+label); err != nil {
		return err
	}
	fmt.Printf("✓ %s перезапущен\n", Name)
	return nil
}
