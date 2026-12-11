// VoxAuth за 5 минут — простой режим на Node.js (../voxauth.js). Привязать телефон, задать вопрос,
// увидеть ответ. Данные — в памяти: перезапуск всё забывает. Только для пробы.
//
// Запуск (Node.js 18+, без зависимостей), из папки platforms/sdk/examples:
//   node example.js
//
// В консоли будет адрес вида http://192.168.1.10:8000 — открыть его в браузере. Телефон должен
// быть в той же сети: этот адрес уходит в QR.
// 1. «Подключить телефон» → в VoxAuth «+» → камера на QR (или вставить строку) → PIN со страницы.
// 2. «Спросить телефон» → на телефоне вопрос → кнопка → страница покажет ответ.

const http = require('http')
const os = require('os')
const VoxAuth = require('../voxauth')

const PORT = 8000

const tokens = new Map() // token → { pinHash, expires, attempts }
const pairings = new Map() // id → { key, device, platform }
const questions = new Map() // id → { rq, status, button, device, proof }

// адрес в локальной сети: первый внешний IPv4
function lanIP() {
  for (const list of Object.values(os.networkInterfaces())) {
    for (const a of list || []) if (a.family === 'IPv4' && !a.internal) return a.address
  }
  return '127.0.0.1'
}

const BASE = `http://${lanIP()}:${PORT}`
const vox = new VoxAuth({ url: BASE + '/api/vauth', name: 'Пример VoxAuth' })

// ====== Обработчики для программы ======

vox.pairing((id) => {
  const p = pairings.get(id)
  return p ? { id, ...p } : null
})

vox.onPair((inp) => {
  const t = tokens.get(inp.token)
  if (!t || t.expires < Date.now() / 1000) return VoxAuth.BAD_TOKEN
  if (!VoxAuth.pinOk(inp.pin, t.pinHash)) {
    if (++t.attempts >= 5) {
      tokens.delete(inp.token)
      return VoxAuth.BAD_TOKEN
    }
    return VoxAuth.badPin(5 - t.attempts)
  }
  tokens.delete(inp.token)
  const id = VoxAuth.id('pr_')
  pairings.set(id, { key: inp.key, device: inp.device, platform: inp.platform })
  return VoxAuth.paired(id)
})

vox.onPoll(() => ({
  requests: [...questions.values()].filter((q) => q.status === 'pending').map((q) => q.rq),
}))

vox.onAnswer((pairing, requestId, button, proof) => {
  const q = questions.get(requestId)
  if (!q) return VoxAuth.NOT_FOUND
  if (q.status !== 'pending') return VoxAuth.DECIDED
  if (VoxAuth.expired(q.rq)) return VoxAuth.EXPIRED
  if (!VoxAuth.buttonOk(q.rq, button)) return VoxAuth.BAD_BUTTON
  Object.assign(q, { status: 'answered', button, device: pairing.device, proof })
  return true
})

vox.onUnpair((pairing) => {
  pairings.delete(pairing.id)
})

// ====== Страница ======

function ask(ip) {
  const rq = VoxAuth.request(VoxAuth.id('rq_'), 'Вход в кабинет', {
    text: 'Проверка из примера на Node.js. Если это вы — разрешите.',
    fields: [['IP', ip], ['Время', new Date().toLocaleTimeString('ru-RU')]],
    buttons: [
      { id: 'allow', label: 'Пустить', style: 'primary' },
      { id: 'block', label: 'Заблокировать', style: 'danger' },
    ],
    ttl: 120,
  })
  questions.set(rq.id, { rq, status: 'pending' })
  return { id: rq.id, devices: pairings.size }
}

function status(qid) {
  const q = questions.get(qid)
  if (!q) return { status: 'not_found' }
  if (q.status === 'pending' && VoxAuth.expired(q.rq)) return { status: 'expired' }
  return { status: q.status, button: q.button, device: q.device, signed: VoxAuth.verifyProof(q.proof) }
}

const esc = (s) => s.replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c])

function send(res, code, body, type) {
  res.writeHead(code, { 'Content-Type': type, 'Cache-Control': 'no-store' })
  res.end(body)
}
const json = (res, v) => send(res, 200, JSON.stringify(v), 'application/json; charset=utf-8')

http
  .createServer((req, res) => {
    const u = new URL(req.url, BASE)
    if (u.pathname === '/api/vauth') return vox.http(req, res)
    if (req.method === 'GET') {
      if (u.pathname === '/status') return json(res, status(u.searchParams.get('id') || ''))
      if (u.pathname !== '/') return send(res, 404, '', 'text/plain')
      const names = [...pairings.values()].map((p) => esc(`${p.device} (${p.platform})`))
      return send(res, 200, PAGE.replace('{{devices}}', [names.length, ...names].join(' · ')), 'text/html; charset=utf-8')
    }
    if (u.pathname === '/pair') {
      const token = VoxAuth.token()
      const pin = VoxAuth.pin()
      tokens.set(token, { pinHash: VoxAuth.pinHash(pin), expires: Date.now() / 1000 + 600, attempts: 0 })
      return json(res, { string: vox.start(token, { comment: 'Проба на Node.js', pin: true }), pin })
    }
    if (u.pathname === '/ask') return json(res, ask(req.socket.remoteAddress.replace(/^::ffff:/, '')))
    send(res, 404, '', 'text/plain')
  })
  .listen(PORT, '0.0.0.0', () => console.log('Откройте в браузере:', BASE))

const PAGE = `<!doctype html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>VoxAuth — пример</title>
<script src="https://cdn.jsdelivr.net/npm/qrcodejs@1.0.0/qrcode.min.js"></script>
<style>
  body { font: 16px/1.5 system-ui, sans-serif; max-width: 560px; margin: 40px auto; padding: 0 16px; color: #222; }
  button { font: inherit; padding: 10px 18px; border-radius: 10px; border: 0; background: #2f6df6; color: #fff; cursor: pointer; }
  .card { border: 1px solid #ddd; border-radius: 14px; padding: 16px 20px; margin: 16px 0; }
  .muted { color: #777; font-size: 14px; }
  #qr { margin: 12px 0; }
  textarea { width: 100%; font: 12px monospace; }
  .pin { font: 600 28px monospace; letter-spacing: 4px; }
</style>

<h1>VoxAuth — пример</h1>

<div class="card">
  <h2>1. Привязка</h2>
  <p class="muted">Привязано устройств: {{devices}}</p>
  <button onclick="pair()">Подключить телефон</button>
  <div id="pair" hidden>
    <div id="qr"></div>
    <p>PIN: <span class="pin" id="pin"></span></p>
    <p class="muted">В VoxAuth: «+» → камера на QR или вставить строку:</p>
    <textarea id="str" rows="3" readonly onclick="this.select()"></textarea>
    <p class="muted">Привязали — обновите страницу.</p>
  </div>
</div>

<div class="card">
  <h2>2. Вопрос</h2>
  <button onclick="ask()">Спросить телефон</button>
  <p id="answer"></p>
</div>

<script>
async function pair() {
  const r = await (await fetch('/pair', { method: 'POST' })).json()
  document.getElementById('pair').hidden = false
  document.getElementById('pin').textContent = r.pin
  document.getElementById('str').value = r.string
  const box = document.getElementById('qr')
  box.innerHTML = ''
  new QRCode(box, { text: r.string, width: 260, height: 260, correctLevel: QRCode.CorrectLevel.M })
}

let timer = 0
async function ask() {
  clearInterval(timer)
  const out = document.getElementById('answer')
  const r = await (await fetch('/ask', { method: 'POST' })).json()
  if (!r.devices) return (out.textContent = 'Сначала привяжите телефон')
  out.textContent = 'Ждём ответа на телефоне…'
  timer = setInterval(async () => {
    const s = await (await fetch('/status?id=' + r.id)).json()
    if (s.status === 'pending') return
    clearInterval(timer)
    out.textContent = s.status === 'answered'
      ? 'Ответ: ' + (s.button === 'allow' ? 'пустить' : 'заблокировать') + ' (' + s.device + '), подпись ' + (s.signed ? 'верна' : 'НЕ сошлась')
      : 'Ответа нет: ' + s.status
  }, 1500)
}
</script>
`
