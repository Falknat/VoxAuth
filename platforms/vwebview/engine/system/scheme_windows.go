//go:build windows

package system

import (
	"os"

	"vwebview/platform/windows/w32"
)

// RegisterScheme регистрирует схему за текущим exe. Уже зарегистрированную за ним же
// не трогает.
func RegisterScheme(scheme, description string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	base := `Software\Classes\` + scheme
	command := `"` + exe + `" "%1"`
	if current, _ := w32.RegReadString(base+`\shell\open\command`, ""); current == command {
		return nil
	}

	root, err := w32.RegCreate(base)
	if err != nil {
		return err
	}
	root.SetString("", "URL:"+description)
	root.SetString("URL Protocol", "")
	root.Close()

	if icon, err := w32.RegCreate(base + `\DefaultIcon`); err == nil {
		icon.SetString("", `"`+exe+`",0`)
		icon.Close()
	}
	cmd, err := w32.RegCreate(base + `\shell\open\command`)
	if err != nil {
		return err
	}
	defer cmd.Close()
	return cmd.SetString("", command)
}

// UnregisterScheme убирает регистрацию схемы.
func UnregisterScheme(scheme string) error {
	classes, err := w32.RegCreate(`Software\Classes`)
	if err != nil {
		return err
	}
	defer classes.Close()
	return classes.DeleteTree(scheme)
}
