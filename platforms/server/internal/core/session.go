package core

import (
	"time"

	"vauth/internal/store"
	"vauth/protocol"
)

// sessionIdle — сколько живёт сессия без открытого SSE: хватает на hello → auth → events.
const sessionIdle = time.Minute

// session — канал одного устройства после hello. До pair / auth (pairing пуст) ему доступны
// только pair и auth.
type session struct {
	id      string
	project *project // чей адрес принял hello
	ch      *protocol.Channel
	pairing string
	last    time.Time
	stream  *stream // открытое SSE; nil — нет

	// какое устройство вошло (привязку могли перенести на несколько) и откуда открыт SSE
	name     string
	platform string
	ip       string
	since    time.Time
}

// outMsg — событие в очередь SSE; close — закрыть поток после отправки.
type outMsg struct {
	ev    protocol.Event
	close bool
}

// stream — открытое соединение SSE. События шифрует только писатель, по порядку очереди:
// счётчик потока растёт строго в порядке записи.
type stream struct {
	out  chan outMsg
	quit chan struct{} // закрыт — бросить поток сразу (переполнение, замена новым)
}

// send — событие в SSE сессии, если оно открыто. Очередь переполнена (устройство не читает) —
// поток бросается: устройство переподключится и получит всё висящее заново.
func (s *session) send(ev protocol.Event) {
	if s.stream == nil {
		return
	}
	select {
	case s.stream.out <- outMsg{ev: ev}:
	default:
		s.dropStream()
	}
}

// sendClose — последнее событие (оно уйдёт после уже стоящих в очереди) и закрытие потока.
func (s *session) sendClose(ev protocol.Event) {
	if s.stream == nil {
		return
	}
	select {
	case s.stream.out <- outMsg{ev: ev, close: true}:
		s.stream = nil
	default:
		s.dropStream()
	}
}

func (s *session) dropStream() {
	if s.stream != nil {
		close(s.stream.quit)
		s.stream = nil
	}
}

// expireSessions — сессии без SSE дольше sessionIdle. Под c.mu.
func (c *Core) expireSessions(now time.Time) {
	for id, s := range c.sessions {
		if s.stream == nil && now.Sub(s.last) > sessionIdle {
			delete(c.sessions, id)
		}
	}
}

// openStream регистрирует SSE сессии (прежнее бросается) и кладёт в очередь адреса и все
// висящие вопросы субъекта. Под c.mu.
func (c *Core) openStream(s *session) *stream {
	s.dropStream()
	st := &stream{out: make(chan outMsg, 64), quit: make(chan struct{})}
	s.stream = st
	s.send(protocol.Event{Type: protocol.EventAddresses, URLs: c.urls(s.project)})
	if p := c.pairings[s.pairing]; p != nil {
		s.send(c.infoEvent(p))
		if p.Links != nil {
			s.send(linksEvent(p))
		}
		for _, r := range c.pendingFor(p.Project, p.Subject, time.Now()) {
			s.send(protocol.Event{Type: protocol.EventRequest, Request: r.forDevice(p)})
		}
	}
	return st
}

// infoEvent — имя проекта и комментарий привязки для устройства. Под c.mu.
func (c *Core) infoEvent(p *store.Pairing) protocol.Event {
	ev := protocol.Event{Type: protocol.EventInfo, Comment: p.Comment}
	if pr := c.projects[p.Project]; pr != nil {
		ev.Name = pr.Name
	}
	return ev
}

// sendInfo — info всем подключённым сессиям привязок, для которых match вернул true. Под c.mu.
func (c *Core) sendInfo(match func(p *store.Pairing) bool) {
	for _, s := range c.sessions {
		if p := c.pairings[s.pairing]; p != nil && match(p) {
			s.send(c.infoEvent(p))
		}
	}
}

// closeStream — соединение оборвалось. Под c.mu.
func (c *Core) closeStream(s *session, st *stream) {
	if s.stream == st {
		s.stream = nil
	}
	s.last = time.Now()
}
