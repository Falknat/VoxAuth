package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

type person struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	City  string   `json:"city,omitempty"`
	Age   int      `json:"age"`
	Score float64  `json:"score"`
	Tags  []string `json:"tags,omitempty"`
}

var people = []person{
	{1, "Анна Петрова", "Томск", 30, 4.5, []string{"admin"}},
	{2, "Борис", "Омск", 9, 3, nil},
	{3, "Вера", "Томск", 18, 5, []string{"vip", "admin"}},
	{4, "Глеб", "", 45, 2.5, nil},
	{5, "Дарья Анна", "Новосибирск", 18, 4, []string{"vip"}},
}

// Каждое условие даёт одно и то же с индексом и перебором; результат сверяется с ожидаемым.
func TestQueryIndexAndScan(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	plain := NewTable[person](d, "plain")
	indexed := NewTable[person](d, "indexed").Index("city").Index("age").Index("tags").Search("name")
	for _, p := range people {
		key := strconv.FormatInt(p.ID, 10)
		must(t, plain.Put(key, p))
		must(t, indexed.Put(key, p))
	}
	ids := func(q *Query[person]) string {
		t.Helper()
		list, err := q.All()
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, p := range list {
			out = append(out, p.ID)
		}
		return fmt.Sprint(out)
	}
	cases := []struct {
		name string
		q    func(Table[person]) *Query[person]
		want string
	}{
		{"Eq", func(t Table[person]) *Query[person] { return t.Query().Eq("city", "Томск") }, "[1 3]"},
		{"Eq число", func(t Table[person]) *Query[person] { return t.Query().Eq("age", 18) }, "[3 5]"},
		{"Ne", func(t Table[person]) *Query[person] { return t.Query().Ne("city", "Томск") }, "[2 5]"},
		{"Gt", func(t Table[person]) *Query[person] { return t.Query().Gt("age", 18) }, "[1 4]"},
		{"Gte", func(t Table[person]) *Query[person] { return t.Query().Gte("age", 18) }, "[1 3 4 5]"},
		{"Lt", func(t Table[person]) *Query[person] { return t.Query().Lt("age", 18) }, "[2]"},
		{"Lte дробью", func(t Table[person]) *Query[person] { return t.Query().Lte("age", 18.5) }, "[2 3 5]"},
		{"Between", func(t Table[person]) *Query[person] { return t.Query().Between("age", 10, 30) }, "[1 3 5]"},
		{"Between без верха", func(t Table[person]) *Query[person] { return t.Query().Between("age", 31, nil) }, "[4]"},
		{"In", func(t Table[person]) *Query[person] { return t.Query().In("city", []string{"Омск", "Томск"}) }, "[1 2 3]"},
		{"In пусто", func(t Table[person]) *Query[person] { return t.Query().In("city", []string{}) }, "[]"},
		{"NotIn", func(t Table[person]) *Query[person] { return t.Query().NotIn("city", []string{"Томск"}) }, "[2 5]"},
		{"Prefix", func(t Table[person]) *Query[person] { return t.Query().Prefix("city", "Т") }, "[1 3]"},
		{"Contains", func(t Table[person]) *Query[person] { return t.Query().Contains("name", "АННА") }, "[1 5]"},
		{"массив", func(t Table[person]) *Query[person] { return t.Query().Eq("tags", "admin") }, "[1 3]"},
		{"Has", func(t Table[person]) *Query[person] { return t.Query().Has("city") }, "[1 2 3 5]"},
		{"Missing", func(t Table[person]) *Query[person] { return t.Query().Missing("tags") }, "[2 4]"},
		{"Or", func(t Table[person]) *Query[person] {
			return t.Query().Or(func(f *Filter) { f.Eq("city", "Омск").Gt("age", 40) })
		}, "[2 4]"},
		{"And и Or", func(t Table[person]) *Query[person] {
			return t.Query().Eq("tags", "vip").Or(func(f *Filter) { f.Eq("city", "Томск").Lt("age", 20) })
		}, "[3 5]"},
		{"When", func(t Table[person]) *Query[person] {
			city := ""
			return t.Query().When(city != "", func(q *Query[person]) { q.Eq("city", city) }).Gte("age", 45)
		}, "[4]"},
		{"OrderByDesc", func(t Table[person]) *Query[person] { return t.Query().OrderByDesc("age") }, "[4 1 5 3 2]"},
		{"OrderBy строкой, пустые в конце", func(t Table[person]) *Query[person] { return t.Query().Has("city").OrderBy("city") }, "[5 2 1 3]"},
		{"Offset Limit", func(t Table[person]) *Query[person] { return t.Query().OrderBy("age").Offset(1).Limit(2) }, "[3 5]"},
		{"дробное поле без индекса", func(t Table[person]) *Query[person] { return t.Query().Gte("score", 4) }, "[1 3 5]"},
	}
	for _, c := range cases {
		for name, tab := range map[string]Table[person]{"перебор": plain, "индекс": indexed} {
			if got := ids(c.q(tab)); got != c.want {
				t.Errorf("%s (%s): %s, ждали %s", c.name, name, got, c.want)
			}
		}
	}
	for name, tab := range map[string]Table[person]{"перебор": plain, "индекс": indexed} {
		byCity, err := tab.Query().Gte("age", 18).CountBy("city")
		must(t, err)
		if fmt.Sprint(byCity) != "map[Новосибирск:1 Томск:2]" {
			t.Errorf("CountBy (%s): %v", name, byCity)
		}
		if n, _ := tab.Query().Eq("tags", "vip").Count(); n != 2 {
			t.Errorf("Count (%s): %d", name, n)
		}
		if p, ok, _ := tab.Query().OrderByDesc("age").First(); !ok || p.ID != 4 {
			t.Errorf("First (%s): %v %v", name, p, ok)
		}
		if ok, _ := tab.Query().Eq("city", "Москва").Exists(); ok {
			t.Errorf("Exists (%s)", name)
		}
	}
}

func TestQueryUpdateDelete(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	tab := NewTable[person](d, "people").Index("city")
	for _, p := range people {
		must(t, tab.Put(strconv.FormatInt(p.ID, 10), p))
	}
	n, err := tab.Query().Eq("city", "Томск").Update(func(p *person) error { p.Age++; return nil })
	must(t, err)
	if n != 2 {
		t.Fatalf("Update изменил %d", n)
	}
	if p, _, _ := tab.Get("3"); p.Age != 19 {
		t.Fatalf("после Update: %+v", p)
	}
	boom := errors.New("стоп")
	if _, err := tab.Query().Update(func(p *person) error {
		if p.ID == 4 {
			return boom
		}
		p.Age = 0
		return nil
	}); !errors.Is(err, boom) {
		t.Fatalf("ошибка fn: %v", err)
	}
	if p, _, _ := tab.Get("1"); p.Age == 0 {
		t.Fatal("Update с ошибкой записал часть записей")
	}
	n, err = tab.Query().Lt("age", 20).Delete()
	must(t, err)
	if n != 3 || tab.Len() != 2 {
		t.Fatalf("Delete: %d, осталось %d", n, tab.Len())
	}
	keys, _ := tab.Query().Keys()
	if !slices.Equal(keys, []string{"1", "4"}) {
		t.Fatalf("после Delete: %v", keys)
	}
}

func TestTableShortcuts(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "t.vdb"))
	tab := NewTable[person](d, "people").Serial("id")
	id, err := tab.Insert(&person{Name: "первый"})
	must(t, err)
	if id != 1 || !tab.Has("1") {
		t.Fatalf("Insert: %d", id)
	}
	must(t, tab.Update("1", func(p *person) error { p.Age = 7; return nil }))
	if p, _, _ := tab.Get("1"); p.Age != 7 || p.ID != 1 {
		t.Fatalf("Update: %+v", p)
	}
	if err := tab.Update("нет", func(*person) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update несуществующей: %v", err)
	}
	must(t, d.Tx(func(tx *Tx) error {
		tab.In(tx).Insert(&person{Name: "второй"})
		tab.In(tx).Put("x", person{Name: "с ключом"})
		tab.In(tx).Delete("1")
		return nil
	}))
	keys, _ := tab.Query().Keys()
	if fmt.Sprint(keys) != "[2 x]" {
		t.Fatalf("пакет через In: %v", keys)
	}
}
