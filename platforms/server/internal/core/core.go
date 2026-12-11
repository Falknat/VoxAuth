// Package core — состояние сервера: проекты, привязки, выданные строки привязки, вопросы,
// сессии устройств. На диск уходят только проекты и привязки (store); остальное — в памяти, и
// после перезапуска проект просто спрашивает заново.
//
// Проектов на сервере сколько угодно, у каждого свой ключ подписи, свой ключ API и свой адрес
// протокола (/p/<id>). Ключ API видит только привязки и вопросы своего проекта.
//
// Один мьютекс на всё: операций — единицы в секунду, а общий замок исключает гонки между
// ответом устройства, истечением срока и отменой проектом.
package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"vauth/internal/config"
	"vauth/internal/store"
	"vauth/protocol"
)

// project — проект с разобранным ключом подписи.
type project struct {
	store.Project
	key *ecdsa.PrivateKey
	pub string // открытый ключ, SPKI DER base64
}

func loadProject(p store.Project) (*project, error) {
	k, err := p.Signer()
	if err != nil {
		return nil, err
	}
	pub, err := protocol.EncodePublic(&k.PublicKey)
	if err != nil {
		return nil, err
	}
	return &project{Project: p, key: k, pub: pub}, nil
}

// Core — сервер vAuth.
type Core struct {
	mu       sync.Mutex
	cfg      *config.Config
	st       *store.Store
	projects map[string]*project // по id
	byAPI    map[string]*project // по SHA-256 ключа API
	pairings map[string]*store.Pairing
	tickets  map[string]*ticket // по id выдачи
	byToken  map[string]*ticket // по SHA-256 токена
	reqs     map[string]*request // по reqKey(проект, key)
	reqByID  map[string]*request
	sessions map[string]*session
	actions  map[string]*store.Action // незабранные действия с устройств (links.go)
	actWake  map[string]chan struct{} // по проекту: закрывается при новом действии
	limits   *limiter
	hooks    chan hookMsg
}

// New открывает базу в папке данных. Проектов нет — заводится первый с именем из конфига.
func New(cfg *config.Config) (*Core, error) {
	dir := cfg.Abs(cfg.Data)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := store.Open(dir)
	if err != nil {
		return nil, err
	}
	c, err := load(cfg, st)
	if err != nil {
		st.Close()
		return nil, err
	}
	return c, nil
}

func load(cfg *config.Config, st *store.Store) (*Core, error) {
	list, err := st.Projects()
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		p, err := store.NewProject(cfg.Name)
		if err != nil {
			return nil, err
		}
		if err := st.PutProject(p); err != nil {
			return nil, err
		}
		slog.Info("создан первый проект — ключ API: vauth-server --infoproject", "name", p.Name)
		list = []store.Project{p}
	}
	pairings, err := st.Pairings()
	if err != nil {
		return nil, err
	}
	acts, err := st.Actions()
	if err != nil {
		return nil, err
	}
	c := &Core{
		cfg: cfg, st: st, projects: map[string]*project{}, byAPI: map[string]*project{}, pairings: pairings,
		tickets: map[string]*ticket{}, byToken: map[string]*ticket{},
		reqs: map[string]*request{}, reqByID: map[string]*request{},
		sessions: map[string]*session{},
		actions:  map[string]*store.Action{},
		actWake:  map[string]chan struct{}{},
		limits:   newLimiter(),
		hooks:    make(chan hookMsg, 256),
	}
	for i := range acts {
		c.actions[acts[i].ID] = &acts[i]
	}
	for _, sp := range list {
		p, err := loadProject(sp)
		if err != nil {
			return nil, errors.New("проект " + sp.ID + ": " + err.Error())
		}
		c.addProject(p)
	}
	return c, nil
}

// addProject — проект в карты. Под c.mu (или до запуска).
func (c *Core) addProject(p *project) {
	c.projects[p.ID] = p
	c.byAPI[hashToken(p.APIKey)] = p
}

// Close закрывает базу.
func (c *Core) Close() error { return c.st.Close() }

// Run — фоновые работы до отмены ctx: сроки вопросов и строк привязки, сессии, webhook.
func (c *Core) Run(ctx context.Context) {
	go c.webhooks(ctx)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c.mu.Lock()
			c.expireRequests(now)
			c.expireTickets(now)
			c.expireSessions(now)
			c.expireActions(now)
			c.mu.Unlock()
			c.limits.gc(now)
		}
	}
}

// ProjectByKey — id проекта по ключу API; неверный ключ — "".
func (c *Core) ProjectByKey(key string) string {
	if key == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if p := c.byAPI[hashToken(key)]; p != nil {
		return p.ID
	}
	return ""
}

// urls — адрес проекта для программ; пусто — в public нет IP.
func (c *Core) urls(p *project) []string {
	u := c.cfg.URL()
	if u == "" {
		return nil
	}
	return []string{u + "/p/" + p.ID}
}

// ProjectInfo — проект, как его видит его код.
type ProjectInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url,omitempty"` // адрес протокола для программ
	Key     string `json:"key"`           // открытый ключ подписи
	Webhook string `json:"webhook"`
	Devices int    `json:"devices"`
	Created int64  `json:"created"`
	APIKey  string `json:"api_key,omitempty"` // только при создании
}

// info — под c.mu.
func (c *Core) info(p *project) ProjectInfo {
	in := ProjectInfo{ID: p.ID, Name: p.Name, Key: p.pub, Webhook: p.Webhook, Created: p.Created}
	if u := c.urls(p); len(u) > 0 {
		in.URL = u[0]
	}
	for _, d := range c.pairings {
		if d.Project == p.ID {
			in.Devices++
		}
	}
	return in
}

// Project — сведения о проекте; нет такого — nil.
func (c *Core) Project(id string) *ProjectInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.projects[id]
	if p == nil {
		return nil
	}
	in := c.info(p)
	return &in
}

// ProjectOptions — имя и webhook проекта; nil — не менять.
type ProjectOptions struct {
	Name    *string `json:"name"`
	Webhook *string `json:"webhook"`
}

func (o ProjectOptions) validate() error {
	if o.Name != nil && (*o.Name == "" || utf8.RuneCountInString(*o.Name) > 64) {
		return errors.New("name пуст или длиннее 64")
	}
	if o.Webhook != nil && *o.Webhook != "" {
		u, err := url.Parse(*o.Webhook)
		if err != nil || len(*o.Webhook) > 2000 || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("webhook — адрес http(s):// до 2000 символов")
		}
	}
	return nil
}

// CreateProject заводит проект; ключ API — в ответе (его же покажет --infoproject).
func (c *Core) CreateProject(o ProjectOptions) (*ProjectInfo, error) {
	if o.Name == nil {
		return nil, errors.New("name пуст")
	}
	if err := o.validate(); err != nil {
		return nil, err
	}
	sp, err := store.NewProject(*o.Name)
	if err != nil {
		return nil, err
	}
	if o.Webhook != nil {
		sp.Webhook = *o.Webhook
	}
	p, err := loadProject(sp)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.PutProject(sp); err != nil {
		return nil, err
	}
	c.addProject(p)
	slog.Info("новый проект", "id", p.ID, "name", p.Name)
	in := c.info(p)
	in.APIKey = p.APIKey
	return &in, nil
}

// UpdateProject меняет имя и webhook. Новое имя подключённые устройства получают сразу (info),
// остальные — при подключении.
func (c *Core) UpdateProject(id string, o ProjectOptions) (*ProjectInfo, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.projects[id]
	if p == nil {
		return nil, errors.New("проекта нет")
	}
	next := p.Project
	if o.Name != nil {
		next.Name = *o.Name
	}
	if o.Webhook != nil {
		next.Webhook = *o.Webhook
	}
	if err := c.st.PutProject(next); err != nil {
		return nil, err
	}
	renamed := p.Name != next.Name
	p.Project = next
	if renamed {
		c.sendInfo(func(pp *store.Pairing) bool { return pp.Project == id })
	}
	in := c.info(p)
	return &in, nil
}

// DeleteProject удаляет проект и все его привязки: подключённые устройства получают unpaired.
func (c *Core) DeleteProject(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.projects[id]
	if p == nil {
		return errors.New("проекта нет")
	}
	var ids []string
	for pid, d := range c.pairings {
		if d.Project == id {
			ids = append(ids, pid)
		}
	}
	var acts []string
	for aid, a := range c.actions {
		if a.Project == id {
			acts = append(acts, aid)
		}
	}
	if err := c.st.DeleteProject(id, ids, acts); err != nil {
		return err
	}
	for _, pid := range ids {
		delete(c.pairings, pid)
	}
	for _, aid := range acts {
		delete(c.actions, aid)
	}
	c.wakeActions(id)
	for sid, s := range c.sessions {
		if s.project == p {
			s.sendClose(protocol.Event{Type: protocol.EventUnpaired})
			delete(c.sessions, sid)
		}
	}
	for k, r := range c.reqs {
		if r.project == id {
			if r.status == StatusPending {
				r.finish(StatusCancelled)
			}
			delete(c.reqs, k)
			delete(c.reqByID, r.ID)
		}
	}
	for tid, t := range c.tickets {
		if t.project == id {
			delete(c.byToken, t.tokenHash)
			delete(c.tickets, tid)
		}
	}
	delete(c.projects, id)
	delete(c.byAPI, hashToken(p.APIKey))
	slog.Info("проект удалён", "id", id, "name", p.Name, "привязок", len(ids))
	return nil
}

// Device — привязка, как её видит проект.
type Device struct {
	ID        string `json:"id"`
	Subject   string `json:"subject"`
	Comment   string `json:"comment,omitempty"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Biometric bool   `json:"biometric"`
	Paired    int64  `json:"paired"`
	Online    bool   `json:"online"`
	// Connections — открытые сейчас подключения: привязку могли перенести на несколько устройств
	Connections []Connection `json:"connections"`
	// Links — список привязок, заданный проектом (PUT /api/links)
	Links *protocol.Links `json:"links,omitempty"`
}

// Connection — устройство на связи под привязкой (в памяти, пока открыт SSE).
type Connection struct {
	Name     string `json:"name,omitempty"`
	Platform string `json:"platform,omitempty"`
	IP       string `json:"ip"`
	Since    int64  `json:"since"`
}

// device — привязка для проекта. Под c.mu.
func (c *Core) device(p *store.Pairing) Device {
	d := Device{ID: p.ID, Subject: p.Subject, Comment: p.Comment, Name: p.Name, Platform: p.Platform,
		Biometric: p.Biometric, Paired: p.Created, Connections: []Connection{}, Links: p.Links}
	for _, s := range c.sessions {
		if s.pairing == p.ID && s.stream != nil {
			d.Connections = append(d.Connections, Connection{Name: s.name, Platform: s.platform, IP: s.ip, Since: s.since.Unix()})
		}
	}
	sort.Slice(d.Connections, func(i, j int) bool { return d.Connections[i].Since < d.Connections[j].Since })
	d.Online = len(d.Connections) > 0
	return d
}

// Devices — устройства проекта; subject не пуст — только этого субъекта.
func (c *Core) Devices(projectID, subject string) []Device {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []Device{}
	for _, p := range c.pairings {
		if p.Project == projectID && (subject == "" || p.Subject == subject) {
			out = append(out, c.device(p))
		}
	}
	sortDevices(out)
	return out
}

// SetComment меняет комментарий привязки проекта; подключённые устройства получают его сразу
// (info). Нет такой у этого проекта — nil без ошибки.
func (c *Core) SetComment(projectID, id, comment string) (*Device, error) {
	if len(comment) > 200 {
		return nil, errors.New("comment — до 200")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pairings[id]
	if !ok || p.Project != projectID {
		return nil, nil
	}
	if p.Comment != comment {
		next := *p
		next.Comment = comment
		if err := c.st.PutPairing(&next); err != nil {
			return nil, err
		}
		p.Comment = comment
		c.sendInfo(func(pp *store.Pairing) bool { return pp.ID == id })
	}
	d := c.device(p)
	return &d, nil
}

// Unpair удаляет привязку проекта; подключённое устройство получает unpaired и удаляет её у
// себя. Нет такой у этого проекта — false.
func (c *Core) Unpair(projectID, id string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.pairings[id]
	if !ok || p.Project != projectID {
		return false, nil
	}
	if err := c.st.DeletePairing(id); err != nil {
		return false, err
	}
	delete(c.pairings, id)
	for sid, s := range c.sessions {
		if s.pairing == id {
			s.sendClose(protocol.Event{Type: protocol.EventUnpaired})
			delete(c.sessions, sid)
		}
	}
	c.hook(c.projects[projectID], map[string]any{"event": "unpaired", "by": "project", "device": c.device(p)})
	return true, nil
}

// hookMsg — событие webhook проекта.
type hookMsg struct {
	url, key string
	body     []byte
}

// hook ставит событие в очередь webhook проекта. Под c.mu.
func (c *Core) hook(p *project, v any) {
	if p == nil || p.Webhook == "" {
		return
	}
	b, _ := json.Marshal(v)
	select {
	case c.hooks <- hookMsg{url: p.Webhook, key: p.APIKey, body: b}:
	default:
		slog.Warn("webhook: очередь переполнена, событие потеряно", "project", p.ID)
	}
}

// webhooks — доставка по одному, три попытки. Подпись — HMAC-SHA256 тела ключом API проекта, hex.
func (c *Core) webhooks(ctx context.Context) {
	client := &http.Client{Timeout: 10 * time.Second}
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-c.hooks:
			h := hmac.New(sha256.New, []byte(m.key))
			h.Write(m.body)
			sig := hex.EncodeToString(h.Sum(nil))
			for try, wait := 0, time.Second; try < 3; try, wait = try+1, wait*5 {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url, bytes.NewReader(m.body))
				if err != nil {
					slog.Warn("webhook: неверный адрес", "url", m.url, "err", err)
					break
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Vauth-Signature", sig)
				resp, err := client.Do(req)
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode < 300 {
						break
					}
				}
				if try == 2 {
					slog.Warn("webhook не доставлен", "url", m.url, "err", err)
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}
	}
}

// randID — префикс + 16 случайных байт base64url.
func randID(prefix string) string {
	b := make([]byte, 16)
	rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}
