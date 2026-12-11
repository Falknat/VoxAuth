package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
)

// Свойства таблиц: повтор номера или пропущенный повтор уникального поля — это две записи с
// одним номером или два аккаунта с одним логином. Проверяем выдачу, переживание
// уплотнения и перезапуска, отказ пакета целиком.

type rec struct {
	ID    int64  `json:"id"`
	Login string `json:"login,omitempty"`
	Owner int64  `json:"owner,omitempty"`
	Name  string `json:"name,omitempty"`
	Num   *int64 `json:"num,omitempty"`
}

func recs(d *DB) Table[rec] {
	return NewTable[rec](d, "recs").Serial("id").Unique("login").Unique("owner", "name").Index("num")
}

func insert(t *testing.T, tab Table[rec], r rec) int64 {
	t.Helper()
	err := tab.DB().Tx(func(tx *Tx) error {
		tab.insertIn(tx, "", &r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestSerial(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	tab := recs(d)
	for want := int64(1); want <= 3; want++ {
		if got := insert(t, tab, rec{}); got != want {
			t.Fatalf("номер %d, ждали %d", got, want)
		}
	}
	if got := get(d, "recs", "2"); got != `{"id":2}` {
		t.Fatalf("запись под ключом-номером: %s", got)
	}
	tab.Delete("3")
	d.Close()

	d = open(t, path)
	tab = recs(d)
	if got := insert(t, tab, rec{}); got != 4 {
		t.Fatalf("после удаления и переоткрытия: %d, ждали 4", got)
	}

	// пакет не записался — номер пропущен, а не выдан снова
	boom := errors.New("boom")
	err := d.Tx(func(tx *Tx) error {
		var r rec
		tab.insertIn(tx, "", &r)
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if got := insert(t, tab, rec{}); got != 6 {
		t.Fatalf("после отброшенного пакета: %d, ждали 6", got)
	}

	// запись с номером больше выданного (восстановление) поднимает номер сама; RaiseSeq — тоже
	tab.Put("100", rec{ID: 100})
	if got := insert(t, tab, rec{}); got != 101 {
		t.Fatalf("после записи №100: %d", got)
	}
	if err := d.Tx(func(tx *Tx) error { tx.raiseSeq(tab.Name(), 200); tx.raiseSeq(tab.Name(), 150); return nil }); err != nil {
		t.Fatal(err)
	}

	// все записи удалены, файл уплотнён — номер жив
	if err := d.Tx(func(tx *Tx) error { tab.clearIn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := d.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d = open(t, path)
	tab = recs(d)
	if got := insert(t, tab, rec{}); got != 201 {
		t.Fatalf("после очистки, уплотнения и переоткрытия: %d, ждали 201", got)
	}
	if st := collStats(d, "recs"); st.Seq != 201 || st.Serial != "id" {
		t.Fatalf("свойства: %+v", st)
	}
}

func TestSerialConcurrent(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	tab := recs(d)
	const n = 64
	var wg sync.WaitGroup
	got := make([]int64, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rec{}
			errs[i] = d.Tx(func(tx *Tx) error { tab.insertIn(tx, "", &r); return nil })
			got[i] = r.ID
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	for i, v := range got {
		if v != int64(i+1) {
			t.Fatalf("номера параллельных пакетов: %v", got)
		}
	}
	if d.Len("recs") != n {
		t.Fatalf("записей %d", d.Len("recs"))
	}
}

func TestUnique(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	tab := recs(d)
	tab.Put("1", rec{ID: 1, Login: "boris"})
	tab.Put("2", rec{ID: 2, Login: "anna"})

	dup := func(stage string, fn func(tx *Tx)) {
		t.Helper()
		before := d.Stats().Size
		err := d.Tx(func(tx *Tx) error { fn(tx); return nil })
		if !errors.Is(err, ErrUnique) {
			t.Fatalf("%s: ждали ErrUnique, получили %v", stage, err)
		}
		if d.Stats().Size != before {
			t.Fatalf("%s: отклонённый пакет записан", stage)
		}
	}
	ok := func(stage string, fn func(tx *Tx)) {
		t.Helper()
		if err := d.Tx(func(tx *Tx) error { fn(tx); return nil }); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
	}

	dup("повтор", func(tx *Tx) { tab.putIn(tx, "3", rec{ID: 3, Login: "boris"}) })
	dup("повтор внутри пакета", func(tx *Tx) {
		tab.putIn(tx, "3", rec{ID: 3, Login: "vera"})
		tab.putIn(tx, "4", rec{ID: 4, Login: "vera"})
	})
	if d.Has("recs", "3") {
		t.Fatal("из отклонённого пакета записалась часть")
	}
	ok("та же запись с тем же значением", func(tx *Tx) { tab.putIn(tx, "1", rec{ID: 1, Login: "boris", Name: "x"}) })
	ok("обмен логинами в одном пакете", func(tx *Tx) {
		tab.putIn(tx, "1", rec{ID: 1, Login: "anna"})
		tab.putIn(tx, "2", rec{ID: 2, Login: "boris"})
	})
	ok("удалили и отдали логин другой", func(tx *Tx) {
		tab.deleteIn(tx, "1")
		tab.putIn(tx, "5", rec{ID: 5, Login: "anna"})
	})
	ok("без значения — не ограничивается", func(tx *Tx) {
		tab.putIn(tx, "6", rec{ID: 6})
		tab.putIn(tx, "7", rec{ID: 7})
	})
	ok("составное: разные владельцы", func(tx *Tx) {
		tab.putIn(tx, "8", rec{ID: 8, Owner: 1, Name: "prod"})
		tab.putIn(tx, "9", rec{ID: 9, Owner: 2, Name: "prod"})
	})
	dup("составное: тот же владелец", func(tx *Tx) { tab.putIn(tx, "10", rec{ID: 10, Owner: 1, Name: "prod"}) })

	d.Close()
	d = open(t, path)
	tab = recs(d)
	dup("после переоткрытия", func(tx *Tx) { tab.putIn(tx, "11", rec{ID: 11, Login: "boris"}) })
	if st := collStats(d, "recs"); fmt.Sprint(st.Unique) != "[login owner+name]" {
		t.Fatalf("ограничения: %v", st.Unique)
	}
}

func TestUniqueArrayPairs(t *testing.T) {
	type ow struct {
		UserID int64 `json:"user_id"`
		Num    int64 `json:"number_profile,omitempty"`
	}
	type row struct {
		Owners []ow `json:"owners"`
	}
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	tab := NewTable[row](d, "agents").Unique("owners.user_id", "owners.number_profile")
	tab.Put("a", row{Owners: []ow{{UserID: 1, Num: 5}, {UserID: 2, Num: 3}}})
	if err := d.Tx(func(tx *Tx) error {
		tab.putIn(tx, "b", row{Owners: []ow{{UserID: 1, Num: 3}}})
		return nil
	}); err != nil {
		t.Fatalf("пара другого пользователя не должна конфликтовать: %v", err)
	}
	err := d.Tx(func(tx *Tx) error {
		tab.putIn(tx, "c", row{Owners: []ow{{UserID: 1, Num: 5}}})
		return nil
	})
	if !errors.Is(err, ErrUnique) {
		t.Fatalf("ждали ErrUnique на (1,5), получили %v", err)
	}
	d.Close()
}

func TestNumericOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	tab := recs(d)
	num := func(n int64) *int64 { return &n }
	for k, n := range map[string]*int64{"a": num(10), "b": num(2), "c": num(-5), "d": num(1), "e": nil, "f": num(2)} {
		tab.Put(k, rec{Num: n})
	}
	keys := func(q *Query[rec]) string {
		t.Helper()
		list, err := q.All()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range list {
			if r.Num == nil {
				out = append(out, "-")
			} else {
				out = append(out, fmt.Sprint(*r.Num))
			}
		}
		return fmt.Sprint(out)
	}
	check := func(stage string) {
		t.Helper()
		cases := []struct {
			q    *Query[rec]
			want string
		}{
			{tab.Query().OrderBy("num"), "[-5 1 2 2 10 -]"},
			{tab.Query().OrderByDesc("num"), "[10 2 2 1 -5 -]"},
			{tab.Query().Gte("num", "2").OrderBy("num"), "[2 2 10]"},
			{tab.Query().Lte("num", "1").OrderByDesc("num"), "[1 -5]"},
			{tab.Query().Eq("num", "2"), "[2 2]"},
			{tab.Query().Eq("num", "два"), "[]"},
		}
		for i, c := range cases {
			if got := keys(c.q); got != c.want {
				t.Fatalf("%s, случай %d: %s, ждали %s", stage, i, got, c.want)
			}
		}
		// курсор в порядке индекса: страницы стыкуются без пропусков и повторов
		var all []rec
		after := ""
		for {
			page, err := tab.Query().OrderByDesc("num").After(after).Limit(2).Rows()
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range page {
				all = append(all, r.Value)
			}
			if len(page) < 2 {
				break
			}
			after = page[len(page)-1].Key
		}
		if len(all) != 6 || all[0].Num == nil || *all[0].Num != 10 || all[5].Num != nil {
			t.Fatalf("%s: страницы по индексу: %d записей", stage, len(all))
		}
	}
	check("после записи")
	d.Close()
	d = open(t, path)
	tab = recs(d)
	check("после переоткрытия")
}

func TestExportSeq(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "a.vdb"))
	tab := recs(d)
	insert(t, tab, rec{})
	insert(t, tab, rec{})
	tab.Delete("2")
	data, err := d.Export(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if string(data[SeqData]["recs"]) != "2" {
		t.Fatalf("номер в выгрузке: %s", data[SeqData]["recs"])
	}
	d2 := open(t, filepath.Join(t.TempDir(), "b.vdb"))
	tab2 := recs(d2)
	if _, err := d2.Replace(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	if got := insert(t, tab2, rec{}); got != 3 {
		t.Fatalf("после восстановления: %d, ждали 3", got)
	}
	if err := d2.Tx(func(tx *Tx) error { tx.Put(SeqData, "x", []byte("1")); return nil }); !errors.Is(err, ErrName) {
		t.Fatalf("служебное имя коллекции: %v", err)
	}
}

func TestSchemaInfo(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	recs(d).Secret("login")
	NewTable[rec](d, "sessions").Lazy()
	st := collStats(d, "recs")
	want := []IndexInfo{{Name: "num", Field: "num", Numeric: true, Kind: "numeric"}}
	if !slices.Equal(st.Indexes, want) || fmt.Sprint(st.Secrets) != "[login]" || st.Serial != "id" {
		t.Fatalf("recs: %+v", st)
	}
	if s := collStats(d, "sessions"); !s.Lazy || s.Records != 0 {
		t.Fatalf("пустая ленивая таблица: %+v", s)
	}
}

// Триграммный поиск, IN и счётчики значений — нетривиальная логика выборки на миллионах записей.
func TestSearchFacetIn(t *testing.T) {
	type srv struct {
		Num     int64  `json:"num"`
		Country string `json:"country,omitempty"`
		Name    string `json:"name,omitempty"`
	}
	path := filepath.Join(t.TempDir(), "t.vdb")
	d := open(t, path)
	tab := func() Table[srv] {
		return NewTable[srv](d, "srv").Index("num").Index("country").Search("name")
	}
	s := tab()
	data := []srv{
		{1, "DE", "web-alpha-01"},
		{2, "DE", "db-main"},
		{3, "NL", "web-alpha-02"},
		{4, "US", "mail"},
	}
	for _, r := range data {
		s.Put(strconv.FormatInt(r.Num, 10), r)
	}

	names := func(q *Query[srv]) string {
		list, err := q.OrderBy("num").All()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range list {
			out = append(out, strconv.FormatInt(r.Num, 10))
		}
		return fmt.Sprint(out)
	}
	check := func(stage string) {
		t.Helper()
		if got := names(s.Query().Contains("name", "alpha")); got != "[1 3]" {
			t.Fatalf("%s Like alpha: %s", stage, got)
		}
		if got := names(s.Query().Contains("name", "ALPH")); got != "[1 3]" { // регистр и короткий запрос
			t.Fatalf("%s Like ALPH: %s", stage, got)
		}
		if got := names(s.Query().Contains("name", "zzz")); got != "[]" {
			t.Fatalf("%s Like zzz: %s", stage, got)
		}
		if got := names(s.Query().In("country", []string{"DE", "NL"})); got != "[1 2 3]" {
			t.Fatalf("%s IN DE,NL: %s", stage, got)
		}
		// Like + страна: alpha только в DE — №1
		if got := names(s.Query().Contains("name", "alpha").Eq("country", "DE")); got != "[1]" {
			t.Fatalf("%s alpha+DE: %s", stage, got)
		}
		// счётчики по странам при фильтре alpha
		f, err := s.Query().Contains("name", "alpha").CountBy("country")
		if err != nil {
			t.Fatal(err)
		}
		if f["DE"] != 1 || f["NL"] != 1 || len(f) != 2 {
			t.Fatalf("%s facet alpha: %v", stage, f)
		}
		// без условий — все страны
		all, _ := s.Query().CountBy("country")
		if all["DE"] != 2 || all["NL"] != 1 || all["US"] != 1 {
			t.Fatalf("%s facet all: %v", stage, all)
		}
	}
	check("после записи")
	d.Close()
	d = open(t, path)
	s = tab()
	check("после переоткрытия")
}

func collStats(d *DB, name string) CollStats {
	for _, c := range d.Stats().Collections {
		if c.Name == name {
			return c
		}
	}
	return CollStats{}
}
