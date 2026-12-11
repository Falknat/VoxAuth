package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"vauth/internal/store"
	"vauth/protocol"
)

const (
	maxPending = 20               // висящих вопросов на субъект — защита от флуда
	reqKeep    = 10 * time.Minute // сколько после срока помнить итог вопроса — для GET /api/ask/{key}
	maxWait    = 5 * time.Minute
)

// Статусы вопроса.
const (
	StatusPending   = "pending"
	StatusAnswered  = "answered"
	StatusExpired   = "expired"
	StatusCancelled = "cancelled"
	StatusNoDevices = "no_devices"
)

// ErrTooMany — у субъекта уже maxPending висящих вопросов.
var ErrTooMany = errors.New("слишком много висящих вопросов у субъекта (максимум 20)")

// AskOptions — вопрос от проекта.
type AskOptions struct {
	Subject string            `json:"subject"`
	Key     string            `json:"key"` // склейка одинаковых вопросов; пусто — свой у каждого
	Title   string            `json:"title"`
	Text    string            `json:"text"` // комментарий под заголовком
	Fields  [][2]string       `json:"fields"`
	Buttons []protocol.Button `json:"buttons"`
	Meta    json.RawMessage   `json:"meta"` // на устройство не уходит, возвращается в ответе
	TTL     int               `json:"ttl"`  // секунды; 0 — 300, максимум сутки
	Wait    int               `json:"wait"` // секунды ожидания ответа; 0 — вернуть сразу, максимум 300
	// Extra — свои поля вопроса: сервер их не знает, на устройство они уходят рядом с остальными
	Extra protocol.Extra `json:"extra"`
}

// Proof — подписанный ответ устройства: проверяется открытым ключом устройства без сервера.
type Proof struct {
	DevicePub string `json:"device_pub"`
	Message   string `json:"message"` // protocol.AnswerMessage
	Sig       string `json:"sig"`
}

// AskResult — состояние вопроса.
type AskResult struct {
	Status    string          `json:"status"`
	Key       string          `json:"key,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	Button    string          `json:"button,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	Device    *Device         `json:"device,omitempty"`
	Proof     *Proof          `json:"proof,omitempty"`
	Answered  int64           `json:"answered,omitempty"`
	Expires   int64           `json:"expires,omitempty"`
}

type request struct {
	protocol.Request
	project string
	key     string
	subject string
	meta    json.RawMessage
	expires time.Time
	status  string
	button  string
	device  *Device
	proof   *Proof
	at      int64
	done    chan struct{} // закрыт — итог известен (ответ, срок, отмена)
}

func (r *request) result() *AskResult {
	return &AskResult{Status: r.status, Key: r.key, RequestID: r.ID, Button: r.button, Meta: r.meta,
		Device: r.device, Proof: r.proof, Answered: r.at, Expires: r.Expires}
}

// forDevice — вопрос для конкретного устройства: биометрия — по его привязке.
func (r *request) forDevice(p *store.Pairing) *protocol.Request {
	cp := r.Request
	cp.Biometric = p.Biometric
	return &cp
}

func (r *request) finish(status string) {
	r.status = status
	close(r.done)
}

// reqKey — ключ вопроса в c.reqs: одинаковые key разных проектов не пересекаются.
func reqKey(project, key string) string { return project + "\x00" + key }

// mine — привязка того же проекта и субъекта, что вопрос.
func (r *request) mine(p *store.Pairing) bool {
	return p != nil && p.Project == r.project && p.Subject == r.subject
}

func validate(o *AskOptions) error {
	switch {
	case o.Subject == "" || len(o.Subject) > 256:
		return errors.New("subject пуст или длиннее 256")
	case len(o.Key) > 256 || strings.ContainsAny(o.Key, "/?#"):
		return errors.New("key длиннее 256 или содержит / ? #")
	case o.Title == "" || len(o.Title) > 200:
		return errors.New("title пуст или длиннее 200")
	case len(o.Text) > 2000:
		return errors.New("text длиннее 2000")
	case len(o.Fields) > 20:
		return errors.New("fields больше 20")
	case o.Extra.Size() > protocol.MaxExtra:
		return errors.New("свои поля вопроса — до 4 КБ")
	case len(o.Buttons) < 1 || len(o.Buttons) > 3:
		return errors.New("кнопок должно быть от 1 до 3")
	case len(o.Meta) > 16<<10:
		return errors.New("meta больше 16 КБ")
	}
	for _, f := range o.Fields {
		if len(f[0]) > 100 || len(f[1]) > 500 {
			return errors.New("поле: название длиннее 100 или значение длиннее 500")
		}
	}
	seen := map[string]bool{}
	for i, b := range o.Buttons {
		if b.ID == "" || len(b.ID) > 64 || b.Label == "" || len(b.Label) > 64 || seen[b.ID] {
			return errors.New("кнопка: id и label обязательны (до 64), id не повторяются")
		}
		seen[b.ID] = true
		switch b.Style {
		case "":
			o.Buttons[i].Style = protocol.StyleNormal
		case protocol.StylePrimary, protocol.StyleDanger, protocol.StyleNormal:
		default:
			return errors.New("кнопка: style — primary, danger или normal")
		}
	}
	if len(o.Meta) > 0 && !json.Valid(o.Meta) {
		return errors.New("meta — не JSON")
	}
	return nil
}

// Ask задаёт вопрос всем устройствам субъекта проекта и ждёт итога до Wait секунд (или отмены
// ctx). Повтор с тем же Key, пока прежний вопрос не истёк, — тот же вопрос: ждёт его итога или
// сразу возвращает полученный ответ.
func (c *Core) Ask(ctx context.Context, projectID string, o AskOptions) (*AskResult, error) {
	if err := validate(&o); err != nil {
		return nil, err
	}
	ttl := time.Duration(o.TTL) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	ttl = min(ttl, 24*time.Hour)
	wait := min(time.Duration(max(o.Wait, 0))*time.Second, maxWait)

	c.mu.Lock()
	now := time.Now()
	r := c.reqs[reqKey(projectID, o.Key)]
	if o.Key == "" || r == nil || r.subject != o.Subject || !now.Before(r.expires) || r.status == StatusCancelled {
		has := false
		for _, p := range c.pairings {
			if p.Project == projectID && p.Subject == o.Subject {
				has = true
				break
			}
		}
		if !has {
			c.mu.Unlock()
			return &AskResult{Status: StatusNoDevices, Key: o.Key}, nil
		}
		if len(c.pendingFor(projectID, o.Subject, now)) >= maxPending {
			c.mu.Unlock()
			return nil, ErrTooMany
		}
		r = c.newRequest(projectID, o, now, ttl)
	}
	done := r.done
	c.mu.Unlock()

	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
		case <-ctx.Done():
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return r.result(), nil
}

// newRequest заводит вопрос и рассылает его подключённым устройствам субъекта. Под c.mu.
func (c *Core) newRequest(projectID string, o AskOptions, now time.Time, ttl time.Duration) *request {
	id := randID("r_")
	if o.Key == "" {
		o.Key = id
	}
	if old := c.reqs[reqKey(projectID, o.Key)]; old != nil {
		delete(c.reqByID, old.ID)
		if old.status == StatusPending {
			old.finish(StatusCancelled)
			c.broadcastCancel(old, nil)
		}
	}
	exp := now.Add(ttl)
	r := &request{
		Request: protocol.Request{ID: id, Title: o.Title, Text: o.Text, Fields: o.Fields, Buttons: o.Buttons,
			Created: now.Unix(), Expires: exp.Unix(), Extra: o.Extra},
		project: projectID, key: o.Key, subject: o.Subject, meta: o.Meta, expires: exp, status: StatusPending,
		done: make(chan struct{}),
	}
	c.reqs[reqKey(projectID, r.key)] = r
	c.reqByID[r.ID] = r
	for _, s := range c.sessions {
		if p := c.pairings[s.pairing]; r.mine(p) {
			s.send(protocol.Event{Type: protocol.EventRequest, Request: r.forDevice(p)})
		}
	}
	return r
}

// AskStatus — состояние вопроса проекта по ключу без ожидания; нет такого — nil.
func (c *Core) AskStatus(projectID, key string) *AskResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.reqs[reqKey(projectID, key)]; r != nil {
		return r.result()
	}
	return nil
}

// Cancel снимает висящий вопрос проекта: устройства получают cancel. Нет такого — false; уже
// решённый остаётся как был (true).
func (c *Core) Cancel(projectID, key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.reqs[reqKey(projectID, key)]
	if r == nil {
		return false
	}
	if r.status == StatusPending {
		r.finish(StatusCancelled)
		c.broadcastCancel(r, nil)
	}
	return true
}

// pendingFor — висящие вопросы субъекта проекта. Под c.mu.
func (c *Core) pendingFor(projectID, subject string, now time.Time) []*request {
	var out []*request
	for _, r := range c.reqs {
		if r.project == projectID && r.subject == subject && r.status == StatusPending && now.Before(r.expires) {
			out = append(out, r)
		}
	}
	return out
}

// broadcastCancel — cancel всем подключённым устройствам субъекта, кроме except. Под c.mu.
func (c *Core) broadcastCancel(r *request, except *session) {
	for _, s := range c.sessions {
		if s == except {
			continue
		}
		if r.mine(c.pairings[s.pairing]) {
			s.send(protocol.Event{Type: protocol.EventCancel, ID: r.ID})
		}
	}
}

// expireRequests — висящие с вышедшим сроком истекают, давние забываются. Под c.mu.
func (c *Core) expireRequests(now time.Time) {
	for key, r := range c.reqs {
		if r.status == StatusPending && !now.Before(r.expires) {
			r.finish(StatusExpired)
			c.broadcastCancel(r, nil)
		}
		if now.After(r.expires.Add(reqKeep)) {
			delete(c.reqs, key)
			delete(c.reqByID, r.ID)
		}
	}
}

// answer — ответ устройства в канале сессии s.
func (c *Core) answer(s *session, a protocol.AnswerRequest) protocol.Result {
	fail := func(code string) protocol.Result { return protocol.Result{Error: code} }
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pairings[s.pairing]
	if p == nil {
		return fail(protocol.ErrUnpaired)
	}
	r := c.reqByID[a.RequestID]
	if r == nil || !r.mine(p) {
		return fail(protocol.ErrNotFound)
	}
	switch {
	case r.status == StatusAnswered:
		return fail(protocol.ErrDecided)
	case r.status != StatusPending || !time.Now().Before(r.expires):
		return fail(protocol.ErrExpired)
	}
	ok := false
	for _, b := range r.Buttons {
		ok = ok || b.ID == a.Button
	}
	if !ok {
		return fail(protocol.ErrButton)
	}
	msg := protocol.AnswerMessage(s.project.pub, r.ID, a.Button, a.TS)
	pub, err := protocol.DecodePublic(p.PubKey)
	if err != nil || protocol.Verify(pub, msg, a.Sig) != nil {
		return fail(protocol.ErrBadSig)
	}
	d := c.device(p)
	r.button = a.Button
	r.device = &d
	r.proof = &Proof{DevicePub: p.PubKey, Message: msg, Sig: a.Sig}
	r.at = time.Now().Unix()
	r.finish(StatusAnswered)
	c.broadcastCancel(r, s)
	c.hook(s.project, map[string]any{"event": "answered", "subject": r.subject, "result": r.result()})
	return protocol.Result{OK: true}
}
