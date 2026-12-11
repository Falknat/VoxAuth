package main

import (
	"os"
	"path/filepath"

	"vauth-app/core"

	"vwebview"
	"vwebview/engine/system"
)

const platform = "windows"

// appDir — папка exe: data/ рядом с ним, папку можно переносить целиком.
func appDir() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return ".", nil
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Dir(p), nil
}

func noRuntime() {
	if system.Ask(0, title, core.T("Для окна vAuth нужен Microsoft Edge WebView2 Runtime — в системе его нет.\n\nОткрыть страницу загрузки?")) {
		system.OpenURL(vwebview.RuntimeSetupURL)
	}
}

// inDock, quitHides — macOS: у окна в трее нет значка в панели задач и так.
func inDock(*vwebview.App, bool) {}
func quitHides()                 {}

// noWindow — окно не открылось: почти всегда это сломанный движок WebView2, его и предложить
// переставить.
func noWindow(err error) {
	if system.Ask(0, title, core.T("Не удалось открыть окно vAuth:\n"+err.Error()+"\n\nОткрыть страницу загрузки WebView2 Runtime?")) {
		system.OpenURL(vwebview.RuntimeSetupURL)
	}
}
