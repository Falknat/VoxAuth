//go:build darwin && arm64 && !vwvios

package core

import (
	"image"
	"sync"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

const (
	statusItemVariable = -1.0 // CGFloat: уходит в d0
	trayIconSize       = 18   // точек: высота строки меню — 22

	eventLeftMouseUp  = 2
	eventRightMouseUp = 4
	maskLeftMouseUp   = 1 << eventLeftMouseUp
	maskRightMouseUp  = 1 << eventRightMouseUp
)

// Значки по их объекту-получателю нажатий. Только главный поток.
var trays = map[objc.ID]*Tray{}

// Tray — значок в строке меню (NSStatusItem).
type Tray struct {
	app     *App
	item    objc.ID
	target  objc.ID
	opts    TrayOptions
	removed bool
}

// NewTray добавляет значок.
func (a *App) NewTray(opts TrayOptions) (*Tray, error) {
	var t *Tray
	if !a.sync(func() {
		defineTrayClass()
		t = &Tray{app: a, opts: opts}
		t.item = objc.Class("NSStatusBar").Get("systemStatusBar").Send("statusItemWithLength:", statusItemVariable).Retain()
		t.target = trayClass.Get("new")
		trays[t.target] = t
		button := t.item.Get("button")
		button.Send("setTarget:", t.target)
		button.Send("setAction:", objc.Sel("vwvClick:"))
		button.Send("sendActionOn:", maskLeftMouseUp|maskRightMouseUp)
		t.setIcon(opts.Icon)
		t.setTooltip(opts.Tooltip)
		a.track(t, false)
	}) {
		return nil, domain.ErrClosed
	}
	return t, nil
}

var (
	trayClassOnce sync.Once
	trayClass     objc.ID
)

func defineTrayClass() {
	trayClassOnce.Do(func() {
		trayClass = objc.Define("VWVTrayTarget", "NSObject", nil, []objc.Method{
			{Sel: "vwvClick:", Types: "v@:@", Fn: func(f *objc.Frame) {
				if t := trays[f.Self()]; t != nil && !t.removed {
					t.click()
				}
			}},
			{Sel: "vwvMenu:", Types: "v@:@", Fn: func(f *objc.Frame) {
				t := trays[f.Self()]
				if t == nil || t.removed {
					return
				}
				i := f.ArgID(0).Int("tag") - 1
				if i >= 0 && i < len(t.opts.Menu) && t.opts.Menu[i].OnClick != nil {
					t.opts.Menu[i].OnClick()
				}
			}},
		})
	})
}

// click — как в Windows: левая кнопка — OnClick, двойной щелчок —
// OnDoubleClick, правая (и Ctrl+щелчок) — меню. Без обработчиков щелчка
// меню открывается и левой кнопкой, как принято в macOS.
func (t *Tray) click() {
	ev := t.app.ns.Get("currentEvent")
	kind := ev.Int("type")
	ctrl := ev.Int("modifierFlags")&modControl != 0
	if kind == eventRightMouseUp || ctrl || (t.opts.OnClick == nil && t.opts.OnDoubleClick == nil) {
		t.popup()
		return
	}
	if ev.Int("clickCount") == 2 {
		if t.opts.OnDoubleClick != nil {
			t.opts.OnDoubleClick()
		}
		return
	}
	if t.opts.OnClick != nil {
		t.opts.OnClick()
	}
}

// popup показывает меню под значком: на время щелчка оно ставится значку,
// иначе значок открывал бы меню на любой щелчок.
func (t *Tray) popup() {
	if len(t.opts.Menu) == 0 {
		return
	}
	menu := newMenu("")
	menu.Send("setAutoenablesItems:", false)
	for i, it := range t.opts.Menu {
		if it.Separator {
			addSeparator(menu)
			continue
		}
		item := menu.Send("addItemWithTitle:action:keyEquivalent:", it.Label, objc.Sel("vwvMenu:"), "")
		item.Send("setTarget:", t.target)
		item.Send("setTag:", i+1)
		item.Send("setEnabled:", !it.Disabled)
		if it.Checked {
			item.Send("setState:", 1) // NSControlStateValueOn
		}
	}
	item := t.item.Retain()
	defer item.Release()
	item.Send("setMenu:", menu)
	item.Get("button").Send("performClick:", nil)
	if !t.removed {
		item.Send("setMenu:", nil)
	}
}

func (t *Tray) setIcon(img image.Image) {
	button := t.item.Get("button")
	if ns := nsImage(img, trayIconSize); ns != 0 {
		button.Send("setImage:", ns)
		button.Send("setTitle:", "")
		return
	}
	// Без картинки значок был бы невидим и некликабелен.
	button.Send("setImage:", nil)
	button.Send("setTitle:", "●")
}

func (t *Tray) setTooltip(text string) {
	t.item.Get("button").Send("setToolTip:", text)
}

func (t *Tray) remove() {
	if t.removed {
		return
	}
	t.removed = true
	objc.Class("NSStatusBar").Get("systemStatusBar").Send("removeStatusItem:", t.item)
	item, target := t.item, t.target
	delete(trays, t.target)
	// Значок может удаляться из своего же щелчка: отпускаем на следующем круге.
	objc.Async(func() { item.Release(); target.Release() })
	t.app.untrack(t, false)
}

// SetIcon меняет картинку значка.
func (t *Tray) SetIcon(img image.Image) {
	t.app.sync(func() {
		if !t.removed {
			t.setIcon(img)
		}
	})
}

func (t *Tray) SetTooltip(text string) {
	t.app.sync(func() {
		if !t.removed {
			t.setTooltip(text)
		}
	})
}

func (t *Tray) SetMenu(items []MenuItem) {
	t.app.sync(func() { t.opts.Menu = items })
}

// Remove убирает значок.
func (t *Tray) Remove() { t.app.sync(t.remove) }

// Destroy — то же, что Remove: так значок закрывает приложение при выходе.
func (t *Tray) Destroy() { t.Remove() }
