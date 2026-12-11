//go:build darwin && arm64

package objc

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"unsafe"
)

// Frame — регистры обратного вызова и место под результат. Лежит на
// системном стеке в callbackasm1, смещения полей зашиты там же.
type Frame struct {
	index uintptr
	x     [8]uintptr
	d     [8]float64
	stack uintptr
	r0    uintptr
	r1    uintptr
	f     [4]float64
}

// X — целый аргумент i функции C (x0…x7).
func (f *Frame) X(i int) uintptr { return f.x[i] }

// D — дробный аргумент i (d0…d7).
func (f *Frame) D(i int) float64 { return f.d[i] }

// Stack — 8-байтный аргумент i со стека вызывающего (после x7).
func (f *Frame) Stack(i int) uintptr {
	return *(*uintptr)(Ptr(f.stack + uintptr(i)*8))
}

// Self — объект метода, Cmd — его селектор.
func (f *Frame) Self() ID { return ID(f.x[0]) }
func (f *Frame) Cmd() SEL { return SEL(f.x[1]) }

// Arg — целый аргумент метода i (после self и _cmd).
func (f *Frame) Arg(i int) uintptr { return f.x[2+i] }

// ArgID — аргумент метода i как объект.
func (f *Frame) ArgID(i int) ID { return ID(f.x[2+i]) }

// ArgRect — NSRect из d0–d3.
func (f *Frame) ArgRect() Rect {
	return Rect{Point{f.d[0], f.d[1]}, Size{f.d[2], f.d[3]}}
}

// Return — целый результат (x0).
func (f *Frame) Return(v uintptr) { f.r0 = v }

// ReturnID — объект результатом.
func (f *Frame) ReturnID(v ID) { f.r0 = uintptr(v) }

// ReturnBool — BOOL результатом.
func (f *Frame) ReturnBool(v bool) {
	if v {
		f.r0 = 1
	} else {
		f.r0 = 0
	}
}

// ReturnFloat — дробный результат (d0).
func (f *Frame) ReturnFloat(v float64) { f.f[0] = v }

// ReturnSize — NSSize результатом (d0, d1).
func (f *Frame) ReturnSize(s Size) { f.f[0], f.f[1] = s.Width, s.Height }

// ReturnRect — NSRect результатом (d0–d3).
func (f *Frame) ReturnRect(r Rect) {
	f.f[0], f.f[1], f.f[2], f.f[3] = r.Origin.X, r.Origin.Y, r.Size.Width, r.Size.Height
}

// maxCallbacks — входов в callbackasm. Должно совпадать с числом входов в
// objc_arm64.s.
const maxCallbacks = 256

// callbackEntrySize — байт на вход: MOVD $i, R12 и B.
const callbackEntrySize = 8

var (
	cbMu  sync.Mutex
	cbFns [maxCallbacks]func(*Frame)
	cbN   int
)

// NewCallback — адрес функции C, которая зовёт fn. Адреса не освобождаются:
// их немного, и они живут до выхода программы.
func NewCallback(fn func(*Frame)) uintptr {
	cbMu.Lock()
	defer cbMu.Unlock()
	if cbN == maxCallbacks {
		panic("objc: кончились обратные вызовы")
	}
	cbFns[cbN] = fn
	addr := callbackasmABI0 + uintptr(cbN)*callbackEntrySize
	cbN++
	return addr
}

// callbackWrap — Go-сторона входа: зовётся из runtime·cgocallback на
// горутине, которая сейчас внутри вызова из Go. Вызовы с потоков без g
// callbackasm1 заранее переводит на главный поток (dispatch_sync_f), так что
// fn может прийти из фоновой очереди системы, но выполняется на главном.
func callbackWrap(f *Frame) {
	cbMu.Lock()
	fn := cbFns[f.index]
	cbMu.Unlock()
	// Паника не должна раскручиваться сквозь кадры C: AppKit остался бы
	// в разобранном состоянии.
	defer func() {
		if p := recover(); p != nil {
			println("vwebview: паника в обратном вызове:", fmt.Sprint(p))
			debug.PrintStack()
			os.Exit(2)
		}
	}()
	fn(f)
}

// callbackWrapPC — адрес callbackWrap по соглашению Go (ABIInternal): его ждёт
// runtime·cgocallback. Значение функции — указатель на её адрес.
var (
	callbackWrapFunc = callbackWrap
	callbackWrapPC   = **(**uintptr)(unsafe.Pointer(&callbackWrapFunc))
)

// callbackasm — таблица входов (zcallback_darwin_arm64.s, её пишет
// mkcallback.go); адрес входа i — callbackasm + 8*i. callbackasm1 — общая
// часть входов.
func callbackasm()
func callbackasm1()

//go:generate go run mkcallback.go
