//go:build linux && (amd64 || arm64)

package core

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"vwebview/engine/domain"
	"vwebview/platform/linux/ffi"
)

// Значок в трее — AppIndicator (StatusNotifierItem): его показывают KDE, Waybar,
// панели XFCE и GNOME с расширением AppIndicator. Библиотека — системная,
// libayatana-appindicator3 (или старая libappindicator3); нет её — ErrUnsupported.
// Щелчка по значку AppIndicator не сообщает: любой щелчок открывает меню,
// поэтому OnClick и OnDoubleClick здесь не зовутся. Подсказки тоже нет — только
// заголовок. Картинку индикатор берёт файлом PNG из своей папки.

const (
	indicatorCategoryStatus = 0
	indicatorStatusActive   = 1
)

var (
	indNew, indSetStatus, indSetThemePath, indSetIcon uintptr
	indSetTitle, indSetMenu                           uintptr
	gtkMenuNew, gtkMenuItemNew, gtkCheckItemNew       uintptr
	gtkCheckItemSetActive, gtkSeparatorItemNew        uintptr
	gtkMenuShellAppend, gtkWidgetSetSensitive         uintptr

	trayOnce sync.Once
	trayOK   bool
	cbMenu   uintptr

	// Обработчики пунктов меню по номеру (user_data сигнала). Только главный поток.
	menuFns = map[uintptr]func(){}
	menuN   uintptr
)

func loadTray() bool {
	trayOnce.Do(func() {
		if ffi.Open("libayatana-appindicator3.so.1") == 0 && ffi.Open("libappindicator3.so.1") == 0 {
			return
		}
		ok := true
		need := func(p *uintptr, name string) {
			if *p = ffi.Symbol(0, name); *p == 0 {
				ok = false
			}
		}
		need(&indNew, "app_indicator_new")
		need(&indSetStatus, "app_indicator_set_status")
		need(&indSetThemePath, "app_indicator_set_icon_theme_path")
		need(&indSetIcon, "app_indicator_set_icon_full")
		need(&indSetTitle, "app_indicator_set_title")
		need(&indSetMenu, "app_indicator_set_menu")
		need(&gtkMenuNew, "gtk_menu_new")
		need(&gtkMenuItemNew, "gtk_menu_item_new_with_label")
		need(&gtkCheckItemNew, "gtk_check_menu_item_new_with_label")
		need(&gtkCheckItemSetActive, "gtk_check_menu_item_set_active")
		need(&gtkSeparatorItemNew, "gtk_separator_menu_item_new")
		need(&gtkMenuShellAppend, "gtk_menu_shell_append")
		need(&gtkWidgetSetSensitive, "gtk_widget_set_sensitive")
		if !ok {
			return
		}
		cbMenu = ffi.NewCallback(func(f *ffi.Frame) {
			if fn := menuFns[f.X(1)]; fn != nil {
				go fn()
			}
		})
		trayOK = true
	})
	return trayOK
}

// Tray — значок в трее.
type Tray struct {
	app *App
	ind uintptr
	dir string

	// Только главный поток.
	icon    string // файл картинки сейчас
	iconN   int
	fns     []uintptr
	removed bool
}

// NewTray добавляет значок в трей.
func (a *App) NewTray(opts TrayOptions) (*Tray, error) {
	var (
		t   *Tray
		err error
	)
	if !a.sync(func() { t, err = a.newTray(opts) }) {
		return nil, domain.ErrClosed
	}
	return t, err
}

func (a *App) newTray(opts TrayOptions) (*Tray, error) {
	if !loadTray() {
		return nil, domain.ErrUnsupported
	}
	dir := a.opts.DataDir
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, a.opts.ID)
	}
	dir = filepath.Join(dir, "tray")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	id := a.opts.ID
	if id == "" {
		id = filepath.Base(os.Args[0])
	}
	t := &Tray{app: a, dir: dir}
	// Индикатор без картинки не показывается: сначала файл, потом он сам.
	name := t.writeIcon(opts.Icon)
	t.ind = call(indNew, cstr(id), cstr(name), indicatorCategoryStatus).R0
	if t.ind == 0 {
		return nil, domain.ErrUnsupported
	}
	call(indSetThemePath, t.ind, cstr(dir))
	call(indSetIcon, t.ind, cstr(name), cstr(opts.Tooltip))
	call(indSetTitle, t.ind, cstr(opts.Tooltip))
	t.setMenu(opts.Menu)
	call(indSetStatus, t.ind, indicatorStatusActive)
	a.track(t, false)
	return t, nil
}

// writeIcon пишет картинку новым файлом и отдаёт его имя без .png: то же имя
// индикатор считает той же картинкой и не перечитывает.
func (t *Tray) writeIcon(img image.Image) string {
	var buf bytes.Buffer
	if img == nil || png.Encode(&buf, img) != nil {
		return "image-missing"
	}
	t.iconN++
	name := fmt.Sprintf("tray-%d-%d", os.Getpid(), t.iconN)
	path := filepath.Join(t.dir, name+".png")
	if os.WriteFile(path, buf.Bytes(), 0o644) != nil {
		return "image-missing"
	}
	if t.icon != "" {
		os.Remove(t.icon)
	}
	t.icon = path
	return name
}

func (t *Tray) setMenu(items []MenuItem) {
	for _, n := range t.fns {
		delete(menuFns, n)
	}
	t.fns = t.fns[:0]
	menu := call(gtkMenuNew).R0
	for _, it := range items {
		var item uintptr
		switch {
		case it.Separator:
			item = call(gtkSeparatorItemNew).R0
		case it.Checked:
			item = call(gtkCheckItemNew, cstr(strings.ReplaceAll(it.Label, "_", "__"))).R0
			call(gtkCheckItemSetActive, item, true)
		default:
			item = call(gtkMenuItemNew, cstr(it.Label)).R0
		}
		if it.Disabled {
			call(gtkWidgetSetSensitive, item, false)
		}
		// После set_active: он сам шлёт activate.
		if it.OnClick != nil && !it.Separator {
			menuN++
			menuFns[menuN] = it.OnClick
			t.fns = append(t.fns, menuN)
			connect(item, "activate", cbMenu, menuN)
		}
		call(gtkMenuShellAppend, menu, item)
	}
	call(gtkWidgetShowAll, menu)
	call(indSetMenu, t.ind, menu)
}

func (t *Tray) do(fn func()) {
	t.app.sync(func() {
		if !t.removed {
			fn()
		}
	})
}

func (t *Tray) SetIcon(img image.Image) {
	t.do(func() {
		name := t.writeIcon(img)
		call(indSetIcon, t.ind, cstr(name), uintptr(0))
	})
}

func (t *Tray) SetTooltip(text string) {
	t.do(func() { call(indSetTitle, t.ind, cstr(text)) })
}

func (t *Tray) SetMenu(items []MenuItem) { t.do(func() { t.setMenu(items) }) }

// Remove убирает значок.
func (t *Tray) Remove() { t.app.sync(t.Destroy) }

// Destroy — только главный поток (closeAll); снаружи — Remove.
func (t *Tray) Destroy() {
	if t.removed {
		return
	}
	t.removed = true
	for _, n := range t.fns {
		delete(menuFns, n)
	}
	t.fns = nil
	call(gObjectUnref, t.ind)
	if t.icon != "" {
		os.Remove(t.icon)
	}
	t.app.untrack(t, false)
}
