//go:build windows

// Package com — вызовы COM-объектов и обработчики, которые движок зовёт
// обратно в Go.
package com

import (
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"vwebview/platform/windows/w32"
)

const (
	S_OK          = 0
	E_NOINTERFACE = 0x80004002
)

// Object — указатель на любой COM-объект: первое поле у них — таблица методов.
type Object struct {
	Vtbl *[512]uintptr
}

// Call зовёт метод по номеру в таблице. Сам объект уходит первым аргументом.
//
//go:uintptrescapes
func (o *Object) Call(index int, args ...uintptr) uintptr {
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(unsafe.Pointer(o)))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(o.Vtbl[index], all...)
	return r
}

func (o *Object) AddRef() {
	if o != nil {
		o.Call(1)
	}
}

func (o *Object) Release() {
	if o != nil {
		o.Call(2)
	}
}

// Query — QueryInterface. nil, если объект такого интерфейса не знает.
func (o *Object) Query(iid *w32.GUID) *Object {
	if o == nil {
		return nil
	}
	var out *Object
	if hr := o.Call(0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); hr != S_OK {
		return nil
	}
	return out
}

// Failed — HRESULT означает ошибку.
func Failed(hr uintptr) bool { return int32(hr) < 0 }

// HResult — ошибка с кодом COM.
type HResult uintptr

func (h HResult) Error() string {
	return "HRESULT 0x" + strconv.FormatUint(uint64(uint32(h)), 16)
}

// Err — nil при успехе, иначе HResult.
func Err(hr uintptr) error {
	if Failed(hr) {
		return HResult(hr)
	}
	return nil
}

// GUID разбирает "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx".
func GUID(s string) w32.GUID {
	s = strings.Trim(s, "{}")
	hex := strings.ReplaceAll(s, "-", "")
	if len(hex) != 32 {
		panic("com: неверный GUID " + s)
	}
	b := make([]byte, 16)
	for i := range b {
		v, err := strconv.ParseUint(hex[i*2:i*2+2], 16, 8)
		if err != nil {
			panic("com: неверный GUID " + s)
		}
		b[i] = byte(v)
	}
	var g w32.GUID
	g.Data1 = uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	g.Data2 = uint16(b[4])<<8 | uint16(b[5])
	g.Data3 = uint16(b[6])<<8 | uint16(b[7])
	copy(g.Data4[:], b[8:])
	return g
}

var iidUnknown = GUID("00000000-0000-0000-C000-000000000046")

// Handler — COM-объект с единственным методом Invoke, реализованный на Go.
// Так устроены все обработчики событий и завершения у WebView2.
//
// Объект живёт в куче Go и держится в таблице live, пока на него есть ссылки:
// сборщик мусора не двигает объекты в куче, но и не знает, что адрес ушёл в
// движок.
type Handler struct {
	vtbl *handlerVtbl
	refs int32
	iid  w32.GUID
	fn   func(a uintptr, b unsafe.Pointer) uintptr
}

type handlerVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	Invoke         uintptr
}

var (
	liveMu sync.Mutex
	live   = map[*Handler]struct{}{}

	vtbl = &handlerVtbl{
		QueryInterface: syscall.NewCallback(handlerQuery),
		AddRef:         syscall.NewCallback(handlerAddRef),
		Release:        syscall.NewCallback(handlerRelease),
		Invoke:         syscall.NewCallback(handlerInvoke),
	}
)

// NewHandler заводит обработчик. Первая ссылка принадлежит вызывающему: её
// отпускают Release, когда объект больше не нужен.
//
// fn получает аргументы Invoke как есть: у событий это (sender, args), у
// завершений — (HRESULT, результат).
func NewHandler(iid w32.GUID, fn func(a uintptr, b unsafe.Pointer) uintptr) *Handler {
	h := &Handler{vtbl: vtbl, refs: 1, iid: iid, fn: fn}
	liveMu.Lock()
	live[h] = struct{}{}
	liveMu.Unlock()
	return h
}

// Ptr — адрес для передачи в движок.
func (h *Handler) Ptr() uintptr { return uintptr(unsafe.Pointer(h)) }

func (h *Handler) Release() { handlerRelease(h) }

func handlerQuery(h *Handler, iid *w32.GUID, out **Handler) uintptr {
	if *iid == iidUnknown || *iid == h.iid {
		*out = h
		handlerAddRef(h)
		return S_OK
	}
	*out = nil
	return E_NOINTERFACE
}

func handlerAddRef(h *Handler) uintptr {
	liveMu.Lock()
	defer liveMu.Unlock()
	h.refs++
	return uintptr(h.refs)
}

func handlerRelease(h *Handler) uintptr {
	liveMu.Lock()
	defer liveMu.Unlock()
	h.refs--
	if h.refs <= 0 {
		delete(live, h)
		return 0
	}
	return uintptr(h.refs)
}

func handlerInvoke(h *Handler, a uintptr, b unsafe.Pointer) uintptr {
	return h.fn(a, b)
}
