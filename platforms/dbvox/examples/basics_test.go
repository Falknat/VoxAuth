// Package examples — примеры использования dbvox; они же тесты: go test ./examples.
package examples

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"dbvox"
)

type User struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	City  string `json:"city"`
	Age   int    `json:"age"`
}

func openExample() (*dbvox.DB, func()) {
	dir, _ := os.MkdirTemp("", "dbvox")
	db, err := dbvox.Open(filepath.Join(dir, "app.vdb"))
	if err != nil {
		log.Fatal(err)
	}
	return db, func() { db.Close(); os.RemoveAll(dir) }
}

func Example_open() {
	dir, _ := os.MkdirTemp("", "dbvox")
	defer os.RemoveAll(dir)

	db, err := dbvox.Open(filepath.Join(dir, "app.vdb"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	users := dbvox.NewTable[User](db, "users")
	_ = users.Put("anna", User{Email: "anna@x"})
	u, ok, err := users.Get("anna")
	fmt.Println(u.Email, ok, err)
	// Output: anna@x true <nil>
}

func Example_update() {
	db, done := openExample()
	defer done()
	type Counter struct{ N int }
	counters := dbvox.NewTable[Counter](db, "counters")
	_ = counters.Put("visits", Counter{})

	// прочитать — изменить — записать; если запись успели изменить, повторится само
	_ = counters.Update("visits", func(c *Counter) error {
		c.N++
		return nil
	})
	c, _, _ := counters.Get("visits")
	fmt.Println(c.N)
	// Output: 1
}

func Example_range() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users")
	for _, k := range []string{"a", "b", "c", "d"} {
		_ = users.Put(k, User{Email: k + "@x"})
	}
	for row, err := range users.Range("b", "d") {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(row.Key, row.Value.Email)
	}
	// Output:
	// b b@x
	// c c@x
}

func Example_uniqueError() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users").Unique("email")
	_ = users.Put("anna", User{Email: "a@x"})
	err := users.Put("boris", User{Email: "a@x"})

	var ue *dbvox.UniqueError
	if errors.As(err, &ue) {
		fmt.Println(errors.Is(err, dbvox.ErrUnique), ue.Coll, ue.Index, ue.Key)
	}
	// Output: true users email anna
}
