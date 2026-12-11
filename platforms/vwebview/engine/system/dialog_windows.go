//go:build windows

package system

import (
	"runtime"
	"syscall"
	"unsafe"
)

var (
	messageBoxW      = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	getSaveFileNameW = syscall.NewLazyDLL("comdlg32.dll").NewProc("GetSaveFileNameW")
	coInitializeEx   = syscall.NewLazyDLL("ole32.dll").NewProc("CoInitializeEx")
)

func str(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

// Ask — системный вопрос «да / нет» с иконкой ошибки.
func Ask(owner uintptr, title, text string) bool {
	const yesNo, iconError, idYes = 0x4, 0x10, 6
	r, _, _ := messageBoxW.Call(owner, uintptr(unsafe.Pointer(str(text))), uintptr(unsafe.Pointer(str(title))), yesNo|iconError)
	return r == idYes
}

type openFileName struct {
	StructSize    uint32
	Owner         uintptr
	Instance      uintptr
	Filter        *uint16
	CustomFilter  *uint16
	MaxCustFilter uint32
	FilterIndex   uint32
	File          *uint16
	MaxFile       uint32
	FileTitle     *uint16
	MaxFileTitle  uint32
	InitialDir    *uint16
	Title         *uint16
	Flags         uint32
	FileOffset    uint16
	FileExtension uint16
	DefExt        *uint16
	CustData      uintptr
	Hook          uintptr
	TemplateName  *uint16
	Reserved      uintptr
	Reserved2     uint32
	FlagsEx       uint32
}

// SaveFile — системный диалог «сохранить как». Путь и true, если человек
// выбрал место.
//
// Диалог крутит свой цикл сообщений, поэтому открывается на отдельном потоке с
// COM: без него система выдаёт диалог старого образца.
func SaveFile(opts SaveOptions) (string, bool) {
	type result struct {
		path string
		ok   bool
	}
	done := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		const apartmentThreaded, disableOLE1DDE = 0x2, 0x4
		coInitializeEx.Call(0, apartmentThreaded|disableOLE1DDE)

		buf := make([]uint16, 32768)
		name, _ := syscall.UTF16FromString(opts.Name)
		copy(buf, name)

		var filter []uint16
		for _, f := range opts.Filters {
			n, _ := syscall.UTF16FromString(f.Name)
			p, _ := syscall.UTF16FromString(f.Pattern)
			filter = append(filter, n...)
			filter = append(filter, p...)
		}
		filter = append(filter, 0)

		const overwritePrompt, noChangeDir, pathMustExist, explorer = 0x2, 0x8, 0x800, 0x80000
		ofn := openFileName{
			Owner:       opts.Owner,
			File:        &buf[0],
			MaxFile:     uint32(len(buf)),
			FilterIndex: 1,
			Flags:       overwritePrompt | noChangeDir | pathMustExist | explorer,
		}
		ofn.StructSize = uint32(unsafe.Sizeof(ofn))
		if len(opts.Filters) > 0 {
			ofn.Filter = &filter[0]
		}
		if opts.Title != "" {
			ofn.Title = str(opts.Title)
		}
		if opts.DefaultExt != "" {
			ofn.DefExt = str(opts.DefaultExt)
		}

		r, _, _ := getSaveFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
		if r == 0 {
			done <- result{}
			return
		}
		path := syscall.UTF16ToString(buf)
		done <- result{path: path, ok: path != ""}
	}()
	res := <-done
	return res.path, res.ok
}
