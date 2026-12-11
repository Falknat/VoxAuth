package engine

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Ошибка движка — потеря данных приложения, глазами её не увидеть: проверяем переоткрытие,
// оборванный и битый хвост, уплотнение и параллельную запись.

func open(t *testing.T, path string) *DB {
	t.Helper()
	d, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func put(t *testing.T, d *DB, coll, key, val string) {
	t.Helper()
	if err := d.Tx(func(tx *Tx) error { tx.Put(coll, key, []byte(val)); return nil }); err != nil {
		t.Fatal(err)
	}
}

func get(d *DB, coll, key string) string {
	b, err := d.Get(coll, key)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(b)
}

func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	d.Lazy("log")
	put(t, d, "users", "1", `{"a":1}`)
	put(t, d, "users", "2", `{"a":2}`)
	put(t, d, "users", "1", `{"a":3}`)
	put(t, d, "log", "x", "lazy")
	if err := d.Tx(func(tx *Tx) error {
		tx.Delete("users", "2")
		tx.Put("groups", "g", nil)
		tx.Delete("users", "nope")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.Close()

	d = open(t, path)
	if got := get(d, "users", "1"); got != `{"a":3}` {
		t.Fatalf("users/1 = %s", got)
	}
	if d.Has("users", "2") || !d.Has("groups", "g") || get(d, "log", "x") != "lazy" {
		t.Fatal("после переоткрытия индекс не совпал")
	}
	if got := fmt.Sprint(d.Collections()); got != "[groups log users]" {
		t.Fatalf("коллекции %s", got)
	}
}

// Каждая возможная точка обрыва последнего пакета: прежние целы, последний — целиком или
// никак, перед обрезкой хвоста — копия файла.
func TestTornTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.vdb")
	d := open(t, path)
	put(t, d, "c", "a", "1")
	put(t, d, "c", "b", "2")
	before := d.Stats().Size
	if err := d.Tx(func(tx *Tx) error {
		tx.Put("c", "x", []byte("новое"))
		tx.Put("c", "y", []byte("пакет"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	full, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for cut := before; cut < int64(len(full)); cut++ {
		if err := os.WriteFile(path, full[:cut], 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := Open(path, Options{})
		if err != nil {
			t.Fatalf("обрыв на %d: %v", cut, err)
		}
		if get(d, "c", "a") != "1" || get(d, "c", "b") != "2" {
			t.Fatalf("обрыв на %d: прежние пакеты потеряны", cut)
		}
		if d.Has("c", "x") || d.Has("c", "y") {
			t.Fatalf("обрыв на %d: половина пакета применилась", cut)
		}
		// после обрезки база пишется дальше и переоткрывается (без fsync: Close сбросит)
		d.Lazy("c")
		put(t, d, "c", "z", "после")
		d.Close()
		d = open(t, path)
		if get(d, "c", "z") != "после" {
			t.Fatalf("обрыв на %d: запись после обрезки потеряна", cut)
		}
		d.Close()
	}
	snaps, _ := os.ReadDir(filepath.Join(dir, "snapshots"))
	if len(snaps) == 0 {
		t.Fatal("нет копии файла перед обрезкой хвоста")
	}
}

// Испорченный байт в последнем пакете — пакет отброшен по CRC.
func TestCorruptByte(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	put(t, d, "c", "a", "1")
	put(t, d, "c", "b", "2")
	d.Close()
	b, _ := os.ReadFile(path)
	b[len(b)-1] ^= 0xff
	os.WriteFile(path, b, 0o600)
	d = open(t, path)
	if get(d, "c", "a") != "1" || d.Has("c", "b") {
		t.Fatal("битый пакет должен отброситься, прежние — остаться")
	}
}

// Порча посреди файла (битый сектор): теряется только испорченный пакет, пакеты после него
// читаются, файл переписывается без дыры, копия исходного — в snapshots.
func TestCorruptMiddle(t *testing.T) {
	cases := []struct {
		name  string
		frame int // какой пакет портить (с нуля)
		at    int // смещение внутри кадра: 0 — длина, 20 — тело
	}{
		{"тело", 2, 20},
		{"длина", 2, 0},
		{"первый пакет", 0, 20},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "t.vdb")
			d := open(t, path)
			var offs []int64
			for i := range 5 {
				offs = append(offs, d.Stats().Size)
				put(t, d, "c", strconv.Itoa(i), fmt.Sprintf(`{"n":%d}`, i))
			}
			d.Close()
			b, _ := os.ReadFile(path)
			b[offs[c.frame]+int64(c.at)] ^= 0x5a
			os.WriteFile(path, b, 0o600)

			r, err := Check(path)
			if err != nil || len(r.Damaged) != 1 || r.Tail != 0 {
				t.Fatalf("Check: %+v, %v", r, err)
			}
			d = open(t, path)
			for i := range 5 {
				if got := d.Has("c", strconv.Itoa(i)); got != (i != c.frame) {
					t.Fatalf("запись %d: есть=%v", i, got)
				}
			}
			put(t, d, "c", "new", "1")
			d.Close()
			if r, _ := Check(path); len(r.Damaged) != 0 || r.Tail != 0 {
				t.Fatalf("после открытия файл должен быть переписан без дыры: %+v", r)
			}
			d = open(t, path)
			if d.Len("c") != 5 || get(d, "c", "new") != "1" {
				t.Fatal("после переписывания данные не совпали")
			}
			snaps, _ := os.ReadDir(filepath.Join(dir, "snapshots"))
			if len(snaps) != 1 {
				t.Fatalf("снимков %d, ждали 1 (копия повреждённого файла)", len(snaps))
			}
		})
	}
}

func TestNotOurFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	os.WriteFile(path, []byte(`{"users":[]}`), 0o600)
	if _, err := Open(path, Options{}); err == nil {
		t.Fatal("чужой файл не должен открыться (и тем более обрезаться)")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"users":[]}` {
		t.Fatal("чужой файл изменён")
	}
}

func TestCompact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	big := make([]byte, 4096)
	for i := range 2000 {
		if err := d.Tx(func(tx *Tx) error {
			tx.Put("c", strconv.Itoa(i%10), big)
			tx.Put("n", "last", []byte(strconv.Itoa(i)))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	put(t, d, "c", "0", "итог")
	if err := d.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := d.Stats()
	if st.Garbage > 1<<10 || st.Size > 64<<10 {
		t.Fatalf("после уплотнения: размер %d, мусор %d", st.Size, st.Garbage)
	}
	put(t, d, "c", "1", "после")
	d.Close()

	// остаток прерванного уплотнения не мешает и удаляется
	os.WriteFile(path+compactSuffix, []byte("мусор"), 0o600)
	d = open(t, path)
	if _, err := os.Stat(path + compactSuffix); err == nil {
		t.Fatal(".compact не удалён")
	}
	if get(d, "c", "0") != "итог" || get(d, "c", "1") != "после" || get(d, "n", "last") != "1999" || d.Len("c") != 10 {
		t.Fatal("после уплотнения данные не совпали")
	}
}

// Параллельные пакеты при фоновом уплотнении: ничего не теряется.
func TestConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	val := make([]byte, 2048)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 300 {
				key := fmt.Sprintf("%d-%d", w, i%20)
				if err := d.Tx(func(tx *Tx) error { tx.Put("c", key, val); return nil }); err != nil {
					t.Error(err)
					return
				}
				if _, err := d.Get("c", key); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 5 {
			if err := d.Compact(context.Background()); err != nil {
				t.Error(err)
			}
		}
	}()
	wg.Wait()
	d.Close()
	d = open(t, path)
	if n := d.Len("c"); n != 160 {
		t.Fatalf("записей %d, ждали 160", n)
	}
}

func TestTable(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	type box struct {
		Addr  string `json:"addr"`
		Quota int    `json:"quota"`
	}
	boxes := NewTable[box](d, "boxes")
	boxes.Put("b@x", box{"b@x", 1})
	boxes.Put("a@x", box{"a@x", 2})
	list, err := boxes.List()
	if err != nil || len(list) != 2 || list[0].Addr != "a@x" {
		t.Fatalf("List = %v, %v", list, err)
	}
	cfg := NewValue[box](d, "settings", "mail")
	v := box{Quota: 7}
	if ok, _ := cfg.Load(&v); ok || v.Quota != 7 {
		t.Fatal("нет записи — dst не трогается")
	}
	cfg.Set(box{Addr: "x"})
	if ok, _ := cfg.Load(&v); !ok || v.Addr != "x" {
		t.Fatal("Setting не прочитался")
	}
}

// Секреты не должны уйти в просмотр; порядок полей (колонки таблицы) — сохраниться; поиск
// по скрытому значению — не находить.
func TestSecrets(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	type user struct {
		Login string            `json:"login"`
		Hash  string            `json:"password_hash"`
		Relay map[string]string `json:"relay"`
		Accs  map[string]any    `json:"accounts"`
		Empty string            `json:"empty_secret"`
	}
	users := NewTable[user](d, "users").Secret("password_hash", "relay.password", "accounts.*.key", "empty_secret")
	users.Put("1", user{Login: "root", Hash: "pbkdf2$секрет", Relay: map[string]string{"host": "smtp", "password": "p@ss"},
		Accs: map[string]any{"prod": map[string]string{"key": "PEM", "kid": "k1"}}})
	kv, err := d.Show("users", "1")
	if err != nil {
		t.Fatal(err)
	}
	s := string(kv.Val)
	for _, leak := range []string{"секрет", "p@ss", "PEM"} {
		if strings.Contains(s, leak) {
			t.Fatalf("секрет в показе: %s", s)
		}
	}
	if !strings.Contains(s, `"kid":"k1"`) || !strings.Contains(s, `"host":"smtp"`) || !strings.Contains(s, `"empty_secret":""`) {
		t.Fatalf("лишнее скрыто: %s", s)
	}
	if !strings.HasPrefix(s, `{"login":"root","password_hash":`) {
		t.Fatalf("порядок полей потерян: %s", s)
	}
	list, _, _ := d.Page("users", PageOptions{Limit: 10, Match: func(_ string, shown []byte) bool { return strings.Contains(string(shown), "секрет") }})
	if len(list) != 0 {
		t.Fatal("поиск нашёл запись по скрытому значению")
	}
	for i := range 5 {
		users.Put(strconv.Itoa(i+2), user{Login: "u"})
	}
	page, next, _ := d.Page("users", PageOptions{Limit: 3})
	if len(page) != 3 || next != page[2].Key {
		t.Fatalf("страница: %d, next %q", len(page), next)
	}
	rest, next, _ := d.Page("users", PageOptions{After: next, Limit: 10})
	if len(rest) != 3 || next != "" {
		t.Fatalf("вторая страница: %d, next %q", len(rest), next)
	}
}

// Ключи по порядку ведутся при записи (вставка и удаление бинарным поиском): после любой
// смеси операций, уплотнения и переоткрытия они совпадают с честной сортировкой.
func TestKeysOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	want := map[string]bool{}
	rnd := rand.New(rand.NewPCG(1, 2))
	check := func(stage string) {
		t.Helper()
		keys := slices.Sorted(maps.Keys(want))
		if got := d.Keys("c"); !slices.Equal(got, keys) {
			t.Fatalf("%s: Keys не совпали: %d против %d", stage, len(got), len(keys))
		}
		var paged []string
		after := ""
		for {
			page, next, err := d.Page("c", PageOptions{After: after, Limit: 7})
			if err != nil {
				t.Fatal(err)
			}
			for _, kv := range page {
				paged = append(paged, kv.Key)
			}
			if next == "" {
				break
			}
			after = next
		}
		if !slices.Equal(paged, keys) {
			t.Fatalf("%s: постраничное чтение не совпало", stage)
		}
	}
	d.Keys("c") // ключи построены — дальше ведутся при записи
	for i := range 2000 {
		k := strconv.Itoa(rnd.IntN(300))
		if rnd.IntN(3) == 0 {
			d.Tx(func(tx *Tx) error { tx.Delete("c", k); return nil })
			delete(want, k)
		} else {
			put(t, d, "c", k, `{}`)
			want[k] = true
		}
		if i%250 == 0 {
			check("шаг " + strconv.Itoa(i))
		}
	}
	check("после записи")
	if err := d.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	check("после уплотнения")
	d.Close()
	d = open(t, path)
	check("после переоткрытия")
}

// Вторичные индексы: выборка совпадает с честным перебором после замен, удалений, уплотнения
// и переоткрытия; индекс, объявленный над готовыми данными, строится сам.
func TestIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	type box struct {
		Domain string   `json:"domain"`
		Date   string   `json:"date"`
		Tags   []string `json:"tags"`
	}
	declare := func(d *DB) Table[box] {
		return NewTable[box](d, "boxes").
			Index("domain").
			IndexFunc("date", func(b box) []string { return []string{b.Date} }).
			Index("tags")
	}
	keys := func(tab Table[box], f *Filter) []string {
		t.Helper()
		list, err := tab.Query().Where(f).All()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, b := range list {
			out = append(out, b.Domain+"/"+b.Date)
		}
		return out
	}

	d := open(t, path)
	boxes := declare(d)
	boxes.Put("1", box{Domain: "x.ru", Date: "2026-01-01", Tags: []string{"vip", "old"}})
	boxes.Put("2", box{Domain: "x.ru", Date: "2026-02-01"})
	boxes.Put("3", box{Domain: "y.ru", Date: "2026-03-01", Tags: []string{"vip"}})
	boxes.Put("2", box{Domain: "y.ru", Date: "2026-02-01"}) // замена: из x.ru в y.ru
	boxes.Delete("3")

	check := func(stage string) {
		t.Helper()
		cases := []struct {
			name string
			f    *Filter
			want string
		}{
			{"domain=x", And().Eq("domain", "x.ru"), "[x.ru/2026-01-01]"},
			{"domain=y", And().Eq("domain", "y.ru"), "[y.ru/2026-02-01]"},
			{"domain^x", And().Prefix("domain", "x"), "[x.ru/2026-01-01]"},
			{"date>=", And().Gte("date", "2026-02-01"), "[y.ru/2026-02-01]"},
			{"date<=", And().Lte("date", "2026-01-31"), "[x.ru/2026-01-01]"},
			{"tags=vip", And().Eq("tags", "vip"), "[x.ru/2026-01-01]"}, // «3» удалён — его vip ушёл из индекса
			{"old и y", And().Eq("tags", "old").Eq("domain", "y.ru"), "[]"},
			{"old или y", Or().Eq("tags", "old").Eq("domain", "y.ru"), "[x.ru/2026-01-01 y.ru/2026-02-01]"},
			{"без условий", nil, "[x.ru/2026-01-01 y.ru/2026-02-01]"},
		}
		for _, c := range cases {
			if got := fmt.Sprint(keys(boxes, c.f)); got != c.want {
				t.Fatalf("%s: %s → %s, ждали %s", stage, c.name, got, c.want)
			}
		}
	}
	check("после записи")

	for i := range 10 {
		boxes.Put(fmt.Sprintf("p%02d", i), box{Domain: "z.ru"})
	}
	page, _ := boxes.Query().Eq("domain", "z.ru").Limit(4).Rows()
	next := page[len(page)-1].Key
	rest, _ := boxes.Query().Eq("domain", "z.ru").After(next).Rows()
	if len(page) != 4 || next != "p03" || len(rest) != 6 {
		t.Fatalf("курсор: %d, %q, %d", len(page), next, len(rest))
	}
	if got, err := boxes.Query().Eq("nope", "x").All(); err != nil || len(got) != 0 {
		t.Fatalf("поле без индекса: %v %v", got, err)
	}
	for i := range 10 {
		boxes.Delete(fmt.Sprintf("p%02d", i))
	}

	if err := d.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	check("после уплотнения")
	d.Close()

	d = open(t, path)
	boxes = declare(d)
	check("после переоткрытия")
}
