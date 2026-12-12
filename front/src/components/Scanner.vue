<script setup>
// Камера и распознавание QR, пока код не найден. Где есть встроенный распознаватель (BarcodeDetector —
// Chromium на Android), сначала он; кадр всё равно уходит и в Go (/api/qr, свой декодер).
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { api } from '../lib/api.js'
import { cameraAllowed, nativeScanner, qr } from '../lib/bridge.js'
import { t } from '../lib/i18n.js'

// fail — доступ к камере запрещён (текст для человека); missing — камеры нет или система её не
// даёт (Mac, iPad в окне): без сообщения, привязка остаётся по ключу и картинке
const emit = defineEmits(['found', 'fail', 'missing'])

// Android с новой прокладкой: картинку камеры кладёт прокладка (Camera2 и ZXing, как системная
// камера) ровно в квадрат .scanner, код ищет только в нём. Квадрат и всё вокруг рисует страница;
// картинка лежит поверх страницы, поэтому рамка — снаружи квадрата (outline), фонарик — под ним
const box = ref(null)
const torch = ref(false)
const hasTorch = ref(false)
let frameId = 0
let last = ''

const RADIUS = 20

function place() {
  const r = box.value.getBoundingClientRect()
  const view = { x: r.left, y: r.top, w: r.width, h: r.height }
  return { view, frame: view, radius: RADIUS, scale: window.devicePixelRatio || 1 }
}

// каждый кадр: квадрат двигают прокрутка, клавиатура и анимация открытия листа — событий на
// всё это нет, а getBoundingClientRect дёшев. Прокладке — только когда место изменилось
function follow() {
  if (stopped || !box.value) return
  const p = place()
  const key = JSON.stringify(p)
  if (key !== last) {
    last = key
    qr.move(p)
  }
  frameId = requestAnimationFrame(follow)
}

async function native() {
  if (!(await cameraAllowed())) {
    emit('fail', t('Нет доступа к камере'))
    return
  }
  if (stopped || !box.value) return
  hasTorch.value = qr.hasTorch()
  torch.value = false
  const p = place()
  last = JSON.stringify(p)
  const scan = qr.scan(p)
  live.value = true
  cancelAnimationFrame(frameId)
  frameId = requestAnimationFrame(follow)
  const r = await scan.catch(() => ({ error: 'unavailable' }))
  live.value = false
  cancelAnimationFrame(frameId)
  if (stopped) return
  if (r?.text) return emit('found', r.text)
  // прокладка отдаёт камеру, когда приложение уходит в фон, — вернулись, открыть снова
  if (r?.error === 'canceled' || r?.error === 'busy') return resumeWhenVisible()
  if (r?.error === 'denied') emit('fail', t('Нет доступа к камере'))
  else emit('missing')
}

function resumeWhenVisible() {
  if (document.visibilityState === 'visible') return setTimeout(() => !stopped && native(), 300)
  const on = () => {
    if (document.visibilityState !== 'visible') return
    document.removeEventListener('visibilitychange', on)
    if (!stopped) native()
  }
  document.addEventListener('visibilitychange', on)
}

function toggleTorch() {
  torch.value = !torch.value
  qr.torch(torch.value)
}

const video = ref(null)
const live = ref(false)
let stream = null
let capture = null
let detector = null
let timer = 0
let stopped = false
const canvas = document.createElement('canvas')

// кадр — видимый квадрат видоискателя без уменьшения: плотный QR переноса на 960 по длинной
// стороне получал по 2–3 пикселя на модуль и не читался
const MAX_SIDE = 1080
const EVERY = 100

async function makeDetector() {
  if (!('BarcodeDetector' in window)) return null
  try {
    const formats = await window.BarcodeDetector.getSupportedFormats()
    return formats.includes('qr_code') ? new window.BarcodeDetector({ formats: ['qr_code'] }) : null
  } catch {
    return null
  }
}

// на части Android камера WebView без continuous держит фокус, выставленный при открытии,
// и код вблизи остаётся размытым
async function tune(track) {
  const caps = track.getCapabilities?.() || {}
  const adv = {}
  for (const key of ['focusMode', 'exposureMode', 'whiteBalanceMode']) {
    if (caps[key]?.includes('continuous')) adv[key] = 'continuous'
  }
  if (Object.keys(adv).length) await track.applyConstraints({ advanced: [adv] }).catch(() => {})
}

async function start() {
  if (!(await cameraAllowed())) {
    emit('fail', t('Нет доступа к камере'))
    return
  }
  try {
    stream = await navigator.mediaDevices.getUserMedia({
      video: { facingMode: { ideal: 'environment' }, width: { ideal: 1920 }, height: { ideal: 1080 } },
      audio: false,
    })
  } catch (e) {
    if (e?.name === 'NotAllowedError') emit('fail', t('Нет доступа к камере'))
    else emit('missing')
    return
  }
  if (stopped) return stop()
  // Android WebView: drawImage(video) часто даёт чёрный кадр — кадр берём у самой дорожки
  const track = stream.getVideoTracks()[0]
  if (track) await tune(track)
  if (track && 'ImageCapture' in window) {
    try {
      capture = new window.ImageCapture(track)
    } catch {}
  }
  detector = await makeDetector()
  video.value.srcObject = stream
  await video.value.play().catch(() => {})
  live.value = true
  tick()
}

// frame — квадрат по центру кадра (то, что видно в видоискателе)
async function frame(v) {
  let src = v
  let w = v.videoWidth
  let h = v.videoHeight
  let bmp = null
  if (capture) {
    try {
      bmp = await capture.grabFrame()
      src = bmp
      w = bmp.width
      h = bmp.height
    } catch {
      capture = null
    }
  }
  if (!w || !h) return null
  const side = Math.min(w, h)
  const out = Math.min(side, MAX_SIDE)
  canvas.width = out
  canvas.height = out
  canvas.getContext('2d').drawImage(src, (w - side) / 2, (h - side) / 2, side, side, 0, 0, out, out)
  bmp?.close?.()
  return new Promise((r) => canvas.toBlob(r, 'image/jpeg', 0.92))
}

function found(text) {
  if (!text || stopped) return false
  emit('found', text)
  return true
}

async function tick() {
  if (stopped) return
  const v = video.value
  if (v && v.videoWidth) {
    if (detector) {
      try {
        // без служб Google распознаватель может не ответить вовсе — тогда только Go
        const codes = await Promise.race([
          detector.detect(v),
          new Promise((_, reject) => setTimeout(() => reject(new Error('timeout')), 2000)),
        ])
        if (found(codes.find((c) => c.rawValue)?.rawValue)) return
      } catch {
        detector = null
      }
    }
    const blob = await frame(v).catch(() => null)
    if (blob && !stopped) {
      try {
        const { text } = await api.qr(blob)
        if (found(text)) return
      } catch {}
    }
  }
  timer = setTimeout(tick, EVERY)
}

function stop() {
  stopped = true
  clearTimeout(timer)
  cancelAnimationFrame(frameId)
  if (nativeScanner) qr.stop()
  stream?.getTracks().forEach((t) => t.stop())
  stream = null
  capture = null
}

onMounted(() => (nativeScanner ? native() : start()))
onBeforeUnmount(stop)
</script>

<template>
  <template v-if="nativeScanner">
    <div ref="box" class="scanner native" :class="{ live }">
      <div class="wait"><span class="spinner" /></div>
    </div>
    <button v-if="hasTorch" class="btn torch" :class="{ on: torch }" @click="toggleTorch">
      {{ torch ? t('Выключить фонарик') : t('Фонарик') }}
    </button>
  </template>
  <div v-else class="scanner">
    <video ref="video" playsinline muted />
    <div class="frame" :class="{ live }"><i /><i /><i /><i /></div>
    <div v-if="!live" class="wait"><span class="spinner" /></div>
  </div>
</template>

<style scoped>
/* на широком экране (iPad) квадрат во всю ширину выталкивал кнопки за низ — не выше ~половины экрана */
.scanner {
  position: relative;
  width: min(100%, 420px, 45vh);
  margin: 0 auto;
  aspect-ratio: 1;
  border-radius: 20px;
  overflow: hidden;
  background: #000;
}
video { width: 100%; height: 100%; object-fit: cover; display: block; }
/* картинка прокладки ложится поверх квадрата — рамка снаружи, иначе её не видно */
.scanner.native { overflow: visible; outline: 3px solid var(--accent); outline-offset: 5px; opacity: .55; transition: opacity .3s; }
.scanner.native.live { opacity: 1; }
.torch { display: block; margin: 14px auto 0; }
.torch.on { background: var(--accent); color: #fff; }
.wait { position: absolute; inset: 0; display: grid; place-items: center; color: var(--muted); }
.frame { position: absolute; inset: 14%; }
.frame i { position: absolute; width: 34px; height: 34px; border: 3px solid var(--accent); opacity: .5; transition: opacity .3s; }
.frame.live i { opacity: 1; }
.frame i:nth-child(1) { top: 0; left: 0; border-right: 0; border-bottom: 0; border-top-left-radius: 14px; }
.frame i:nth-child(2) { top: 0; right: 0; border-left: 0; border-bottom: 0; border-top-right-radius: 14px; }
.frame i:nth-child(3) { bottom: 0; left: 0; border-right: 0; border-top: 0; border-bottom-left-radius: 14px; }
.frame i:nth-child(4) { bottom: 0; right: 0; border-left: 0; border-top: 0; border-bottom-right-radius: 14px; }
</style>
