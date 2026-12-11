// Package dbvox — встроенная база данных без внешних зависимостей: один файл, таблицы с
// типами, запросы, пакеты, ревизии, миграции, онлайн-бэкап. Описание и все методы — README.md.
//
//	db, err := dbvox.Open("data/app.vdb")
//	users := dbvox.NewTable[User](db, "users").Key("id").Serial("id").Unique("email").Index("city")
//	id, err := users.Insert(&User{Email: "anna@x", City: "Томск"})
//	list, err := users.Query().Eq("city", "Томск").OrderByDesc("id").Limit(20).All()
//
// Пока версия модуля v0.x, API может меняться.
package dbvox

import (
	"io"

	"dbvox/internal/engine"
	"dbvox/internal/lsm"
)

type (
	DB             = engine.DB
	Options        = engine.Options
	Tx             = engine.Tx
	Table[T any]   = engine.Table[T]
	TableTx[T any] = engine.TableTx[T]
	Value[T any]   = engine.Value[T]
	ValueTx[T any] = engine.ValueTx[T]
	Query[T any]   = engine.Query[T]
	Filter         = engine.Filter
	Row[T any]     = engine.Row[T]
	Codec          = engine.Codec
	Cipher         = engine.Cipher
	Stats          = engine.Stats
	CollStats      = engine.CollStats
	IndexInfo      = engine.IndexInfo
	Report         = engine.Report
	Data           = engine.Data
	KV             = engine.KV
	PageOptions    = engine.PageOptions
	Dir            = engine.Dir

	UniqueError   = engine.UniqueError
	ConflictError = engine.ConflictError

	LSM        = lsm.DB
	LSMOptions = lsm.Options
	LSMBatch   = lsm.Batch
	LSMEntry   = lsm.Entry
	LSMStats   = lsm.Stats
)

// Ошибки сравнивать через errors.Is; подробности — errors.As в *UniqueError и *ConflictError.
var (
	ErrNotFound  = engine.ErrNotFound
	ErrLocked    = engine.ErrLocked
	ErrClosed    = engine.ErrClosed
	ErrReadOnly  = engine.ErrReadOnly
	ErrFormat    = engine.ErrFormat
	ErrTooLarge  = engine.ErrTooLarge
	ErrName      = engine.ErrName
	ErrUnique    = engine.ErrUnique
	ErrConflict  = engine.ErrConflict
	ErrCodec     = engine.ErrCodec
	ErrDirClosed = engine.ErrDirClosed
	ErrSealed    = engine.ErrSealed

	ErrKeyMismatch = engine.ErrKeyMismatch
)

// ID — ключ из числа для таблиц с Key по целому полю: users.Get(dbvox.ID(5)).
func ID(n int64) string { return engine.ID(n) }

const (
	// SeqData — имя номеров коллекций (Serial) в Data.
	SeqData = engine.SeqData
	// Masked — чем Show и Page заменяют значения секретных полей.
	Masked = engine.Masked
)

// JSON — кодек значений по умолчанию.
var JSON Codec = engine.JSON

// Open открывает базу (файл создаётся, если его нет). Настройки необязательны.
func Open(path string, opts ...Options) (*DB, error) { return engine.Open(path, opts...) }

// NewTable — таблица name с записями типа T.
func NewTable[T any](db *DB, name string) Table[T] { return engine.NewTable[T](db, name) }

// NewValue — одиночная запись key в коллекции coll (настройки, счётчик).
func NewValue[T any](db *DB, coll, key string) Value[T] { return engine.NewValue[T](db, coll, key) }

// And — группа условий, которые должны выполняться все.
func And() *Filter { return engine.And() }

// Or — группа условий, из которых должно выполняться хотя бы одно.
func Or() *Filter { return engine.Or() }

// Check проверяет файл базы, ничего не меняя и без блокировки.
func Check(path string) (Report, error) { return engine.Check(path) }

// VerifyBackup проверяет бэкап (DB.Backup или файл базы).
func VerifyBackup(r io.Reader) (Report, error) { return engine.VerifyBackup(r) }

// RestoreBackup ставит проверенный бэкап на место закрытой базы path; прежний файл
// копируется в snapshots/ (путь копии — в ответе).
func RestoreBackup(path string, r io.Reader) (string, error) { return engine.RestoreBackup(path, r) }

// OpenDir открывает каталог баз: каждая база — файл <имя>.vdb.
func OpenDir(path string, opts ...Options) (*Dir, error) { return engine.OpenDir(path, opts...) }

// OpenLSM открывает каталог LSM-хранилища.
func OpenLSM(dir string, opts ...LSMOptions) (*LSM, error) { return lsm.Open(dir, opts...) }
