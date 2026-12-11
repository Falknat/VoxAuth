#include "textflag.h"

// Переходники к dlopen, dlsym и dlerror: остальное находится через них.
TEXT libc_dlopen_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_dlopen(SB)
GLOBL	·dlopenABI0(SB), RODATA, $8
DATA	·dlopenABI0(SB)/8, $libc_dlopen_trampoline<>(SB)

TEXT libc_dlsym_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_dlsym(SB)
GLOBL	·dlsymABI0(SB), RODATA, $8
DATA	·dlsymABI0(SB)/8, $libc_dlsym_trampoline<>(SB)

TEXT libc_dlerror_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_dlerror(SB)
GLOBL	·dlerrorABI0(SB), RODATA, $8
DATA	·dlerrorABI0(SB)/8, $libc_dlerror_trampoline<>(SB)

// callTramp — функция по соглашению C, её зовёт runtime.cgocall на
// системном стеке. DI — *callFrame:
//   0 fn, 8 ns, 16 nf, 24 r0, 32 f0, 40 x[16], 168 d[8].
// Целые после шестого — на стеке по 8 байт, стек перед CALL выровнен на 16.
// BX сохраняется по соглашению C и держит кадр через вызов, BP — по нему
// восстанавливается SP.
TEXT callTramp<>(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	BP
	MOVQ	SP, BP
	PUSHQ	BX
	PUSHQ	R12
	MOVQ	DI, BX

	MOVQ	8(BX), CX
	MOVQ	CX, AX
	INCQ	AX
	ANDQ	$~1, AX
	SHLQ	$3, AX
	SUBQ	AX, SP
	LEAQ	88(BX), SI
	MOVQ	SP, DI
	CLD
	REP; MOVSQ

	MOVSD	168(BX), X0
	MOVSD	176(BX), X1
	MOVSD	184(BX), X2
	MOVSD	192(BX), X3
	MOVSD	200(BX), X4
	MOVSD	208(BX), X5
	MOVSD	216(BX), X6
	MOVSD	224(BX), X7
	MOVQ	40(BX), DI
	MOVQ	48(BX), SI
	MOVQ	56(BX), DX
	MOVQ	64(BX), CX
	MOVQ	72(BX), R8
	MOVQ	80(BX), R9
	MOVQ	16(BX), AX
	MOVQ	0(BX), R10
	CALL	R10

	MOVQ	AX, 24(BX)
	MOVSD	X0, 32(BX)

	LEAQ	-16(BP), SP
	POPQ	R12
	POPQ	BX
	POPQ	BP
	RET
GLOBL	·callTrampABI0(SB), RODATA, $8
DATA	·callTrampABI0(SB)/8, $callTramp<>(SB)

GLOBL	·callbackasmABI0(SB), RODATA, $8
DATA	·callbackasmABI0(SB)/8, $·callbackasm(SB)

// callbackasm1 — общий вход обратного вызова. Вход таблицы — CALL сюда, его
// адрес возврата даёт номер входа. Как crosscall2 из runtime/cgo: сохранить
// регистры, которые C ждёт нетронутыми, собрать Frame и позвать
// runtime·cgocallback(callbackWrapPC, &frame, 0).
//
// Кадр, 216 байт от SP:
//     0 fn, 8 frame, 16 ctxt — аргументы cgocallback
//    24 BX, 32 BP, 40 R12, 48 R13, 56 R14, 64 R15
//    72 Frame: 72 index, 80 x[6], 128 d[8], 192 stack, 200 r0, 208 f0
TEXT ·callbackasm1(SB),NOSPLIT|NOFRAME,$0
	MOVQ	0(SP), R11
	ADDQ	$8, SP
	SUBQ	$216, SP

	MOVQ	BX, 24(SP)
	MOVQ	BP, 32(SP)
	MOVQ	R12, 40(SP)
	MOVQ	R13, 48(SP)
	MOVQ	R14, 56(SP)
	MOVQ	R15, 64(SP)
	LEAQ	32(SP), BP

	MOVQ	DI, 80(SP)
	MOVQ	SI, 88(SP)
	MOVQ	DX, 96(SP)
	MOVQ	CX, 104(SP)
	MOVQ	R8, 112(SP)
	MOVQ	R9, 120(SP)
	MOVSD	X0, 128(SP)
	MOVSD	X1, 136(SP)
	MOVSD	X2, 144(SP)
	MOVSD	X3, 152(SP)
	MOVSD	X4, 160(SP)
	MOVSD	X5, 168(SP)
	MOVSD	X6, 176(SP)
	MOVSD	X7, 184(SP)
	// аргументы вызывающего на стеке — за его адресом возврата
	LEAQ	224(SP), AX
	MOVQ	AX, 192(SP)
	MOVQ	$0, 200(SP)
	MOVQ	$0, 208(SP)

	// номер входа: адрес возврата = callbackasm + 5*(номер+1)
	LEAQ	·callbackasm(SB), AX
	SUBQ	AX, R11
	MOVQ	R11, AX
	XORL	DX, DX
	MOVQ	$5, CX
	DIVQ	CX
	DECQ	AX
	MOVQ	AX, 72(SP)

	MOVQ	·callbackWrapPC(SB), AX
	MOVQ	AX, 0(SP)
	LEAQ	72(SP), AX
	MOVQ	AX, 8(SP)
	MOVQ	$0, 16(SP)
	CALL	runtime·cgocallback(SB)

	MOVQ	200(SP), AX
	MOVSD	208(SP), X0

	MOVQ	24(SP), BX
	MOVQ	32(SP), BP
	MOVQ	40(SP), R12
	MOVQ	48(SP), R13
	MOVQ	56(SP), R14
	MOVQ	64(SP), R15
	ADDQ	$216, SP
	RET
