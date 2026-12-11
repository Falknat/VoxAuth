//go:build darwin && arm64

package objc

import (
	"runtime"
	"strings"
	"testing"
)

// Обратный вызов оставляет поток «внутри C» для планировщика: горутина,
// которая их принимает, должна быть закреплена за потоком. В программе это
// главный поток, в тестах — закреплённая горутина теста.
func locked(t *testing.T) {
	t.Helper()
	runtime.LockOSThread()
}

func TestCallInts(t *testing.T) {
	locked(t)
	cb := NewCallback(func(f *Frame) {
		var sum uintptr
		for i := 0; i < 8; i++ {
			sum += f.X(i) * uintptr(i+1)
		}
		f.Return(sum)
	})
	got := Call(cb, 1, 2, 3, 4, 5, 6, 7, 8).R0
	if want := uintptr(1*1 + 2*2 + 3*3 + 4*4 + 5*5 + 6*6 + 7*7 + 8*8); got != want {
		t.Fatalf("сумма %d, ждали %d", got, want)
	}
}

// Целые сверх восьми уходят на стек и читаются обратным вызовом оттуда же.
func TestCallStackArgs(t *testing.T) {
	locked(t)
	cb := NewCallback(func(f *Frame) {
		var sum uintptr
		for i := 0; i < 8; i++ {
			sum += f.X(i)
		}
		for i := 0; i < 3; i++ {
			sum += f.Stack(i) * 1000
		}
		f.Return(sum)
	})
	got := Call(cb, 1, 1, 1, 1, 1, 1, 1, 1, 2, 3, 4).R0
	if got != 8+9000 {
		t.Fatalf("сумма %d, ждали %d", got, 8+9000)
	}
}

func TestCallFloats(t *testing.T) {
	locked(t)
	cb := NewCallback(func(f *Frame) {
		r := f.ArgRect()
		f.f[0] = r.Origin.X + r.Size.Width
		f.f[1] = r.Origin.Y + r.Size.Height
		f.f[2] = f.D(4)
		f.Return(f.X(0) * 10)
	})
	ret := Call(cb, 7, Rect{Point{1, 2}, Size{30, 40}}, 2.5)
	if ret.R0 != 70 || ret.F[0] != 31 || ret.F[1] != 42 || ret.F[2] != 2.5 {
		t.Fatalf("результат %+v", ret)
	}
}

func TestStrings(t *testing.T) {
	locked(t)
	Pool(func() {
		for _, s := range []string{"", "ascii", "привет, мир", "emoji 🙂", strings.Repeat("я", 10000)} {
			if got := GoStr(Str(s)); got != s {
				t.Errorf("строка %q вернулась как %q", s, got)
			}
		}
		if n := Str("привет").Int("length"); n != 6 {
			t.Errorf("длина NSString %d, ждали 6", n)
		}
	})
}

func TestDefineAndSuper(t *testing.T) {
	locked(t)
	var cls ID
	cls = Define("VWVTestObject", "NSObject", nil, []Method{
		{Sel: "twice:", Types: "q@:q", Fn: func(f *Frame) { f.Return(f.Arg(0) * 2) }},
		{Sel: "description", Types: "@@:", Fn: func(f *Frame) {
			base := GoStr(f.Self().Super(cls, "description").ID())
			f.ReturnID(Str("vwv:" + base))
		}},
	})
	Pool(func() {
		obj := cls.Send("new")
		defer obj.Release()
		if got := obj.Int("twice:", 21); got != 42 {
			t.Fatalf("twice: %d", got)
		}
		if d := GoStr(obj.Get("description")); !strings.HasPrefix(d, "vwv:<VWVTestObject") {
			t.Fatalf("description %q", d)
		}
		if !obj.Bool("respondsToSelector:", Sel("twice:")) {
			t.Fatal("метод не виден рантайму")
		}
	})
}

// Обратный вызов, внутри которого снова вызов C и снова обратный вызов.
func TestNested(t *testing.T) {
	locked(t)
	var inner, outer uintptr
	inner = NewCallback(func(f *Frame) { f.Return(f.X(0) + 1) })
	outer = NewCallback(func(f *Frame) {
		f.Return(Call(inner, f.X(0)).R0 * 2)
	})
	if got := Call(outer, 20).R0; got != 42 {
		t.Fatalf("вложенный вызов %d", got)
	}
}

func deep(n int) int {
	var pad [256]byte
	pad[n%256] = byte(n)
	if n == 0 {
		return int(pad[0])
	}
	return deep(n-1) + int(pad[n%256]&1)
}

// Стек горутины растёт и переезжает внутри обратного вызова, сборщик мусора
// проходит по нему: кадр вызова и аргументы должны это пережить.
func TestStackMoveAndGC(t *testing.T) {
	locked(t)
	cb := NewCallback(func(f *Frame) {
		deep(5000)
		runtime.GC()
		f.Return(f.X(0) ^ 0x5a5a)
	})
	for i := 0; i < 100; i++ {
		if got := Call(cb, uintptr(i)).R0; got != uintptr(i)^0x5a5a {
			t.Fatalf("вызов %d вернул %d", i, got)
		}
	}
}

func TestArray(t *testing.T) {
	locked(t)
	Pool(func() {
		arr := Array(Str("a"), Str("b"), Str("в"))
		items := Items(arr)
		if len(items) != 3 || GoStr(items[2]) != "в" {
			t.Fatalf("массив %v", items)
		}
		d := Dict([]ID{Str("k")}, []ID{NumInt(5)})
		if v := d.Send("objectForKey:", "k").Int("integerValue"); v != 5 {
			t.Fatalf("словарь %d", v)
		}
		if got := GoBytes(Data([]byte{1, 2, 3})); len(got) != 3 || got[2] != 3 {
			t.Fatalf("данные %v", got)
		}
	})
}
