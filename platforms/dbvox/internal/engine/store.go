package engine

import "iter"

// Слои пакета, снизу вверх:
//
//  1. хранилище «коллекция/ключ → байты» с ревизиями и упорядоченным обходом — kvStore;
//     сейчас его реализует журнал в одном файле (db.go, compact.go);
//  2. таблицы, кодеки, миграции, выгрузка (table.go, codec.go, migrate.go, dump.go) —
//     только через kvStore;
//  3. схема и запросы (schema.go, index.go, inspect.go) — вторичные индексы, Unique, Serial
//     и маскирование секретов; пока держатся за индекс в памяти журнала напрямую.
//
// Переход основного движка на LSM с индексами на диске — новая реализация kvStore и перенос
// слоя 3 на её обход; публичный API (пакет dbvox) от этого не меняется.
type kvStore interface {
	getRev(coll, key string) ([]byte, uint64, error)
	Rev(coll, key string) (uint64, bool)
	Range(coll, start, end string) iter.Seq2[Row[[]byte], error]
	Keys(coll string) []string
	Len(coll string) int
	Tx(fn func(tx *Tx) error) error
}

var _ kvStore = (*DB)(nil)
