//go:build ignore

// VoxAuth за 5 минут — простой режим на Go (../voxauth.go). Привязать телефон, задать вопрос,
// увидеть ответ. Данные — в памяти: перезапуск всё забывает. Только для пробы.
//
// Запуск (Go 1.24+): `go mod init voxauth` в platforms/sdk, затем из platforms/sdk/examples
//
//	go run example.go
//
// В консоли будет адрес вида http://192.168.1.10:8000 — открыть его в браузере. Телефон должен
// быть в той же сети: этот адрес уходит в QR.
//  1. «Подключить телефон» → в VoxAuth «+» → камера на QR (или вставить строку) → PIN со страницы.
//  2. «Спросить телефон» → на телефоне вопрос → кнопка → страница покажет ответ.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"voxauth"
)

const port = "8000"

type token struct {
	pinHash  string
	expires  time.Time
	attempts int
}

type pairing struct {
	Key, Device, Platform string
}

type question struct {
	rq     voxauth.Request
	status string // pending / answered
	button string
	device string
	proof  *voxauth.Proof
}

var (
	mu        sync.Mutex
	tokens    = map[string]*token{}
	pairings  = map[string]*pairing{}
	questions = map[string]*question{}
)

func main() {
	base := "http://" + lanIP() + ":" + port
	vox, err := voxauth.New(voxauth.Config{
		URL:  base + "/api/vauth",
		Name: "Пример VoxAuth",
		Pairing: func(ctx context.Context, id string) (*voxauth.Pairing, error) {
			mu.Lock()
			defer mu.Unlock()
			p := pairings[id]
			if p == nil {
				return nil, nil
			}
			return &voxauth.Pairing{ID: id, Key: p.Key, Data: p}, nil
		},
		OnPair: func(ctx context.Context, in voxauth.PairIn) (voxauth.Paired, error) {
			mu.Lock()
			defer mu.Unlock()
			t := tokens[in.Token]
			if t == nil || time.Now().After(t.expires) {
				return voxauth.Paired{}, voxauth.ErrBadToken
			}
			if !voxauth.PINOk(in.PIN, t.pinHash) {
				if t.attempts++; t.attempts >= 5 {
					delete(tokens, in.Token)
					return voxauth.Paired{}, voxauth.ErrBadToken
				}
				return voxauth.Paired{}, voxauth.BadPIN(5 - t.attempts)
			}
			delete(tokens, in.Token)
			id := voxauth.ID("pr_")
			pairings[id] = &pairing{Key: in.Key, Device: in.Device, Platform: in.Platform}
			return voxauth.Paired{ID: id}, nil
		},
		OnPoll: func(ctx context.Context, c *voxauth.Call) (voxauth.Poll, error) {
			mu.Lock()
			defer mu.Unlock()
			var out []voxauth.Request
			for _, q := range questions {
				if q.status == "pending" && !q.rq.Expired() {
					out = append(out, q.rq)
				}
			}
			return voxauth.Poll{Requests: out}, nil
		},
		OnAnswer: func(ctx context.Context, c *voxauth.Call) error {
			mu.Lock()
			defer mu.Unlock()
			q := questions[c.Request]
			switch {
			case q == nil:
				return voxauth.ErrNotFound
			case q.status != "pending":
				return voxauth.ErrDecided
			case q.rq.Expired():
				return voxauth.ErrExpired
			case !q.rq.ButtonOK(c.Button):
				return voxauth.ErrBadButton
			}
			proof := c.Proof
			q.status, q.button, q.device, q.proof = "answered", c.Button, c.Pairing.Data.(*pairing).Device, &proof
			return nil
		},
		OnUnpair: func(ctx context.Context, c *voxauth.Call) error {
			mu.Lock()
			delete(pairings, c.Pairing.ID)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	http.Handle("/api/vauth", vox)

	http.HandleFunc("POST /pair", func(w http.ResponseWriter, r *http.Request) {
		t, pin := voxauth.Token(), voxauth.PIN()
		mu.Lock()
		tokens[t] = &token{pinHash: voxauth.PINHash(pin), expires: time.Now().Add(10 * time.Minute)}
		mu.Unlock()
		reply(w, map[string]any{"string": vox.Start(t, "Проба на Go", true, false), "pin": pin})
	})

	http.HandleFunc("POST /ask", func(w http.ResponseWriter, r *http.Request) {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		rq, err := voxauth.NewRequest(voxauth.ID("rq_"), "Вход в кабинет", voxauth.RequestOptions{
			Text:   "Проверка из примера на Go. Если это вы — разрешите.",
			Fields: [][2]string{{"IP", ip}, {"Время", time.Now().Format("15:04:05")}},
			Buttons: []voxauth.Button{
				{ID: "allow", Label: "Пустить", Style: "primary"},
				{ID: "block", Label: "Заблокировать", Style: "danger"},
			},
			TTL: 2 * time.Minute,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		mu.Lock()
		questions[rq.ID] = &question{rq: rq, status: "pending"}
		n := len(pairings)
		mu.Unlock()
		reply(w, map[string]any{"id": rq.ID, "devices": n})
	})

	http.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := questions[r.URL.Query().Get("id")]
		switch {
		case q == nil:
			reply(w, map[string]any{"status": "not_found"})
		case q.status == "pending" && q.rq.Expired():
			reply(w, map[string]any{"status": "expired"})
		default:
			reply(w, map[string]any{"status": q.status, "button": q.button, "device": q.device,
				"signed": q.proof != nil && voxauth.VerifyProof(*q.proof)})
		}
	})

	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		var list []string
		for _, p := range pairings {
			list = append(list, html.EscapeString(p.Device+" ("+p.Platform+")"))
		}
		mu.Unlock()
		devices := fmt.Sprint(len(list))
		if len(list) > 0 {
			devices += " · " + strings.Join(list, " · ")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, strings.Replace(page, "{{devices}}", devices, 1))
	})

	fmt.Println("Откройте в браузере:", base)
	log.Fatal(http.ListenAndServe(":"+port, nil))
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

// lanIP — адрес компьютера в локальной сети: маршрут наружу выбирает его сам, пакет не уходит.
func lanIP() string {
	c, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

const page = `<!doctype html>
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
