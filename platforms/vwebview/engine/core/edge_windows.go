//go:build windows

package core

import (
	"sync"
	"syscall"
	"unsafe"

	"vwebview/platform/windows/w32"
)

// Края окна без рамки. Левый, правый и нижний — системная рамка: WM_NCCALCSIZE оставляет её, и в
// Windows 10 и 11 она невидима и лежит снаружи видимого окна — тянет сама система, с её
// курсором и привязкой к краям экрана, что бы ни лежало в окне. Верх отдан содержимому (там
// заголовок страницы), и за него тянет своя тонкая полоса поверх веб-движка и дочерних окон
// приложения: курсор края — её, перетаскивание — системе, как за рамку.

const edgeClass = "vwebview.edge"

// Толщина полосы верхнего края при 96 dpi; угол — где тянут сразу вверх и вбок.
const (
	edgeTop    = 6
	edgeCorner = 16
)

var (
	edgeOnce sync.Once
	edgeErr  error

	// Полосы по HWND. Только поток окон.
	edges = map[uintptr]*Window{}
)

func registerEdgeClass() error {
	edgeOnce.Do(func() {
		instance, _, _ := w32.GetModuleHandleW.Call(0)
		wc := w32.WNDCLASSEXW{
			Style:     w32.CS_DBLCLKS,
			WndProc:   syscall.NewCallback(edgeProc),
			Instance:  instance,
			ClassName: w32.Str(edgeClass),
		}
		wc.Size = uint32(unsafe.Sizeof(wc))
		if r, _, e := w32.RegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			edgeErr = e
		}
	})
	return edgeErr
}

// createEdge — полоса верхнего края; у окна с рамкой и неизменяемого её нет. Полоса прозрачна
// (WS_EX_LAYERED, альфа 1 из 255 — не видно, но нажатия её): иначе поверх страницы белела бы
// линия. Прозрачное дочернее окно Windows даёт только программе с манифестом Windows 8+
// (vres его пишет); без него полосы нет — окно тянется за бока и низ, верх — нет.
func (w *Window) createEdge() {
	// у окна Shaped краёв-полос нет: дочернего окна движка нет, края ловит WM_NCHITTEST
	if !w.opts.Frameless || w.opts.Fixed || w.composed() || registerEdgeClass() != nil {
		return
	}
	instance, _, _ := w32.GetModuleHandleW.Call(0)
	h, _, _ := w32.CreateWindowExW.Call(w32.WS_EX_LAYERED,
		uintptr(unsafe.Pointer(w32.Str(edgeClass))), 0,
		w32.WS_CHILD|w32.WS_CLIPSIBLINGS,
		0, 0, 0, 0, w.hwnd, 0, instance, 0)
	if h == 0 {
		return
	}
	if r, _, _ := w32.SetLayeredWindowAttributes.Call(h, 0, 1, w32.LWA_ALPHA); r == 0 {
		w32.DestroyWindow.Call(h)
		return
	}
	w.edge = h
	edges[h] = w
	w.placeEdge()
}

// placeEdge — полоса по верху и поверх всех дочерних окон; у развёрнутого и свёрнутого окна
// краёв нет.
func (w *Window) placeEdge() {
	if w.edge == 0 {
		return
	}
	iconic, _, _ := w32.IsIconic.Call(w.hwnd)
	if iconic != 0 || zoomed(w.hwnd) {
		w32.ShowWindow.Call(w.edge, w32.SW_HIDE)
		return
	}
	var r w32.RECT
	w32.GetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	w32.SetWindowPos.Call(w.edge, w32.HWND_TOP, 0, 0, uintptr(r.Right-r.Left), uintptr(scale(edgeTop, w.dpi())),
		w32.SWP_NOACTIVATE|w32.SWP_SHOWWINDOW)
}

// edgeHit — какой край под точкой полосы: углы — вверх и вбок.
func (w *Window) edgeHit(x int32) uintptr {
	var r w32.RECT
	w32.GetClientRect.Call(w.edge, uintptr(unsafe.Pointer(&r)))
	corner := int32(scale(edgeCorner, w.dpi()))
	switch {
	case x < corner:
		return w32.HTTOPLEFT
	case x >= r.Right-corner:
		return w32.HTTOPRIGHT
	}
	return w32.HTTOP
}

func edgeCursor(hit uintptr) uintptr {
	switch hit {
	case w32.HTTOPLEFT:
		return w32.IDC_SIZENWSE
	case w32.HTTOPRIGHT:
		return w32.IDC_SIZENESW
	}
	return w32.IDC_SIZENS
}

func edgeProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	w := edges[hwnd]
	if w != nil {
		switch msg {
		case w32.WM_SETCURSOR:
			var pt w32.POINT
			w32.GetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			w32.ScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			cursor, _, _ := w32.LoadCursorW.Call(0, edgeCursor(w.edgeHit(pt.X)))
			w32.SetCursor.Call(cursor)
			return 1
		case w32.WM_LBUTTONDOWN:
			w.startSystemMove(w.edgeHit(int32(int16(lparam & 0xFFFF))))
			return 0
		case w32.WM_LBUTTONDBLCLK:
			// двойной щелчок по верху — как у рамки: окно во всю высоту экрана
			var pt w32.POINT
			w32.GetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			w32.PostMessageW.Call(w.hwnd, w32.WM_NCLBUTTONDBLCLK, w.edgeHit(int32(int16(lparam&0xFFFF))), w32.PackPoint(pt.X, pt.Y))
			return 0
		case w32.WM_NCDESTROY:
			delete(edges, hwnd)
		}
	}
	r, _, _ := w32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}
