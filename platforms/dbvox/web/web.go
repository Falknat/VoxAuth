// Package web — JSON API просмотра базы для админки продукта: файл и коллекции, записи
// постранично с поиском и фильтром по полю, одна запись, проверка файла и уплотнение. Страницу
// делает сам продукт; вход и права — тоже он: обработчик ставится за его проверку админа.
//
//	mux.Handle("/admin/api/db/", adminOnly(http.StripPrefix("/admin/api/db", web.Handler(db, web.Options{Compact: true}))))
//
// Запросы (пути — после префикса):
//
//	GET  /                                          {file, stats}
//	GET  /records?coll=&after=&limit=&q=&field=&op=&value=   {records:[{key,size,value}], next, total}
//	GET  /record?coll=&key=                         {key, size, value}
//	GET  /check                                     отчёт проверки CRC (Report)
//	POST /compact                                   уплотнить; ответ — как GET / (только с Options.Compact)
//
// Секреты (Table.Secret) приходят как dbvox.Masked, если продукт не включил Options.Reveal.
// Ошибки — {"code", "message"} со статусом 400, 404 или 500.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"dbvox"
)

const (
	pageDefault = 100
	pageMax     = 500
)

// Options — что разрешено продукту.
type Options struct {
	// Compact — разрешить POST /compact: файл переписывается одними живыми записями, старые
	// версии (мусор) стираются. Выключено — просмотр только читает.
	Compact bool
	// Reveal — секретные поля (Table.Secret) как есть, а не dbvox.Masked; по ним тогда работают
	// поиск и фильтр. Решает продукт: включать, только если просмотр видит лишь владелец.
	Reveal bool
}

// Handler — API просмотра базы db.
func Handler(db *dbvox.DB, opt Options) http.Handler {
	h := &api{db: db, reveal: opt.Reveal}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.stats)
	mux.HandleFunc("GET /records", h.records)
	mux.HandleFunc("GET /record", h.record)
	mux.HandleFunc("GET /check", h.check)
	if opt.Compact {
		mux.HandleFunc("POST /compact", h.compact)
	}
	// после StripPrefix корень приходит пустым путём
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" {
			r.URL.Path = "/"
		}
		mux.ServeHTTP(w, r)
	})
}

type api struct {
	db     *dbvox.DB
	reveal bool
}

// Record — запись для таблицы: Value — JSON со скрытыми секретами, Size — байт в базе.
type Record struct {
	Key   string          `json:"key"`
	Size  int             `json:"size"`
	Value json.RawMessage `json:"value"`
}

func (h *api) info() map[string]any {
	return map[string]any{"file": filepath.Base(h.db.Path()), "stats": h.db.Stats()}
}

func (h *api) stats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.info())
}

func (h *api) compact(w http.ResponseWriter, r *http.Request) {
	if err := h.db.Compact(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.info())
}

func (h *api) check(w http.ResponseWriter, r *http.Request) {
	rep, err := dbvox.Check(h.db.Path())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (h *api) record(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	show := h.db.Show
	if h.reveal {
		show = h.db.ShowRaw
	}
	kv, err := show(q.Get("coll"), q.Get("key"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, Record{Key: kv.Key, Size: kv.Size, Value: kv.Val})
}

// records — страница коллекции. q — подстрока ключа или значения без учёта регистра;
// field/op/value — поле верхнего уровня (eq, prefix, contains). Оба — перебором по
// показываемым значениям.
func (h *api) records(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	coll := q.Get("coll")
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > pageMax {
		limit = pageDefault
	}
	var matches []func(string, []byte) bool
	if f, op, v := q.Get("field"), q.Get("op"), q.Get("value"); f != "" && v != "" {
		if op == "" {
			op = "eq"
		}
		if op != "eq" && op != "prefix" && op != "contains" {
			writeJSON(w, http.StatusBadRequest, apiErr{"bad_filter", "фильтр: eq, prefix или contains"})
			return
		}
		matches = append(matches, fieldMatch(f, op, v))
	}
	if needle := strings.ToLower(strings.TrimSpace(q.Get("q"))); needle != "" {
		nb := []byte(needle)
		matches = append(matches, func(key string, shown []byte) bool {
			return strings.Contains(strings.ToLower(key), needle) || bytes.Contains(bytes.ToLower(shown), nb)
		})
	}
	opts := dbvox.PageOptions{After: q.Get("after"), Limit: limit, Reveal: h.reveal}
	if len(matches) > 0 {
		opts.Match = func(key string, shown []byte) bool {
			for _, m := range matches {
				if !m(key, shown) {
					return false
				}
			}
			return true
		}
	}
	list, next, err := h.db.Page(coll, opts)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]Record, 0, len(list))
	for _, kv := range list {
		out = append(out, Record{Key: kv.Key, Size: kv.Size, Value: kv.Val})
	}
	writeJSON(w, http.StatusOK, map[string]any{"records": out, "next": next, "total": h.db.Len(coll)})
}

// fieldMatch — значение поля строкой: JSON-строка — без кавычек, остальное — как в JSON
// (42, true, null, объект целиком).
func fieldMatch(field, op, want string) func(string, []byte) bool {
	if op == "contains" {
		want = strings.ToLower(want)
	}
	return func(_ string, shown []byte) bool {
		var obj map[string]json.RawMessage
		if json.Unmarshal(shown, &obj) != nil {
			return false
		}
		raw, ok := obj[field]
		if !ok {
			return false
		}
		v := string(raw)
		var str string
		if json.Unmarshal(raw, &str) == nil {
			v = str
		}
		switch op {
		case "eq":
			return v == want
		case "prefix":
			return strings.HasPrefix(v, want)
		default:
			return strings.Contains(strings.ToLower(v), want)
		}
	}
}

type apiErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr — текст внутренних ошибок наружу не уходит: в нём бывают пути файлов.
func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, dbvox.ErrNotFound):
		writeJSON(w, http.StatusNotFound, apiErr{"not_found", "записи нет"})
	case errors.Is(err, dbvox.ErrReadOnly):
		writeJSON(w, http.StatusBadRequest, apiErr{"read_only", "база открыта только для чтения"})
	default:
		writeJSON(w, http.StatusInternalServerError, apiErr{"internal", "внутренняя ошибка"})
	}
}
