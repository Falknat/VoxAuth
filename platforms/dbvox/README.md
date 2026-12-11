# dbVox

Встроенная база данных для Go без внешних зависимостей. Один файл на базу, таблицы с типами,
запросы цепочкой методов, пакеты «всё или ничего», ревизии, миграции, онлайн-бэкап. Подключается
как пакет — сервер не нужен.

```go
db, err := dbvox.Open("data/app.vdb")
defer db.Close()

users := dbvox.NewTable[User](db, "users").Key("id").Serial("id").Unique("email").Index("city")

id, err := users.Insert(&User{Email: "anna@x", City: "Томск", Age: 30})
anna, ok, err := users.Get(dbvox.ID(int64(id)))

list, err := users.Query().
	Eq("city", "Томск").
	Gte("age", 18).
	OrderByDesc("age").
	Limit(20).
	All()
```

Версия v0.x — API ещё может меняться.

---

## Подключение

Модуль `dbvox`, импорт — `import "dbvox"`. Пока он не опубликован, подключается из папки — через
`go.work` рядом с проектами:

```
go work init ./myapp ./dbVox
```

---

## Справочник

### База

```
dbvox.Open(path, opts...)         — открыть базу (файл и папка создаются)
db.Close()                        — дождаться фоновых задач, сбросить на диск, закрыть
db.Tx(func(tx) error)             — пакет: всё внутри пишется вместе или не пишется вовсе
db.Migrate(n, func(tx) error)     — миграция данных n: один раз, атомарно, по порядку
db.SchemaVersion()                — номер последней выполненной миграции
db.Backup(ctx, w)                 — онлайн-копия файла в w, запись не останавливается
db.Export(ctx) / db.Replace(ctx, data) — выгрузка в JSON / замена содержимого из выгрузки
db.Compact(ctx)                   — уплотнить файл (обычно — само, в фоне)
db.Snapshot(reason)               — копия в snapshots/ рядом с базой
db.Stats()                        — размеры, коллекции, счётчики операций, fsync, уплотнений
db.Collections()                  — имена коллекций
db.Show(coll, key) / db.Page(coll, PageOptions{…}) — просмотр для админки, секреты скрыты
db.Path()                         — путь к файлу
db.SetCipher(&dbvox.Cipher{…})    — шифровать значения в файле (ниже)

dbvox.Check(path)                 — проверить файл, ничего не меняя
dbvox.VerifyBackup(r)             — проверить бэкап
dbvox.RestoreBackup(path, r)      — поставить бэкап на место закрытой базы
dbvox.OpenDir(path, opts...)      — папка с базами по имени: dir.DB("users"), Names, Export, Restore, Close
```

Настройки — все необязательные:

```go
dbvox.Open(path, dbvox.Options{
	ReadOnly:   true,                // только чтение, без захвата файла
	LazySync:   time.Second,         // как часто сбрасывать Lazy-таблицы (по умолчанию 500 мс)
	CompactMin: 8 << 20,             // не уплотнять, пока мусора меньше (по умолчанию 1 МБ)
	Logger:     logger,              // *slog.Logger (по умолчанию slog.Default())
	OnLocked:   func(string) error { return errors.New("сервис уже запущен") },
})
```

Шифр значений — по желанию, ключ и алгоритм свои. База пишет в файл то, что вернул `Seal`, а
индексы, `Key`, `Serial`, `Unique` и `Secret` работают с открытым текстом. В файле зашифрованное
значение помечено нулевым байтом, поэтому коллекции можно шифровать выборочно, а чтению имя
коллекции не нужно. Уплотнение переносит шифр, не открывая его.

```go
db.SetCipher(&dbvox.Cipher{
	Seal: func(coll string, plain []byte) ([]byte, error) {
		if coll == "settings" {
			return nil, nil // nil — эта коллекция пишется открытой
		}
		return aesgcm.Seal(key, plain)
	},
	Open: func(sealed []byte) ([]byte, error) { return aesgcm.Open(key, sealed) },
})
```

- Шифр задаётся сразу после `Open`, до объявления таблиц: индексы строятся из записей файла.
- Без шифра значения читаются как есть, и метка не проверяется. Поэтому кодек, чьи значения
  могут начинаться с нулевого байта, с шифром несовместим (JSON — совместим).
- Уже записанное не перешифровывается. Чтобы сменить ключ или включить шифр на старой базе,
  прочитайте записи и запишите их заново одним `db.Tx`, затем вызовите `db.Compact`: иначе
  прежние версии останутся в файле. На время перешифровки `Open` должен понимать оба ключа.
- Служебные коллекции (номера, кодеки, версия схемы) всегда открыты. `Backup` копирует файл
  как есть, с шифром; `Export` выгружает открытый текст.

### Таблица — объявление

Объявляется в коде при старте; в файл ничего не пишет. Индексы строятся сами по уже лежащим
записям — миграций для них не нужно.

```
dbvox.NewTable[T](db, "name")     — таблица записей T (хранятся в JSON)
  .Key("id")                      — ключ записи берётся из поля (как PRIMARY KEY)
  .Index("field")                 — индекс: ускоряет условия и порядок по полю
  .Search("field")                — индекс поиска по подстроке: ускоряет Contains
  .IndexFunc("name", fn)          — индекс по вычисленным значениям: fn(v T) []string
  .SearchFunc("name", fn)         — поиск по подстроке в вычисленных строках
  .Unique("field", ...)           — значение (или сочетание полей) не повторяется
  .Serial("id")                   — номер записи выдаёт база (для Insert)
  .Secret("field", ...)           — скрывать поле в Show и Page
  .Lazy()                         — писать без ожидания диска (сессии, «был в сети»)
  .Codec(c)                       — свой формат значений вместо JSON
```

Поле — путь через точку: `"city"`, `"owner.id"`, `"tags"` (массив — каждый элемент),
`"accounts.*.key"` (`*` — любой ключ или элемент). Индекс по целому полю сравнивает числами
(2 раньше 10), остальные — строками.

`Key(field)` — поле верхнего уровня (по json-имени), целое или строка; иначе паника при
объявлении. База берёт ключ из поля и сверяет их при каждой записи: `Put("7", User{ID: 5})` —
`ErrKeyMismatch`, пакет отклоняется целиком. Поле хранится в JSON записи как обычно.

- Поле целое — ключи сравниваются как числа (9 раньше 10) в `Range`, `List`, `Keys`, запросе
  без `OrderBy`, `After` и `Page`. Ключ такой таблицы — только `dbvox.ID(n)`: без
  ведущих нулей и `+`; `"007"` или `"x"` — `ErrName`. В файле ключ — та же десятичная строка,
  формат не меняется: записи с ключом-номером от `Serial` уже подходят.
- Поле строковое — порядок строковый, как без `Key`.
- `Eq`, `In`, `Gt`/`Gte`/`Lt`/`Lte`/`Between` и `OrderBy` по полю ключа идут по ключам, без
  вторичного индекса; `Index` на поле ключа не нужен (база напишет об этом в журнал).
- `Key("id").Serial("id")` — `Insert` ставит номер в поле, он же ключ. `Serial` и `Key` по
  разным полям — `Insert` берёт ключ из поля `Key`.
- При объявлении база сверяет уже лежащие записи. Есть ключи, не равные полю, — чтение и запись
  таблицы возвращают `ErrKeyMismatch` с первым таким ключом, в журнал пишется их число.
  Исправить — миграцией (запись внутри пакета `t.In(tx)` разрешена):

```go
raw := dbvox.NewTable[User](db, "users")              // та же коллекция без Key
users := dbvox.NewTable[User](db, "users").Key("id")
db.Migrate(3, func(tx *dbvox.Tx) error {
	for row, err := range raw.Range("", "") {
		if err != nil {
			return err
		}
		if row.Key != dbvox.ID(int64(row.Value.ID)) {
			raw.In(tx).Delete(row.Key)
			users.In(tx).Save(row.Value)
		}
	}
	return nil
})
```

### Таблица — чтение и запись

```
t.Get(key)               (T, bool, error)       — запись; false — нет
t.GetRev(key)            (T, rev, bool, error)  — запись и её ревизия
t.Has(key)               bool
t.Put(key, v)            error                  — создать или заменить
t.Save(v)                error                  — создать или заменить, ключ из поля Key
t.Insert(&v)             (id, error)            — новая запись с номером от базы (Serial)
t.Update(key, fn)        error                  — прочитать, изменить fn, записать; при гонке повторит
t.UpdateIf(key, rev, v)  error                  — записать, если ревизия не изменилась
t.Delete(key)            error                  — удалить; нет записи — nil
t.Range(start, end)      iter.Seq2[Row, error]  — обход по ключам [start, end), "" — без границы
t.List()                 ([]T, error)           — все записи (для небольших таблиц)
t.Len()                  int
t.Keys()                 []string               — ключи по возрастанию
t.Query()                *Query                 — выборка, см. ниже
t.In(tx)                 — та же таблица внутри db.Tx: Put, Save, Insert, Delete, Clear, Expect

dbvox.ID(n)              string                 — ключ из числа: users.Get(dbvox.ID(5))
```

`dbvox.ID(n)` — десятичная строка, единственный вид ключа таблицы с `Key` по целому полю:
`users.Get(dbvox.ID(5))`, `users.Delete(dbvox.ID(5))`, `users.Range(dbvox.ID(1), "")` — границы
сравниваются как числа. `Save` на таблице без `Key` возвращает ошибку.

### Запрос

Цепочка: условия → порядок → страница → результат. Условие по полю с индексом берётся из
индекса, без индекса — перебором записей: результат тот же, разница в скорости.

```
Условия (все сразу, как AND):
  .Eq(field, v)            = v                .Ne(field, v)          ≠ v (поле должно быть)
  .Gt / .Gte / .Lt / .Lte  > ≥ < ≤            .Between(field, a, b)  a ≤ поле ≤ b; nil — без границы
  .In(field, slice)        = любому из        .NotIn(field, slice)   ни одному из
  .Prefix(field, s)        начинается с s     .Contains(field, s)    содержит s, без учёта регистра
  .Has(field)              поле есть          .Missing(field)        поля нет (или null)
  .Or(func(f *Filter))     группа «любое из»  .Where(filter)         готовая группа dbvox.And()/Or()
  .When(cond, func(q))     добавить условия, только если cond         .Keep(func(key) bool)  фильтр по памяти приложения

Порядок и страница:
  .OrderBy(field)  .OrderByDesc(field)       — "" — по ключу; без значения — в конце
  .Limit(n)  .Offset(n)  .After(key)         — After: курсор, ключ последней записи прошлой страницы

Результат:
  .All()      ([]T, error)          .Rows()    ([]Row[T], error) — с ключами и ревизиями
  .First()    (T, bool, error)      .Keys()    ([]string, error)
  .Count()    (int, error)          .Exists()  (bool, error)     — Count не учитывает Limit/Offset
  .CountBy(field) (map[string]int, error)                        — сколько записей на каждое значение
  .Iter()     iter.Seq2[Row[T], error]                           — по одной, без загрузки всего
  .Update(func(*T) error) (int, error)                           — как UPDATE … WHERE, одним пакетом
  .Delete()   (int, error)                                       — как DELETE … WHERE, одним пакетом
```

Числа передавайте числами: `Gte("age", 18)`, не `"18"`. Группы условий:

```go
// city = 'Томск' AND (role = 'admin' OR age > 60)
q := users.Query().
	Eq("city", "Томск").
	Or(func(f *dbvox.Filter) { f.Eq("role", "admin").Gt("age", 60) })

// фильтры из формы: пустые — не применяются
q := users.Query().
	When(city != "", func(q *dbvox.Query[User]) { q.Eq("city", city) }).
	Between("age", ageFrom, ageTo) // nil — граница не задана
```

Страницы:

```go
rows, _ := users.Query().OrderBy("name").Limit(20).Rows()
next := rows[len(rows)-1].Key                       // курсор
rows2, _ := users.Query().OrderBy("name").After(next).Limit(20).Rows()
total, _ := users.Query().Count()
```

### Пакет (db.Tx)

```go
err := db.Tx(func(tx *dbvox.Tx) error {
	id := orders.In(tx).Insert(&order)
	users.In(tx).Put("anna", anna)
	stock.In(tx).Delete("item-7")
	return nil // ошибка — ничего не запишется
})
```

- всё внутри записывается одним кадром: после сбоя применено целиком или не применено вовсе;
- функция видит базу **до** пакета: свои `Put` через `Get` не видны;
- нарушен `Unique` — пакет отклонён целиком;
- для сырых коллекций без типа: `tx.Put(coll, key, []byte)`, `tx.Delete`, `tx.NextID(coll)`,
  `tx.Expect(coll, key, rev)`.

### Ревизии и гонки

У каждой записи есть ревизия — номер пакета, который записал её последним. Двое прочитали
запись, оба изменили — без защиты второй затрёт первого. `t.Update` защищает сам:

```go
users.Update("anna", func(u *User) error {
	u.Balance += 100
	return nil
}) // запись изменили между чтением и записью — прочитает заново и повторит
```

Вручную: `GetRev` → изменить → `UpdateIf(key, rev, v)`; изменили — `ErrConflict`.

### Миграции

```go
db.Migrate(1, func(tx *dbvox.Tx) error {
	for row, err := range users.Range("", "") {
		if err != nil {
			return err
		}
		u := row.Value
		u.Country = "ru"
		users.In(tx).Put(row.Key, u)
	}
	return nil
})
db.Migrate(2, migration2)
```

Каждая выполняется один раз (номер хранится в базе), вместе с номером — одним пакетом, строго по
порядку. Ошибка — ничего не меняется.

### Одиночная запись

```go
cfg := dbvox.NewValue[Settings](db, "settings", "app")
s := Settings{Theme: "light"}   // значения по умолчанию
found, err := cfg.Load(&s)      // поля из базы — поверх
err = cfg.Set(Settings{Theme: "dark"})
```

### Ошибки

Проверять через `errors.Is`; текст — для журнала, разбирать не нужно.

```
ErrNotFound   — записи нет (t.Get вместо неё возвращает false)
ErrLocked     — файл занят другим процессом
ErrClosed     — база закрыта            ErrReadOnly — запись в базу «только чтение»
ErrUnique     — повтор уникального поля; подробности — *dbvox.UniqueError: Coll, Index, Value, Key
ErrConflict   — запись изменилась;       подробности — *dbvox.ConflictError: Coll, Key, Want, Have
ErrCodec      — кодек таблицы не совпадает с записанным
ErrSealed     — значение зашифровано, а Open его не открыл (не тот ключ)
ErrKeyMismatch — ключ записи не равен полю Key (Put, пакет, Replace) или такие записи уже
                лежат в базе — нужна миграция
ErrName       — неверное имя коллекции, ключа или базы (и ключ не dbvox.ID в таблице с целым Key)
ErrFormat     — не файл dbVox или формат новее известного
ErrTooLarge   — пакет больше 256 МБ
```

```go
var ue *dbvox.UniqueError
if errors.As(err, &ue) {
	fmt.Println("занято поле", ue.Index, "у записи", ue.Key)
}
```

### LSM — для больших потоков

Метрики, аудит, журналы: миллионы упорядоченных ключей, которые не держатся в памяти. Без таблиц
и индексов — порядок ключей и есть индекс.

```go
l, err := dbvox.OpenLSM("data/metrics", dbvox.LSMOptions{SyncEvery: 500 * time.Millisecond})
b := &dbvox.LSMBatch{}
b.Put("cpu/agent1/2026-10-26T20:00", []byte("12.5"))
l.Apply(b)
v, ok, err := l.Get("cpu/agent1/2026-10-26T20:00")
for e, err := range l.RangePrefix("cpu/agent1/") { ... }   // внутри цикла в этот LSM не писать
```

Ещё: `l.Range(start, end)`, `l.Estimate(prefix)`, `l.Flush()`, `l.Stats()`, `l.Close()`.

### Просмотр в админке (`dbvox/web`)

JSON API для страницы «База» в админке продукта. Страницу рисует продукт, вход и права проверяет
он же — обработчик ставится за его проверку админа. Секреты (`Secret`) приходят как `••••`;
`Options.Reveal` — показывать их как есть (решает продукт). То же без HTTP —
`PageOptions.Reveal` и `db.ShowRaw`.

```go
import dbweb "dbvox/web"

h := dbweb.Handler(db, dbweb.Options{Compact: true}) // Compact — разрешить уплотнение
mux.Handle("/admin/api/db/", adminOnly(http.StripPrefix("/admin/api/db", h)))
```

| Запрос | Ответ |
|---|---|
| `GET /` | `{file, stats}` — размер, живые данные, мусор, коллекции |
| `GET /records?coll=&after=&limit=&q=&field=&op=&value=` | `{records: [{key, size, value}], next, total}`; `op` — `eq`, `prefix`, `contains` |
| `GET /record?coll=&key=` | `{key, size, value}` |
| `GET /check` | отчёт проверки CRC, ничего не меняя |
| `POST /compact` | уплотнить (стереть мусор); ответ — как `GET /` |

Ошибки — `{code, message}`: `bad_filter` (400), `not_found` (404), `internal` (500).

---

## Надёжность и скорость

После каждого пакета база ждёт, пока диск подтвердит запись (fsync): подтверждённое переживает
выключение питания. Это главная цена записи; чтение диска не ждёт — индекс в памяти.

| Операция | Порядок времени |
|---|---|
| `Get`, запрос по индексу, `Count` | микросекунды – сотни микросекунд |
| запрос по полю без индекса | перебор всех записей таблицы |
| `Put` / пакет из 100 записей | один fsync (на обычном SSD под Windows ~6 мс) |
| запись в `Lazy`-таблицу | десятки микросекунд |
| открытие базы на 100 тысяч записей | десятки миллисекунд |

Запись не мешает чтению: пока пакет пишется на диск и ждёт fsync, чтения идут; индекс
обновляется на микросекунды, когда диск уже подтвердил пакет, — неподтверждённое читатели не
видят. Писатели идут по одному. Уплотнение файла тоже идёт, не останавливая чтение.

Быстро писать: много изменений — одним `db.Tx`; то, что можно потерять за последние доли
секунды, — `Lazy()`. Часто фильтруете по полю — `Index` на него.

Все ключи держатся в памяти, значения — на диске: база рассчитана на сотни тысяч – миллионы
записей. Пишет один процесс (второй получит `ErrLocked`), читать с `ReadOnly` может кто угодно.

После сбоя недописанный пакет отбрасывается, битые участки посреди файла пропускаются, файл
чинится — исходный всегда сначала копируется в `snapshots/`.

---

## Формат и совместимость

Файл — журнал пакетов, только дописывается; каждый пакет — кадр с CRC. Версии формата:

| Версия | Сигнатура | Что добавлено |
|---|---|---|
| 1 | `VSDB` | запись и удаление |
| 2 | `VSDB` | номера `Serial` |
| 3 | `DVOX` | ревизии записей |

Новый код открывает любой старый файл; открытый на запись старый файл тихо переводится в текущий
формат, перед этим копия кладётся в `snapshots/<база>-upgrade-vN-…`. Так же и каталоги LSM.

Менять формат: поднять `Version` в `internal/storage/format.go`, научить чтение старых версий,
записать эталон новой (`DBVOX_GOLDEN=1 go test ./internal/... -run TestWriteGolden`). Старые
эталоны в `testdata/` не трогать — `TestGolden` ловит поломку чтения.

---

## Разработка

```
go test ./...                                    — тесты (-short — быстрее)
go test ./internal/engine -run '^$' -bench .     — бенчмарки базы
go test ./internal/lsm -run '^$' -bench .        — бенчмарки LSM
go test ./internal/storage -run '^$' -fuzz FuzzScanAll -fuzztime 1m
go test ./internal/storage -run '^$' -fuzz FuzzDecodeBody -fuzztime 1m
go test ./internal/lsm -run '^$' -fuzz FuzzSegment -fuzztime 1m
```

Структура: `dbvox.go` — весь публичный API; `examples/` — примеры использования (они же тесты:
`go test ./examples`); `internal/engine` — база, таблицы, запросы;
`internal/lsm` — LSM; `internal/storage` — формат файла и работа с диском.
