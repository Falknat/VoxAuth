package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"time"

	"vauth/internal/store"
	"vauth/protocol"
)

// Список привязок (protocol.Links) ведёт проект: разрешённые IP, сессии — что угодно. Сервер
// хранит последний список у привязки и отдаёт его устройству. Действия человека — отзыв,
// продление строки и любые новые действия программы — сервер проверяет (подпись, время, строка
// есть в списке), кладёт в очередь на диске (GET /api/actions, POST /api/actions/ack) и шлёт
// webhook action. Что они значат, решает проект; сам сервер знает только, что отозванную строку
// надо убрать из списков.

// actionSkew — насколько время действия на устройстве может расходиться с сервером: повтор
// перехваченного действия позже не сработает.
const actionSkew = 10 * time.Minute

// LinksOptions — PUT /api/links: список для одного устройства (device) или всех устройств субъекта.
// Extra — свои поля списка и строк: сервер их не знает, на устройство они уходят рядом с остальными.
type LinksOptions struct {
	Subject string         `json:"subject"`
	Device  string         `json:"device"`
	Title   string         `json:"title"`
	Action  string         `json:"action"`
	Extend  string         `json:"extend"`
	Items   []LinkOptions  `json:"items"`
	Extra   protocol.Extra `json:"extra"`
}

type LinkOptions struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Text    string         `json:"text"`
	Expires int64          `json:"expires"`
	Extra   protocol.Extra `json:"extra"`
}

// SetLinks заменяет список привязок; устройства на связи получают его сразу. Пустой items —
// списка нет. Возвращает, скольким привязкам он задан.
func (c *Core) SetLinks(projectID string, o LinksOptions) (int, error) {
	if (o.Subject == "") == (o.Device == "") {
		return 0, errors.New("нужно одно из полей: subject или device")
	}
	l := &protocol.Links{Title: o.Title, Action: o.Action, Extend: o.Extend, Items: []protocol.Link{}, Extra: o.Extra}
	for _, it := range o.Items {
		l.Items = append(l.Items, protocol.Link{ID: it.ID, Title: it.Title, Text: it.Text, Expires: it.Expires, Extra: it.Extra})
	}
	if err := l.Check(); err != nil {
		return 0, err
	}
	if len(l.Items) == 0 {
		l = nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, p := range c.pairings {
		if p.Project != projectID || o.Device != "" && p.ID != o.Device || o.Subject != "" && p.Subject != o.Subject {
			continue
		}
		if err := c.putLinks(p, l); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// putLinks — список привязке: в базу и на устройства на связи; тот же — ничего. Под c.mu.
func (c *Core) putLinks(p *store.Pairing, l *protocol.Links) error {
	if reflect.DeepEqual(p.Links, l) {
		return nil
	}
	next := *p
	next.Links = l
	if err := c.st.PutPairing(&next); err != nil {
		return err
	}
	p.Links = l
	ev := linksEvent(p)
	for _, s := range c.sessions {
		if s.pairing == p.ID {
			s.send(ev)
		}
	}
	return nil
}

func linksEvent(p *store.Pairing) protocol.Event {
	l := p.Links
	if l == nil {
		l = &protocol.Links{Items: []protocol.Link{}}
	}
	return protocol.Event{Type: protocol.EventLinks, Links: l, Now: time.Now().Unix()}
}

// action — действие человека в канале сессии s. Отзыв убирает строку из списков всех привязок
// субъекта; остальное проект узнаёт по очереди или webhook и отвечает новым списком.
func (c *Core) action(s *session, r protocol.ActionRequest) protocol.Result {
	fail := func(code string) protocol.Result { return protocol.Result{Error: code} }
	if !protocol.ValidAction(r.Type) || len(r.Data) > protocol.MaxActionData || len(r.Data) > 0 && !jsonObject(r.Data) {
		return fail(protocol.ErrBadInput)
	}
	if r.Link == "" && (r.Type == protocol.ActionRevoke || r.Type == protocol.ActionExtend) {
		return fail(protocol.ErrBadInput)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pairings[s.pairing]
	if p == nil {
		return fail(protocol.ErrUnpaired)
	}
	var item *protocol.Link
	if r.Link != "" {
		if p.Links != nil {
			for i := range p.Links.Items {
				if p.Links.Items[i].ID == r.Link {
					it := p.Links.Items[i]
					item = &it
				}
			}
		}
		if item == nil {
			return fail(protocol.ErrNotFound)
		}
	}
	if d := time.Since(time.Unix(r.TS, 0)); d > actionSkew || d < -actionSkew {
		return fail(protocol.ErrBadInput)
	}
	msg := protocol.ActionMessage(s.project.pub, p.ID, r.Type, r.Link, r.Data, r.TS)
	pub, err := protocol.DecodePublic(p.PubKey)
	if err != nil || protocol.Verify(pub, msg, r.Sig) != nil {
		return fail(protocol.ErrBadSig)
	}
	// сначала в очередь на диске: телефон услышит «готово», только когда действие не потеряется
	a := &store.Action{
		ID: randID("ac_"), Project: p.Project, Subject: p.Subject, Device: p.ID, Name: p.Name, Platform: p.Platform,
		Type: r.Type, Link: item, Data: r.Data, DevicePub: p.PubKey, Message: msg, Sig: r.Sig, Created: time.Now().Unix(),
	}
	if err := c.st.PutAction(a); err != nil {
		return fail("internal")
	}
	c.actions[a.ID] = a
	c.wakeActions(p.Project)
	if r.Type == protocol.ActionRevoke {
		if err := c.dropLink(p, r.Link); err != nil {
			return fail("internal")
		}
	}
	c.hook(s.project, map[string]any{
		"event": "action", "id": a.ID, "type": a.Type, "subject": p.Subject, "link": a.Link, "data": a.Data,
		"device": c.device(p), "proof": Proof{DevicePub: p.PubKey, Message: msg, Sig: r.Sig},
	})
	return protocol.Result{OK: true}
}

// dropLink — строка отозвана: убрать её из списков всех привязок субъекта p. Под c.mu.
func (c *Core) dropLink(p *store.Pairing, id string) error {
	for _, o := range c.pairings {
		if o.Project != p.Project || o.Subject != p.Subject || o.Links == nil {
			continue
		}
		var rest []protocol.Link
		for _, it := range o.Links.Items {
			if it.ID != id {
				rest = append(rest, it)
			}
		}
		if len(rest) == len(o.Links.Items) {
			continue
		}
		var next *protocol.Links
		if len(rest) > 0 {
			cp := *o.Links
			cp.Items = rest
			next = &cp
		}
		if err := c.putLinks(o, next); err != nil {
			return err
		}
	}
	return nil
}

// jsonObject — data — JSON-объект.
func jsonObject(data []byte) bool {
	return json.Valid(data) && bytes.HasPrefix(bytes.TrimSpace(data), []byte("{"))
}

// actionsKeep — столько незабранное действие ждёт проект (проект очередь не читает — живёт webhook).
const actionsKeep = 7 * 24 * time.Hour

// maxActionsWait — предел ожидания GET /api/actions, секунды.
const maxActionsWait = 60

// QueuedAction — незабранное действие, как его видит проект.
type QueuedAction struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Subject string          `json:"subject"`
	Link    *protocol.Link  `json:"link,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Device  ActionDevice    `json:"device"`
	Proof   Proof           `json:"proof"`
	Created int64           `json:"created"`
}

// ActionDevice — кто сделал (привязки к этому времени может уже не быть).
type ActionDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
}

// WaitActions — незабранные действия проекта, старые первыми; prefix не пуст — только субъектов с
// этим началом (ключ API проекта делят несколько программ). Нет — ждёт новое до wait секунд
// (до maxActionsWait) или конца ctx; не дождался — пустой список.
func (c *Core) WaitActions(ctx context.Context, projectID, prefix string, wait int) []QueuedAction {
	wait = min(max(wait, 0), maxActionsWait)
	timer := time.NewTimer(time.Duration(wait) * time.Second)
	defer timer.Stop()
	for {
		c.mu.Lock()
		list := c.actionsOf(projectID, prefix)
		ch := c.actWake[projectID]
		if ch == nil {
			ch = make(chan struct{})
			c.actWake[projectID] = ch
		}
		c.mu.Unlock()
		if len(list) > 0 || wait == 0 {
			return list
		}
		select {
		case <-ch:
		case <-timer.C:
			return []QueuedAction{}
		case <-ctx.Done():
			return []QueuedAction{}
		}
	}
}

// actionsOf — под c.mu.
func (c *Core) actionsOf(projectID, prefix string) []QueuedAction {
	out := []QueuedAction{}
	for _, a := range c.actions {
		if a.Project != projectID || !strings.HasPrefix(a.Subject, prefix) {
			continue
		}
		out = append(out, QueuedAction{
			ID: a.ID, Type: a.Type, Subject: a.Subject, Link: a.Link, Data: a.Data, Created: a.Created,
			Device: ActionDevice{ID: a.Device, Name: a.Name, Platform: a.Platform},
			Proof:  Proof{DevicePub: a.DevicePub, Message: a.Message, Sig: a.Sig},
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// AckActions — проект обработал действия ids: забыть их. Чужие и неизвестные id пропускаются.
func (c *Core) AckActions(projectID string, ids []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range ids {
		a := c.actions[id]
		if a == nil || a.Project != projectID {
			continue
		}
		if err := c.st.DeleteAction(id); err != nil {
			return err
		}
		delete(c.actions, id)
	}
	return nil
}

// wakeActions — разбудить ждущих GET /api/actions проекта. Под c.mu.
func (c *Core) wakeActions(projectID string) {
	if ch := c.actWake[projectID]; ch != nil {
		close(ch)
		delete(c.actWake, projectID)
	}
}

// expireActions — действия, которые проект не забрал за actionsKeep. Под c.mu.
func (c *Core) expireActions(now time.Time) {
	for id, a := range c.actions {
		if now.Sub(time.Unix(a.Created, 0)) > actionsKeep && c.st.DeleteAction(id) == nil {
			delete(c.actions, id)
		}
	}
}
