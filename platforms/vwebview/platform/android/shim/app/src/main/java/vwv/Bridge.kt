package vwv

import android.webkit.JavascriptInterface
import org.json.JSONArray

/**
 * Вход из страницы в прокладку. Странице виден не он, а window.vwebview,
 * который строит script(): синхронные вызовы идут прямо, асинхронные
 * (системные диалоги) отвечают через __ret, события приходят через __emit.
 *
 * Методы зовутся из потока WebView; всё, что трогает окно, Main переносит в
 * главный поток сам.
 */
internal class Bridge(private val main: Main, private val app: App) {

    // --- Приложение и окно ---

    @JavascriptInterface fun info(): String = app.info().toString()
    @JavascriptInterface fun home(): String = app.home()
    @JavascriptInterface fun setHome(url: String) = main.setHome(url)
    @JavascriptInterface fun ready() = main.markReady()
    @JavascriptInterface fun reload() = main.reloadApp()
    @JavascriptInterface fun toBack() = main.toBack()
    @JavascriptInterface fun systemBars(dark: Boolean, color: String) = main.applySystemBars(dark, color)
    @JavascriptInterface fun insets(): String = main.insetsJson()
    @JavascriptInterface fun takeLink(): String = main.takeLink()
    @JavascriptInterface fun isForeground(): Boolean = App.foreground
    @JavascriptInterface fun battery() = main.askIgnoreBatteryOptimizations()
    @JavascriptInterface fun openExternal(url: String) = main.openExternal(url)
    @JavascriptInterface fun clipboard(): String = main.clipboardText()
    @JavascriptInterface fun log(text: String) = Log.warn("страница: $text")

    // --- Хранилища ---

    @JavascriptInterface fun storeGet(key: String): String? = app.store.get(key)
    @JavascriptInterface fun storeSet(key: String, value: String): Boolean = app.store.set(key, value)
    @JavascriptInterface fun storeRemove(key: String) = app.store.remove(key)
    @JavascriptInterface fun secureGet(key: String): String? = app.store.secret(key)
    @JavascriptInterface fun secureSet(key: String, value: String): Boolean = app.store.setSecret(key, value)
    @JavascriptInterface fun secureRemove(key: String) = app.store.removeSecret(key)

    // --- Ключи устройства ---

    @JavascriptInterface fun keyPublic(alias: String): String = Keys.publicKey(alias)
    @JavascriptInterface fun keyStorage(alias: String): String = Keys.storage(alias)
    @JavascriptInterface fun keySign(alias: String, payload: String): String = Keys.sign(alias, payload)

    // --- Ключ входа по биометрии ---

    @JavascriptInterface fun bioKind(): String = Bio.kind(app)
    @JavascriptInterface fun bioEnable(alias: String): String = Bio.enable(app, alias)
    @JavascriptInterface fun bioRemove(alias: String) = Bio.remove(alias)
    @JavascriptInterface fun bioSign(id: Int, alias: String, message: String, title: String, cancel: String) =
        main.bioSign(id, alias, message, title, cancel)

    // --- Разрешения ---

    @JavascriptInterface fun permCheck(name: String): Boolean = main.permissionGranted(name)
    @JavascriptInterface fun permRequest(id: Int, name: String) = main.permissionRequest(id, name)

    // --- Сканер QR ---

    @JavascriptInterface fun qrScan(id: Int, json: String) = main.qrScan(id, json)
    @JavascriptInterface fun qrMove(json: String) = main.qrMove(json)
    @JavascriptInterface fun qrStop() = main.qrStop()
    @JavascriptInterface fun qrTorch(on: Boolean) = main.qrTorch(on)
    @JavascriptInterface fun qrHasTorch(): Boolean = Scan.hasTorch(app)

    // --- Уведомления ---

    @JavascriptInterface fun notifyAllowed(): Boolean = Notify.allowed(app)
    @JavascriptInterface fun notifyChannels(json: String) = Notify.channels(app, runCatching { JSONArray(json) }.getOrNull())
    @JavascriptInterface fun notifyShow(json: String): Boolean = main.showNotification(json)
    @JavascriptInterface fun notifyCancel(tag: String) = Notify.cancel(app, tag)
    @JavascriptInterface fun notifyClear() = Notify.clear(app)

    // --- Сокет ---

    @JavascriptInterface fun socketConfigure(json: String): Boolean = Socket.configure(app, json)
    @JavascriptInterface fun socketKeep(mode: String) = Socket.setKeep(app, mode)
    @JavascriptInterface fun socketMode(): String = Socket.keep(app)
    @JavascriptInterface fun socketSend(text: String): Boolean = Socket.send(text)
    @JavascriptInterface fun socketOpen(): Boolean = Socket.isOpen()
    @JavascriptInterface fun socketReconnect() = Socket.reconnect()

    // --- VPN и приложения ---

    @JavascriptInterface fun vpnPrepared(): Boolean = Vpn.prepared(app)
    @JavascriptInterface fun vpnPrepare(id: Int) = main.vpnPrepare(id)
    @JavascriptInterface fun vpnActive(): Boolean = Vpn.active()
    @JavascriptInterface fun appsList(): String = runCatching { Apps.list(app).toString() }.getOrDefault("[]")
    @JavascriptInterface fun appsIcon(id: String, size: Int): String = runCatching { Apps.icon(app, id, size) }.getOrDefault("")

    // --- Файлы и обновление ---

    @JavascriptInterface fun fileBegin(): String = main.files.begin()
    @JavascriptInterface fun fileChunk(token: String, base64: String): Boolean = main.files.append(token, base64)
    @JavascriptInterface fun fileDrop(token: String) = main.files.drop(token)
    @JavascriptInterface fun fileSave(id: Int, token: String, name: String, mime: String) = main.saveFile(id, token, name, mime)
    @JavascriptInterface fun install(token: String, sha256: String): String = main.installUpdate(token, sha256)

    companion object {
        const val NAME = "__vwv"

        /** Версия API window.vwebview. Добавили возможность — подняли. */
        const val VERSION = 6

        /** Мост, а за ним скрипт приложения. Ставится до скриптов страницы. */
        fun script(appScript: String): String = BOOT + "\n;(function () {\n  if (!window.vwebview) return\n  try {\n" +
            appScript + "\n  } catch (e) { window.$NAME && window.$NAME.log('скрипт приложения: ' + e) }\n})()\n"

        private val BOOT = """
;(function () {
  if (window.top !== window || window.vwebview) return
  const n = window.$NAME
  if (!n) return

  const subs = {}
  const calls = {}
  let seq = 0
  const on = (name, cb) => {
    (subs[name] = subs[name] || []).push(cb)
    return () => { subs[name] = (subs[name] || []).filter((f) => f !== cb) }
  }
  const call = (start) => new Promise((resolve) => {
    const id = ++seq
    calls[id] = resolve
    start(id)
  })
  const json = (s, d) => { try { return s ? JSON.parse(s) : d } catch (e) { return d } }
  const str = (v) => (v === undefined || v === null ? '' : String(v))

  // Двоичное едет через мост строками base64, кусками: целый файл стал бы
  // одной строкой в десятки мегабайт.
  const CHUNK = 256 * 1024
  const b64 = (bytes) => {
    let s = ''
    for (let at = 0; at < bytes.length; at += 8192) s += String.fromCharCode.apply(null, bytes.subarray(at, at + 8192))
    return btoa(s)
  }
  const upload = async (blob) => {
    const token = n.fileBegin()
    if (!token) return ''
    try {
      const bytes = new Uint8Array(await blob.arrayBuffer())
      for (let at = 0; at < bytes.length; at += CHUNK) {
        if (!n.fileChunk(token, b64(bytes.subarray(at, at + CHUNK)))) return ''
      }
    } catch (e) {
      n.fileDrop(token)
      n.log('файл не прочитан: ' + e)
      return ''
    }
    return token
  }

  const api = {
    platform: 'android',
    api: $VERSION,
    on,
    __emit: (name, data) => { for (const cb of (subs[name] || []).slice()) { try { cb(data) } catch (e) { console.error(e) } } },
    __ret: (id, value) => { const r = calls[id]; if (!r) return; delete calls[id]; r(value) },

    app: {
      info: () => json(n.info(), {}),
      home: () => n.home(),
      setHome: (url) => n.setHome(str(url)),
      ready: () => n.ready(),
      reload: () => n.reload(),
      background: () => n.toBack(),
      systemBars: (dark, color) => n.systemBars(!!dark, str(color)),
      insets: () => json(n.insets(), {}),
      link: () => n.takeLink() || '',
      foreground: () => n.isForeground(),
      battery: () => n.battery(),
      open: (url) => n.openExternal(str(url)),
      clipboard: () => n.clipboard() || '',
      log: (text) => n.log(str(text)),
    },
    store: {
      get: (k) => n.storeGet(str(k)) ?? null,
      set: (k, v) => n.storeSet(str(k), str(v)),
      remove: (k) => n.storeRemove(str(k)),
    },
    secure: {
      get: (k) => n.secureGet(str(k)) ?? null,
      set: (k, v) => n.secureSet(str(k), str(v)),
      remove: (k) => n.secureRemove(str(k)),
    },
    keys: {
      publicKey: (alias) => n.keyPublic(str(alias)),
      storage: (alias) => n.keyStorage(str(alias)),
      sign: (alias, text) => n.keySign(str(alias), str(text)),
    },
    // Ключ входа по биометрии: подпись только после отпечатка. Ответы —
    // { public } / { signature } или { error }.
    bio: {
      kind: () => n.bioKind(),
      enable: (alias) => json(n.bioEnable(str(alias)), { error: 'failed' }),
      remove: (alias) => n.bioRemove(str(alias)),
      sign: (alias, text, title, cancel) => call((id) => n.bioSign(id, str(alias), str(text), str(title), str(cancel))),
    },
    permissions: {
      check: (name) => n.permCheck(str(name)),
      request: (name) => call((id) => n.permRequest(id, str(name))),
    },
    // Сканер QR. Код ищется только внутри рамки.
    //  - scan({ hint, torch }) — на весь экран со своей рамкой, подписью, ✕ и кнопкой фонарика
    //    (torch — её надпись; без неё кнопки нет).
    //  - scan({ view, frame, radius, scale }) — только картинка камеры в прямоугольнике страницы;
    //    рамку, подпись, кнопки рисует страница — рядом с view: картинка лежит поверх страницы.
    //    view и frame — { x, y, w, h } в CSS-пикселях от угла окна (getBoundingClientRect),
    //    frame — где искать код (нет — весь view), radius — скругление углов view, scale —
    //    devicePixelRatio. При прокрутке и смене размеров — move({ view, frame, radius, scale }),
    //    закрыть — stop(), фонарик — torch(on), есть ли он — hasTorch().
    // Ответ scan — { text } или { error: canceled | denied | unavailable | busy }.
    qr: {
      scan: (opts) => call((id) => n.qrScan(id, JSON.stringify(opts || {}))),
      move: (opts) => n.qrMove(JSON.stringify(opts || {})),
      stop: () => n.qrStop(),
      torch: (on) => n.qrTorch(!!on),
      hasTorch: () => n.qrHasTorch(),
    },
    notify: {
      allowed: () => n.notifyAllowed(),
      channels: (list) => n.notifyChannels(JSON.stringify(list || [])),
      show: (spec) => n.notifyShow(JSON.stringify(spec || {})),
      cancel: (tag) => n.notifyCancel(str(tag)),
      clear: () => n.notifyClear(),
    },
    socket: {
      configure: (cfg) => n.socketConfigure(JSON.stringify(cfg || {})),
      keep: (mode) => n.socketKeep(str(mode)),
      mode: () => n.socketMode(),
      send: (frame) => n.socketSend(typeof frame === 'string' ? frame : JSON.stringify(frame)),
      isOpen: () => n.socketOpen(),
      reconnect: () => n.socketReconnect(),
      onMessage: (cb) => on('socket:message', cb),
      onState: (cb) => on('socket:state', cb),
    },
    vpn: {
      prepared: () => n.vpnPrepared(),
      prepare: () => call((id) => n.vpnPrepare(id)),
      active: () => n.vpnActive(),
      onState: (cb) => on('vpn:state', cb),
    },
    apps: {
      list: () => json(n.appsList(), []),
      icon: (id, size) => {
        const b = n.appsIcon(str(id), (size | 0) || 96)
        return b ? 'data:image/png;base64,' + b : ''
      },
    },
    files: {
      save: async (blob, name) => {
        const token = await upload(blob)
        if (!token) return false
        return call((id) => n.fileSave(id, token, str(name) || 'file', blob.type || ''))
      },
    },
    update: {
      install: async (blob, sha256) => {
        const token = await upload(blob)
        if (!token) return { ok: false, error: 'install_failed' }
        const err = n.install(token, str(sha256))
        return err ? { ok: false, error: err } : { ok: true }
      },
    },
  }
  Object.defineProperty(window, 'vwebview', { value: api })
})()
"""
    }
}
