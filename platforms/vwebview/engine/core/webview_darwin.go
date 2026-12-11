//go:build darwin && arm64 && !vwvios

package core

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// Окна по их обработчику WebKit. Только главный поток.
var (
	handlers     = map[objc.ID]*Window{}
	handlerClass objc.ID
)

const (
	policyCancel = 0
	policyAllow  = 1

	permissionPrompt = 0
	permissionGrant  = 1
	permissionDeny   = 2

	navigationLinkActivated = 0

	alertFirstButton = 1000
	modalOK          = 1
)

// defineHandlerClass — VWVHandler: один объект на окно, он же обработчик
// сообщений моста, делегат навигации и интерфейса, обработчик своих схем и
// наблюдатель заголовка.
//
// Обработчики завершения (decisionHandler, completionHandler) WebKit требует
// позвать ровно один раз, даже если окна уже нет.
func defineHandlerClass() {
	win := func(f *objc.Frame) *Window {
		if w := handlers[f.Self()]; w != nil && !w.destroyed {
			return w
		}
		return nil
	}
	handlerClass = objc.Define("VWVHandler", "NSObject",
		[]string{"WKScriptMessageHandler", "WKNavigationDelegate", "WKUIDelegate", "WKURLSchemeHandler", "WKDownloadDelegate"},
		append(permissionMethods(win), []objc.Method{
			{Sel: "userContentController:didReceiveScriptMessage:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.onScriptMessage(f.ArgID(1))
				}
			}},
			{Sel: "webView:decidePolicyForNavigationAction:decisionHandler:", Types: "v@:@@@?", Fn: func(f *objc.Frame) {
				policy := policyCancel
				if w := win(f); w != nil {
					policy = w.decideNavigation(f.ArgID(1))
				}
				objc.CallBlock(f.ArgID(2), policy)
			}},
			{Sel: "webView:didFinishNavigation:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.loaded(true)
				}
			}},
			{Sel: "webView:didFailNavigation:withError:", Types: "v@:@@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.loaded(false)
				}
			}},
			{Sel: "webView:didFailProvisionalNavigation:withError:", Types: "v@:@@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.loaded(false)
				}
			}},
			{Sel: "webView:didReceiveAuthenticationChallenge:completionHandler:", Types: "v@:@@@?", Fn: func(f *objc.Frame) {
				disposition, cred := authDefault, objc.ID(0)
				if w := win(f); w != nil {
					disposition, cred = w.challenge(f.ArgID(1))
				}
				objc.CallBlock(f.ArgID(2), disposition, cred)
			}},
			// Процесс страницы упал (память, сбой) — страница заново, а не
			// пустое окно.
			{Sel: "webViewWebContentProcessDidTerminate:", Types: "v@:@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.view.Send("reload")
				}
			}},
			{Sel: "webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:", Types: "@@:@@@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.newWindow(f.ArgID(2))
				}
				f.ReturnID(0)
			}},
			{Sel: "webView:runJavaScriptAlertPanelWithMessage:initiatedByFrame:completionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.jsDialog(f.ArgID(1), f.ArgID(2), false, 0)
				}
				objc.CallBlock(f.ArgID(3))
			}},
			{Sel: "webView:runJavaScriptConfirmPanelWithMessage:initiatedByFrame:completionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
				ok := false
				if w := win(f); w != nil {
					ok = w.jsDialog(f.ArgID(1), f.ArgID(2), true, 0)
				}
				objc.CallBlock(f.ArgID(3), ok)
			}},
			{Sel: "webView:runJavaScriptTextInputPanelWithPrompt:defaultText:initiatedByFrame:completionHandler:", Types: "v@:@@@@@?", Fn: func(f *objc.Frame) {
				var answer objc.ID
				if w := win(f); w != nil {
					field := objc.Class("NSTextField").Send("alloc").Send("initWithFrame:",
						objc.Rect{Size: objc.Size{Width: 280, Height: 24}}).Autorelease()
					if f.ArgID(2) != 0 {
						field.Send("setStringValue:", f.ArgID(2))
					}
					if w.jsDialog(f.ArgID(1), f.ArgID(3), true, field) {
						answer = field.Get("stringValue")
					}
				}
				objc.CallBlock(f.ArgID(4), answer)
			}},
			// <input type=file>: без этого метода WebKit в macOS выбор файла
			// не показывает вовсе.
			{Sel: "webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
				var urls objc.ID
				if w := win(f); w != nil {
					urls = w.openPanel(f.ArgID(1))
				}
				objc.CallBlock(f.ArgID(3), urls)
			}},
			{Sel: "webView:requestMediaCapturePermissionForOrigin:initiatedByFrame:type:decisionHandler:", Types: "v@:@@@q@?", Fn: func(f *objc.Frame) {
				decision := permissionPrompt
				if w := win(f); w != nil {
					decision = w.mediaPermission(f.ArgID(1), int(f.Arg(3)))
				}
				objc.CallBlock(f.ArgID(4), decision)
			}},
			{Sel: "webView:startURLSchemeTask:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.startTask(f.ArgID(1))
					return
				}
				failTask(f.ArgID(1))
			}},
			{Sel: "webView:stopURLSchemeTask:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				if w := handlers[f.Self()]; w != nil {
					w.stopTask(f.ArgID(1))
				}
			}},
			{Sel: "observeValueForKeyPath:ofObject:change:context:", Types: "v@:@@@^v", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil && objc.GoStr(f.ArgID(0)) == "title" {
					w.titleChanged()
				}
			}},
		}...))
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

func (w *Window) decideNavigation(action objc.ID) int {
	if action.Responds("shouldPerformDownload") && action.Bool("shouldPerformDownload") {
		return actionPolicyDownload
	}
	target := action.Get("targetFrame")
	// Новое окно (target=_blank) решает createWebView, вложенные рамки —
	// страница: OnNavigate, как в WebView2, — только про главную.
	if target == 0 || !target.Bool("isMainFrame") {
		return policyAllow
	}
	u := objc.GoURL(action.Get("request").Get("URL"))
	if engine := w.toEngine(u); engine != u {
		// Абсолютная ссылка на свой адрес: в движке он на своей схеме.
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

// newWindow — страница открывает окно. Своего окна движка нет: OnNewWindow,
// а без него свои адреса — в этом окне, чужие — в браузере.
func (w *Window) newWindow(action objc.ID) {
	u := objc.GoURL(action.Get("request").Get("URL"))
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
	if nsu := nsURL(u); nsu != 0 {
		objc.Class("NSWorkspace").Get("sharedWorkspace").Send("openURL:", nsu)
	}
}

func (w *Window) loaded(ok bool) {
	w.emitMaximized()
	if w.opts.OnLoad != nil {
		w.opts.OnLoad(w, fromEngine(objc.GoURL(w.view.Get("URL"))), ok)
	}
}

func (w *Window) titleChanged() {
	title := objc.GoStr(w.view.Get("title"))
	if w.opts.TitleFromPage {
		w.win.Send("setTitle:", title)
	}
	if w.opts.OnTitle != nil {
		w.opts.OnTitle(w, title)
	}
}

// --- Сертификаты сайтов. ---

// NSURLSessionAuthChallengeDisposition
const (
	authUseCredential = 0
	authDefault       = 1
	authCancel        = 2
)

var (
	secOnce                       sync.Once
	fnTrustEvaluate, fnTrustChain uintptr
	fnCertificateData             uintptr
)

func loadSecurity() {
	secOnce.Do(func() {
		lib := objc.Framework("Security")
		fnTrustEvaluate = objc.Symbol(lib, "SecTrustEvaluateWithError")
		fnTrustChain = objc.Symbol(lib, "SecTrustCopyCertificateChain")
		fnCertificateData = objc.Symbol(lib, "SecCertificateCopyData")
	})
}

// challenge — проверка сервера: доверенный системой сертификат — как обычно; нет — решает
// OnCertError. Остальные запросы входа (логин сайта) — WebKit сам.
func (w *Window) challenge(ch objc.ID) (int, objc.ID) {
	space := ch.Get("protectionSpace")
	if w.opts.OnCertError == nil || objc.GoStr(space.Get("authenticationMethod")) != "NSURLAuthenticationMethodServerTrust" {
		return authDefault, 0
	}
	trust := space.Get("serverTrust")
	loadSecurity()
	if trust == 0 || fnTrustEvaluate == 0 || fnTrustChain == 0 || fnCertificateData == 0 {
		return authDefault, 0
	}
	if objc.Call(fnTrustEvaluate, trust, uintptr(0)).Bool() {
		return authDefault, 0
	}
	der := leafCertificate(trust)
	u := "https://" + objc.GoStr(space.Get("host"))
	if port := space.Int("port"); port != 0 && port != 443 {
		u += ":" + strconv.Itoa(port)
	}
	if der != nil && w.opts.OnCertError(w, u+"/", der) {
		return authUseCredential, objc.Class("NSURLCredential").Send("credentialForTrust:", trust)
	}
	return authCancel, 0
}

// leafCertificate — сертификат самого сервера (первый в цепочке), DER.
func leafCertificate(trust objc.ID) []byte {
	chain := objc.ID(objc.Call(fnTrustChain, trust).R0)
	if chain == 0 {
		return nil
	}
	defer chain.Release()
	if chain.Int("count") == 0 {
		return nil
	}
	data := objc.ID(objc.Call(fnCertificateData, chain.Send("objectAtIndex:", 0)).R0)
	if data == 0 {
		return nil
	}
	defer data.Release()
	return objc.GoBytes(data)
}

// --- Диалоги страницы. ---

// jsDialog — alert, confirm и prompt. Заголовок — хост страницы, как у
// браузера. ask — с кнопкой отмены; true — нажата первая кнопка.
func (w *Window) jsDialog(message, frame objc.ID, ask bool, accessory objc.ID) bool {
	host := objc.GoStr(frame.Get("securityOrigin").Get("host"))
	if host == "" {
		host = appName()
	}
	alert := objc.New("NSAlert")
	defer alert.Release()
	alert.Send("setMessageText:", host)
	alert.Send("setInformativeText:", message)
	alert.Send("addButtonWithTitle:", "OK")
	if ask {
		alert.Send("addButtonWithTitle:", tr("Отмена", "Cancel"))
	}
	if accessory != 0 {
		alert.Send("setAccessoryView:", accessory)
		alert.Send("layout")
		alert.Get("window").Send("setInitialFirstResponder:", accessory)
	}
	return alert.Int("runModal") == alertFirstButton
}

func (w *Window) openPanel(params objc.ID) objc.ID {
	panel := objc.Class("NSOpenPanel").Get("openPanel")
	panel.Send("setCanChooseFiles:", true)
	if params.Responds("allowsDirectories") {
		panel.Send("setCanChooseDirectories:", params.Bool("allowsDirectories"))
	}
	panel.Send("setAllowsMultipleSelection:", params.Bool("allowsMultipleSelection"))
	if panel.Int("runModal") != modalOK {
		return 0
	}
	urls := panel.Get("URLs")
	w.rememberFiles(urls)
	return urls
}

// mediaPermission — камера и микрофон (macOS 12+). Оба сразу разрешены,
// только если разрешено каждое.
func (w *Window) mediaPermission(origin objc.ID, kind int) int {
	src := originOf(origin)
	var kinds []domain.Permission
	switch kind {
	case 0:
		kinds = []domain.Permission{domain.PermissionCamera}
	case 1:
		kinds = []domain.Permission{domain.PermissionMicrophone}
	default:
		kinds = []domain.Permission{domain.PermissionCamera, domain.PermissionMicrophone}
	}
	allowed := 0
	for _, k := range kinds {
		switch w.decide(k, src) {
		case domain.DecisionDeny:
			return permissionDeny
		case domain.DecisionAllow:
			allowed++
		}
	}
	if allowed == len(kinds) {
		return permissionGrant
	}
	return permissionPrompt
}

// --- Свои адреса (Serve). ---

func (w *Window) match(url string) http.Handler {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bestRoute(w.routes, url)
}

// startTask — запрос страницы к своей схеме. Обработчик работает в
// горутине, ответ уходит в WebKit с главного потока.
func (w *Window) startTask(task objc.ID) {
	req := task.Get("request")
	target := fromEngine(objc.GoURL(req.Get("URL")))
	task.Retain()
	w.tasks[task] = true

	h := w.match(target)
	if h == nil {
		w.finishTask(task, &recorder{header: http.Header{}, status: http.StatusNotFound})
		return
	}
	method := objc.GoStr(req.Get("HTTPMethod"))
	if method == "" {
		method = http.MethodGet
	}
	r, err := http.NewRequest(method, target, bytes.NewReader(requestBody(req)))
	if err != nil {
		w.finishTask(task, &recorder{header: http.Header{}, status: http.StatusBadRequest})
		return
	}
	if fields := req.Get("allHTTPHeaderFields"); fields != 0 {
		for _, k := range objc.Items(fields.Get("allKeys")) {
			r.Header.Add(objc.GoStr(k), objc.GoStr(fields.Send("objectForKey:", k)))
		}
	}
	go func() {
		rec := serveRecorded(h, r)
		w.app.Dispatch(func() { w.finishTask(task, rec) })
	}()
}

// requestBody — тело запроса: целиком в HTTPBody или потоком.
func requestBody(req objc.ID) []byte {
	if body := req.Get("HTTPBody"); body != 0 {
		return objc.GoBytes(body)
	}
	stream := req.Get("HTTPBodyStream")
	if stream == 0 {
		return nil
	}
	stream.Send("open")
	defer stream.Send("close")
	var out []byte
	buf := make([]byte, 64*1024)
	for {
		n := stream.Int("read:maxLength:", unsafe.Pointer(&buf[0]), len(buf))
		if n <= 0 {
			return out
		}
		out = append(out, buf[:n]...)
	}
}

func (w *Window) finishTask(task objc.ID, rec *recorder) {
	// Остановленный запрос (ушли со страницы) трогать нельзя: WebKit
	// бросит исключение.
	if w.tasks == nil || !w.tasks[task] {
		return
	}
	delete(w.tasks, task)
	defer task.Release()

	var keys, values []objc.ID
	for name, vals := range rec.header {
		keys = append(keys, objc.Str(name))
		values = append(values, objc.Str(strings.Join(vals, ", ")))
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(rec.header.Get("Content-Disposition"))), "attachment") {
		w.attachments[objc.GoURL(task.Get("request").Get("URL"))] = rec
	}
	resp := objc.Class("NSHTTPURLResponse").Send("alloc").Send(
		"initWithURL:statusCode:HTTPVersion:headerFields:",
		task.Get("request").Get("URL"), rec.status, "HTTP/1.1", objc.Dict(keys, values))
	defer resp.Release()
	task.Send("didReceiveResponse:", resp)
	if rec.body.Len() > 0 {
		task.Send("didReceiveData:", objc.Data(rec.body.Bytes()))
	}
	task.Send("didFinish")
}

func (w *Window) stopTask(task objc.ID) {
	if w.tasks != nil && w.tasks[task] {
		delete(w.tasks, task)
		task.Release()
	}
}

// failTask — запрос к окну, которого уже нет.
func failTask(task objc.ID) {
	err := objc.Class("NSError").Send("errorWithDomain:code:userInfo:", "NSURLErrorDomain", -999, nil)
	task.Send("didFailWithError:", err)
}

// markSchemesSecure просит WebKit считать свои схемы безопасными, как https:
// без этого странице недоступны crypto.subtle, камера и прочее только для
// защищённых адресов. Закрытый метод WebKit: нет его — схемы остаются
// обычными.
func markSchemesSecure(cfg objc.ID) {
	pool := cfg.Get("processPool")
	if !pool.Responds("_registerURLSchemeAsSecure:") {
		return
	}
	for _, s := range servedSchemes {
		pool.Send("_registerURLSchemeAsSecure:", s)
	}
}

// uuidFor — постоянный UUID из строки (версия 5 по устройству, SHA-1).
func uuidFor(s string) string {
	sum := sha1.Sum([]byte("vwebview:" + s))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func baseName(p string) string { return filepath.Base(p) }

func fileSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return -1
	}
	return st.Size()
}
