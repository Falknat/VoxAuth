package core

import (
	"bytes"
	"net/http"
)

// route — префикс адресов и обработчик из Window.Serve.
type route struct {
	prefix  string
	handler http.Handler
}

// bestRoute — обработчик с самым длинным подходящим префиксом.
func bestRoute(routes []route, url string) http.Handler {
	var best route
	for _, r := range routes {
		if len(url) >= len(r.prefix) && url[:len(r.prefix)] == r.prefix && len(r.prefix) > len(best.prefix) {
			best = r
		}
	}
	return best.handler
}

// serveRecorded выполняет обработчик и отдаёт записанный ответ. Паника
// обработчика — ответ 500.
func serveRecorded(h http.Handler, r *http.Request) *recorder {
	rec := &recorder{header: http.Header{}, status: http.StatusOK}
	func() {
		defer func() {
			if recover() != nil {
				rec.header = http.Header{}
				rec.body.Reset()
				rec.status = http.StatusInternalServerError
			}
		}()
		h.ServeHTTP(rec, r)
	}()
	if rec.header.Get("Content-Type") == "" && rec.body.Len() > 0 {
		rec.header.Set("Content-Type", http.DetectContentType(rec.body.Bytes()))
	}
	return rec
}

// recorder — ответ обработчика целиком в памяти: движку он нужен готовым.
type recorder struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}
	r.wroteHeader = true
	r.status = status
}

func (r *recorder) Write(p []byte) (int, error) {
	r.wroteHeader = true
	return r.body.Write(p)
}
