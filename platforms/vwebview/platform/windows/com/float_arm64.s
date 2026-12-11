//go:build windows

#include "textflag.h"

// floatTramp — вход из C (syscall): X0 — объект, X1 — биты double, X2 — метод. Число — в D0,
// объект остаётся в X0, дальше — сам метод: его возврат уходит вызывающему.
TEXT floatTramp<>(SB),NOSPLIT|NOFRAME,$0-0
	FMOVD	R1, F0
	MOVD	R2, R9
	B	(R9)

GLOBL	·floatTrampAddr(SB), RODATA, $8
DATA	·floatTrampAddr(SB)/8, $floatTramp<>(SB)
