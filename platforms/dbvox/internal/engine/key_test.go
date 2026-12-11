package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type keyUser struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Age  int    `json:"age"`
}

type keyDomain struct {
	Name  string `json:"name"`
	Owner int    `json:"owner"`
}

func idsOf(us []keyUser) []int {
	out := make([]int, len(us))
	for i, u := range us {
		out[i] = u.ID
	}
	return out
}

func TestKeySaveGet(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	users := NewTable[keyUser](d, "users").Key("id")
	domains := NewTable[keyDomain](d, "domains").Key("name")
	must(t, users.Save(keyUser{ID: 5, Name: "anna"}))
	must(t, domains.Save(keyDomain{Name: "x.ru", Owner: 5}))
	if u, ok, err := users.Get(ID(5)); err != nil || !ok || u.Name != "anna" {
		t.Fatalf("Get(ID(5)): %v %v %v", u, ok, err)
	}
	if v, ok, err := domains.Get("x.ru"); err != nil || !ok || v.Owner != 5 {
		t.Fatalf("Get(x.ru): %v %v %v", v, ok, err)
	}
	must(t, d.Tx(func(tx *Tx) error {
		users.In(tx).Save(keyUser{ID: 6, Name: "boris"})
		return nil
	}))
	must(t, users.Delete(ID(5)))
	if keys := d.Keys("users"); !slices.Equal(keys, []string{"6"}) {
		t.Fatalf("Keys: %v", keys)
	}
	if err := NewTable[keyUser](d, "raw").Save(keyUser{ID: 1}); err == nil {
		t.Fatal("Save без Key: нет ошибки")
	}
}

func TestKeyNumericOrder(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	users := NewTable[keyUser](d, "users").Key("id")
	for _, n := range []int{10, 2, 11, 1, 9} {
		must(t, users.Save(keyUser{ID: n}))
	}
	want := []int{1, 2, 9, 10, 11}
	var got []int
	for r, err := range users.Range(ID(1), "") {
		must(t, err)
		got = append(got, r.Value.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Range: %v", got)
	}
	got = nil
	for r, err := range users.Range(ID(2), ID(11)) {
		must(t, err)
		got = append(got, r.Value.ID)
	}
	if !slices.Equal(got, []int{2, 9, 10}) {
		t.Fatalf("Range [2, 11): %v", got)
	}
	list, err := users.List()
	must(t, err)
	if !slices.Equal(idsOf(list), want) {
		t.Fatalf("List: %v", idsOf(list))
	}
	all, err := users.Query().All()
	must(t, err)
	if !slices.Equal(idsOf(all), want) {
		t.Fatalf("Query: %v", idsOf(all))
	}
	page, err := users.Query().After(ID(9)).Limit(2).All()
	must(t, err)
	if !slices.Equal(idsOf(page), []int{10, 11}) {
		t.Fatalf("After(9): %v", idsOf(page))
	}
	var shown []string
	after := ""
	for {
		kv, next, err := d.Page("users", PageOptions{After: after, Limit: 2})
		must(t, err)
		for _, x := range kv {
			shown = append(shown, x.Key)
		}
		if next == "" {
			break
		}
		after = next
	}
	if !slices.Equal(shown, []string{"1", "2", "9", "10", "11"}) {
		t.Fatalf("Page: %v", shown)
	}
	for _, err := range users.Range("x", "") {
		if !errors.Is(err, ErrName) {
			t.Fatalf("Range(x): %v, ждали ErrName", err)
		}
	}
}

func TestKeyNumericSecondaryIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	users := NewTable[keyUser](d, "users").Key("id").Index("age")
	for _, n := range []int{10, 2, 11, 1, 9} {
		must(t, users.Save(keyUser{ID: n, Age: n % 2, Name: "n" + ID(int64(n))}))
	}
	must(t, d.Close())
	d = open(t, path)
	users = NewTable[keyUser](d, "users").Index("age").Index("name").Key("id")
	got, err := users.Query().Eq("age", 0).All()
	must(t, err)
	if !slices.Equal(idsOf(got), []int{2, 10}) {
		t.Fatalf("Eq(age): %v", idsOf(got))
	}
	got, err = users.Query().Eq("age", 1).Ne("name", "n9").After(ID(1)).All()
	must(t, err)
	if !slices.Equal(idsOf(got), []int{11}) {
		t.Fatalf("Eq+Ne+After: %v", idsOf(got))
	}
	must(t, users.Save(keyUser{ID: 3, Age: 1}))
	got, err = users.Query().Eq("age", 1).All()
	must(t, err)
	if !slices.Equal(idsOf(got), []int{1, 3, 9, 11}) {
		t.Fatalf("после вставки: %v", idsOf(got))
	}
}

func TestKeyMismatch(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	users := NewTable[keyUser](d, "users").Key("id")
	if err := users.Put("7", keyUser{ID: 5}); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Put(7, ID 5): %v", err)
	}
	must(t, users.Put("5", keyUser{ID: 5}))
	err := d.Tx(func(tx *Tx) error {
		users.In(tx).Save(keyUser{ID: 1})
		users.In(tx).Put("8", keyUser{ID: 9})
		return nil
	})
	if !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("пакет с расхождением: %v", err)
	}
	if users.Has("1") {
		t.Fatal("пакет с расхождением записан частично")
	}
	for _, k := range []string{"007", "x", "+5", "-0"} {
		if err := d.Tx(func(tx *Tx) error { tx.Put("users", k, []byte(`{"id":7}`)); return nil }); !errors.Is(err, ErrName) {
			t.Fatalf("ключ %q: %v, ждали ErrName", k, err)
		}
	}
	must(t, users.Save(keyUser{ID: -3}))
	if keys := d.Keys("users"); !slices.Equal(keys, []string{"-3", "5"}) {
		t.Fatalf("отрицательные: %v", keys)
	}
}

type serialPair struct {
	ID   int    `json:"id"`
	Code string `json:"code"`
}

func TestKeySerial(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	users := NewTable[keyUser](d, "users").Key("id").Serial("id")
	var keys []string
	for range 11 {
		u := keyUser{Name: "u"}
		n, err := users.Insert(&u)
		must(t, err)
		if u.ID != int(n) || !users.Has(ID(int64(n))) {
			t.Fatalf("Insert: номер %d, поле %d", n, u.ID)
		}
		keys = append(keys, ID(int64(n)))
	}
	if got := d.Keys("users"); !slices.Equal(got, keys) {
		t.Fatalf("Keys: %v", got)
	}
	codes := NewTable[serialPair](d, "codes").Key("code").Serial("id")
	v := serialPair{Code: "abc"}
	n, err := codes.Insert(&v)
	must(t, err)
	if r, ok, _ := codes.Get("abc"); !ok || r.ID != int(n) {
		t.Fatalf("Serial и Key по разным полям: %v %v", r, ok)
	}
}

func TestKeyQuery(t *testing.T) {
	dir := t.TempDir()
	plain := open(t, filepath.Join(dir, "a.vdb"))
	indexed := open(t, filepath.Join(dir, "b.vdb"))
	a := NewTable[keyUser](plain, "users").Key("id")
	// без Key: условия по id идут через вторичный индекс, порядок ключей — строковый
	b := NewTable[keyUser](indexed, "users").Index("id")
	for _, n := range []int{10, 2, 11, 1, 9, 30} {
		must(t, a.Save(keyUser{ID: n, Age: n % 3}))
		must(t, b.Put(ID(int64(n)), keyUser{ID: n, Age: n % 3}))
	}
	cases := map[string]func(q *Query[keyUser]) *Query[keyUser]{
		"Eq":       func(q *Query[keyUser]) *Query[keyUser] { return q.Eq("id", 9) },
		"EqStr":    func(q *Query[keyUser]) *Query[keyUser] { return q.Eq("id", "10") },
		"EqNone":   func(q *Query[keyUser]) *Query[keyUser] { return q.Eq("id", 3) },
		"In":       func(q *Query[keyUser]) *Query[keyUser] { return q.In("id", []int{11, 1, 4}) },
		"Gt":       func(q *Query[keyUser]) *Query[keyUser] { return q.Gt("id", 9) },
		"GtFrac":   func(q *Query[keyUser]) *Query[keyUser] { return q.Gt("id", 9.5) },
		"Lte":      func(q *Query[keyUser]) *Query[keyUser] { return q.Lte("id", 10) },
		"Lt":       func(q *Query[keyUser]) *Query[keyUser] { return q.Lt("id", 10) },
		"Between":  func(q *Query[keyUser]) *Query[keyUser] { return q.Between("id", 2, 11) },
		"And":      func(q *Query[keyUser]) *Query[keyUser] { return q.Gte("id", 2).Eq("age", 0) },
		"Order":    func(q *Query[keyUser]) *Query[keyUser] { return q.OrderBy("id") },
		"OrderDsc": func(q *Query[keyUser]) *Query[keyUser] { return q.OrderByDesc("id").Limit(3) },
	}
	for name, fn := range cases {
		ra, err := fn(a.Query()).All()
		must(t, err)
		rb, err := fn(b.Query()).All()
		must(t, err)
		if !strings.HasPrefix(name, "Order") {
			slices.SortFunc(rb, func(x, y keyUser) int { return x.ID - y.ID })
		}
		if !slices.Equal(idsOf(ra), idsOf(rb)) {
			t.Errorf("%s: без индекса %v, с индексом %v", name, idsOf(ra), idsOf(rb))
		}
	}
	got, err := a.Query().Gt("id", 9).All()
	must(t, err)
	if !slices.Equal(idsOf(got), []int{10, 11, 30}) {
		t.Fatalf("Gt(9): %v", idsOf(got))
	}
	got, err = a.Query().OrderByDesc("id").All()
	must(t, err)
	if !slices.Equal(idsOf(got), []int{30, 11, 10, 9, 2, 1}) {
		t.Fatalf("OrderByDesc: %v", idsOf(got))
	}
	ds := NewTable[keyDomain](plain, "domains").Key("name")
	for _, n := range []string{"b", "a", "c"} {
		must(t, ds.Save(keyDomain{Name: n}))
	}
	if rs, _ := ds.Query().Gte("name", "b").All(); len(rs) != 2 || rs[0].Name != "b" {
		t.Fatalf("строковый ключ Gte: %v", rs)
	}
}

// Старый файл: записи через Put с ключом-строкой, Key объявлен позже.
func TestKeyOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	raw := NewTable[keyUser](d, "users")
	must(t, raw.Put("1", keyUser{ID: 1}))
	must(t, raw.Put("10", keyUser{ID: 10}))
	must(t, raw.Put("2", keyUser{ID: 2}))
	must(t, d.Close())

	d = open(t, path)
	users := NewTable[keyUser](d, "users").Key("id")
	list, err := users.List()
	must(t, err)
	if !slices.Equal(idsOf(list), []int{1, 2, 10}) {
		t.Fatalf("List: %v", idsOf(list))
	}
	must(t, d.Close())

	d = open(t, path)
	raw = NewTable[keyUser](d, "users")
	must(t, raw.Put("7", keyUser{ID: 5}))
	must(t, raw.Put("007", keyUser{ID: 8}))
	must(t, d.Close())

	d = open(t, path)
	users = NewTable[keyUser](d, "users").Key("id")
	if _, _, err := users.Get("1"); !errors.Is(err, ErrKeyMismatch) || !strings.Contains(err.Error(), "users/7") {
		t.Fatalf("Get при расхождении: %v", err)
	}
	if err := users.Save(keyUser{ID: 3}); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Save при расхождении: %v", err)
	}
	if _, err := users.Query().Count(); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Count при расхождении: %v", err)
	}
	raw = NewTable[keyUser](d, "users")
	must(t, d.Migrate(1, func(tx *Tx) error {
		for r, err := range raw.Range("", "") {
			if err != nil {
				return err
			}
			if k := ID(int64(r.Value.ID)); k != r.Key {
				raw.In(tx).Delete(r.Key)
				users.In(tx).Save(r.Value)
			}
		}
		return nil
	}))
	list, err = users.List()
	must(t, err)
	if !slices.Equal(idsOf(list), []int{1, 2, 5, 8, 10}) {
		t.Fatalf("после миграции: %v", idsOf(list))
	}
}

// Таблица с расхождениями: верхнеуровневые операции закрыты, запись через In(tx) разрешена,
// но каждая запись пакета проверяется; сырая таблица без Key читает всё.
func TestKeyBrokenTableAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	raw := NewTable[keyUser](d, "users")
	must(t, raw.Put("1", keyUser{ID: 1}))
	must(t, raw.Put("7", keyUser{ID: 5}))
	must(t, raw.Put("8", keyUser{ID: 6}))
	must(t, d.Close())

	d = open(t, path)
	users := NewTable[keyUser](d, "users").Key("id")
	raw = NewTable[keyUser](d, "users")
	isMismatch := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrKeyMismatch) {
			t.Fatalf("%s: %v, ждали ErrKeyMismatch", what, err)
		}
	}
	_, _, err := users.Get("1")
	isMismatch("Get", err)
	isMismatch("Put", users.Put("2", keyUser{ID: 2}))
	isMismatch("Save", users.Save(keyUser{ID: 2}))
	isMismatch("Delete", users.Delete("7"))
	_, err = users.Query().All()
	isMismatch("Query.All", err)
	_, err = users.Query().Keys()
	isMismatch("Query.Keys", err)
	for _, err := range users.Range("", "") {
		isMismatch("Range", err)
	}

	if list, err := raw.List(); err != nil || len(list) != 3 {
		t.Fatalf("сырая таблица: %v %v", list, err)
	}

	// внутри пакета: правильная запись проходит, неправильная отклоняет пакет целиком
	err = d.Tx(func(tx *Tx) error {
		users.In(tx).Save(keyUser{ID: 2})
		users.In(tx).Put("9", keyUser{ID: 3})
		return nil
	})
	isMismatch("пакет с неверной записью", err)
	if raw.Has("2") {
		t.Fatal("пакет с неверной записью записан частично")
	}

	// исправили одно расхождение — ошибка называет следующее
	must(t, d.Tx(func(tx *Tx) error {
		raw.In(tx).Delete("7")
		users.In(tx).Save(keyUser{ID: 5})
		return nil
	}))
	_, _, err = users.Get("1")
	if !errors.Is(err, ErrKeyMismatch) || !strings.Contains(err.Error(), "users/8") {
		t.Fatalf("после первого исправления: %v", err)
	}

	// исправили последнее — таблица снова работает
	must(t, d.Tx(func(tx *Tx) error {
		users.In(tx).Delete("8")
		users.In(tx).Save(keyUser{ID: 6})
		return nil
	}))
	if u, ok, err := users.Get("6"); err != nil || !ok || u.ID != 6 {
		t.Fatalf("после исправления: %v %v %v", u, ok, err)
	}
	if keys := users.Keys(); !slices.Equal(keys, []string{"1", "5", "6"}) {
		t.Fatalf("Keys: %v", keys)
	}
	must(t, users.Save(keyUser{ID: 10}))
}

// Export читает записи в числовом порядке, но Data — map: в JSON ключи идут строками.
func TestKeyExportOrder(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	users := NewTable[keyUser](d, "users").Key("id")
	for _, n := range []int{10, 2, 1, 9} {
		must(t, users.Save(keyUser{ID: n}))
	}
	var order []string
	for r, err := range d.Range("users", "", "") {
		must(t, err)
		order = append(order, r.Key)
	}
	if !slices.Equal(order, []string{"1", "2", "9", "10"}) {
		t.Fatalf("порядок чтения Export: %v", order)
	}
	exp, err := d.Export(context.Background())
	must(t, err)
	if len(exp["users"]) != 4 {
		t.Fatalf("Export: %v", exp["users"])
	}
	b, err := json.Marshal(exp["users"])
	must(t, err)
	if !strings.HasPrefix(string(b), `{"1":{"id":1`) || strings.Index(string(b), `"10"`) > strings.Index(string(b), `"2"`) {
		t.Fatalf("JSON выгрузки: %s", b)
	}
}

func TestKeyTableKeys(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	users := NewTable[keyUser](d, "users").Key("id")
	domains := NewTable[keyDomain](d, "domains").Key("name")
	raw := NewTable[keyUser](d, "raw")
	for _, n := range []int{10, -1, 2, 11, 1, 9} {
		must(t, users.Save(keyUser{ID: n}))
		must(t, raw.Put(ID(int64(n)), keyUser{ID: n}))
	}
	for _, n := range []string{"b", "a", "10", "9"} {
		must(t, domains.Save(keyDomain{Name: n}))
	}
	if got := users.Keys(); !slices.Equal(got, []string{"-1", "1", "2", "9", "10", "11"}) {
		t.Fatalf("числовые: %v", got)
	}
	if got := domains.Keys(); !slices.Equal(got, []string{"10", "9", "a", "b"}) {
		t.Fatalf("строковые: %v", got)
	}
	if got := raw.Keys(); !slices.Equal(got, []string{"-1", "1", "10", "11", "2", "9"}) {
		t.Fatalf("без Key: %v", got)
	}
	if got := NewTable[keyUser](d, "empty").Keys(); got != nil {
		t.Fatalf("пустая: %v", got)
	}
}

func TestKeyReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	users := NewTable[keyUser](d, "users").Key("id")
	must(t, users.Save(keyUser{ID: 1, Name: "anna"}))
	data := Data{"users": {"2": json.RawMessage(`{"id":3}`)}}
	if _, err := d.Replace(context.Background(), data); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("Replace: %v", err)
	}
	if u, ok, _ := users.Get("1"); !ok || u.Name != "anna" {
		t.Fatal("Replace с расхождением изменил базу")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "snapshots")); err == nil {
		t.Fatal("Replace с расхождением снял снимок")
	}
	exp, err := d.Export(context.Background())
	must(t, err)
	exp["users"]["2"] = json.RawMessage(`{"id":2}`)
	_, err = d.Replace(context.Background(), exp)
	must(t, err)
	if keys := d.Keys("users"); !slices.Equal(keys, []string{"1", "2"}) {
		t.Fatalf("после Replace: %v", keys)
	}
}

func TestKeyStats(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	NewTable[keyUser](d, "users").Key("id")
	NewTable[keyDomain](d, "domains").Key("name")
	b, err := json.Marshal(d.Stats().Collections)
	must(t, err)
	var cs []map[string]any
	must(t, json.Unmarshal(b, &cs))
	got := map[string]map[string]any{}
	for _, c := range cs {
		got[c["name"].(string)] = c
	}
	if got["users"]["key"] != "id" || got["users"]["key_numeric"] != true {
		t.Fatalf("users: %v", got["users"])
	}
	if _, has := got["domains"]["key_numeric"]; got["domains"]["key"] != "name" || has {
		t.Fatalf("domains: %v", got["domains"])
	}
}

func TestKeyBadField(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	for _, f := range []string{"nope", "a.b"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Key(%q): нет паники", f)
				}
			}()
			NewTable[keyUser](d, "users").Key(f)
		}()
	}
	type bad struct {
		F float64 `json:"f"`
	}
	defer func() {
		if recover() == nil {
			t.Error("Key по дробному полю: нет паники")
		}
	}()
	NewTable[bad](d, "bad").Key("f")
}
