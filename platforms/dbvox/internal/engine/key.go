package engine

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"dbvox/internal/storage"
)

// Первичный ключ из поля записи (Table.Key), как PRIMARY KEY в Postgres: ключ записи — значение
// поля верхнего уровня, база сверяет их при каждой записи. Объявляется в коде, в файл не пишется
// (как Index и Unique). Ключ в файле — десятичная строка (ID) или строка поля как есть: формат
// файла тот же, записи с ключом-номером от Serial уже совместимы.
//
// Поле целое — коллекция числовая: везде, где важен порядок ключей (основной индекс, вторичные
// индексы, курсор, Range), ключи сравниваются как числа (cmpID). Поэтому ключ числовой
// коллекции — только каноническое ID: иначе у одного числа было бы несколько ключей.

// ErrKeyMismatch — ключ записи не равен значению поля Key.
var ErrKeyMismatch = errors.New("dbvox: ключ записи не совпадает с полем Key")

// ID — ключ из числа: десятичная строка без ведущих нулей и «+».
func ID(n int64) string { return strconv.FormatInt(n, 10) }

// validID — s — каноническое ID.
func validID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && ID(n) == s
}

// cmpID — порядок ключей числовой коллекции: у канонических ID — как у чисел (знак, длина, цифры)
// без разбора строки. Для прочих строк — тоже полный порядок, хоть и не числовой: битые ключи
// старых файлов не ломают двоичный поиск.
func cmpID(a, b string) int {
	an, bn := strings.HasPrefix(a, "-"), strings.HasPrefix(b, "-")
	if an != bn {
		if an {
			return -1
		}
		return 1
	}
	c := cmp.Compare(len(a), len(b))
	if c == 0 {
		c = strings.Compare(a, b)
	}
	if an {
		c = -c
	}
	return c
}

// primaryKey — объявленный Key коллекции.
type primaryKey struct {
	field   string
	numeric bool
}

// keyCmp — порядок ключей коллекции. Вызывающий держит d.mu.
func (d *DB) keyCmp(coll string) func(a, b string) int {
	if d.pk[coll].numeric {
		return cmpID
	}
	return strings.Compare
}

// Key — ключ записи берётся из поля field (верхнего уровня, по json-имени; целое или строка):
// Save пишет запись под ним, Put с другим ключом — ErrKeyMismatch. Целое поле — ключи
// сравниваются как числа. Записи, что уже лежат в базе, сверяются сразу: есть расхождения —
// чтение и запись таблицы возвращают ErrKeyMismatch, пока их не исправит миграция.
// Поля в T нет или тип не тот — паника при сборке сервиса.
func (t Table[T]) Key(field string) Table[T] {
	t, ok := t.jsonOnly("Key(" + field + ")")
	if !ok {
		return t
	}
	idx, num, ok := keyField(reflect.TypeFor[T](), field)
	if !ok {
		panic(fmt.Sprintf("dbvox %s: Key(%q) — нет такого целого или строкового поля верхнего уровня", t.name, field))
	}
	t.key, t.keyIdx = field, idx
	t.db.setKey(t.name, primaryKey{field: field, numeric: num})
	return t
}

// keyField — поле структуры с json-именем field: целое (numeric) или строка.
func keyField(rt reflect.Type, field string) ([]int, bool, bool) {
	if idx, ok := serialIndex(rt, field); ok {
		return idx, true, true
	}
	if rt.Kind() != reflect.Struct || strings.Contains(field, ".") {
		return nil, false, false
	}
	for i := range rt.NumField() {
		f := rt.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}
		if name == field && f.IsExported() && f.Type.Kind() == reflect.String {
			return f.Index, false, true
		}
	}
	return nil, false, false
}

// keyOf — ключ записи v из поля Key.
func (t Table[T]) keyOf(v T) string {
	f := reflect.ValueOf(v).FieldByIndex(t.keyIdx)
	switch {
	case f.CanInt():
		return ID(f.Int())
	case f.CanUint():
		return strconv.FormatUint(f.Uint(), 10)
	}
	return f.String()
}

// Save — создать или заменить запись; ключ — из поля Key. Таблица без Key — ошибка.
func (t Table[T]) Save(v T) error {
	if t.key == "" {
		return t.noKey()
	}
	return t.write(func(tx *Tx) { t.putIn(tx, t.keyOf(v), v) })
}

// Save — записать v под ключом из поля Key.
func (x TableTx[T]) Save(v T) {
	if x.t.key == "" {
		x.tx.fail(x.t.noKey())
		return
	}
	x.t.putIn(x.tx, x.t.keyOf(v), v)
}

func (t Table[T]) noKey() error { return fmt.Errorf("dbvox %s: у таблицы нет Key", t.name) }

// checkKey — таблица с Key, а у записей коллекции есть расхождения ключа с полем.
func (t Table[T]) checkKey() error {
	if t.key == "" {
		return nil
	}
	return t.db.keyErr(t.name)
}

// write — пакет из одной операции таблицы; таблица в ошибке ключей — ничего не пишется.
// Внутри чужого пакета (Table.In) проверки нет: так миграция перекладывает записи.
func (t Table[T]) write(fn func(tx *Tx)) error {
	if err := t.checkKey(); err != nil {
		return err
	}
	return t.db.Tx(func(tx *Tx) error {
		fn(tx)
		return nil
	})
}

func (d *DB) setKey(coll string, pk primaryKey) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pk == nil {
		d.pk = map[string]primaryKey{}
	}
	d.pk[coll] = pk
	cmp := d.keyCmp(coll)
	for name, ix := range d.idx[coll] {
		if ix.field == pk.field && ix.kind != Trigram {
			d.log.Warn("база: индекс по полю Key лишний — условия и порядок по ключу идут без него", "база", d.name(), "коллекция", coll, "индекс", name)
		}
		ix.setCmp(cmp)
	}
	bad := map[string]struct{}{}
	if c := d.index[coll]; c != nil {
		c.setCmp(cmp)
		if d.f != nil {
			for key, e := range c.m {
				raw, err := d.read(e)
				if err == nil {
					err = keyProblem(coll, pk, key, raw)
				}
				if err != nil {
					bad[key] = struct{}{}
				}
			}
		}
	}
	if d.pkBad == nil {
		d.pkBad = map[string]map[string]struct{}{}
	}
	d.pkBad[coll] = bad
	if len(bad) > 0 {
		d.log.Error("база: ключи записей не совпадают с полем Key — таблица недоступна до миграции",
			"база", d.name(), "коллекция", coll, "поле", pk.field, "расхождений", len(bad), "первый ключ", d.firstBadLocked(coll))
	}
}

// keyProblem — запись raw под ключом key не подходит под Key коллекции: ErrName — ключ
// числовой коллекции не ID, ErrKeyMismatch — ключ не равен полю.
func keyProblem(coll string, pk primaryKey, key string, raw []byte) error {
	if pk.numeric && !validID(key) {
		return fmt.Errorf("%w: %s/%s — ключ числовой коллекции должен быть dbvox.ID", ErrName, coll, key)
	}
	var got string
	if v, err := decodeAny(raw); err == nil {
		if obj, ok := v.(map[string]any); ok {
			switch x := obj[pk.field].(type) {
			case json.Number:
				if pk.numeric {
					got = x.String()
				}
			case string:
				if !pk.numeric {
					got = x
				}
			}
			if _, has := obj[pk.field]; has && got == key {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: %s/%s, поле %s = %q", ErrKeyMismatch, coll, key, pk.field, got)
}

// checkKeys — записи пакета подходят под Key своих коллекций. Вызывающий держит d.mu.
func (d *DB) checkKeys(ops []storage.Op) error {
	for _, o := range ops {
		pk, ok := d.pk[o.Coll]
		if !ok || o.Kind != storage.OpPut {
			continue
		}
		if err := keyProblem(o.Coll, pk, o.Key, o.Val); err != nil {
			return err
		}
	}
	return nil
}

// keyApply — запись пакета прошла checkKeys или удалена: расхождения под этим ключом больше
// нет. Вызывающий держит d.mu на запись.
func (d *DB) keyApply(coll, key string) {
	if bad := d.pkBad[coll]; len(bad) > 0 {
		delete(bad, key)
	}
}

// keyErr — ErrKeyMismatch с первым ключом-расхождением коллекции; nil — расхождений нет.
func (d *DB) keyErr(coll string) error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	bad := d.pkBad[coll]
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s/%s (расхождений: %d) — нужна миграция", ErrKeyMismatch, coll, d.firstBadLocked(coll), len(bad))
}

func (d *DB) firstBadLocked(coll string) string {
	cmp := d.keyCmp(coll)
	first := ""
	for k := range d.pkBad[coll] {
		if first == "" || cmp(k, first) < 0 {
			first = k
		}
	}
	return first
}

// checkData — записи выгрузки подходят под объявленные Key. Вызывающий держит d.mu.
func (d *DB) checkData(data Data) error {
	for coll, m := range data {
		pk, ok := d.pk[coll]
		if !ok {
			continue
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if err := keyProblem(coll, pk, k, m[k]); err != nil {
				return err
			}
		}
	}
	return nil
}

// keyLeafLocked — ключи под условием по полю Key без вторичного индекса, в порядке ключей;
// false — условие так не выполнить (другое поле, операция или значение). Вызывающий держит d.mu.
func (d *DB) keyLeafLocked(coll string, l *leaf) ([]string, bool) {
	pk, ok := d.pk[coll]
	if !ok || pk.field != l.field {
		return nil, false
	}
	c := d.index[coll]
	if c == nil {
		return nil, true
	}
	switch l.op {
	case opEq, opIn:
		vals := l.vals
		if l.op == opEq {
			vals = []any{l.val}
		}
		var out []string
		for _, v := range vals {
			k, ok := pk.keyValue(v)
			if !ok {
				return nil, false
			}
			if _, has := c.m[k]; has {
				out = append(out, k)
			}
		}
		slices.SortFunc(out, c.compare())
		return slices.Compact(out), true
	case opGt, opGte, opLt, opLte:
	default:
		return nil, false
	}
	all := c.sorted()
	if pk.numeric {
		f, ok := toFloat(l.val)
		if !ok {
			return nil, true
		}
		// целые границы: «больше» — «не меньше» следующего, «не больше» — «меньше» следующего
		op := l.op
		switch op {
		case opGt:
			f, op = math.Floor(f)+1, opGte
		case opGte, opLt:
			f = math.Ceil(f)
		case opLte:
			f, op = math.Floor(f)+1, opLt
		}
		i, _ := slices.BinarySearchFunc(all, ID(clampInt(f)), cmpID)
		if op == opGte {
			return all[i:], true
		}
		return all[:i], true
	}
	bound, ok := l.val.(string)
	if !ok {
		return nil, false
	}
	i, found := slices.BinarySearchFunc(all, bound, c.compare())
	switch l.op {
	case opGt:
		if found {
			i++
		}
		return all[i:], true
	case opGte:
		return all[i:], true
	case opLt:
		return all[:i], true
	}
	if found {
		i++
	}
	return all[:i], true
}

// keyValue — значение условия ключом; false — не выразить (дробное число, не строка).
func (pk primaryKey) keyValue(v any) (string, bool) {
	if !pk.numeric {
		s, ok := v.(string)
		return s, ok
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return ID(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10), true
	case reflect.String:
		if validID(rv.String()) {
			return rv.String(), true
		}
	}
	if f, ok := toFloat(v); ok && f == math.Trunc(f) {
		return ID(clampInt(f)), true
	}
	return "", false
}
