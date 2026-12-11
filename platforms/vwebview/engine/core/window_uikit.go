//go:build darwin && arm64 && vwvios

package core

import (
	"encoding/json"
	"image"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"vwebview/engine/domain"
	"vwebview/engine/system"
	"vwebview/platform/darwin/objc"
)

// Окна по их обработчику WebKit и по самому WKWebView. Только главный поток.
var (
	handlers = map[objc.ID]*Window{}
	byView   = map[objc.ID]*Window{}
)

// Window — полноэкранный WKWebView в корневом контроллере.
type Window struct {
	app     *App
	opts    WindowOptions
	view    objc.ID // WKWebView
	handler objc.ID // VWVHandler: мост, навигация, диалоги, свои адреса
	ucc     objc.ID // WKUserContentController

	// Только главный поток.
	destroyed bool
	tasks     map[objc.ID]bool

	mu     sync.Mutex
	binds  map[string]domain.BindFunc
	routes []route
}

func newWindow(a *App, opts WindowOptions) *Window {
	return &Window{
		app:   a,
		opts:  opts,
		binds: map[string]domain.BindFunc{},
		tasks: map[objc.ID]bool{},
	}
}

// attach создаёт WKWebView и кладёт его в корневой контроллер. Только главный
// поток, после запуска цикла.
func (w *Window) attach() {
	defineHandlerClass()
	cfg := objc.New("WKWebViewConfiguration")
	defer cfg.Release()

	w.handler = handlerClass.Get("new")
	handlers[w.handler] = w
	w.ucc = cfg.Get("userContentController").Retain()
	w.ucc.Send("addScriptMessageHandler:name:", w.handler, "vwv")
	// Свою схему (Serve) регистрируем, только если есть маршруты: без Serve
	// она не нужна. Serve зовут до Run.
	w.mu.Lock()
	hasRoutes := len(w.routes) > 0
	w.mu.Unlock()
	if hasRoutes {
		for _, scheme := range servedSchemes {
			cfg.Send("setURLSchemeHandler:forURLScheme:", w.handler, scheme)
		}
		markSchemesSecure(cfg)
	}

	prefs := cfg.Get("preferences")
	prefs.Send("setJavaScriptCanOpenWindowsAutomatically:", true)
	cfg.Send("setMediaTypesRequiringUserActionForPlayback:", 0)
	cfg.Send("setAllowsInlineMediaPlayback:", true)

	root := w.app.rootVC.Get("view")
	bounds := root.Msg("bounds").Rect()
	view := objc.Class("WKWebView").Send("alloc").Send("initWithFrame:configuration:", bounds, cfg)
	if view == 0 {
		return
	}
	w.view = view
	byView[view] = w
	view.Send("setAutoresizingMask:", 2|16) // ширина и высота за родителем
	view.Send("setNavigationDelegate:", w.handler)
	view.Send("setUIDelegate:", w.handler)
	view.Send("setAllowsBackForwardNavigationGestures:", true)
	// Страница сама во весь экран (viewport-fit=cover, отступы — env() и
	// --vwv-*): прокрутка не отодвигает её от выреза и строки состояния и не
	// кладёт поверх края свой эффект (iOS 26+). Иначе там полоса цвета окна
	// вместо страницы.
	scroll := view.Get("scrollView")
	scroll.Send("setContentInsetAdjustmentBehavior:", 2) // UIScrollViewContentInsetAdjustmentNever
	for _, edge := range []string{"topEdgeEffect", "bottomEdgeEffect"} {
		if scroll.Responds(edge) {
			scroll.Get(edge).Send("setHidden:", true)
		}
	}
	if view.Responds("setInspectable:") {
		view.Send("setInspectable:", w.opts.DevTools)
	}
	if w.opts.NoInputAccessory {
		hideInputAccessory(view)
	}
	root.Send("addSubview:", view)
	w.applyBackground(w.opts.Background)

	w.addScript(bridgeScript(transportWebKit, false))
	for _, js := range w.opts.Init {
		w.addScript(js)
	}
	if w.opts.NoContextMenu {
		w.addScript(`addEventListener('contextmenu', (e) => e.preventDefault(), true)`)
	}
	view.Send("addObserver:forKeyPath:options:context:", w.handler, "title", 1, nil)

	switch {
	case w.opts.HTML != "":
		w.view.Send("loadHTMLString:baseURL:", w.opts.HTML, nil)
	case w.opts.URL != "":
		w.navigate(w.opts.URL)
	}
}

// hideInputAccessory убирает полосу над клавиатурой. Открытой настройки у
// WKWebView нет: полосу отдаёт его внутренний вид с содержимым (WKContentView),
// он же первый ответчик при вводе. Подменяем ему класс наследником, у которого
// inputAccessoryView пуст. Имя класса закрытое, поэтому ищем по приставке и
// молча выходим, если система его переименовала, — полоса просто останется.
func hideInputAccessory(view objc.ID) {
	for _, sub := range objc.Items(view.Get("scrollView").Get("subviews")) {
		name := objc.GoStr(sub.Get("class").Get("description"))
		if !strings.HasPrefix(name, "WKContent") {
			continue
		}
		cls := objc.Define("VWV"+name, name, nil, []objc.Method{
			{Sel: "inputAccessoryView", Types: "@@:", Fn: func(f *objc.Frame) { f.ReturnID(0) }},
		})
		objc.SetClass(sub, cls)
	}
}

// applyBackground красит всё, что лежит под страницей: окно, корневой вид,
// сам WKWebView и его прокрутку. Это видно в просветах — в скруглённых углах
// клавиатуры, при оттяжке прокрутки, пока страница не отрисовалась. Без
// этого там чёрный цвет окна, а не цвет страницы. Только главный поток.
func (w *Window) applyBackground(c domain.Color) {
	if w.view == 0 {
		return
	}
	c.A = 255
	col := uiColor(c)
	root := w.app.rootVC.Get("view")
	root.Send("setBackgroundColor:", col)
	if win := root.Get("window"); win != 0 {
		win.Send("setBackgroundColor:", col)
	}
	w.view.Send("setBackgroundColor:", col)
	w.view.Get("scrollView").Send("setBackgroundColor:", col)
	if w.view.Responds("setUnderPageBackgroundColor:") { // iOS 15+
		w.view.Send("setUnderPageBackgroundColor:", col)
	}
}

func uiColor(c domain.Color) objc.ID {
	return objc.Class("UIColor").Send("colorWithRed:green:blue:alpha:",
		float64(c.R)/255, float64(c.G)/255, float64(c.B)/255, float64(c.A)/255)
}

func (w *Window) addScript(js string) {
	script := objc.Class("WKUserScript").Send("alloc").Send("initWithSource:injectionTime:forMainFrameOnly:",
		js, 0, true) // WKUserScriptInjectionTimeAtDocumentStart
	w.ucc.Send("addUserScript:", script)
	script.Release()
}

// --- Мост. ---

func (w *Window) onScriptMessage(msg objc.ID) {
	frame := msg.Get("frameInfo")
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
		if fn == nil && strings.HasPrefix(m.Name, "vwv:") {
			fn = privacyBind(m.Name)
		}
		go func() { w.post(callBind(m, fn)) }()
	case "win":
		// На iOS окно одно и во весь экран: сворачивать и тянуть нечего.
	case "paths":
		w.postNow(pathsReply(m.ID, nil))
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

// --- Адреса (Serve). ---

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

func (w *Window) match(u string) http.Handler {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bestRoute(w.routes, u)
}

// markSchemesSecure просит WebKit считать свои схемы безопасными, как https.
func markSchemesSecure(cfg objc.ID) {
	pool := cfg.Get("processPool")
	if !pool.Responds("_registerURLSchemeAsSecure:") {
		return
	}
	for _, s := range servedSchemes {
		pool.Send("_registerURLSchemeAsSecure:", s)
	}
}

// --- Навигация и заголовок. ---

var webSchemes = map[string]bool{
	"http": true, "https": true, "file": true, "about": true, "data": true,
	"blob": true, "javascript": true, "vwv-http": true, "vwv-https": true,
}

func schemeOf(u string) string {
	if i := strings.IndexByte(u, ':'); i > 0 {
		return strings.ToLower(u[:i])
	}
	return ""
}

func (w *Window) decideNavigation(action objc.ID) int {
	target := action.Get("targetFrame")
	if target == 0 || !target.Bool("isMainFrame") {
		return policyAllow
	}
	u := objc.GoURL(action.Get("request").Get("URL"))
	if engine := w.toEngine(u); engine != u {
		w.app.Dispatch(func() {
			if !w.destroyed {
				w.navigate(u)
			}
		})
		return policyCancel
	}
	if !webSchemes[schemeOf(u)] {
		if action.Int("navigationType") == navigationLinkActivated {
			openExternal(u)
		}
		return policyCancel
	}
	if w.opts.OnNavigate != nil && !w.opts.OnNavigate(w, fromEngine(u)) {
		return policyCancel
	}
	return policyAllow
}

func openExternal(u string) {
	if nsu := nsURL(u); nsu != 0 {
		app := objc.Class("UIApplication").Get("sharedApplication")
		app.Send("openURL:options:completionHandler:", nsu, objc.New("NSDictionary").Autorelease(), nil)
	}
}

func (w *Window) loaded(ok bool) {
	w.pushInsets()
	if w.opts.OnLoad != nil {
		w.opts.OnLoad(w, fromEngine(objc.GoURL(w.view.Get("URL"))), ok)
	}
}

func (w *Window) titleChanged() {
	title := objc.GoStr(w.view.Get("title"))
	if w.opts.OnTitle != nil {
		w.opts.OnTitle(w, title)
	}
}

// pushInsets отдаёт странице безопасные отступы (вырез, строка состояния,
// домашний индикатор) переменными --vwv-* и событием insets.
func (w *Window) pushInsets() {
	if w.view == 0 {
		return
	}
	in := w.view.Msg("safeAreaInsets")
	// safeAreaInsets возвращает UIEdgeInsets (top,left,bottom,right) в d0–d3.
	top, left, bottom, right := int(in.F[0]), int(in.F[1]), int(in.F[2]), int(in.F[3])
	payload, _ := json.Marshal(map[string]int{"top": top, "bottom": bottom, "left": left, "right": right})
	js := `(function(){var s=document.documentElement&&document.documentElement.style;if(s){` +
		setVar("top", top) + setVar("bottom", bottom) + setVar("left", left) + setVar("right", right) +
		`}window.vwebview&&window.vwebview.__emit&&window.vwebview.__emit('insets',` + string(payload) + `)})()`
	w.postInsets(js)
}

func setVar(name string, v int) string {
	return "s.setProperty('--vwv-" + name + "','" + strconv.Itoa(v) + "px');"
}

func (w *Window) postInsets(js string) {
	if w.view == 0 || w.destroyed {
		return
	}
	w.view.Send("evaluateJavaScript:completionHandler:", js, nil)
}

// --- Открытое API Window. ---

func (w *Window) Native() uintptr { return uintptr(w.view) }

func (w *Window) do(fn func()) {
	w.app.sync(func() {
		if !w.destroyed && w.view != 0 {
			fn()
		}
	})
}

func (w *Window) Navigate(u string) { w.do(func() { w.navigate(u) }) }

func (w *Window) SetHTML(html string) {
	w.do(func() { w.view.Send("loadHTMLString:baseURL:", html, nil) })
}

func (w *Window) Reload() { w.do(func() { w.view.Send("reload") }) }

func (w *Window) URL() (u string) {
	w.do(func() { u = fromEngine(objc.GoURL(w.view.Get("URL"))) })
	return u
}

func (w *Window) Eval(js string) {
	w.app.Dispatch(func() {
		if !w.destroyed && w.view != 0 {
			w.view.Send("evaluateJavaScript:completionHandler:", js, nil)
		}
	})
}

func (w *Window) AddInit(js string) error {
	err := domain.ErrClosed
	w.do(func() {
		w.addScript(js)
		err = nil
	})
	return err
}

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

func (w *Window) Emit(name string, payload any) error {
	data, err := json.Marshal(bridgeEvent{Kind: "event", Name: name, Payload: payload})
	if err != nil {
		return err
	}
	w.post(string(data))
	return nil
}

func (w *Window) Serve(prefix string, h http.Handler) {
	w.mu.Lock()
	w.routes = append(w.routes, route{prefix: prefix, handler: h})
	w.mu.Unlock()
}

func (w *Window) OpenDevTools() {}

func (w *Window) SetZoom(float64) {}

func (w *Window) SetTitle(string) {}

// Окно на iOS одно и во весь экран: оконные операции — пустые.
func (w *Window) Show()             {}
func (w *Window) ShowInactive()     {}
func (w *Window) Hide()             {}
func (w *Window) Focus()            {}
func (w *Window) Minimize()         {}
func (w *Window) Maximize()         {}
func (w *Window) Restore()          {}
func (w *Window) IsMaximized() bool { return true }
func (w *Window) IsMinimized() bool { return false }
func (w *Window) IsVisible() bool   { return true }
func (w *Window) IsFocused() bool   { return true }
func (w *Window) Center()           {}

func (w *Window) Bounds() (b domain.Rect) {
	w.do(func() {
		r := w.view.Msg("bounds").Rect()
		b = domain.Rect{Width: int(r.Size.Width), Height: int(r.Size.Height)}
	})
	return b
}

func (w *Window) SetBounds(domain.Rect)          {}
func (w *Window) SetSize(int, int)               {}
func (w *Window) SetPosition(int, int)           {}
func (w *Window) SetAlwaysOnTop(bool)            {}
func (w *Window) SetCoverMenuBar(bool)           {}
func (w *Window) SetBackdrop(string) bool        { return false }
func (w *Window) SetFullscreen(bool)             {}
func (w *Window) IsFullscreen() bool             { return false }
func (w *Window) SetSpace(bool)                  {}
func (w *Window) InSpace() bool                  { return false }
func (w *Window) SetIcon(image.Image)            {}
func (w *Window) Flash() {}

// SetOverlay — число на значке приложения: description, как у наклейки Dock
// на macOS. На iOS наклейка только числом: пусто или 0 снимает её, остальное
// не меняет. Видна, если человек разрешил наклейки уведомлений.
func (w *Window) SetOverlay(_ image.Image, description string) {
	n := 0
	if description != "" {
		v, err := strconv.Atoi(strings.TrimSpace(description))
		if err != nil || v < 0 {
			return
		}
		n = v
	}
	system.SetBadge(n)
}

// SetBackground — цвет под страницей (см. applyBackground). Страница меняет
// его вслед за своим нижним краем: тема, экран, открытая панель.
func (w *Window) SetBackground(c domain.Color) {
	w.do(func() {
		w.opts.Background = c
		w.applyBackground(c)
	})
}

func (w *Window) Close() { w.Destroy() }

func (w *Window) Destroy() {
	w.app.sync(func() {
		if w.destroyed {
			return
		}
		w.destroyed = true
		if w.view != 0 {
			w.view.Send("removeFromSuperview")
			delete(byView, w.view)
		}
		if w.handler != 0 {
			delete(handlers, w.handler)
		}
		if w.opts.OnDestroy != nil {
			w.opts.OnDestroy(w)
		}
	})
}
