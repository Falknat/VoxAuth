package main

import "syscall"

// systemLang — язык интерфейса Windows для core.SetLang: у LANGID основной язык — младшие 10 бит,
// 0x19 — русский.
func systemLang() string {
	id, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	if id&0x3ff == 0x19 {
		return "ru"
	}
	return "en"
}
