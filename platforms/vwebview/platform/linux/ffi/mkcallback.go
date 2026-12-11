//go:build ignore

// mkcallback пишет zcallback_linux_amd64.s и zcallback_linux_arm64.s —
// таблицы входов обратных вызовов.
//
// amd64: вход — CALL callbackasm1 (5 байт), номер callbackasm1 считает по
// адресу возврата. arm64: вход кладёт свой номер в R12 и прыгает в
// callbackasm1, ровно две команды по 4 байта.
//
//	go generate ./platform/linux/ffi
package main

import (
	"bytes"
	"fmt"
	"os"
)

// Должно совпадать с maxCallbacks в callback.go.
const entries = 64

func main() {
	write("zcallback_linux_amd64.s", func(b *bytes.Buffer, i int) {
		b.WriteString("\tCALL\t·callbackasm1(SB)\n")
	})
	write("zcallback_linux_arm64.s", func(b *bytes.Buffer, i int) {
		fmt.Fprintf(b, "\tMOVD\t$%d, R12\n\tB\t·callbackasm1(SB)\n", i)
	})
}

func write(name string, entry func(*bytes.Buffer, int)) {
	var b bytes.Buffer
	b.WriteString("// Код создан mkcallback.go; НЕ ПРАВИТЬ.\n\n")
	b.WriteString("//go:build linux\n\n")
	b.WriteString("#include \"textflag.h\"\n\n")
	b.WriteString("TEXT ·callbackasm(SB),NOSPLIT|NOFRAME,$0\n")
	for i := 0; i < entries; i++ {
		entry(&b, i)
	}
	if err := os.WriteFile(name, b.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
