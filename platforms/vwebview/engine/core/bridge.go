package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"vwebview/engine/domain"
	"vwebview/engine/system"
)

// privacyBind — общие функции моста: vwebview.privacy (согласие в настройках
// системы) и vwebview.biometric (вход по Face ID / Touch ID).
func privacyBind(name string) domain.BindFunc {
	kind := func(args json.RawMessage) string {
		var k string
		json.Unmarshal(args, &k)
		return k
	}
	type bioArgs struct{ Name, Message, Reason string }
	bio := func(args json.RawMessage) bioArgs {
		var a bioArgs
		json.Unmarshal(args, &a)
		return a
	}
	switch name {
	case "vwv:privacyStatus":
		return func(args json.RawMessage) (any, error) { return system.PrivacyStatus(kind(args)), nil }
	case "vwv:privacyOpen":
		return func(args json.RawMessage) (any, error) { return nil, system.OpenPrivacySettings(kind(args)) }
	case "vwv:bioType":
		return func(json.RawMessage) (any, error) { return system.Biometry(), nil }
	case "vwv:bioEnroll":
		return func(args json.RawMessage) (any, error) {
			k, err := system.OpenBiometricKey(bio(args).Name)
			if err != nil {
				return nil, bioError(err)
			}
			return map[string]any{"public": k.Public, "hardware": k.Hardware}, nil
		}
	case "vwv:bioSign":
		return func(args json.RawMessage) (any, error) {
			a := bio(args)
			sig, err := system.SignBiometricKey(a.Name, a.Message, a.Reason)
			return sig, bioError(err)
		}
	case "vwv:bioRemove":
		return func(args json.RawMessage) (any, error) { return nil, bioError(system.DeleteBiometricKey(bio(args).Name)) }
	}
	return nil
}

// bioError — ошибка входа по биометрии для страницы: «код: текст», чтобы
// страница отличала отмену от пропавшего ключа (e.message.startsWith('canceled')).
func bioError(err error) error {
	if err == nil {
		return nil
	}
	code := "failed"
	switch {
	case errors.Is(err, system.ErrBiometricCanceled):
		code = "canceled"
	case errors.Is(err, system.ErrBiometricKeyGone):
		code = "key-gone"
	case errors.Is(err, system.ErrBiometricLocked):
		code = "locked"
	case errors.Is(err, system.ErrBiometricUnavailable):
		code = "unavailable"
	case errors.Is(err, system.ErrBiometricNoUsage):
		code = "no-permission"
	case errors.Is(err, domain.ErrUnsupported):
		code = "unsupported"
	}
	return fmt.Errorf("%s: %w", code, err)
}

// callBind выполняет функцию из Bind для вызова m и собирает ответ странице.
// Паника функции — ошибка вызова, а не падение приложения.
func callBind(m bridgeIn, fn domain.BindFunc) string {
	ret := bridgeReturn{Kind: "ret", ID: m.ID}
	if fn == nil {
		ret.Error = "vwebview: нет функции " + m.Name
	} else {
		func() {
			defer func() {
				if r := recover(); r != nil {
					ret.Error = "vwebview: паника в " + m.Name
				}
			}()
			result, err := fn(m.Args)
			if err != nil {
				ret.Error = err.Error()
				return
			}
			ret.OK = true
			ret.Result = result
		}()
	}
	data, err := json.Marshal(ret)
	if err != nil {
		data, _ = json.Marshal(bridgeReturn{Kind: "ret", ID: m.ID, Error: "vwebview: результат не в JSON"})
	}
	return string(data)
}

// pathsReply — ответ на vwebview.paths.
func pathsReply(id int64, paths []string) string {
	data, _ := json.Marshal(bridgeReturn{Kind: "ret", ID: id, OK: true, Result: paths})
	return string(data)
}

// bridgeIn — сообщение страницы. Поле vwv отличает сообщения моста от
// сообщений самой страницы.
type bridgeIn struct {
	Kind  string          `json:"vwv"`
	ID    int64           `json:"id"`
	Name  string          `json:"name"`
	Args  json.RawMessage `json:"args"`
	Op    string          `json:"op"`
	Files []fileRef       `json:"files"`
	// Data — тело запроса в base64 там, где движок его не отдаёт (WebKitGTK до 2.40)
	Data string `json:"data"`
}

// fileRef — файл из vwebview.paths там, где движок не отдаёт сами файлы
// (WebKit): по имени и размеру приложение находит путь среди перетащенных и
// выбранных.
type fileRef struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Транспорт моста: выражение, дающее объект с postMessage и
// addEventListener('message').
const (
	transportWebView2 = `window.chrome && window.chrome.webview`
	// WebKit: туда — messageHandlers.vwv строкой JSON, обратно — приложение
	// зовёт window.__vwv(сообщение).
	transportWebKit = `(() => {
    const h = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.vwv
    if (!h) return null
    const fns = []
    Object.defineProperty(window, '__vwv', { value: (data) => { for (const fn of fns) fn({ data }) } })
    return {
      postMessage: (m) => h.postMessage(JSON.stringify(m)),
      addEventListener: (_, fn) => { fns.push(fn) },
      namedFiles: true,
    }
  })()`
)

// bridgeReturn — ответ на вызов invoke.
type bridgeReturn struct {
	Kind   string `json:"vwv"`
	ID     int64  `json:"id"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// bridgeEvent — событие для vwebview.on.
type bridgeEvent struct {
	Kind    string `json:"vwv"`
	Name    string `json:"name"`
	Payload any    `json:"payload"`
}

// eventMaximized — окно развёрнуто или нет: vwebview.on(eventMaximized, fn).
const eventMaximized = "vwebview:maximized"

// bridgeScript — объект window.vwebview и перетаскивание окна без рамки за
// заголовок страницы. Ставится первым, до скриптов приложения. Края окна тянет
// система (Mac — рамка окна, Windows — рамка и полоса edge_windows.go), не скрипт:
// страница с её курсорами и обработчиками, окна поверх неё и зависший скрипт
// краям не мешают.
func bridgeScript(transport string, frameless bool) string {
	return `(() => {
  if (window.vwebview) return
  const wv = ` + transport + `
  if (!wv) return
  const cfg = { frameless: ` + strconv.FormatBool(frameless) + ` }
  const calls = new Map()
  const subs = new Map()
  let seq = 0
  const post = (m) => wv.postMessage(m)

  wv.addEventListener('message', (e) => {
    const m = e.data
    if (!m || typeof m !== 'object') return
    if (m.vwv === 'ret') {
      const c = calls.get(m.id)
      if (!c) return
      calls.delete(m.id)
      if (m.ok) c.resolve(m.result)
      else c.reject(new Error(m.error || 'vwebview: ошибка'))
      return
    }
    if (m.vwv === 'event') {
      const set = subs.get(m.name)
      if (!set) return
      for (const fn of [...set]) {
        try { fn(m.payload) } catch (err) { console.error(err) }
      }
    }
  })

  const api = {
    invoke(name, args) {
      return new Promise((resolve, reject) => {
        const id = ++seq
        calls.set(id, { resolve, reject })
        post({ vwv: 'call', id, name: String(name), args: args === undefined ? null : args })
      })
    },
    on(name, fn) {
      let set = subs.get(name)
      if (!set) subs.set(name, (set = new Set()))
      set.add(fn)
      return () => set.delete(fn)
    },
    // paths — настоящие пути файлов и папок (перетащенных в окно, выбранных в
    // <input type=file>): странице их браузер не называет, приложению — да
    paths(files) {
      return new Promise((resolve, reject) => {
        const list = Array.from(files || [])
        if (wv.namedFiles) {
          const id = ++seq
          calls.set(id, { resolve, reject })
          post({ vwv: 'paths', id, files: list.map((f) => ({ name: f.name, size: f.size })) })
          return
        }
        if (!wv.postMessageWithAdditionalObjects) return reject(new Error('vwebview: движок не передаёт файлы'))
        const id = ++seq
        calls.set(id, { resolve, reject })
        wv.postMessageWithAdditionalObjects({ vwv: 'paths', id }, list)
      })
    },
    // privacy — согласие в настройках системы: status(kind) и open(kind)
    privacy: Object.freeze({
      status: (kind) => api.invoke('vwv:privacyStatus', kind),
      open: (kind) => api.invoke('vwv:privacyOpen', kind),
    }),
    // biometric — вход по Face ID / Touch ID: ключ в Secure Enclave, подпись
    // только после проверки лица (пока iOS)
    biometric: Object.freeze({
      type: () => api.invoke('vwv:bioType'),
      enroll: (name) => api.invoke('vwv:bioEnroll', { name: String(name) }),
      sign: (name, message, reason) =>
        api.invoke('vwv:bioSign', { name: String(name), message: String(message), reason: reason ? String(reason) : '' }),
      remove: (name) => api.invoke('vwv:bioRemove', { name: String(name) }),
    }),
    window: Object.freeze({
      minimize: () => post({ vwv: 'win', op: 'minimize' }),
      maximize: () => post({ vwv: 'win', op: 'maximize' }),
      close: () => post({ vwv: 'win', op: 'close' }),
      drag: () => post({ vwv: 'win', op: 'drag' }),
    }),
  }
  Object.defineProperty(window, 'vwebview', { value: Object.freeze(api) })

  if (!cfg.frameless) return

  const dragRegion = (el) => {
    for (; el && el.nodeType === 1; el = el.parentElement) {
      const attr = el.getAttribute('data-vwebview-drag')
      if (attr === 'false') return false
      if (attr !== null) return true
      const style = getComputedStyle(el)
      const region = (style.getPropertyValue('--vwebview-drag') || style.getPropertyValue('-webkit-app-region') || style.getPropertyValue('app-region')).trim()
      if (region === 'no-drag') return false
      if (region === 'drag') return true
    }
    return false
  }

  addEventListener('mousedown', (e) => {
    if (e.button !== 0) return
    if (!dragRegion(e.target)) return
    e.preventDefault()
    post({ vwv: 'win', op: e.detail === 2 ? 'maximize' : 'drag' })
  }, { capture: true })
})()`
}
