"""VoxAuth за 5 минут — простой режим на Python (../voxauth.py). Привязать телефон, задать вопрос,
увидеть ответ. Данные — в памяти: перезапуск всё забывает. Только для пробы.

Запуск (Python 3.9+), из папки platforms/sdk/examples:
    pip install cryptography
    python example.py

В консоли будет адрес вида http://192.168.1.10:8000 — открыть его в браузере. Телефон должен
быть в той же сети: этот адрес уходит в QR.
1. «Подключить телефон» → в VoxAuth «+» → камера на QR (или вставить строку) → PIN со страницы.
2. «Спросить телефон» → на телефоне вопрос → кнопка → страница покажет ответ.
"""

import html
import json
import os
import socket
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from voxauth import VoxAuth  # noqa: E402

PORT = 8000

lock = threading.Lock()
tokens = {}     # token → {pin_hash, expires, attempts}
pairings = {}   # id → {key, device, platform}
questions = {}  # id → {rq, status, button, device, proof}


def lan_ip():
    # адрес в локальной сети: маршрут наружу выбирает его сам, пакет не уходит
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        s.connect(("8.8.8.8", 80))
        return s.getsockname()[0]
    except OSError:
        return "127.0.0.1"
    finally:
        s.close()


BASE = f"http://{lan_ip()}:{PORT}"
vox = VoxAuth(url=BASE + "/api/vauth", name="Пример VoxAuth")


# ====== Обработчики для программы ======

@vox.pairing
def find(pairing_id):
    with lock:
        p = pairings.get(pairing_id)
        return {"id": pairing_id, **p} if p else None


@vox.on_pair
def pair(inp):
    with lock:
        t = tokens.get(inp["token"])
        if not t or t["expires"] < time.time():
            return VoxAuth.BAD_TOKEN
        if not VoxAuth.pin_ok(inp["pin"], t["pin_hash"]):
            t["attempts"] += 1
            if t["attempts"] >= 5:
                del tokens[inp["token"]]
                return VoxAuth.BAD_TOKEN
            return VoxAuth.bad_pin(5 - t["attempts"])
        del tokens[inp["token"]]
        pid = VoxAuth.id("pr_")
        pairings[pid] = {"key": inp["key"], "device": inp["device"], "platform": inp["platform"]}
        return VoxAuth.paired(pid)


@vox.on_poll
def poll(pairing, inp):
    with lock:
        return {"requests": [q["rq"] for q in questions.values() if q["status"] == "pending"]}


@vox.on_answer
def answer(pairing, request_id, button, proof, inp):
    with lock:
        q = questions.get(request_id)
        if not q:
            return VoxAuth.NOT_FOUND
        if q["status"] != "pending":
            return VoxAuth.DECIDED
        if VoxAuth.expired(q["rq"]):
            return VoxAuth.EXPIRED
        if not VoxAuth.button_ok(q["rq"], button):
            return VoxAuth.BAD_BUTTON
        q.update(status="answered", button=button, device=pairing["device"], proof=proof)
        return True


@vox.on_unpair
def unpair(pairing, inp):
    with lock:
        pairings.pop(pairing["id"], None)


# ====== Страница ======

def ask(ip: str) -> dict:
    rq = VoxAuth.request(
        VoxAuth.id("rq_"), "Вход в кабинет",
        text="Проверка из примера на Python. Если это вы — разрешите.",
        fields=[["IP", ip], ["Время", time.strftime("%H:%M:%S")]],
        buttons=[{"id": "allow", "label": "Пустить", "style": "primary"},
                 {"id": "block", "label": "Заблокировать", "style": "danger"}],
        ttl=120,
    )
    with lock:
        questions[rq["id"]] = {"rq": rq, "status": "pending"}
        return {"id": rq["id"], "devices": len(pairings)}


def status(qid: str) -> dict:
    with lock:
        q = questions.get(qid)
        if not q:
            return {"status": "not_found"}
        if q["status"] == "pending" and VoxAuth.expired(q["rq"]):
            return {"status": "expired"}
        return {"status": q["status"], "button": q.get("button"), "device": q.get("device"),
                "signed": VoxAuth.verify_proof(q.get("proof"))}


class Handler(BaseHTTPRequestHandler):
    def send(self, code: int, body: bytes, kind: str):
        self.send_response(code)
        self.send_header("Content-Type", kind)
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def json(self, v: dict):
        self.send(200, json.dumps(v, ensure_ascii=False).encode(), "application/json; charset=utf-8")

    def do_POST(self):
        path = urlparse(self.path).path
        size = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(min(size, VoxAuth.MAX_BODY + 1))
        if path == "/api/vauth":
            code, out = vox.respond(body, self.headers.get("X-VAuth-Signature", ""))
            return self.send(code, out, "application/json; charset=utf-8")
        if path == "/pair":
            token, pin = VoxAuth.token(), VoxAuth.pin()
            with lock:
                tokens[token] = {"pin_hash": VoxAuth.pin_hash(pin), "expires": time.time() + 600, "attempts": 0}
            return self.json({"string": vox.start(token, "Проба на Python", pin=True), "pin": pin})
        if path == "/ask":
            return self.json(ask(self.client_address[0]))
        self.send(404, b"", "text/plain")

    def do_GET(self):
        u = urlparse(self.path)
        if u.path == "/status":
            return self.json(status(parse_qs(u.query).get("id", [""])[0]))
        if u.path != "/":
            return self.send(404, b"", "text/plain")
        with lock:
            names = [html.escape(f'{p["device"]} ({p["platform"]})') for p in pairings.values()]
        devices = " · ".join([str(len(names))] + names)
        self.send(200, PAGE.replace("{{devices}}", devices).encode(), "text/html; charset=utf-8")

    def log_message(self, *args):
        pass


PAGE = """<!doctype html>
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
"""

if __name__ == "__main__":
    print("Откройте в браузере:", BASE)
    ThreadingHTTPServer(("0.0.0.0", PORT), Handler).serve_forever()
