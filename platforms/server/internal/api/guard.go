package api

import (
	"sync"
	"time"
)

// Защита от перебора токена (api_guard): guardTries неверных токенов с одного IP за guardBan —
// IP закрыт на guardBan. Верный токен сбрасывает счёт.
const (
	guardTries = 10
	guardBan   = 30 * time.Minute
)

type guard struct {
	mu sync.Mutex
	m  map[string]*strike
}

type strike struct {
	n     int
	first time.Time
	until time.Time
}

func newGuard() *guard { return &guard{m: map[string]*strike{}} }

// banned — до какого времени IP закрыт; нулевое время — открыт.
func (g *guard) banned(ip string) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s := g.m[ip]; s != nil && time.Now().Before(s.until) {
		return s.until
	}
	return time.Time{}
}

// fail — неверный токен; true — на этой попытке IP закрыт.
func (g *guard) fail(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	if len(g.m) > 10000 {
		g.gc(now)
	}
	s := g.m[ip]
	if s == nil || now.Sub(s.first) >= guardBan {
		s = &strike{first: now}
		g.m[ip] = s
	}
	s.n++
	if s.n < guardTries {
		return false
	}
	s.n, s.first, s.until = 0, now, now.Add(guardBan)
	return true
}

func (g *guard) ok(ip string) {
	g.mu.Lock()
	delete(g.m, ip)
	g.mu.Unlock()
}

func (g *guard) gc(now time.Time) {
	for ip, s := range g.m {
		if now.After(s.until) && now.Sub(s.first) >= guardBan {
			delete(g.m, ip)
		}
	}
}
