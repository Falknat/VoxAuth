//go:build darwin && arm64 && !vwvios

package system

import (
	"path/filepath"
	"strings"

	"vwebview/platform/darwin/objc"
)

const (
	alertCritical    = 2 // NSAlertStyleCritical
	alertFirstButton = 1000
	modalOK          = 1
)

// onMain — диалоги AppKit живут только на главном потоке. С другой горутины
// диалог ждёт, пока его возьмёт цикл приложения (App.Run).
func onMain(fn func()) {
	objc.Framework("AppKit")
	objc.Main(func() {
		app := objc.Class("NSApplication").Get("sharedApplication")
		app.Send("activateIgnoringOtherApps:", true)
		fn()
	})
}

func russian() bool {
	langs := objc.Items(objc.Class("NSLocale").Get("preferredLanguages"))
	return len(langs) > 0 && strings.HasPrefix(objc.GoStr(langs[0]), "ru")
}

// Ask — системный вопрос «да / нет» со значком ошибки. owner в macOS не
// нужен: вопрос модален для всего приложения.
func Ask(owner uintptr, title, text string) (yes bool) {
	onMain(func() {
		alert := objc.New("NSAlert")
		defer alert.Release()
		alert.Send("setAlertStyle:", alertCritical)
		alert.Send("setMessageText:", title)
		alert.Send("setInformativeText:", text)
		if russian() {
			alert.Send("addButtonWithTitle:", "Да")
			alert.Send("addButtonWithTitle:", "Нет")
		} else {
			alert.Send("addButtonWithTitle:", "Yes")
			alert.Send("addButtonWithTitle:", "No")
		}
		yes = alert.Int("runModal") == alertFirstButton
	})
	return yes
}

// SaveFile — системный диалог «сохранить как». Путь и true, если человек
// выбрал место.
func SaveFile(opts SaveOptions) (path string, ok bool) {
	onMain(func() {
		panel := objc.Class("NSSavePanel").Get("savePanel")
		if opts.Title != "" {
			panel.Send("setTitle:", opts.Title)
			panel.Send("setMessage:", opts.Title)
		}
		if opts.Name != "" {
			panel.Send("setNameFieldStringValue:", opts.Name)
		}
		if exts := extensions(opts.Filters); len(exts) > 0 {
			list := make([]objc.ID, len(exts))
			for i, e := range exts {
				list[i] = objc.Str(e)
			}
			panel.Send("setAllowedFileTypes:", objc.Array(list...))
			panel.Send("setAllowsOtherFileTypes:", true)
		}
		panel.Send("setCanCreateDirectories:", true)
		if panel.Int("runModal") != modalOK {
			return
		}
		path = objc.GoStr(panel.Get("URL").Get("path"))
		ok = path != ""
	})
	if ok && opts.DefaultExt != "" && filepath.Ext(path) == "" {
		path += "." + strings.TrimPrefix(opts.DefaultExt, ".")
	}
	return path, ok
}

// extensions — расширения из масок фильтров («*.png;*.jpg»). Маска «*» или
// «*.*» — любые файлы, тогда ограничений нет.
func extensions(filters []Filter) []string {
	var out []string
	for _, f := range filters {
		for _, p := range strings.Split(f.Pattern, ";") {
			p = strings.TrimSpace(p)
			if p == "*" || p == "*.*" {
				return nil
			}
			if ext := strings.TrimPrefix(p, "*."); ext != p && ext != "" {
				out = append(out, ext)
			}
		}
	}
	return out
}
