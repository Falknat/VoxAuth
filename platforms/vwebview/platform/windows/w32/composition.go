//go:build windows

package w32

import "syscall"

// Окно без своей поверхности (WindowOptions.Shaped): страницу выводит DirectComposition,
// ввод мыши окно передаёт движку само.

var (
	dcomp = syscall.NewLazyDLL("dcomp.dll")

	DCompositionCreateDevice2 = dcomp.NewProc("DCompositionCreateDevice2")

	SetCapture      = user32.NewProc("SetCapture")
	TrackMouseEvent = user32.NewProc("TrackMouseEvent")
)

const (
	// окно без растрового буфера: показывает только то, что выводит DirectComposition
	WS_EX_NOREDIRECTIONBITMAP = 0x00200000

	WM_NCHITTEST      = 0x0084
	WM_MOUSEMOVE      = 0x0200
	WM_RBUTTONDOWN    = 0x0204
	WM_RBUTTONDBLCLK  = 0x0206
	WM_MBUTTONDOWN    = 0x0207
	WM_MBUTTONUP      = 0x0208
	WM_MBUTTONDBLCLK  = 0x0209
	WM_MOUSEWHEEL     = 0x020A
	WM_XBUTTONDOWN    = 0x020B
	WM_XBUTTONUP      = 0x020C
	WM_XBUTTONDBLCLK  = 0x020D
	WM_MOUSEHWHEEL    = 0x020E
	WM_CAPTURECHANGED = 0x0215
	WM_MOUSELEAVE     = 0x02A3

	HTCLIENT  = 1
	TME_LEAVE = 0x2

	MK_LBUTTON = 0x1
	MK_RBUTTON = 0x2
	MK_MBUTTON = 0x10

	// Windows 11: свои углы и контур окна (их рисует страница)
	DWMWA_NCRENDERING_POLICY       = 2
	DWMNCRP_DISABLED               = 1
	DWMWA_WINDOW_CORNER_PREFERENCE = 33
	DWMWA_BORDER_COLOR             = 34
	DWMWCP_DONOTROUND              = 1
	DWMWA_COLOR_NONE               = 0xFFFFFFFE
)

type TRACKMOUSEEVENT struct {
	Size      uint32
	Flags     uint32
	Track     uintptr
	HoverTime uint32
}
