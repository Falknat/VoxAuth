package core

import (
	"sync"
	"time"
)

// Лимиты запросов в минуту с одного IP для открытых путей: hello дешёвый, но подписывает ключом
// проекта; pair перебирает PIN (его ещё держат 5 попыток на строку); проект создаёт кто угодно.
const (
	limitHello   = 60
	limitPair    = 10
	limitProject = 3
)

// AllowNewProject — не превышен ли с этого IP лимит создания проектов.
func (c *Core) AllowNewProject(ip string) bool { return c.limits.allow("project", ip, limitProject) }

// limiter — окно в минуту на пару «путь, IP».
type limiter struct {
	mu sync.Mutex
	m  map[string]*window
}

type window struct {
	start time.Time
	n     int
}

func newLimiter() *limiter { return &limiter{m: map[string]*window{}} }

// allow — false, если с этого IP по этому пути за минуту уже max запросов.
func (l *limiter) allow(path, ip string, max int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	k := path + " " + ip
	w := l.m[k]
	if w == nil || now.Sub(w.start) >= time.Minute {
		w = &window{start: now}
		l.m[k] = w
	}
	w.n++
	return w.n <= max
}

func (l *limiter) gc(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, w := range l.m {
		if now.Sub(w.start) >= time.Minute {
			delete(l.m, k)
		}
	}
}
