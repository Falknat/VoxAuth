//go:build linux && (amd64 || arm64)

package system

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vwebview/platform/linux/ffi"
)

// Диалоги — GTK 3. Он однопоточный: диалог можно показать только с главного
// потока (там же, где у vwebview цикл окон), с других горутин — нет (false).
// До App.New GTK поднимается здесь же.

const (
	gtkDialogModal       = 1
	gtkMessageError      = 3
	gtkButtonsYesNo      = 4
	gtkResponseYes       = -8
	gtkResponseAccept    = -3
	gtkResponseCancel    = -6
	gtkFileChooserSave   = 1
	gtkDialogDestroyWith = 2
)

var gtk = sync.OnceValue(func() (g struct {
	ok                                              bool
	messageNew, secondary, run, destroy, setTitle   uintptr
	eventsPending, iteration, chooserNew, setName   uintptr
	overwrite, getFilename, addFilter, filterNew    uintptr
	filterSetName, filterAddPattern, gfree, present uintptr
}) {
	if ffi.Open("libgtk-3.so.0") == 0 {
		return
	}
	sym := func(name string) uintptr {
		p := ffi.Symbol(0, name)
		if p == 0 {
			g.ok = false
		}
		return p
	}
	g.ok = true
	g.messageNew = sym("gtk_message_dialog_new")
	g.secondary = sym("gtk_message_dialog_format_secondary_text")
	g.run = sym("gtk_dialog_run")
	g.destroy = sym("gtk_widget_destroy")
	g.setTitle = sym("gtk_window_set_title")
	g.present = sym("gtk_window_present")
	g.eventsPending = sym("gtk_events_pending")
	g.iteration = sym("gtk_main_iteration")
	g.chooserNew = sym("gtk_file_chooser_dialog_new")
	g.setName = sym("gtk_file_chooser_set_current_name")
	g.overwrite = sym("gtk_file_chooser_set_do_overwrite_confirmation")
	g.getFilename = sym("gtk_file_chooser_get_filename")
	g.addFilter = sym("gtk_file_chooser_add_filter")
	g.filterNew = sym("gtk_file_filter_new")
	g.filterSetName = sym("gtk_file_filter_set_name")
	g.filterAddPattern = sym("gtk_file_filter_add_pattern")
	g.gfree = sym("g_free")
	initCheck := sym("gtk_init_check")
	if g.ok && !ffi.Call(initCheck, uintptr(0), uintptr(0)).Bool() {
		g.ok = false
	}
	return g
})

// ready — GTK есть и мы на главном потоке.
func ready() bool { return ffi.IsMain() && gtk().ok }

// closeDialog убирает диалог с экрана сразу, а не со следующим кругом цикла окон.
func closeDialog(d uintptr) {
	g := gtk()
	ffi.Call(g.destroy, d)
	for ffi.Call(g.eventsPending).Bool() {
		ffi.Call(g.iteration)
	}
}

// Ask — системный вопрос «да / нет» со значком ошибки. Кнопки подписывает GTK
// на языке системы.
func Ask(owner uintptr, title, text string) bool {
	if !ready() {
		return false
	}
	g := gtk()
	d := ffi.Call(g.messageNew, owner, gtkDialogModal|gtkDialogDestroyWith, gtkMessageError, gtkButtonsYesNo,
		ffi.CStr("%s"), ffi.CStr(title)).R0
	if d == 0 {
		return false
	}
	ffi.Call(g.secondary, d, ffi.CStr("%s"), ffi.CStr(text))
	ffi.Call(g.setTitle, d, ffi.CStr(title))
	ffi.Call(g.present, d)
	yes := int32(ffi.Call(g.run, d).R0) == gtkResponseYes
	closeDialog(d)
	return yes
}

// SaveFile — диалог «сохранить как». Путь и true, если человек выбрал место.
func SaveFile(opts SaveOptions) (string, bool) {
	if !ready() {
		return "", false
	}
	g := gtk()
	ru := russian()
	cancel, save := "_Cancel", "_Save"
	if ru {
		cancel, save = "_Отмена", "_Сохранить"
	}
	d := ffi.Call(g.chooserNew, ffi.CStr(opts.Title), opts.Owner, gtkFileChooserSave,
		ffi.CStr(cancel), gtkResponseCancel, ffi.CStr(save), gtkResponseAccept, uintptr(0)).R0
	if d == 0 {
		return "", false
	}
	ffi.Call(g.overwrite, d, true)
	if opts.Name != "" {
		ffi.Call(g.setName, d, ffi.CStr(opts.Name))
	}
	for _, f := range opts.Filters {
		flt := ffi.Call(g.filterNew).R0
		ffi.Call(g.filterSetName, flt, ffi.CStr(f.Name))
		for _, p := range strings.Split(f.Pattern, ";") {
			if p = strings.TrimSpace(p); p != "" {
				ffi.Call(g.filterAddPattern, flt, ffi.CStr(p))
			}
		}
		// Фильтр переходит диалогу.
		ffi.Call(g.addFilter, d, flt)
	}
	var path string
	if int32(ffi.Call(g.run, d).R0) == gtkResponseAccept {
		if p := ffi.Call(g.getFilename, d).R0; p != 0 {
			path = ffi.GoStr(p)
			ffi.Call(g.gfree, p)
		}
	}
	closeDialog(d)
	if path == "" {
		return "", false
	}
	if filepath.Ext(path) == "" && opts.DefaultExt != "" {
		path += "." + strings.TrimPrefix(opts.DefaultExt, ".")
	}
	return path, true
}

func russian() bool {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return strings.HasPrefix(v, "ru")
		}
	}
	return false
}
