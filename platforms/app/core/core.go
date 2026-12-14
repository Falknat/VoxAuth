// Package core — программа vAuth на устройстве, общая для Android, iOS и компьютера: привязки,
// связь с серверами проектов, вопросы, ответы и HTTP API для своего фронта. Что зависит
// от системы (ключи, уведомления, окно), приходит в Options.
package core

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"io/fs"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vauth/protocol"
)

// Notifier — системные уведомления о вопросах.
type Notifier interface {
	// Request — новый вопрос project.
	Request(p Pairing, r protocol.Request)
	// Cancel — вопрос снят (ответили, истёк, ответило другое устройство).
	Cancel(requestID string)
}

// Options — то, что даёт платформа.
type Options struct {
	DataDir  string
	Platform string // android, windows, macos, linux, ios
	Version  string
	// DeviceName — имя устройства по умолчанию: его видит проект в списке устройств.
	DeviceName string
	// Protect, Unprotect — защита ключа базы системой; nil — без неё.
	Protect, Unprotect func([]byte) ([]byte, error)
	Keys               Keys

	// Notify — новый вопрос, пока программа спрятана (Visible); nil — без уведомлений.
	Notify Notifier
	// Visible — окно программы на экране; nil — всегда (телефон: без окна на экране
	// программа не опрашивает сайты).
	Visible func() bool
	// Alert — сигнал нового вопроса средствами системы (iOS: звук и вибрация без касания);
	// nil — сигнал даёт страница.
	Alert func()
	// Emit — событие странице (окно vwebview); страницы без моста слушают /api/events.
	Emit func(event Event)
	// Show — показать окно (щелчок по уведомлению в Windows приходит в страницу, а окно
	// прячется в трей).
	Show func()
	// Web — собранный фронт.
	Web fs.FS
	// HTTP — клиент к серверам проектов; nil — свой.
	HTTP *http.Client
	// PollHTTP — клиент к сайтам простого режима (сертификат проверяется); nil — свой.
	PollHTTP *http.Client
}

// Event — событие странице. Type: changed (перечитать состояние), notify (показать уведомление
// средствами страницы), open (открыть вопрос; Alert — новый, сигнал за страницей).
type Event struct {
	Type    string `json:"type"`
	Pairing string `json:"pairing,omitempty"`
	Request string `json:"request,omitempty"`
	Alert   bool   `json:"alert,omitempty"`
	Title   string `json:"title,omitempty"`
	Text    string `json:"text,omitempty"`
}

// Core — запущенная программа.
type Core struct {
	opt Options
	st  *store
	hc  *http.Client
	pc  *http.Client
	// pinned — клиенты к сайтам с самоподписанным сертификатом: отпечаток → *http.Client.
	pinned sync.Map

	// active — окно на экране (SetActive): только тогда опрашиваются сайты простого режима.
	active atomic.Bool

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	links   map[string]*link
	folders map[string]Folder
	drafts  map[string]*draft
	subs   map[chan Event]struct{}
}

// Open поднимает программу: база, связь со всеми привязками.
func Open(o Options) (*Core, error) {
	if o.Keys == nil {
		o.Keys = SoftKeys{}
	}
	st, err := openStore(o.DataDir, o.Protect, o.Unprotect)
	if err != nil {
		return nil, err
	}
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			// у сервера обычно самоподписанный сертификат: TLS здесь только шифрует, подлинность
			// сервера проверяет протокол по ключу проекта из привязки
			TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		}}
	}
	pc := o.PollHTTP
	if pc == nil {
		pc = newPollClient()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Core{
		opt: o, st: st, hc: hc, pc: pc, ctx: ctx, cancel: cancel,
		links: map[string]*link{}, folders: map[string]Folder{}, drafts: map[string]*draft{},
		subs: map[chan Event]struct{}{},
	}
	c.active.Store(true)
	list, err := st.allPairings()
	if err != nil {
		st.close()
		return nil, err
	}
	folders, err := st.folders.List()
	if err != nil {
		st.close()
		return nil, err
	}
	for _, f := range folders {
		c.folders[f.ID] = f
	}
	for _, p := range list {
		c.startLink(p, nil)
	}
	go c.housekeeping()
	return c, nil
}

// Close рвёт связь и закрывает базу.
func (c *Core) Close() error {
	c.cancel()
	c.mu.Lock()
	links := c.links
	c.links = map[string]*link{}
	c.mu.Unlock()
	for _, l := range links {
		l.stop()
	}
	return c.st.close()
}

// housekeeping — истёкшие вопросы и брошенные черновики привязки.
func (c *Core) housekeeping() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case now := <-t.C:
			c.mu.Lock()
			for id, d := range c.drafts {
				if now.Sub(d.created) > draftTTL {
					delete(c.drafts, id)
				}
			}
			links := c.linkList()
			c.mu.Unlock()
			for _, l := range links {
				l.expire(now)
			}
		}
	}
}

func (c *Core) linkList() []*link {
	out := make([]*link, 0, len(c.links))
	for _, l := range c.links {
		out = append(out, l)
	}
	return out
}

// emit — событие странице: в окно и всем подписчикам /api/events.
func (c *Core) emit(e Event) {
	if c.opt.Emit != nil {
		c.opt.Emit(e)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for ch := range c.subs {
		select {
		case ch <- e:
		default: // медленный подписчик пропустит событие, но changed придёт следующим
		}
	}
}

func (c *Core) changed() { c.emit(Event{Type: "changed"}) }

// newRequest — новый вопрос, одинаково на всех платформах: программа на экране — страница
// открывает вопрос, где бы человек ни был, и звучит сигнал (системный Alert, а нет его —
// страницы); спрятана (трей, свёрнута) — уведомление платформы (Notify).
func (c *Core) newRequest(p Pairing, r protocol.Request) {
	if c.opt.Visible == nil || c.opt.Visible() {
		if c.opt.Alert != nil {
			go c.opt.Alert()
		}
		c.emit(Event{Type: "open", Request: r.ID, Alert: c.opt.Alert == nil})
		return
	}
	if c.opt.Notify != nil {
		c.opt.Notify.Request(p, r)
	}
}

func (c *Core) subscribe() (chan Event, func()) {
	ch := make(chan Event, 32)
	c.mu.Lock()
	c.subs[ch] = struct{}{}
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		delete(c.subs, ch)
		c.mu.Unlock()
	}
}

// deviceName — имя устройства для проекта: model — от страницы (Android знает модель только
// там), иначе Options.DeviceName, иначе имя компьютера.
func (c *Core) deviceName(model string) string {
	name := strings.TrimSpace(model)
	if name == "" {
		name = c.opt.DeviceName
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	return name
}

// PairingView — привязка для страницы: без ключей.
type PairingView struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Label     string             `json:"label,omitempty"`
	Icon      string             `json:"icon,omitempty"`
	Comment   string             `json:"comment,omitempty"`
	URLs      []string           `json:"urls"`
	Biometric bool               `json:"biometric,omitempty"`
	Alias     string             `json:"alias"` // имя ключа в Keystore: страница Android удаляет его при отвязке
	Created   int64              `json:"created"`
	State     string             `json:"state"`
	Error     string             `json:"error,omitempty"`
	Requests  []protocol.Request `json:"requests"`
	Links     *protocol.Links    `json:"links,omitempty"` // список привязок от проекта
	Demo      bool               `json:"demo,omitempty"`  // тестовый проект: вопрос — по кнопке (DemoAsk)
	Folder    string             `json:"folder,omitempty"`
	Order     int                `json:"order,omitempty"`
}

// State — всё, что рисует страница.
type State struct {
	Version  string        `json:"version"`
	Platform string        `json:"platform"`
	External bool          `json:"external"`
	Biometry string        `json:"biometry"`
	Pairings []PairingView `json:"pairings"`
	Folders  []Folder      `json:"folders"`
}

func (c *Core) State() State {
	s := State{
		Version: c.opt.Version, Platform: c.opt.Platform, External: c.opt.Keys.External(),
		Biometry: c.opt.Keys.Biometry(), Pairings: []PairingView{},
	}
	c.mu.Lock()
	links := c.linkList()
	s.Folders = c.folderList()
	c.mu.Unlock()
	for _, l := range links {
		s.Pairings = append(s.Pairings, l.view())
	}
	sort.Slice(s.Pairings, func(i, j int) bool { return s.Pairings[i].Created < s.Pairings[j].Created })
	return s
}

// Pending — открытый вопрос и его привязка.
type Pending struct {
	Pairing Pairing
	Request protocol.Request
}

// Pending — все открытые вопросы (Android: показать уведомления заново после перезапуска
// фонового сокета).
func (c *Core) Pending() []Pending {
	c.mu.Lock()
	links := c.linkList()
	c.mu.Unlock()
	var out []Pending
	for _, l := range links {
		p, reqs := l.snapshot()
		for _, r := range reqs {
			out = append(out, Pending{p, r})
		}
	}
	return out
}

// Probe — проверка связи после сна: соединения, которые давно молчат, переоткрываются, и Probe
// ждёт их (не дольше timeout). Android зовёт его по кадру проверки фонового сокета, пока
// система держит процессор.
func (c *Core) Probe(timeout time.Duration) {
	c.mu.Lock()
	links := c.linkList()
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, l := range links {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.probe(ctx)
		}()
	}
	wg.Wait()
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Title — имя привязки для человека: своё, если дал, иначе от проекта.
func (p Pairing) Title() string {
	if p.Label != "" {
		return p.Label
	}
	return p.Name
}

// RequestText — строка уведомления: первые два поля вопроса.
func RequestText(r protocol.Request) string {
	s := ""
	for i, f := range r.Fields {
		if i == 2 {
			break
		}
		if s != "" {
			s += " · "
		}
		s += f[0] + ": " + f[1]
	}
	return s
}
