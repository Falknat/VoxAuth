//go:build linux && (amd64 || arm64)

// Package ffi — вызовы C-функций системных библиотек Linux (GTK, WebKitGTK)
// без cgo и обратные вызовы из них в Go. amd64 и arm64, только glibc.
//
// Программа без cgo на Linux — статическая, со своими потоками без TLS glibc:
// GTK из неё не позвать. fakecgo.go делает то, что делал бы runtime/cgo:
// программа становится динамической (libc, libdl, libpthread), потоки
// рантайма создаются через pthread_create, а рантайм считает, что cgo есть
// (iscgo). Дальше вызов — runtime.cgocall, обратный вызов — runtime.cgocallback,
// как у cgo, в том числе с чужих потоков (запасные M рантайма).
//
// Аргументы — до шестнадцати целых (что не влезло в регистры — на стеке по
// 8 байт) и до восьми дробных double. Функции с переменным числом аргументов
// звать можно, если аргументы целые: в amd64 AL получает число дробных.
package ffi

import (
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

//go:cgo_import_dynamic libc_dlopen dlopen "libdl.so.2"
//go:cgo_import_dynamic libc_dlsym dlsym "libdl.so.2"
//go:cgo_import_dynamic libc_dlerror dlerror "libdl.so.2"
//go:cgo_import_dynamic _ _ "libdl.so.2"
//go:cgo_import_dynamic _ _ "libc.so.6"

// Адреса переходников из ffi_linux_*.s.
var (
	dlopenABI0      uintptr
	dlsymABI0       uintptr
	dlerrorABI0     uintptr
	callTrampABI0   uintptr
	callbackasmABI0 uintptr
)

//go:linkname cgocall runtime.cgocall
func cgocall(fn, arg unsafe.Pointer) int32

// Ret — результат функции: целый (rax / x0) и дробный (xmm0 / d0).
type Ret struct {
	R0 uintptr
	F  float64
}

func (r Ret) Bool() bool       { return int32(r.R0) != 0 }
func (r Ret) Int() int         { return int(r.R0) }
func (r Ret) Int32() int32     { return int32(r.R0) }
func (r Ret) Uintptr() uintptr { return r.R0 }
func (r Ret) Float() float64   { return r.F }

const (
	maxInts   = 16
	maxFloats = 8
)

// callFrame — аргументы и результат одного вызова. Смещения полей зашиты в
// callTramp. Кадр живёт в куче: во время вызова система может позвать Go,
// стек горутины вырастет и переедет, а адрес кадра у переходника останется.
type callFrame struct {
	fn uintptr
	ns uintptr // целых на стеке: те, что после регистровых
	nf uintptr // дробных: в amd64 уходит в AL для функций с «...»
	r0 uintptr
	f0 float64
	x  [maxInts]uintptr
	d  [maxFloats]float64
}

var framePool = sync.Pool{New: func() any { return new(callFrame) }}

func invoke(fn uintptr, x []uintptr, d []float64) Ret {
	if fn == 0 {
		panic("ffi: вызов по нулевому адресу")
	}
	if len(x) > maxInts || len(d) > maxFloats {
		panic("ffi: слишком много аргументов")
	}
	c := framePool.Get().(*callFrame)
	*c = callFrame{fn: fn}
	copy(c.x[:], x)
	if len(x) > intRegs {
		c.ns = uintptr(len(x) - intRegs)
	}
	c.nf = uintptr(copy(c.d[:], d))
	cgocall(Ptr(callTrampABI0), unsafe.Pointer(c))
	r := Ret{R0: c.r0, F: c.f0}
	framePool.Put(c)
	return r
}

// escapeSink держит аргументы в куче: указатель на переменную со стека,
// отданный системе, устарел бы, если стек переедет во время обратного вызова.
var (
	escapeSink []any
	escapeOn   bool
)

//go:noinline
func escape(args []any) {
	if escapeOn {
		escapeSink = args
	}
}

// Call зовёт C-функцию по адресу. Строки передаются через CStr.
func Call(fn uintptr, args ...any) Ret {
	escape(args)
	var xb [maxInts]uintptr
	var db [maxFloats]float64
	x, d := xb[:0], db[:0]
	for _, a := range args {
		switch v := a.(type) {
		case nil:
			x = append(x, 0)
		case uintptr:
			x = append(x, v)
		case unsafe.Pointer:
			x = append(x, uintptr(v))
		case *byte:
			x = append(x, uintptr(unsafe.Pointer(v)))
		case int:
			x = append(x, uintptr(v))
		case int32:
			x = append(x, uintptr(uint32(v)))
		case int64:
			x = append(x, uintptr(v))
		case uint:
			x = append(x, uintptr(v))
		case uint32:
			x = append(x, uintptr(v))
		case uint64:
			x = append(x, uintptr(v))
		case bool:
			if v {
				x = append(x, 1)
			} else {
				x = append(x, 0)
			}
		case float64:
			d = append(d, v)
		default:
			panic("ffi: аргумент неизвестного вида")
		}
	}
	r := invoke(fn, x, d)
	runtime.KeepAlive(args)
	return r
}

// --- Загрузка. ---

const (
	rtldNow    = 0x2
	rtldGlobal = 0x100
)

// Open загружает библиотеку по имени (libgtk-3.so.0) или пути. 0 — не нашлась.
func Open(name string) uintptr {
	return Call(dlopenABI0, CStr(name), rtldNow|rtldGlobal).R0
}

// Symbol — адрес функции или переменной. lib 0 — во всех загруженных.
func Symbol(lib uintptr, name string) uintptr {
	return Call(dlsymABI0, lib, CStr(name)).R0
}

// LastError — текст последней ошибки dlopen и dlsym.
func LastError() string { return GoStr(Call(dlerrorABI0).R0) }

// IsMain — текущий поток главный (тот, что запустил процесс).
func IsMain() bool { return syscall.Gettid() == syscall.Getpid() }

// --- Адреса. ---

// Ptr — адрес из системы как unsafe.Pointer, без жалоб go vet.
func Ptr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

// CStr — строка C с нулём на конце, в куче Go. Нуль внутри обрезает строку.
func CStr(s string) *byte {
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	b := make([]byte, len(s)+1)
	copy(b, s)
	return &b[0]
}

// GoStr читает строку C с нулём на конце.
func GoStr(p uintptr) string {
	if p == 0 {
		return ""
	}
	n := 0
	for *(*byte)(Ptr(p + uintptr(n))) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(Ptr(p)), n))
}

// Bytes копирует n байт из памяти системы.
func Bytes(p uintptr, n int) []byte {
	if p == 0 || n <= 0 {
		return nil
	}
	out := make([]byte, n)
	copy(out, unsafe.Slice((*byte)(Ptr(p)), n))
	return out
}
