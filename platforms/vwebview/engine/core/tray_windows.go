//go:build windows

package core

import (
	"image"
	"syscall"
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/windows/w32"
)

// Tray — значок в области уведомлений.
type Tray struct {
	app     *App
	id      uint32
	hicon   uintptr
	tooltip string
	opts    TrayOptions
	added   bool
	removed bool
}

// NewTray добавляет значок.
func (a *App) NewTray(opts TrayOptions) (*Tray, error) {
	var t *Tray
	if !a.sync(func() {
		a.trayID++
		t = &Tray{app: a, id: a.trayID, opts: opts, tooltip: opts.Tooltip}
		t.hicon = t.makeIcon(opts.Icon)
		a.trays[t.id] = t
		a.track(t, false)
		t.add()
	}) {
		return nil, domain.ErrClosed
	}
	return t, nil
}

func (t *Tray) makeIcon(img image.Image) uintptr {
	dpi, _, _ := w32.GetDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	size, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CXSMICON, dpi)
	return w32.IconFromImage(img, int(size))
}

func (t *Tray) data() w32.NOTIFYICONDATAW {
	nid := w32.NOTIFYICONDATAW{
		Wnd:             t.app.hwnd,
		ID:              t.id,
		Flags:           w32.NIF_MESSAGE | w32.NIF_ICON | w32.NIF_TIP,
		CallbackMessage: msgTray,
		Icon:            t.hicon,
	}
	nid.Size = uint32(unsafe.Sizeof(nid))
	tip, _ := syscall.UTF16FromString(t.tooltip)
	if len(tip) > len(nid.Tip) {
		tip = append(tip[:len(nid.Tip)-1], 0)
	}
	copy(nid.Tip[:], tip)
	return nid
}

func (t *Tray) add() {
	nid := t.data()
	w32.Shell_NotifyIconW.Call(w32.NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
	r, _, _ := w32.Shell_NotifyIconW.Call(w32.NIM_ADD, uintptr(unsafe.Pointer(&nid)))
	t.added = r != 0
}

func (t *Tray) update() {
	if !t.added {
		t.add()
		return
	}
	nid := t.data()
	w32.Shell_NotifyIconW.Call(w32.NIM_MODIFY, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) remove() {
	if t.removed {
		return
	}
	t.removed = true
	if t.added {
		nid := t.data()
		w32.Shell_NotifyIconW.Call(w32.NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
		t.added = false
	}
	w32.FreeIcon(t.hicon)
	t.hicon = 0
	delete(t.app.trays, t.id)
	t.app.untrack(t, false)
}

func (t *Tray) handle(event uint32) {
	switch event {
	case w32.WM_LBUTTONUP:
		if t.opts.OnClick != nil {
			t.opts.OnClick()
		}
	case w32.WM_LBUTTONDBLCLK:
		if t.opts.OnDoubleClick != nil {
			t.opts.OnDoubleClick()
		}
	case w32.WM_RBUTTONUP:
		t.popup()
	}
}

func (t *Tray) popup() {
	items := t.opts.Menu
	if len(items) == 0 {
		return
	}
	menu, _, _ := w32.CreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer w32.DestroyMenu.Call(menu)

	for i, it := range items {
		if it.Separator {
			w32.AppendMenuW.Call(menu, w32.MF_SEPARATOR, 0, 0)
			continue
		}
		flags := uintptr(w32.MF_STRING)
		if it.Disabled {
			flags |= w32.MF_GRAYED
		}
		if it.Checked {
			flags |= w32.MF_CHECKED
		}
		w32.AppendMenuW.Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(w32.Str(it.Label))))
	}

	var pt w32.POINT
	w32.GetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// Без этого меню не закрывается щелчком мимо него.
	w32.SetForegroundWindow.Call(t.app.hwnd)
	cmd, _, _ := w32.TrackPopupMenu.Call(menu, w32.TPM_RETURNCMD|w32.TPM_RIGHTBUTTON|w32.TPM_NONOTIFY,
		uintptr(pt.X), uintptr(pt.Y), 0, t.app.hwnd, 0)
	w32.PostMessageW.Call(t.app.hwnd, w32.WM_NULL, 0, 0)

	if cmd > 0 && int(cmd) <= len(items) {
		if fn := items[cmd-1].OnClick; fn != nil {
			fn()
		}
	}
}

// SetIcon меняет картинку значка.
func (t *Tray) SetIcon(img image.Image) {
	t.app.sync(func() {
		old := t.hicon
		t.hicon = t.makeIcon(img)
		t.update()
		w32.FreeIcon(old)
	})
}

func (t *Tray) SetTooltip(text string) {
	t.app.sync(func() {
		t.tooltip = text
		t.update()
	})
}

func (t *Tray) SetMenu(items []MenuItem) {
	t.app.sync(func() { t.opts.Menu = items })
}

// Remove убирает значок.
func (t *Tray) Remove() { t.app.sync(func() { t.remove() }) }

// Destroy — то же, что Remove: так значок закрывает приложение при выходе.
func (t *Tray) Destroy() { t.Remove() }
