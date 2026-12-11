// Платформа под страницей. Компьютер и iOS — окно vwebview: события Go — vwebview.on('vauth').
// Android — WebView прокладки: события — /api/events, ключи — Keystore (vwebview.keys,
// vwebview.bio). Вопросы приходят, пока программа запущена.
import { t } from './i18n.js'

const vw = window.vwebview

export const isAndroid = !!(vw && vw.socket && vw.keys)
const hasBridge = !!(vw && vw.invoke)

// nativeWindow — окно программы на компьютере (без рамки): свернуть, закрыть. В iOS и Android — null.
const touch = /iPhone|iPad|iPod|Android/.test(navigator.userAgent) || navigator.maxTouchPoints > 1
export const nativeWindow = !isAndroid && !touch && vw?.window ? vw.window : null

// listen — события программы: changed, open (щелчок по уведомлению, request — какой вопрос).
export function listen(fn) {
  if (hasBridge) {
    vw.on('vauth', (e) => fn(typeof e === 'string' ? JSON.parse(e) : e))
    return
  }
  const open = () => {
    const es = new EventSource('/api/events')
    es.onmessage = (m) => {
      try {
        fn(JSON.parse(m.data))
      } catch {}
    }
    es.onerror = () => {
      es.close()
      setTimeout(() => {
        fn({ type: 'changed' })
        open()
      }, 2000)
    }
  }
  open()
}

export class SignError extends Error {
  constructor(code) {
    super(t(bioText[code] || 'не удалось подписать'))
    this.code = code
  }
}

const bioText = {
  canceled: 'отменено',
  locked: 'биометрия заблокирована — разблокируйте телефон кодом и попробуйте снова',
  unavailable: 'отпечаток не настроен на телефоне',
  gone: 'ключ пропал: сменились отпечатки. Привяжите проект заново',
  failed: 'не удалось подписать',
}

// Android: ключ ответов привязки — обычный в Keystore или биометрический.
export function bioKind() {
  return isAndroid ? vw.bio.kind() : ''
}

export function devicePub(alias, biometric) {
  if (biometric) {
    const r = vw.bio.enable(alias)
    if (r.error) throw new SignError(r.error)
    return r.public
  }
  const pub = vw.keys.publicKey(alias)
  if (!pub) throw new SignError('failed')
  return pub
}

// sign — подпись того, что прислал Go ({message, alias, biometric, reason}).
export async function sign(req) {
  if (req.biometric) {
    const r = await vw.bio.sign(req.alias, req.message, req.reason, t('Отмена'))
    if (r.error) throw new SignError(r.error)
    return r.signature
  }
  const sig = vw.keys.sign(req.alias, req.message)
  if (!sig) throw new SignError('failed')
  return sig
}

export function removeKey(alias) {
  if (isAndroid && alias) vw.bio.remove(alias)
}

export function deviceModel() {
  try {
    return (vw.app.info() || {}).model || ''
  } catch {
    return ''
  }
}

export function clipboardText() {
  if (isAndroid) return Promise.resolve(vw.app.clipboard() || '')
  return navigator.clipboard?.readText?.() ?? Promise.resolve('')
}

export async function cameraAllowed() {
  if (!isAndroid) return true
  if (vw.permissions.check('camera')) return true
  return !!(await vw.permissions.request('camera'))
}

// nativeScanner — Android-прокладка со сканером QR в странице (Camera2 + ZXing, мост v6):
// картинка камеры в прямоугольнике страницы, остальное рисует страница
export const nativeScanner = isAndroid && !!vw.qr?.move
export const qr = nativeScanner ? vw.qr : null

// newRequestAlert — новый вопрос открылся (событие open с alert): сигнал на всех платформах
// одинаковый — два тона, как у входящего сообщения, файла звука не нужно; где есть — вибрация.
// На iOS alert не приходит: там звук и вибрацию даёт система (core.Options.Alert). Браузерный
// движок может требовать касания до звука — контекст заводится и будится первым касанием
let audio = null
function audioContext() {
  const AC = window.AudioContext || window.webkitAudioContext
  if (!audio && AC) audio = new AC()
  if (audio?.state === 'suspended') audio.resume().catch(() => {})
  return audio
}
for (const ev of ['pointerdown', 'keydown']) {
  document.addEventListener(ev, () => audioContext(), { once: true, capture: true })
}

export function newRequestAlert() {
  if (document.hidden) return
  navigator.vibrate?.([60, 80, 60])
  try {
    const audio = audioContext()
    if (!audio) return
    const t = audio.currentTime
    for (const [freq, at] of [[880, 0], [1320, 0.14]]) {
      const osc = audio.createOscillator()
      const gain = audio.createGain()
      osc.type = 'sine'
      osc.frequency.value = freq
      gain.gain.setValueAtTime(0.0001, t + at)
      gain.gain.exponentialRampToValueAtTime(0.25, t + at + 0.02)
      gain.gain.exponentialRampToValueAtTime(0.0001, t + at + 0.22)
      osc.connect(gain).connect(audio.destination)
      osc.start(t + at)
      osc.stop(t + at + 0.24)
    }
  } catch {}
}

// appReady — Android (app.json waitReady): заставка прокладки снимается, когда страница готова
export function appReady() {
  if (isAndroid) vw.app.ready()
}

// stopAndroidService — прежние версии держали фоновую службу и её уведомления; режим
// хранится в прокладке и пережил бы обновление.
export function stopAndroidService() {
  vw.socket.keep('off')
  vw.notify.clear()
}