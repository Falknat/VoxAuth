//go:build darwin && arm64 && !vwvios

package core

import (
	"encoding/json"
	"image"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

const (
	styleTitled          = 1 << 0
	styleClosable        = 1 << 1
	styleMiniaturizable  = 1 << 2
	styleResizable       = 1 << 3
	styleFullSizeContent = 1 << 15
	styleFullScreen      = 1 << 14

	backingBuffered = 2
	levelNormal     = 0
	levelFloating   = 3

	eventLeftMouseDown    = 1
	eventLeftMouseDragged = 6

	behaviorTransient    = 1 << 3
	behaviorIgnoresCycle = 1 << 6
	behaviorFullScreen   = 1 << 7 // NSWindowCollectionBehaviorFullScreenPrimary

	levelAboveMenu = 26 // NSMainMenuWindowLevel + 2: с + 1 строка меню временами всплывает поверх
)

const rectType = "{CGRect={CGPoint=dd}{CGSize=dd}}"

// Окна по NSWindow и по WKWebView. Только главный поток.
var (
	windows = map[objc.ID]*Window{}
	byView  = map[objc.ID]*Window{}
)

// Window — окно с WebKit.
type Window struct {
	app     *App
	opts    WindowOptions
	win     objc.ID // VWVWindow, свой делегат
	view    objc.ID // VWVWebView
	handler objc.ID // VWVHandler: мост, навигация, диалоги, свои адреса
	ucc     objc.ID // WKUserContentController

	// Только главный поток.
	maximized      bool
	destroyed      bool
	maximizeOnShow bool
	normal         objc.Rect // рамка окна без рамки до разворота (свой разворот, ownZoom)
	// effect — NSVisualEffectView под страницей (SetBackdrop), 0 — нет; backdrop — его вид
	effect   objc.ID
	backdrop string
	// fullscreen — на весь экран (SetFullscreen); fullscreenFrame — рамка окна до него
	fullscreen      bool
	fullscreenFrame objc.Rect
	full            bool // окно CoverMenuBar развёрнуто (zoom)
	dragging        bool // окно тянут (dragLoop): уровень держит он
	// child — встроено в чужой NSView (WindowOptions.Parent): своего NSWindow нет, win — 0,
	// и оконные сообщения уходят в nil — ничего не делают
	child       bool
	lastDown    objc.ID // последнее нажатие мыши: от него тянут окно
	tasks       map[objc.ID]bool
	attachments map[string]*recorder // свои ответы с Content-Disposition: attachment
	files       []string             // пути перетащенных и выбранных файлов, новые — в конце

	mu     sync.Mutex
	binds  map[string]domain.BindFunc
	routes []route
}

// NewWindow создаёт окно. С главного потока — сразу, из других горутин —
// через него.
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
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return nil, domain.ErrClosed
	}
	if opts.Width <= 0 {
		opts.Width = 1024
	}
	if opts.Height <= 0 {
		opts.Height = 768
	}
	defineWindowClasses()

	w := &Window{
		app:            a,
		opts:           opts,
		binds:          map[string]domain.BindFunc{},
		tasks:          map[objc.ID]bool{},
		attachments:    map[string]*recorder{},
		maximizeOnShow: opts.Maximized && opts.Parent == 0,
		child:          opts.Parent != 0,
	}
	if w.child {
		w.app.track(w, false)
	} else {
		w.createNative()
	}
	if err := w.createWebView(); err != nil {
		w.destroy()
		return nil, err
	}

	switch {
	case opts.HTML != "":
		w.view.Send("loadHTMLString:baseURL:", opts.HTML, nil)
	case opts.URL != "":
		w.navigate(opts.URL)
	}

	if !opts.Hidden {
		w.show(!opts.NoActivate)
	}
	return w, nil
}

// windowStyle — styleMask окна.
func (w *Window) windowStyle() int {
	o := w.opts
	style := styleTitled | styleClosable | styleMiniaturizable
	switch {
	case w.covers():
		// Без заголовка: окно с заголовком (хоть прозрачным) система держит под строкой
		// меню при любом уровне и constrainFrameRect.
		style = styleClosable | styleMiniaturizable
	case o.Frameless:
		style |= styleFullSizeContent
	}
	if !o.Fixed {
		style |= styleResizable
	}
	// в системном полном экране (SetSpace) AppKit бросает исключение — программа падает, — если
	// styleMask без флага полного экрана или заголовка: оставляем оба до выхода из него
	if w.win != 0 && w.inSpace() {
		style |= styleFullScreen | styleTitled
	}
	return style
}

// applyChrome — вид окна по Frameless / CoverMenuBar / Transparent: при создании и при
// SetCoverMenuBar.
func (w *Window) applyChrome() {
	o, win := w.opts, w.win
	win.Send("setStyleMask:", w.windowStyle())
	if o.Frameless && !w.covers() {
		// Заголовок остаётся — с ним скруглённые углы, тень, растягивание за
		// края и привязка к краям экрана. Невидимым его делают прозрачность,
		// содержимое под ним и спрятанные кнопки.
		win.Send("setTitlebarAppearsTransparent:", true)
		win.Send("setTitleVisibility:", 1) // NSWindowTitleHidden
		w.hideButtons(!w.inSpace())
	}
	// У окна CoverMenuBar тень и скруглённые углы, что давал заголовок, — свои: окно
	// прозрачное, углы скругляет слой страницы (applyLayer).
	win.Send("setHasShadow:", true)
	if o.Transparent || w.covers() || w.effect != 0 {
		win.Send("setOpaque:", false)
		win.Send("setBackgroundColor:", objc.Class("NSColor").Get("clearColor"))
	} else {
		bg := o.Background
		bg.A = 255
		win.Send("setOpaque:", true)
		win.Send("setBackgroundColor:", nsColor(bg))
	}
}

// hideButtons — системные кнопки окна (закрыть, свернуть, развернуть). У окна без рамки их нет,
// кроме системного полного экрана (SetSpace): там они в выезжающей сверху полосе.
func (w *Window) hideButtons(hide bool) {
	for b := 0; b < 3; b++ {
		if btn := w.win.Send("standardWindowButton:", b); btn != 0 {
			btn.Send("setHidden:", hide)
		}
	}
}

// applyLayer — слой страницы окна CoverMenuBar: фон окна и скруглённые углы.
func (w *Window) applyLayer() {
	if w.child || w.view == 0 || !w.opts.Frameless {
		return
	}
	if w.covers() {
		w.view.Send("setWantsLayer:", true)
		if w.effect != 0 {
			w.view.Get("layer").Send("setBackgroundColor:", objc.Class("NSColor").Get("clearColor").Get("CGColor"))
		} else if !w.opts.Transparent {
			bg := w.opts.Background
			bg.A = 255
			w.view.Get("layer").Send("setBackgroundColor:", nsColor(bg).Get("CGColor"))
		}
	}
	w.setCorners()
}

func (w *Window) createNative() {
	o := w.opts
	rect := objc.Rect{Size: objc.Size{Width: float64(o.Width), Height: float64(o.Height)}}
	win := windowClass.Send("alloc").Send("initWithContentRect:styleMask:backing:defer:",
		rect, w.windowStyle(), backingBuffered, false)
	w.win = win
	windows[win] = w
	w.app.track(w, true)

	win.Send("setReleasedWhenClosed:", false)
	win.Send("setDelegate:", win)
	win.Send("setTitle:", o.Title)
	win.Send("setTabbingMode:", 2) // NSWindowTabbingModeDisallowed
	w.applyChrome()
	if o.MinWidth > 0 || o.MinHeight > 0 {
		win.Send("setContentMinSize:", objc.Size{Width: float64(o.MinWidth), Height: float64(o.MinHeight)})
	}
	if o.AlwaysOnTop {
		win.Send("setLevel:", levelFloating)
	}
	if o.SkipTaskbar {
		// Своей кнопки у окна в Dock нет; ближайшее — убрать его из меню
		// «Окно», из Cmd+` и Mission Control.
		win.Send("setExcludedFromWindowsMenu:", true)
		win.Send("setCollectionBehavior:", behaviorTransient|behaviorIgnoresCycle)
	}
	if o.Dark {
		name := objc.Const("NSAppearanceNameDarkAqua")
		if name == 0 {
			name = objc.Str("NSAppearanceNameDarkAqua")
		}
		win.Send("setAppearance:", objc.Class("NSAppearance").Send("appearanceNamed:", name))
	}
	if o.Icon != nil {
		setDockIcon(o.Icon)
	}
	w.placeInitial()
}

// frameFor — рамка окна целиком для содержимого width×height.
func (w *Window) frameFor(width, height int) objc.Rect {
	return w.win.Msg("frameRectForContentRect:",
		objc.Rect{Size: objc.Size{Width: float64(width), Height: float64(height)}}).Rect()
}

// placeInitial — сохранённое положение, если оно на каком-нибудь экране,
// иначе по центру.
func (w *Window) placeInitial() {
	o := w.opts
	if o.Position != nil {
		fr := w.frameFor(o.Width, o.Height)
		origin := fromTopLeft(o.Position.X, o.Position.Y, fr.Size.Height)
		corner := objc.Point{X: origin.X + 1, Y: origin.Y + fr.Size.Height - 1}
		if screenAt(corner) != 0 {
			w.win.Send("setFrame:display:", objc.Rect{Origin: origin, Size: fr.Size}, true)
			return
		}
	}
	w.center(o.Width, o.Height)
}

func (w *Window) center(width, height int) {
	screen := w.win.Get("screen")
	if screen == 0 {
		screen = objc.Class("NSScreen").Get("mainScreen")
	}
	if screen == 0 {
		return
	}
	vf := screen.Msg("visibleFrame").Rect()
	fr := w.frameFor(width, height)
	origin := objc.Point{
		X: vf.Origin.X + (vf.Size.Width-fr.Size.Width)/2,
		Y: vf.Origin.Y + (vf.Size.Height-fr.Size.Height)/2,
	}
	w.win.Send("setFrame:display:", objc.Rect{Origin: origin, Size: fr.Size}, true)
}

func (w *Window) createWebView() error {
	o := w.opts
	cfg := objc.New("WKWebViewConfiguration")
	defer cfg.Release()

	w.handler = handlerClass.Get("new")
	handlers[w.handler] = w
	w.ucc = cfg.Get("userContentController").Retain()
	w.ucc.Send("addScriptMessageHandler:name:", w.handler, "vwv")
	for _, scheme := range servedSchemes {
		cfg.Send("setURLSchemeHandler:forURLScheme:", w.handler, scheme)
	}
	markSchemesSecure(cfg)

	prefs := cfg.Get("preferences")
	prefs.Send("setJavaScriptCanOpenWindowsAutomatically:", true)
	if o.DevTools && prefs.Responds("_setDeveloperExtrasEnabled:") {
		prefs.Send("_setDeveloperExtrasEnabled:", true)
	}
	cfg.Send("setMediaTypesRequiringUserActionForPlayback:", 0)
	if prefs.Responds("setElementFullscreenEnabled:") {
		prefs.Send("setElementFullscreenEnabled:", true)
	}
	// getDisplayMedia в WKWebView — за закрытой настройкой.
	if prefs.Responds("_setScreenCaptureEnabled:") {
		prefs.Send("_setScreenCaptureEnabled:", true)
	}
	store := dataStore(w.app.opts.ID)
	if o.Profile != nil && o.Profile.store != 0 {
		store = o.Profile.store
	}
	if store != 0 {
		cfg.Send("setWebsiteDataStore:", store)
	}

	var bounds objc.Rect
	if !w.child {
		bounds = w.win.Get("contentView").Msg("bounds").Rect()
	}
	view := webViewClass.Send("alloc").Send("initWithFrame:configuration:", bounds, cfg)
	if view == 0 {
		return domain.ErrNoView
	}
	w.view = view
	byView[view] = w
	if !w.child {
		view.Send("setAutoresizingMask:", 2|16) // ширина и высота за окном
	}
	view.Send("setNavigationDelegate:", w.handler)
	view.Send("setUIDelegate:", w.handler)
	view.Send("setAllowsMagnification:", o.Zoom)
	if view.Responds("setInspectable:") {
		view.Send("setInspectable:", o.DevTools)
	}
	// Без своего фона страница до первого кадра — цвета окна, а прозрачная —
	// прозрачна.
	if view.Responds("_setDrawsBackground:") {
		view.Send("_setDrawsBackground:", false)
	}
	if !o.Transparent && view.Responds("setUnderPageBackgroundColor:") {
		bg := o.Background
		bg.A = 255
		view.Send("setUnderPageBackgroundColor:", nsColor(bg))
	}
	if w.child {
		view.Send("setHidden:", true)
		objc.ID(o.Parent).Send("addSubview:positioned:relativeTo:", view, 1, objc.ID(0)) // NSWindowAbove
	} else {
		w.win.Send("setContentView:", view)
		w.applyLayer()
	}
	view.Send("addObserver:forKeyPath:options:context:", w.handler, "title", 1, nil)

	w.addScript(bridgeScript(transportWebKit, o.Frameless))
	w.addScript(notificationScript)
	w.addScript(geolocationScript)
	// Esc выводит из полного экрана страницы: сам WebKit его здесь не ловит.
	w.addScript(`addEventListener('keydown', (e) => { if (e.key === 'Escape' && document.fullscreenElement) document.exitFullscreen() }, true)`)
	for _, js := range o.Init {
		w.addScript(js)
	}
	if o.NoContextMenu {
		w.addScript(`addEventListener('contextmenu', (e) => e.preventDefault(), true)`)
	}
	return nil
}

// addScript — скрипт во все следующие документы главной рамки, до их
// собственных скриптов.
func (w *Window) addScript(js string) {
	script := objc.Class("WKUserScript").Send("alloc").Send("initWithSource:injectionTime:forMainFrameOnly:",
		js, 0, true) // WKUserScriptInjectionTimeAtDocumentStart
	w.ucc.Send("addUserScript:", script)
	script.Release()
}

// dataStore — отдельное хранилище WebKit (куки, localStorage) для ID
// приложения, macOS 14+. Иначе — общее хранилище процесса.
func dataStore(id string) objc.ID {
	cls := objc.Class("WKWebsiteDataStore")
	if id == "" || !cls.Responds("dataStoreForIdentifier:") {
		return 0
	}
	uuid := objc.Class("NSUUID").Send("alloc").Send("initWithUUIDString:", uuidFor(id))
	if uuid == 0 {
		return 0
	}
	defer uuid.Release()
	return cls.Send("dataStoreForIdentifier:", uuid)
}

// --- Мост. ---

func (w *Window) onScriptMessage(msg objc.ID) {
	frame := msg.Get("frameInfo")
	// Мост есть только у главной рамки, как в WebView2: вложенные страницы
	// до приложения не дотягиваются.
	if !frame.Bool("isMainFrame") {
		return
	}
	o := w.opts
	if o.TrustOrigin != nil && !o.TrustOrigin(fromEngine(objc.GoURL(frame.Get("request").Get("URL")))) {
		return
	}
	body := msg.Get("body")
	if !body.Bool("isKindOfClass:", objc.Class("NSString")) {
		return
	}
	var m bridgeIn
	if json.Unmarshal([]byte(objc.GoStr(body)), &m) != nil {
		return
	}
	switch m.Kind {
	case "call":
		w.mu.Lock()
		fn := w.binds[m.Name]
		w.mu.Unlock()
		if strings.HasPrefix(m.Name, "vwv:") {
			fn = w.internalBind(m.Name)
		}
		go func() { w.post(callBind(m, fn)) }()
	case "win":
		w.windowOp(m.Op)
	case "paths":
		w.postNow(pathsReply(m.ID, w.matchFiles(m.Files)))
	}
}

func (w *Window) windowOp(op string) {
	switch op {
	case "minimize":
		w.win.Send("miniaturize:", nil)
	case "maximize":
		w.zoom()
	case "close":
		w.requestClose()
	case "drag":
		w.drag()
	}
}

// drag отдаёт перетаскивание системе. Сообщение страницы приходит после
// нажатия, поэтому система получает само нажатие, сохранённое sendEvent:, —
// если кнопка мыши ещё не отпущена.
func (w *Window) drag() {
	if w.lastDown == 0 || objc.Class("NSEvent").Int("pressedMouseButtons")&1 == 0 {
		return
	}
	if !w.ownZoom() {
		w.win.Send("performWindowDragWithEvent:", w.lastDown)
		return
	}
	// свой цикл и при своём развороте: сдвинутое развёрнутое окно — уже не развёрнуто
	w.dragLoop()
}

// dragLoop — окно со своим разворотом (ownZoom) тянется своим циклом: performWindowDragWithEvent: не пускает окно
// на строку меню, а setFrameOrigin: проходит через constrainFrameRect:toScreen:.
func (w *Window) dragLoop() {
	const mask = 1<<eventLeftMouseUp | 1<<eventLeftMouseDragged
	ns := objc.Class("NSEvent")
	start := ns.Msg("mouseLocation")
	origin := w.win.Msg("frame").Rect().Origin
	until := objc.Class("NSDate").Get("distantFuture")
	past := objc.Class("NSDate").Get("distantPast")
	// выше строки меню — только пока окно на неё заходит (dragLevel): с обычным уровнем система
	// окно на неё не пускает. Весь перенос высокий уровень держать нельзя — окно шло бы поверх
	// нижних панелей других программ (их уровень — строки состояния, ниже).
	if w.covers() {
		w.dragging = true
		// скругление (маска слоя страницы) — на время переноса долой: с ним каждый кадр окна
		// рисуется через отдельный проход, и под захватом экрана (RDP, VNC) перенос вставал
		if layer := w.view.Get("layer"); layer != 0 && !w.full {
			layer.Send("setMasksToBounds:", false)
			layer.Send("setCornerRadius:", 0.0)
		}
		defer func() {
			w.dragging = false
			w.coverMenuBar()
			w.setCorners()
		}()
	}
	for done := false; !done; {
		objc.Pool(func() {
			ev := w.app.ns.Send("nextEventMatchingMask:untilDate:inMode:dequeue:", mask, until, "NSEventTrackingRunLoopMode", true)
			if ev == 0 || ev.Int("type") == eventLeftMouseUp {
				done = true
				return
			}
			// уже пришедшие сдвиги — одним переносом: мышь удалённого рабочего стола (RDP, VNC —
			// CGEventPost) приходит пачками без слияния системой, и перенос окна с перерисовкой
			// страницы на каждый сдвиг копил очередь — окно отставало от курсора
			for {
				next := w.app.ns.Send("nextEventMatchingMask:untilDate:inMode:dequeue:", mask, past, "NSEventTrackingRunLoopMode", true)
				if next == 0 {
					break
				}
				if next.Int("type") == eventLeftMouseUp {
					done = true
					break
				}
			}
			at := ns.Msg("mouseLocation")
			// развёрнутое сдвинули — уже не развёрнуто; само нажатие (первое из двойного
			// щелчка) признак не снимает
			if w.full && (at.F[0] != start.F[0] || at.F[1] != start.F[1]) {
				w.full = false
				w.resized()
			}
			to := objc.Point{X: origin.X + at.F[0] - start.F[0], Y: origin.Y + at.F[1] - start.F[1]}
			if w.dragging {
				w.dragLevel(to)
			}
			w.win.Send("setFrameOrigin:", to)
		})
	}
}

// dragLevel — уровень переносимого окна CoverMenuBar перед сдвигом в to: выше строки меню,
// только если верх окна на неё заходит, иначе обычный.
func (w *Window) dragLevel(to objc.Point) {
	level := levelNormal
	if w.opts.AlwaysOnTop {
		level = levelFloating
	}
	if screen := w.win.Get("screen"); screen != 0 {
		sf := screen.Msg("frame").Rect()
		h := w.win.Msg("frame").Rect().Size.Height
		if to.Y+h > sf.Origin.Y+sf.Size.Height-menuBarHeight(screen) {
			level = levelAboveMenu
		}
	}
	if w.win.Int("level") != level {
		w.win.Send("setLevel:", level)
	}
}

// post отдаёт сообщение странице с любой горутины.
func (w *Window) post(json string) {
	w.app.Dispatch(func() { w.postNow(json) })
}

func (w *Window) postNow(json string) {
	if w.view == 0 || w.destroyed {
		return
	}
	w.view.Send("evaluateJavaScript:completionHandler:", "window.__vwv&&window.__vwv("+json+")", nil)
}

func (w *Window) emitMaximized() {
	data, _ := json.Marshal(bridgeEvent{Kind: "event", Name: eventMaximized, Payload: w.maximized})
	w.postNow(string(data))
}

// --- Файлы для vwebview.paths. ---

const maxFiles = 256

func (w *Window) rememberFiles(urls objc.ID) {
	for _, u := range objc.Items(urls) {
		if u.Bool("isFileURL") {
			w.files = append(w.files, objc.GoStr(u.Get("path")))
		}
	}
	if extra := len(w.files) - maxFiles; extra > 0 {
		w.files = append([]string(nil), w.files[extra:]...)
	}
}

// matchFiles — пути к файлам страницы по имени (и размеру, если он есть),
// сначала самые свежие. Ненайденных в ответе нет — как у WebView2.
func (w *Window) matchFiles(refs []fileRef) []string {
	paths := []string{}
	for _, ref := range refs {
		for i := len(w.files) - 1; i >= 0; i-- {
			p := w.files[i]
			if baseName(p) != ref.Name {
				continue
			}
			if ref.Size > 0 && fileSize(p) != ref.Size {
				continue
			}
			paths = append(paths, p)
			break
		}
	}
	return paths
}

// --- Адреса. ---

// Свои адреса (Serve) WebKit отдаёт обработчику только на своих схемах:
// https://app.localhost/ в движке — vwv-https://app.localhost/. Наружу
// (OnNavigate, URL, TrustOrigin) адрес уходит в прежнем виде.
const servedPrefix = "vwv-"

var servedSchemes = []string{"vwv-https", "vwv-http"}

func (w *Window) toEngine(u string) string {
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return u
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if bestRoute(w.routes, u) != nil {
		return servedPrefix + u
	}
	return u
}

func fromEngine(u string) string {
	if strings.HasPrefix(u, servedPrefix+"http://") || strings.HasPrefix(u, servedPrefix+"https://") {
		return u[len(servedPrefix):]
	}
	return u
}

// nsURL — NSURL из адреса. То, что NSURL не принимает как есть (пробелы,
// кириллица в пути), сначала экранируется.
func nsURL(s string) objc.ID {
	if u := objc.URL(s); u != 0 {
		return u
	}
	if p, err := url.Parse(s); err == nil {
		return objc.URL(p.String())
	}
	return 0
}

func (w *Window) navigate(u string) {
	u = w.toEngine(u)
	nsu := nsURL(u)
	if nsu == 0 {
		return
	}
	if nsu.Bool("isFileURL") {
		w.view.Send("loadFileURL:allowingReadAccessToURL:", nsu, nsu.Get("URLByDeletingLastPathComponent"))
		return
	}
	w.view.Send("loadRequest:", objc.Class("NSURLRequest").Send("requestWithURL:", nsu))
}

// --- Показ, фокус, закрытие. ---

// fullFrame — развёрнутое окно CoverMenuBar: до верха экрана, на месте строки меню; низ — над Dock
// и над нижней панелью другой программы (bottomBar). Окно стоит выше строки меню, а значит и выше
// такой панели, — зайди оно на неё, закрыло бы её.
func fullFrame(screen objc.ID) objc.Rect {
	vf := screen.Msg("visibleFrame").Rect()
	if bar := bottomBar(vf); bar > 0 {
		vf.Origin.Y += bar
		vf.Size.Height -= bar
	}
	sf := screen.Msg("frame").Rect()
	return objc.Rect{Origin: vf.Origin, Size: objc.Size{Width: vf.Size.Width, Height: sf.Origin.Y + sf.Size.Height - vf.Origin.Y}}
}

var cgWindowList uintptr

// bottomBar — высота чужой панели во всю ширину рабочей области vf у её низа, 0 — нет.
// Панель — окно выше обычных (уровень 1…100) и ниже 200 точек: место под себя у системы
// сторонние панели зарезервировать не могут. Уровень и рамка окна отдаются без разрешения
// на запись экрана.
func bottomBar(vf objc.Rect) float64 {
	if cgWindowList == 0 {
		cgWindowList = objc.Symbol(objc.Framework("CoreGraphics"), "CGWindowListCopyWindowInfo")
		if cgWindowList == 0 {
			return 0
		}
	}
	const onScreenOnly, excludeDesktop = 1, 16
	list := objc.ID(objc.Call(cgWindowList, uintptr(onScreenOnly|excludeDesktop), uintptr(0)).R0)
	if list == 0 {
		return 0
	}
	defer list.Release()
	me := objc.Class("NSProcessInfo").Get("processInfo").Int("processIdentifier")
	ph := primaryHeight()
	bar := 0.0
	for _, info := range objc.Items(list) {
		level := info.Send("objectForKey:", "kCGWindowLayer").Int("integerValue")
		if level < 1 || level > 100 || info.Send("objectForKey:", "kCGWindowOwnerPID").Int("intValue") == me {
			continue
		}
		if owner := objc.GoStr(info.Send("objectForKey:", "kCGWindowOwnerName")); owner == "Dock" || owner == "Window Server" {
			continue
		}
		b := info.Send("objectForKey:", "kCGWindowBounds")
		if b == 0 {
			continue
		}
		num := func(k string) float64 { return b.Send("objectForKey:", k).Msg("doubleValue").Float() }
		x, wd, h := num("X"), num("Width"), num("Height")
		bottom := ph - num("Y") - h // низ окна в координатах AppKit
		if wd < vf.Size.Width-2 || x > vf.Origin.X+2 || h >= 200 || bottom > vf.Origin.Y+2 || bottom+h <= vf.Origin.Y {
			continue
		}
		if top := bottom + h - vf.Origin.Y; top > bar {
			bar = top
		}
	}
	return bar
}

// covers — окно закрывает строку меню (WindowOptions.CoverMenuBar).
func (w *Window) covers() bool { return w.opts.Frameless && w.opts.CoverMenuBar && !w.child }

// zoomed — у окна CoverMenuBar — свой признак: по рамке разворот не узнать (isZoomed AppKit и
// сравнение с fullFrame ошибались, и второе нажатие снова разворачивало окно).
func (w *Window) zoomed() bool {
	if !w.ownZoom() {
		return w.win.Bool("isZoomed")
	}
	return w.full
}

// cornerRadius — скругление окна CoverMenuBar, как у системных окон.
const cornerRadius = 10

// setCorners — углы окна CoverMenuBar: скруглённые, у развёрнутого — прямые; без
// CoverMenuBar слой не обрезается — углы скругляет система.
func (w *Window) setCorners() {
	if w.child || w.view == 0 {
		return
	}
	layer := w.view.Get("layer")
	if layer == 0 {
		return
	}
	r := float64(cornerRadius)
	if w.full || !w.covers() {
		r = 0
	}
	layer.Send("setCornerRadius:", r)
	layer.Send("setMasksToBounds:", r > 0)
	w.win.Send("invalidateShadow")
}

// SetFullscreen — окно на весь экран, где оно стоит: строка меню и Dock спрятаны
// (presentationOptions программы), без отдельного Space системного полного экрана — он с окном
// без рамки работает плохо; false — рамка, что была, строка меню и Dock — назад.
func (w *Window) SetFullscreen(on bool) { w.do(func() { w.setFullscreen(on) }) }

// IsFullscreen — окно сейчас на весь экран (SetFullscreen).
func (w *Window) IsFullscreen() (v bool) {
	w.do(func() { v = w.fullscreen })
	return v
}

// SetSpace — системный полный экран (зелёная кнопка): окно уходит на свой рабочий стол, между
// ними — свайпом; false — назад. Переход анимированный: InSpace меняется по его окончании.
func (w *Window) SetSpace(on bool) {
	w.do(func() {
		if w.child || on == w.inSpace() {
			return
		}
		if w.fullscreen {
			w.setFullscreen(false)
		}
		w.win.Send("setCollectionBehavior:", w.win.Int("collectionBehavior")|behaviorFullScreen)
		w.win.Send("toggleFullScreen:", objc.ID(0))
	})
}

// InSpace — окно сейчас в системном полном экране (SetSpace).
func (w *Window) InSpace() (v bool) {
	w.do(func() { v = w.inSpace() })
	return v
}

func (w *Window) inSpace() bool { return w.win.Int("styleMask")&styleFullScreen != 0 }

// NSApplicationPresentationHideDock | NSApplicationPresentationHideMenuBar
const presentationHideAll = 2 | 8

func (w *Window) setFullscreen(on bool) {
	if w.child || on == w.fullscreen {
		return
	}
	app := objc.Class("NSApplication").Get("sharedApplication")
	if on {
		screen := w.win.Get("screen")
		if screen == 0 {
			return
		}
		w.fullscreenFrame = w.win.Msg("frame").Rect()
		w.fullscreen = true
		app.Send("setPresentationOptions:", presentationHideAll)
		w.win.Send("setFrame:display:", screen.Msg("frame").Rect(), true)
	} else {
		w.fullscreen = false
		app.Send("setPresentationOptions:", 0)
		w.win.Send("setFrame:display:", w.fullscreenFrame, true)
	}
}

// SetBackdrop — системный фон окна под страницей: "tabbed" и "mica" (спокойный, под окном;
// у Mac Mica Alt своего нет), "acrylic" (размытое стекло); "" — обычный фон
// (WindowOptions.Background). Страница при этом прозрачна:
// что видно сквозь неё, решает её CSS. Фон — NSVisualEffectView самым нижним подвидом страницы:
// contentView не меняется — вложенные в него чужие виды (окна сессий, сайты) остаются на месте.
func (w *Window) SetBackdrop(kind string) bool {
	ok := false
	w.do(func() { ok = w.setBackdrop(kind) })
	return ok
}

// Материалы NSVisualEffectView.
const (
	materialHUDWindow       = 13
	materialUnderWindowBack = 21
)

func (w *Window) setBackdrop(kind string) bool {
	if w.child || w.opts.Transparent {
		return false
	}
	material := 0
	switch kind {
	case "mica", "tabbed":
		material = materialUnderWindowBack
	case "acrylic":
		material = materialHUDWindow
	case "":
	default:
		return false
	}
	w.backdrop = kind
	if kind == "" {
		if w.effect == 0 {
			return true
		}
		w.effect.Send("removeFromSuperview")
		w.effect.Send("release")
		w.effect = 0
		if w.view.Responds("setUnderPageBackgroundColor:") {
			bg := w.opts.Background
			bg.A = 255
			w.view.Send("setUnderPageBackgroundColor:", nsColor(bg))
		}
		w.applyChrome()
		w.applyLayer()
		return true
	}
	if w.effect == 0 {
		bounds := w.view.Msg("bounds").Rect()
		fx := objc.Class("NSVisualEffectView").Send("alloc").Send("initWithFrame:", bounds)
		fx.Send("setBlendingMode:", 0) // NSVisualEffectBlendingModeBehindWindow
		fx.Send("setState:", 1)        // NSVisualEffectStateActive: и без фокуса
		fx.Send("setAutoresizingMask:", 2|16)
		w.view.Send("addSubview:positioned:relativeTo:", fx, -1, objc.ID(0)) // NSWindowBelow: под содержимым страницы
		w.effect = fx
	}
	w.effect.Send("setMaterial:", material)
	if w.view.Responds("setUnderPageBackgroundColor:") {
		w.view.Send("setUnderPageBackgroundColor:", objc.Class("NSColor").Get("clearColor"))
	}
	w.applyChrome()
	w.applyLayer()
	return true
}

// SetCoverMenuBar включает и выключает WindowOptions.CoverMenuBar на ходу: вид окна, разворот,
// перетаскивание. Развёрнутое окно остаётся развёрнутым — до верха экрана или под строкой меню.
func (w *Window) SetCoverMenuBar(on bool) {
	w.do(func() {
		if w.child || w.opts.CoverMenuBar == on {
			return
		}
		w.opts.CoverMenuBar = on
		w.applyChrome()
		if screen := w.win.Get("screen"); w.full && screen != 0 {
			w.win.Send("setFrame:display:", w.zoomFrame(screen), true)
		}
		w.applyLayer()
		// смена styleMask сбрасывает фокус клавиатуры
		w.win.Send("makeFirstResponder:", w.view)
		level := levelNormal
		if w.opts.AlwaysOnTop {
			level = levelFloating
		}
		w.win.Send("setLevel:", level)
		w.resized()
	})
}

// animateFrame — рамка окна плавно: место и размер вместе. setFrame:display:animate: у окна
// без заголовка сначала двигал окно к краю, потом растягивал.
func (w *Window) animateFrame(r objc.Rect) {
	ctx := objc.Class("NSAnimationContext")
	ctx.Send("beginGrouping")
	ctx.Get("currentContext").Send("setDuration:", 0.2)
	w.win.Get("animator").Send("setFrame:display:", r, true)
	ctx.Send("endGrouping")
}

// ownZoom — разворот свой, а не zoom:: у любого окна без рамки — у него isZoomed AppKit
// ошибался и прежнюю рамку не помнил («вернуть» окно не уменьшало).
func (w *Window) ownZoom() bool {
	return !w.child && w.opts.Frameless
}

// zoomFrame — рамка развёрнутого окна: до верха экрана (CoverMenuBar) или под строкой меню.
func (w *Window) zoomFrame(screen objc.ID) objc.Rect {
	if w.covers() {
		return fullFrame(screen)
	}
	// над нижней панелью другой программы, как fullFrame: иначе она подрезает окно сама,
	// посреди анимации разворота, и окно встаёт криво
	vf := screen.Msg("visibleFrame").Rect()
	if bar := bottomBar(vf); bar > 0 {
		vf.Origin.Y += bar
		vf.Size.Height -= bar
	}
	return vf
}

// zoom — развернуть или вернуть прежнюю рамку.
func (w *Window) zoom() {
	screen := w.win.Get("screen")
	if !w.ownZoom() || screen == 0 {
		w.win.Send("zoom:", nil)
		return
	}
	if w.full {
		w.full = false
		if w.normal.Size.Width == 0 { // открылось развёрнутым — прежней рамки нет
			w.center(w.opts.Width, w.opts.Height)
		} else {
			w.animateFrame(w.normal)
		}
		w.resized()
		return
	}
	w.normal = w.win.Msg("frame").Rect()
	w.full = true
	w.animateFrame(w.zoomFrame(screen))
	w.resized()
}

func (w *Window) show(activate bool) {
	if w.child {
		w.view.Send("setHidden:", false)
		if activate {
			w.view.Get("window").Send("makeFirstResponder:", w.view)
		}
		return
	}
	if w.maximizeOnShow {
		w.maximizeOnShow = false
		if !w.zoomed() {
			w.zoom()
		}
	}
	if activate {
		w.app.ns.Send("activateIgnoringOtherApps:", true)
		w.win.Send("makeKeyAndOrderFront:", nil)
	} else {
		w.win.Send("orderFrontRegardless")
	}
}

func (w *Window) focus() {
	if w.win.Bool("isMiniaturized") {
		w.win.Send("deminiaturize:", nil)
	}
	w.app.ns.Send("activateIgnoringOtherApps:", true)
	w.win.Send("makeKeyAndOrderFront:", nil)
}

// requestClose — как крестик: OnClose может отказать.
func (w *Window) requestClose() {
	if w.destroyed {
		return
	}
	if w.opts.OnClose != nil && !w.opts.OnClose(w) {
		return
	}
	w.win.Send("close")
}

func (w *Window) destroy() {
	if w.destroyed {
		return
	}
	if w.child {
		w.view.Send("removeFromSuperview")
		w.cleanup()
		return
	}
	if w.win == 0 {
		return
	}
	// close зовёт windowWillClose:, а тот — cleanup.
	w.win.Send("close")
	if !w.destroyed {
		w.cleanup()
	}
}

// cleanup — окно закрыто: отпустить WebKit и всё, что на нём держится.
func (w *Window) cleanup() {
	if w.destroyed {
		return
	}
	w.destroyed = true
	if w.view != 0 {
		w.view.Send("removeObserver:forKeyPath:", w.handler, "title")
		w.view.Send("stopLoading")
		w.view.Send("setNavigationDelegate:", nil)
		w.view.Send("setUIDelegate:", nil)
	}
	if w.ucc != 0 {
		// Обработчик сообщений держит контроллер, а контроллер — движок.
		w.ucc.Send("removeScriptMessageHandlerForName:", "vwv")
		w.ucc.Send("removeAllUserScripts")
		w.ucc.Release()
		w.ucc = 0
	}
	for task := range w.tasks {
		task.Release()
	}
	w.tasks = nil
	w.lastDown.Release()
	w.lastDown = 0
	w.win.Send("setDelegate:", nil)

	delete(windows, w.win)
	delete(byView, w.view)
	delete(handlers, w.handler)
	if w.opts.OnDestroy != nil {
		w.opts.OnDestroy(w)
	}
	w.app.untrack(w, !w.child)

	// AppKit ещё доделывает закрытие: отпускаем, когда опустеет пул.
	view, handler, win := w.view, w.handler, w.win
	objc.Async(func() { view.Release(); handler.Release(); win.Release() })
}

// menuBarHeight — высота строки меню экрана, с вырезом камеры.
func menuBarHeight(screen objc.ID) float64 {
	h := objc.Class("NSStatusBar").Get("systemStatusBar").Msg("thickness").Float()
	if screen.Responds("safeAreaInsets") {
		if top := screen.Msg("safeAreaInsets").F[0]; top > h {
			h = top
		}
	}
	return h
}

// coverMenuBar — окно CoverMenuBar зашло на строку меню (развёрнуто или перетащено): пока оно в
// фокусе, оно выше строки меню и закрывает её; ушло из фокуса — обычный уровень, строка видна.
func (w *Window) coverMenuBar() {
	if !w.covers() || w.dragging {
		return
	}
	cover := false
	if screen := w.win.Get("screen"); screen != 0 && w.win.Bool("isKeyWindow") && !w.win.Bool("isMiniaturized") {
		fr := w.win.Msg("frame").Rect()
		sf := screen.Msg("frame").Rect()
		cover = fr.Origin.Y+fr.Size.Height > sf.Origin.Y+sf.Size.Height-menuBarHeight(screen)
	}
	level := levelNormal
	switch {
	case cover:
		level = levelAboveMenu
	case w.opts.AlwaysOnTop:
		level = levelFloating
	}
	if w.win.Int("level") != level {
		w.win.Send("setLevel:", level)
	}
}

func (w *Window) resized() {
	w.coverMenuBar()
	if w.covers() {
		w.setCorners()
	}
	if max := w.zoomed(); max != w.maximized {
		w.maximized = max
		w.emitMaximized()
	}
	if w.opts.OnResize != nil {
		w.opts.OnResize(w)
	}
}

// --- Классы окна и движка. ---

var (
	windowClassOnce sync.Once
	windowClass     objc.ID
	webViewClass    objc.ID
)

func defineWindowClasses() {
	windowClassOnce.Do(func() {
		on := func(fn func(w *Window, f *objc.Frame)) func(*objc.Frame) {
			return func(f *objc.Frame) {
				if w := windows[f.Self()]; w != nil && !w.destroyed {
					fn(w, f)
				}
			}
		}
		windowClass = objc.Define("VWVWindow", "NSWindow", []string{"NSWindowDelegate"}, []objc.Method{
			// Окно без рамки иначе не получило бы клавиатуру.
			{Sel: "canBecomeKeyWindow", Types: "B@:", Fn: func(f *objc.Frame) { f.ReturnBool(true) }},
			{Sel: "canBecomeMainWindow", Types: "B@:", Fn: func(f *objc.Frame) { f.ReturnBool(true) }},
			{Sel: "sendEvent:", Types: "v@:@", Fn: func(f *objc.Frame) {
				ev := f.ArgID(0)
				if w := windows[f.Self()]; w != nil && ev.Int("type") == eventLeftMouseDown {
					w.lastDown.Release()
					w.lastDown = ev.Retain()
				}
				f.Self().Super(windowClass, "sendEvent:", ev)
			}},
			// Cmd+W и кнопка закрытия: через OnClose. У окна без рамки кнопка
			// спрятана, и системный performClose: только пискнул бы.
			{Sel: "performClose:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) { w.requestClose() })},
			{Sel: "windowShouldClose:", Types: "B@:@", Fn: func(f *objc.Frame) {
				w := windows[f.Self()]
				f.ReturnBool(w == nil || w.opts.OnClose == nil || w.opts.OnClose(w))
			}},
			{Sel: "windowWillClose:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) { w.cleanup() })},
			{Sel: "windowDidResize:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) { w.resized() })},
			{Sel: "windowWillEnterFullScreen:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) { w.hideButtons(false) })},
			{Sel: "windowDidExitFullScreen:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) {
				if w.opts.Frameless && !w.covers() {
					w.hideButtons(true)
				}
			})},
			{Sel: "windowDidMiniaturize:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) { w.resized() })},
			{Sel: "windowDidDeminiaturize:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) { w.resized() })},
			// AppKit не пускает окно под строку меню; CoverMenuBar — пускаем, но не выше экрана,
			// иначе верх окна не достать.
			{Sel: "constrainFrameRect:toScreen:", Types: rectType + "@:" + rectType + "@", Fn: func(f *objc.Frame) {
				r, screen := f.ArgRect(), objc.ID(f.X(2))
				w := windows[f.Self()]
				// на весь экран (SetFullscreen) — рамка как есть: во весь экран, на месте строки меню
				if w != nil && w.fullscreen {
					f.ReturnRect(r)
					return
				}
				if w == nil || !w.covers() || screen == 0 {
					f.ReturnRect(f.Self().Super(windowClass, "constrainFrameRect:toScreen:", r, screen).Rect())
					return
				}
				sf := screen.Msg("frame").Rect()
				if top := sf.Origin.Y + sf.Size.Height; r.Origin.Y+r.Size.Height > top {
					r.Origin.Y = top - r.Size.Height
				}
				f.ReturnRect(r)
			}},
			// Развёрнутое окно CoverMenuBar — до верха экрана, на месте строки меню; низ — над Dock.
			{Sel: "windowWillUseStandardFrame:defaultFrame:", Types: rectType + "@:@" + rectType, Fn: func(f *objc.Frame) {
				r := f.ArgRect()
				w := windows[f.Self()]
				if screen := f.Self().Get("screen"); w != nil && w.covers() && screen != 0 {
					r = fullFrame(screen)
				}
				f.ReturnRect(r)
			}},
			{Sel: "windowDidMove:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) {
				w.coverMenuBar()
				if w.opts.OnMove != nil {
					w.opts.OnMove(w)
				}
			})},
			{Sel: "windowDidBecomeKey:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) {
				w.coverMenuBar()
				if w.opts.OnFocus != nil {
					w.opts.OnFocus(w, true)
				}
			})},
			{Sel: "windowDidResignKey:", Types: "v@:@", Fn: on(func(w *Window, _ *objc.Frame) {
				w.coverMenuBar()
				if w.opts.OnFocus != nil {
					w.opts.OnFocus(w, false)
				}
			})},
		})

		webViewClass = objc.Define("VWVWebView", "WKWebView", nil, []objc.Method{
			// Щелчок по неактивному окну сразу доходит до страницы: иначе
			// заголовок страницы не тянется с первого нажатия.
			{Sel: "acceptsFirstMouse:", Types: "B@:@", Fn: func(f *objc.Frame) { f.ReturnBool(true) }},
			// Иначе прозрачный заголовок окна без рамки тянул бы окно сам и
			// съедал щелчки в верхней полосе страницы.
			{Sel: "mouseDownCanMoveWindow", Types: "B@:", Fn: func(f *objc.Frame) { f.ReturnBool(false) }},
			// Пути перетащенных файлов: странице WebKit их не называет.
			{Sel: "performDragOperation:", Types: "B@:@", Fn: func(f *objc.Frame) {
				if w := byView[f.Self()]; w != nil {
					w.rememberDropped(f.ArgID(0))
				}
				f.ReturnBool(f.Self().Super(webViewClass, "performDragOperation:", f.ArgID(0)).Bool())
			}},
		})

		defineHandlerClass()
	})
}

func (w *Window) rememberDropped(info objc.ID) {
	pb := info.Get("draggingPasteboard")
	opts := objc.Dict(
		[]objc.ID{objc.Const("NSPasteboardURLReadingFileURLsOnlyKey")},
		[]objc.ID{objc.NumBool(true)},
	)
	urls := pb.Send("readObjectsForClasses:options:", objc.Array(objc.Class("NSURL")), opts)
	w.rememberFiles(urls)
}

// --- Публичные методы. Безопасны из любой горутины. ---

// Native — NSWindow окна.
func (w *Window) Native() uintptr { return uintptr(w.win) }

func (w *Window) do(fn func()) {
	w.app.sync(func() {
		if !w.destroyed && w.view != 0 {
			fn()
		}
	})
}

func (w *Window) Navigate(url string) { w.do(func() { w.navigate(url) }) }

func (w *Window) SetHTML(html string) {
	w.do(func() { w.view.Send("loadHTMLString:baseURL:", html, nil) })
}

func (w *Window) Reload() { w.do(func() { w.view.Send("reload") }) }

// URL — адрес открытой страницы.
func (w *Window) URL() (u string) {
	w.do(func() { u = fromEngine(objc.GoURL(w.view.Get("URL"))) })
	return u
}

// Eval выполняет скрипт в странице, не дожидаясь результата.
func (w *Window) Eval(js string) {
	w.app.Dispatch(func() {
		if !w.destroyed && w.view != 0 {
			w.view.Send("evaluateJavaScript:completionHandler:", js, nil)
		}
	})
}

// AddInit добавляет скрипт ко всем следующим документам.
func (w *Window) AddInit(js string) error {
	err := domain.ErrClosed
	w.do(func() {
		w.addScript(js)
		err = nil
	})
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

// Serve отдаёт запросы к адресам с префиксом prefix обработчику h. Префикс —
// схема http или https и хост, например "https://app.localhost/".
func (w *Window) Serve(prefix string, h http.Handler) {
	w.mu.Lock()
	w.routes = append(w.routes, route{prefix: prefix, handler: h})
	w.mu.Unlock()
}

// OpenDevTools открывает инспектор WebKit (нужен DevTools).
func (w *Window) OpenDevTools() {
	w.do(func() {
		if !w.view.Responds("_inspector") {
			return
		}
		if insp := w.view.Get("_inspector"); insp.Responds("show") {
			insp.Send("show")
		}
	})
}

func (w *Window) SetTitle(title string) { w.do(func() { w.win.Send("setTitle:", title) }) }

// SetZoom — масштаб страницы (1 — как есть): pageZoom WKWebView. В отличие от WebView2,
// devicePixelRatio он не меняет — место на странице в точках окна = CSS-пиксели × z.
func (w *Window) SetZoom(z float64) {
	w.do(func() {
		if w.view != 0 && z > 0 && w.view.Responds("setPageZoom:") {
			w.view.Send("setPageZoom:", z)
		}
	})
}

// Show показывает окно и отдаёт ему фокус.
func (w *Window) Show() { w.do(func() { w.show(true) }) }

// ShowInactive показывает окно, не забирая фокус.
func (w *Window) ShowInactive() { w.do(func() { w.show(false) }) }

func (w *Window) Hide() {
	w.do(func() {
		if w.child {
			w.view.Send("setHidden:", true)
			return
		}
		w.win.Send("orderOut:", nil)
		w.coverMenuBar()
	})
}

// SetFrame — место встроенного окна внутри родителя: точки, начало — левый верхний угол.
func (w *Window) SetFrame(x, y, width, height int) {
	w.do(func() {
		if !w.child {
			return
		}
		parent := w.view.Get("superview")
		fy := float64(y)
		if !parent.Bool("isFlipped") {
			fy = parent.Msg("bounds").Rect().Size.Height - float64(y) - float64(height)
		}
		w.view.Send("setFrame:", objc.Rect{
			Origin: objc.Point{X: float64(x), Y: fy},
			Size:   objc.Size{Width: float64(max(width, 0)), Height: float64(max(height, 0))},
		})
	})
}

// SetParent — встроенный вид — в другой NSView (обычно contentView другого окна), скрытым:
// место и показ — заново. Страница и её состояние остаются.
func (w *Window) SetParent(parent uintptr) {
	w.do(func() {
		if !w.child || parent == 0 || objc.ID(parent) == w.view.Get("superview") {
			return
		}
		w.view.Retain()
		w.view.Send("removeFromSuperview")
		w.view.Send("setHidden:", true)
		objc.ID(parent).Send("addSubview:positioned:relativeTo:", w.view, 1, objc.ID(0)) // NSWindowAbove
		w.view.Release()
		w.opts.Parent = parent
	})
}

// ParentMoved — в WebKit всплывающее само следует за окном.
func (w *Window) ParentMoved() {}

func (w *Window) GoBack()    { w.do(func() { w.view.Send("goBack") }) }
func (w *Window) GoForward() { w.do(func() { w.view.Send("goForward") }) }

func (w *Window) CanGoBack() (v bool) {
	w.do(func() { v = w.view.Bool("canGoBack") })
	return v
}

// Capture — снимок видимой страницы, JPEG в памяти; ждёт WebKit не дольше timeout. Не с
// главного потока: ответ приходит через него же.
func (w *Window) Capture(timeout time.Duration) ([]byte, error) {
	ans := objc.NewAnswer(true)
	if !w.app.Dispatch(func() {
		if !w.destroyed && w.view != 0 {
			w.view.Send("takeSnapshotWithConfiguration:completionHandler:", objc.ID(0), ans.Block())
		}
	}) {
		return nil, domain.ErrClosed
	}
	v, ok := ans.Wait(timeout)
	if !ok || v == 0 {
		return nil, domain.ErrNoView
	}
	img := objc.ID(v)
	var out []byte
	w.app.sync(func() {
		defer img.Release()
		rep := objc.Class("NSBitmapImageRep").Send("imageRepWithData:", img.Get("TIFFRepresentation"))
		if rep == 0 {
			return
		}
		data := rep.Send("representationUsingType:properties:", 3, objc.Class("NSDictionary").Get("dictionary")) // NSBitmapImageFileTypeJPEG
		out = objc.GoBytes(data)
	})
	if len(out) == 0 {
		return nil, domain.ErrNoView
	}
	return out, nil
}

// BrowserPID — процессы WebKit общие и не наши: 0.
func (w *Window) BrowserPID() int { return 0 }

// Focus выводит окно на передний план.
func (w *Window) Focus() { w.do(w.focus) }

func (w *Window) Minimize() { w.do(func() { w.win.Send("miniaturize:", nil) }) }

func (w *Window) Maximize() {
	w.do(func() {
		if !w.zoomed() {
			w.zoom()
		}
	})
}

// Restore снимает разворот и сворачивание.
func (w *Window) Restore() {
	w.do(func() {
		switch {
		case w.win.Bool("isMiniaturized"):
			w.win.Send("deminiaturize:", nil)
		case w.zoomed():
			w.zoom()
		}
	})
}

func (w *Window) IsMaximized() (v bool) {
	w.do(func() { v = w.zoomed() })
	return v
}

func (w *Window) IsMinimized() (v bool) {
	w.do(func() { v = w.win.Bool("isMiniaturized") })
	return v
}

func (w *Window) IsVisible() (v bool) {
	w.do(func() { v = w.win.Bool("isVisible") })
	return v
}

// IsFocused — окно принимает клавиатуру, и приложение активно.
func (w *Window) IsFocused() (v bool) {
	w.do(func() { v = w.win.Bool("isKeyWindow") && w.app.ns.Bool("isActive") })
	return v
}

// Center ставит окно по центру его экрана.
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
	frame := w.win.Msg("frame").Rect()
	content := w.win.Msg("contentRectForFrameRect:", frame).Rect()
	b := toRect(frame)
	b.Width, b.Height = round(content.Size.Width), round(content.Size.Height)
	return b
}

// SetBounds ставит окно в точку и задаёт размер содержимого.
func (w *Window) SetBounds(b domain.Rect) {
	w.do(func() {
		fr := w.frameFor(b.Width, b.Height)
		origin := fromTopLeft(b.X, b.Y, fr.Size.Height)
		w.win.Send("setFrame:display:", objc.Rect{Origin: origin, Size: fr.Size}, true)
	})
}

// SetSize меняет размер содержимого, не двигая верхний левый угол.
func (w *Window) SetSize(width, height int) {
	w.do(func() {
		cur := w.win.Msg("frame").Rect()
		fr := w.frameFor(width, height)
		top := cur.Origin.Y + cur.Size.Height
		origin := objc.Point{X: cur.Origin.X, Y: top - fr.Size.Height}
		w.win.Send("setFrame:display:", objc.Rect{Origin: origin, Size: fr.Size}, true)
	})
}

func (w *Window) SetPosition(x, y int) {
	w.do(func() {
		w.win.Send("setFrameTopLeftPoint:", objc.Point{X: float64(x), Y: primaryHeight() - float64(y)})
	})
}

func (w *Window) SetAlwaysOnTop(on bool) {
	w.do(func() {
		w.opts.AlwaysOnTop = on
		w.coverMenuBar()
		if !w.covers() {
			level := levelNormal
			if on {
				level = levelFloating
			}
			w.win.Send("setLevel:", level)
		}
	})
}

// SetIcon — значок приложения в Dock: своих значков у окон в macOS нет.
func (w *Window) SetIcon(img image.Image) { w.do(func() { setDockIcon(img) }) }

func setDockIcon(img image.Image) {
	if ns := nsImage(img, 0); ns != 0 {
		objc.Class("NSApplication").Get("sharedApplication").Send("setApplicationIconImage:", ns)
	}
}

// SetOverlay — наклейка на значке в Dock (счётчик). Текст — description,
// пустой — точка. nil убирает.
func (w *Window) SetOverlay(img image.Image, description string) {
	w.do(func() {
		tile := w.app.ns.Get("dockTile")
		if img == nil {
			tile.Send("setBadgeLabel:", nil)
			return
		}
		if description == "" {
			description = "●"
		}
		tile.Send("setBadgeLabel:", description)
	})
}

// Flash подпрыгивает значком в Dock, пока приложение не активируют.
func (w *Window) Flash() {
	w.do(func() { w.app.ns.Send("requestUserAttention:", 0) }) // NSCriticalRequest: до активации
}

// Close просит окно закрыться — так же, как крестик: OnClose может отказать.
func (w *Window) Close() {
	w.app.Dispatch(func() {
		if !w.destroyed {
			w.requestClose()
		}
	})
}

// Destroy закрывает окно без вопросов.
func (w *Window) Destroy() { w.app.sync(w.destroy) }
