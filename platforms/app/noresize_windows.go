//go:build windows && !vauthandroid

package main

import (
	"syscall"

	"vwebview"
)

// Окно Shaped ловит края само (WM_NCHITTEST): у края — стрелки и растягивание. Fixed здесь не
// годится — с ним пропадает Shaped и прозрачные углы, — поэтому края гасит подкласс окна:
// ответ «край» становится «содержимым», стрелок нет и тянуть не за что.

const (
	wmNCHitTest   = 0x0084
	htClient      = 1
	htLeft        = 10
	htBottomRight = 17
	subclassID    = 0x7641 // 'vA'
)

var (
	comctl32          = syscall.NewLazyDLL("comctl32.dll")
	setWindowSubclass = comctl32.NewProc("SetWindowSubclass")
	defSubclassProc   = comctl32.NewProc("DefSubclassProc")

	noResizeProc = syscall.NewCallback(func(hwnd, msg, wparam, lparam, _, _ uintptr) uintptr {
		r, _, _ := defSubclassProc.Call(hwnd, msg, wparam, lparam)
		// HTLEFT…HTBOTTOMRIGHT — края и углы
		if msg == wmNCHitTest && r >= htLeft && r <= htBottomRight {
			return htClient
		}
		return r
	})
)

// noResize — окно без растягивания за края. Подкласс ставится только из потока окна.
func noResize(vw *vwebview.App, w *vwebview.Window) {
	vw.Dispatch(func() {
		if hwnd := w.Native(); hwnd != 0 {
			setWindowSubclass.Call(hwnd, noResizeProc, subclassID, 0)
		}
	})
}
