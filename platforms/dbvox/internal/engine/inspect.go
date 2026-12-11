package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

// Просмотр базы в админке: постраничное чтение и скрытие секретов. Секреты скрываются здесь,
// на сервере: хэши паролей, ключи и токены не уходят в браузер даже тому, у кого есть право
// на просмотр базы.

// Masked — чем заменяется значение секретного поля при показе.
const Masked = "••••"

// secretKey — где объявлен секрет: key пусто — для всех записей коллекции.
type secretKey struct{ coll, key string }

func (d *DB) addSecret(coll, key string, paths []string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.secrets == nil {
		d.secrets = map[secretKey][][]string{}
	}
	k := secretKey{coll, key}
	for _, p := range paths {
		d.secrets[k] = append(d.secrets[k], strings.Split(p, "."))
	}
}

// Secret объявляет секретные поля записей таблицы — просмотр базы покажет их как Masked.
// path — поле через точку («relay.password»); «*» — любой ключ объекта или элемент массива
// («accounts.*.key»). Пустые и отсутствующие поля показываются как есть: видно, что пароля
// нет. Таблица без базы (конструкторы в тестах) — ничего.
func (t Table[T]) Secret(paths ...string) Table[T] {
	t, ok := t.jsonOnly("Secret")
	if !ok {
		return t
	}
	t.db.addSecret(t.name, "", paths)
	return t
}

// Secret — то же для одиночной записи.
func (v Value[T]) Secret(paths ...string) Value[T] {
	v.db.addSecret(v.coll, v.key, paths)
	return v
}

// Path — файл базы.
func (d *DB) Path() string { return d.path }

// KV — запись для показа: Val — с секретами, заменёнными на Masked; Size — размер
// значения в базе.
type KV struct {
	Key  string
	Val  json.RawMessage
	Size int
}

// PageOptions — что показать в Page.
type PageOptions struct {
	Filter  *Filter // условия (nil — все записи)
	OrderBy string  // поле порядка; пусто — по ключу
	Desc    bool    // по убыванию
	After   string  // курсор: ключ последней записи прошлой страницы
	Limit   int     // записей на странице; 0 — 50
	// Match — доп. фильтр по ключу и показываемому значению (со скрытыми секретами): искать по
	// скрытым секретам нельзя. nil — все.
	Match func(key string, shown []byte) bool
	// Reveal — секреты как есть, без Masked: решает продукт (свой просмотр для владельца).
	Reveal bool
}

// Page — страница записей коллекции для показа (просмотр базы в админке): значения с
// секретами, заменёнными на Masked. next — курсор следующей страницы; пусто — дальше нет.
func (d *DB) Page(coll string, p PageOptions) (list []KV, next string, err error) {
	if p.Limit <= 0 {
		p.Limit = 50
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.f == nil {
		return nil, "", ErrClosed
	}
	c := d.index[coll]
	if c == nil {
		return nil, "", nil
	}
	keys, err := d.selectLocked(coll, p.Filter)
	if err == nil {
		keys, err = d.sortLocked(coll, keys, p.OrderBy, p.Desc)
	}
	if err != nil {
		return nil, "", err
	}
	keys = pageKeys(keys, p.After, 0, 0, p.OrderBy == "" && !p.Desc, c.compare())
	for _, k := range keys {
		raw, err := d.read(c.m[k])
		if err != nil {
			return nil, "", err
		}
		shown := d.maskLocked(coll, k, raw)
		if p.Match != nil && !p.Match(k, shown) {
			continue
		}
		if len(list) == p.Limit {
			return list, list[len(list)-1].Key, nil
		}
		list = append(list, KV{Key: k, Val: shown, Size: len(raw)})
	}
	return list, "", nil
}

// Show — одна запись для показа; нет — ErrNotFound.
func (d *DB) Show(coll, key string) (KV, error) { return d.show(coll, key, false) }

// ShowRaw — как Show, но секреты как есть.
func (d *DB) ShowRaw(coll, key string) (KV, error) { return d.show(coll, key, true) }

func (d *DB) show(coll, key string, reveal bool) (KV, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.f == nil {
		return KV{}, ErrClosed
	}
	e, ok := d.get(coll, key)
	if !ok {
		return KV{}, ErrNotFound
	}
	raw, err := d.read(e)
	if err != nil {
		return KV{}, err
	}
	if reveal && json.Valid(raw) {
		return KV{Key: key, Val: raw, Size: len(raw)}, nil
	}
	return KV{Key: key, Val: d.maskLocked(coll, key, raw), Size: len(raw)}, nil
}

// maskLocked — значение для показа. Порядок полей верхнего уровня сохраняется (в админке это
// порядок колонок); у вложенных объектов с секретами ключи идут по алфавиту. Значение — не
// JSON: вместо него строка-пометка, сырые байты в браузер не отдаются. Вызывающий держит d.mu.
func (d *DB) maskLocked(coll, key string, raw []byte) json.RawMessage {
	if !json.Valid(raw) {
		return json.RawMessage(`"(не JSON)"`)
	}
	paths := append(slices.Clone(d.secrets[secretKey{coll, ""}]), d.secrets[secretKey{coll, key}]...)
	if len(paths) == 0 {
		return raw
	}
	fields, ok := objectFields(raw)
	if !ok {
		return raw
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		name, _ := json.Marshal(f.name)
		b.Write(name)
		b.WriteByte(':')
		b.Write(maskField(f.name, f.val, paths))
	}
	b.WriteByte('}')
	return b.Bytes()
}

type field struct {
	name string
	val  json.RawMessage
}

// objectFields — поля объекта верхнего уровня по порядку; false — значение не объект.
func objectFields(raw []byte) ([]field, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []field
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, false
		}
		name, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, false
		}
		out = append(out, field{name, v})
	}
	return out, true
}

// maskField — поле верхнего уровня name с применёнными путями, что к нему относятся.
func maskField(name string, val json.RawMessage, paths [][]string) json.RawMessage {
	var sub [][]string
	for _, p := range paths {
		if p[0] == name || p[0] == "*" {
			sub = append(sub, p[1:])
		}
	}
	if len(sub) == 0 {
		return val
	}
	dec := json.NewDecoder(bytes.NewReader(val))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return val
	}
	for _, p := range sub {
		v = maskPath(v, p)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`"` + Masked + `"`)
	}
	return b
}

func maskPath(v any, path []string) any {
	if len(path) == 0 {
		if empty(v) {
			return v
		}
		return Masked
	}
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if path[0] == "*" || path[0] == k {
				x[k] = maskPath(c, path[1:])
			}
		}
	case []any:
		if path[0] == "*" {
			for i := range x {
				x[i] = maskPath(x[i], path[1:])
			}
		}
	}
	return v
}

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}
