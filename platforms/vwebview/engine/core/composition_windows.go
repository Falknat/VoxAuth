//go:build windows

package core

import (
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
	"vwebview/platform/windows/webview2"
)

// Окно, форму которого рисует страница (WindowOptions.Shaped). У окна нет своего растрового
// буфера (WS_EX_NOREDIRECTIONBITMAP): на экране только визуальный слой DirectComposition, в
// который движок выводит страницу со своей прозрачностью — так углы с border-radius выходят
// сглаженными, а не обрезанными по маске окна. Дочернего окна движка нет, поэтому мышь окно
// передаёт движку само (SendMouseInput), курсор берёт у него же; клавиатура и фокус — как
// обычно. Системной рамки нет: края тянутся проверкой точки (WM_NCHITTEST).

type shapeState struct {
	dcomp  *com.Object // IDCompositionDevice
	target *com.Object // IDCompositionTarget
	visual *com.Object // IDCompositionVisual — корень, в него выводит движок
	comp   *com.Object // ICoreWebView2CompositionController
	cursor uintptr
	// inside — мышь над окном, ждём WM_MOUSELEAVE (TrackMouseEvent)
	inside bool
}

func (w *Window) shaped() bool {
	return w.opts.Frameless && !w.opts.Fixed && !w.child && w.opts.Shaped
}

// composed — страница идёт через визуальный слой (движок поддержал режим).
func (w *Window) composed() bool {
	return w.shape != nil && w.shape.comp != nil
}

// shapeWindow — вид окна без системной рамки: без скругления, контура и тени Windows 11 (их
// рисует страница), без отрисовки неклиентской области вовсе — иначе DWM дал бы
// прямоугольную тень вокруг прозрачных углов.
func (w *Window) shapeWindow() {
	policy := uint32(w32.DWMNCRP_DISABLED)
	corner, border := uint32(w32.DWMWCP_DONOTROUND), uint32(w32.DWMWA_COLOR_NONE)
	w32.DwmSetWindowAttribute.Call(w.hwnd, w32.DWMWA_NCRENDERING_POLICY, uintptr(unsafe.Pointer(&policy)), 4)
	w32.DwmSetWindowAttribute.Call(w.hwnd, w32.DWMWA_WINDOW_CORNER_PREFERENCE, uintptr(unsafe.Pointer(&corner)), 4)
	w32.DwmSetWindowAttribute.Call(w.hwnd, w32.DWMWA_BORDER_COLOR, uintptr(unsafe.Pointer(&border)), 4)
}

// startComposition — устройство DirectComposition, цель на окне и корневой визуальный слой.
func (w *Window) startComposition() error {
	if err := w32.DCompositionCreateDevice2.Find(); err != nil {
		return err
	}
	s := &shapeState{}
	hr, _, _ := w32.DCompositionCreateDevice2.Call(0, uintptr(unsafe.Pointer(&webview2.IIDDCompositionDevice)), uintptr(unsafe.Pointer(&s.dcomp)))
	if com.Failed(hr) || s.dcomp == nil {
		return comErr(hr)
	}
	if hr := s.dcomp.Call(webview2.DCompCreateTargetForHwnd, w.hwnd, 1, uintptr(unsafe.Pointer(&s.target))); com.Failed(hr) || s.target == nil {
		s.release()
		return comErr(hr)
	}
	if hr := s.dcomp.Call(webview2.DCompCreateVisual, uintptr(unsafe.Pointer(&s.visual))); com.Failed(hr) || s.visual == nil {
		s.release()
		return comErr(hr)
	}
	if hr := s.target.Call(webview2.DCompTargetSetRoot, uintptr(unsafe.Pointer(s.visual))); com.Failed(hr) {
		s.release()
		return comErr(hr)
	}
	w.shape = s
	return nil
}

func comErr(hr uintptr) error {
	if err := com.Err(hr); err != nil {
		return err
	}
	return domain.ErrNoView
}

// attachComposition — движок выводит страницу в корневой слой; курсор — его.
func (w *Window) attachComposition() error {
	s := w.shape
	if hr := s.comp.Call(webview2.CompPutRootVisualTarget, uintptr(unsafe.Pointer(s.visual))); com.Failed(hr) {
		return comErr(hr)
	}
	if hr := s.dcomp.Call(webview2.DCompCommit); com.Failed(hr) {
		return comErr(hr)
	}
	h := com.NewHandler(webview2.IIDCursorChanged, func(uintptr, unsafe.Pointer) uintptr {
		if w.destroyed || w.shape == nil || w.shape.comp == nil {
			return 0
		}
		var c uintptr
		w.shape.comp.Call(webview2.CompCursor, uintptr(unsafe.Pointer(&c)))
		w.shape.cursor = c
		if w.shape.inside && c != 0 {
			w32.SetCursor.Call(c)
		}
		return 0
	})
	var token int64
	s.comp.Call(webview2.CompAddCursorChanged, h.Ptr(), uintptr(unsafe.Pointer(&token)))
	w.handlers = append(w.handlers, h)
	return nil
}

func (s *shapeState) release() {
	if s == nil {
		return
	}
	for _, o := range []*com.Object{s.comp, s.visual, s.target, s.dcomp} {
		o.Release()
	}
	s.comp, s.visual, s.target, s.dcomp = nil, nil, nil, nil
}

// shapeHit — край окна под точкой экрана: полоса edgeTop вдоль каждого края внутри окна,
// у углов (edgeCorner) — сразу в две стороны. Развёрнутое и на весь монитор не тянут.
func (w *Window) shapeHit(lparam uintptr) uintptr {
	if zoomed(w.hwnd) || w.full {
		return w32.HTCLIENT
	}
	pt := w32.POINT{X: int32(int16(lparam & 0xFFFF)), Y: int32(int16(lparam >> 16 & 0xFFFF))}
	w32.ScreenToClient.Call(w.hwnd, uintptr(unsafe.Pointer(&pt)))
	var r w32.RECT
	w32.GetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	dpi := w.dpi()
	t, c := int32(scale(edgeTop, dpi)), int32(scale(edgeCorner, dpi))
	left, right := pt.X < t, pt.X >= r.Right-t
	top, bottom := pt.Y < t, pt.Y >= r.Bottom-t
	nearL, nearR := pt.X < c, pt.X >= r.Right-c
	nearT, nearB := pt.Y < c, pt.Y >= r.Bottom-c
	switch {
	case top && nearL, left && nearT:
		return w32.HTTOPLEFT
	case top && nearR, right && nearT:
		return w32.HTTOPRIGHT
	case bottom && nearL, left && nearB:
		return w32.HTBOTTOMLEFT
	case bottom && nearR, right && nearB:
		return w32.HTBOTTOMRIGHT
	case top:
		return w32.HTTOP
	case bottom:
		return w32.HTBOTTOM
	case left:
		return w32.HTLEFT
	case right:
		return w32.HTRIGHT
	}
	return w32.HTCLIENT
}

// pointArg — POINT по значению: на 64-битных системах восемь байт уходят одним регистром,
// на 32-битных — двумя словами на стеке.
func pointArg(x, y int32) []uintptr {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		return []uintptr{uintptr(uint64(uint32(x)) | uint64(uint32(y))<<32)}
	}
	return []uintptr{uintptr(x), uintptr(y)}
}

const mkButtons = w32.MK_LBUTTON | w32.MK_RBUTTON | w32.MK_MBUTTON | 0x20 | 0x40 // и MK_XBUTTON1/2

// shapeMouse — сообщение мыши окна движку. false — не мышь или режим без визуального слоя.
func (w *Window) shapeMouse(msg, wparam, lparam uintptr) bool {
	if !w.composed() {
		return false
	}
	s := w.shape
	keys := uint32(wparam & 0xFFFF)
	var data uint32
	pt := w32.POINT{X: int32(int16(lparam & 0xFFFF)), Y: int32(int16(lparam >> 16 & 0xFFFF))}
	switch msg {
	case w32.WM_MOUSELEAVE:
		s.inside = false
		s.comp.Call(webview2.CompSendMouseInput, append([]uintptr{webview2.MouseLeave, 0, 0}, pointArg(0, 0)...)...)
		return true
	case w32.WM_MOUSEWHEEL, w32.WM_MOUSEHWHEEL:
		// у колеса точка — экранная
		data = uint32(int32(int16(wparam >> 16 & 0xFFFF)))
		w32.ScreenToClient.Call(w.hwnd, uintptr(unsafe.Pointer(&pt)))
	case w32.WM_XBUTTONDOWN, w32.WM_XBUTTONUP, w32.WM_XBUTTONDBLCLK:
		data = uint32(wparam >> 16 & 0xFFFF)
	case w32.WM_MOUSEMOVE,
		w32.WM_LBUTTONDOWN, w32.WM_LBUTTONUP, w32.WM_LBUTTONDBLCLK,
		w32.WM_RBUTTONDOWN, w32.WM_RBUTTONUP, w32.WM_RBUTTONDBLCLK,
		w32.WM_MBUTTONDOWN, w32.WM_MBUTTONUP, w32.WM_MBUTTONDBLCLK:
	default:
		return false
	}

	if msg == w32.WM_MOUSEMOVE && !s.inside {
		s.inside = true
		tme := w32.TRACKMOUSEEVENT{Flags: w32.TME_LEAVE, Track: w.hwnd}
		tme.Size = uint32(unsafe.Sizeof(tme))
		w32.TrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
	}
	// пока кнопка зажата, мышь за окном — всё равно движку (выделение, перетаскивание ползунка)
	switch msg {
	case w32.WM_LBUTTONDOWN, w32.WM_RBUTTONDOWN, w32.WM_MBUTTONDOWN, w32.WM_XBUTTONDOWN:
		w32.SetCapture.Call(w.hwnd)
	case w32.WM_LBUTTONUP, w32.WM_RBUTTONUP, w32.WM_MBUTTONUP, w32.WM_XBUTTONUP:
		if keys&mkButtons == 0 {
			w32.ReleaseCapture.Call()
		}
	}
	s.comp.Call(webview2.CompSendMouseInput, append([]uintptr{msg, uintptr(keys), uintptr(data)}, pointArg(pt.X, pt.Y)...)...)
	return true
}

// shapeCursor — курсор движка над страницей. false — не над страницей (край окна).
func (w *Window) shapeCursor(lparam uintptr) bool {
	if !w.composed() || lparam&0xFFFF != w32.HTCLIENT || w.shape.cursor == 0 {
		return false
	}
	w32.SetCursor.Call(w.shape.cursor)
	return true
}
