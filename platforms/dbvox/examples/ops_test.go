package examples

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"

	"dbvox"
)

func Example_tx() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users").Serial("id")
	journal := dbvox.NewTable[string](db, "log")

	// всё в одном пакете: после сбоя — либо всё, либо ничего
	err := db.Tx(func(tx *dbvox.Tx) error {
		id := users.In(tx).Insert(&User{Email: "anna@x"})
		journal.In(tx).Put("1", fmt.Sprint("создан пользователь ", id))
		return nil
	})
	entry, _, _ := journal.Get("1")
	fmt.Println(err, entry)
	// Output: <nil> создан пользователь 1
}

func Example_migrate() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users")

	_ = db.Migrate(1, func(tx *dbvox.Tx) error {
		users.In(tx).Put("admin", User{Email: "admin@x"})
		return nil
	})
	_ = db.Migrate(1, func(tx *dbvox.Tx) error { panic("уже выполнена — не вызывается") })

	v, _ := db.SchemaVersion()
	fmt.Println(v, users.Has("admin"))
	// Output: 1 true
}

func Example_backup() {
	db, done := openExample()
	defer done()
	_ = dbvox.NewTable[User](db, "users").Put("anna", User{Email: "a@x"})

	var buf bytes.Buffer
	if _, err := db.Backup(context.Background(), &buf); err != nil {
		log.Fatal(err)
	}
	rep, err := dbvox.VerifyBackup(&buf)
	fmt.Println(rep.OK(), rep.Collections[0].Name, rep.Collections[0].Records, err)
	// Output: true users 1 <nil>
}

func Example_dir() {
	root, _ := os.MkdirTemp("", "dbvox")
	defer os.RemoveAll(root)
	dir, err := dbvox.OpenDir(root)
	if err != nil {
		log.Fatal(err)
	}
	defer dir.Close()

	for _, name := range []string{"users", "audit"} {
		db, err := dir.DB(name)
		if err != nil {
			log.Fatal(err)
		}
		_ = dbvox.NewTable[User](db, "users").Put("1", User{Email: name + "@x"})
	}
	names, _ := dir.Names()
	fmt.Println(names)
	// Output: [audit users]
}
