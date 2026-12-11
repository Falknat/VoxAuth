//go:build darwin && !vwvios

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"vauth-app/core"

	"vwebview"
	"vwebview/engine/system"
	"vwebview/platform/darwin/objc"
)

const platform = "macos"

// appDir — ~/Library/Application Support/vAuth (data/ в ней): vAuth.app можно класть куда угодно
// и запускать хоть из временной копии macOS — внутрь бандла и рядом с ним не пишем.
func appDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Library", "Application Support", title)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("не создать папку %s: %w", dir, err)
	}
	return dir, nil
}

// noRuntime — WebKit — часть системы; не загрузился — значит, macOS старше 12.
func noRuntime() {
	system.Ask(0, title, core.T("Не удалось загрузить WebKit: vAuth нужен macOS 12 или новее на Apple Silicon."))
}

func noWindow(err error) {
	system.Ask(0, title, core.T("Не удалось открыть окно vAuth:\n"+err.Error()))
}

// inDock — значок в Dock. Окно в трее убирает и его — программа остаётся только в строке меню,
// как программы строки меню; показ окна возвращает. Не с главного потока — через очередь vw:
// в ней же следом идут Show и Focus окна, значок появится до них.
func inDock(vw *vwebview.App, on bool) {
	policy := 1 // NSApplicationActivationPolicyAccessory
	if on {
		policy = 0 // NSApplicationActivationPolicyRegular
	}
	set := func() {
		objc.Pool(func() { objc.Class("NSApplication").Get("sharedApplication").Send("setActivationPolicy:", policy) })
	}
	if objc.IsMain() {
		set()
	} else if vw != nil {
		vw.Dispatch(set)
	}
}

// quitHides — Cmd+Q и «Завершить» в меню программы прячут окно в трей, как крестик (performClose:
// окна зовёт OnClose); выйти — «Выход» в меню значка. С главного потока, до Run.
func quitHides() {
	objc.Pool(func() {
		bar := objc.Class("NSApplication").Get("sharedApplication").Get("mainMenu")
		if bar == 0 || bar.Int("numberOfItems") == 0 {
			return
		}
		menu := bar.Send("itemAtIndex:", 0).Get("submenu")
		if menu == 0 {
			return
		}
		i := menu.Int("indexOfItemWithTarget:andAction:", nil, objc.Sel("terminate:"))
		if i < 0 {
			return
		}
		item := menu.Send("itemAtIndex:", i)
		item.Send("setTitle:", core.T("Убрать в строку меню"))
		item.Send("setAction:", objc.Sel("performClose:"))
	})
}
