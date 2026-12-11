package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"dbvox/internal/storage"
)

// SchemaVersion — версия схемы данных: номер последней выполненной миграции (0 — ни одной).
func (d *DB) SchemaVersion() (int, error) {
	v, _, err := d.schemaVersion()
	return v, err
}

func (d *DB) schemaVersion() (int, uint64, error) {
	b, rev, err := d.getRev(schemaColl, schemaKey)
	if errors.Is(err, ErrNotFound) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var v int
	if err := json.Unmarshal(b, &v); err != nil {
		return 0, 0, fmt.Errorf("dbvox %s: версия схемы: %w", d.name(), err)
	}
	return v, rev, nil
}

// Migrate выполняет миграцию данных version один раз: fn и новая версия схемы пишутся одним
// пакетом — после сбоя миграция либо выполнена целиком, либо не начата. Уже выполненная
// (SchemaVersion ≥ version) — nil без вызова fn. Миграции идут по порядку: version — следующая
// за SchemaVersion, иначе ошибка. Параллельные вызовы выполняются по очереди; миграцию,
// которую успел выполнить другой процесс с той же базой, не повторить — его версия совпадёт.
//
//	db.Migrate(1, func(tx *Tx) error { ... })
//	db.Migrate(2, func(tx *Tx) error { ... })
func (d *DB) Migrate(version int, fn func(tx *Tx) error) error {
	d.migrateMu.Lock()
	defer d.migrateMu.Unlock()
	cur, rev, err := d.schemaVersion()
	if err != nil {
		return err
	}
	if cur >= version {
		return nil
	}
	if version != cur+1 {
		return fmt.Errorf("dbvox %s: миграция %d раньше %d — миграции выполняются по порядку", d.name(), version, cur+1)
	}
	err = d.Tx(func(tx *Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		tx.Expect(schemaColl, schemaKey, rev)
		tx.ops = append(tx.ops, storage.Op{Kind: storage.OpPut, Coll: schemaColl, Key: schemaKey, Val: []byte(strconv.Itoa(version))})
		return nil
	})
	if err != nil {
		return fmt.Errorf("dbvox %s: миграция %d: %w", d.name(), version, err)
	}
	return nil
}
