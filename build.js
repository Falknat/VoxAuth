#!/usr/bin/env node
/**
 * Сборка vAuth
 *   node build.js          — меню
 *   node build.js windows  — фронт + vAuth.exe и vAuth-arm64.exe → build/windows, затем запуск
 *   node build.js mac      — фронт + vAuth.app для Apple Silicon (vwebview/cmd/vapp) → build/mac и zip
 *   node build.js linux    — фронт + vAuth для Linux (amd64, arm64) → build/linux/vAuth-linux-<arch>.tar.gz
 *   node build.js android  — фронт + vAuth.apk (и .aab): Go — libapp.so рядом с прокладкой
 *                            (vwebview/cmd/vapk) → build/android
 *   node build.js ios      — фронт + vAuth.ipa, подпись ad-hoc (vwebview/cmd/vipa) → build/ios
 *   node build.js all      — всё перечисленное
 *   node build.js server   — vauth-server для linux, windows, macOS (amd64, arm64) → build/server
 *   --no-run — собрать Windows без запуска.
 *
 * Перед сборкой platforms/vwebview и platforms/dbvox сверяются со своими репозиториями на
 * git.voxsel.ru; нет связи — собирается копия из проекта. Выключить — AUTO_UPDATE_LIBS = false.
 * Нужны Go, Node и git.
 *
 * Версия программы — X.Y.ZZ в platforms/app/version.go, одна на все платформы: каждая сборка
 * увеличивает её (0.0.01 … 0.0.99 → 0.1.00 …). Сборка упала — версия возвращается. versionCode
 * Android — из неё же (X·10000 + Y·100 + ZZ).
 *
 * Ключ подписи APK — platforms/app/keystore (release.key.pem, release.cert.pem; в git не идёт).
 * Нет — build.js создаёт его при первой сборке Android.
 */

const { spawn } = require('child_process')
const fs = require('fs')
const os = require('os')
const path = require('path')
const readline = require('readline')
const zlib = require('zlib')

// Инструменты разработчика (F12) в программе: false — выключены, для выпуска
const DEV_TOOLS = false

// Обновлять platforms/vwebview и platforms/dbvox из их репозиториев перед сборкой:
// false — собирается то, что лежит в проекте (свои правки в них не затрутся)
const AUTO_UPDATE_LIBS = true

const root = __dirname
const FRONTEND = path.join(root, 'front')
const SERVER = path.join(root, 'platforms', 'server')
const APP = path.join(root, 'platforms', 'app')
const VERSION_GO = path.join(APP, 'version.go')
const WEB_DIST = path.join(APP, 'web', 'dist')
const KEYSTORE = path.join(APP, 'keystore')
const BUILD = path.join(root, 'build')
const BUILD_WIN = path.join(BUILD, 'windows')
const BUILD_MAC = path.join(BUILD, 'mac')
const BUILD_LINUX = path.join(BUILD, 'linux')
const BUILD_ANDROID = path.join(BUILD, 'android')
const BUILD_IOS = path.join(BUILD, 'ios')
const BUILD_SERVER = path.join(BUILD, 'server')
const EXE = 'vAuth.exe'

const LIBS = [
  { name: 'vwebview', dir: path.join(root, 'platforms', 'vwebview'), git: 'https://git.voxsel.ru/p/vwebview.git' },
  { name: 'dbvox', dir: path.join(root, 'platforms', 'dbvox'), git: 'https://git.voxsel.ru/p/dbvox.git' },
]

const WIN = process.platform === 'win32'

// Заглушка, которая лежит в web/dist в репозитории: go build должен работать и без Node.
const PLACEHOLDER = `<!doctype html>
<html lang="ru">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>vAuth</title></head>
<body style="background:#111317;color:#e6e8ec;font:15px system-ui;padding:24px">Фронт не собран: node build.js</body>
</html>
`

const c = { reset: '\x1b[0m', bold: '\x1b[1m', dim: '\x1b[2m', mint: '\x1b[38;5;79m', green: '\x1b[32m', yellow: '\x1b[33m', red: '\x1b[31m' }
const log = (msg = '', color = c.reset) => console.log(`${color}${msg}${c.reset}`)
const info = (msg) => log(`  ${msg}`, c.dim)

function step(name, detail, ms) {
  const time = ms === undefined ? '' : `${c.dim}${(ms / 1000).toFixed(1)}s${c.reset}`
  console.log(`  ${c.green}✓${c.reset} ${name.padEnd(16)}${detail.padEnd(40)}${time}`)
}

function proc(file, args, opts = {}) {
  return new Promise((resolve) => {
    const o = {
      cwd: opts.cwd || root,
      env: { ...process.env, ...opts.env },
      shell: !!opts.shell,
      stdio: opts.stdio || ['ignore', 'pipe', 'pipe'],
      windowsHide: true,
    }
    const p = opts.shell ? spawn(file, o) : spawn(file, args, o)
    let stdout = ''
    let stderr = ''
    p.stdout?.on('data', (d) => (stdout += d))
    p.stderr?.on('data', (d) => (stderr += d))
    p.on('error', (error) => resolve({ status: -1, stdout, stderr, error }))
    p.on('close', (status) => resolve({ status, stdout, stderr }))
  })
}

async function quiet(cmd, opts = {}) {
  const t0 = Date.now()
  const r = await proc(cmd, [], { ...opts, shell: true })
  if (r.status !== 0) {
    const out = `${r.stdout}${r.stderr}${r.error ? r.error.message : ''}`.trim()
    throw new Error(`«${cmd}» завершилась с ошибкой${out ? '\n\n' + out : ''}`)
  }
  return Date.now() - t0
}

// all — дождаться всех и упасть первой ошибкой: соседние шаги не бросаются на полпути.
async function all(list) {
  const res = await Promise.allSettled(list)
  const bad = res.find((r) => r.status === 'rejected')
  if (bad) throw bad.reason
  return res.map((r) => r.value)
}

const sizeMB = (n) => `${(n / (1024 * 1024)).toFixed(2)} MB`
const sizeKB = (n) => `${Math.round(n / 1024)} KB`
const fileSize = (file) => fs.statSync(file).size
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

function restorePlaceholder() {
  fs.rmSync(WEB_DIST, { recursive: true, force: true })
  fs.mkdirSync(WEB_DIST, { recursive: true })
  fs.writeFileSync(path.join(WEB_DIST, 'index.html'), PLACEHOLDER, 'utf8')
}

// ─── Версия ───

const VERSION_RE = /var Version = "(\d+)\.(\d+)\.(\d+)"/

function readVersion(file = VERSION_GO) {
  const m = fs.readFileSync(file, 'utf8').match(VERSION_RE)
  if (!m) throw new Error(`в ${path.relative(root, file)} нет var Version = "X.Y.ZZ"`)
  return { major: +m[1], minor: +m[2], patch: +m[3] }
}

const formatVersion = (v) => `${v.major}.${v.minor}.${String(v.patch).padStart(2, '0')}`
const versionCode = (v) => v.major * 10000 + v.minor * 100 + v.patch

function nextVersion({ major, minor, patch }) {
  patch++
  if (patch > 99) {
    patch = 0
    minor++
  }
  if (minor > 9) {
    minor = 0
    major++
  }
  return { major, minor, patch }
}

function writeVersion(v) {
  const src = fs.readFileSync(VERSION_GO, 'utf8')
  fs.writeFileSync(VERSION_GO, src.replace(VERSION_RE, `var Version = "${formatVersion(v)}"`), 'utf8')
}

// ─── Свои пакеты из git ───

function libFiles(dir) {
  const out = []
  const walk = (base) => {
    for (const ent of fs.readdirSync(base, { withFileTypes: true })) {
      if (ent.name === '.git') continue
      const full = path.join(base, ent.name)
      if (ent.isDirectory()) walk(full)
      else out.push(path.relative(dir, full).split(path.sep).join('/'))
    }
  }
  if (fs.existsSync(dir)) walk(dir)
  return out
}

function takeLib(lib, src) {
  fs.rmSync(path.join(lib.dir, '.git'), { recursive: true, force: true })
  const want = new Set(libFiles(src))
  for (const rel of libFiles(lib.dir)) if (!want.has(rel)) fs.rmSync(path.join(lib.dir, ...rel.split('/')), { force: true })
  // Время из архива — время коммита: Go сверяет свой кэш по размеру и времени файла и мог бы
  // взять старое содержимое, поэтому ставится текущее.
  const now = new Date()
  for (const rel of want) {
    const to = path.join(lib.dir, ...rel.split('/'))
    fs.mkdirSync(path.dirname(to), { recursive: true })
    fs.copyFileSync(path.join(src, ...rel.split('/')), to)
    fs.utimesSync(to, now, now)
  }
}

// syncLib — сверить копию с репозиторием: новый коммит заменяет файлы, сервер недоступен —
// собирается то, что лежит.
async function syncLib(lib) {
  const cache = path.join(BUILD, `.${lib.name}.git`)
  const revFile = path.join(BUILD, `.${lib.name}-rev`)
  const hasLocal = fs.existsSync(path.join(lib.dir, 'go.mod'))
  const git = (args, opts) => proc('git', ['--git-dir', cache, ...args], opts)
  const offline = () => {
    if (!hasLocal) throw new Error(`не удалось скачать ${lib.name} (${lib.git})`)
    info(`${lib.name}: репозиторий недоступен, берётся копия из проекта`)
  }
  const t0 = Date.now()
  if (!fs.existsSync(path.join(cache, 'HEAD'))) {
    fs.rmSync(cache, { recursive: true, force: true })
    fs.mkdirSync(BUILD, { recursive: true })
    const cloned = await proc('git', ['clone', '--quiet', '--bare', lib.git, cache])
    if (cloned.error) throw new Error(`git не найден: ${cloned.error.message}`)
    if (cloned.status !== 0) return offline()
  }
  let branch = ''
  for (const name of ['main', 'master']) {
    if ((await git(['fetch', '--quiet', lib.git, `+refs/heads/${name}:refs/heads/${name}`])).status === 0) {
      branch = name
      break
    }
  }
  if (!branch) return offline()

  const rev = (await git(['rev-parse', branch])).stdout.trim()
  const prev = fs.existsSync(revFile) ? fs.readFileSync(revFile, 'utf8').trim() : ''
  if (hasLocal && rev && rev === prev) {
    step(lib.name, 'без изменений', Date.now() - t0)
    return
  }
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), `${lib.name}-`))
  try {
    const tar = path.join(tmp, 'lib.tar')
    const out = fs.openSync(tar, 'w')
    const archived = await git(['archive', '--format=tar', branch], { stdio: ['ignore', out, 'pipe'] })
    fs.closeSync(out)
    if (archived.status !== 0) throw new Error(`не удалось распаковать ${lib.name}`)
    const tree = path.join(tmp, 'tree')
    fs.mkdirSync(tree)
    if ((await proc('tar', ['-xf', tar, '-C', tree])).status !== 0) throw new Error(`не удалось распаковать ${lib.name}`)
    takeLib(lib, tree)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
  if (rev) fs.writeFileSync(revFile, rev)
  step(lib.name, prev ? 'обновлён' : 'скачан', Date.now() - t0)
}

// ─── Фронт ───

function nodeModulesStale() {
  const modules = path.join(FRONTEND, 'node_modules')
  const pkg = JSON.parse(fs.readFileSync(path.join(FRONTEND, 'package.json'), 'utf8'))
  const names = Object.keys({ ...pkg.dependencies, ...pkg.devDependencies })
  if (names.some((n) => !fs.existsSync(path.join(modules, n, 'package.json')))) return true
  const installed = path.join(modules, '.package-lock.json')
  if (!fs.existsSync(installed)) return true
  return fs.statSync(path.join(FRONTEND, 'package.json')).mtimeMs > fs.statSync(installed).mtimeMs
}

async function ensureNodeModules() {
  if (!nodeModulesStale()) return
  info('npm install — зависимости фронта не все на месте, ставлю…')
  step('npm install', 'готово', await quiet('npm install --no-fund --no-audit', { cwd: FRONTEND }))
  const installed = path.join(FRONTEND, 'node_modules', '.package-lock.json')
  if (fs.existsSync(installed)) {
    const now = new Date()
    fs.utimesSync(installed, now, now)
  }
}

// buildFront — front/ → platforms/app/web/dist (outDir в vite.config.js).
async function buildFront() {
  await ensureNodeModules()
  const ms = await quiet('npx vite build --logLevel error', { cwd: FRONTEND })
  const assets = path.join(WEB_DIST, 'assets')
  const files = fs.existsSync(assets) ? fs.readdirSync(assets) : []
  const total = files.reduce((s, f) => s + fs.statSync(path.join(assets, f)).size, 0)
  step('фронт', `${files.length} файла · ${sizeKB(total)}`, ms)
}

// ─── Общее для целей ───

// ldflags — версия, DEV_TOOLS и -checklinkname=0 с Go 1.27 (окну vwebview на Mac и Linux нужен
// переход в runtime.asmcgocall, линковщик его иначе запрещает).
let goMinor = null
async function ldflags(text, extra = '') {
  if (goMinor === null) {
    const ver = (await proc('go', ['env', 'GOVERSION'])).stdout.trim()
    goMinor = Number(/^go1\.(\d+)/.exec(ver)?.[1] || 0)
  }
  const flags = ['-s', '-w', `-X main.Version=${text}`, `-X main.DevTools=${DEV_TOOLS ? 1 : 0}`]
  if (goMinor >= 27) flags.push('-checklinkname=0')
  if (extra) flags.push(extra)
  return flags.join(' ')
}

const goBuild = (out, env, flags, tags = '') =>
  quiet(`go build -trimpath ${tags ? `-tags ${tags} ` : ''}-ldflags="${flags}" -o "${out}" .`, {
    cwd: APP,
    env: { CGO_ENABLED: '0', ...env },
  })

// ─── Иконка ───

// Иконка одна — platforms/app/brand/icon.png: скруглённый квадрат с прозрачными углами. Размеры под
// каждую систему vres, vapp, vapk и vipa нарезают из неё сами. Свои картинки — только у двух:
// iOS кладёт иконку на белое и скругляет сама — нужен квадрат без прозрачности; лаунчер Android
// показывает 72 из 108 dp по центру — картинка уменьшается на тёмном поле.
const ICON = path.join(APP, 'brand', 'icon.png')
const ICON_SIZE = 1024

function readPNG(file) {
  const buf = fs.readFileSync(file)
  const idat = []
  let w = 0, h = 0, bpp = 0
  for (let o = 8; o < buf.length; ) {
    const len = buf.readUInt32BE(o)
    const name = buf.toString('ascii', o + 4, o + 8)
    const data = buf.subarray(o + 8, o + 8 + len)
    if (name === 'IHDR') {
      w = data.readUInt32BE(0)
      h = data.readUInt32BE(4)
      bpp = data[9] === 6 ? 4 : data[9] === 2 ? 3 : 0
      if (data[8] !== 8 || !bpp || data[12] !== 0) throw new Error(`${path.relative(root, file)}: нужен PNG RGB или RGBA, 8 бит, без чересстрочности`)
    }
    if (name === 'IDAT') idat.push(data)
    o += 12 + len
  }
  const raw = zlib.inflateSync(Buffer.concat(idat))
  const stride = w * bpp
  const px = Buffer.alloc(w * h * 4)
  let prev = Buffer.alloc(stride)
  for (let y = 0; y < h; y++) {
    const filter = raw[y * (stride + 1)]
    const line = Buffer.from(raw.subarray(y * (stride + 1) + 1, (y + 1) * (stride + 1)))
    for (let i = 0; i < stride; i++) {
      const a = i >= bpp ? line[i - bpp] : 0
      const b = prev[i]
      const c = i >= bpp ? prev[i - bpp] : 0
      let p = 0
      if (filter === 1) p = a
      else if (filter === 2) p = b
      else if (filter === 3) p = (a + b) >> 1
      else if (filter === 4) {
        const pa = Math.abs(b - c), pb = Math.abs(a - c), pc = Math.abs(a + b - 2 * c)
        p = pa <= pb && pa <= pc ? a : pb <= pc ? b : c
      }
      line[i] = (line[i] + p) & 255
    }
    for (let x = 0; x < w; x++) {
      const s = x * bpp, d = (y * w + x) * 4
      px[d] = line[s]
      px[d + 1] = line[s + 1]
      px[d + 2] = line[s + 2]
      px[d + 3] = bpp === 4 ? line[s + 3] : 255
    }
    prev = line
  }
  return { w, h, px }
}

const CRC = Array.from({ length: 256 }, (_, n) => {
  for (let k = 0; k < 8; k++) n = n & 1 ? 0xedb88320 ^ (n >>> 1) : n >>> 1
  return n >>> 0
})

function crc32(buf) {
  let c = -1
  for (const b of buf) c = CRC[(c ^ b) & 255] ^ (c >>> 8)
  return (c ^ -1) >>> 0
}

function writePNG(file, { w, h, px }) {
  const raw = Buffer.alloc((w * 4 + 1) * h)
  for (let y = 0; y < h; y++) px.copy(raw, y * (w * 4 + 1) + 1, y * w * 4, (y + 1) * w * 4)
  const chunk = (name, data) => {
    const head = Buffer.alloc(8)
    head.writeUInt32BE(data.length)
    head.write(name, 4, 'ascii')
    const crc = Buffer.alloc(4)
    crc.writeUInt32BE(crc32(Buffer.concat([head.subarray(4), data])))
    return Buffer.concat([head, data, crc])
  }
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(w)
  ihdr.writeUInt32BE(h, 4)
  ihdr[8] = 8
  ihdr[9] = 6
  fs.writeFileSync(file, Buffer.concat([
    Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
    chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(raw)), chunk('IEND', Buffer.alloc(0)),
  ]))
}

function canvas(n, [r, g, b, a]) {
  const px = Buffer.alloc(n * n * 4)
  for (let i = 0; i < px.length; i += 4) {
    px[i] = r
    px[i + 1] = g
    px[i + 2] = b
    px[i + 3] = a
  }
  return { w: n, h: n, px }
}

// draw — src, растянутая в квадрат size с левым верхним углом (ox, oy), поверх dst; билинейно,
// с учётом прозрачности.
function draw(dst, src, ox, oy, size) {
  const clamp = (v, max) => Math.min(Math.max(v, 0), max)
  for (let y = 0; y < size; y++) {
    const fy = clamp((y + 0.5) * src.h / size - 0.5, src.h - 1)
    const y0 = Math.floor(fy), y1 = Math.min(y0 + 1, src.h - 1), ty = fy - y0
    for (let x = 0; x < size; x++) {
      const fx = clamp((x + 0.5) * src.w / size - 0.5, src.w - 1)
      const x0 = Math.floor(fx), x1 = Math.min(x0 + 1, src.w - 1), tx = fx - x0
      let r = 0, g = 0, b = 0, a = 0
      for (const [sx, sy, k] of [[x0, y0, (1 - tx) * (1 - ty)], [x1, y0, tx * (1 - ty)], [x0, y1, (1 - tx) * ty], [x1, y1, tx * ty]]) {
        const i = (sy * src.w + sx) * 4
        const w = src.px[i + 3] * k
        r += src.px[i] * w
        g += src.px[i + 1] * w
        b += src.px[i + 2] * w
        a += w
      }
      const d = ((oy + y) * dst.w + ox + x) * 4
      const sa = a / 255, da = dst.px[d + 3] / 255
      const oa = sa + da * (1 - sa)
      if (oa === 0) continue
      const mix = (c, j) => Math.round(((a ? c / a : 0) * sa + dst.px[d + j] * da * (1 - sa)) / oa)
      dst.px[d] = mix(r, 0)
      dst.px[d + 1] = mix(g, 1)
      dst.px[d + 2] = mix(b, 2)
      dst.px[d + 3] = Math.round(oa * 255)
    }
  }
}

// opaque — прозрачные углы скругления закрашиваются краем картинки по радиусу: квадрат во весь
// размер без шва.
function opaque(img) {
  const n = img.w, px = img.px, out = Buffer.from(px)
  let d = 0
  while (d < n / 2 && px[(d * n + d) * 4 + 3] < 250) d++
  const r = d / (1 - Math.SQRT1_2) + 2
  const inset = 6
  for (let y = 0; y < n; y++) {
    for (let x = 0; x < n; x++) {
      const i = (y * n + x) * 4
      if (px[i + 3] === 255) continue
      const cx = Math.min(Math.max(x, r), n - 1 - r)
      const cy = Math.min(Math.max(y, r), n - 1 - r)
      let sx, sy
      if (cx === x) [sx, sy] = [x, y < n / 2 ? inset : n - 1 - inset]
      else if (cy === y) [sx, sy] = [x < n / 2 ? inset : n - 1 - inset, y]
      else {
        const len = Math.hypot(x - cx, y - cy)
        sx = cx + (x - cx) / len * (r - inset)
        sy = cy + (y - cy) / len * (r - inset)
      }
      const j = (Math.round(sy) * n + Math.round(sx)) * 4
      const k = px[i + 3] / 255
      for (let c = 0; c < 3; c++) out[i + c] = Math.round(px[i + c] * k + px[j + c] * (1 - k))
      out[i + 3] = 255
    }
  }
  return { w: n, h: n, px: out }
}

function iosIcon() {
  const img = canvas(ICON_SIZE, [0, 0, 0, 0])
  draw(img, readPNG(ICON), 0, 0, ICON_SIZE)
  return opaque(img)
}

function androidIcon() {
  const img = canvas(ICON_SIZE, [3, 20, 13, 255])
  const size = Math.round(ICON_SIZE * 72 / 108) + 8
  const off = (ICON_SIZE - size) >> 1
  draw(img, iosIcon(), off, off, size)
  return img
}

// ─── Windows ───

async function removeFile(file) {
  for (let i = 0; ; i++) {
    try {
      fs.rmSync(file, { force: true })
      return
    } catch (e) {
      if (i >= 30) throw new Error(`не удалось заменить ${path.basename(file)}: ${e.message}`)
      await sleep(150)
    }
  }
}

async function stopRunning(out) {
  if (WIN && (await proc('taskkill', ['/F', '/IM', path.basename(out)])).status === 0) step('остановлен', path.basename(out))
  await removeFile(out)
}

const WIN_ARCHES = [
  { arch: 'amd64', exe: EXE },
  { arch: 'arm64', exe: 'vAuth-arm64.exe' },
]

const EXE_INFO = {
  product: 'vAuth',
  description: 'vAuth — подтверждение входов и действий',
  company: 'vAuth',
}

async function buildWindows(text, ready) {
  // сведения — файлом: кириллица в командной строке Windows портится
  const infoFile = path.join(os.tmpdir(), `vauth-version-${process.pid}.json`)
  const sysos = WIN_ARCHES.map((w) => path.join(APP, `rsrc_windows_${w.arch}.syso`))
  fs.mkdirSync(BUILD_WIN, { recursive: true })
  try {
    const resources = async () => {
      await ready.libs
      const copyright = `© ${new Date().getFullYear()} vAuth`
      fs.writeFileSync(infoFile, JSON.stringify({ ...EXE_INFO, copyright, version: text, file: EXE }), 'utf8')
      let ms = 0
      for (const [i, w] of WIN_ARCHES.entries()) {
        ms += await quiet(`go run vwebview/cmd/vres -png "${ICON}" -info "${infoFile}" -arch ${w.arch} -o "${sysos[i]}"`, { cwd: APP })
      }
      step('ресурсы', `иконка · версия ${text}`, ms)
    }
    await all([resources(), ...WIN_ARCHES.map((w) => stopRunning(path.join(BUILD_WIN, w.exe))), ready.front])
    const flags = await ldflags(text, '-H windowsgui')
    await all(
      WIN_ARCHES.map(async (w) => {
        const out = path.join(BUILD_WIN, w.exe)
        const ms = await goBuild(out, { GOOS: 'windows', GOARCH: w.arch }, flags)
        step(`windows ${w.arch}`, `${w.exe} · ${sizeMB(fileSize(out))}`, ms)
      }),
    )
  } finally {
    fs.rmSync(infoFile, { force: true })
    for (const s of sysos) fs.rmSync(s, { force: true })
  }
}

// ─── macOS ───

// buildMac — vAuth.app (Apple Silicon) и zip: при копировании папки с Windows бинарник теряет
// право на запуск, в zip оно сохраняется. Бандл и подпись ad-hoc — vapp.
async function buildMac(text, ready) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'vauth-mac-'))
  const zip = path.join(BUILD_MAC, 'vAuth-mac.zip')
  fs.rmSync(path.join(BUILD_MAC, 'vAuth.app'), { recursive: true, force: true })
  fs.rmSync(zip, { force: true })
  fs.mkdirSync(BUILD_MAC, { recursive: true })
  try {
    const bin = path.join(tmp, 'vauth')
    const [flags] = await all([ldflags(text), ready.libs, ready.front])
    let ms = await goBuild(bin, { GOOS: 'darwin', GOARCH: 'arm64' }, flags)
    const binSize = fileSize(bin)
    ms += await quiet(`go run vwebview/cmd/vapp -app app.json -icon "${ICON}" -bin "${bin}" -version ${text} -o "${BUILD_MAC}" -zip "${zip}"`, { cwd: APP })
    step('mac', `vAuth.app · ${sizeMB(binSize)} · zip ${sizeMB(fileSize(zip))} · ad-hoc`, ms)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
}

// ─── Linux ───

const LINUX_ARCHES = ['amd64', 'arm64']

// tarGz — tar (ustar) в gzip, свой: права на запуск (0755) должны дожить до Linux, а с Windows
// их иначе не передать.
function tarGz(files) {
  const zlib = require('zlib')
  const blocks = []
  const mtime = Math.floor(Date.now() / 1000)
  for (const f of files) {
    const h = Buffer.alloc(512)
    const put = (s, off, len) => h.write(s, off, len, 'utf8')
    const oct = (n, off, len) => put(n.toString(8).padStart(len - 1, '0') + '\0', off, len)
    put(f.name, 0, 100)
    oct(f.mode, 100, 8)
    oct(0, 108, 8)
    oct(0, 116, 8)
    oct(f.data.length, 124, 12)
    oct(mtime, 136, 12)
    h.fill(' ', 148, 156)
    put('0', 156, 1)
    put('ustar\0', 257, 6)
    put('00', 263, 2)
    let sum = 0
    for (const b of h) sum += b
    put(sum.toString(8).padStart(6, '0') + '\0 ', 148, 8)
    blocks.push(h, f.data, Buffer.alloc((512 - (f.data.length % 512)) % 512))
  }
  blocks.push(Buffer.alloc(1024))
  return zlib.gzipSync(Buffer.concat(blocks), { level: 9 })
}

async function buildLinux(text, ready) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'vauth-linux-'))
  fs.mkdirSync(BUILD_LINUX, { recursive: true })
  try {
    const [flags] = await all([ldflags(text), ready.libs, ready.front])
    await all(
      LINUX_ARCHES.map(async (arch) => {
        const bin = path.join(tmp, `vauth-${arch}`)
        let ms = await goBuild(bin, { GOOS: 'linux', GOARCH: arch }, flags)
        const name = `vAuth-linux-${arch}.tar.gz`
        const out = path.join(BUILD_LINUX, name)
        const t = Date.now()
        fs.writeFileSync(out, tarGz([{ name: 'vAuth/vauth', data: fs.readFileSync(bin), mode: 0o755 }]))
        ms += Date.now() - t
        step(`linux ${arch}`, `${name} · ${sizeMB(fileSize(out))}`, ms)
      }),
    )
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
}

// ─── Android ───

// Ключ подписи APK: RSA 3072 (PKCS#8) и самоподписанный сертификат на 30 лет — vapk без них не собирает.
function makeKeystore() {
  const crypto = require('crypto')
  const der = (tag, ...parts) => {
    const body = Buffer.concat(parts)
    let len
    if (body.length < 0x80) len = Buffer.from([body.length])
    else {
      const bytes = []
      for (let n = body.length; n > 0; n >>= 8) bytes.unshift(n & 0xff)
      len = Buffer.from([0x80 | bytes.length, ...bytes])
    }
    return Buffer.concat([Buffer.from([tag]), len, body])
  }
  const seq = (...parts) => der(0x30, ...parts)
  const time = (d) => {
    const s = d.toISOString().replace(/[-:T]/g, '').slice(0, 14) + 'Z'
    return d.getUTCFullYear() < 2050 ? der(0x17, Buffer.from(s.slice(2))) : der(0x18, Buffer.from(s))
  }
  const sha256rsa = seq(Buffer.from('06092a864886f70d01010b0500', 'hex'))
  const name = seq(
    der(0x31, seq(Buffer.from('0603550403', 'hex'), der(0x0c, Buffer.from('vAuth')))),
    der(0x31, seq(Buffer.from('060355040a', 'hex'), der(0x0c, Buffer.from('vAuth')))),
  )
  const serial = crypto.randomBytes(8)
  serial[0] &= 0x7f
  serial[0] |= 0x01
  const from = new Date(Date.now() - 3600e3)
  const to = new Date(from)
  to.setUTCFullYear(to.getUTCFullYear() + 30)

  const { privateKey, publicKey } = crypto.generateKeyPairSync('rsa', { modulusLength: 3072 })
  const tbs = seq(der(0x02, serial), sha256rsa, name, seq(time(from), time(to)), name, publicKey.export({ type: 'spki', format: 'der' }))
  const sig = crypto.sign('sha256', tbs, privateKey)
  const cert = seq(tbs, sha256rsa, der(0x03, Buffer.from([0]), sig))

  const pem = (type, buf) => `-----BEGIN ${type}-----\n${buf.toString('base64').match(/.{1,64}/g).join('\n')}\n-----END ${type}-----\n`
  fs.mkdirSync(KEYSTORE, { recursive: true })
  fs.writeFileSync(path.join(KEYSTORE, 'release.key.pem'), privateKey.export({ type: 'pkcs8', format: 'pem' }), { mode: 0o600 })
  fs.writeFileSync(path.join(KEYSTORE, 'release.cert.pem'), pem('CERTIFICATE', cert))
}

// buildAndroid — Go-программа (тег vauthandroid, linux без cgo) едет в APK как lib/<abi>/libapp.so:
// прокладка запускает её и открывает фронт с 127.0.0.1:47801. x86_64 — для эмуляторов: перевод
// ARM в них есть только для библиотек JNI, а libapp.so запускается отдельной программой.
async function buildAndroid(text, ready) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'vauth-android-'))
  fs.mkdirSync(BUILD_ANDROID, { recursive: true })
  try {
    const lib = path.join(tmp, 'libapp-arm64.so')
    const libX86 = path.join(tmp, 'libapp-x86_64.so')
    if (!fs.existsSync(path.join(KEYSTORE, 'release.key.pem'))) {
      makeKeystore()
      log(`  ! создан ключ подписи APK ${path.relative(root, KEYSTORE)} — сделайте его резервную копию`, c.yellow)
    }
    const [flags] = await all([ldflags(text), ready.libs, ready.front])
    const times = await all([
      goBuild(lib, { GOOS: 'linux', GOARCH: 'arm64' }, flags, 'vauthandroid'),
      goBuild(libX86, { GOOS: 'linux', GOARCH: 'amd64' }, flags, 'vauthandroid'),
    ])
    let ms = Math.max(...times)
    const libSize = fileSize(lib)
    const out = path.join(BUILD_ANDROID, 'vAuth.apk')
    const code = versionCode(readVersion())
    const icon = path.join(tmp, 'icon.png')
    writePNG(icon, androidIcon())
    ms += await quiet(
      `go run vwebview/cmd/vapk -app app.json -splash splash.html -icon "${icon}" -code ${code} -name ${text} ` +
        `-keystore "${KEYSTORE}" -format both -lib "arm64-v8a/libapp.so=${lib}" -lib "x86_64/libapp.so=${libX86}" -o "${out}"`,
      { cwd: APP },
    )
    step('android', `vAuth.apk · ${sizeMB(fileSize(out))} · программа ${sizeMB(libSize)} · code ${code}`, ms)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
}

// ─── iOS ───

// buildIOS — darwin/arm64 с тегом vwvios, vipa переписывает платформу на iOS и пакует .ipa.
// Подпись ad-hoc: на телефон ставят Sideloadly, AltStore или своим профилем (vipa -cert/-key).
async function buildIOS(text, ready) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'vauth-ios-'))
  fs.mkdirSync(BUILD_IOS, { recursive: true })
  try {
    const bin = path.join(tmp, 'vauth')
    const [flags] = await all([ldflags(text), ready.libs, ready.front])
    let ms = await goBuild(bin, { GOOS: 'darwin', GOARCH: 'arm64' }, flags, 'vwvios')
    const out = path.join(BUILD_IOS, 'vAuth.ipa')
    const icon = path.join(tmp, 'icon.png')
    writePNG(icon, iosIcon())
    ms += await quiet(`go run vwebview/cmd/vipa -app app.json -bin "${bin}" -icon "${icon}" -version ${text} -build ${versionCode(readVersion())} -o "${out}"`, { cwd: APP })
    step('ios', `vAuth.ipa · ${sizeMB(fileSize(out))} · ad-hoc`, ms)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
}

// ─── Запуск целей ───

const noRun = () => process.argv.includes('--no-run')

async function release(targets) {
  const prev = readVersion()
  const ver = nextVersion(prev)
  const text = formatVersion(ver)
  console.log()
  log(`  vAuth ${text} · ${targets.map((t) => t.title).join(' + ')}`, c.bold + c.mint)
  console.log()
  writeVersion(ver)
  const t0 = Date.now()
  try {
    if (!AUTO_UPDATE_LIBS) info('vwebview, dbvox: обновление выключено (AUTO_UPDATE_LIBS), берутся копии из проекта')
    const libs = AUTO_UPDATE_LIBS ? all(LIBS.map(syncLib)) : Promise.resolve()
    const front = buildFront()
    await all([libs, front, ...targets.map((t) => t.run(text, { libs, front }))])
  } catch (e) {
    writeVersion(prev)
    throw e
  } finally {
    restorePlaceholder()
  }
  console.log()
  log(`  Готово за ${((Date.now() - t0) / 1000).toFixed(1)}s`, c.green)
  for (const t of targets) info(t.done)
  console.log()
}

const TARGETS = {
  windows: { title: 'Windows', run: buildWindows, done: `build/windows/${EXE} и vAuth-arm64.exe` },
  mac: { title: 'macOS', run: buildMac, done: 'build/mac/vAuth.app и vAuth-mac.zip — проверка без подписи: unzip, xattr -cr vAuth.app, open vAuth.app' },
  linux: { title: 'Linux', run: buildLinux, done: 'build/linux/vAuth-linux-amd64.tar.gz и -arm64 — распаковать и запустить vAuth/vauth' },
  android: { title: 'Android', run: buildAndroid, done: 'build/android/vAuth.apk (и vAuth.aab для Google Play)' },
  ios: { title: 'iOS', run: buildIOS, done: 'build/ios/vAuth.ipa — поставить через Sideloadly / AltStore' },
}

function runExe() {
  if (WIN && !noRun()) spawn(path.join(BUILD_WIN, EXE), [], { cwd: BUILD_WIN, detached: true, stdio: 'ignore' }).unref()
}

// ─── Сервер ───

const SERVER_TARGETS = [
  { goos: 'linux', arch: 'amd64' },
  { goos: 'linux', arch: 'arm64' },
  { goos: 'windows', arch: 'amd64', ext: '.exe' },
  { goos: 'windows', arch: 'arm64', ext: '.exe' },
  { goos: 'darwin', arch: 'arm64' },
  { goos: 'darwin', arch: 'amd64' },
]

// server — vauth-server под все системы; версия — своя, из platforms/server/main.go.
async function server() {
  const text = formatVersion(readVersion(path.join(SERVER, 'main.go')))
  console.log()
  log(`  vauth-server ${text}`, c.bold + c.mint)
  console.log()
  const t0 = Date.now()
  fs.mkdirSync(BUILD_SERVER, { recursive: true })
  await all(
    SERVER_TARGETS.map(async (t) => {
      const name = `vauth-server-${t.goos}-${t.arch}${t.ext || ''}`
      const out = path.join(BUILD_SERVER, name)
      const ms = await quiet(`go build -trimpath -ldflags="-s -w -X main.Version=${text}" -o "${out}" .`, {
        cwd: SERVER,
        env: { GOOS: t.goos, GOARCH: t.arch, CGO_ENABLED: '0' },
      })
      step(`${t.goos} ${t.arch}`, `${name} · ${sizeMB(fileSize(out))}`, ms)
    }),
  )
  console.log()
  log(`  Готово за ${((Date.now() - t0) / 1000).toFixed(1)}s`, c.green)
  info('build/server — инструкция для проекта: platforms/sdk/api.md')
  console.log()
}

// ─── Меню ───

const actions = [
  { keys: ['1', 'windows', 'w'], label: 'Сборка Windows', hint: 'vAuth.exe → build/windows', run: async () => { await release([TARGETS.windows]); runExe() } },
  { keys: ['2', 'android', 'a'], label: 'Сборка Android', hint: 'vAuth.apk → build/android', run: () => release([TARGETS.android]) },
  { keys: ['3', 'ios', 'i'], label: 'Сборка iOS', hint: 'vAuth.ipa → build/ios', run: () => release([TARGETS.ios]) },
  { keys: ['4', 'mac', 'm'], label: 'Сборка macOS', hint: 'vAuth.app для Apple Silicon → build/mac', run: () => release([TARGETS.mac]) },
  { keys: ['5', 'linux', 'l'], label: 'Сборка Linux', hint: 'vAuth для Linux (amd64, arm64) → build/linux', run: () => release([TARGETS.linux]) },
  { keys: ['6', 'all'], label: 'Сборка всего', hint: 'все платформы программы одной версией', run: () => release(Object.values(TARGETS)) },
  { keys: ['7', 'server', 's'], label: 'Сборка Сервера', hint: 'vauth-server (linux, windows, macOS) → build/server', run: server },
]

function askChoice() {
  return new Promise((resolve) => {
    const rl = readline.createInterface({ input: process.stdin, output: process.stdout })
    console.log()
    log(`  vAuth ${formatVersion(readVersion())}`, c.bold + c.mint)
    console.log()
    const width = Math.max(...actions.map((a) => a.label.length)) + 3
    actions.forEach((a, i) => console.log(`  ${c.bold}${i + 1}.${c.reset} ${a.label.padEnd(width)}${c.dim}${a.hint}${c.reset}`))
    console.log()
    rl.question(`${c.yellow}  Выбери [1-${actions.length}]: ${c.reset}`, (ans) => {
      rl.close()
      resolve(String(ans || '').trim().toLowerCase())
    })
  })
}

const clear = () => process.stdout.isTTY && process.stdout.write('\x1b[2J\x1b[3J\x1b[H')

async function main() {
  clear()
  let choice = (process.argv[2] || '').toLowerCase()
  if (!choice) {
    choice = await askChoice()
    clear()
  }
  const action = actions.find((a) => a.keys.includes(choice))
  if (!action) {
    log(`  Неизвестный вариант: ${choice}`, c.red)
    info(`Использование: node build.js [${actions.map((a) => a.keys[1]).join('|')}]`)
    process.exit(1)
  }
  await action.run()
  process.exit(0)
}

main().catch((err) => {
  console.log()
  log(`  ✗ ${err.message || err}`, c.red)
  console.log()
  process.exit(1)
})
