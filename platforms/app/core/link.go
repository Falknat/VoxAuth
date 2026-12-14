package core

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"

	"vauth/client"
	"vauth/protocol"
)

// Состояния связи с проектом.
const (
	StateConnecting = "connecting"
	StateOnline     = "online"
	StateOffline    = "offline"
)

const (
	// quietLimit — столько без единого кадра (сервер шлёт ping раз в 25 с) — и после сна
	// соединению не верим, Probe его переоткрывает.
	quietLimit = 40 * time.Second
	// staleAfter — после переподключения сервер заново шлёт все висящие вопросы; что не пришло
	// за это время, сняли, пока связи не было.
	staleAfter = 5 * time.Second
)

var errOffline = errors.New("нет связи с сервером проекта")

// link — связь с одним проектом: hello → auth → поток событий, обрыв — пауза 1→60 с и заново.
type link struct {
	c      *Core
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	kick   chan struct{}

	mu       sync.Mutex
	p        Pairing
	sess     *client.Session
	scancel  context.CancelFunc // оборвать текущий поток событий
	state    string
	err      string
	lastRx   time.Time
	urlIdx   int
	reqs     map[string]protocol.Request
	stale    map[string]bool
	gone     map[string]time.Time // простой режим: вопросы, снятые здесь (ответ, срок)
	links    *protocol.Links      // список привязок от проекта; nil — проект его не ведёт
	offset   int64                // часы проекта минус свои, секунды: сроки строк — по часам проекта
	unpaired bool
}

// startLink — связь для привязки p; sess — уже вошедшая сессия (сразу после привязки) или nil.
func (c *Core) startLink(p Pairing, sess *client.Session) {
	ctx, cancel := context.WithCancel(c.ctx)
	l := &link{
		c: c, ctx: ctx, cancel: cancel, done: make(chan struct{}), kick: make(chan struct{}, 1),
		p: p, state: StateConnecting, reqs: map[string]protocol.Request{}, stale: map[string]bool{},
		gone: map[string]time.Time{},
	}
	c.mu.Lock()
	c.links[p.ID] = l
	c.mu.Unlock()
	go l.run(sess)
}

func (l *link) stop() {
	l.cancel()
	<-l.done
}

func (l *link) run(sess *client.Session) {
	defer close(l.done)
	switch l.p.Mode {
	case protocol.ModePoll:
		l.runPoll()
		return
	case modeDemo:
		l.runDemo()
		return
	}
	project, err := protocol.DecodePublic(l.p.Project)
	if err != nil {
		l.setState(StateOffline, "ключ проекта испорчен")
		return
	}
	backoff := time.Second
	for l.ctx.Err() == nil {
		started := time.Now()
		err := l.session(sess, project)
		sess = nil
		if l.ctx.Err() != nil {
			return
		}
		if client.Code(err) == protocol.ErrUnpaired {
			l.c.dropPairing(l.p.ID)
			return
		}
		l.setState(StateOffline, errText(err))
		// соединение жило долго — это обрыв, а не недоступный сервер: заново почти сразу
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		select {
		case <-l.ctx.Done():
			return
		case <-l.kick:
		case <-time.After(wait):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	if code := client.Code(err); code != "" {
		return code
	}
	return err.Error()
}

// session — одна сессия: вход (если sess ещё нет) и поток событий до обрыва.
func (l *link) session(sess *client.Session, project *ecdsa.PublicKey) error {
	if sess == nil {
		l.setState(StateConnecting, "")
		l.mu.Lock()
		urls, from, remote, authKey := slices.Clone(l.p.URLs), l.urlIdx, l.p.Remote, l.p.AuthKey
		l.mu.Unlock()
		s, n, err := client.Dial(l.ctx, l.c.hc, urls, from, project)
		if err != nil {
			return err
		}
		sig, err := signSoft(authKey, protocol.AuthMessage(s.Binding(), remote))
		if err != nil {
			return err
		}
		if err := s.Auth(l.ctx, protocol.AuthRequest{PairingID: remote, Sig: sig,
			DeviceName: l.c.deviceName(""), Platform: l.c.opt.Platform}); err != nil {
			return err
		}
		l.mu.Lock()
		l.urlIdx = n
		l.mu.Unlock()
		sess = s
	}

	sctx, scancel := context.WithCancel(l.ctx)
	defer scancel()
	l.mu.Lock()
	l.sess, l.scancel, l.lastRx = sess, scancel, time.Now()
	// список сервер шлёт при подключении, если он есть; не прислал — его больше нет
	hadLinks := l.links != nil
	l.links = nil
	clear(l.stale)
	for id := range l.reqs {
		l.stale[id] = true
	}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.sess == sess {
			l.sess, l.scancel = nil, nil
		}
		l.mu.Unlock()
	}()
	if hadLinks {
		l.c.changed()
	}
	staleTimer := time.AfterFunc(staleAfter, l.dropStale)
	defer staleTimer.Stop()

	online := false
	err := sess.Events(sctx, func(e protocol.Event) {
		l.mu.Lock()
		l.lastRx = time.Now()
		l.mu.Unlock()
		if !online {
			online = true
			l.setState(StateOnline, "")
		}
		l.handle(e, scancel)
	})
	l.mu.Lock()
	unpaired := l.unpaired
	l.mu.Unlock()
	if unpaired {
		return &client.Error{Code: protocol.ErrUnpaired}
	}
	return err
}

func (l *link) handle(e protocol.Event, stopStream context.CancelFunc) {
	switch e.Type {
	case protocol.EventRequest:
		if e.Request == nil || e.Request.ID == "" {
			return
		}
		r := *e.Request
		l.mu.Lock()
		_, had := l.reqs[r.ID]
		l.reqs[r.ID] = r
		delete(l.stale, r.ID)
		p := l.p
		l.mu.Unlock()
		if !had {
			l.c.newRequest(p, r)
		}
		l.c.changed()
	case protocol.EventCancel:
		if l.remove(e.ID) {
			l.c.changed()
		}
	case protocol.EventAddresses:
		l.mu.Lock()
		same := len(e.URLs) == 0 || slices.Equal(e.URLs, l.p.URLs)
		if !same {
			l.p.URLs = slices.Clone(e.URLs)
			l.urlIdx = 0
		}
		p := l.p
		l.mu.Unlock()
		if !same {
			l.c.st.pairings.Put(p.ID, p)
			l.c.changed()
		}
	case protocol.EventInfo:
		// своё имя привязки (Label) не трогаем — меняются только данные проекта
		l.mu.Lock()
		same := (e.Name == "" || e.Name == l.p.Name) && e.Comment == l.p.Comment
		if !same {
			if e.Name != "" {
				l.p.Name = e.Name
			}
			l.p.Comment = e.Comment
		}
		p := l.p
		l.mu.Unlock()
		if !same {
			l.c.st.pairings.Put(p.ID, p)
			l.c.changed()
		}
	case protocol.EventLinks:
		l.setLinks(e.Links, e.Now)
	case protocol.EventUnpaired:
		l.mu.Lock()
		l.unpaired = true
		l.mu.Unlock()
		stopStream()
	}
}

// setLinks — новый список привязок целиком; пустой — списка нет. Лишнее обрезается, истёкшие
// строки уходят. now — часы проекта (0 — не прислал, смещение прежнее).
func (l *link) setLinks(next *protocol.Links, now int64) {
	l.mu.Lock()
	if now > 0 {
		// дёргать смещение на секунду при каждом опросе незачем: таймер на экране прыгал бы
		if off := now - time.Now().Unix(); off-l.offset > 2 || l.offset-off > 2 {
			l.offset = off
		}
	}
	if next != nil {
		cp := *next
		cp.Clip()
		cut := time.Now().Unix() + l.offset
		cp.Items = slices.DeleteFunc(cp.Items, func(it protocol.Link) bool { return it.Expires > 0 && it.Expires <= cut })
		next = &cp
		if len(cp.Items) == 0 {
			next = nil
		}
	}
	same := reflect.DeepEqual(l.links, next)
	l.links = next
	l.mu.Unlock()
	if !same {
		l.c.changed()
	}
}

// dropLink — строка отменена: убрать её из списка, не дожидаясь проекта.
func (l *link) dropLink(id string) {
	l.editLinks(func(items []protocol.Link) []protocol.Link {
		return slices.DeleteFunc(items, func(it protocol.Link) bool { return it.ID == id })
	}, 0)
}

// setLinkExpires — проект продлил строку и сразу сказал до когда (его часы; now — его «сейчас»).
func (l *link) setLinkExpires(id string, expires, now int64) {
	l.editLinks(func(items []protocol.Link) []protocol.Link {
		for i := range items {
			if items[i].ID == id {
				items[i].Expires = expires
			}
		}
		return items
	}, now)
}

// editLinks — поменять строки копии списка и поставить её.
func (l *link) editLinks(fn func([]protocol.Link) []protocol.Link, now int64) {
	l.mu.Lock()
	var next *protocol.Links
	if l.links != nil {
		cp := *l.links
		cp.Items = fn(slices.Clone(cp.Items))
		next = &cp
	}
	l.mu.Unlock()
	l.setLinks(next, now)
}

// localTime — время проекта по своим часам.
func (l *link) localTime(t int64) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return t - l.offset
}

// localLinks — список со сроками по своим часам: странице не нужно знать про чужие. Под l.mu.
func (l *link) localLinks() *protocol.Links {
	if l.links == nil || l.offset == 0 {
		return l.links
	}
	cp := *l.links
	cp.Items = slices.Clone(cp.Items)
	for i := range cp.Items {
		if cp.Items[i].Expires > 0 {
			cp.Items[i].Expires -= l.offset
		}
	}
	return &cp
}

func (l *link) linkItem(id string) (Pairing, protocol.Link, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.links != nil {
		for _, it := range l.links.Items {
			if it.ID == id {
				return l.p, it, true
			}
		}
	}
	return l.p, protocol.Link{}, false
}

// action — действие в текущей сессии; сессию сервер забыл — переподключиться и повторить раз.
func (l *link) action(ctx context.Context, r protocol.ActionRequest) error {
	for attempt := 0; attempt < 2; attempt++ {
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		s := l.waitSession(wctx)
		cancel()
		if s == nil {
			return errOffline
		}
		err := s.Action(ctx, r)
		if errors.Is(err, client.ErrSession) {
			l.restart()
			continue
		}
		return err
	}
	return errOffline
}

// remove — вопрос снят: убрать и погасить уведомление. false — его и не было.
func (l *link) remove(id string) bool {
	l.mu.Lock()
	_, ok := l.reqs[id]
	delete(l.reqs, id)
	delete(l.stale, id)
	l.mu.Unlock()
	if ok && l.c.opt.Notify != nil {
		l.c.opt.Notify.Cancel(id)
	}
	return ok
}

func (l *link) dropStale() {
	l.mu.Lock()
	var ids []string
	for id := range l.stale {
		ids = append(ids, id)
	}
	l.mu.Unlock()
	any := false
	for _, id := range ids {
		any = l.remove(id) || any
	}
	if any {
		l.c.changed()
	}
}

// expire — вопросы и строки списка, чей срок вышел, уходят и без проекта (связи может не быть).
func (l *link) expire(now time.Time) {
	l.mu.Lock()
	var ids []string
	for id, r := range l.reqs {
		if r.Expires > 0 && r.Expires < now.Unix() {
			ids = append(ids, id)
		}
	}
	cut := now.Unix() + l.offset
	stale := l.links != nil && slices.ContainsFunc(l.links.Items, func(it protocol.Link) bool { return it.Expires > 0 && it.Expires <= cut })
	links := l.links
	l.mu.Unlock()
	if stale {
		l.setLinks(links, 0)
	}
	for _, id := range ids {
		l.remove(id)
		l.forget(id)
	}
	if len(ids) > 0 {
		l.c.changed()
	}
}

// forget — простой режим: снятый здесь вопрос не принимать от сайта снова (pollGone).
func (l *link) forget(id string) {
	if l.p.Mode != protocol.ModePoll {
		return
	}
	l.mu.Lock()
	l.gone[id] = time.Now()
	l.mu.Unlock()
}

func (l *link) setState(state, err string) {
	l.mu.Lock()
	same := l.state == state && l.err == err
	l.state, l.err = state, err
	l.mu.Unlock()
	if !same {
		l.c.changed()
	}
}

// restart — оборвать текущую сессию и подключиться сразу, без паузы.
func (l *link) restart() {
	l.mu.Lock()
	if l.scancel != nil {
		l.scancel()
	}
	l.mu.Unlock()
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// probe — после сна: давно молчащее соединение переоткрыть и дождаться входа.
func (l *link) probe(ctx context.Context) {
	switch l.p.Mode {
	case protocol.ModePoll:
		l.wake()
		return
	case modeDemo:
		return
	}
	l.mu.Lock()
	fresh := l.sess != nil && time.Since(l.lastRx) < quietLimit
	l.mu.Unlock()
	if fresh {
		return
	}
	l.restart()
	l.waitSession(ctx)
}

// waitSession — дождаться вошедшей сессии; ctx кончился — nil.
func (l *link) waitSession(ctx context.Context) *client.Session {
	t := time.NewTicker(150 * time.Millisecond)
	defer t.Stop()
	for {
		l.mu.Lock()
		s := l.sess
		l.mu.Unlock()
		if s != nil {
			return s
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (l *link) view() PairingView {
	l.mu.Lock()
	defer l.mu.Unlock()
	v := PairingView{
		ID: l.p.ID, Name: l.p.Name, Label: l.p.Label, Icon: l.p.Icon, Comment: l.p.Comment, URLs: slices.Clone(l.p.URLs),
		Biometric: l.p.Biometric, Alias: l.p.Alias, Created: l.p.Created, State: l.state, Error: T(l.err), Demo: l.p.Mode == modeDemo,
		Folder: l.p.Folder, Order: l.p.Order, Requests: make([]protocol.Request, 0, len(l.reqs)), Links: l.localLinks(),
	}
	for _, r := range l.reqs {
		v.Requests = append(v.Requests, r)
	}
	sort.Slice(v.Requests, func(i, j int) bool { return v.Requests[i].Created < v.Requests[j].Created })
	return v
}

func (l *link) snapshot() (Pairing, []protocol.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	reqs := make([]protocol.Request, 0, len(l.reqs))
	for _, r := range l.reqs {
		reqs = append(reqs, r)
	}
	return l.p, reqs
}

func (l *link) request(id string) (Pairing, protocol.Request, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.reqs[id]
	return l.p, r, ok
}

// answer — ответ в текущей сессии; сессию сервер забыл — переподключиться и повторить раз.
func (l *link) answer(ctx context.Context, r protocol.AnswerRequest) error {
	for attempt := 0; attempt < 2; attempt++ {
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		s := l.waitSession(wctx)
		cancel()
		if s == nil {
			return errOffline
		}
		err := s.Answer(ctx, r)
		if errors.Is(err, client.ErrSession) {
			l.restart()
			continue
		}
		return err
	}
	return errOffline
}

// unpair — сказать серверу, что устройство отвязывается; нет связи — не ждать.
func (l *link) unpair(ctx context.Context) {
	switch l.p.Mode {
	case protocol.ModePoll:
		l.pollUnpair(ctx)
		return
	case modeDemo:
		return
	}
	l.mu.Lock()
	s := l.sess
	l.mu.Unlock()
	if s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.Unpair(ctx)
}
