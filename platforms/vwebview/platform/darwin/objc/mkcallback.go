//go:build ignore

// mkcallback пишет zcallback_darwin_arm64.s — таблицу входов обратных
// вызовов: каждый кладёт свой номер в R12 и прыгает в callbackasm1. Вход —
// ровно две команды по 4 байта, адрес входа i — callbackasm + 8*i.
//
//	go generate ./platform/darwin/objc
package main

import (
	"bytes"
	"fmt"
	"os"
)

// Должно совпадать с maxCallbacks в callback.go.
const entries = 256

func main() {
	var b bytes.Buffer
	b.WriteString("// Код создан mkcallback.go; НЕ ПРАВИТЬ.\n\n")
	b.WriteString("#include \"textflag.h\"\n\n")
	b.WriteString("TEXT ·callbackasm(SB),NOSPLIT|NOFRAME,$0\n")
	for i := 0; i < entries; i++ {
		fmt.Fprintf(&b, "\tMOVD\t$%d, R12\n\tB\t·callbackasm1(SB)\n", i)
	}
	if err := os.WriteFile("zcallback_darwin_arm64.s", b.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
