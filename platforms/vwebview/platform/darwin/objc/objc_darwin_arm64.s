#include "textflag.h"

// Переходники к dlopen и dlsym: остальное находится через них.
TEXT libc_dlopen_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_dlopen(SB)
GLOBL	·dlopenABI0(SB), RODATA, $8
DATA	·dlopenABI0(SB)/8, $libc_dlopen_trampoline<>(SB)

TEXT libc_dlsym_trampoline<>(SB),NOSPLIT,$0-0
	JMP	libc_dlsym(SB)
GLOBL	·dlsymABI0(SB), RODATA, $8
DATA	·dlsymABI0(SB)/8, $libc_dlsym_trampoline<>(SB)

TEXT ·asmcgocall(SB),NOSPLIT,$0-20
	JMP	runtime·asmcgocall(SB)

// blockNoop — тело пустого блока: система может позвать его с любого потока,
// поэтому в Go оно не заходит.
TEXT blockNoop<>(SB),NOSPLIT|NOFRAME,$0
	RET
GLOBL	·blockNoopABI0(SB), RODATA, $8
DATA	·blockNoopABI0(SB)/8, $blockNoop<>(SB)

// blockStore — тело блока-ответа: первый аргумент после блока (x1) уходит в
// ячейку блока, объект — с retain. Тоже не заходит в Go: система зовёт
// обработчики завершения со своих потоков.
//   блок: 32 *slot (0 готово, 8 значение), 40 адрес objc_retain или 0.
TEXT blockStore<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	MOVD	R0, 16(RSP)
	MOVD	40(R0), R16
	MOVD	R1, R0
	CBZ	R16, store
	BL	(R16)
store:
	MOVD	16(RSP), R2
	MOVD	32(R2), R2
	MOVD	R0, 8(R2)
	MOVD	$1, R3
	STLR	R3, (R2)
	LDP	0(RSP), (R29, R30)
	ADD	$32, RSP
	RET
GLOBL	·blockStoreABI0(SB), RODATA, $8
DATA	·blockStoreABI0(SB)/8, $blockStore<>(SB)

// callTramp — функция по соглашению C, её зовёт syscall.syscall рантайма на
// системном стеке. x0 — *callFrame:
//   0 fn, 8 x[8], 72 d[8], 136 r0, 144 r1, 152 f[4], 184 n, 192 s[8].
// s — целые аргументы после восьмого, по 8 байт на стеке (так Apple кладёт
// 8-байтные аргументы). R19 сохраняется по соглашению C и держит кадр через
// вызов, R29 — указатель кадра, по нему восстанавливается RSP.
TEXT callTramp<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$32, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	R19, 16(RSP)
	MOVD	RSP, R29
	MOVD	R0, R19

	MOVD	184(R19), R9
	CBZ	R9, nostack
	ADD	$1, R9, R10
	AND	$~1, R10, R10
	LSL	$3, R10, R10
	SUB	R10, RSP
	MOVD	RSP, R11
	ADD	$192, R19, R12
copy:
	MOVD.P	8(R12), R13
	MOVD.P	R13, 8(R11)
	SUB	$1, R9, R9
	CBNZ	R9, copy
nostack:

	FMOVD	72(R19), F0
	FMOVD	80(R19), F1
	FMOVD	88(R19), F2
	FMOVD	96(R19), F3
	FMOVD	104(R19), F4
	FMOVD	112(R19), F5
	FMOVD	120(R19), F6
	FMOVD	128(R19), F7
	MOVD	16(R19), R1
	MOVD	24(R19), R2
	MOVD	32(R19), R3
	MOVD	40(R19), R4
	MOVD	48(R19), R5
	MOVD	56(R19), R6
	MOVD	64(R19), R7
	MOVD	8(R19), R0
	MOVD	0(R19), R16
	BL	(R16)

	MOVD	R0, 136(R19)
	MOVD	R1, 144(R19)
	FMOVD	F0, 152(R19)
	FMOVD	F1, 160(R19)
	FMOVD	F2, 168(R19)
	FMOVD	F3, 176(R19)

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
// runtime·cgocallback(callbackWrapPC, &frame, 0).
//
// Кадр, 384 байта от RSP:
//     0 место под LR вызываемого, 8 fn, 16 frame, 24 ctxt — аргументы cgocallback
//    32 R19–R28, 112 F8–F15, 176 R29, R30
//   192 Frame: 192 index, 200 x[8], 264 d[8], 328 stack, 336 r0, 344 r1, 352 f[4]
TEXT ·callbackasm1(SB),NOSPLIT|NOFRAME,$0
	SUB	$384, RSP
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
	ADD	$384, RSP, R9
	MOVD	R9, 328(RSP)
	MOVD	ZR, 336(RSP)
	MOVD	ZR, 344(RSP)
	MOVD	ZR, 352(RSP)
	MOVD	ZR, 360(RSP)
	MOVD	ZR, 368(RSP)
	MOVD	ZR, 376(RSP)

	// Без cgo у рантайма нет запасных M: на потоке без g (фоновая очередь
	// системы, например NetworkExtension) cgocallback крутился бы в needm
	// вечно. Такой вызов синхронно уходит на главный поток — он сидит в цикле,
	// запущенном из Go, и g у него есть. Главный поток без g на себя не
	// переводится (deadlock): там остаётся прежний путь.
	BL	runtime·load_g(SB)
	CBNZ	g, haveg
	MOVD	·fnMainNP(SB), R16
	BL	(R16)
	CBNZ	R0, haveg
	MOVD	·mainQueue(SB), R0
	ADD	$192, RSP, R1
	MOVD	$callbackMain<>(SB), R2
	MOVD	·fnDispatchSync(SB), R16
	BL	(R16)
	B	done

haveg:
	MOVD	·callbackWrapPC(SB), R9
	MOVD	R9, 8(RSP)
	ADD	$192, RSP, R9
	MOVD	R9, 16(RSP)
	MOVD	ZR, 24(RSP)
	BL	runtime·cgocallback(SB)

done:
	MOVD	336(RSP), R0
	MOVD	344(RSP), R1
	FMOVD	352(RSP), F0
	FMOVD	360(RSP), F1
	FMOVD	368(RSP), F2
	FMOVD	376(RSP), F3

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
	ADD	$384, RSP
	RET

// callbackMain — функция C для dispatch_sync_f: x0 — *Frame, собранный
// callbackasm1 на чужом потоке. Выполняет тот же обратный вызов на главном
// потоке; результат остаётся в Frame.
//
// Кадр, 192 байта от RSP:
//     0 место под LR вызываемого, 8 fn, 16 frame, 24 ctxt — аргументы cgocallback
//    32 R19–R28, 112 F8–F15, 176 R29, R30
TEXT callbackMain<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$192, RSP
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

	MOVD	R0, 16(RSP)
	MOVD	·callbackWrapPC(SB), R9
	MOVD	R9, 8(RSP)
	MOVD	ZR, 24(RSP)
	BL	runtime·load_g(SB)
	BL	runtime·cgocallback(SB)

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
	ADD	$192, RSP
	RET
