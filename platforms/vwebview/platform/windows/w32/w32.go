//go:build windows

// Package w32 — вызовы Win32, которые нужны оболочке. Только стандартная
// библиотека: DLL грузятся по имени, функции ищутся при первом вызове.
package w32

import (
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	shlwapi  = syscall.NewLazyDLL("shlwapi.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	shcore   = syscall.NewLazyDLL("shcore.dll")
)

var (
	RegisterClassExW              = user32.NewProc("RegisterClassExW")
	CreateWindowExW               = user32.NewProc("CreateWindowExW")
	DefWindowProcW                = user32.NewProc("DefWindowProcW")
	DestroyWindow                 = user32.NewProc("DestroyWindow")
	ShowWindow                    = user32.NewProc("ShowWindow")
	GetMessageW                   = user32.NewProc("GetMessageW")
	TranslateMessage              = user32.NewProc("TranslateMessage")
	DispatchMessageW              = user32.NewProc("DispatchMessageW")
	PostMessageW                  = user32.NewProc("PostMessageW")
	SendMessageW                  = user32.NewProc("SendMessageW")
	SendMessageTimeoutW           = user32.NewProc("SendMessageTimeoutW")
	PostQuitMessage               = user32.NewProc("PostQuitMessage")
	GetClientRect                 = user32.NewProc("GetClientRect")
	GetWindowRect                 = user32.NewProc("GetWindowRect")
	SetWindowPos                  = user32.NewProc("SetWindowPos")
	SetWindowTextW                = user32.NewProc("SetWindowTextW")
	IsZoomed                      = user32.NewProc("IsZoomed")
	IsIconic                      = user32.NewProc("IsIconic")
	IsWindowVisible               = user32.NewProc("IsWindowVisible")
	GetForegroundWindow           = user32.NewProc("GetForegroundWindow")
	SetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	BringWindowToTop              = user32.NewProc("BringWindowToTop")
	AttachThreadInput             = user32.NewProc("AttachThreadInput")
	GetWindowThreadProcessId      = user32.NewProc("GetWindowThreadProcessId")
	AllowSetForegroundWindow      = user32.NewProc("AllowSetForegroundWindow")
	ReleaseCapture                = user32.NewProc("ReleaseCapture")
	GetCursorPos                  = user32.NewProc("GetCursorPos")
	LoadCursorW                   = user32.NewProc("LoadCursorW")
	SetCursor                     = user32.NewProc("SetCursor")
	SetLayeredWindowAttributes    = user32.NewProc("SetLayeredWindowAttributes")
	ScreenToClient                = user32.NewProc("ScreenToClient")
	MonitorFromWindow             = user32.NewProc("MonitorFromWindow")
	MonitorFromPoint              = user32.NewProc("MonitorFromPoint")
	MonitorFromRect               = user32.NewProc("MonitorFromRect")
	GetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	GetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	GetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	GetSystemMetricsForDpi        = user32.NewProc("GetSystemMetricsForDpi")
	AdjustWindowRectExForDpi      = user32.NewProc("AdjustWindowRectExForDpi")
	SetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	FindWindowW                   = user32.NewProc("FindWindowW")
	CreatePopupMenu               = user32.NewProc("CreatePopupMenu")
	AppendMenuW                   = user32.NewProc("AppendMenuW")
	TrackPopupMenu                = user32.NewProc("TrackPopupMenu")
	DestroyMenu                   = user32.NewProc("DestroyMenu")
	CreateIconIndirect            = user32.NewProc("CreateIconIndirect")
	DestroyIcon                   = user32.NewProc("DestroyIcon")
	FlashWindowEx                 = user32.NewProc("FlashWindowEx")
	RegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	FillRect                      = user32.NewProc("FillRect")
	InvalidateRect                = user32.NewProc("InvalidateRect")
	GetWindowLongPtrW             = user32.NewProc("GetWindowLongPtrW")
	SetWindowLongPtrW             = user32.NewProc("SetWindowLongPtrW")
	SetParent                     = user32.NewProc("SetParent")

	GetModuleHandleW   = kernel32.NewProc("GetModuleHandleW")
	GetCurrentThreadId = kernel32.NewProc("GetCurrentThreadId")
	CreateMutexW       = kernel32.NewProc("CreateMutexW")

	CoInitializeEx   = ole32.NewProc("CoInitializeEx")
	CoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
	CoTaskMemAlloc   = ole32.NewProc("CoTaskMemAlloc")
	CoCreateInstance = ole32.NewProc("CoCreateInstance")

	SHCreateMemStream = shlwapi.NewProc("SHCreateMemStream")

	DwmExtendFrameIntoClientArea = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
	DwmEnableBlurBehindWindow    = dwmapi.NewProc("DwmEnableBlurBehindWindow")
	DwmSetWindowAttribute        = dwmapi.NewProc("DwmSetWindowAttribute")
	DwmFlush                     = dwmapi.NewProc("DwmFlush")

	Shell_NotifyIconW = shell32.NewProc("Shell_NotifyIconW")

	CreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	CreateRectRgn    = gdi32.NewProc("CreateRectRgn")
	CreateDIBSection = gdi32.NewProc("CreateDIBSection")
	CreateBitmap     = gdi32.NewProc("CreateBitmap")
	DeleteObject     = gdi32.NewProc("DeleteObject")
	GetStockObject   = gdi32.NewProc("GetStockObject")

	GetDpiForMonitor = shcore.NewProc("GetDpiForMonitor")
)

const (
	WS_OVERLAPPED       = 0x00000000
	WS_POPUP            = 0x80000000
	WS_CHILD            = 0x40000000
	WS_CLIPSIBLINGS     = 0x04000000
	WS_CAPTION          = 0x00C00000
	WS_SYSMENU          = 0x00080000
	WS_THICKFRAME       = 0x00040000
	WS_MINIMIZEBOX      = 0x00020000
	WS_MAXIMIZEBOX      = 0x00010000
	WS_CLIPCHILDREN     = 0x02000000
	WS_OVERLAPPEDWINDOW = WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_THICKFRAME | WS_MINIMIZEBOX | WS_MAXIMIZEBOX

	WS_EX_TOPMOST    = 0x00000008
	WS_EX_TOOLWINDOW = 0x00000080
	WS_EX_APPWINDOW  = 0x00040000
	WS_EX_LAYERED    = 0x00080000

	LWA_ALPHA        = 0x2
	WS_EX_NOACTIVATE = 0x08000000

	CW_USEDEFAULT = 0x80000000

	CS_DBLCLKS = 0x0008

	WM_NULL            = 0x0000
	WM_CREATE          = 0x0001
	WM_DESTROY         = 0x0002
	WM_MOVE            = 0x0003
	WM_SIZE            = 0x0005
	WM_ENTERSIZEMOVE   = 0x0231
	WM_EXITSIZEMOVE    = 0x0232
	WM_ACTIVATE        = 0x0006
	WM_SETFOCUS        = 0x0007
	WM_CLOSE           = 0x0010
	WM_ERASEBKGND      = 0x0014
	WM_SETCURSOR       = 0x0020
	WM_GETMINMAXINFO   = 0x0024
	WM_COPYDATA        = 0x004A
	WM_SETICON         = 0x0080
	WM_NCDESTROY       = 0x0082
	WM_NCCALCSIZE      = 0x0083
	WM_NCACTIVATE      = 0x0086
	WM_NCLBUTTONDOWN   = 0x00A1
	WM_NCLBUTTONDBLCLK = 0x00A3
	WM_LBUTTONDOWN     = 0x0201
	WM_LBUTTONUP       = 0x0202
	WM_LBUTTONDBLCLK   = 0x0203
	WM_RBUTTONUP       = 0x0205
	WM_PARENTNOTIFY    = 0x0210
	WM_DPICHANGED      = 0x02E0
	WM_APP             = 0x8000

	SW_HIDE           = 0
	SW_SHOWNORMAL     = 1
	SW_MAXIMIZE       = 3
	SW_SHOWNOACTIVATE = 4
	SW_SHOWNA         = 8
	SW_SHOW           = 5
	SW_MINIMIZE       = 6
	SW_RESTORE        = 9

	SWP_NOSIZE       = 0x0001
	SWP_NOMOVE       = 0x0002
	SWP_NOZORDER     = 0x0004
	SWP_NOACTIVATE   = 0x0010
	SWP_FRAMECHANGED = 0x0020
	SWP_SHOWWINDOW   = 0x0040

	HWND_TOP       = 0
	HWND_TOPMOST   = ^uintptr(0)
	HWND_NOTOPMOST = ^uintptr(1)

	SIZE_MINIMIZED = 1

	HTCAPTION     = 2
	HTLEFT        = 10
	HTRIGHT       = 11
	HTTOP         = 12
	HTTOPLEFT     = 13
	HTTOPRIGHT    = 14
	HTBOTTOM      = 15
	HTBOTTOMLEFT  = 16
	HTBOTTOMRIGHT = 17

	ICON_SMALL = 0
	ICON_BIG   = 1
	IDC_ARROW  = 32512
	// курсоры краёв окна
	IDC_SIZENWSE = 32642
	IDC_SIZENESW = 32643
	IDC_SIZENS   = 32645

	SM_CXICON         = 11
	SM_CXSMICON       = 49
	SM_CXSIZEFRAME    = 32
	SM_CYSIZEFRAME    = 33
	SM_CXPADDEDBORDER = 92

	MONITOR_DEFAULTTONULL    = 0
	MONITOR_DEFAULTTOPRIMARY = 1
	MONITOR_DEFAULTTONEAREST = 2

	GWL_EXSTYLE = ^uintptr(19) // -20
	GWL_STYLE   = ^uintptr(15) // -16

	MF_STRING    = 0x0000
	MF_GRAYED    = 0x0001
	MF_CHECKED   = 0x0008
	MF_SEPARATOR = 0x0800

	TPM_RIGHTBUTTON = 0x0002
	TPM_NONOTIFY    = 0x0080
	TPM_RETURNCMD   = 0x0100

	NIM_ADD     = 0
	NIM_MODIFY  = 1
	NIM_DELETE  = 2
	NIF_MESSAGE = 0x1
	NIF_ICON    = 0x2
	NIF_TIP     = 0x4

	FLASHW_STOP      = 0
	FLASHW_TRAY      = 0x2
	FLASHW_TIMERNOFG = 0xC

	COINIT_APARTMENTTHREADED = 0x2
	CLSCTX_INPROC_SERVER     = 0x1

	DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = ^uintptr(3) // -4

	DWMWA_USE_IMMERSIVE_DARK_MODE = 20
	DWMWA_SYSTEMBACKDROP_TYPE     = 38 // Windows 11 22H2+
	DWMSBT_NONE                   = 1
	DWMSBT_MAINWINDOW             = 2 // Mica
	DWMSBT_TRANSIENTWINDOW        = 3 // Acrylic
	DWMSBT_TABBEDWINDOW           = 4 // Mica Alt — как у Проводника
	BLACK_BRUSH                   = 4
	DWM_BB_ENABLE                 = 0x1
	DWM_BB_BLURREGION             = 0x2

	ERROR_ALREADY_EXISTS = 183
	SMTO_ABORTIFHUNG     = 0x0002
)

type POINT struct{ X, Y int32 }

type RECT struct{ Left, Top, Right, Bottom int32 }

type MSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
	Private uint32
}

type WNDCLASSEXW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type MINMAXINFO struct {
	Reserved     POINT
	MaxSize      POINT
	MaxPosition  POINT
	MinTrackSize POINT
	MaxTrackSize POINT
}

type MONITORINFO struct {
	Size    uint32
	Monitor RECT
	Work    RECT
	Flags   uint32
}

type NCCALCSIZE_PARAMS struct {
	Rgrc [3]RECT
	Pos  uintptr
}

type COPYDATASTRUCT struct {
	Data uintptr
	Size uint32
	Ptr  uintptr
}

type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type NOTIFYICONDATAW struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GuidItem        GUID
	BalloonIcon     uintptr
}

type BITMAPINFOHEADER struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type ICONINFO struct {
	Icon     int32
	XHotspot uint32
	YHotspot uint32
	Mask     uintptr
	Color    uintptr
}

type FLASHWINFO struct {
	Size    uint32
	Wnd     uintptr
	Flags   uint32
	Count   uint32
	Timeout uint32
}

type MARGINS struct{ Left, Right, Top, Bottom int32 }

type DWM_BLURBEHIND struct {
	Flags                 uint32
	Enable                int32
	Region                uintptr
	TransitionOnMaximized int32
}

// Ptr превращает адрес, пришедший из системы числом (lParam), в указатель.
func Ptr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

// Str — строка для Win32: UTF-16 с нулём на конце. Нуль внутри строки
// обрезает её, а не роняет вызов.
func Str(s string) *uint16 {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			s = s[:i]
			break
		}
	}
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

// GoStr читает строку UTF-16 с нулём на конце.
func GoStr(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for ptr := unsafe.Pointer(p); *(*uint16)(ptr) != 0; n++ {
		ptr = unsafe.Add(ptr, 2)
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}

// TakeStr читает строку, выделенную движком, и освобождает её.
func TakeStr(p *uint16) string {
	if p == nil {
		return ""
	}
	s := GoStr(p)
	CoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	return s
}

// PointArg упаковывает POINT для передачи по значению: восемь байт уходят
// одним регистром.
func PointArg(x, y int32) uintptr {
	return uintptr(uint32(x)) | uintptr(uint32(y))<<32
}

// PackPoint — координаты в lParam сообщений мыши.
func PackPoint(x, y int32) uintptr {
	return uintptr(uint16(int16(x))) | uintptr(uint16(int16(y)))<<16
}

func ThreadID() uint32 {
	r, _, _ := GetCurrentThreadId.Call()
	return uint32(r)
}
