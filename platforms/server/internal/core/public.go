package core

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"vauth/protocol"
)

const (
	maxBody   = 64 << 10
	pingEvery = 25 * time.Second
)

// Handler — публичная часть: протокол для программ.
func (c *Core) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+protocol.PathHello, c.hello)
	mux.HandleFunc("POST "+protocol.PathPair, c.channel(func(s *session, b []byte) any {
		var r protocol.PairRequest
		if json.Unmarshal(b, &r) != nil {
			return protocol.PairResponse{Error: protocol.ErrBadInput}
		}
		return c.pairDevice(s, r)
	}))
	mux.HandleFunc("POST "+protocol.PathAuth, c.channel(func(s *session, b []byte) any {
		var r protocol.AuthRequest
		if json.Unmarshal(b, &r) != nil {
			return protocol.Result{Error: protocol.ErrBadInput}
		}
		return c.authDevice(s, r)
	}))
	mux.HandleFunc("POST "+protocol.PathAnswer, c.channel(func(s *session, b []byte) any {
		var r protocol.AnswerRequest
		if json.Unmarshal(b, &r) != nil {
			return protocol.Result{Error: protocol.ErrBadInput}
		}
		if !c.authed(s) {
			return protocol.Result{Error: protocol.ErrNotAuth}
		}
		return c.answer(s, r)
	}))
	mux.HandleFunc("POST "+protocol.PathAction, c.channel(func(s *session, b []byte) any {
		var r protocol.ActionRequest
		if json.Unmarshal(b, &r) != nil {
			return protocol.Result{Error: protocol.ErrBadInput}
		}
		if !c.authed(s) {
			return protocol.Result{Error: protocol.ErrNotAuth}
		}
		return c.action(s, r)
	}))
	mux.HandleFunc("POST "+protocol.PathUnpair, c.channel(func(s *session, _ []byte) any {
		if !c.authed(s) {
			return protocol.Result{Error: protocol.ErrNotAuth}
		}
		return c.unpairDevice(s)
	}))
	mux.HandleFunc("GET "+protocol.PathEvents, c.events)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, rest := c.route(r.URL.Path)
		if p == nil {
			http.NotFound(w, r)
			return
		}
		u := *r.URL
		u.Path, u.RawPath = rest, ""
		r = r.WithContext(context.WithValue(r.Context(), projectKey{}, p))
		r.URL = &u
		if _, pattern := mux.Handler(r); pattern == "" {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type projectKey struct{}

// route — проект по пути запроса и путь протокола внутри него: /p/<id>/hello — проект id;
// нет такого — nil.
func (c *Core) route(path string) (*project, string) {
	rest, ok := strings.CutPrefix(path, "/p/")
	if !ok {
		return nil, ""
	}
	id, tail, _ := strings.Cut(rest, "/")
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.projects[id], "/" + tail
}

func projectOf(r *http.Request) *project {
	p, _ := r.Context().Value(projectKey{}).(*project)
	return p
}

func (c *Core) authed(s *session) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return s.pairing != ""
}

// ClientIP — IP клиента: за прокси (proxy) — из X-Real-IP / X-Forwarded-For.
func (c *Core) ClientIP(r *http.Request) string {
	if c.cfg.Proxy {
		if ip := r.Header.Get("X-Real-IP"); ip != "" {
			return ip
		}
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			return strings.TrimSpace(strings.Split(f, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (c *Core) hello(w http.ResponseWriter, r *http.Request) {
	if !c.limits.allow("hello", c.ClientIP(r), limitHello) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	var h protocol.Hello
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&h); err != nil {
		http.Error(w, "bad hello", http.StatusBadRequest)
		return
	}
	p := projectOf(r)
	id := randID("s_")
	ch, reply, err := protocol.AcceptHello(h, p.key, id)
	if err != nil {
		http.Error(w, "bad hello", http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.sessions[id] = &session{id: id, project: p, ch: ch, last: time.Now()}
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(reply)
}

// channel — обработчик запроса в канале: тело — кадр потока Requests, ответ — кадр Responses.
// Ошибки транспорта (нет сессии, кадр испорчен) — HTTP-кодом открытым текстом: на нет сессии (404)
// устройство начинает с hello заново.
func (c *Core) channel(fn func(s *session, body []byte) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == protocol.PathPair &&
			!c.limits.allow("pair", c.ClientIP(r), limitPair) {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		s := c.lookup(r)
		if s == nil {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err != nil || len(body) > maxBody {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		plain, err := s.ch.Open(protocol.Requests, body)
		if err != nil {
			http.Error(w, "bad frame", http.StatusBadRequest)
			return
		}
		frame, err := s.ch.SealJSON(protocol.Responses, fn(s, plain))
		if err != nil {
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(frame)
	}
}

func (c *Core) lookup(r *http.Request) *session {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.sessions[r.URL.Query().Get(protocol.QuerySession)]
	if s == nil || s.project != projectOf(r) {
		return nil
	}
	s.last = time.Now()
	return s
}

// events — SSE устройства. Пока соединение открыто, сессия жива.
func (c *Core) events(w http.ResponseWriter, r *http.Request) {
	s := c.lookup(r)
	if s == nil {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	if !c.authed(s) {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // nginx: не копить события в буфере
	w.WriteHeader(http.StatusOK)

	c.mu.Lock()
	s.ip, s.since = c.ClientIP(r), time.Now()
	st := c.openStream(s)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.closeStream(s, st)
		c.mu.Unlock()
	}()

	write := func(ev protocol.Event) bool {
		data, err := s.ch.SealEvent(ev)
		if err != nil {
			return false
		}
		rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.WriteString(w, "data: "+data+"\n\n"); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-st.quit:
			return
		case m := <-st.out:
			if m.ev.Type != "" && !write(m.ev) {
				return
			}
			if m.close {
				return
			}
		case <-ping.C:
			if !write(protocol.Event{Type: protocol.EventPing}) {
				return
			}
		}
	}
}
