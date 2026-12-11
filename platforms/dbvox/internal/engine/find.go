package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- условия ----

// Filter — набор условий, как WHERE: And() — все условия сразу, Or() — любое из них. Группы
// вкладываются через Where. Условие по полю с индексом берётся из индекса, без индекса —
// перебором записей; результат одинаковый, разница — в скорости.
type Filter struct {
	or    bool
	items []item
}

type item struct {
	leaf *leaf
	sub  *Filter
}

type leafOp int

const (
	opEq leafOp = iota
	opNe
	opGt
	opGte
	opLt
	opLte
	opIn
	opNotIn
	opPrefix
	opContains
	opHas
	opMissing
)

type leaf struct {
	field string
	op    leafOp
	val   any   // Eq, Ne, Gt, Gte, Lt, Lte
	vals  []any // In, NotIn
	str   string
}

// And — группа условий, которые должны выполняться все.
func And() *Filter { return &Filter{} }

// Or — группа условий, из которых должно выполняться хотя бы одно.
func Or() *Filter { return &Filter{or: true} }

func (f *Filter) add(l leaf) *Filter {
	f.items = append(f.items, item{leaf: &l})
	return f
}

// Eq — поле равно v. Числа передавать числами: Eq("age", 30).
func (f *Filter) Eq(field string, v any) *Filter { return f.add(leaf{field: field, op: opEq, val: v}) }

// Ne — поле есть и не равно v (запись без поля не подходит, как NULL в SQL).
func (f *Filter) Ne(field string, v any) *Filter { return f.add(leaf{field: field, op: opNe, val: v}) }

// Gt — поле больше v.
func (f *Filter) Gt(field string, v any) *Filter { return f.add(leaf{field: field, op: opGt, val: v}) }

// Gte — поле не меньше v.
func (f *Filter) Gte(field string, v any) *Filter {
	return f.add(leaf{field: field, op: opGte, val: v})
}

// Lt — поле меньше v.
func (f *Filter) Lt(field string, v any) *Filter { return f.add(leaf{field: field, op: opLt, val: v}) }

// Lte — поле не больше v.
func (f *Filter) Lte(field string, v any) *Filter {
	return f.add(leaf{field: field, op: opLte, val: v})
}

// Between — from ≤ поле ≤ to; граница nil не проверяется (обе nil — условия нет).
func (f *Filter) Between(field string, from, to any) *Filter {
	g := And()
	if from != nil {
		g.Gte(field, from)
	}
	if to != nil {
		g.Lte(field, to)
	}
	return f.Where(g)
}

// In — поле равно любому из values (срез любого типа). Пустой срез — ни одна запись.
func (f *Filter) In(field string, values any) *Filter {
	return f.add(leaf{field: field, op: opIn, vals: toSlice(values)})
}

// NotIn — поле есть и не равно ни одному из values. Пустой срез — условия нет.
func (f *Filter) NotIn(field string, values any) *Filter {
	vs := toSlice(values)
	if len(vs) == 0 {
		return f
	}
	return f.add(leaf{field: field, op: opNotIn, vals: vs})
}

// Prefix — строка поля начинается с s.
func (f *Filter) Prefix(field, s string) *Filter {
	return f.add(leaf{field: field, op: opPrefix, str: s})
}

// Contains — строка поля содержит s, без учёта регистра. Быстро — с Table.Search.
func (f *Filter) Contains(field, s string) *Filter {
	return f.add(leaf{field: field, op: opContains, str: s})
}

// Has — у записи есть значение поля (не null).
func (f *Filter) Has(field string) *Filter { return f.add(leaf{field: field, op: opHas}) }

// Missing — у записи нет значения поля (нет поля или null).
func (f *Filter) Missing(field string) *Filter { return f.add(leaf{field: field, op: opMissing}) }

// Where — вложенная группа условий (в скобках). nil и пустая группа — ничего.
func (f *Filter) Where(g *Filter) *Filter {
	if g != nil && len(g.items) > 0 {
		f.items = append(f.items, item{sub: g})
	}
	return f
}

// When — добавить условия fn, только если cond истинно (фильтры из формы поиска).
func (f *Filter) When(cond bool, fn func(f *Filter)) *Filter {
	if cond {
		fn(f)
	}
	return f
}

func toSlice(v any) []any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return []any{v}
	}
	out := make([]any, rv.Len())
	for i := range out {
		out[i] = rv.Index(i).Interface()
	}
	return out
}

// ---- запрос ----

// Query — выборка из таблицы: условия (как у Filter), порядок, страница, результат.
//
//	users.Query().Eq("city", "Томск").Gte("age", 18).OrderByDesc("age").Limit(20).All()
type Query[T any] struct {
	t      Table[T]
	f      *Filter
	order  string
	desc   bool
	offset int
	limit  int
	after  string
	keep   func(key string) bool
}

// Query — новая выборка из таблицы; без условий — все записи по возрастанию ключа.
func (t Table[T]) Query() *Query[T] { return &Query[T]{t: t, f: And()} }

func (q *Query[T]) Eq(field string, v any) *Query[T]  { q.f.Eq(field, v); return q }
func (q *Query[T]) Ne(field string, v any) *Query[T]  { q.f.Ne(field, v); return q }
func (q *Query[T]) Gt(field string, v any) *Query[T]  { q.f.Gt(field, v); return q }
func (q *Query[T]) Gte(field string, v any) *Query[T] { q.f.Gte(field, v); return q }
func (q *Query[T]) Lt(field string, v any) *Query[T]  { q.f.Lt(field, v); return q }
func (q *Query[T]) Lte(field string, v any) *Query[T] { q.f.Lte(field, v); return q }
func (q *Query[T]) Between(field string, from, to any) *Query[T] {
	q.f.Between(field, from, to)
	return q
}
func (q *Query[T]) In(field string, values any) *Query[T]    { q.f.In(field, values); return q }
func (q *Query[T]) NotIn(field string, values any) *Query[T] { q.f.NotIn(field, values); return q }
func (q *Query[T]) Prefix(field, s string) *Query[T]         { q.f.Prefix(field, s); return q }
func (q *Query[T]) Contains(field, s string) *Query[T]       { q.f.Contains(field, s); return q }
func (q *Query[T]) Has(field string) *Query[T]               { q.f.Has(field); return q }
func (q *Query[T]) Missing(field string) *Query[T]           { q.f.Missing(field); return q }

// Where — группа условий (And() или Or()), собранная отдельно.
func (q *Query[T]) Where(f *Filter) *Query[T] { q.f.Where(f); return q }

// Or — группа «любое из»: q.Or(func(f *Filter) { f.Eq("role", "admin").Eq("role", "owner") }).
func (q *Query[T]) Or(fn func(f *Filter)) *Query[T] {
	g := Or()
	fn(g)
	q.f.Where(g)
	return q
}

// When — применить fn к запросу, только если cond истинно.
func (q *Query[T]) When(cond bool, fn func(q *Query[T])) *Query[T] {
	if cond {
		fn(q)
	}
	return q
}

// OrderBy — по возрастанию поля (пусто — по ключу). Записи без значения поля — в конце.
func (q *Query[T]) OrderBy(field string) *Query[T] {
	q.order, q.desc = field, false
	return q
}

// OrderByDesc — по убыванию поля (пусто — по ключу).
func (q *Query[T]) OrderByDesc(field string) *Query[T] {
	q.order, q.desc = field, true
	return q
}

// Limit — не больше n записей (0 — без ограничения).
func (q *Query[T]) Limit(n int) *Query[T] { q.limit = n; return q }

// Offset — пропустить первые n записей.
func (q *Query[T]) Offset(n int) *Query[T] { q.offset = n; return q }

// After — начать после записи с ключом key: курсор страницы (ключ последней записи прошлой
// страницы — Rows()[len-1].Key). Устойчивее Offset, когда записи добавляются.
func (q *Query[T]) After(key string) *Query[T] { q.after = key; return q }

// Keep — доп. фильтр по ключу, который нельзя выразить условием (например, «онлайн» из памяти
// приложения). Применяется до страницы, Count его учитывает. Вызывается под блокировкой чтения
// базы: внутри — только проверка по памяти, без обращений к базе.
func (q *Query[T]) Keep(fn func(key string) bool) *Query[T] { q.keep = fn; return q }

// keysLocked — ключи выборки: page — с порядком и страницей, иначе всё подходящее по
// возрастанию ключа. Срез может быть внутренним — не менять. Вызывающий держит d.mu.
func (q *Query[T]) keysLocked(page bool) ([]string, error) {
	d := q.t.db
	if d.f == nil {
		return nil, ErrClosed
	}
	keys, err := d.selectLocked(q.t.name, q.f)
	if err != nil {
		return nil, err
	}
	if q.keep != nil {
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			if q.keep(k) {
				out = append(out, k)
			}
		}
		keys = out
	}
	if !page {
		return keys, nil
	}
	if keys, err = d.sortLocked(q.t.name, keys, q.order, q.desc); err != nil {
		return nil, err
	}
	return pageKeys(keys, q.after, q.offset, q.limit, q.order == "" && !q.desc, d.keyCmp(q.t.name)), nil
}

// Rows — записи выборки с ключами и ревизиями.
func (q *Query[T]) Rows() ([]Row[T], error) {
	if err := q.t.checkCodec(); err != nil {
		return nil, err
	}
	d := q.t.db
	d.mu.RLock()
	keys, err := q.keysLocked(true)
	if err != nil {
		d.mu.RUnlock()
		return nil, err
	}
	c := d.index[q.t.name]
	raws := make([]Row[[]byte], 0, len(keys))
	for _, k := range keys {
		e, ok := c.m[k]
		if !ok {
			continue
		}
		b, err := d.read(e)
		if err != nil {
			d.mu.RUnlock()
			return nil, err
		}
		raws = append(raws, Row[[]byte]{Key: k, Value: b, Rev: e.rev})
	}
	d.mu.RUnlock()
	out := make([]Row[T], 0, len(raws))
	for _, r := range raws {
		v, err := q.t.decode(r.Key, r.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, Row[T]{Key: r.Key, Value: v, Rev: r.Rev})
	}
	return out, nil
}

// All — записи выборки.
func (q *Query[T]) All() ([]T, error) {
	rows, err := q.Rows()
	if err != nil {
		return nil, err
	}
	out := make([]T, len(rows))
	for i, r := range rows {
		out[i] = r.Value
	}
	return out, nil
}

// First — первая запись выборки; false — выборка пуста.
func (q *Query[T]) First() (T, bool, error) {
	c := *q
	c.limit = 1
	rows, err := c.Rows()
	if err != nil || len(rows) == 0 {
		var zero T
		return zero, false, err
	}
	return rows[0].Value, true, nil
}

// Keys — ключи выборки, без чтения значений.
func (q *Query[T]) Keys() ([]string, error) {
	if err := q.t.checkCodec(); err != nil {
		return nil, err
	}
	d := q.t.db
	d.mu.RLock()
	defer d.mu.RUnlock()
	keys, err := q.keysLocked(true)
	return slices.Clone(keys), err
}

// Count — сколько записей подходит под условия (Limit, Offset и After не учитываются).
func (q *Query[T]) Count() (int, error) {
	if err := q.t.checkCodec(); err != nil {
		return 0, err
	}
	d := q.t.db
	d.mu.RLock()
	defer d.mu.RUnlock()
	keys, err := q.keysLocked(false)
	return len(keys), err
}

// Exists — подходит ли хоть одна запись.
func (q *Query[T]) Exists() (bool, error) {
	n, err := q.Count()
	return n > 0, err
}

// CountBy — сколько подходящих записей приходится на каждое значение поля field (как
// GROUP BY field с COUNT): для фильтров «страна (12)». Записи без значения не считаются;
// у массива — каждое значение.
func (q *Query[T]) CountBy(field string) (map[string]int, error) {
	if err := q.t.checkCodec(); err != nil {
		return nil, err
	}
	d := q.t.db
	d.mu.RLock()
	defer d.mu.RUnlock()
	keys, err := q.keysLocked(false)
	if err != nil {
		return nil, err
	}
	return d.countByLocked(q.t.name, keys, field)
}

// Iter — записи выборки по одной, в порядке запроса: ключи отбираются сразу, значения
// читаются по мере обхода.
func (q *Query[T]) Iter() iter.Seq2[Row[T], error] {
	return func(yield func(Row[T], error) bool) {
		if err := q.t.checkCodec(); err != nil {
			yield(Row[T]{}, err)
			return
		}
		d := q.t.db
		d.mu.RLock()
		keys, err := q.keysLocked(true)
		keys = slices.Clone(keys)
		d.mu.RUnlock()
		if err != nil {
			yield(Row[T]{}, err)
			return
		}
		d.rows(q.t.name, keys, func(r Row[[]byte], err error) bool {
			if err != nil {
				return yield(Row[T]{}, err)
			}
			v, err := q.t.decode(r.Key, r.Value)
			return yield(Row[T]{Key: r.Key, Value: v, Rev: r.Rev}, err) && err == nil
		})
	}
}

// maxRetry — сколько раз Update и Delete выборки повторяются, если подходящие записи успели
// изменить между чтением и записью.
const maxRetry = 16

// Delete удаляет записи выборки одним пакетом (с учётом Limit и порядка). Запись, изменённая
// другим пакетом между выборкой и удалением, — выборка повторяется. Возвращает число удалённых.
func (q *Query[T]) Delete() (int, error) {
	if err := q.t.checkCodec(); err != nil {
		return 0, err
	}
	for try := 0; ; try++ {
		rows, err := q.revs()
		if err != nil {
			return 0, err
		}
		err = q.t.db.Tx(func(tx *Tx) error {
			for _, r := range rows {
				tx.Expect(q.t.name, r.Key, r.Rev)
				tx.Delete(q.t.name, r.Key)
			}
			return nil
		})
		if errors.Is(err, ErrConflict) && try < maxRetry {
			continue
		}
		if err != nil {
			return 0, err
		}
		return len(rows), nil
	}
}

// Update меняет записи выборки функцией fn одним пакетом (как UPDATE … WHERE): после сбоя
// изменены все или ни одна. fn вернул ошибку — ничего не записано. Запись, изменённая другим
// пакетом между чтением и записью, — выборка перечитывается и fn вызывается заново.
// Возвращает число изменённых записей.
func (q *Query[T]) Update(fn func(v *T) error) (int, error) {
	for try := 0; ; try++ {
		rows, err := q.Rows()
		if err != nil {
			return 0, err
		}
		err = q.t.db.Tx(func(tx *Tx) error {
			for _, r := range rows {
				v := r.Value
				if err := fn(&v); err != nil {
					return err
				}
				tx.Expect(q.t.name, r.Key, r.Rev)
				q.t.putIn(tx, r.Key, v)
			}
			return nil
		})
		if errors.Is(err, ErrConflict) && try < maxRetry {
			continue
		}
		if err != nil {
			return 0, err
		}
		return len(rows), nil
	}
}

// revs — ключи и ревизии выборки без чтения значений.
func (q *Query[T]) revs() ([]Row[T], error) {
	d := q.t.db
	d.mu.RLock()
	defer d.mu.RUnlock()
	keys, err := q.keysLocked(true)
	if err != nil {
		return nil, err
	}
	c := d.index[q.t.name]
	out := make([]Row[T], 0, len(keys))
	for _, k := range keys {
		if e, ok := c.m[k]; ok {
			out = append(out, Row[T]{Key: k, Rev: e.rev})
		}
	}
	return out, nil
}

// pageKeys — ключи после after, затем пропуск offset и не больше limit. byKey — keys по
// возрастанию в порядке cmp (after — двоичным поиском); иначе after ищется перебором, а нет
// его (запись удалили между страницами) — с начала.
func pageKeys(keys []string, after string, offset, limit int, byKey bool, cmp func(a, b string) int) []string {
	i := 0
	switch {
	case after == "":
	case byKey:
		i, _ = slices.BinarySearchFunc(keys, after, cmp)
		if i < len(keys) && keys[i] == after {
			i++
		}
	default:
		if j := slices.Index(keys, after); j >= 0 {
			i = j + 1
		}
	}
	i = min(i+max(offset, 0), len(keys))
	keys = keys[i:]
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys
}

// ---- выполнение условий ----

// selectLocked — ключи коллекции под условиями f, по возрастанию. Вызывающий держит d.mu.
func (d *DB) selectLocked(coll string, f *Filter) ([]string, error) {
	c := d.index[coll]
	if c == nil {
		return nil, nil
	}
	return d.filterLocked(coll, f, c.sorted())
}

// filterLocked — ключи из cand (по возрастанию) под условиями f. Условия по индексам
// выполняются первыми: они сужают кандидатов для перебора остальных.
func (d *DB) filterLocked(coll string, f *Filter, cand []string) ([]string, error) {
	if f == nil || len(f.items) == 0 || len(cand) == 0 {
		return cand, nil
	}
	if f.or {
		var sets [][]string
		for _, it := range f.items {
			ks, err := d.itemLocked(coll, it, cand)
			if err != nil {
				return nil, err
			}
			if len(ks) > 0 {
				sets = append(sets, ks)
			}
		}
		return mergeUnion(sets, d.keyCmp(coll)), nil
	}
	cur := cand
	var rest []item
	for _, it := range f.items {
		if it.leaf != nil {
			if ks, ok := d.leafIndexLocked(coll, it.leaf); ok {
				cur = mergeIntersect([][]string{cur, ks}, d.keyCmp(coll))
				if len(cur) == 0 {
					return nil, nil
				}
				continue
			}
		}
		rest = append(rest, it)
	}
	for _, it := range rest {
		var err error
		if cur, err = d.itemLocked(coll, it, cur); err != nil || len(cur) == 0 {
			return nil, err
		}
	}
	return cur, nil
}

func (d *DB) itemLocked(coll string, it item, cand []string) ([]string, error) {
	if it.sub != nil {
		return d.filterLocked(coll, it.sub, cand)
	}
	if ks, ok := d.leafIndexLocked(coll, it.leaf); ok {
		return mergeIntersect([][]string{cand, ks}, d.keyCmp(coll)), nil
	}
	return d.scanLocked(coll, it.leaf, cand)
}

// leafIndexLocked — ключи под условием из индекса поля, по возрастанию; false — индекс для
// условия не подходит (нет его или вид не тот) — нужен перебор.
func (d *DB) leafIndexLocked(coll string, l *leaf) ([]string, bool) {
	if ks, ok := d.keyLeafLocked(coll, l); ok {
		return ks, true
	}
	ixs := d.idx[coll]
	cmp := d.keyCmp(coll)
	if l.op == opContains {
		if s := ixs[l.field+searchSuffix]; s != nil {
			ks, _ := d.keysWhere(coll, []Cond{{Index: l.field + searchSuffix, Op: Like, Value: l.str}})
			return ks, true
		}
		if ix := ixs[l.field]; ix != nil && ix.kind == Text {
			sub := normalize(l.str)
			var sets [][]string
			for _, v := range ix.values() {
				if strings.Contains(normalize(v), sub) {
					sets = append(sets, ix.byVal[v])
				}
			}
			return mergeUnion(sets, cmp), true
		}
		return nil, false
	}
	ix := ixs[l.field]
	if ix == nil || ix.kind == Trigram {
		return nil, false
	}
	eq := func(v any) []string {
		s, ok := indexValue(ix.kind, v)
		if !ok {
			return nil
		}
		return ix.match(Eq, s)
	}
	switch l.op {
	case opEq:
		return eq(l.val), true
	case opIn, opNotIn:
		sets := make([][]string, 0, len(l.vals))
		for _, v := range l.vals {
			if ks := eq(v); len(ks) > 0 {
				sets = append(sets, ks)
			}
		}
		in := mergeUnion(sets, cmp)
		if l.op == opIn {
			return in, true
		}
		return diffSorted(ix.keysWithValue(), in, cmp), true
	case opNe:
		return diffSorted(ix.keysWithValue(), eq(l.val), cmp), true
	case opHas:
		return ix.keysWithValue(), true
	case opMissing:
		return diffSorted(d.index[coll].sorted(), ix.keysWithValue(), cmp), true
	case opPrefix:
		if ix.kind != Text {
			return nil, false
		}
		return ix.match(Prefix, l.str), true
	}
	// диапазоны
	if ix.kind == Numeric {
		f, ok := toFloat(l.val)
		if !ok {
			return nil, true
		}
		var lo, hi = math.Inf(-1), math.Inf(1)
		switch l.op {
		case opGt:
			lo = math.Floor(f) + 1
		case opGte:
			lo = math.Ceil(f)
		case opLt:
			hi = math.Ceil(f) - 1
		case opLte:
			hi = math.Floor(f)
		}
		var sets [][]string
		if !math.IsInf(lo, 0) {
			sets = append(sets, ix.match(Gte, strconv.FormatInt(clampInt(lo), 10)))
		}
		if !math.IsInf(hi, 0) {
			sets = append(sets, ix.match(Lte, strconv.FormatInt(clampInt(hi), 10)))
		}
		return mergeIntersect(sets, cmp), true
	}
	if _, isStr := l.val.(string); !isStr {
		if _, ok := toFloat(l.val); ok {
			return nil, false // число по строковому индексу: строками «9» > «10» — перебор
		}
	}
	s := stringify(l.val)
	switch l.op {
	case opGt:
		return diffSorted(ix.match(Gte, s), ix.match(Eq, s), cmp), true
	case opGte:
		return ix.match(Gte, s), true
	case opLt:
		return diffSorted(ix.match(Lte, s), ix.match(Eq, s), cmp), true
	case opLte:
		return ix.match(Lte, s), true
	}
	return nil, false
}

// keysWithValue — ключи записей, у которых есть значение в индексе, по возрастанию.
func (ix *secIndex) keysWithValue() []string {
	return slices.SortedFunc(maps.Keys(ix.byKey), ix.compare())
}

// scanLocked — перебор записей cand с проверкой условия по значению поля.
func (d *DB) scanLocked(coll string, l *leaf, cand []string) ([]string, error) {
	if name := d.codecOf(coll); name != JSON.Name() {
		return nil, fmt.Errorf("%w: условие по полю %q без индекса читает записи как JSON, а у %s кодек %q", ErrCodec, l.field, coll, name)
	}
	c := d.index[coll]
	if c == nil {
		return nil, nil
	}
	path := splitPath(l.field)
	var out []string
	for _, k := range cand {
		e, ok := c.m[k]
		if !ok {
			continue
		}
		raw, err := d.read(e)
		if err != nil {
			return nil, err
		}
		v, err := decodeAny(raw)
		if err != nil {
			continue // не JSON — у записи нет полей
		}
		if l.match(fieldValues(v, path)) {
			out = append(out, k)
		}
	}
	return out, nil
}

// match — подходят ли значения поля записи под условие (хоть одно — у массивов).
func (l *leaf) match(vals []string) bool {
	switch l.op {
	case opHas:
		return len(vals) > 0
	case opMissing:
		return len(vals) == 0
	case opNe:
		return len(vals) > 0 && !slices.ContainsFunc(vals, func(s string) bool { return equalValue(s, l.val) })
	case opNotIn:
		return len(vals) > 0 && !slices.ContainsFunc(vals, func(s string) bool {
			return slices.ContainsFunc(l.vals, func(v any) bool { return equalValue(s, v) })
		})
	}
	sub := normalize(l.str)
	return slices.ContainsFunc(vals, func(s string) bool {
		switch l.op {
		case opEq:
			return equalValue(s, l.val)
		case opIn:
			return slices.ContainsFunc(l.vals, func(v any) bool { return equalValue(s, v) })
		case opPrefix:
			return strings.HasPrefix(s, l.str)
		case opContains:
			return strings.Contains(normalize(s), sub)
		}
		c, ok := compareValue(s, l.val)
		if !ok {
			return false
		}
		switch l.op {
		case opGt:
			return c > 0
		case opGte:
			return c >= 0
		case opLt:
			return c < 0
		case opLte:
			return c <= 0
		}
		return false
	})
}

// equalValue — значение поля s (как в индексе: строка, число текстом) равно v. Число
// сравнивается числом: 30 == "30.0".
func equalValue(s string, v any) bool {
	if _, isStr := v.(string); !isStr {
		if f, ok := toFloat(v); ok {
			g, err := strconv.ParseFloat(s, 64)
			return err == nil && g == f
		}
	}
	return s == stringify(v)
}

// compareValue — s относительно v: числом, если оба — числа, иначе строкой.
func compareValue(s string, v any) (int, bool) {
	if f, ok := toFloat(v); ok {
		if g, err := strconv.ParseFloat(s, 64); err == nil {
			switch {
			case g < f:
				return -1, true
			case g > f:
				return 1, true
			}
			return 0, true
		}
		if _, isStr := v.(string); !isStr {
			return 0, false // поле не число, а сравнивают с числом
		}
	}
	return strings.Compare(s, stringify(v)), true
}

// stringify — значение условия строкой, как значение поля в индексе (как в JSON).
func stringify(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case fmt.Stringer:
		return x.String()
	}
	if f, ok := toFloat(v); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// toFloat — число из значения условия: целые и дробные типы, json.Number, строка-число.
func toFloat(v any) (float64, bool) {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(rv.Uint()), true
	case reflect.Float32, reflect.Float64:
		return rv.Float(), true
	case reflect.String:
		f, err := strconv.ParseFloat(rv.String(), 64)
		return f, err == nil
	}
	return 0, false
}

// indexValue — значение условия так, как его хранит индекс вида kind; false — не подходит
// (дробное или не число для Numeric).
func indexValue(kind Kind, v any) (string, bool) {
	if kind != Numeric {
		return stringify(v), true
	}
	f, ok := toFloat(v)
	if !ok || f != math.Trunc(f) {
		return "", false
	}
	return strconv.FormatInt(clampInt(f), 10), true
}

func clampInt(f float64) int64 {
	switch {
	case f >= math.MaxInt64:
		return math.MaxInt64
	case f <= math.MinInt64:
		return math.MinInt64
	}
	return int64(f)
}

// diffSorted — a без b; оба по возрастанию.
func diffSorted(a, b []string, cmp func(a, b string) int) []string {
	if len(b) == 0 {
		return a
	}
	out := make([]string, 0, len(a))
	for _, k := range a {
		if _, found := slices.BinarySearchFunc(b, k, cmp); !found {
			out = append(out, k)
		}
	}
	return out
}

// ---- порядок и группировка ----

// sortLocked — keys в порядке поля field (пусто — по ключу); desc — по убыванию. Поле с
// индексом — порядок из индекса, без — перебором (числа — числами, если у всех записей число).
// Записи без значения — в конце, по ключу. Вызывающий держит d.mu.
func (d *DB) sortLocked(coll string, keys []string, field string, desc bool) ([]string, error) {
	if field == "" || field == d.pk[coll].field {
		return d.orderLocked(coll, keys, Order{Desc: desc})
	}
	if ix := d.idx[coll][field]; ix != nil && ix.kind != Trigram {
		return d.orderLocked(coll, keys, Order{Index: field, Desc: desc})
	}
	if name := d.codecOf(coll); name != JSON.Name() {
		return nil, fmt.Errorf("%w: порядок по полю %q без индекса читает записи как JSON, а у %s кодек %q", ErrCodec, field, coll, name)
	}
	type sortKey struct {
		key  string
		val  string
		num  float64
		has  bool
		isNm bool
	}
	c := d.index[coll]
	cmp := c.compare()
	path := splitPath(field)
	ks := make([]sortKey, 0, len(keys))
	allNum := true
	for _, k := range keys {
		e, ok := c.m[k]
		if !ok {
			continue
		}
		raw, err := d.read(e)
		if err != nil {
			return nil, err
		}
		sk := sortKey{key: k}
		if v, err := decodeAny(raw); err == nil {
			if vs := fieldValues(v, path); len(vs) > 0 {
				sk.val, sk.has = vs[0], true
				if f, err := strconv.ParseFloat(vs[0], 64); err == nil {
					sk.num, sk.isNm = f, true
				} else {
					allNum = false
				}
			}
		}
		ks = append(ks, sk)
	}
	sort.SliceStable(ks, func(i, j int) bool {
		a, b := ks[i], ks[j]
		if a.has != b.has {
			return a.has
		}
		if !a.has {
			return cmp(a.key, b.key) < 0
		}
		var c int
		if allNum {
			switch {
			case a.num < b.num:
				c = -1
			case a.num > b.num:
				c = 1
			}
		} else {
			c = strings.Compare(a.val, b.val)
		}
		if c == 0 {
			c = cmp(a.key, b.key)
		}
		if desc {
			c = -c // как обход индекса назад: и равные значения — по убыванию ключа
		}
		return c < 0
	})
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = k.key
	}
	return out, nil
}

// countByLocked — число записей keys на каждое значение поля field.
func (d *DB) countByLocked(coll string, keys []string, field string) (map[string]int, error) {
	out := map[string]int{}
	if ix := d.idx[coll][field]; ix != nil && ix.kind != Trigram {
		in := make(map[string]struct{}, len(keys))
		for _, k := range keys {
			in[k] = struct{}{}
		}
		for v, ks := range ix.byVal {
			n := 0
			for _, k := range ks {
				if _, ok := in[k]; ok {
					n++
				}
			}
			if n == 0 {
				continue
			}
			label := v
			if ix.kind == Numeric {
				if x, ok := unNumKey(v); ok {
					label = strconv.FormatInt(x, 10)
				}
			}
			out[label] += n
		}
		return out, nil
	}
	if name := d.codecOf(coll); name != JSON.Name() {
		return nil, fmt.Errorf("%w: CountBy(%q) без индекса читает записи как JSON, а у %s кодек %q", ErrCodec, field, coll, name)
	}
	c := d.index[coll]
	path := splitPath(field)
	for _, k := range keys {
		e, ok := c.m[k]
		if !ok {
			continue
		}
		raw, err := d.read(e)
		if err != nil {
			return nil, err
		}
		v, err := decodeAny(raw)
		if err != nil {
			continue
		}
		vs := fieldValues(v, path)
		slices.Sort(vs)
		for _, s := range slices.Compact(vs) {
			out[s]++
		}
	}
	return out, nil
}
