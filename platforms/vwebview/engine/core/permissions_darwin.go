//go:build darwin && arm64 && !vwvios

package core

import (
	"encoding/json"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"vwebview/engine/domain"
	"vwebview/engine/system"
	"vwebview/platform/darwin/objc"
)

// Что странице можно, решает манифест приложения: permissions в app.json.
// vapp кладёт список в Info.plist (VWVPermissions) вместе с текстами
// запросов. Без текста запроса macOS убивает приложение при первом обращении
// к камере, микрофону или геопозиции, поэтому без него запрос отклоняется
// сразу. Голый исполняемый файл (не бандл) получает только то, чему текст не
// нужен.

// usageKeys — тексты запросов, без которых macOS не даст возможность.
var usageKeys = map[string][]string{
	"camera":     {"NSCameraUsageDescription"},
	"microphone": {"NSMicrophoneUsageDescription"},
	"location":   {"NSLocationUsageDescription", "NSLocationWhenInUseUsageDescription"},
}

type manifest struct {
	listed  map[string]bool // nil — списка нет (бандл собран не vapp)
	usage   map[string]bool
	inApp   bool
	checked bool
}

var (
	manifestOnce sync.Once
	appManifest  manifest
)

func loadManifest() manifest {
	manifestOnce.Do(func() {
		objc.Pool(func() {
			bundle := objc.Class("NSBundle").Get("mainBundle")
			m := manifest{usage: map[string]bool{}}
			m.inApp = strings.HasSuffix(objc.GoStr(bundle.Get("bundlePath")), ".app") &&
				objc.GoStr(bundle.Get("bundleIdentifier")) != ""
			if list := bundle.Send("objectForInfoDictionaryKey:", "VWVPermissions"); list != 0 {
				m.listed = map[string]bool{}
				for _, p := range objc.Items(list) {
					m.listed[objc.GoStr(p)] = true
				}
			}
			for perm, keys := range usageKeys {
				for _, k := range keys {
					if bundle.Send("objectForInfoDictionaryKey:", k) != 0 {
						m.usage[perm] = true
					}
				}
			}
			m.checked = true
			appManifest = m
		})
	})
	return appManifest
}

// allows — манифест разрешает возможность perm (microphone, camera, location,
// screen, notifications).
func (m manifest) allows(perm string) bool {
	if m.listed != nil && !m.listed[perm] {
		return false
	}
	if _, needs := usageKeys[perm]; needs {
		return m.usage[perm]
	}
	if perm == "notifications" {
		// Уведомления системы есть только у бандла.
		return m.inApp
	}
	return true
}

var permissionNames = map[domain.Permission]string{
	domain.PermissionCamera:        "camera",
	domain.PermissionMicrophone:    "microphone",
	domain.PermissionGeolocation:   "location",
	domain.PermissionScreen:        "screen",
	domain.PermissionNotifications: "notifications",
}

// decide — ответ на запрос страницы: манифест, затем OnPermission.
func (w *Window) decide(kind domain.Permission, origin string) domain.Decision {
	if !loadManifest().allows(permissionNames[kind]) {
		return domain.DecisionDeny
	}
	if w.opts.OnPermission == nil {
		return domain.DecisionDefault
	}
	return w.opts.OnPermission(w, kind, origin)
}

func originOf(o objc.ID) string {
	if o == 0 {
		return ""
	}
	s := strings.TrimPrefix(objc.GoStr(o.Get("protocol")), servedPrefix) + "://" + objc.GoStr(o.Get("host"))
	if port := o.Int("port"); port != 0 {
		s += ":" + strconv.Itoa(port)
	}
	return s
}

func frameOrigin(frame objc.ID) string {
	if frame == 0 {
		return ""
	}
	return originOf(frame.Get("securityOrigin"))
}

// --- Методы обработчика WebKit для возможностей сверх камеры. ---

const (
	displayDeny         = 0 // WKDisplayCapturePermissionDecision
	displayScreenPrompt = 1

	actionPolicyDownload   = 2 // WKNavigationActionPolicyDownload
	responsePolicyAllow    = 1
	responsePolicyDownload = 2
)

func permissionMethods(win func(f *objc.Frame) *Window) []objc.Method {
	return []objc.Method{
		// Геопозиция: открытый метод (новые WebKit) и закрытый (macOS 12–14).
		{Sel: "webView:requestGeolocationPermissionForOrigin:initiatedByFrame:decisionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
			decision := permissionDeny
			if w := win(f); w != nil {
				decision = toWK(w.decide(domain.PermissionGeolocation, originOf(f.ArgID(1))))
			}
			objc.CallBlock(f.ArgID(3), decision)
		}},
		{Sel: "_webView:requestGeolocationPermissionForFrame:decisionHandler:", Types: "v@:@@@?", Fn: func(f *objc.Frame) {
			ok := false
			if w := win(f); w != nil {
				ok = w.decide(domain.PermissionGeolocation, frameOrigin(f.ArgID(1))) != domain.DecisionDeny
			}
			objc.CallBlock(f.ArgID(2), ok)
		}},
		// Показ экрана (getDisplayMedia): выбор экрана или окна — системный.
		{Sel: "_webView:requestDisplayCapturePermissionForOrigin:initiatedByFrame:withSystemAudio:decisionHandler:", Types: "v@:@@@B@?", Fn: func(f *objc.Frame) {
			decision := displayDeny
			if w := win(f); w != nil && w.decide(domain.PermissionScreen, originOf(f.ArgID(1))) != domain.DecisionDeny {
				decision = displayScreenPrompt
			}
			objc.CallBlock(f.ArgID(4), decision)
		}},
		// Скачивание: ответ, который движок не покажет, или вложение.
		{Sel: "webView:decidePolicyForNavigationResponse:decisionHandler:", Types: "v@:@@@?", Fn: func(f *objc.Frame) {
			policy := responsePolicyAllow
			if w := win(f); w != nil {
				// Своё вложение (Serve) сохраняет само окно: скачивать со своей
				// схемы WebKit не умеет и молча бросает загрузку.
				if u := objc.GoURL(f.ArgID(1).Get("response").Get("URL")); w.attachments[u] != nil {
					w.saveAttachment(u)
					policy = policyCancel
				} else if w.isDownload(f.ArgID(1)) {
					policy = responsePolicyDownload
				}
			}
			objc.CallBlock(f.ArgID(2), policy)
		}},
		{Sel: "webView:navigationAction:didBecomeDownload:", Types: "v@:@@@", Fn: func(f *objc.Frame) {
			f.ArgID(2).Send("setDelegate:", f.Self())
		}},
		{Sel: "webView:navigationResponse:didBecomeDownload:", Types: "v@:@@@", Fn: func(f *objc.Frame) {
			f.ArgID(2).Send("setDelegate:", f.Self())
		}},
		{Sel: "download:decideDestinationUsingResponse:suggestedFilename:completionHandler:", Types: "v@:@@@@?", Fn: func(f *objc.Frame) {
			var dest objc.ID
			if w := win(f); w != nil {
				u := fromEngine(objc.GoURL(f.ArgID(0).Get("originalRequest").Get("URL")))
				if p := w.downloadPath(u, objc.GoStr(f.ArgID(2))); p != "" {
					dest = objc.FileURL(p)
				}
			}
			objc.CallBlock(f.ArgID(3), dest)
		}},
		{Sel: "downloadDidFinish:", Types: "v@:@", Fn: func(f *objc.Frame) {}},
		{Sel: "download:didFailWithError:resumeData:", Types: "v@:@@@", Fn: func(f *objc.Frame) {}},
	}
}

func toWK(d domain.Decision) int {
	switch d {
	case domain.DecisionAllow:
		return permissionGrant
	case domain.DecisionDeny:
		return permissionDeny
	}
	return permissionPrompt
}

// isDownload — ответ надо сохранить, а не показать.
func (w *Window) isDownload(resp objc.ID) bool {
	if !resp.Bool("canShowMIMEType") {
		return true
	}
	r := resp.Get("response")
	if !r.Bool("isKindOfClass:", objc.Class("NSHTTPURLResponse")) {
		return false
	}
	cd := objc.GoStr(r.Send("valueForHTTPHeaderField:", "Content-Disposition"))
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(cd)), "attachment")
}

// saveAttachment сохраняет вложение своего адреса (Serve) на диск.
func (w *Window) saveAttachment(engineURL string) {
	rec := w.attachments[engineURL]
	delete(w.attachments, engineURL)
	u := fromEngine(engineURL)
	name := ""
	if _, params, err := mime.ParseMediaType(rec.header.Get("Content-Disposition")); err == nil {
		name = params["filename"]
	}
	if name == "" {
		if p, err := url.Parse(u); err == nil {
			name = path.Base(p.Path)
		}
	}
	dest := w.downloadPath(u, name)
	if dest == "" {
		return
	}
	data := append([]byte(nil), rec.body.Bytes()...)
	go os.WriteFile(dest, data, 0o644)
}

func (w *Window) downloadPath(u, name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "/", "_"))
	if name == "." || name == "" || name == "/" {
		name = "download"
	}
	if w.opts.OnDownload != nil {
		switch p := w.opts.OnDownload(w, u, name); p {
		case "-":
			return ""
		case "":
		default:
			return p
		}
	}
	home, _ := os.UserHomeDir()
	return uniquePath(filepath.Join(home, "Downloads", name))
}

// uniquePath — «файл (2).ext», если такой уже есть: WebKit не перезаписывает.
func uniquePath(p string) string {
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; ; i++ {
		c := base + " (" + strconv.Itoa(i) + ")" + ext
		if _, err := os.Stat(c); os.IsNotExist(err) {
			return c
		}
	}
}

// --- Уведомления. ---

// notificationScript — window.Notification поверх системных уведомлений:
// своих WebKit странице в macOS не даёт.
const notificationScript = `(() => {
  if (!window.vwebview) return
  const call = (name, args) => window.vwebview.invoke('vwv:' + name, args)
  let state = 'default'
  class Notification extends EventTarget {
    constructor(title, opts) {
      super()
      opts = opts || {}
      this.title = String(title)
      this.body = String(opts.body || '')
      this.tag = String(opts.tag || '')
      if (state === 'granted') call('notify', { title: this.title, body: this.body, tag: this.tag })
    }
    close() {}
    static get permission() { return state }
    static requestPermission(cb) {
      return call('notifyPermission').then((p) => { state = p; if (cb) cb(p); return p })
    }
  }
  call('notifyState').then((p) => { state = p })
  Object.defineProperty(window, 'Notification', { value: Notification, configurable: true, writable: true })
})()`

// webPermission — ответ macOS в словах Notification.permission.
func webPermission(status string) string {
	switch status {
	case system.PrivacyGranted:
		return "granted"
	case system.PrivacyDenied, system.PrivacyRestricted:
		return "denied"
	}
	return "default"
}

// internalBind — функции моста для своих скриптов (имена с «vwv:»).
func (w *Window) internalBind(name string) domain.BindFunc {
	switch name {
	case "vwv:geo":
		return w.geoBind
	case "vwv:notifyState":
		return func(json.RawMessage) (any, error) {
			if !loadManifest().allows("notifications") {
				return "denied", nil
			}
			return webPermission(system.PrivacyStatus("notifications")), nil
		}
	case "vwv:notifyPermission":
		return func(json.RawMessage) (any, error) {
			if w.decideAsync(domain.PermissionNotifications) == domain.DecisionDeny {
				return "denied", nil
			}
			// Ждёт ответа человека на вопрос macOS; решённое не переспрашивает.
			return webPermission(system.RequestNotifications()), nil
		}
	case "vwv:notify":
		return func(args json.RawMessage) (any, error) {
			if !loadManifest().allows("notifications") || system.PrivacyStatus("notifications") != system.PrivacyGranted {
				return nil, nil
			}
			var n struct{ Title, Body, Tag string }
			json.Unmarshal(args, &n)
			return nil, system.Notify(n.Title, n.Body, n.Tag)
		}
	}
	return privacyBind(name)
}

// decideAsync — решение по разрешению с чужой горутины: OnPermission
// зовётся на главном потоке, как остальные события окна.
func (w *Window) decideAsync(kind domain.Permission) (d domain.Decision) {
	d = domain.DecisionDeny
	w.app.sync(func() {
		origin := ""
		if w.view != 0 {
			if u := nsURL(fromEngine(objc.GoURL(w.view.Get("URL")))); u != 0 {
				origin = objc.GoStr(u.Get("scheme")) + "://" + objc.GoStr(u.Get("host"))
			}
		}
		d = w.decide(kind, origin)
	})
	return d
}
