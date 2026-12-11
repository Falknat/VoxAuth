package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
)

// Table — коллекция записей T, значения — JSON (или Codec). Ключ выбирает приложение (id,
// логин); он же — порядок в List.
type Table[T any] struct {
	db    *DB
	name  string
	codec Codec // nil — JSON
	// json — объявлено то, что читает записи как JSON (Index, Unique, Serial, Secret);
	// err — объявление несовместимо с кодеком: возвращается каждой операцией таблицы
	json bool
	err  error
	// key — поле Key (key.go), keyIdx — его индекс в T; пусто — ключ задаёт приложение
	key    string
	keyIdx []int
}

func NewTable[T any](d *DB, name string) Table[T] { return Table[T]{db: d, name: name} }

func (t Table[T]) Name() string { return t.name }

// DB — база таблицы: для пакетов из нескольких таблиц.
func (t Table[T]) DB() *DB { return t.db }

func (t Table[T]) decode(key string, b []byte) (T, error) {
	var v T
	if err := t.codecOrJSON().Unmarshal(b, &v); err != nil {
		return v, fmt.Errorf("dbvox %s/%s: %w", t.name, key, err)
	}
	return v, nil
}

// Get — запись по ключу; false — нет такой.
func (t Table[T]) Get(key string) (T, bool, error) {
	v, _, ok, err := t.GetRev(key)
	return v, ok, err
}

// GetRev — запись и её ревизия (для UpdateIf); false — нет такой.
func (t Table[T]) GetRev(key string) (T, uint64, bool, error) {
	var zero T
	if err := t.checkCodec(); err != nil {
		return zero, 0, false, err
	}
	b, rev, err := t.db.getRev(t.name, key)
	if errors.Is(err, ErrNotFound) {
		return zero, 0, false, nil
	}
	if err != nil {
		return zero, 0, false, err
	}
	v, err := t.decode(key, b)
	if err != nil {
		return zero, 0, false, err
	}
	return v, rev, true, nil
}

// Range — записи с ключами в [start, end) по возрастанию (пусто — без границы). Ключи берутся
// на момент начала обхода, значения читаются по одному: в памяти не копится вся выборка.
// Запись, удалённая во время обхода, пропускается. Ошибка — последний шаг обхода.
func (t Table[T]) Range(start, end string) iter.Seq2[Row[T], error] {
	return func(yield func(Row[T], error) bool) {
		if err := t.checkCodec(); err != nil {
			yield(Row[T]{}, err)
			return
		}
		for r, err := range t.db.Range(t.name, start, end) {
			if err != nil {
				yield(Row[T]{}, err)
				return
			}
			v, err := t.decode(r.Key, r.Value)
			if !yield(Row[T]{Key: r.Key, Value: v, Rev: r.Rev}, err) || err != nil {
				return
			}
		}
	}
}

// List — все записи по возрастанию ключа, целиком в памяти (большие — Range). Пусто — nil.
func (t Table[T]) List() ([]T, error) {
	var out []T
	for r, err := range t.Range("", "") {
		if err != nil {
			return nil, err
		}
		out = append(out, r.Value)
	}
	return out, nil
}

func (t Table[T]) Len() int { return t.db.Len(t.name) }

// Has — есть ли запись с ключом key.
func (t Table[T]) Has(key string) bool { return t.db.Has(t.name, key) }

// Keys — ключи записей по возрастанию (у числовой коллекции — как числа).
func (t Table[T]) Keys() []string { return t.db.Keys(t.name) }
// Put — записать v под ключом key (создать или заменить).
// У таблицы с Key key должен равняться полю — иначе ErrKeyMismatch.
func (t Table[T]) Put(key string, v T) error {
	return t.write(func(tx *Tx) { t.putIn(tx, key, v) })
}

// Insert — новая запись с номером от базы (таблица с Serial): номер ставится в поле Serial
// записи v и становится её ключом (у таблицы с Key по другому полю — ключ из него).
// Возвращает номер.
func (t Table[T]) Insert(v *T) (uint64, error) {
	var n uint64
	err := t.write(func(tx *Tx) { n = t.insertIn(tx, "", v) })
	return n, err
}

// Update — прочитать запись key, изменить функцией fn и записать. Если запись успели изменить
// между чтением и записью, всё повторяется с новой версией — изменение не теряется. Нет
// записи — ErrNotFound; fn вернул ошибку — ничего не записано.
func (t Table[T]) Update(key string, fn func(v *T) error) error {
	for try := 0; ; try++ {
		v, rev, ok, err := t.GetRev(key)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %s/%s", ErrNotFound, t.name, key)
		}
		if err := fn(&v); err != nil {
			return err
		}
		err = t.UpdateIf(key, rev, v)
		if errors.Is(err, ErrConflict) && try < maxRetry {
			continue
		}
		return err
	}
}

// UpdateIf — записать v, только если ревизия записи всё ещё rev (из GetRev; 0 — записи не
// должно быть). Запись изменили между чтением и записью — *ConflictError (ErrConflict).
func (t Table[T]) UpdateIf(key string, rev uint64, v T) error {
	return t.write(func(tx *Tx) {
		tx.Expect(t.name, key, rev)
		t.putIn(tx, key, v)
	})
}

// Delete — удалить запись; нет записи — nil.
func (t Table[T]) Delete(key string) error {
	return t.write(func(tx *Tx) { t.deleteIn(tx, key) })
}

// In — таблица внутри пакета tx: всё, что сделано через неё, записывается вместе с остальным
// пакетом.
//
//	db.Tx(func(tx *dbvox.Tx) error {
//		users.In(tx).Put("anna", anna)
//		orders.In(tx).Insert(&order)
//		return nil
//	})
func (t Table[T]) In(tx *Tx) TableTx[T] { return TableTx[T]{t: t, tx: tx} }

// TableTx — таблица внутри пакета (Table.In). Ошибки (не сериализовалось значение, неверный
// ключ) возвращает Tx, пакет не записывается.
type TableTx[T any] struct {
	t  Table[T]
	tx *Tx
}

// Put — записать v под ключом key.
func (x TableTx[T]) Put(key string, v T) { x.t.putIn(x.tx, key, v) }

// Insert — новая запись с номером от базы (Serial); номер ставится в v и возвращается.
func (x TableTx[T]) Insert(v *T) uint64 { return x.t.insertIn(x.tx, "", v) }

// Delete — удалить запись.
func (x TableTx[T]) Delete(key string) { x.t.deleteIn(x.tx, key) }

// Clear — удалить все записи таблицы, что есть в базе сейчас.
func (x TableTx[T]) Clear() { x.t.clearIn(x.tx) }

// Expect — пакет записывается, только если ревизия записи key всё ещё rev (0 — записи нет).
func (x TableTx[T]) Expect(key string, rev uint64) { x.tx.Expect(x.t.name, key, rev) }

// putIn — запись в пакете tx.
func (t Table[T]) putIn(tx *Tx, key string, v T) {
	if t.err != nil {
		tx.fail(t.err)
		return
	}
	c := t.codecOrJSON()
	b, err := c.Marshal(v)
	if err != nil {
		tx.fail(fmt.Errorf("dbvox %s/%s: %w", t.name, key, err))
		return
	}
	tx.useCodec(t.name, c.Name())
	tx.Put(t.name, key, b)
}

func (t Table[T]) deleteIn(tx *Tx, key string) { tx.Delete(t.name, key) }

// clearIn — удалить в пакете tx все записи, что есть в базе сейчас.
func (t Table[T]) clearIn(tx *Tx) {
	for _, k := range t.db.Keys(t.name) {
		tx.Delete(t.name, k)
	}
}

// Row — запись при обходе: ключ, значение и ревизия.
type Row[T any] struct {
	Key   string
	Value T
	Rev   uint64
}

// Value — одиночная запись T в JSON: настройки, счётчик.
type Value[T any] struct {
	db        *DB
	coll, key string
}

func NewValue[T any](d *DB, coll, key string) Value[T] {
	return Value[T]{db: d, coll: coll, key: key}
}

// Load читает запись в dst поверх того, что там уже есть: поля, которых нет в записи,
// сохраняют значения по умолчанию. false — записи нет, dst не тронут.
func (v Value[T]) Load(dst *T) (bool, error) {
	b, err := v.db.Get(v.coll, v.key)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return false, fmt.Errorf("dbvox %s/%s: %w", v.coll, v.key, err)
	}
	return true, nil
}

func (v Value[T]) Set(x T) error {
	return v.db.Tx(func(tx *Tx) error {
		v.In(tx).Set(x)
		return nil
	})
}

// In — запись внутри пакета tx.
func (v Value[T]) In(tx *Tx) ValueTx[T] { return ValueTx[T]{v: v, tx: tx} }

// ValueTx — одиночная запись внутри пакета (Value.In).
type ValueTx[T any] struct {
	v  Value[T]
	tx *Tx
}

// Set — записать x в пакете.
func (x ValueTx[T]) Set(val T) { x.v.setIn(x.tx, val) }

func (v Value[T]) setIn(tx *Tx, x T) {
	b, err := json.Marshal(x)
	if err != nil {
		tx.fail(fmt.Errorf("dbvox %s/%s: %w", v.coll, v.key, err))
		return
	}
	tx.Put(v.coll, v.key, b)
}
