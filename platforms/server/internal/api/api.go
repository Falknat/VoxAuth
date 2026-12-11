// Package api — HTTP API для кода проектов на любом языке: завести проект, выдать привязку,
// спросить, отвязать. Слушает отдельный адрес (по умолчанию 127.0.0.1). Вход — ключ API проекта
// (Bearer): им видны только привязки и вопросы этого проекта. Описание — platforms/sdk/api.md.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"vauth/internal/core"
)

type projectKey struct{}

func project(r *http.Request) string { return r.Context().Value(projectKey{}).(string) }

// Handler — роуты API. protect — защита от перебора ключа (api_guard, guard.go).
func Handler(c *core.Core, protect bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/project", func(w http.ResponseWriter, r *http.Request) {
		in := c.Project(project(r))
		if in == nil {
			fail(w, http.StatusNotFound, "проекта нет")
			return
		}
		reply(w, in)
	})
	mux.HandleFunc("PUT /api/project", func(w http.ResponseWriter, r *http.Request) {
		var o core.ProjectOptions
		if !decode(w, r, &o) {
			return
		}
		in, err := c.UpdateProject(project(r), o)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		reply(w, in)
	})
	mux.HandleFunc("DELETE /api/project", func(w http.ResponseWriter, r *http.Request) {
		if err := c.DeleteProject(project(r)); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		reply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/pair", func(w http.ResponseWriter, r *http.Request) {
		var o core.PairOptions
		if !decode(w, r, &o) {
			return
		}
		res, err := c.Pair(project(r), o)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, core.ErrNoURLs) {
				code = http.StatusConflict
			}
			fail(w, code, err.Error())
			return
		}
		reply(w, res)
	})
	mux.HandleFunc("GET /api/pair/{id}", func(w http.ResponseWriter, r *http.Request) {
		st := c.PairStatus(project(r), r.PathValue("id"))
		if st == nil {
			fail(w, http.StatusNotFound, "выдачи нет или она забыта")
			return
		}
		reply(w, st)
	})
	mux.HandleFunc("POST /api/ask", func(w http.ResponseWriter, r *http.Request) {
		var o core.AskOptions
		if !decode(w, r, &o) {
			return
		}
		res, err := c.Ask(r.Context(), project(r), o)
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, core.ErrTooMany) {
				code = http.StatusTooManyRequests
			}
			fail(w, code, err.Error())
			return
		}
		reply(w, res)
	})
	mux.HandleFunc("GET /api/ask/{key}", func(w http.ResponseWriter, r *http.Request) {
		res := c.AskStatus(project(r), r.PathValue("key"))
		if res == nil {
			fail(w, http.StatusNotFound, "вопроса нет или он забыт")
			return
		}
		reply(w, res)
	})
	mux.HandleFunc("DELETE /api/ask/{key}", func(w http.ResponseWriter, r *http.Request) {
		if !c.Cancel(project(r), r.PathValue("key")) {
			fail(w, http.StatusNotFound, "вопроса нет или он забыт")
			return
		}
		reply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/devices", func(w http.ResponseWriter, r *http.Request) {
		reply(w, c.Devices(project(r), r.URL.Query().Get("subject")))
	})
	mux.HandleFunc("PUT /api/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Comment string `json:"comment"`
		}
		if !decode(w, r, &in) {
			return
		}
		d, err := c.SetComment(project(r), r.PathValue("id"), in.Comment)
		switch {
		case err != nil:
			fail(w, http.StatusBadRequest, err.Error())
		case d == nil:
			fail(w, http.StatusNotFound, "устройства нет")
		default:
			reply(w, d)
		}
	})
	mux.HandleFunc("PUT /api/links", func(w http.ResponseWriter, r *http.Request) {
		var o core.LinksOptions
		if !decode(w, r, &o) {
			return
		}
		n, err := c.SetLinks(project(r), o)
		switch {
		case err != nil && n == 0:
			fail(w, http.StatusBadRequest, err.Error())
		case err != nil:
			fail(w, http.StatusInternalServerError, err.Error())
		case n == 0 && o.Device != "":
			fail(w, http.StatusNotFound, "устройства нет")
		default:
			reply(w, map[string]int{"devices": n})
		}
	})
	mux.HandleFunc("GET /api/actions", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		wait, _ := strconv.Atoi(q.Get("wait"))
		reply(w, map[string]any{"actions": c.WaitActions(r.Context(), project(r), q.Get("prefix"), wait)})
	})
	mux.HandleFunc("POST /api/actions/ack", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []string `json:"ids"`
		}
		if !decode(w, r, &in) {
			return
		}
		if err := c.AckActions(project(r), in.IDs); err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		reply(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("DELETE /api/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		ok, err := c.Unpair(project(r), r.PathValue("id"))
		switch {
		case err != nil:
			fail(w, http.StatusInternalServerError, err.Error())
		case !ok:
			fail(w, http.StatusNotFound, "устройства нет")
		default:
			reply(w, map[string]bool{"ok": true})
		}
	})

	// создать проект может кто угодно, кому открыт адрес API: ключ — в ответе
	create := func(w http.ResponseWriter, r *http.Request) {
		if !c.AllowNewProject(c.ClientIP(r)) {
			fail(w, http.StatusTooManyRequests, "слишком часто: не больше 3 проектов в минуту с IP")
			return
		}
		var o core.ProjectOptions
		if !decode(w, r, &o) {
			return
		}
		in, err := c.CreateProject(o)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		reply(w, in)
	}

	var g *guard
	if protect {
		g = newGuard()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/projects" {
			create(w, r)
			return
		}
		if _, pattern := mux.Handler(r); pattern == "" {
			http.NotFound(w, r)
			return
		}
		ip := c.ClientIP(r)
		if g != nil {
			if until := g.banned(ip); !until.IsZero() {
				fail(w, http.StatusTooManyRequests, "много неверных ключей: IP закрыт до "+until.Format("15:04"))
				return
			}
		}
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		id := c.ProjectByKey(key)
		if id == "" {
			if g != nil && g.fail(ip) {
				slog.Warn("api: перебор ключа, IP закрыт", "ip", ip, "попыток", guardTries, "на", guardBan)
			}
			fail(w, http.StatusUnauthorized, "нужен заголовок Authorization: Bearer <ключ API проекта>")
			return
		}
		if g != nil {
			g.ok(ip)
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), projectKey{}, id)))
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "тело — не JSON: "+err.Error())
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
