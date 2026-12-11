package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"dbvox/internal/storage"
)

// Свойства таблиц: номер (Serial), уникальность (Unique), индексы по полю (index.go), ленивая
// запись (Lazy), секреты (inspect.go). Объявляются в коде при старте приложения, рядом с
// таблицей:
//
//	NewTable[Order](d, "orders").Serial("id").Unique("customer.id", "number").Secret("card")
//
// Источник свойств — код, а не файл: новое свойство появляется при следующем запуске без
// миграции, индексы и ограничения строятся по уже лежащим записям. В файл пишется только то,
// что из записей не восстановить, — последний выданный номер (opSeq, format.go): по записям
// не узнать, что номер удалённой когда-то выдавали.
//
// Поле — путь через точку («customer.id»); «*» — любой ключ объекта или элемент массива;
// массив по пути — каждый элемент. Значение — строка как есть, число и bool — как в JSON;
// null, объект и отсутствующее поле — «нет значения» (в индекс не попадает, уникальность не
// проверяется — как NULL в SQL).
//
// Отвергнуто: схема в файле (каталог) — её пришлось бы мигрировать вместе с кодом, который её
// объявляет.

var ErrUnique = errors.New("dbvox: значение уже есть у другой записи")

// UniqueError — пакет нарушил Unique; errors.Is(err, ErrUnique) — true.
type UniqueError struct {
	Coll  string // коллекция
	Index string // поля ограничения через «+», как в Unique
	Value string // повторившееся значение; у составного — части через «+»
	Key   string // запись, у которой это значение уже есть
}

func (e *UniqueError) Error() string {
	return fmt.Sprintf("dbvox: %s.%s = %q уже есть у записи %s", e.Coll, e.Index, e.Value, e.Key)
}

func (e *UniqueError) Is(target error) bool { return target == ErrUnique }

// Kind — как индекс хранит значения поля.
type Kind int

const (
	Text    Kind = iota // строкой (Eq, Prefix, Gte, Lte)
	Numeric             // целым числом (int64): 2 раньше 10; не целое — не в индексе
	Trigram             // триграммы строки для поиска по подстроке (Like)
)

// IndexInfo — индекс для показа: Field пусто — индекс по функции (IndexFunc). Kind — "numeric"
// или "trigram"; пусто — текстовый.
type IndexInfo struct {
	Name    string `json:"name"`
	Field   string `json:"field,omitempty"`
	Numeric bool   `json:"numeric,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

// ---- значения полей ----

func splitPath(p string) []string { return strings.Split(p, ".") }

func decodeAny(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// fieldValues — значения поля path в разобранной записи v (правила — в начале файла).
func fieldValues(v any, path []string) []string {
	if len(path) == 0 {
		switch x := v.(type) {
		case string:
			return []string{x}
		case json.Number:
			return []string{x.String()}
		case bool:
			return []string{strconv.FormatBool(x)}
		case []any:
			var out []string
			for _, e := range x {
				out = append(out, fieldValues(e, nil)...)
			}
			return out
		}
		return nil
	}
	var out []string
	switch x := v.(type) {
	case map[string]any:
		if path[0] == "*" {
			for _, c := range x {
				out = append(out, fieldValues(c, path[1:])...)
			}
		} else if c, ok := x[path[0]]; ok {
			out = fieldValues(c, path[1:])
		}
	case []any:
		rest := path
		if path[0] == "*" {
			rest = path[1:]
		}
		for _, e := range x {
			out = append(out, fieldValues(e, rest)...)
		}
	}
	return out
}

// numKey — целое строкой, упорядоченной как числа: сдвиг на 2^63 и 16 hex-цифр (отрицательные
// раньше положительных). Не целое int64 — false.
func numKey(s string) (string, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%016x", uint64(n)^(1<<63)), true
}

// unNumKey — число из ключа numKey (для показа значений Numeric-индекса в Facet).
func unNumKey(k string) (int64, bool) {
	u, err := strconv.ParseUint(k, 16, 64)
	if err != nil {
		return 0, false
	}
	return int64(u ^ (1 << 63)), true
}

// fieldExtract — значения поля для индекса вида kind: Text — как есть, Numeric — ключом numKey
// (только целые), Trigram — триграммы каждого значения (для поиска по подстроке).
func fieldExtract(path []string, kind Kind) func([]byte) ([]string, error) {
	return func(raw []byte) ([]string, error) {
		v, err := decodeAny(raw)
		if err != nil {
			return nil, err
		}
		vs := fieldValues(v, path)
		switch kind {
		case Numeric:
			out := vs[:0]
			for _, s := range vs {
				if k, ok := numKey(s); ok {
					out = append(out, k)
				}
			}
			return out, nil
		case Trigram:
			set := map[string]struct{}{}
			for _, s := range vs {
				for _, g := range trigrams(s) {
					set[g] = struct{}{}
				}
			}
			out := make([]string, 0, len(set))
			for g := range set {
				out = append(out, g)
			}
			return out, nil
		default:
			return vs, nil
		}
	}
}

// normalize — строка для поиска: нижний регистр, пробелы по краям срезаны, внутренние схлопнуты
// в один. Регистр и лишние пробелы не должны влиять на совпадение.
func normalize(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// trigrams — триграммы нормализованной строки: слово обрамляется пробелами (двумя
// в начале, одним в конце), чтобы короткие слова и начала слов тоже попадали в индекс. Строка
// короче трёх значимых символов даёт только обрамляющие триграммы — поиск по ней идёт перебором
// кандидатов (queryTrigrams вернёт пусто). Руны, не байты: кириллица и юникод полноценно.
func trigrams(s string) []string {
	s = normalize(s)
	if s == "" {
		return nil
	}
	out := []string{}
	for _, word := range strings.Split(s, " ") {
		r := []rune("  " + word + " ")
		for i := 0; i+3 <= len(r); i++ {
			out = append(out, string(r[i:i+3]))
		}
	}
	return out
}

// queryTrigrams — триграммы поисковой строки без обрамления (ищем подстроку внутри значения, а
// не слово целиком). Меньше трёх рун — nil: по индексу не отобрать, нужен перебор кандидатов.
func queryTrigrams(s string) []string {
	s = normalize(s)
	r := []rune(s)
	if len(r) < 3 {
		return nil
	}
	out := make([]string, 0, len(r)-2)
	for i := 0; i+3 <= len(r); i++ {
		out = append(out, string(r[i:i+3]))
	}
	return out
}

// ---- Serial ----

// Serial — номер записей выдаёт база: InsertIn ставит в поле field (верхнего уровня, целое)
// следующий номер коллекции. Номера только растут и не переиспользуются (Tx.NextID). Запись
// с номером больше выданного (восстановление) поднимает номер коллекции сама.
// Поля в T нет или оно не целое — паника при сборке сервиса.
func (t Table[T]) Serial(field string) Table[T] {
	t, ok := t.jsonOnly("Serial(" + field + ")")
	if !ok {
		return t
	}
	if _, ok := serialIndex(reflect.TypeFor[T](), field); !ok {
		panic(fmt.Sprintf("dbvox %s: Serial(%q) — нет такого целого поля верхнего уровня", t.name, field))
	}
	t.db.setSerial(t.name, field)
	return t
}

// serialIndex — поле структуры с json-именем field и целым типом.
func serialIndex(rt reflect.Type, field string) ([]int, bool) {
	if rt.Kind() != reflect.Struct || strings.Contains(field, ".") {
		return nil, false
	}
	for i := range rt.NumField() {
		f := rt.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}
		if name != field || !f.IsExported() {
			continue
		}
		switch f.Type.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return f.Index, true
		}
		return nil, false
	}
	return nil, false
}

func (d *DB) setSerial(coll, field string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.serial == nil {
		d.serial = map[string]string{}
	}
	d.serial[coll] = field
	// записи, сделанные до Serial: следующий номер — после наибольшего из них. В файл номер
	// попадёт со следующим пакетом этой коллекции.
	var top uint64
	if c := d.index[coll]; c != nil && d.f != nil {
		for _, e := range c.m {
			if raw, err := d.read(e); err == nil {
				top = max(top, serialValue(raw, field))
			}
		}
	}
	d.seqMu.Lock()
	d.next[coll] = max(d.next[coll], top)
	d.seqMu.Unlock()
}

// serialValue — номер из поля field записи; нет или не целое ≥ 0 — 0.
func serialValue(raw []byte, field string) uint64 {
	v, err := decodeAny(raw)
	if err != nil {
		return 0
	}
	for _, s := range fieldValues(v, []string{field}) {
		if n, err := strconv.ParseUint(s, 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func (d *DB) serialOf(coll string) string {
	if d == nil {
		return ""
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.serial[coll]
}

// insertIn — новая запись в пакете tx: номер выдаёт база (Serial), ставит его в поле v и пишет
// запись под ключом key; key пусто — ключ из поля Key, а без Key — номер. Возвращает номер;
// таблица без
// Serial — ошибка пакета.
func (t Table[T]) insertIn(tx *Tx, key string, v *T) uint64 {
	field := t.db.serialOf(t.name)
	idx, ok := serialIndex(reflect.TypeFor[T](), field)
	if field == "" || !ok {
		tx.fail(fmt.Errorf("dbvox %s: у таблицы нет Serial", t.name))
		return 0
	}
	n := tx.NextID(t.name)
	if n == 0 {
		return 0
	}
	f := reflect.ValueOf(v).Elem().FieldByIndex(idx)
	if f.CanInt() {
		f.SetInt(int64(n))
	} else {
		f.SetUint(n)
	}
	switch {
	case key != "":
	case t.key != "":
		key = t.keyOf(*v)
	default:
		key = strconv.FormatUint(n, 10)
	}
	t.putIn(tx, key, *v)
	return n
}

// seqOps — операции номеров пакета: выданные и поднятые (seqs) и номера из полей Serial
// записываемых значений. Только больше записанного. Вызывающий держит d.mu.
func (d *DB) seqOps(ops []storage.Op, seqs map[string]uint64) []storage.Op {
	want := maps.Clone(seqs)
	for _, o := range ops {
		field := d.serial[o.Coll]
		if o.Kind != storage.OpPut || field == "" {
			continue
		}
		if n := serialValue(o.Val, field); n > want[o.Coll] {
			if want == nil {
				want = map[string]uint64{}
			}
			want[o.Coll] = n
		}
	}
	var out []storage.Op
	for _, coll := range slices.Sorted(maps.Keys(want)) {
		if n := want[coll]; n > d.seqs[coll] {
			out = append(out, storage.SeqOp(coll, n))
		}
	}
	return out
}

// ---- Unique ----

// uniqueIndex — ограничение «значения полей fields не повторяются у разных записей». Полей
// несколько — уникален набор (как UNIQUE (a, b)). Вызывающий держит d.mu.
type uniqueIndex struct {
	fields []string
	paths  [][]string
	byVal  map[string]string   // значение → ключ записи
	byKey  map[string][]string // ключ записи → его значения
	mem    int64               // оценка памяти для Stats
}

// tupleSep — разделитель полей в значении составного ограничения.
const tupleSep = "\x1f"

func (u *uniqueIndex) name() string { return strings.Join(u.fields, "+") }

// values — значения записи; у какого-то поля значения нет — ограничение её не касается.
// Поля с общим массивом в корне («owners.user_id» + «owners.number_profile») — пары из одного
// элемента, не декартово произведение: иначе владельцы (1,5) и (2,3) дали бы ложный повтор (1,3).
func (u *uniqueIndex) values(raw []byte) []string {
	v, err := decodeAny(raw)
	if err != nil {
		return nil
	}
	if out, ok := u.zipArray(v); ok {
		return out
	}
	tuples := []string{""}
	for i, p := range u.paths {
		vs := fieldValues(v, p)
		if len(vs) == 0 {
			return nil
		}
		next := make([]string, 0, len(tuples)*len(vs))
		for _, t := range tuples {
			for _, x := range vs {
				if i > 0 {
					x = t + tupleSep + x
				}
				next = append(next, x)
			}
		}
		tuples = next
	}
	slices.Sort(tuples)
	return slices.Compact(tuples)
}

// zipArray — составное ограничение по полям одного элемента массива. false — обычное
// декартово (скаляры или разные корни). Нет значения у поля элемента — элемент как NULL.
func (u *uniqueIndex) zipArray(v any) ([]string, bool) {
	if len(u.paths) < 2 {
		return nil, false
	}
	head := u.paths[0][0]
	if head == "" || head == "*" {
		return nil, false
	}
	for _, p := range u.paths {
		if len(p) < 2 || p[0] != head {
			return nil, false
		}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	arr, ok := obj[head].([]any)
	if !ok {
		return nil, false
	}
	var out []string
	for _, e := range arr {
		parts := make([]string, 0, len(u.paths))
		skip := false
		for _, p := range u.paths {
			vs := fieldValues(e, p[1:])
			if len(vs) == 0 {
				skip = true
				break
			}
			if len(vs) != 1 {
				return nil, false
			}
			parts = append(parts, vs[0])
		}
		if skip {
			continue
		}
		out = append(out, strings.Join(parts, tupleSep))
	}
	slices.Sort(out)
	return slices.Compact(out), true
}

func (u *uniqueIndex) remove(key string) {
	vs, ok := u.byKey[key]
	if !ok {
		return
	}
	u.mem -= memEntry + int64(len(key)) + memRef*int64(len(vs))
	for _, v := range vs {
		if u.byVal[v] == key {
			delete(u.byVal, v)
			u.mem -= memEntry + int64(len(v)) + memRef
		}
	}
	delete(u.byKey, key)
}

// add — без проверки: проверено в checkUnique (или это сборка по готовым данным).
func (u *uniqueIndex) add(key string, raw []byte) {
	vs := u.values(raw)
	if len(vs) == 0 {
		return
	}
	u.byKey[key] = vs
	u.mem += memEntry + int64(len(key)) + memRef*int64(len(vs))
	for _, v := range vs {
		if _, had := u.byVal[v]; !had {
			u.mem += memEntry + int64(len(v)) + memRef
		}
		u.byVal[v] = key
	}
}

// Unique — значения полей fields не повторяются у разных записей таблицы: пакет с повтором
// отклоняется целиком (ErrUnique), на диск ничего не пишется. Сравнение — точное (логины
// хранить в одном регистре). Уже лежащие в базе повторы не удаляются — в журнал.
func (t Table[T]) Unique(fields ...string) Table[T] {
	t, ok := t.jsonOnly("Unique")
	if !ok {
		return t
	}
	t.db.addUnique(t.name, fields)
	return t
}

func (d *DB) addUnique(coll string, fields []string) {
	if d == nil || len(fields) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	u := &uniqueIndex{fields: fields, byVal: map[string]string{}, byKey: map[string][]string{}}
	for _, f := range fields {
		u.paths = append(u.paths, splitPath(f))
	}
	if c := d.index[coll]; c != nil && d.f != nil {
		for _, key := range c.sorted() {
			raw, err := d.read(c.m[key])
			if err != nil {
				d.log.Error("база: не удалось построить ограничение", "база", d.name(), "коллекция", coll, "поля", u.name(), "ошибка", err)
				continue
			}
			for _, v := range u.values(raw) {
				if other, ok := u.byVal[v]; ok {
					d.log.Error("база: в записях уже есть повтор уникального поля", "база", d.name(), "коллекция", coll,
						"поля", u.name(), "ключи", other+", "+key)
				}
			}
			u.add(key, raw)
		}
	}
	if d.uniq == nil {
		d.uniq = map[string][]*uniqueIndex{}
	}
	d.uniq[coll] = append(d.uniq[coll], u)
}

// checkUnique — после пакета Unique не нарушен. Проверяется итог пакета, а не каждая операция
// (отложенная проверка): обмен значениями двух записей одним пакетом — законен.
// Вызывающий держит d.mu.
func (d *DB) checkUnique(ops []storage.Op) error {
	// коллекция → ключ → последняя операция пакета с ним
	var last map[string]map[string]int
	for i, o := range ops {
		if len(d.uniq[o.Coll]) == 0 {
			continue
		}
		if last == nil {
			last = map[string]map[string]int{}
		}
		if last[o.Coll] == nil {
			last[o.Coll] = map[string]int{}
		}
		last[o.Coll][o.Key] = i
	}
	for _, coll := range slices.Sorted(maps.Keys(last)) {
		touched := last[coll]
		for _, u := range d.uniq[coll] {
			taken := map[string]string{}
			for _, key := range slices.Sorted(maps.Keys(touched)) {
				o := ops[touched[key]]
				if o.Kind != storage.OpPut {
					continue
				}
				for _, v := range u.values(o.Val) {
					other, ok := taken[v]
					if !ok {
						if k, has := u.byVal[v]; has {
							if _, mine := touched[k]; !mine {
								other, ok = k, true
							}
						}
					}
					if ok && other != key {
						return &UniqueError{Coll: coll, Index: u.name(), Value: strings.ReplaceAll(v, tupleSep, "+"), Key: other}
					}
					taken[v] = key
				}
			}
		}
	}
	return nil
}

// ---- Lazy ----

// Lazy — таблица пишется без fsync на каждый пакет (DB.Lazy): частые записи, потерять долю
// секунды после сбоя не страшно (сессии, «последний раз в сети»).
func (t Table[T]) Lazy() Table[T] {
	t.db.Lazy(t.name)
	return t
}

// ---- для показа ----

// knownLocked — коллекции с записями, номером или объявленными свойствами, по имени.
// Вызывающий держит d.mu.
func (d *DB) knownLocked() []string {
	set := map[string]struct{}{}
	for _, c := range d.userCollsLocked() {
		set[c] = struct{}{}
	}
	for c := range d.seqs {
		set[c] = struct{}{}
	}
	for c := range d.serial {
		set[c] = struct{}{}
	}
	for c := range d.pk {
		set[c] = struct{}{}
	}
	for c := range d.idx {
		set[c] = struct{}{}
	}
	for c := range d.uniq {
		set[c] = struct{}{}
	}
	for c := range d.lazy {
		set[c] = struct{}{}
	}
	for k := range d.secrets {
		set[k.coll] = struct{}{}
	}
	return slices.Sorted(maps.Keys(set))
}

// schemaLocked — свойства коллекции (без числа записей). Вызывающий держит d.mu.
func (d *DB) schemaLocked(coll string) CollStats {
	cs := CollStats{Name: coll, Indexes: []IndexInfo{}, Serial: d.serial[coll], Lazy: d.lazy[coll],
		Key: d.pk[coll].field, KeyNumeric: d.pk[coll].numeric}
	d.seqMu.Lock()
	cs.Seq = max(d.seqs[coll], d.next[coll])
	d.seqMu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(d.idx[coll])) {
		ix := d.idx[coll][name]
		info := IndexInfo{Name: name, Field: ix.field}
		switch ix.kind {
		case Numeric:
			info.Numeric, info.Kind = true, "numeric"
		case Trigram:
			info.Kind = "trigram"
		}
		cs.Indexes = append(cs.Indexes, info)
	}
	for _, u := range d.uniq[coll] {
		cs.Unique = append(cs.Unique, u.name())
	}
	for k, paths := range d.secrets {
		if k.coll != coll {
			continue
		}
		for _, p := range paths {
			s := strings.Join(p, ".")
			if k.key != "" {
				s = k.key + ": " + s
			}
			cs.Secrets = append(cs.Secrets, s)
		}
	}
	slices.Sort(cs.Secrets)
	return cs
}
