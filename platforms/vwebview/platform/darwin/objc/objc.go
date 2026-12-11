//go:build darwin && arm64

// Package objc — вызовы C-функций и Objective-C без cgo и обратные вызовы из
// системы в Go. Только macOS на Apple Silicon.
//
// Вызов идёт через syscall.syscall рантайма, как у golang.org/x/sys: рантайм
// уходит в системный вызов, переключается на системный стек и зовёт
// переходник callTramp, а тот раскладывает аргументы по x0–x7 и d0–d7.
// Обратный вызов — вход из таблицы callbackasm: он сохраняет регистры и через
// runtime·cgocallback попадает в Go на той же горутине, как cgo.
//
// Обратные вызовы принимаются на любом потоке: с главного (AppKit и WebKit
// зовут делегатов на нём, он внутри вызова из Go) как есть, а с чужого потока
// без g callbackasm1 синхронно переводит их на главный (dispatch_sync).
//
// Аргументы — до шестнадцати целых (после восьмого — на стеке, по 8 байт) и
// до восьми дробных. Функции с переменным числом аргументов звать нельзя.
package objc

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// ID — объект Objective-C (и класс: класс тоже объект).
type ID uintptr

// SEL — селектор.
type SEL uintptr

// Point, Size, Rect — NSPoint, NSSize, NSRect: уходят в регистрах d.
type (
	Point struct{ X, Y float64 }
	Size  struct{ Width, Height float64 }
	Rect  struct {
		Origin Point
		Size   Size
	}
)

// Ret — всё, что функция может вернуть: x0, x1 и d0–d3.
type Ret struct {
	R0, R1 uintptr
	F      [4]float64
}

func (r Ret) ID() ID           { return ID(r.R0) }
func (r Ret) Bool() bool       { return r.R0&0xff != 0 }
func (r Ret) Int() int         { return int(r.R0) }
func (r Ret) Float() float64   { return r.F[0] }
func (r Ret) Point() Point     { return Point{r.F[0], r.F[1]} }
func (r Ret) Size() Size       { return Size{r.F[0], r.F[1]} }
func (r Ret) Rect() Rect       { return Rect{Point{r.F[0], r.F[1]}, Size{r.F[2], r.F[3]}} }
func (r Ret) Range() [2]uint   { return [2]uint{uint(r.R0), uint(r.R1)} }
func (r Ret) Uintptr() uintptr { return r.R0 }

// --- Вызов. ---

//go:cgo_import_dynamic libc_dlopen dlopen "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_dlsym dlsym "/usr/lib/libSystem.B.dylib"

// Адреса переходников из objc_arm64.s.
var (
	dlopenABI0      uintptr
	dlsymABI0       uintptr
	callTrampABI0   uintptr
	callbackasmABI0 uintptr
)

// Вызов C — как cgocall рантайма, без проверки iscgo: войти в системный
// вызов, на системном стеке позвать callTramp, выйти. Путь syscall.syscall
// (libcCall) не годится: он считает, что C в Go не возвращается, и обратный
// вызов ломает ему учёт стека.

//go:linkname entersyscall runtime.entersyscall
func entersyscall()

//go:linkname exitsyscall runtime.exitsyscall
func exitsyscall()

// asmcgocall — runtime·asmcgocall (objc_darwin_arm64.s).
func asmcgocall(fn, arg uintptr) int32

//go:nosplit
func cgoCall(fn, arg uintptr) {
	entersyscall()
	asmcgocall(fn, arg)
	exitsyscall()
}

// callFrame — аргументы и результат одного вызова. Смещения полей зашиты в
// callTramp. Кадр живёт в куче: во время вызова система может позвать Go,
// стек горутины вырастет и переедет, а адрес кадра у переходника останется.
type callFrame struct {
	fn uintptr
	x  [8]uintptr
	d  [8]float64
	r0 uintptr
	r1 uintptr
	f  [4]float64
	n  uintptr
	s  [8]uintptr
}

var framePool = sync.Pool{New: func() any { return new(callFrame) }}

// invoke зовёт fn. Целые сверх восьми уходят на стек по 8 байт — верно для
// аргументов размером 8 байт (NSInteger, указатели), но не для int32 и
// меньше: их Apple на стеке упаковывает плотнее.
func invoke(fn uintptr, x []uintptr, d []float64) Ret {
	if fn == 0 {
		panic("objc: вызов по нулевому адресу")
	}
	if len(x) > 16 || len(d) > 8 {
		panic("objc: слишком много аргументов")
	}
	c := framePool.Get().(*callFrame)
	*c = callFrame{fn: fn}
	n := copy(c.x[:], x)
	c.n = uintptr(copy(c.s[:], x[n:]))
	copy(c.d[:], d)
	cgoCall(callTrampABI0, uintptr(unsafe.Pointer(c)))
	r := Ret{R0: c.r0, R1: c.r1, F: c.f}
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

// split раскладывает аргументы по регистрам. string превращается в NSString,
// только если nsstring: C-функциям строки передают через CStr.
func split(x []uintptr, d []float64, args []any, nsstring bool) ([]uintptr, []float64) {
	for _, a := range args {
		switch v := a.(type) {
		case nil:
			x = append(x, 0)
		case ID:
			x = append(x, uintptr(v))
		case SEL:
			x = append(x, uintptr(v))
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
		case Point:
			d = append(d, v.X, v.Y)
		case Size:
			d = append(d, v.Width, v.Height)
		case Rect:
			d = append(d, v.Origin.X, v.Origin.Y, v.Size.Width, v.Size.Height)
		case string:
			if !nsstring {
				panic("objc: строку в C-функцию — через CStr")
			}
			x = append(x, uintptr(Str(v)))
		default:
			panic("objc: аргумент неизвестного вида")
		}
	}
	return x, d
}

// Call зовёт C-функцию по адресу.
func Call(fn uintptr, args ...any) Ret {
	escape(args)
	var xb [16]uintptr
	var db [8]float64
	x, d := split(xb[:0], db[:0], args, false)
	r := invoke(fn, x, d)
	runtime.KeepAlive(args)
	return r
}

// Send — [o sel args…]. Строка Go уходит как NSString.
func (o ID) Send(sel string, args ...any) ID {
	return o.Msg(sel, args...).ID()
}

// Msg — [o sel args…] с полным результатом: Bool, Float, Rect и так далее.
func (o ID) Msg(sel string, args ...any) Ret {
	escape(args)
	ensure()
	var xb [16]uintptr
	var db [8]float64
	x := append(xb[:0], uintptr(o), uintptr(Sel(sel)))
	x, d := split(x, db[:0], args, true)
	r := invoke(fnMsgSend, x, d)
	runtime.KeepAlive(args)
	return r
}

// Get — то же, что Send без аргументов, для чтения свойств.
func (o ID) Get(sel string) ID { return o.Msg(sel).ID() }

// Bool — [o sel args…] как BOOL.
func (o ID) Bool(sel string, args ...any) bool { return o.Msg(sel, args...).Bool() }

// Int — [o sel args…] как NSInteger.
func (o ID) Int(sel string, args ...any) int { return o.Msg(sel, args...).Int() }

// Super — [super sel args…] для метода класса cls: objc_msgSendSuper.
func (o ID) Super(cls ID, sel string, args ...any) Ret {
	escape(args)
	ensure()
	sup := &objcSuper{receiver: o, class: cls.Get("superclass")}
	if escapeOn {
		superSink = sup
	}
	var xb [16]uintptr
	var db [8]float64
	x := append(xb[:0], uintptr(unsafe.Pointer(sup)), uintptr(Sel(sel)))
	x, d := split(x, db[:0], args, true)
	r := invoke(fnMsgSendSuper, x, d)
	runtime.KeepAlive(sup)
	return r
}

type objcSuper struct {
	receiver ID
	class    ID
}

var superSink *objcSuper

// --- Загрузка. ---

const (
	rtldNow     = 0x2
	rtldGlobal  = 0x8
	rtldDefault = ^uintptr(1) // (void *)-2
)

// Open загружает библиотеку или фреймворк. 0 — не нашлась.
func Open(path string) uintptr {
	return Call(dlopenABI0, CStr(path), rtldNow|rtldGlobal).R0
}

// Symbol — адрес функции или переменной. lib 0 — во всех загруженных.
func Symbol(lib uintptr, name string) uintptr {
	if lib == 0 {
		lib = rtldDefault
	}
	return Call(dlsymABI0, lib, CStr(name)).R0
}

// Framework загружает системный фреймворк по имени: "AppKit", "WebKit".
func Framework(name string) uintptr {
	return Open("/System/Library/Frameworks/" + name + ".framework/" + name)
}

var (
	loadOnce sync.Once

	fnMsgSend, fnMsgSendSuper     uintptr
	fnGetClass, fnSelRegister     uintptr
	fnAllocClass, fnRegisterClass uintptr
	fnAddMethod, fnGetProtocol    uintptr
	fnAddProtocol, fnSetClass     uintptr
	fnPoolPush, fnPoolPop         uintptr
	fnRetain                      uintptr
	fnMainNP, fnDispatchAsync     uintptr
	fnDispatchSync                uintptr
	mainQueue                     uintptr
)

func ensure() { loadOnce.Do(load) }

func load() {
	lib := Open("/usr/lib/libobjc.A.dylib")
	Framework("Foundation")
	sym := func(name string) uintptr {
		p := Symbol(lib, name)
		if p == 0 {
			panic("objc: нет " + name)
		}
		return p
	}
	fnMsgSend = sym("objc_msgSend")
	fnMsgSendSuper = sym("objc_msgSendSuper")
	fnGetClass = sym("objc_getClass")
	fnSelRegister = sym("sel_registerName")
	fnAllocClass = sym("objc_allocateClassPair")
	fnRegisterClass = sym("objc_registerClassPair")
	fnAddMethod = sym("class_addMethod")
	fnGetProtocol = sym("objc_getProtocol")
	fnAddProtocol = sym("class_addProtocol")
	fnSetClass = sym("object_setClass")
	fnRetain = sym("objc_retain")
	fnPoolPush = sym("objc_autoreleasePoolPush")
	fnPoolPop = sym("objc_autoreleasePoolPop")

	fnMainNP = Symbol(0, "pthread_main_np")
	fnDispatchAsync = Symbol(0, "dispatch_async_f")
	// dispatch_sync_f зовёт callbackasm1, когда обратный вызов пришёл на поток
	// без g (фоновая очередь системы).
	fnDispatchSync = Symbol(0, "dispatch_sync_f")
	// dispatch_get_main_queue() — макрос: адрес переменной _dispatch_main_q.
	mainQueue = Symbol(0, "_dispatch_main_q")
	if fnMainNP == 0 || fnDispatchAsync == 0 || fnDispatchSync == 0 || mainQueue == 0 {
		panic("objc: нет libdispatch")
	}
}

// --- Классы и селекторы. ---

var (
	namesMu sync.RWMutex
	sels    = map[string]SEL{}
	classes = map[string]ID{}
)

// Sel — селектор по имени.
func Sel(name string) SEL {
	namesMu.RLock()
	s, ok := sels[name]
	namesMu.RUnlock()
	if ok {
		return s
	}
	ensure()
	s = SEL(Call(fnSelRegister, CStr(name)).R0)
	namesMu.Lock()
	sels[name] = s
	namesMu.Unlock()
	return s
}

// Class — класс по имени. 0 — такого нет (фреймворк не загружен).
func Class(name string) ID {
	namesMu.RLock()
	c, ok := classes[name]
	namesMu.RUnlock()
	if ok {
		return c
	}
	ensure()
	c = ID(Call(fnGetClass, CStr(name)).R0)
	if c != 0 {
		namesMu.Lock()
		classes[name] = c
		namesMu.Unlock()
	}
	return c
}

// Method — метод своего класса: селектор, кодировка типов и обработчик.
type Method struct {
	Sel   string
	Types string
	Fn    func(f *Frame)
	// IMP — готовая функция C вместо Fn: для методов, которые система зовёт
	// со своих потоков, куда Go не пускают.
	IMP uintptr
}

// Define заводит класс-наследник super с методами на Go. Класс с таким
// именем уже есть — возвращается он. Протоколы, которых нет в системе,
// пропускаются.
func Define(name, super string, protocols []string, methods []Method) ID {
	if c := Class(name); c != 0 {
		return c
	}
	base := Class(super)
	if base == 0 {
		panic("objc: нет класса " + super)
	}
	cls := ID(Call(fnAllocClass, base, CStr(name), 0).R0)
	if cls == 0 {
		panic("objc: не создан класс " + name)
	}
	for _, p := range protocols {
		if proto := Call(fnGetProtocol, CStr(p)).R0; proto != 0 {
			Call(fnAddProtocol, cls, proto)
		}
	}
	for _, m := range methods {
		imp := m.IMP
		if imp == 0 {
			imp = NewCallback(m.Fn)
		}
		Call(fnAddMethod, cls, Sel(m.Sel), imp, CStr(m.Types))
	}
	Call(fnRegisterClass, cls)
	namesMu.Lock()
	classes[name] = cls
	namesMu.Unlock()
	return cls
}

// SetClass подменяет класс живого объекта. cls обязан быть наследником его
// нынешнего класса без своих полей: память объекта остаётся прежней.
func SetClass(o, cls ID) {
	ensure()
	if o != 0 && cls != 0 {
		Call(fnSetClass, o, cls)
	}
}

// Protocol — протокол по имени, 0 — нет такого.
func Protocol(name string) uintptr {
	ensure()
	return Call(fnGetProtocol, CStr(name)).R0
}

// --- Память. ---

// Pool выполняет fn внутри пула автоосвобождения.
func Pool(fn func()) {
	// Пул принадлежит потоку: снятый с другого потока роняет objc.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ensure()
	p := Call(fnPoolPush).R0
	defer Call(fnPoolPop, p)
	fn()
}

func (o ID) Retain() ID {
	if o == 0 {
		return 0
	}
	return o.Send("retain")
}

func (o ID) Release() {
	if o != 0 {
		o.Send("release")
	}
}

func (o ID) Autorelease() ID {
	if o == 0 {
		return 0
	}
	return o.Send("autorelease")
}

// New — [[cls alloc] init], объект принадлежит вызывающему.
func New(cls string) ID { return Class(cls).Send("new") }

// --- Главный поток. ---

// IsMain — текущий поток главный.
func IsMain() bool {
	ensure()
	return Call(fnMainNP).R0 != 0
}

var (
	mainMu   sync.Mutex
	mainFns  []func()
	mainCB   uintptr
	mainOnce sync.Once
)

// Async ставит fn в очередь главного потока. Её разбирает цикл приложения
// (NSApp run), пока он не крутится — fn ждёт.
func Async(fn func()) {
	ensure()
	mainOnce.Do(func() { mainCB = NewCallback(runMain) })
	mainMu.Lock()
	first := len(mainFns) == 0
	mainFns = append(mainFns, fn)
	mainMu.Unlock()
	if first {
		Call(fnDispatchAsync, mainQueue, 0, mainCB)
	}
}

func runMain(*Frame) {
	mainMu.Lock()
	q := mainFns
	mainFns = nil
	mainMu.Unlock()
	for _, fn := range q {
		Pool(fn)
	}
}

// Main выполняет fn на главном потоке и ждёт. С главного — сразу.
func Main(fn func()) {
	if IsMain() {
		Pool(fn)
		return
	}
	done := make(chan struct{})
	Async(func() { defer close(done); fn() })
	<-done
}

// --- Блоки. ---

// CallBlock зовёт блок Objective-C: адрес функции — по смещению 16, сам блок
// уходит первым аргументом.
func CallBlock(block ID, args ...any) Ret {
	if block == 0 {
		return Ret{}
	}
	fn := *(*uintptr)(Ptr(uintptr(block) + 16))
	return Call(fn, append([]any{block}, args...)...)
}

// CopyBlock копирует блок в кучу (_Block_copy): нужно, чтобы держать блок
// системы (например completionHandler делегата) дольше вызова. 0 — для 0.
func CopyBlock(b ID) ID {
	if b == 0 {
		return 0
	}
	return ID(Call(Symbol(0, "_Block_copy"), b).R0)
}

// ReleaseBlock отпускает блок, скопированный CopyBlock (_Block_release).
func ReleaseBlock(b ID) {
	if b != 0 {
		Call(Symbol(0, "_Block_release"), b)
	}
}

var blockNoopABI0 uintptr

// blockLiteral — глобальный блок: копировать и освобождать его не нужно.
type blockLiteral struct {
	isa      uintptr
	flags    int32
	reserved int32
	invoke   uintptr
	desc     *blockDescriptor
}

type blockDescriptor struct{ reserved, size uintptr }

var (
	blocksMu sync.Mutex
	blocks   []*blockLiteral
)

// GlobalBlock — блок с телом invoke (функция C: блок — первым аргументом).
// Живёт до выхода программы.
func GlobalBlock(invoke uintptr) ID {
	b := &blockLiteral{
		isa:    Symbol(0, "_NSConcreteGlobalBlock"),
		flags:  1 << 28, // BLOCK_IS_GLOBAL
		invoke: invoke,
		desc:   &blockDescriptor{size: unsafe.Sizeof(blockLiteral{})},
	}
	blocksMu.Lock()
	blocks = append(blocks, b)
	blocksMu.Unlock()
	return ID(uintptr(unsafe.Pointer(b)))
}

// NoopBlock — блок, который ничего не делает: для обработчиков завершения,
// которые нельзя передать пустыми.
var NoopBlock = sync.OnceValue(func() ID { return GlobalBlock(blockNoopABI0) })

var blockStoreABI0 uintptr

// Answer — ответ системы из обработчика завершения: первый аргумент блока
// после него самого. Блок не заходит в Go, поэтому годится для
// обработчиков, которые система зовёт со своих потоков.
type Answer struct {
	slot  *answerSlot
	block *answerBlock
}

type answerSlot struct {
	done  uint64
	value uintptr
}

type answerBlock struct {
	blockLiteral
	slot   *answerSlot
	retain uintptr
}

// NewAnswer — блок-ответ. object — ответ объект: он сохраняется с retain,
// отпустить его — дело вызывающего.
func NewAnswer(object bool) *Answer {
	ensure()
	a := &Answer{slot: new(answerSlot)}
	a.block = &answerBlock{
		blockLiteral: blockLiteral{
			isa:    Symbol(0, "_NSConcreteGlobalBlock"),
			flags:  1 << 28,
			invoke: blockStoreABI0,
			desc:   &blockDescriptor{size: unsafe.Sizeof(answerBlock{})},
		},
		slot: a.slot,
	}
	if object {
		a.block.retain = fnRetain
	}
	return a
}

// Block — сам блок для передачи системе.
func (a *Answer) Block() ID { return ID(uintptr(unsafe.Pointer(a.block))) }

// Wait ждёт ответа не дольше timeout. false — ответа нет.
func (a *Answer) Wait(timeout time.Duration) (uintptr, bool) {
	deadline := time.Now().Add(timeout)
	for {
		if atomic.LoadUint64(&a.slot.done) != 0 {
			v := a.slot.value
			runtime.KeepAlive(a.block)
			return v, true
		}
		if time.Now().After(deadline) {
			// Блок может прийти позже — держим его до выхода программы.
			blocksMu.Lock()
			late = append(late, a)
			blocksMu.Unlock()
			return 0, false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var late []*Answer

// --- Адреса. ---

// Ptr — адрес из системы как unsafe.Pointer, без жалоб go vet.
func Ptr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

// CStr — строка C с нулём на конце, в куче. Нуль внутри обрезает строку.
func CStr(s string) *byte {
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	b := make([]byte, len(s)+1)
	copy(b, s)
	return &b[0]
}

// GoCStr читает строку C с нулём на конце.
func GoCStr(p uintptr) string {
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
