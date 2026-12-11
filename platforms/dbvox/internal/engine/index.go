package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"dbvox/internal/storage"
)

// Вторичные индексы коллекций: «значение поля → ключи записей», в памяти.
//
// Объявляются у таблицы при сборке сервиса: по полю (Table.Index, путь — как в schema.go) или
// по функции (Table.IndexFunc). Строятся сразу по записям, что уже лежат в базе, и дальше
// обновляются в commit — в том же пакете, что и сама запись: рассинхрона индекса с данными
// нет. В файле базы индексов нет (производные данные): новый индекс появляется при следующем
// запуске без миграции.
//
// Запрос — типизированный (Query), не текстовый: поля и операции — только объявленные.
// Значения сравниваются строками; у индекса Numeric — как целые числа (2 раньше 10), значение
// условия разбирается числом. Порядок выборки — по ключу или по индексу (OrderBy).
//
// Ключи записей значения индекса хранятся отсортированным срезом (а не map): у наших ключей
// (номер строкой/numKey) строковый порядок совпадает с порядком по номеру, поэтому пересечение
// условий, порядок и курсор делаются слиянием срезов (merge) без сортировки всего результата на
// каждую страницу. Отвергнуто: держать map и
// сортировать срез на каждый запрос — на миллионах записей это полный проход ради страницы.
//
// Trigram-индекс даёт быстрый поиск по подстроке (Like): значение режется на
// триграммы, Like берёт кандидатов по триграммам запроса и доверяет их проверкой подстроки.

// Op — операция условия запроса.
type Op int

const (
	Eq     Op = iota // значение равно
	Prefix           // значение начинается с
	Gte              // значение ≥ (строкой: даты RFC 3339 и числа одной длины сравниваются верно)
	Lte              // значение ≤
	Like             // значение содержит подстроку (только Trigram-индекс)
	In               // значение — любое из Cond.Values (объединение; как SQL IN)
)

// Cond — условие: индекс коллекции, операция, значение. Values (при Op=In) — набор значений,
// запись подходит под любое из них (как SQL IN): объединение.
type Cond struct {
	Index  string
	Op     Op
	Value  string
	Values []string
}

// Order — порядок выборки: по индексу Index (пусто — по ключу), Desc — по убыванию. Записи без
// значения в индексе — в конце, по ключу (как NULLS LAST).
type Order struct {
	Index string
	Desc  bool
}

var ErrNoIndex = errors.New("dbvox: у коллекции нет такого индекса")

// secIndex — один индекс. Вызывающий держит d.mu (запись — Lock; чтение — RLock, sortMu —
// для ленивой сортировки значений при нескольких читателях). field — путь поля (пусто —
// индекс по функции); kind — вид хранения значений.
//
// byVal: значение → ключи записей отсортированным срезом (ключи вставляются и удаляются
// двоичным поиском). Срез, а не map: по нему делаются merge-пересечение, порядок и счётчик без
// сортировки результата целиком на каждый запрос.
type secIndex struct {
	log     *slog.Logger
	field   string
	kind    Kind
	extract func(val []byte) ([]string, error)
	// source — исходные строки записи для Trigram-индекса (подтверждение подстроки: триграммы
	// допускают ложные совпадения). У индекса по полю — значения поля; по функции — что дала fn.
	source func(val []byte) []string
	byKey  map[string][]string // ключ записи → его значения (для замены и удаления)
	byVal  map[string][]string // значение → ключи записей, по возрастанию
	sortMu sync.Mutex
	sorted []string              // значения по возрастанию; nil — пересобрать при запросе
	mem    int64                 // оценка памяти индекса для Stats
	cmp    func(a, b string) int // порядок ключей записей (key.go); nil — строковый
}

func (ix *secIndex) compare() func(a, b string) int {
	if ix.cmp == nil {
		return strings.Compare
	}
	return ix.cmp
}

// setCmp — сменить порядок ключей записей: срезы значений пересортировываются.
func (ix *secIndex) setCmp(cmp func(a, b string) int) {
	ix.cmp = cmp
	for _, ks := range ix.byVal {
		slices.SortFunc(ks, cmp)
	}
}

func newSecIndex(log *slog.Logger, field string, kind Kind, extract func([]byte) ([]string, error)) *secIndex {
	return &secIndex{log: log, field: field, kind: kind, extract: extract, byKey: map[string][]string{}, byVal: map[string][]string{}}
}

// add — запись в индекс. Значение не разобралось — запись в индекс не попадает (в журнал):
// индекс по битой записи хуже, чем её отсутствие в выборке.
func (ix *secIndex) add(key string, val []byte) {
	vs, err := ix.extract(val)
	if err != nil {
		ix.log.Warn("база: запись не попала в индекс", "ключ", key, "ошибка", err)
		return
	}
	slices.Sort(vs)
	vs = slices.Compact(vs)
	if len(vs) == 0 {
		return
	}
	ix.byKey[key] = vs
	ix.mem += memEntry + int64(len(key)) + memRef*int64(len(vs))
	for _, v := range vs {
		keys, had := ix.byVal[v]
		if !had {
			ix.sorted = nil
			ix.mem += memEntry + int64(len(v))
		}
		i, found := slices.BinarySearchFunc(keys, key, ix.compare())
		if !found {
			ix.byVal[v] = slices.Insert(keys, i, key)
			ix.mem += memRef
		}
	}
}

func (ix *secIndex) remove(key string) {
	vs, ok := ix.byKey[key]
	if !ok {
		return
	}
	ix.mem -= memEntry + int64(len(key)) + memRef*int64(len(vs))
	for _, v := range vs {
		keys := ix.byVal[v]
		if i, found := slices.BinarySearchFunc(keys, key, ix.compare()); found {
			keys = slices.Delete(keys, i, i+1)
			ix.mem -= memRef
		}
		if len(keys) == 0 {
			delete(ix.byVal, v)
			ix.sorted = nil
			ix.mem -= memEntry + int64(len(v))
		} else {
			ix.byVal[v] = keys
		}
	}
	delete(ix.byKey, key)
}

func (ix *secIndex) values() []string {
	ix.sortMu.Lock()
	defer ix.sortMu.Unlock()
	if ix.sorted == nil {
		ix.sorted = slices.Sorted(maps.Keys(ix.byVal))
	}
	return ix.sorted
}

// match — ключи записей под условием, по возрастанию. Numeric: значение — целое (иначе nil),
// Prefix не применим. Like — только на Trigram-индексе.
func (ix *secIndex) match(op Op, value string) []string {
	if op == Like {
		return ix.like(value)
	}
	if ix.kind == Numeric {
		k, ok := numKey(value)
		if !ok || op == Prefix {
			return nil
		}
		value = k
	}
	if op == Eq {
		return ix.byVal[value]
	}
	vals := ix.values()
	var sets [][]string
	add := func(v string) {
		if ks := ix.byVal[v]; len(ks) > 0 {
			sets = append(sets, ks)
		}
	}
	switch op {
	case Prefix:
		i, _ := slices.BinarySearch(vals, value)
		for ; i < len(vals) && strings.HasPrefix(vals[i], value); i++ {
			add(vals[i])
		}
	case Gte:
		i, _ := slices.BinarySearch(vals, value)
		for ; i < len(vals); i++ {
			add(vals[i])
		}
	case Lte:
		for _, v := range vals {
			if v > value {
				break
			}
			add(v)
		}
	}
	return mergeUnion(sets, ix.compare())
}

// like — ключи записей, значение которых содержит подстроку value. Trigram: пересечение ключей
// по триграммам запроса даёт кандидатов. Проверку подстроки должен сделать
// вызывающий (чтение значения) — триграммы допускают ложные совпадения; движок возвращает
// кандидатов. Запрос короче триграммы — кандидаты по подстроке в значениях индекса (редко и
// только по короткому запросу).
func (ix *secIndex) like(value string) []string {
	grams := queryTrigrams(value)
	if len(grams) == 0 {
		// короткий запрос: перебрать значения индекса, найти содержащие подстроку
		sub := normalize(value)
		var sets [][]string
		for _, v := range ix.values() {
			if strings.Contains(v, sub) {
				sets = append(sets, ix.byVal[v])
			}
		}
		return mergeUnion(sets, ix.compare())
	}
	sets := make([][]string, 0, len(grams))
	for _, g := range grams {
		ks := ix.byVal[g]
		if len(ks) == 0 {
			return nil // ни одной записи с такой триграммой — совпадений нет
		}
		sets = append(sets, ks)
	}
	return mergeIntersect(sets, ix.compare())
}

func (d *DB) addIndex(coll, name, field string, kind Kind, extract func([]byte) ([]string, error)) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ix := newSecIndex(d.log, field, kind, extract)
	ix.cmp = d.keyCmp(coll)
	if pk, ok := d.pk[coll]; ok && field == pk.field && kind != Trigram {
		d.log.Warn("база: индекс по полю Key лишний — условия и порядок по ключу идут без него", "база", d.name(), "коллекция", coll, "индекс", name)
	}
	if c := d.index[coll]; c != nil && d.f != nil {
		for key, e := range c.m {
			val, err := d.read(e)
			if err != nil {
				d.log.Error("база: не удалось построить индекс", "база", d.name(), "коллекция", coll, "индекс", name, "ошибка", err)
				continue
			}
			ix.add(key, val)
		}
	}
	if d.idx == nil {
		d.idx = map[string]map[string]*secIndex{}
	}
	if d.idx[coll] == nil {
		d.idx[coll] = map[string]*secIndex{}
	}
	d.idx[coll][name] = ix
}

// indexApply — операция в индексах и ограничениях коллекции. Вызывающий держит d.mu на запись.
func (d *DB) indexApply(kind byte, coll, key string, val []byte) {
	for _, ix := range d.idx[coll] {
		ix.remove(key)
		if kind == storage.OpPut {
			ix.add(key, val)
		}
	}
	for _, u := range d.uniq[coll] {
		u.remove(key)
		if kind == storage.OpPut {
			u.add(key, val)
		}
	}
}

// Indexes — индексы коллекции по имени.
func (d *DB) Indexes(coll string) []IndexInfo {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.schemaLocked(coll).Indexes
}

// keysWhere — ключи записей коллекции под всеми условиями, по возрастанию. Без условий — все.
// Условия Like на Trigram-индексе дают кандидатов: подстрока проверяется по значению записи
// (триграммы допускают ложные совпадения). Вызывающий держит d.mu.
func (d *DB) keysWhere(coll string, conds []Cond) ([]string, error) {
	if len(conds) == 0 {
		if c := d.index[coll]; c != nil {
			return c.sorted(), nil
		}
		return nil, nil
	}
	sets := make([][]string, 0, len(conds))
	var recheck []Cond // Like: подтвердить подстроку в самой записи
	for _, c := range conds {
		ix := d.idx[coll][c.Index]
		if ix == nil {
			return nil, fmt.Errorf("%w: %s.%s", ErrNoIndex, coll, c.Index)
		}
		var ks []string
		if c.Op == In {
			sets := make([][]string, 0, len(c.Values))
			for _, v := range c.Values {
				if m := ix.match(Eq, v); len(m) > 0 {
					sets = append(sets, m)
				}
			}
			ks = mergeUnion(sets, d.keyCmp(coll))
		} else {
			ks = ix.match(c.Op, c.Value)
		}
		if len(ks) == 0 {
			return nil, nil // пустое условие обнуляет пересечение
		}
		sets = append(sets, ks)
		if c.Op == Like && ix.kind == Trigram {
			recheck = append(recheck, c)
		}
	}
	out := mergeIntersect(sets, d.keyCmp(coll))
	if len(recheck) == 0 || len(out) == 0 {
		return out, nil
	}
	return d.confirmLike(coll, out, recheck)
}

// confirmLike — оставить ключи, чьи значения действительно содержат подстроки условий Like
// (триграммный индекс даёт лишь кандидатов). Исходные строки берутся через ix.source.
// Вызывающий держит d.mu.
func (d *DB) confirmLike(coll string, keys []string, conds []Cond) ([]string, error) {
	srcs := make([]func([]byte) []string, len(conds))
	subs := make([]string, len(conds))
	for i, c := range conds {
		srcs[i] = d.idx[coll][c.Index].source
		subs[i] = normalize(c.Value)
	}
	c := d.index[coll]
	out := make([]string, 0, len(keys)) // не alias keys: может быть внутренний срез индекса
	for _, k := range keys {
		e, ok := c.m[k]
		if !ok {
			continue
		}
		raw, err := d.read(e)
		if err != nil {
			return nil, err
		}
		ok = true
		for i := range conds {
			if srcs[i] == nil || !containsAny(srcs[i](raw), subs[i]) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, k)
		}
	}
	return out, nil
}

// containsAny — хоть одно значение содержит подстроку sub (нормализованную).
func containsAny(vals []string, sub string) bool {
	for _, s := range vals {
		if strings.Contains(normalize(s), sub) {
			return true
		}
	}
	return false
}

// mergeUnion — объединение отсортированных срезов ключей, по возрастанию, без дублей.
func mergeUnion(sets [][]string, cmp func(a, b string) int) []string {
	switch len(sets) {
	case 0:
		return nil
	case 1:
		return sets[0]
	}
	seen := map[string]struct{}{}
	var out []string
	for _, s := range sets {
		for _, k := range s {
			if _, dup := seen[k]; !dup {
				seen[k] = struct{}{}
				out = append(out, k)
			}
		}
	}
	slices.SortFunc(out, cmp)
	return out
}

// mergeIntersect — пересечение отсортированных срезов: идём по самому короткому, ключ берём,
// если он есть во всех остальных (двоичный поиск). Результат — по возрастанию. На миллионах
// записей узкое условие задаёт потолок, а не полный проход коллекции.
func mergeIntersect(sets [][]string, cmp func(a, b string) int) []string {
	switch len(sets) {
	case 0:
		return nil
	case 1:
		return sets[0]
	}
	slices.SortFunc(sets, func(a, b []string) int { return len(a) - len(b) })
	short, rest := sets[0], sets[1:]
	out := make([]string, 0, len(short))
	for _, k := range short {
		in := true
		for _, s := range rest {
			if _, found := slices.BinarySearchFunc(s, k, cmp); !found {
				in = false
				break
			}
		}
		if in {
			out = append(out, k)
		}
	}
	return out
}

// orderLocked — ключи keys (по возрастанию) в порядке o. Порядок по ключу — keys как есть
// (не менять: это может быть внутренний срез коллекции). По индексу: обход значений индекса в
// нужную сторону, внутри каждого — ключи keys в порядке (ключи значения уже отсортированы, так
// что вторичный ключ «значение, затем номер» выходит сам). Вызывающий держит d.mu.
func (d *DB) orderLocked(coll string, keys []string, o Order) ([]string, error) {
	if o.Index == "" {
		if !o.Desc {
			return keys, nil
		}
		out := slices.Clone(keys)
		slices.Reverse(out)
		return out, nil
	}
	ix := d.idx[coll][o.Index]
	if ix == nil {
		return nil, fmt.Errorf("%w: %s.%s", ErrNoIndex, coll, o.Index)
	}
	in := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		in[k] = struct{}{}
	}
	out := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	visit := func(v string) {
		ks := ix.byVal[v] // уже по возрастанию
		if o.Desc {
			for i := len(ks) - 1; i >= 0; i-- {
				if _, want := in[ks[i]]; want {
					if _, dup := seen[ks[i]]; !dup {
						seen[ks[i]] = struct{}{}
						out = append(out, ks[i])
					}
				}
			}
			return
		}
		for _, k := range ks {
			if _, want := in[k]; want {
				if _, dup := seen[k]; !dup {
					seen[k] = struct{}{}
					out = append(out, k)
				}
			}
		}
	}
	vals := ix.values()
	if o.Desc {
		for i := len(vals) - 1; i >= 0; i-- {
			visit(vals[i])
		}
	} else {
		for _, v := range vals {
			visit(v)
		}
	}
	// записи без значения в индексе — в конце, по ключу (как NULLS LAST)
	for _, k := range keys {
		if _, ok := seen[k]; !ok {
			out = append(out, k)
		}
	}
	return out, nil
}

// searchSuffix — имя Trigram-индекса поля рядом с обычным индексом того же поля.
const searchSuffix = ":search"

// Index — индекс по полю field (путь через точку, как в Unique): ускоряет условия и порядок
// по полю. Вид — по типу поля в T: целые числа сравниваются как числа (2 раньше 10), остальное —
// строками. Строится сразу по записям в базе. Объявлять при старте, до первых запросов.
// Условия по полю без индекса тоже работают — перебором записей.
func (t Table[T]) Index(field string) Table[T] {
	t, ok := t.jsonOnly("Index(" + field + ")")
	if !ok {
		return t
	}
	k := Text
	if isIntField(reflect.TypeFor[T](), splitPath(field)) {
		k = Numeric
	}
	t.db.addIndex(t.name, field, field, k, fieldExtract(splitPath(field), k))
	return t
}

// Search — индекс поиска по подстроке поля field (триграммы): ускоряет Contains. Без
// регистра, по любой части строки.
func (t Table[T]) Search(field string) Table[T] {
	t, ok := t.jsonOnly("Search(" + field + ")")
	if !ok {
		return t
	}
	path := splitPath(field)
	name := field + searchSuffix
	t.db.addIndex(t.name, name, field, Trigram, fieldExtract(path, Trigram))
	t.db.setIndexSource(t.name, name, func(raw []byte) []string {
		v, err := decodeAny(raw)
		if err != nil {
			return nil
		}
		return fieldValues(v, path)
	})
	return t
}

// IndexFunc — индекс name по значениям, которые вычисляет fn, когда нужного значения нет полем
// в записи (несколько — запись найдётся по любому; пусто — не в индексе). В условиях запроса
// name пишется как поле: Eq(name, …). Работает с любым кодеком.
func (t Table[T]) IndexFunc(name string, fn func(v T) []string) Table[T] {
	return t.indexFunc(name, fn, Text)
}

// SearchFunc — индекс поиска по подстроке (Contains) в строках, которые вычисляет fn.
func (t Table[T]) SearchFunc(name string, fn func(v T) []string) Table[T] {
	return t.indexFunc(name, fn, Trigram)
}

func (t Table[T]) indexFunc(name string, fn func(v T) []string, k Kind) Table[T] {
	codec := t.codecOrJSON()
	decode := func(b []byte) (T, error) {
		var v T
		err := codec.Unmarshal(b, &v)
		return v, err
	}
	ixName := name
	if k == Trigram {
		ixName = name + searchSuffix
	}
	t.db.addIndex(t.name, ixName, "", k, func(b []byte) ([]string, error) {
		v, err := decode(b)
		if err != nil {
			return nil, err
		}
		vs := fn(v)
		if k != Trigram {
			return vs, nil
		}
		set := map[string]struct{}{}
		for _, s := range vs {
			for _, g := range trigrams(s) {
				set[g] = struct{}{}
			}
		}
		return slices.Collect(maps.Keys(set)), nil
	})
	if k == Trigram {
		t.db.setIndexSource(t.name, ixName, func(raw []byte) []string {
			v, err := decode(raw)
			if err != nil {
				return nil
			}
			return fn(v)
		})
	}
	return t
}

// isIntField — поле по пути path в типе rt (по json-именам) — целое число (или срез целых).
func isIntField(rt reflect.Type, path []string) bool {
	for _, p := range path {
		for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
			rt = rt.Elem()
		}
		switch rt.Kind() {
		case reflect.Map:
			rt = rt.Elem()
			continue
		case reflect.Struct:
		default:
			return false
		}
		if p == "*" {
			return false
		}
		f, ok := jsonField(rt, p)
		if !ok {
			return false
		}
		rt = f.Type
	}
	for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
		rt = rt.Elem()
	}
	switch rt.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	}
	return false
}

// jsonField — поле структуры с json-именем name (как его видит encoding/json, с вложенными).
func jsonField(rt reflect.Type, name string) (reflect.StructField, bool) {
	for _, f := range reflect.VisibleFields(rt) {
		if !f.IsExported() || f.Anonymous {
			continue
		}
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == "-" {
			continue
		}
		if tag == "" {
			tag = f.Name
		}
		if tag == name || (f.Tag.Get("json") == "" && strings.EqualFold(f.Name, name)) {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// setIndexSource — задать индексу источник исходных строк для подтверждения Like.
func (d *DB) setIndexSource(coll, name string, src func([]byte) []string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if ix := d.idx[coll][name]; ix != nil {
		ix.source = src
	}
}
