//go:build windows

package core

import (
	"encoding/json"
	"encoding/pem"
	"image"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
	"vwebview/platform/windows/webview2"
)

const windowClass = "vwebview.window"

var (
	wndProcOnce sync.Once

	// Окна по HWND. Только поток окон: оконная процедура вызывается на нём же.
	windows = map[uintptr]*Window{}

	noopOnce sync.Once
	noop     *com.Handler
)

// noopExecuted — обработчик завершения ExecuteScript, когда результат не нужен.
// Один на процесс: движок держит на него свои ссылки сам.
func noopExecuted() *com.Handler {
	noopOnce.Do(func() {
		noop = com.NewHandler(webview2.IIDExecuteScriptDone, func(uintptr, unsafe.Pointer) uintptr { return 0 })
	})
	return noop
}

// Window — окно с веб-движком.
type Window struct {
	app  *App
	opts WindowOptions
	hwnd uintptr
	// edge — полоса верхнего края окна без рамки (edge_windows.go); 0 — нет
	edge uintptr
	// shape — визуальный слой окна, форму которого рисует страница (composition_windows.go)
	shape *shapeState
	ctrl  *com.Object
	zoom float64 // SetZoom до готового контроллера — при его создании; 0 — 1
	wv   *com.Object

	brush uintptr
	// backdrop — системный фон под прозрачной страницей (SetBackdrop); "" — нет
	backdrop string
	// full — на весь монитор (SetFullscreen); fullStyle, fullRect — стиль и место окна до него
	full      bool
	fullStyle uintptr
	fullRect  w32.RECT
	iconBig   uintptr
	iconSmall uintptr
	overlay   uintptr

	maximized bool
	// sizing — край окна тянут мышью (между WM_ENTERSIZEMOVE и WM_EXITSIZEMOVE)
	sizing    bool
	destroyed bool
	// child — встроено в чужое окно (WindowOptions.Parent)
	child bool
	// Развернуть при первом показе: окно, созданное скрытым, развернуть
	// заранее нельзя — ShowWindow показал бы его.
	maximizeOnShow bool

	mu     sync.Mutex
	binds  map[string]domain.BindFunc
	routes []route

	handlers []*com.Handler
}

// NewWindow создаёт окно. С потока окон — сразу, из других горутин — через
// него, дожидаясь готовности движка.
func (a *App) NewWindow(opts WindowOptions) (*Window, error) {
	var (
		w   *Window
		err error
	)
	if !a.sync(func() { w, err = createWindow(a, opts) }) {
		return nil, domain.ErrClosed
	}
	return w, err
}

func createWindow(a *App, opts WindowOptions) (*Window, error) {
	if a.env == nil {
		return nil, domain.ErrClosed
	}
	if opts.Width <= 0 {
		opts.Width = 1024
	}
	if opts.Height <= 0 {
		opts.Height = 768
	}
	if opts.Parent != 0 {
		opts.Frameless, opts.Transparent, opts.Maximized = false, false, false
	}
	if opts.Profile != nil && opts.Profile.env == nil {
		return nil, domain.ErrClosed
	}

	w := &Window{app: a, opts: opts, binds: map[string]domain.BindFunc{}, maximizeOnShow: opts.Maximized, child: opts.Parent != 0}
	if err := w.createNative(); err != nil {
		return nil, err
	}
	if err := w.createWebView(); err != nil {
		w.destroy()
		return nil, err
	}
	// после движка: полоса края — поверх его окна
	w.createEdge()

	switch {
	case opts.HTML != "":
		w.wv.Call(webview2.WvNavigateToString, uintptr(unsafe.Pointer(w32.Str(opts.HTML))))
	case opts.URL != "":
		w.wv.Call(webview2.WvNavigate, uintptr(unsafe.Pointer(w32.Str(opts.URL))))
	}

	if !opts.Hidden {
		w.show(!opts.NoActivate)
	}
	return w, nil
}

func registerWindowClass() error {
	var err error
	wndProcOnce.Do(func() {
		instance, _, _ := w32.GetModuleHandleW.Call(0)
		cursor, _, _ := w32.LoadCursorW.Call(0, w32.IDC_ARROW)
		wc := w32.WNDCLASSEXW{
			// двойные щелчки — окну Shaped: оно передаёт мышь движку само
			Style:     w32.CS_DBLCLKS,
			WndProc:   syscall.NewCallback(windowProc),
			Instance:  instance,
			Cursor:    cursor,
			ClassName: w32.Str(windowClass),
		}
		wc.Size = uint32(unsafe.Sizeof(wc))
		if r, _, e := w32.RegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			err = e
		}
	})
	return err
}

func (w *Window) styles() (style, ex uintptr) {
	o := w.opts
	switch {
	case o.Frameless && !o.Fixed:
		// Рамка остаётся: с ней работают привязка к краям экрана, анимации
		// и тень. Видимой её делает WM_NCCALCSIZE, который отдаёт всё окно
		// под содержимое.
		style = w32.WS_OVERLAPPEDWINDOW
	case o.Frameless:
		style = w32.WS_POPUP | w32.WS_SYSMENU | w32.WS_MINIMIZEBOX
	case o.Fixed:
		style = w32.WS_OVERLAPPED | w32.WS_CAPTION | w32.WS_SYSMENU | w32.WS_MINIMIZEBOX
	default:
		style = w32.WS_OVERLAPPEDWINDOW
	}
	style |= w32.WS_CLIPCHILDREN

	if o.AlwaysOnTop {
		ex |= w32.WS_EX_TOPMOST
	}
	if o.SkipTaskbar {
		ex |= w32.WS_EX_TOOLWINDOW
	} else {
		ex |= w32.WS_EX_APPWINDOW
	}
	if o.NoActivate {
		ex |= w32.WS_EX_NOACTIVATE
	}
	if w.shaped() {
		ex |= w32.WS_EX_NOREDIRECTIONBITMAP
	}
	return style, ex
}

func (w *Window) createNative() error {
	if err := registerWindowClass(); err != nil {
		return err
	}
	style, ex := w.styles()
	x, y, parent := uintptr(w32.CW_USEDEFAULT), uintptr(w32.CW_USEDEFAULT), uintptr(0)
	if w.child {
		// место задаёт SetFrame; до него — ноль, чтобы не мелькнуть в углу родителя
		style, ex = w32.WS_CHILD|w32.WS_CLIPSIBLINGS|w32.WS_CLIPCHILDREN, 0
		x, y, parent = 0, 0, w.opts.Parent
	}
	instance, _, _ := w32.GetModuleHandleW.Call(0)
	hwnd, _, err := w32.CreateWindowExW.Call(
		ex,
		uintptr(unsafe.Pointer(w32.Str(windowClass))),
		uintptr(unsafe.Pointer(w32.Str(w.opts.Title))),
		style,
		x, y, 100, 100,
		parent, 0, instance, 0,
	)
	if hwnd == 0 {
		return err
	}
	w.hwnd = hwnd
	windows[hwnd] = w
	w.app.track(w, !w.child)

	bg := w.opts.Background
	w.brush, _, _ = w32.CreateSolidBrush.Call(uintptr(bg.R) | uintptr(bg.G)<<8 | uintptr(bg.B)<<16)
	if w.child {
		w32.SetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, w32.SWP_NOZORDER|w32.SWP_NOACTIVATE)
		return nil
	}

	if w.opts.Dark {
		dark := int32(1)
		w32.DwmSetWindowAttribute.Call(hwnd, w32.DWMWA_USE_IMMERSIVE_DARK_MODE, uintptr(unsafe.Pointer(&dark)), 4)
	}
	if w.shaped() {
		w.shapeWindow()
	} else if w.opts.Transparent {
		region, _, _ := w32.CreateRectRgn.Call(0, 0, ^uintptr(0), ^uintptr(0))
		bb := w32.DWM_BLURBEHIND{Flags: w32.DWM_BB_ENABLE | w32.DWM_BB_BLURREGION, Enable: 1, Region: region}
		w32.DwmEnableBlurBehindWindow.Call(hwnd, uintptr(unsafe.Pointer(&bb)))
		w32.DeleteObject.Call(region)
	} else if w.opts.Frameless && !w.opts.Fixed {
		m := w32.MARGINS{Left: 1, Right: 1, Top: 1, Bottom: 1}
		w32.DwmExtendFrameIntoClientArea.Call(hwnd, uintptr(unsafe.Pointer(&m)))
	}

	if w.opts.Icon != nil {
		w.setIcon(w.opts.Icon)
	}
	w.placeInitial()
	return nil
}

// placeInitial ставит окно на место: размер — под DPI монитора, положение —
// сохранённое, если оно на каком-нибудь экране, иначе по центру.
func (w *Window) placeInitial() {
	o := w.opts
	if o.Position != nil {
		dpi := dpiAt(o.Position.X, o.Position.Y)
		x, y := scale(o.Position.X, dpi), scale(o.Position.Y, dpi)
		width, height := w.outerSize(o.Width, o.Height, dpi)
		r := w32.RECT{Left: int32(x), Top: int32(y), Right: int32(x + width), Bottom: int32(y + height)}
		if mon, _, _ := w32.MonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), w32.MONITOR_DEFAULTTONULL); mon != 0 {
			w32.SetWindowPos.Call(w.hwnd, 0, uintptr(x), uintptr(y), uintptr(width), uintptr(height),
				w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_FRAMECHANGED)
			return
		}
	}
	w.center(o.Width, o.Height)
}

func (w *Window) dpi() int {
	r, _, _ := w32.GetDpiForWindow.Call(w.hwnd)
	if r == 0 {
		return 96
	}
	return int(r)
}

func monitorDPI(mon uintptr) int {
	var dx, dy uint32
	if r, _, _ := w32.GetDpiForMonitor.Call(mon, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); r != 0 || dx == 0 {
		return 96
	}
	return int(dx)
}

func dpiAt(x, y int) int {
	sys, _, _ := w32.GetDpiForSystem.Call()
	if sys == 0 {
		sys = 96
	}
	px, py := int32(scale(x, int(sys))), int32(scale(y, int(sys)))
	mon, _, _ := w32.MonitorFromPoint.Call(w32.PointArg(px, py), w32.MONITOR_DEFAULTTONEAREST)
	return monitorDPI(mon)
}

func scale(v, dpi int) int   { return v * dpi / 96 }
func unscale(v, dpi int) int { return v * 96 / dpi }

// outerSize — размер окна целиком для размера содержимого. У окна без рамки, которое тянут,
// рамка остаётся по бокам и снизу (невидимая, см. edge_windows.go), сверху её нет.
func (w *Window) outerSize(width, height, dpi int) (int, int) {
	width, height = scale(width, dpi), scale(height, dpi)
	if w.opts.Frameless && w.opts.Fixed || w.shaped() {
		return width, height
	}
	style, ex := w.styles()
	r := w32.RECT{Right: int32(width), Bottom: int32(height)}
	w32.AdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), style, 0, ex, uintptr(dpi))
	if w.opts.Frameless {
		r.Top = 0
	}
	return int(r.Right - r.Left), int(r.Bottom - r.Top)
}

func (w *Window) center(width, height int) {
	mon, _, _ := w32.MonitorFromWindow.Call(w.hwnd, w32.MONITOR_DEFAULTTONEAREST)
	mi := w32.MONITORINFO{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	w32.GetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))

	ow, oh := w.outerSize(width, height, monitorDPI(mon))
	work := mi.Work
	x := int(work.Left) + (int(work.Right-work.Left)-ow)/2
	y := int(work.Top) + (int(work.Bottom-work.Top)-oh)/2
	w32.SetWindowPos.Call(w.hwnd, 0, uintptr(x), uintptr(y), uintptr(ow), uintptr(oh),
		w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_FRAMECHANGED)
}

func (w *Window) createWebView() error {
	a := w.app
	var (
		finished bool
		result   error
	)
	env := a.env
	if w.opts.Profile != nil {
		env = w.opts.Profile.env
	}
	// Shaped — движок в визуальном режиме. Старый движок или нет DirectComposition — обычное
	// дочернее окно: страница видна, только без прозрачных краёв.
	var env3 *com.Object
	if w.shaped() {
		if env3 = env.Query(&webview2.IIDEnvironment3); env3 != nil {
			if w.startComposition() != nil {
				env3.Release()
				env3 = nil
			}
		}
	}
	iid := webview2.IIDControllerCompleted
	if env3 != nil {
		iid = webview2.IIDCompositionControllerDone
		defer env3.Release()
	}

	handler := com.NewHandler(iid, func(hr uintptr, ctrl unsafe.Pointer) uintptr {
		finished = true
		if com.Failed(hr) || ctrl == nil {
			result = com.Err(hr)
			if result == nil {
				result = domain.ErrNoView
			}
			return 0
		}
		if env3 != nil {
			comp := (*com.Object)(ctrl)
			comp.AddRef()
			w.shape.comp = comp
			if w.ctrl = comp.Query(&webview2.IIDController); w.ctrl == nil {
				result = domain.ErrNoView
			}
			return 0
		}
		w.ctrl = (*com.Object)(ctrl)
		w.ctrl.AddRef()
		return 0
	})
	defer handler.Release()

	var hr uintptr
	if env3 != nil {
		hr = env3.Call(webview2.Env3CreateCompositionController, w.hwnd, handler.Ptr())
	} else {
		hr = env.Call(webview2.EnvCreateController, w.hwnd, handler.Ptr())
	}
	if com.Failed(hr) {
		return com.Err(hr)
	}
	if err := a.pump(func() bool { return finished || w.destroyed }); err != nil {
		return err
	}
	if result != nil {
		return result
	}
	if w.destroyed {
		return domain.ErrClosed
	}

	if w.composed() {
		if err := w.attachComposition(); err != nil {
			return err
		}
	}
	w.ctrl.Call(webview2.CtlCoreWebView2, uintptr(unsafe.Pointer(&w.wv)))
	if w.wv == nil {
		return domain.ErrNoView
	}

	if c2 := w.ctrl.Query(&webview2.IIDController2); c2 != nil {
		bg := w.opts.Background
		if w.opts.Transparent || w.composed() {
			bg = domain.Color{}
		} else {
			bg.A = 255
		}
		c2.Call(webview2.CtlPutBackground, uintptr(bg.A)|uintptr(bg.R)<<8|uintptr(bg.G)<<16|uintptr(bg.B)<<24)
		c2.Release()
	}

	if w.zoom > 0 {
		w.ctrl.CallFloat(webview2.CtlPutZoomFactor, w.zoom)
	}
	w.applySettings()
	w.subscribe()
	w.resizeWebView()

	if err := w.addScript(bridgeScript(transportWebView2, w.opts.Frameless)); err != nil {
		return err
	}
	for _, js := range w.opts.Init {
		if err := w.addScript(js); err != nil {
			return err
		}
	}
	return nil
}

func boolArg(v bool) uintptr {
	if v {
		return 1
	}
	return 0
}

func (w *Window) applySettings() {
	var s *com.Object
	w.wv.Call(webview2.WvSettings, uintptr(unsafe.Pointer(&s)))
	if s == nil {
		return
	}
	defer s.Release()

	o := w.opts
	s.Call(webview2.SetPutDevTools, boolArg(o.DevTools))
	s.Call(webview2.SetPutContextMenus, boolArg(!o.NoContextMenu))
	s.Call(webview2.SetPutZoomControl, boolArg(o.Zoom))
	s.Call(webview2.SetPutStatusBar, 0)
	s.Call(webview2.SetPutHostObjects, 0)
	if s3 := s.Query(&webview2.IIDSettings3); s3 != nil {
		s3.Call(webview2.SetPutAcceleratorKey, boolArg(!o.NoBrowserKeys))
		s3.Release()
	}
}

// on подписывает обработчик на событие движка. Обработчики живут, пока живо
// окно.
func (w *Window) on(index int, iid w32.GUID, fn func(args *com.Object)) {
	h := com.NewHandler(iid, func(_ uintptr, args unsafe.Pointer) uintptr {
		if !w.destroyed {
			fn((*com.Object)(args))
		}
		return 0
	})
	w.handlers = append(w.handlers, h)
	var token int64
	w.wv.Call(index, h.Ptr(), uintptr(unsafe.Pointer(&token)))
}

func getString(o *com.Object, index int) string {
	var p *uint16
	o.Call(index, uintptr(unsafe.Pointer(&p)))
	return w32.TakeStr(p)
}

func (w *Window) subscribe() {
	o := w.opts

	w.on(webview2.WvAddNavigationStarting, webview2.IIDNavigationStarting, func(args *com.Object) {
		if o.OnNavigate == nil {
			return
		}
		if !o.OnNavigate(w, getString(args, webview2.NavStartUri)) {
			args.Call(webview2.NavStartPutCancel, 1)
		}
	})

	w.on(webview2.WvAddNavigationCompleted, webview2.IIDNavigationCompleted, func(args *com.Object) {
		var ok int32
		args.Call(webview2.NavDoneIsSuccess, uintptr(unsafe.Pointer(&ok)))
		w.emitMaximized()
		if o.OnLoad != nil {
			o.OnLoad(w, getString(w.wv, webview2.WvSource), ok != 0)
		}
	})

	w.on(webview2.WvAddWebMessageReceived, webview2.IIDWebMessageReceived, func(args *com.Object) {
		if o.TrustOrigin != nil && !o.TrustOrigin(getString(args, webview2.MsgSource)) {
			return
		}
		raw := getString(args, webview2.MsgAsJSON)
		// пути файлов берутся из объектов при сообщении — они живы только в этом событии
		var m bridgeIn
		if json.Unmarshal([]byte(raw), &m) == nil && m.Kind == "paths" {
			w.replyPaths(m.ID, filePaths(args))
			return
		}
		w.onMessage(raw)
	})

	w.on(webview2.WvAddPermissionRequested, webview2.IIDPermissionRequested, func(args *com.Object) {
		if o.OnPermission == nil {
			return
		}
		var kind int32
		args.Call(webview2.PermKind, uintptr(unsafe.Pointer(&kind)))
		switch o.OnPermission(w, domain.Permission(kind), getString(args, webview2.PermUri)) {
		case domain.DecisionAllow:
			args.Call(webview2.PermPutState, webview2.PermissionStateAllow)
		case domain.DecisionDeny:
			args.Call(webview2.PermPutState, webview2.PermissionStateDeny)
		}
	})

	if o.OnNewWindow != nil {
		w.on(webview2.WvAddNewWindowRequested, webview2.IIDNewWindowRequested, func(args *com.Object) {
			url := getString(args, webview2.NewWinUri)
			args.Call(webview2.NewWinPutHandled, 1)
			o.OnNewWindow(w, url)
		})
	}

	w.on(webview2.WvAddDocumentTitleChanged, webview2.IIDDocumentTitleChanged, func(*com.Object) {
		title := getString(w.wv, webview2.WvDocumentTitle)
		if o.TitleFromPage {
			w32.SetWindowTextW.Call(w.hwnd, uintptr(unsafe.Pointer(w32.Str(title))))
		}
		if o.OnTitle != nil {
			o.OnTitle(w, title)
		}
	})

	w.on(webview2.WvAddWebResourceRequested, webview2.IIDWebResourceRequested, w.onResource)

	if o.OnCertError != nil {
		w.subscribeCertErrors()
	}
}

// subscribeCertErrors — ошибки сертификата сайта решает OnCertError. Движок старше 1.0.1245 —
// события нет, остаётся его страница ошибки.
func (w *Window) subscribeCertErrors() {
	wv14 := w.wv.Query(&webview2.IIDWebView14)
	if wv14 == nil {
		return
	}
	defer wv14.Release()
	h := com.NewHandler(webview2.IIDServerCertificateErr, func(_ uintptr, p unsafe.Pointer) uintptr {
		if w.destroyed {
			return 0
		}
		args := (*com.Object)(p)
		action := uintptr(webview2.CertActionCancel)
		var cert *com.Object
		args.Call(webview2.CertErrCertificate, uintptr(unsafe.Pointer(&cert)))
		if cert != nil {
			der := pemDER(getString(cert, webview2.CertToPem))
			cert.Release()
			if der != nil && w.opts.OnCertError(w, getString(args, webview2.CertErrRequestUri), der) {
				action = webview2.CertActionAllow
			}
		}
		args.Call(webview2.CertErrPutAction, action)
		return 0
	})
	w.handlers = append(w.handlers, h)
	var token int64
	wv14.Call(webview2.Wv14AddServerCertificateError, h.Ptr(), uintptr(unsafe.Pointer(&token)))
}

// pemDER — первый сертификат из PEM; nil — не разобрался.
func pemDER(s string) []byte {
	b, _ := pem.Decode([]byte(s))
	if b == nil {
		return nil
	}
	return b.Bytes
}

// addScript добавляет скрипт ко всем будущим документам и ждёт подтверждения:
// без него переход сразу после вызова мог бы пройти без скрипта.
func (w *Window) addScript(js string) error {
	var (
		finished bool
		result   error
	)
	h := com.NewHandler(webview2.IIDAddScriptCompleted, func(hr uintptr, _ unsafe.Pointer) uintptr {
		finished = true
		result = com.Err(hr)
		return 0
	})
	defer h.Release()
	if hr := w.wv.Call(webview2.WvAddScript, uintptr(unsafe.Pointer(w32.Str(js))), h.Ptr()); com.Failed(hr) {
		return com.Err(hr)
	}
	if err := w.app.pump(func() bool { return finished || w.destroyed }); err != nil {
		return err
	}
	return result
}

func (w *Window) resizeWebView() {
	if w.ctrl == nil {
		return
	}
	var r w32.RECT
	w32.GetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	putBounds(w.ctrl, r)
}

func (w *Window) onMessage(raw string) {
	var m bridgeIn
	if json.Unmarshal([]byte(raw), &m) != nil {
		return
	}
	switch m.Kind {
	case "call":
		w.mu.Lock()
		fn := w.binds[m.Name]
		w.mu.Unlock()
		if strings.HasPrefix(m.Name, "vwv:") {
			fn = privacyBind(m.Name)
		}
		go w.runBind(m, fn)
	case "win":
		w.windowOp(m.Op)
	}
}

// filePaths — настоящие пути файлов и папок, которые страница передала с сообщением
// (vwebview.paths: перетащенные в окно, выбранные в <input type=file>). Движок старше
// postMessageWithAdditionalObjects или объект не файл — его просто нет в списке.
func filePaths(args *com.Object) []string {
	paths := []string{}
	a2 := args.Query(&webview2.IIDWebMessageReceivedArgs2)
	if a2 == nil {
		return paths
	}
	defer a2.Release()
	var coll *com.Object
	if com.Failed(a2.Call(webview2.MsgAdditionalObjects, uintptr(unsafe.Pointer(&coll)))) || coll == nil {
		return paths
	}
	defer coll.Release()
	var n uint32
	coll.Call(webview2.CollCount, uintptr(unsafe.Pointer(&n)))
	for i := uint32(0); i < n; i++ {
		var item *com.Object
		if com.Failed(coll.Call(webview2.CollValueAt, uintptr(i), uintptr(unsafe.Pointer(&item)))) || item == nil {
			continue
		}
		if f := item.Query(&webview2.IIDFile); f != nil {
			if p := getString(f, webview2.FilePath); p != "" {
				paths = append(paths, p)
			}
			f.Release()
		}
		item.Release()
	}
	return paths
}

func (w *Window) replyPaths(id int64, paths []string) {
	w.post(pathsReply(id, paths))
}

func (w *Window) runBind(m bridgeIn, fn domain.BindFunc) {
	w.post(callBind(m, fn))
}

// post отдаёт сообщение странице с любой горутины.
func (w *Window) post(json string) {
	w.app.Dispatch(func() {
		if w.wv != nil && !w.destroyed {
			w.wv.Call(webview2.WvPostWebMessageAsJSON, uintptr(unsafe.Pointer(w32.Str(json))))
		}
	})
}

func (w *Window) windowOp(op string) {
	switch op {
	case "minimize":
		w32.ShowWindow.Call(w.hwnd, w32.SW_MINIMIZE)
	case "maximize":
		w.toggleMaximize()
	case "close":
		w32.PostMessageW.Call(w.hwnd, w32.WM_CLOSE, 0, 0)
	case "drag":
		w.startSystemMove(w32.HTCAPTION)
	}
}

// startSystemMove отдаёт перетаскивание системе — как если бы человек
// схватил окно за заголовок или край.
func (w *Window) startSystemMove(hit uintptr) {
	var pt w32.POINT
	w32.GetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if w.composed() {
		// отпускание кнопки после перетаскивания окна достаётся системе, не странице: иначе
		// для страницы кнопка так и осталась бы зажатой
		c := pt
		w32.ScreenToClient.Call(w.hwnd, uintptr(unsafe.Pointer(&c)))
		w.shapeMouse(w32.WM_LBUTTONUP, 0, w32.PackPoint(c.X, c.Y))
	}
	w32.ReleaseCapture.Call()
	w32.PostMessageW.Call(w.hwnd, w32.WM_NCLBUTTONDOWN, hit, w32.PackPoint(pt.X, pt.Y))
}

func (w *Window) toggleMaximize() {
	if zoomed(w.hwnd) {
		w32.ShowWindow.Call(w.hwnd, w32.SW_RESTORE)
	} else {
		w32.ShowWindow.Call(w.hwnd, w32.SW_MAXIMIZE)
	}
}

func zoomed(hwnd uintptr) bool {
	r, _, _ := w32.IsZoomed.Call(hwnd)
	return r != 0
}

func (w *Window) emitMaximized() {
	data, _ := json.Marshal(bridgeEvent{Kind: "event", Name: eventMaximized, Payload: w.maximized})
	if w.wv != nil {
		w.wv.Call(webview2.WvPostWebMessageAsJSON, uintptr(unsafe.Pointer(w32.Str(string(data)))))
	}
}

func (w *Window) show(activate bool) {
	if w.child {
		w32.ShowWindow.Call(w.hwnd, w32.SW_SHOWNA)
		if w.ctrl != nil {
			w.ctrl.Call(webview2.CtlPutIsVisible, 1)
			if activate {
				w.ctrl.Call(webview2.CtlMoveFocus, webview2.MoveFocusProgrammatic)
			}
		}
		return
	}
	cmd := uintptr(w32.SW_SHOW)
	switch {
	case w.maximizeOnShow:
		w.maximizeOnShow = false
		cmd = w32.SW_MAXIMIZE
	case !activate:
		cmd = w32.SW_SHOWNOACTIVATE
	}
	w32.ShowWindow.Call(w.hwnd, cmd)
	// Движок, созданный в скрытом окне, сам не показывается вместе с ним.
	if w.ctrl != nil {
		w.ctrl.Call(webview2.CtlPutIsVisible, 1)
	}
	if activate {
		w.focus()
	}
}

func (w *Window) focus() {
	if r, _, _ := w32.IsIconic.Call(w.hwnd); r != 0 {
		w32.ShowWindow.Call(w.hwnd, w32.SW_RESTORE)
	}
	w32.SetForegroundWindow.Call(w.hwnd)
	if fg, _, _ := w32.GetForegroundWindow.Call(); fg == w.hwnd {
		return
	}
	// Система не отдаёт фокус процессу, который сейчас не на переднем плане.
	// Подключаемся к очереди ввода того, кто на нём, и просим снова.
	fg, _, _ := w32.GetForegroundWindow.Call()
	fgThread, _, _ := w32.GetWindowThreadProcessId.Call(fg, 0)
	self := uintptr(w32.ThreadID())
	if fgThread != 0 && fgThread != self {
		w32.AttachThreadInput.Call(self, fgThread, 1)
		w32.BringWindowToTop.Call(w.hwnd)
		w32.SetForegroundWindow.Call(w.hwnd)
		w32.AttachThreadInput.Call(self, fgThread, 0)
	}
}

func (w *Window) destroy() {
	if w.destroyed {
		return
	}
	w32.DestroyWindow.Call(w.hwnd)
}

// cleanup — по WM_DESTROY: отпустить движок и ресурсы окна.
func (w *Window) cleanup() {
	w.destroyed = true
	if w.ctrl != nil {
		w.ctrl.Call(webview2.CtlClose)
	}
	w.wv.Release()
	w.ctrl.Release()
	w.wv, w.ctrl = nil, nil
	w.shape.release()
	w.shape = nil
	for _, h := range w.handlers {
		h.Release()
	}
	w.handlers = nil
	for _, h := range []uintptr{w.iconBig, w.iconSmall, w.overlay} {
		w32.FreeIcon(h)
	}
	if w.brush != 0 {
		w32.DeleteObject.Call(w.brush)
	}

	delete(windows, w.hwnd)
	if w.opts.OnDestroy != nil {
		w.opts.OnDestroy(w)
	}
	w.app.untrack(w, !w.child)
}

func windowProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	w := windows[hwnd]
	if w == nil {
		r, _, _ := w32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
		return r
	}
	frameless := w.opts.Frameless && !w.opts.Fixed

	if w.shapeMouse(msg, wparam, lparam) {
		return 0
	}
	switch msg {
	case w32.WM_NCHITTEST:
		if w.composed() {
			return w.shapeHit(lparam)
		}
	case w32.WM_SETCURSOR:
		if w.shapeCursor(lparam) {
			return 1
		}
	case w32.WM_NCCALCSIZE:
		if frameless && wparam != 0 {
			p := (*w32.NCCALCSIZE_PARAMS)(w32.Ptr(lparam))
			// на весь монитор (SetFullscreen) — всё окно под содержимое, без отступов развёрнутого
			if w.full {
				return 0
			}
			// Shaped: невидимой рамки снаружи нет (за неё было бы не взяться — края окна
			// прозрачны только на вид) — всё окно под страницу, края ловит WM_NCHITTEST
			if w.shaped() && !zoomed(hwnd) {
				return 0
			}
			if zoomed(hwnd) {
				// Развёрнутое окно система выносит за край экрана на толщину
				// рамки. Рамки у нас не видно, и содержимое уехало бы за экран.
				dpi := uintptr(w.dpi())
				fx, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CXSIZEFRAME, dpi)
				fy, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CYSIZEFRAME, dpi)
				pad, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CXPADDEDBORDER, dpi)
				p.Rgrc[0].Left += int32(fx + pad)
				p.Rgrc[0].Right -= int32(fx + pad)
				p.Rgrc[0].Top += int32(fy + pad)
				p.Rgrc[0].Bottom -= int32(fy + pad)
				return 0
			}
			// Рамка слева, справа и снизу остаётся системной: в Windows 10 и 11 она невидима
			// и лежит снаружи окна — за неё тянет сама система. Сверху рамки нет: там
			// содержимое, верхний край — полоса edge.
			top := p.Rgrc[0].Top
			w32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
			p.Rgrc[0].Top = top
			return 0
		}
	case w32.WM_NCACTIVATE:
		// Системный фон (SetBackdrop) у неактивного окна DWM заменяет сплошным цветом: для DWM
		// окно всегда активно. Фокус и WM_ACTIVATE (OnFocus) — как были.
		if w.backdrop != "" {
			wparam = 1
		}
		if frameless {
			// -1 вместо области: система не перерисовывает невидимую рамку.
			r, _, _ := w32.DefWindowProcW.Call(hwnd, msg, wparam, ^uintptr(0))
			return r
		}
	case w32.WM_GETMINMAXINFO:
		if w.opts.MinWidth > 0 || w.opts.MinHeight > 0 {
			mmi := (*w32.MINMAXINFO)(w32.Ptr(lparam))
			width, height := w.outerSize(w.opts.MinWidth, w.opts.MinHeight, w.dpi())
			mmi.MinTrackSize = w32.POINT{X: int32(width), Y: int32(height)}
			return 0
		}
	case w32.WM_SIZE:
		if wparam != w32.SIZE_MINIMIZED {
			w.resizeWebView()
			// Как Chrome: пока тянут край, следующий шаг размера не отдаём, пока не пройдёт кадр
			// композиции — движок успевает вывести страницу нового размера. Без этого окно
			// уже сжато, а на экране старый, более широкий кадр, обрезанный справа вместе с
			// краем и углами, которые рисует страница. Ждём не дольше одного кадра.
			if w.sizing && w.composed() {
				w32.DwmFlush.Call()
			}
		}
		w.placeEdge()
		if max := zoomed(hwnd); max != w.maximized {
			w.maximized = max
			w.emitMaximized()
		}
		if w.opts.OnResize != nil {
			w.opts.OnResize(w)
		}
		return 0
	case w32.WM_ENTERSIZEMOVE:
		w.sizing = true
	case w32.WM_EXITSIZEMOVE:
		w.sizing = false
	case w32.WM_MOVE:
		if w.ctrl != nil {
			w.ctrl.Call(webview2.CtlNotifyParentPositionMoved)
		}
		if w.opts.OnMove != nil {
			w.opts.OnMove(w)
		}
		return 0
	case w32.WM_ACTIVATE:
		if w.opts.OnFocus != nil {
			w.opts.OnFocus(w, wparam&0xFFFF != 0)
		}
	case w32.WM_SETFOCUS:
		if w.ctrl != nil {
			w.ctrl.Call(webview2.CtlMoveFocus, webview2.MoveFocusProgrammatic)
		}
	case w32.WM_PARENTNOTIFY:
		// дочернее окно приложения (видео, своя отрисовка) встаёт наверх — полоса края выше него
		if wparam&0xFFFF == w32.WM_CREATE && lparam != w.edge {
			w.placeEdge()
		}
	case w32.WM_DPICHANGED:
		r := (*w32.RECT)(w32.Ptr(lparam))
		w32.SetWindowPos.Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top),
			uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), w32.SWP_NOZORDER|w32.SWP_NOACTIVATE)
		return 0
	case w32.WM_ERASEBKGND:
		if w.backdrop != "" {
			// чёрное в рамке, растянутой на всё окно, DWM заменяет системным фоном
			var r w32.RECT
			w32.GetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
			black, _, _ := w32.GetStockObject.Call(w32.BLACK_BRUSH)
			w32.FillRect.Call(wparam, uintptr(unsafe.Pointer(&r)), black)
		} else if !w.opts.Transparent {
			var r w32.RECT
			w32.GetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
			w32.FillRect.Call(wparam, uintptr(unsafe.Pointer(&r)), w.brush)
		}
		return 1
	case w32.WM_CLOSE:
		if w.opts.OnClose != nil && !w.opts.OnClose(w) {
			return 0
		}
		w32.DestroyWindow.Call(hwnd)
		return 0
	case w32.WM_DESTROY:
		w.cleanup()
		return 0
	}
	r, _, _ := w32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

// --- Публичные методы. Безопасны из любой горутины. ---

// Native — HWND окна.
func (w *Window) Native() uintptr { return w.hwnd }

func (w *Window) do(fn func()) {
	w.app.sync(func() {
		if !w.destroyed && w.wv != nil {
			fn()
		}
	})
}

func (w *Window) Navigate(url string) {
	w.do(func() { w.wv.Call(webview2.WvNavigate, uintptr(unsafe.Pointer(w32.Str(url)))) })
}

func (w *Window) SetHTML(html string) {
	w.do(func() { w.wv.Call(webview2.WvNavigateToString, uintptr(unsafe.Pointer(w32.Str(html)))) })
}

func (w *Window) Reload() { w.do(func() { w.wv.Call(webview2.WvReload) }) }

// URL — адрес открытой страницы.
func (w *Window) URL() (url string) {
	w.do(func() { url = getString(w.wv, webview2.WvSource) })
	return url
}

// Eval выполняет скрипт в странице, не дожидаясь результата.
func (w *Window) Eval(js string) {
	w.app.Dispatch(func() {
		if !w.destroyed && w.wv != nil {
			w.wv.Call(webview2.WvExecuteScript, uintptr(unsafe.Pointer(w32.Str(js))), noopExecuted().Ptr())
		}
	})
}

// AddInit добавляет скрипт ко всем следующим документам.
func (w *Window) AddInit(js string) (err error) {
	err = domain.ErrClosed
	w.do(func() { err = w.addScript(js) })
	return err
}

// Bind делает fn доступной странице: vwebview.invoke(name, args).
func (w *Window) Bind(name string, fn domain.BindFunc) {
	w.mu.Lock()
	w.binds[name] = fn
	w.mu.Unlock()
}

func (w *Window) Unbind(name string) {
	w.mu.Lock()
	delete(w.binds, name)
	w.mu.Unlock()
}

// Emit отправляет событие странице: vwebview.on(name, fn).
func (w *Window) Emit(name string, payload any) error {
	data, err := json.Marshal(bridgeEvent{Kind: "event", Name: name, Payload: payload})
	if err != nil {
		return err
	}
	w.post(string(data))
	return nil
}

// Serve отдаёт запросы к адресам с префиксом prefix обработчику h — так
// страница получает файлы и ответы приложения без сети. Префикс — схема и
// хост, например "https://app.localhost/".
func (w *Window) Serve(prefix string, h http.Handler) {
	w.do(func() {
		w.mu.Lock()
		w.routes = append(w.routes, route{prefix: prefix, handler: h})
		w.mu.Unlock()
		w.wv.Call(webview2.WvAddWebResourceFilter, uintptr(unsafe.Pointer(w32.Str(prefix+"*"))), webview2.ResourceContextAll)
	})
}

func (w *Window) OpenDevTools() { w.do(func() { w.wv.Call(webview2.WvOpenDevTools) }) }

// SetZoom — масштаб страницы, как Ctrl+колесо (1 — как есть): растёт всё, вместе с
// devicePixelRatio, так что место на странице × devicePixelRatio — по-прежнему пиксели окна.
func (w *Window) SetZoom(z float64) {
	w.do(func() {
		w.zoom = z
		if w.ctrl != nil && z > 0 {
			w.ctrl.CallFloat(webview2.CtlPutZoomFactor, z)
		}
	})
}

func (w *Window) SetTitle(title string) {
	w.do(func() { w32.SetWindowTextW.Call(w.hwnd, uintptr(unsafe.Pointer(w32.Str(title)))) })
}

// Show показывает окно и отдаёт ему фокус.
func (w *Window) Show() { w.do(func() { w.show(true) }) }

// ShowInactive показывает окно, не забирая фокус.
func (w *Window) ShowInactive() { w.do(func() { w.show(false) }) }

func (w *Window) Hide() {
	w.do(func() {
		w32.ShowWindow.Call(w.hwnd, w32.SW_HIDE)
		if w.child && w.ctrl != nil {
			// скрытый движок не рисует и отдаёт память, как свёрнутая вкладка браузера
			w.ctrl.Call(webview2.CtlPutIsVisible, 0)
		}
	})
}

// SetFrame — место встроенного окна внутри родителя: физические пиксели его клиентской
// области, начало — левый верхний угол.
func (w *Window) SetFrame(x, y, width, height int) {
	w.do(func() {
		if !w.child {
			return
		}
		w32.SetWindowPos.Call(w.hwnd, 0, uintptr(x), uintptr(y), uintptr(max(width, 0)), uintptr(max(height, 0)),
			w32.SWP_NOZORDER|w32.SWP_NOACTIVATE)
	})
}

// SetParent — встроенное окно — в другого родителя (HWND), скрытым: место и показ — заново.
// Страница и её состояние остаются.
func (w *Window) SetParent(parent uintptr) {
	w.do(func() {
		if !w.child || parent == 0 {
			return
		}
		w32.ShowWindow.Call(w.hwnd, w32.SW_HIDE)
		if w.ctrl != nil {
			w.ctrl.Call(webview2.CtlPutIsVisible, 0)
		}
		w32.SetParent.Call(w.hwnd, parent)
		w.opts.Parent = parent
		if w.ctrl != nil {
			w.ctrl.Call(webview2.CtlNotifyParentPositionMoved)
		}
	})
}

// ParentMoved — родитель встроенного окна сдвинулся: выпадающие списки и подсказки страницы
// встают на новое место.
func (w *Window) ParentMoved() {
	w.do(func() {
		if w.ctrl != nil {
			w.ctrl.Call(webview2.CtlNotifyParentPositionMoved)
		}
	})
}

func (w *Window) GoBack()    { w.do(func() { w.wv.Call(webview2.WvGoBack) }) }
func (w *Window) GoForward() { w.do(func() { w.wv.Call(webview2.WvGoForward) }) }

func (w *Window) CanGoBack() (v bool) {
	w.do(func() {
		var b int32
		w.wv.Call(webview2.WvCanGoBack, uintptr(unsafe.Pointer(&b)))
		v = b != 0
	})
	return v
}

// IStream: Read, Seek
const (
	streamRead    = 3
	streamSeek    = 5
	streamSeekSet = 0
	streamSeekEnd = 2
)

// Capture — снимок видимой страницы, JPEG в памяти; ждёт движок не дольше timeout. Не с потока
// окон: ответ приходит через него же. Скрытое окно не снимается.
func (w *Window) Capture(timeout time.Duration) ([]byte, error) {
	done := make(chan []byte, 1)
	if !w.app.Dispatch(func() {
		if w.destroyed || w.wv == nil {
			done <- nil
			return
		}
		s, _, _ := w32.SHCreateMemStream.Call(0, 0)
		if s == 0 {
			done <- nil
			return
		}
		stream := (*com.Object)(w32.Ptr(s))
		var h *com.Handler
		h = com.NewHandler(webview2.IIDCapturePreviewCompleted, func(hr uintptr, _ unsafe.Pointer) uintptr {
			defer h.Release()
			defer stream.Release()
			if com.Failed(hr) {
				done <- nil
				return 0
			}
			var size uint64
			stream.Call(streamSeek, 0, streamSeekEnd, uintptr(unsafe.Pointer(&size)))
			stream.Call(streamSeek, 0, streamSeekSet, 0)
			if size == 0 || size > 64<<20 {
				done <- nil
				return 0
			}
			buf := make([]byte, size)
			var n uint32
			stream.Call(streamRead, uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&n)))
			done <- buf[:n]
			return 0
		})
		if hr := w.wv.Call(webview2.WvCapturePreview, webview2.CaptureJPEG, s, h.Ptr()); com.Failed(hr) {
			h.Release()
			stream.Release()
			done <- nil
		}
	}) {
		return nil, domain.ErrClosed
	}
	select {
	case b := <-done:
		if len(b) == 0 {
			return nil, domain.ErrNoView
		}
		return b, nil
	case <-time.After(timeout):
		return nil, domain.ErrNoView
	}
}

// BrowserPID — процесс браузера окружения этого окна (у Windows); 0 — нет.
func (w *Window) BrowserPID() (pid int) {
	w.do(func() {
		var v uint32
		w.wv.Call(webview2.WvBrowserProcessID, uintptr(unsafe.Pointer(&v)))
		pid = int(v)
	})
	return pid
}

// Focus выводит окно на передний план.
func (w *Window) Focus() { w.do(func() { w.focus() }) }

func (w *Window) Minimize() { w.do(func() { w32.ShowWindow.Call(w.hwnd, w32.SW_MINIMIZE) }) }

func (w *Window) Maximize() { w.do(func() { w32.ShowWindow.Call(w.hwnd, w32.SW_MAXIMIZE) }) }

// Restore снимает разворот и сворачивание.
func (w *Window) Restore() { w.do(func() { w32.ShowWindow.Call(w.hwnd, w32.SW_RESTORE) }) }

func (w *Window) IsMaximized() (v bool) {
	w.do(func() { v = zoomed(w.hwnd) })
	return v
}

func (w *Window) IsMinimized() (v bool) {
	w.do(func() { r, _, _ := w32.IsIconic.Call(w.hwnd); v = r != 0 })
	return v
}

func (w *Window) IsVisible() (v bool) {
	w.do(func() { r, _, _ := w32.IsWindowVisible.Call(w.hwnd); v = r != 0 })
	return v
}

// IsFocused — окно на переднем плане. Свёрнутое и скрытое — нет.
func (w *Window) IsFocused() (v bool) {
	w.do(func() { fg, _, _ := w32.GetForegroundWindow.Call(); v = fg == w.hwnd })
	return v
}

// Center ставит окно по центру его монитора.
func (w *Window) Center() {
	w.do(func() {
		b := w.bounds()
		w.center(b.Width, b.Height)
	})
}

// Bounds — положение окна и размер содержимого.
func (w *Window) Bounds() (b domain.Rect) {
	w.do(func() { b = w.bounds() })
	return b
}

func (w *Window) bounds() domain.Rect {
	dpi := w.dpi()
	var wr, cr w32.RECT
	w32.GetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&wr)))
	w32.GetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&cr)))
	return domain.Rect{
		X:      unscale(int(wr.Left), dpi),
		Y:      unscale(int(wr.Top), dpi),
		Width:  unscale(int(cr.Right-cr.Left), dpi),
		Height: unscale(int(cr.Bottom-cr.Top), dpi),
	}
}

// SetBounds ставит окно в точку и задаёт размер содержимого.
func (w *Window) SetBounds(b domain.Rect) {
	w.do(func() {
		dpi := dpiAt(b.X, b.Y)
		width, height := w.outerSize(b.Width, b.Height, dpi)
		w32.SetWindowPos.Call(w.hwnd, 0, uintptr(scale(b.X, dpi)), uintptr(scale(b.Y, dpi)),
			uintptr(width), uintptr(height), w32.SWP_NOZORDER|w32.SWP_NOACTIVATE)
	})
}

// SetSize меняет размер содержимого, не двигая окно.
func (w *Window) SetSize(width, height int) {
	w.do(func() {
		ow, oh := w.outerSize(width, height, w.dpi())
		w32.SetWindowPos.Call(w.hwnd, 0, 0, 0, uintptr(ow), uintptr(oh),
			w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_NOMOVE)
	})
}

func (w *Window) SetPosition(x, y int) {
	w.do(func() {
		dpi := dpiAt(x, y)
		w32.SetWindowPos.Call(w.hwnd, 0, uintptr(scale(x, dpi)), uintptr(scale(y, dpi)), 0, 0,
			w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_NOSIZE)
	})
}

// SetCoverMenuBar — только macOS.
func (w *Window) SetCoverMenuBar(bool) {}

// SetFullscreen — окно на весь монитор, где оно стоит: без рамки, поверх панели задач (её
// Windows прячет сама, когда окно ровно во весь монитор и без рамки); false — стиль и место
// окна, что были до этого.
func (w *Window) SetFullscreen(on bool) { w.do(func() { w.setFullscreen(on) }) }

// SetSpace, InSpace — системный полный экран Mac; здесь своего рабочего стола нет — SetFullscreen.
func (w *Window) SetSpace(on bool) { w.SetFullscreen(on) }
func (w *Window) InSpace() bool    { return w.IsFullscreen() }

// IsFullscreen — окно сейчас на весь монитор (SetFullscreen).
func (w *Window) IsFullscreen() (v bool) {
	w.do(func() { v = w.full })
	return v
}

func (w *Window) setFullscreen(on bool) {
	if w.child || on == w.full {
		return
	}
	if on {
		w.fullStyle, _, _ = w32.GetWindowLongPtrW.Call(w.hwnd, w32.GWL_STYLE)
		w32.GetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&w.fullRect)))
		mon, _, _ := w32.MonitorFromWindow.Call(w.hwnd, w32.MONITOR_DEFAULTTONEAREST)
		mi := w32.MONITORINFO{}
		mi.Size = uint32(unsafe.Sizeof(mi))
		w32.GetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
		w.full = true
		w32.SetWindowLongPtrW.Call(w.hwnd, w32.GWL_STYLE, w.fullStyle&^(w32.WS_CAPTION|w32.WS_THICKFRAME))
		r := mi.Monitor
		w32.SetWindowPos.Call(w.hwnd, w32.HWND_TOP, uintptr(r.Left), uintptr(r.Top),
			uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), w32.SWP_FRAMECHANGED|w32.SWP_NOACTIVATE)
	} else {
		w.full = false
		w32.SetWindowLongPtrW.Call(w.hwnd, w32.GWL_STYLE, w.fullStyle)
		r := w.fullRect
		w32.SetWindowPos.Call(w.hwnd, 0, uintptr(r.Left), uintptr(r.Top),
			uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), w32.SWP_FRAMECHANGED|w32.SWP_NOZORDER|w32.SWP_NOACTIVATE)
	}
	w.placeEdge()
}

// SetBackdrop — системный фон окна под страницей: "tabbed" (Mica Alt — глубже, как у
// Проводника), "mica", "acrylic"; "" — обычный фон
// (WindowOptions.Background). Страница при этом прозрачна: что видно сквозь неё, решает её CSS.
// Windows 11 22H2+ (DWMWA_SYSTEMBACKDROP_TYPE); раньше — false, окно не меняется.
func (w *Window) SetBackdrop(kind string) bool {
	ok := false
	w.do(func() { ok = w.setBackdrop(kind) })
	return ok
}

func (w *Window) setBackdrop(kind string) bool {
	if w.child || w.opts.Transparent {
		return false
	}
	typ := int32(w32.DWMSBT_NONE)
	switch kind {
	case "mica":
		typ = w32.DWMSBT_MAINWINDOW
	case "acrylic":
		typ = w32.DWMSBT_TRANSIENTWINDOW
	case "tabbed":
		typ = w32.DWMSBT_TABBEDWINDOW
	case "":
	default:
		return false
	}
	hr, _, _ := w32.DwmSetWindowAttribute.Call(w.hwnd, w32.DWMWA_SYSTEMBACKDROP_TYPE, uintptr(unsafe.Pointer(&typ)), 4)
	if int32(hr) < 0 {
		return false
	}
	w.backdrop = kind
	// В рамке на всё окно DWM рисует системные кнопки заголовка — у окна без рамки они легли бы
	// под свои кнопки страницы. Без WS_SYSMENU их нет; без фона — стиль как при создании.
	style, _, _ := w32.GetWindowLongPtrW.Call(w.hwnd, w32.GWL_STYLE)
	if kind != "" && w.opts.Frameless {
		style &^= w32.WS_SYSMENU
	} else {
		style |= w32.WS_SYSMENU
	}
	w32.SetWindowLongPtrW.Call(w.hwnd, w32.GWL_STYLE, style)
	w32.SetWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0, w32.SWP_NOMOVE|w32.SWP_NOSIZE|w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_FRAMECHANGED)
	// рамка на всё окно — фон виден под всей страницей; без фона — как при создании
	m := w32.MARGINS{Left: -1, Right: -1, Top: -1, Bottom: -1}
	if kind == "" {
		m = w32.MARGINS{}
		if w.opts.Frameless && !w.opts.Fixed {
			m = w32.MARGINS{Left: 1, Right: 1, Top: 1, Bottom: 1}
		}
	}
	w32.DwmExtendFrameIntoClientArea.Call(w.hwnd, uintptr(unsafe.Pointer(&m)))
	if c2 := w.ctrl.Query(&webview2.IIDController2); c2 != nil {
		bg := w.opts.Background
		bg.A = 255
		if kind != "" {
			bg = domain.Color{}
		}
		c2.Call(webview2.CtlPutBackground, uintptr(bg.A)|uintptr(bg.R)<<8|uintptr(bg.G)<<16|uintptr(bg.B)<<24)
		c2.Release()
	}
	w32.InvalidateRect.Call(w.hwnd, 0, 1)
	return true
}

func (w *Window) SetAlwaysOnTop(on bool) {
	w.do(func() {
		after := w32.HWND_NOTOPMOST
		if on {
			after = w32.HWND_TOPMOST
		}
		w32.SetWindowPos.Call(w.hwnd, after, 0, 0, 0, 0, w32.SWP_NOMOVE|w32.SWP_NOSIZE|w32.SWP_NOACTIVATE)
	})
}

// SetIcon — иконка окна, она же кнопки на панели задач.
func (w *Window) SetIcon(img image.Image) { w.do(func() { w.setIcon(img) }) }

func (w *Window) setIcon(img image.Image) {
	dpi := uintptr(w.dpi())
	big, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CXICON, dpi)
	small, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CXSMICON, dpi)
	hb, hs := w32.IconFromImage(img, int(big)), w32.IconFromImage(img, int(small))
	w32.SendMessageW.Call(w.hwnd, w32.WM_SETICON, w32.ICON_BIG, hb)
	w32.SendMessageW.Call(w.hwnd, w32.WM_SETICON, w32.ICON_SMALL, hs)
	w32.FreeIcon(w.iconBig)
	w32.FreeIcon(w.iconSmall)
	w.iconBig, w.iconSmall = hb, hs
}

// SetOverlay — значок поверх кнопки на панели задач (счётчик). nil убирает.
func (w *Window) SetOverlay(img image.Image, description string) {
	w.do(func() {
		tb := w.app.taskbarList()
		if tb == nil {
			return
		}
		var h uintptr
		if img != nil {
			small, _, _ := w32.GetSystemMetricsForDpi.Call(w32.SM_CXSMICON, uintptr(w.dpi()))
			h = w32.IconFromImage(img, int(small))
		}
		tb.Call(18, w.hwnd, h, uintptr(unsafe.Pointer(w32.Str(description)))) // SetOverlayIcon
		w32.FreeIcon(w.overlay)
		w.overlay = h
	})
}

// Flash мигает кнопкой на панели задач, пока окно не активируют.
func (w *Window) Flash() {
	w.do(func() {
		fi := w32.FLASHWINFO{Wnd: w.hwnd, Flags: w32.FLASHW_TRAY | w32.FLASHW_TIMERNOFG}
		fi.Size = uint32(unsafe.Sizeof(fi))
		w32.FlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
	})
}

// Close просит окно закрыться — так же, как крестик: OnClose может отказать.
func (w *Window) Close() {
	w.app.Dispatch(func() {
		if !w.destroyed {
			w32.PostMessageW.Call(w.hwnd, w32.WM_CLOSE, 0, 0)
		}
	})
}

// Destroy закрывает окно без вопросов.
func (w *Window) Destroy() { w.app.sync(func() { w.destroy() }) }

// WorkArea — рабочая область главного монитора (без панели задач), в
// логических пикселях.
func WorkArea() domain.Rect {
	mon, _, _ := w32.MonitorFromPoint.Call(w32.PointArg(0, 0), w32.MONITOR_DEFAULTTOPRIMARY)
	mi := w32.MONITORINFO{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	w32.GetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
	dpi := monitorDPI(mon)
	wr := mi.Work
	return domain.Rect{
		X:      unscale(int(wr.Left), dpi),
		Y:      unscale(int(wr.Top), dpi),
		Width:  unscale(int(wr.Right-wr.Left), dpi),
		Height: unscale(int(wr.Bottom-wr.Top), dpi),
	}
}
