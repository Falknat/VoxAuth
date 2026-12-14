package core

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"vauth/qr"
)

// Handler — фронт и API для него. На компьютере и iOS его отдаёт окно (Serve, без порта), на
// Android — сервер на 127.0.0.1 за проверкой токена запуска.
func (c *Core) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { reply(w, c.State()) })
	mux.HandleFunc("POST /api/pair/start", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			String string `json:"string"`
		}
		if !decode(w, r, &in) {
			return
		}
		out, err := c.StartPair(in.String)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/pair/finish", func(w http.ResponseWriter, r *http.Request) {
		var in PairInput
		if !decode(w, r, &in) {
			return
		}
		out, err := c.FinishPair(r.Context(), in)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/pair/cancel", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Draft string `json:"draft"`
		}
		if !decode(w, r, &in) {
			return
		}
		c.CancelPair(in.Draft)
		reply(w, struct{}{})
	})
	mux.HandleFunc("POST /api/answer", func(w http.ResponseWriter, r *http.Request) {
		var in AnswerInput
		if !decode(w, r, &in) {
			return
		}
		out, err := c.Answer(r.Context(), in)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/action", func(w http.ResponseWriter, r *http.Request) {
		var in ActionInput
		if !decode(w, r, &in) {
			return
		}
		out, err := c.Action(r.Context(), in)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/transfer", func(w http.ResponseWriter, r *http.Request) {
		var in TransferInput
		if !decode(w, r, &in) {
			return
		}
		out, err := c.Transfer(r.Context(), in)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /api/import", func(w http.ResponseWriter, r *http.Request) {
		var in ImportInput
		if !decode(w, r, &in) {
			return
		}
		out, err := c.Import(in)
		respond(w, out, err)
	})
	mux.HandleFunc("PUT /api/pairings/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Label string `json:"label"`
		}
		if !decode(w, r, &in) {
			return
		}
		respond(w, struct{}{}, c.Rename(r.PathValue("id"), in.Label))
	})
	mux.HandleFunc("PUT /api/pairings/{id}/icon", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Icon string `json:"icon"`
		}
		if !decode(w, r, &in) {
			return
		}
		respond(w, struct{}{}, c.SetIcon(r.PathValue("id"), in.Icon))
	})
	mux.HandleFunc("DELETE /api/pairings/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, struct{}{}, c.Unpair(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/pairings/{id}/forget", func(w http.ResponseWriter, r *http.Request) {
		respond(w, struct{}{}, c.Forget(r.PathValue("id")))
	})
	mux.HandleFunc("POST /api/pairings/{id}/demo", func(w http.ResponseWriter, r *http.Request) {
		respond(w, struct{}{}, c.DemoAsk(r.PathValue("id")))
	})
	mux.HandleFunc("PUT /api/pairings/{id}/folder", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Folder string `json:"folder"`
		}
		if !decode(w, r, &in) {
			return
		}
		respond(w, struct{}{}, c.MoveToFolder(r.PathValue("id"), in.Folder))
	})
	mux.HandleFunc("POST /api/folders", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &in) {
			return
		}
		out, err := c.CreateFolder(in.Name)
		respond(w, out, err)
	})
	mux.HandleFunc("PUT /api/folders/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &in) {
			return
		}
		respond(w, struct{}{}, c.RenameFolder(r.PathValue("id"), in.Name))
	})
	mux.HandleFunc("DELETE /api/folders/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, struct{}{}, c.DeleteFolder(r.PathValue("id")))
	})
	mux.HandleFunc("PUT /api/layout", func(w http.ResponseWriter, r *http.Request) {
		var in Layout
		if !decode(w, r, &in) {
			return
		}
		respond(w, struct{}{}, c.SetLayout(in))
	})
	// кадр камеры или картинка: PNG / JPEG телом запроса или {"image": base64}
	mux.HandleFunc("POST /api/qr", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 24<<20))
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			var in struct {
				Image string `json:"image"`
			}
			if json.Unmarshal(body, &in) != nil {
				fail(w, http.StatusBadRequest, errors.New("это не картинка"))
				return
			}
			if body, err = base64.StdEncoding.DecodeString(in.Image); err != nil {
				fail(w, http.StatusBadRequest, errors.New("это не картинка"))
				return
			}
		}
		img, _, err := image.Decode(bytes.NewReader(body))
		if err != nil {
			fail(w, http.StatusBadRequest, errors.New("это не картинка"))
			return
		}
		text, err := qr.Decode(img)
		if err != nil {
			reply(w, map[string]string{})
			return
		}
		reply(w, map[string]string{"text": string(text)})
	})
	mux.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		if c.opt.Show != nil {
			c.opt.Show()
		}
		reply(w, struct{}{})
	})
	// окно на экране или нет (Android): сайты простого режима опрашиваются только на экране
	mux.HandleFunc("POST /api/active", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Active bool `json:"active"`
		}
		if !decode(w, r, &in) {
			return
		}
		c.SetActive(in.Active)
		reply(w, struct{}{})
	})
	mux.HandleFunc("GET /api/events", c.events)
	if c.opt.Web != nil {
		mux.Handle("/", spa(c.opt.Web))
	}
	return withLang(mux)
}

// events — поток событий для страниц без моста vwebview (Android).
func (c *Core) events(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	rc.Flush()
	ch, stop := c.subscribe()
	defer stop()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.ctx.Done():
			return
		case e := <-ch:
			b, _ := json.Marshal(e)
			if _, err := io.WriteString(w, "data: "+string(b)+"\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

// spa — файлы фронта; неизвестный путь — index.html (маршруты страницы).
func spa(files fs.FS) http.Handler {
	srv := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(files, p); err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
			p = "index.html"
		}
		if p == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		srv.ServeHTTP(w, r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, errors.New("неверный запрос"))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": T(err.Error())})
}

func respond(w http.ResponseWriter, v any, err error) {
	switch {
	case errors.Is(err, errNoPairing), errors.Is(err, errNoFolder):
		fail(w, http.StatusNotFound, err)
	case err != nil:
		fail(w, http.StatusUnprocessableEntity, err)
	default:
		reply(w, v)
	}
}
