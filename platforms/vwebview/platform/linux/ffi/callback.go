//go:build linux && (amd64 || arm64)

package ffi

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
	x     [intRegs]uintptr
	d     [8]float64
	stack uintptr
	r0    uintptr
	f0    float64
}

// X — целый аргумент i функции C. Не влезшие в регистры — со стека
// вызывающего, по 8 байт.
func (f *Frame) X(i int) uintptr {
	if i < intRegs {
		return f.x[i]
	}
	return *(*uintptr)(Ptr(f.stack + uintptr(i-intRegs)*8))
}

// D — дробный аргумент i (xmm0–xmm7 / d0–d7).
func (f *Frame) D(i int) float64 { return f.d[i] }

// Return — целый результат.
func (f *Frame) Return(v uintptr) { f.r0 = v }

// ReturnBool — gboolean результатом.
func (f *Frame) ReturnBool(v bool) {
	if v {
		f.r0 = 1
	} else {
		f.r0 = 0
	}
}

// ReturnFloat — дробный результат.
func (f *Frame) ReturnFloat(v float64) { f.f0 = v }

// maxCallbacks — входов в callbackasm. Должно совпадать с mkcallback.go.
const maxCallbacks = 64

var (
	cbMu  sync.Mutex
	cbFns [maxCallbacks]func(*Frame)
	cbN   int
)

// NewCallback — адрес функции C, которая зовёт fn. Адреса не освобождаются:
// их немного (по одному на вид сигнала, данные — в user_data), и они живут
// до выхода программы.
func NewCallback(fn func(*Frame)) uintptr {
	cbMu.Lock()
	defer cbMu.Unlock()
	if cbN == maxCallbacks {
		panic("ffi: кончились обратные вызовы")
	}
	cbFns[cbN] = fn
	addr := callbackasmABI0 + uintptr(cbN)*callbackEntrySize
	cbN++
	return addr
}

// callbackWrap — Go-сторона входа: зовётся из runtime·cgocallback на
// горутине, которая сейчас внутри вызова из Go, а с чужого потока — на
// запасном M рантайма.
func callbackWrap(f *Frame) {
	cbMu.Lock()
	fn := cbFns[f.index]
	cbMu.Unlock()
	// Паника не должна раскручиваться сквозь кадры C: GTK остался бы в
	// разобранном состоянии.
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

// callbackasm — таблица входов (zcallback_linux_*.s, её пишет mkcallback.go);
// callbackasm1 — общая часть входов.
func callbackasm()
func callbackasm1()

//go:generate go run mkcallback.go
