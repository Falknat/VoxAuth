package examples

import (
	"fmt"
	"log"

	"dbvox"
)

func Example_query() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users").Serial("id").Index("city").Index("age")
	for _, u := range []User{
		{Email: "a@x", City: "Томск", Age: 30},
		{Email: "b@x", City: "Омск", Age: 17},
		{Email: "c@x", City: "Томск", Age: 45},
	} {
		_, _ = users.Insert(&u)
	}

	list, err := users.Query().
		Eq("city", "Томск").
		Gte("age", 18).
		OrderByDesc("age").
		Limit(10).
		All()
	if err != nil {
		log.Fatal(err)
	}
	for _, u := range list {
		fmt.Println(u.ID, u.Email, u.Age)
	}
	n, _ := users.Query().Lt("age", 18).Count()
	fmt.Println("несовершеннолетних:", n)
	// Output:
	// 3 c@x 45
	// 1 a@x 30
	// несовершеннолетних: 1
}

func Example_queryOr() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users")
	_ = users.Put("1", User{Email: "a@x", City: "Томск", Age: 30})
	_ = users.Put("2", User{Email: "b@x", City: "Омск", Age: 70})
	_ = users.Put("3", User{Email: "c@x", City: "Омск", Age: 20})

	// city = 'Томск' OR age > 60
	list, _ := users.Query().Or(func(f *dbvox.Filter) {
		f.Eq("city", "Томск").Gt("age", 60)
	}).All()
	for _, u := range list {
		fmt.Println(u.Email)
	}
	// Output:
	// a@x
	// b@x
}

func Example_queryUpdate() {
	db, done := openExample()
	defer done()
	users := dbvox.NewTable[User](db, "users")
	_ = users.Put("1", User{City: "Томск", Age: 30})
	_ = users.Put("2", User{City: "Омск", Age: 40})

	// UPDATE users SET age = age + 1 WHERE city = 'Томск'
	n, err := users.Query().Eq("city", "Томск").Update(func(u *User) error {
		u.Age++
		return nil
	})
	u, _, _ := users.Get("1")
	fmt.Println(n, err, u.Age)
	// Output: 1 <nil> 31
}
