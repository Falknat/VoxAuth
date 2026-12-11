package engine

import (
	"encoding/json"
	"errors"
	"fmt"

	"dbvox/internal/storage"
)

// Codec — как значения таблицы превращаются в байты. Имя кодека записывается в метаданные
// коллекции при первой записи не-JSON кодеком: таблица, объявленная с другим кодеком, чем
// записано, получит ErrCodec, а не мусор. Индексы по полю, Unique, Serial, секреты и Export
// читают записи как JSON — с другим кодеком доступны только IndexFunc и обычное чтение.
type Codec interface {
	Name() string
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, v any) error
}

// JSON — кодек по умолчанию.
var JSON Codec = jsonCodec{}

type jsonCodec struct{}

func (jsonCodec) Name() string                       { return "json" }
func (jsonCodec) Marshal(v any) ([]byte, error)      { return json.Marshal(v) }
func (jsonCodec) Unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }

// ErrCodec — таблица объявлена с кодеком, которым её записи не записаны.
var ErrCodec = errors.New("dbvox: кодек таблицы не совпадает с записанным")

// Служебные коллекции (reservedPrefix): метаданные базы, в пакетах пользователя недоступны.
const (
	codecColl  = reservedPrefix + "codec"  // коллекция → имя кодека (JSON-строка); нет — json
	schemaColl = reservedPrefix + "schema" // schemaKey → версия схемы данных (Migrate)
	schemaKey  = "version"
)

// codecOf — имя записанного кодека коллекции; вызывающий держит d.mu.
func (d *DB) codecOf(coll string) string {
	if n, ok := d.codecs[coll]; ok {
		return n
	}
	return JSON.Name()
}

// noteMeta — служебная операция пакета или файла: обновить кэш метаданных. Вызывающий
// держит d.mu на запись (или база ещё не отдана наружу).
func (d *DB) noteMeta(kind byte, coll, key string, val []byte) {
	if coll != codecColl {
		return
	}
	if kind == storage.OpDel {
		delete(d.codecs, key)
		return
	}
	var name string
	if json.Unmarshal(val, &name) == nil {
		d.codecs[key] = name
	}
}

// loadMeta — кэш метаданных после чтения файла.
func (d *DB) loadMeta() error {
	c := d.index[codecColl]
	if c == nil {
		return nil
	}
	for key, e := range c.m {
		b, err := d.read(e)
		if err != nil {
			return err
		}
		d.noteMeta(storage.OpPut, codecColl, key, b)
	}
	return nil
}

// codec — кодек таблицы (nil — JSON).
func (t Table[T]) codecOrJSON() Codec {
	if t.codec == nil {
		return JSON
	}
	return t.codec
}

// Codec — таблица с кодеком c вместо JSON. С не-JSON кодеком нельзя Index, Unique, Serial и
// Secret: операции такой таблицы вернут ErrCodec.
func (t Table[T]) Codec(c Codec) Table[T] {
	t.codec = c
	if t.json && c.Name() != JSON.Name() && t.err == nil {
		t.err = fmt.Errorf("%w: %s: Index, Unique, Serial и Secret читают записи как JSON, а кодек %q", ErrCodec, t.name, c.Name())
	}
	return t
}

// jsonOnly — объявить то, что читает записи как JSON; false — у таблицы другой кодек
// (ошибка запомнена в t.err).
func (t Table[T]) jsonOnly(what string) (Table[T], bool) {
	if c := t.codecOrJSON(); c.Name() != JSON.Name() {
		if t.err == nil {
			t.err = fmt.Errorf("%w: %s.%s читает записи как JSON, а кодек %q", ErrCodec, t.name, what, c.Name())
		}
		return t, false
	}
	t.json = true
	return t, true
}

// checkCodec — объявление таблицы совместимо с кодеком, и записи записаны им.
func (t Table[T]) checkCodec() error {
	if t.err != nil {
		return t.err
	}
	d := t.db
	d.mu.RLock()
	stored := d.codecOf(t.name)
	d.mu.RUnlock()
	if want := t.codecOrJSON().Name(); stored != want {
		return fmt.Errorf("%w: %s записана %q, таблица объявлена с %q", ErrCodec, t.name, stored, want)
	}
	return t.checkKey()
}

// codecMeta — проверка кодека при записи в пакете; у пустой коллекции не-JSON кодек
// записывается в метаданные тем же пакетом. Вызывающий держит d.mu.
func (d *DB) codecMeta(ops []storage.Op, codecs map[string]string) ([]storage.Op, error) {
	for coll, want := range codecs {
		stored := d.codecOf(coll)
		if stored == want {
			continue
		}
		if c := d.index[coll]; c != nil && len(c.m) > 0 {
			return nil, fmt.Errorf("%w: %s записана %q, пишется %q", ErrCodec, coll, stored, want)
		}
		name, _ := json.Marshal(want)
		ops = append(ops, storage.Op{Kind: storage.OpPut, Coll: codecColl, Key: coll, Val: name})
	}
	return ops, nil
}
