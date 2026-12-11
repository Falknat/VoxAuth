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
// системном стеке. x0 — *callFrame:
//   0 fn, 8 ns, 16 nf, 24 r0, 32 f0, 40 x[16], 168 d[8].
// Целые после восьмого — на стеке по 8 байт (так их кладёт AAPCS64 в Linux).
// R19 сохраняется по соглашению C и держит кадр через вызов, R29 — указатель
// кадра, по нему восстанавливается RSP.
TEXT callTramp<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	R19, 16(RSP)
	MOVD	RSP, R29
	MOVD	R0, R19

	MOVD	8(R19), R9
	CBZ	R9, nostack
	ADD	$1, R9, R10
	AND	$~1, R10, R10
	LSL	$3, R10, R10
	SUB	R10, RSP
	MOVD	RSP, R11
	ADD	$104, R19, R12
copy:
	MOVD.P	8(R12), R13
	MOVD.P	R13, 8(R11)
	SUB	$1, R9, R9
	CBNZ	R9, copy
nostack:

	FMOVD	168(R19), F0
	FMOVD	176(R19), F1
	FMOVD	184(R19), F2
	FMOVD	192(R19), F3
	FMOVD	200(R19), F4
	FMOVD	208(R19), F5
	FMOVD	216(R19), F6
	FMOVD	224(R19), F7
	MOVD	48(R19), R1
	MOVD	56(R19), R2
	MOVD	64(R19), R3
	MOVD	72(R19), R4
	MOVD	80(R19), R5
	MOVD	88(R19), R6
	MOVD	96(R19), R7
	MOVD	40(R19), R0
	MOVD	0(R19), R16
	BL	(R16)

	MOVD	R0, 24(R19)
	FMOVD	F0, 32(R19)

	MOVD	R29, RSP
	MOVD	16(RSP), R19
	LDP	0(RSP), (R29, R30)
	ADD	$32, RSP
	RET
GLOBL	·callTrampABI0(SB), RODATA, $8
DATA	·callTrampABI0(SB)/8, $callTramp<>(SB)

GLOBL	·callbackasmABI0(SB), RODATA, $8
DATA	·callbackasmABI0(SB)/8, $·callbackasm(SB)

// callbackasm1 — общий вход обратного вызова. Вход таблицы кладёт свой номер
// в R12 и прыгает сюда. Как crosscall2 из runtime/cgo: сохранить регистры,
// которые C ждёт нетронутыми, собрать Frame и позвать
// runtime·cgocallback(callbackWrapPC, &frame, 0). На чужом потоке g нет —
// cgocallback возьмёт запасной M.
//
// Кадр, 352 байта от RSP:
//     0 место под LR вызываемого, 8 fn, 16 frame, 24 ctxt — аргументы cgocallback
//    32 R19–R28, 112 F8–F15, 176 R29, R30
//   192 Frame: 192 index, 200 x[8], 264 d[8], 328 stack, 336 r0, 344 f0
TEXT ·callbackasm1(SB),NOSPLIT|NOFRAME,$0
	SUB	$352, RSP
	STP	(R29, R30), 176(RSP)
	ADD	$176, RSP, R29

	STP	(R19, R20), 32(RSP)
	STP	(R21, R22), 48(RSP)
	STP	(R23, R24), 64(RSP)
	STP	(R25, R26), 80(RSP)
	STP	(R27, g), 96(RSP)
	FSTPD	(F8, F9), 112(RSP)
	FSTPD	(F10, F11), 128(RSP)
	FSTPD	(F12, F13), 144(RSP)
	FSTPD	(F14, F15), 160(RSP)

	MOVD	R12, 192(RSP)
	STP	(R0, R1), 200(RSP)
	STP	(R2, R3), 216(RSP)
	STP	(R4, R5), 232(RSP)
	STP	(R6, R7), 248(RSP)
	FSTPD	(F0, F1), 264(RSP)
	FSTPD	(F2, F3), 280(RSP)
	FSTPD	(F4, F5), 296(RSP)
	FSTPD	(F6, F7), 312(RSP)
	ADD	$352, RSP, R9
	MOVD	R9, 328(RSP)
	MOVD	ZR, 336(RSP)
	MOVD	ZR, 344(RSP)

	BL	runtime·load_g(SB)
	MOVD	·callbackWrapPC(SB), R9
	MOVD	R9, 8(RSP)
	ADD	$192, RSP, R9
	MOVD	R9, 16(RSP)
	MOVD	ZR, 24(RSP)
	BL	runtime·cgocallback(SB)

	MOVD	336(RSP), R0
	FMOVD	344(RSP), F0

	LDP	32(RSP), (R19, R20)
	LDP	48(RSP), (R21, R22)
	LDP	64(RSP), (R23, R24)
	LDP	80(RSP), (R25, R26)
	LDP	96(RSP), (R27, g)
	FLDPD	112(RSP), (F8, F9)
	FLDPD	128(RSP), (F10, F11)
	FLDPD	144(RSP), (F12, F13)
	FLDPD	160(RSP), (F14, F15)
	LDP	176(RSP), (R29, R30)
	ADD	$352, RSP
	RET
