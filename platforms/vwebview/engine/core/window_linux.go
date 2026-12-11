//go:build linux && (amd64 || arm64)

package core

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/linux/ffi"
)

const (
	gtkWindowToplevel = 0
	gtkWinPosCenter   = 1

	gdkButtonPress = 4

	stateIconified  = 1 << 1
	stateMaximized  = 1 << 2
	stateFullscreen = 1 << 4

	policyNavigation = 0
	policyNewWindow  = 1

	navigationLinkClicked = 0

	loadStarted  = 0
	loadFinished = 3

	injectTopFrame = 1
	injectAtStart  = 0

	soupHeadersResponse = 1
)

// Окна по своему номеру (он же user_data сигналов) и по WebKitWebView.
// Только главный поток.
var (
	windows = map[uintptr]*Window{}
	byView  = map[uintptr]*Window{}
	lastID  uintptr
)

// Window — окно GTK с WebKitWebView.
type Window struct {
	app  *App
	opts WindowOptions
	id   uintptr
	win  uintptr // GtkWindow
	view uintptr // WebKitWebView
	ucm  uintptr // WebKitUserContentManager: мост и скрипты Init

	// Только главный поток.
	destroyed  bool
	maximized  bool
	minimized  bool
	fullscreen bool
	loadFailed bool
	x, y       int32
	w, h       int32
	press      press    // последнее нажатие мыши в странице: от него тянут окно
	files      []string // пути выбранных файлов для vwebview.paths, новые — в конце

	mu     sync.Mutex
	binds  map[string]domain.BindFunc
	routes []route
	bodies map[int64]chan []byte // тела запросов, пришедшие мостом (bodyShim)
}

// press — нажатие кнопки мыши: gtk_window_begin_move_drag ждёт его данные.
type press struct {
	button       uint32
	time         uint32
	xRoot, yRoot float64
}

// --- Обратные вызовы. ---

// Один адрес на вид сигнала, окно — по user_data. headerSink — заголовки
// запроса, которые soup_message_headers_foreach отдаёт по одному.
var (
	cbIdle, cbDelete, cbDestroy, cbState, cbConfigure  uintptr
	cbFocusIn, cbFocusOut, cbPress, cbMessage, cbTitle uintptr
	cbPolicy, cbLoadChanged, cbLoadFailed, cbCrash     uintptr
	cbPermission, cbTLS, cbScheme, cbHeader            uintptr
	callbacksOnce                                      sync.Once
	headerSink                                         http.Header
)

func defineCallbacks() {
	callbacksOnce.Do(func() {
		win := func(id uintptr) *Window {
			if w := windows[id]; w != nil && !w.destroyed {
				return w
			}
			return nil
		}
		cbIdle = ffi.NewCallback(func(f *ffi.Frame) {
			if a := current; a != nil {
				a.runQueue()
			}
			f.ReturnBool(false)
		})
		// delete-event (widget, event, data): TRUE оставляет окно открытым.
		cbDelete = ffi.NewCallback(func(f *ffi.Frame) {
			w := win(f.X(2))
			f.ReturnBool(w != nil && w.opts.OnClose != nil && !w.opts.OnClose(w))
		})
		cbDestroy = ffi.NewCallback(func(f *ffi.Frame) {
			if w := windows[f.X(1)]; w != nil {
				w.cleanup()
			}
		})
		cbState = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				w.stateChanged(f.X(1))
			}
			f.ReturnBool(false)
		})
		cbConfigure = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				w.configured(f.X(1))
			}
			f.ReturnBool(false)
		})
		cbFocusIn = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				call(gtkWindowSetUrgencyHint, w.win, false)
				if w.opts.OnFocus != nil {
					w.opts.OnFocus(w, true)
				}
			}
			f.ReturnBool(false)
		})
		cbFocusOut = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil && w.opts.OnFocus != nil {
				w.opts.OnFocus(w, false)
			}
			f.ReturnBool(false)
		})
		// button-press-event (widget, GdkEventButton*, data): страница получает
		// нажатие как обычно, окно запоминает его для перетаскивания.
		cbPress = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				ev := f.X(1)
				if i32At(ev, 0) == gdkButtonPress {
					w.press = press{button: u32At(ev, 52), time: u32At(ev, 20), xRoot: f64At(ev, 64), yRoot: f64At(ev, 72)}
				}
			}
			f.ReturnBool(false)
		})
		cbMessage = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				w.onScriptMessage(f.X(1))
			}
		})
		cbTitle = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				w.titleChanged()
			}
		})
		cbPolicy = ffi.NewCallback(func(f *ffi.Frame) {
			w := win(f.X(3))
			f.ReturnBool(w != nil && w.decidePolicy(f.X(1), int(int32(f.X(2)))))
		})
		cbLoadChanged = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				switch int32(f.X(1)) {
				case loadStarted:
					w.loadFailed = false
				case loadFinished:
					if !w.loadFailed {
						w.loaded(true)
					}
				}
			}
		})
		cbLoadFailed = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(4)); w != nil {
				w.loadFailed = true
				w.loaded(false)
			}
			f.ReturnBool(false)
		})
		// Процесс страницы упал (память, сбой) — страница заново, а не пустое окно.
		cbCrash = ffi.NewCallback(func(f *ffi.Frame) {
			if w := win(f.X(2)); w != nil {
				call(wkViewReload, w.view)
			}
		})
		cbPermission = ffi.NewCallback(func(f *ffi.Frame) {
			w := win(f.X(2))
			f.ReturnBool(w != nil && w.permission(f.X(1)))
		})
		cbTLS = ffi.NewCallback(func(f *ffi.Frame) {
			w := win(f.X(4))
			f.ReturnBool(w != nil && w.tlsError(gstr(f.X(1)), f.X(2)))
		})
		cbScheme = ffi.NewCallback(func(f *ffi.Frame) {
			req := f.X(0)
			if w := byView[call(wkSchemeReqGetView, req).R0]; w != nil && !w.destroyed {
				w.startTask(req)
				return
			}
			call(gObjectRef, req)
			finishTask(req, &recorder{header: http.Header{}, status: http.StatusNotFound})
		})
		cbHeader = ffi.NewCallback(func(f *ffi.Frame) {
			if headerSink != nil {
				headerSink.Add(gstr(f.X(0)), gstr(f.X(1)))
			}
		})
	})
}

// --- Создание. ---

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
	// Встраивания в чужое окно в Linux нет.
	if opts.Parent != 0 {
		return nil, domain.ErrUnsupported
	}
	if opts.Width <= 0 {
		opts.Width = 1024
	}
	if opts.Height <= 0 {
		opts.Height = 768
	}
	lastID++
	w := &Window{
		app:   a,
		opts:  opts,
		id:    lastID,
		binds: map[string]domain.BindFunc{},
	}
	windows[w.id] = w
	w.createNative()
	if err := w.createWebView(); err != nil {
		w.destroy()
		return nil, err
	}

	switch {
	case opts.HTML != "":
		call(wkViewLoadHTML, w.view, cstr(opts.HTML), uintptr(0))
	case opts.URL != "":
		w.navigate(opts.URL)
	}

	if !opts.Hidden {
		w.show(!opts.NoActivate)
	}
	return w, nil
}

func (w *Window) createNative() {
	o := w.opts
	w.win = call(gtkWindowNew, gtkWindowToplevel).R0
	call(gtkWindowSetTitle, w.win, cstr(o.Title))
	call(gtkWindowSetDefaultSize, w.win, o.Width, o.Height)
	if o.Fixed {
		call(gtkWindowSetResizable, w.win, false)
	}
	// Без рамки — рамка своя (CSD) с пустым скрытым заголовком: композитор тогда свою не
	// рисует, а тень и края для растягивания остаются. Просьбу «без декораций»
	// (set_decorated) часть композиторов не слушает и рамку рисует всё равно.
	if o.Frameless {
		bar := call(gtkBoxNew, 0, 0).R0
		call(gtkWidgetSetNoShowAll, bar, true)
		call(gtkWindowSetTitlebar, w.win, bar)
	}
	if o.AlwaysOnTop {
		call(gtkWindowSetKeep, w.win, true)
	}
	if o.SkipTaskbar {
		call(gtkWindowSetSkipTaskbar, w.win, true)
	}
	if o.NoActivate {
		call(gtkWindowSetFocusOnMap, w.win, false)
	}
	if o.Transparent {
		if visual := call(gdkScreenGetRGBAVisual, call(gtkWidgetGetScreen, w.win).R0).R0; visual != 0 {
			call(gtkWidgetSetVisual, w.win, visual)
		}
		call(gtkWidgetSetAppPaintable, w.win, true)
	}
	if o.Dark {
		call(gObjectSet, call(gtkSettingsGetDefault).R0, cstr("gtk-application-prefer-dark-theme"), 1, uintptr(0))
	}
	if o.Icon != nil {
		w.setIcon(o.Icon)
	}
	// Положение окна в Wayland выбирает композитор: move там ничего не делает.
	if o.Position != nil {
		call(gtkWindowMove, w.win, o.Position.X, o.Position.Y)
	} else {
		call(gtkWindowSetPosition, w.win, gtkWinPosCenter)
	}
	if o.Maximized {
		call(gtkWindowMaximize, w.win)
	}

	connect(w.win, "delete-event", cbDelete, w.id)
	connect(w.win, "destroy", cbDestroy, w.id)
	connect(w.win, "window-state-event", cbState, w.id)
	connect(w.win, "configure-event", cbConfigure, w.id)
	connect(w.win, "focus-in-event", cbFocusIn, w.id)
	connect(w.win, "focus-out-event", cbFocusOut, w.id)
	w.app.track(w, true)
}

func (w *Window) createWebView() error {
	o := w.opts
	w.ucm = call(wkUCMNew).R0
	connect(w.ucm, "script-message-received::vwv", cbMessage, w.id)
	call(wkUCMRegisterHandler, w.ucm, cstr("vwv"))

	w.view = call(gObjectNew, call(wkViewGetType).R0,
		cstr("web-context"), w.app.ctx,
		cstr("user-content-manager"), w.ucm, uintptr(0)).R0
	// Контроллер держит сам движок.
	call(gObjectUnref, w.ucm)
	if w.view == 0 {
		w.ucm = 0
		return domain.ErrNoView
	}
	byView[w.view] = w

	settings := call(wkViewGetSettings, w.view).R0
	call(wkSettingsSetJSWindows, settings, true)
	call(wkSettingsSetDevExtras, settings, o.DevTools)
	call(wkSettingsSetMediaGesture, settings, false)

	// Без своего фона страница до первого кадра — цвета окна, а прозрачная —
	// прозрачна.
	bg := &gdkRGBA{R: float64(o.Background.R) / 255, G: float64(o.Background.G) / 255, B: float64(o.Background.B) / 255, A: 1}
	if o.Transparent {
		bg.A = 0
	}
	call(wkViewSetBackground, w.view, unsafe.Pointer(bg))

	if o.MinWidth > 0 || o.MinHeight > 0 {
		call(gtkWidgetSetSizeRequest, w.view, max(o.MinWidth, 1), max(o.MinHeight, 1))
	}
	// Страница — в GtkOverlay: программа кладёт свои виды поверх неё
	// (gtk_bin_get_child от Native — этот overlay).
	overlay := call(gtkOverlayNew).R0
	call(gtkContainerAdd, overlay, w.view)
	call(gtkContainerAdd, w.win, overlay)

	connect(w.view, "decide-policy", cbPolicy, w.id)
	connect(w.view, "load-changed", cbLoadChanged, w.id)
	connect(w.view, "load-failed", cbLoadFailed, w.id)
	connect(w.view, "notify::title", cbTitle, w.id)
	connect(w.view, "permission-request", cbPermission, w.id)
	connect(w.view, "load-failed-with-tls-errors", cbTLS, w.id)
	connect(w.view, "web-process-terminated", cbCrash, w.id)
	connect(w.view, "button-press-event", cbPress, w.id)

	w.addScript(bridgeScript(transportWebKit, o.Frameless))
	if wkSchemeReqGetBody == 0 {
		w.addScript(bodyShim)
	}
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
	script := call(wkUserScriptNew, cstr(js), injectTopFrame, injectAtStart, uintptr(0), uintptr(0)).R0
	call(wkUCMAddScript, w.ucm, script)
	call(wkUserScriptUnref, script)
}

// --- Мост. ---

// onScriptMessage — сообщение страницы. Рамку WebKitGTK 4.x не называет:
// TrustOrigin проверяет адрес главной, а window.vwebview есть только в ней.
func (w *Window) onScriptMessage(result uintptr) {
	o := w.opts
	if o.TrustOrigin != nil && !o.TrustOrigin(w.currentURL()) {
		return
	}
	body := gtake(call(jscValueToString, call(wkJSResultGetValue, result).R0).R0)
	var m bridgeIn
	if json.Unmarshal([]byte(body), &m) != nil {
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
		go func() { w.post(callBind(m, fn)) }()
	case "win":
		w.windowOp(m.Op)
	case "paths":
		w.postNow(pathsReply(m.ID, w.matchFiles(m.Files)))
	case "body":
		b, err := base64.StdEncoding.DecodeString(m.Data)
		if err != nil {
			b = nil
		}
		select {
		case w.bodyChan(m.ID) <- b:
		default:
		}
	}
}

// bodyShim — WebKitGTK до 2.40 не отдаёт тело запроса к своей схеме. Тело уходит
// мостом, запрос — с его номером в адресе (заголовки до 2.36 тоже не отдаются).
const bodyShim = `(() => {
  const orig = window.fetch.bind(window)
  // номера не повторяются и после перезагрузки страницы
  let seq = Date.now() * 1000
  window.fetch = async (input, init) => {
    const req = new Request(input, init)
    if (req.method === 'GET' || req.method === 'HEAD' || new URL(req.url).origin !== location.origin) return orig(req)
    const buf = new Uint8Array(await req.arrayBuffer())
    if (!buf.length) return orig(req)
    let s = ''
    for (let i = 0; i < buf.length; i += 0x8000) s += String.fromCharCode.apply(null, buf.subarray(i, i + 0x8000))
    const id = ++seq
    window.webkit.messageHandlers.vwv.postMessage(JSON.stringify({ vwv: 'body', id, data: btoa(s) }))
    const u = new URL(req.url)
    u.searchParams.set('` + bodyParam + `', id)
    return orig(u.href, { method: req.method, headers: req.headers, signal: req.signal, credentials: req.credentials, cache: req.cache, redirect: req.redirect })
  }
})()`

const bodyParam = "__vwv_body"

// bodyChan — место встречи тела из моста и запроса: что придёт первым, то и создаёт.
func (w *Window) bodyChan(id int64) chan []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.bodies == nil {
		w.bodies = map[int64]chan []byte{}
	}
	c, ok := w.bodies[id]
	if !ok {
		c = make(chan []byte, 1)
		w.bodies[id] = c
	}
	return c
}

func (w *Window) windowOp(op string) {
	switch op {
	case "minimize":
		call(gtkWindowIconify, w.win)
	case "maximize":
		if w.maximized {
			call(gtkWindowUnmaximize, w.win)
		} else {
			call(gtkWindowMaximize, w.win)
		}
	case "close":
		w.requestClose()
	case "drag":
		// Сообщение страницы приходит после нажатия: система получает само
		// нажатие, запомненное button-press-event.
		if p := w.press; p.button != 0 {
			call(gtkWindowBeginMoveDrag, w.win, int32(p.button), int32(p.xRoot), int32(p.yRoot), p.time)
		}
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
	w.eval("window.__vwv&&window.__vwv(" + json + ")")
}

func (w *Window) eval(js string) {
	if wkViewEvaluateJS != 0 {
		call(wkViewEvaluateJS, w.view, cstr(js), -1, uintptr(0), uintptr(0), uintptr(0), uintptr(0), uintptr(0))
		return
	}
	call(wkViewRunJS, w.view, cstr(js), uintptr(0), uintptr(0), uintptr(0))
}

func (w *Window) emitMaximized() {
	data, _ := json.Marshal(bridgeEvent{Kind: "event", Name: eventMaximized, Payload: w.maximized})
	w.postNow(string(data))
}

// --- Файлы для vwebview.paths. ---

const maxFiles = 256

// matchFiles — пути к файлам страницы по имени (и размеру, если он есть),
// сначала самые свежие. Ненайденных в ответе нет — как у WebView2.
func (w *Window) matchFiles(refs []fileRef) []string {
	paths := []string{}
	for _, ref := range refs {
		for i := len(w.files) - 1; i >= 0; i-- {
			p := w.files[i]
			if filepath.Base(p) != ref.Name {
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

func fileSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return -1
	}
	return st.Size()
}

// --- Навигация. ---

// webSchemes — то, что движок открывает сам. Остальное (mailto:, tel:,
// схемы других приложений) — системе.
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

// decidePolicy — переход и новое окно. true — решение принято здесь.
func (w *Window) decidePolicy(decision uintptr, kind int) bool {
	if kind != policyNavigation && kind != policyNewWindow {
		return false
	}
	action := call(wkNavDecisionGetAction, decision).R0
	u := gstr(call(wkURIRequestGetURI, call(wkNavActionGetRequest, action).R0).R0)
	if kind == policyNewWindow {
		call(wkPolicyIgnore, decision)
		w.newWindow(u)
		return true
	}
	if engine := w.toEngine(u); engine != u {
		// Абсолютная ссылка на свой адрес: в движке он на своей схеме.
		call(wkPolicyIgnore, decision)
		w.app.Dispatch(func() {
			if !w.destroyed {
				w.navigate(u)
			}
		})
		return true
	}
	if !webSchemes[schemeOf(u)] {
		call(wkPolicyIgnore, decision)
		if call(wkNavActionGetType, action).Int32() == navigationLinkClicked {
			openExternal(u)
		}
		return true
	}
	if w.opts.OnNavigate != nil && !w.opts.OnNavigate(w, fromEngine(u)) {
		call(wkPolicyIgnore, decision)
		return true
	}
	return false
}

// newWindow — страница открывает окно. Своего окна движка нет: OnNewWindow,
// а без него свои адреса — в этом окне, чужие — в браузере.
func (w *Window) newWindow(u string) {
	if u == "" {
		return
	}
	if w.opts.OnNewWindow != nil {
		w.opts.OnNewWindow(w, fromEngine(u))
		return
	}
	if strings.HasPrefix(u, servedPrefix) || w.toEngine(u) != u {
		w.navigate(fromEngine(u))
		return
	}
	openExternal(u)
}

func openExternal(u string) {
	if cmd := exec.Command("xdg-open", u); cmd.Start() == nil {
		go cmd.Wait()
	}
}

func (w *Window) loaded(ok bool) {
	w.emitMaximized()
	if w.opts.OnLoad != nil {
		w.opts.OnLoad(w, w.currentURL(), ok)
	}
}

func (w *Window) titleChanged() {
	title := gstr(call(wkViewGetTitle, w.view).R0)
	if w.opts.TitleFromPage {
		call(gtkWindowSetTitle, w.win, cstr(title))
	}
	if w.opts.OnTitle != nil {
		w.opts.OnTitle(w, title)
	}
}

func (w *Window) currentURL() string { return fromEngine(gstr(call(wkViewGetURI, w.view).R0)) }

// --- Разрешения и сертификаты. ---

// permission — камера, микрофон, местоположение, уведомления. true — ответ
// дан; false — решает WebKit (отказ).
func (w *Window) permission(req uintptr) bool {
	if w.opts.OnPermission == nil {
		return false
	}
	var kinds []domain.Permission
	switch {
	case isA(req, wkUserMediaType):
		if call(wkUserMediaIsVideo, req).Bool() {
			kinds = append(kinds, domain.PermissionCamera)
		}
		if call(wkUserMediaIsAudio, req).Bool() {
			kinds = append(kinds, domain.PermissionMicrophone)
		}
	case isA(req, wkGeolocationType):
		kinds = []domain.Permission{domain.PermissionGeolocation}
	case isA(req, wkNotificationType):
		kinds = []domain.Permission{domain.PermissionNotifications}
	}
	if len(kinds) == 0 {
		return false
	}
	origin := originOf(w.currentURL())
	allowed := 0
	for _, k := range kinds {
		switch w.opts.OnPermission(w, k, origin) {
		case domain.DecisionDeny:
			call(wkPermissionDeny, req)
			return true
		case domain.DecisionAllow:
			allowed++
		}
	}
	if allowed == len(kinds) {
		call(wkPermissionAllow, req)
		return true
	}
	return false
}

func originOf(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return ""
	}
	return p.Scheme + "://" + p.Host
}

// tlsError — сертификат сайта не прошёл проверку: решает OnCertError. Пустить —
// сертификат разрешён для хоста до перезапуска контекста, страница заново.
func (w *Window) tlsError(uri string, cert uintptr) bool {
	if w.opts.OnCertError == nil {
		return false
	}
	p, err := url.Parse(uri)
	if err != nil || p.Host == "" {
		return false
	}
	var der []byte
	var ba uintptr // GByteArray: data, len
	call(gObjectGet, cert, cstr("certificate"), unsafe.Pointer(&ba), uintptr(0))
	if ba != 0 {
		der = ffi.Bytes(ptrAt(ba, 0), int(u32At(ba, 8)))
		call(gByteArrayUnref, ba)
	}
	if der == nil || !w.opts.OnCertError(w, p.Scheme+"://"+p.Host+"/", der) {
		return false
	}
	call(wkContextAllowTLS, w.app.ctx, cert, cstr(p.Hostname()))
	call(wkViewLoadURI, w.view, cstr(uri))
	return true
}

// --- Свои адреса (Serve). ---

// Свои адреса WebKit отдаёт обработчику только на своих схемах:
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

func (w *Window) navigate(u string) {
	call(wkViewLoadURI, w.view, cstr(w.toEngine(u)))
}

func (w *Window) match(url string) http.Handler {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bestRoute(w.routes, url)
}

// startTask — запрос страницы к своей схеме. Обработчик работает в горутине,
// ответ уходит в WebKit с главного потока; запрос до тех пор держит ссылка.
func (w *Window) startTask(req uintptr) {
	call(gObjectRef, req)
	target := fromEngine(gstr(call(wkSchemeReqGetURI, req).R0))
	h := w.match(target)
	if h == nil {
		finishTask(req, &recorder{header: http.Header{}, status: http.StatusNotFound})
		return
	}
	method := gstr(call(wkSchemeReqGetMethod, req).R0)
	if method == "" {
		method = http.MethodGet
	}
	var bodyID int64
	if u, err := url.Parse(target); err == nil && u.Query().Has(bodyParam) {
		q := u.Query()
		bodyID, _ = strconv.ParseInt(q.Get(bodyParam), 10, 64)
		q.Del(bodyParam)
		u.RawQuery = q.Encode()
		target = u.String()
	}
	var body []byte
	var why string
	if bodyID == 0 {
		body, why = requestBody(req)
	}
	r, err := http.NewRequest(method, target, bytes.NewReader(body))
	if err != nil {
		finishTask(req, &recorder{header: http.Header{}, status: http.StatusBadRequest})
		return
	}
	if wkSchemeReqGetHeaders != 0 && soupHeadersForeach != 0 {
		if hdrs := call(wkSchemeReqGetHeaders, req).R0; hdrs != 0 {
			headerSink = r.Header
			call(soupHeadersForeach, hdrs, cbHeader, uintptr(0))
			headerSink = nil
		}
	}
	// пустое тело у POST — чаще всего движок его не отдал; причину видно в ответе обработчика
	if len(body) == 0 && why != "" && method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("X-Vwebview-Body", fmt.Sprintf("WebKitGTK %d.%d.%d: %s",
			call(wkGetMajor).R0, call(wkGetMinor).R0, call(wkGetMicro).R0, why))
	}
	go func() {
		if bodyID != 0 {
			// мост и запрос идут разными путями — тело может прийти и позже
			c := w.bodyChan(bodyID)
			select {
			case b := <-c:
				r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
			case <-time.After(10 * time.Second):
			}
			w.mu.Lock()
			delete(w.bodies, bodyID)
			w.mu.Unlock()
		}
		rec := serveRecorded(h, r)
		w.app.Dispatch(func() { finishTask(req, rec) })
	}()
}

// requestBody — тело запроса (WebKitGTK 2.40+; раньше движок его не отдаёт).
// why — почему тела нет (пусто — его и не было).
func requestBody(req uintptr) (out []byte, why string) {
	if wkSchemeReqGetBody == 0 {
		return nil, "нет webkit_uri_scheme_request_get_http_body (нужен 2.40+)"
	}
	stream := call(wkSchemeReqGetBody, req).R0
	if stream == 0 {
		return nil, "движок не отдал поток тела"
	}
	defer call(gObjectUnref, stream)
	buf := make([]byte, 64*1024)
	for {
		var gerr uintptr
		n := int64(call(gInputStreamRead, stream, unsafe.Pointer(&buf[0]), len(buf), uintptr(0), unsafe.Pointer(&gerr)).R0)
		if n < 0 {
			why = "ошибка чтения тела"
			if gerr != 0 {
				// GError: domain (4 байта), code (4), message (char*)
				why += ": " + gstr(*(*uintptr)(ffi.Ptr(gerr + 8)))
			}
			return out, why
		}
		if n == 0 {
			if len(out) == 0 {
				why = "поток тела пуст"
			}
			return out, why
		}
		out = append(out, buf[:n]...)
	}
}

// finishTask отдаёт ответ WebKit и отпускает запрос. Статус и заголовки —
// с WebKitGTK 2.36, раньше только тело и тип.
func finishTask(req uintptr, rec *recorder) {
	defer call(gObjectUnref, req)
	data := rec.body.Bytes()
	stream := call(gMemoryInputStreamNewFromData, gcopy(data), int64(len(data)), gFree).R0
	defer call(gObjectUnref, stream)
	ct := rec.header.Get("Content-Type")

	if wkSchemeReqFinishWithResponse == 0 || wkSchemeRespNew == 0 || wkSchemeRespSetStatus == 0 {
		var typ any
		if ct != "" {
			typ = cstr(ct)
		}
		call(wkSchemeReqFinish, req, stream, int64(len(data)), typ)
		return
	}
	resp := call(wkSchemeRespNew, stream, int64(len(data))).R0
	defer call(gObjectUnref, resp)
	call(wkSchemeRespSetStatus, resp, rec.status, uintptr(0))
	if ct != "" && wkSchemeRespSetType != 0 {
		call(wkSchemeRespSetType, resp, cstr(ct))
	}
	if soupHeadersNew != 0 && soupHeadersAppend != 0 && wkSchemeRespSetHeaders != 0 {
		hdrs := call(soupHeadersNew, soupHeadersResponse).R0
		for name, vals := range rec.header {
			for _, v := range vals {
				call(soupHeadersAppend, hdrs, cstr(name), cstr(v))
			}
		}
		call(wkSchemeRespSetHeaders, resp, hdrs) // заголовки переходят ответу
	}
	call(wkSchemeReqFinishWithResponse, req, resp)
}

// --- Состояние окна. ---

// stateChanged — window-state-event: GdkEventWindowState, 24 new_window_state.
func (w *Window) stateChanged(ev uintptr) {
	st := u32At(ev, 24)
	w.minimized = st&stateIconified != 0
	w.fullscreen = st&stateFullscreen != 0
	if max := st&stateMaximized != 0; max != w.maximized {
		w.maximized = max
		w.emitMaximized()
		if w.opts.OnResize != nil {
			w.opts.OnResize(w)
		}
	}
}

// configured — configure-event: GdkEventConfigure, 20 x, 24 y, 28 width,
// 32 height. В Wayland x и y всегда 0.
func (w *Window) configured(ev uintptr) {
	x, y, width, height := i32At(ev, 20), i32At(ev, 24), i32At(ev, 28), i32At(ev, 32)
	moved := x != w.x || y != w.y
	resized := width != w.w || height != w.h
	w.x, w.y, w.w, w.h = x, y, width, height
	if moved && w.opts.OnMove != nil {
		w.opts.OnMove(w)
	}
	if resized && w.opts.OnResize != nil {
		w.opts.OnResize(w)
	}
}

func (w *Window) show(activate bool) {
	if !activate {
		call(gtkWindowSetFocusOnMap, w.win, false)
	}
	call(gtkWidgetShowAll, w.win)
	if activate {
		call(gtkWindowPresent, w.win)
	} else if !w.opts.NoActivate {
		call(gtkWindowSetFocusOnMap, w.win, true)
	}
}

func (w *Window) focus() {
	call(gtkWindowDeiconify, w.win)
	call(gtkWindowPresent, w.win)
	call(gtkWidgetGrabFocus, w.view)
}

// requestClose — как крестик: OnClose может отказать.
func (w *Window) requestClose() {
	if w.destroyed {
		return
	}
	if w.opts.OnClose != nil && !w.opts.OnClose(w) {
		return
	}
	w.destroy()
}

func (w *Window) destroy() {
	if w.destroyed {
		return
	}
	// gtk_widget_destroy шлёт destroy, а тот зовёт cleanup.
	if w.win != 0 {
		call(gtkWidgetDestroy, w.win)
	}
	w.cleanup()
}

// cleanup — окно закрыто: WebKitWebView ушёл вместе с ним.
func (w *Window) cleanup() {
	if w.destroyed {
		return
	}
	w.destroyed = true
	delete(windows, w.id)
	delete(byView, w.view)
	if w.opts.OnDestroy != nil {
		w.opts.OnDestroy(w)
	}
	w.app.untrack(w, true)
}

func (w *Window) setIcon(img image.Image) {
	b := img.Bounds()
	if b.Empty() {
		return
	}
	// GdkPixbuf — RGBA без предумножения, как image.NRGBA.
	px := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(px, px.Bounds(), img, b.Min, draw.Src)
	pb := call(gdkPixbufNewFromData, gcopy(px.Pix), 0, true, 8, b.Dx(), b.Dy(), px.Stride, gFree, uintptr(0)).R0
	if pb == 0 {
		return
	}
	call(gtkWindowSetIcon, w.win, pb)
	call(gObjectUnref, pb)
}

// --- Публичные методы. Безопасны из любой горутины. ---

// Native — GtkWindow окна; его единственный ребёнок — GtkOverlay со страницей.
func (w *Window) Native() uintptr { return w.win }

func (w *Window) do(fn func()) {
	w.app.sync(func() {
		if !w.destroyed && w.view != 0 {
			fn()
		}
	})
}

func (w *Window) Navigate(url string) { w.do(func() { w.navigate(url) }) }

func (w *Window) SetHTML(html string) {
	w.do(func() { call(wkViewLoadHTML, w.view, cstr(html), uintptr(0)) })
}

func (w *Window) Reload() { w.do(func() { call(wkViewReload, w.view) }) }

// URL — адрес открытой страницы.
func (w *Window) URL() (u string) {
	w.do(func() { u = w.currentURL() })
	return u
}

// Eval выполняет скрипт в странице, не дожидаясь результата.
func (w *Window) Eval(js string) {
	w.app.Dispatch(func() {
		if !w.destroyed && w.view != 0 {
			w.eval(js)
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
		if w.opts.DevTools {
			call(wkInspectorShow, call(wkViewGetInspector, w.view).R0)
		}
	})
}

// SetZoom — масштаб страницы (1 — как есть).
func (w *Window) SetZoom(z float64) {
	w.do(func() {
		if z > 0 {
			call(wkViewSetZoom, w.view, z)
		}
	})
}

func (w *Window) SetTitle(title string) {
	w.do(func() { call(gtkWindowSetTitle, w.win, cstr(title)) })
}

// Show показывает окно и отдаёт ему фокус.
func (w *Window) Show() { w.do(func() { w.show(true) }) }

// ShowInactive показывает окно, не забирая фокус.
func (w *Window) ShowInactive() { w.do(func() { w.show(false) }) }

func (w *Window) Hide() { w.do(func() { call(gtkWidgetHide, w.win) }) }

// Focus выводит окно на передний план.
func (w *Window) Focus() { w.do(w.focus) }

func (w *Window) Minimize() { w.do(func() { call(gtkWindowIconify, w.win) }) }

func (w *Window) Maximize() { w.do(func() { call(gtkWindowMaximize, w.win) }) }

// Restore снимает разворот и сворачивание.
func (w *Window) Restore() {
	w.do(func() {
		switch {
		case w.minimized:
			call(gtkWindowDeiconify, w.win)
		case w.maximized:
			call(gtkWindowUnmaximize, w.win)
		}
	})
}

func (w *Window) IsMaximized() (v bool) {
	w.do(func() { v = w.maximized })
	return v
}

func (w *Window) IsMinimized() (v bool) {
	w.do(func() { v = w.minimized })
	return v
}

func (w *Window) IsVisible() (v bool) {
	w.do(func() { v = call(gtkWidgetGetVisible, w.win).Bool() })
	return v
}

func (w *Window) IsFocused() (v bool) {
	w.do(func() { v = call(gtkWindowIsActive, w.win).Bool() })
	return v
}

// Center ставит окно по центру его экрана (в Wayland — композитор сам).
func (w *Window) Center() {
	w.do(func() {
		display := call(gdkDisplayGetDefault).R0
		gw := call(gtkWidgetGetWindow, w.win).R0
		if display == 0 || gw == 0 {
			return
		}
		mon := call(gdkDisplayGetMonitorAtWindow, display, gw).R0
		if mon == 0 {
			return
		}
		var area gdkRect
		call(gdkMonitorGetWorkarea, mon, unsafe.Pointer(&area))
		b := w.bounds()
		call(gtkWindowMove, w.win, int(area.X)+(int(area.Width)-b.Width)/2, int(area.Y)+(int(area.Height)-b.Height)/2)
	})
}

// Bounds — положение окна и размер содержимого. В Wayland положения нет — 0.
func (w *Window) Bounds() (b domain.Rect) {
	w.do(func() { b = w.bounds() })
	return b
}

func (w *Window) bounds() domain.Rect {
	var x, y, width, height int32
	call(gtkWindowGetPosition, w.win, unsafe.Pointer(&x), unsafe.Pointer(&y))
	call(gtkWindowGetSize, w.win, unsafe.Pointer(&width), unsafe.Pointer(&height))
	return domain.Rect{X: int(x), Y: int(y), Width: int(width), Height: int(height)}
}

// SetBounds ставит окно в точку и задаёт размер содержимого.
func (w *Window) SetBounds(b domain.Rect) {
	w.do(func() {
		call(gtkWindowMove, w.win, b.X, b.Y)
		call(gtkWindowResize, w.win, max(b.Width, 1), max(b.Height, 1))
	})
}

// SetSize меняет размер содержимого.
func (w *Window) SetSize(width, height int) {
	w.do(func() { call(gtkWindowResize, w.win, max(width, 1), max(height, 1)) })
}

func (w *Window) SetPosition(x, y int) {
	w.do(func() { call(gtkWindowMove, w.win, x, y) })
}

func (w *Window) SetAlwaysOnTop(on bool) {
	w.do(func() {
		w.opts.AlwaysOnTop = on
		call(gtkWindowSetKeep, w.win, on)
	})
}

// SetCoverMenuBar — только macOS.
func (w *Window) SetCoverMenuBar(bool) {}

// SetBackdrop — подложек системы (Mica, NSVisualEffectView) в Linux нет.
func (w *Window) SetBackdrop(string) bool { return false }

// SetSpace, InSpace — системный полный экран Mac; здесь своего рабочего стола нет — SetFullscreen.
func (w *Window) SetSpace(on bool) { w.SetFullscreen(on) }
func (w *Window) InSpace() bool    { return w.IsFullscreen() }

func (w *Window) SetFullscreen(on bool) {
	w.do(func() {
		if on {
			call(gtkWindowFullscreen, w.win)
		} else {
			call(gtkWindowUnfullscreen, w.win)
		}
	})
}

func (w *Window) IsFullscreen() (v bool) {
	w.do(func() { v = w.fullscreen })
	return v
}

// SetIcon — значок окна.
func (w *Window) SetIcon(img image.Image) {
	if img == nil {
		return
	}
	w.do(func() { w.setIcon(img) })
}

// SetOverlay — наклеек на значке у окон GTK нет.
func (w *Window) SetOverlay(image.Image, string) {}

// Flash просит внимания (urgency hint), пока окно не получит фокус.
func (w *Window) Flash() { w.do(func() { call(gtkWindowSetUrgencyHint, w.win, true) }) }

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
