//go:build darwin && arm64 && vwvios

package core

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// guard ловит Go-панику в обработчике окна, чтобы она не роняла весь процесс:
// AppKit/WebKit зовут делегатов из цикла, и паника сквозь кадры C недопустима.
func guard(*objc.Frame) {
	if r := recover(); r != nil {
		println("vwebview: паника в обработчике:", fmt.Sprint(r))
	}
}

var (
	handlerClass objc.ID
	handlerOnce  sync.Once
)

const (
	policyCancel = 0
	policyAllow  = 1

	permissionPrompt = 0
	permissionGrant  = 1
	permissionDeny   = 2

	navigationLinkActivated = 0
)

// defineHandlerClass — VWVHandler: обработчик сообщений моста, делегат
// навигации и интерфейса WKWebView, обработчик своих схем (Serve) и
// наблюдатель заголовка. Один объект на окно.
func defineHandlerClass() {
	handlerOnce.Do(func() {
		win := func(f *objc.Frame) *Window {
			if w := handlers[f.Self()]; w != nil && !w.destroyed {
				return w
			}
			return nil
		}
		methods := []objc.Method{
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
			{Sel: "webViewWebContentProcessDidTerminate:", Types: "v@:@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.view.Send("reload")
				}
			}},
			// Новое окно (target=_blank): своего окна нет — OnNewWindow или наружу.
			{Sel: "webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:", Types: "@@:@@@@", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.newWindow(f.ArgID(2))
				}
				f.ReturnID(0)
			}},
			// Диалоги страницы — UIAlertController.
			{Sel: "webView:runJavaScriptAlertPanelWithMessage:initiatedByFrame:completionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.jsAlert(objc.GoStr(f.ArgID(1)), f.ArgID(3))
					return
				}
				objc.CallBlock(f.ArgID(3))
			}},
			{Sel: "webView:runJavaScriptConfirmPanelWithMessage:initiatedByFrame:completionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.jsConfirm(objc.GoStr(f.ArgID(1)), f.ArgID(3))
					return
				}
				objc.CallBlock(f.ArgID(3), false)
			}},
			{Sel: "webView:runJavaScriptTextInputPanelWithPrompt:defaultText:initiatedByFrame:completionHandler:", Types: "v@:@@@@@?", Fn: func(f *objc.Frame) {
				if w := win(f); w != nil {
					w.jsPrompt(objc.GoStr(f.ArgID(1)), objc.GoStr(f.ArgID(2)), f.ArgID(4))
					return
				}
				objc.CallBlock(f.ArgID(4), objc.ID(0))
			}},
			// Камера и микрофон.
			{Sel: "webView:requestMediaCapturePermissionForOrigin:initiatedByFrame:type:decisionHandler:", Types: "v@:@@@q@?", Fn: func(f *objc.Frame) {
				decision := permissionPrompt
				if w := win(f); w != nil {
					decision = w.mediaPermission(int(f.Arg(3)))
				}
				objc.CallBlock(f.ArgID(4), decision)
			}},
			// Свои адреса (Serve).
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
		}
		// Обернуть каждый обработчик перехватом паники (диагностика iOS).
		for i := range methods {
			fn := methods[i].Fn
			if fn != nil {
				methods[i].Fn = func(f *objc.Frame) {
					defer guard(f)
					fn(f)
				}
			}
		}
		handlerClass = objc.Define("VWVHandler", "NSObject",
			[]string{"WKScriptMessageHandler", "WKNavigationDelegate", "WKUIDelegate", "WKURLSchemeHandler"},
			methods)
	})
}

// newWindow — страница открывает окно. Своего окна нет: OnNewWindow, а без
// него свои адреса — в этом окне, чужие — наружу.
func (w *Window) newWindow(action objc.ID) {
	u := objc.GoURL(action.Get("request").Get("URL"))
	if u == "" {
		return
	}
	if w.opts.OnNewWindow != nil {
		w.opts.OnNewWindow(w, fromEngine(u))
		return
	}
	if w.toEngine(u) != u {
		w.navigate(fromEngine(u))
		return
	}
	openExternal(u)
}

// --- Диалоги страницы (UIAlertController). ---
//
// alert/confirm/prompt в WKWebView на iOS асинхронные: ответ уходит блоком
// completionHandler после того, как человек закроет диалог. Блок системы
// копируем (CopyBlock) и держим до нажатия, обработчики кнопок — один общий
// блок с таблицей действий (без утечки обратных вызовов).

var (
	alertMu       sync.Mutex
	alertActions  = map[objc.ID]func(){}
	alertBlock    objc.ID
	alertBlockPC  uintptr
	alertBlockSet bool
)

// actionBlock — общий блок-обработчик UIAlertAction: по самому действию (x1)
// находит и зовёт нужную функцию.
func actionBlock() objc.ID {
	alertMu.Lock()
	defer alertMu.Unlock()
	if !alertBlockSet {
		alertBlockPC = objc.NewCallback(func(f *objc.Frame) {
			action := objc.ID(f.X(1))
			alertMu.Lock()
			fn := alertActions[action]
			delete(alertActions, action)
			alertMu.Unlock()
			if fn != nil {
				fn()
			}
		})
		alertBlock = objc.GlobalBlock(alertBlockPC)
		alertBlockSet = true
	}
	return alertBlock
}

// addAction добавляет кнопку в alert с обработчиком fn.
func addAction(alert objc.ID, title string, style int, fn func()) {
	act := objc.Class("UIAlertAction").Send("actionWithTitle:style:handler:", objc.Str(title), style, actionBlock())
	alertMu.Lock()
	alertActions[act] = fn
	alertMu.Unlock()
	alert.Send("addAction:", act)
}

func (w *Window) present(alert objc.ID) {
	w.app.rootVC.Send("presentViewController:animated:completion:", alert, true, objc.ID(0))
}

func alertController(message string) objc.ID {
	return objc.Class("UIAlertController").Send("alertControllerWithTitle:message:preferredStyle:",
		objc.Str(""), objc.Str(message), 1) // UIAlertControllerStyleAlert
}

func (w *Window) jsAlert(message string, done objc.ID) {
	done = objc.CopyBlock(done)
	alert := alertController(message)
	addAction(alert, "OK", 0, func() { objc.CallBlock(done); objc.ReleaseBlock(done) })
	w.present(alert)
}

func (w *Window) jsConfirm(message string, done objc.ID) {
	done = objc.CopyBlock(done)
	alert := alertController(message)
	addAction(alert, "Cancel", 1, func() { objc.CallBlock(done, false); objc.ReleaseBlock(done) })
	addAction(alert, "OK", 0, func() { objc.CallBlock(done, true); objc.ReleaseBlock(done) })
	w.present(alert)
}

func (w *Window) jsPrompt(message, def string, done objc.ID) {
	done = objc.CopyBlock(done)
	alert := alertController(message)
	alert.Send("addTextFieldWithConfigurationHandler:", objc.ID(0))
	if fields := alert.Get("textFields"); fields != 0 {
		if items := objc.Items(fields); len(items) > 0 && def != "" {
			items[0].Send("setText:", def)
		}
	}
	addAction(alert, "Cancel", 1, func() { objc.CallBlock(done, objc.ID(0)); objc.ReleaseBlock(done) })
	addAction(alert, "OK", 0, func() {
		var answer objc.ID
		if fields := alert.Get("textFields"); fields != 0 {
			if items := objc.Items(fields); len(items) > 0 {
				answer = items[0].Get("text")
			}
		}
		objc.CallBlock(done, answer)
		objc.ReleaseBlock(done)
	})
	w.present(alert)
}

// --- Разрешения. ---

// manifestPermissions — список VWVPermissions из Info.plist (что странице
// можно). nil — списка нет (собрано не vipa): разрешаем решать OnPermission.
var manifestPermissions = sync.OnceValue(func() map[string]bool {
	var set map[string]bool
	objc.Pool(func() {
		bundle := objc.Class("NSBundle").Get("mainBundle")
		list := bundle.Send("objectForInfoDictionaryKey:", "VWVPermissions")
		if list == 0 {
			return
		}
		set = map[string]bool{}
		for _, p := range objc.Items(list) {
			set[objc.GoStr(p)] = true
		}
	})
	return set
})

var permissionNames = map[domain.Permission]string{
	domain.PermissionCamera:      "camera",
	domain.PermissionMicrophone:  "microphone",
	domain.PermissionGeolocation: "location",
}

func (w *Window) decide(kind domain.Permission, origin string) domain.Decision {
	if set := manifestPermissions(); set != nil && !set[permissionNames[kind]] {
		return domain.DecisionDeny
	}
	if w.opts.OnPermission == nil {
		return domain.DecisionDefault
	}
	return w.opts.OnPermission(w, kind, origin)
}

func (w *Window) mediaPermission(kind int) int {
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
		switch w.decide(k, w.origin()) {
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

func (w *Window) origin() string {
	if w.view == 0 {
		return ""
	}
	u := nsURL(fromEngine(objc.GoURL(w.view.Get("URL"))))
	if u == 0 {
		return ""
	}
	s := objc.GoStr(u.Get("scheme")) + "://" + objc.GoStr(u.Get("host"))
	if port := u.Int("port"); port != 0 {
		s += ":" + strconv.Itoa(port)
	}
	return s
}

// --- Свои адреса (Serve). ---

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

func requestBody(req objc.ID) []byte {
	if body := req.Get("HTTPBody"); body != 0 {
		return objc.GoBytes(body)
	}
	return nil
}

func (w *Window) finishTask(task objc.ID, rec *recorder) {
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

func failTask(task objc.ID) {
	err := objc.Class("NSError").Send("errorWithDomain:code:userInfo:", objc.Str("NSURLErrorDomain"), -999, objc.ID(0))
	task.Send("didFailWithError:", err)
}
