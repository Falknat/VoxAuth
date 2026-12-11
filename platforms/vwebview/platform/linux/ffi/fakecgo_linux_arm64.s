//go:build !cgo

#include "textflag.h"

// Функции libc для обработчиков рантайма. Обработчики зовутся до рантайма
// (x_cgo_init) и без g (новый поток), поэтому написаны здесь, а не на Go.

TEXT libc_malloc_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_malloc(SB)
TEXT libc_free_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_free(SB)
TEXT libc_abort_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_abort(SB)
TEXT libc_setenv_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_setenv(SB)
TEXT libc_unsetenv_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_unsetenv(SB)
TEXT libc_sigfillset_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_sigfillset(SB)
TEXT libc_pthread_self_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_self(SB)
TEXT libc_pthread_create_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_create(SB)
TEXT libc_pthread_sigmask_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_sigmask(SB)
TEXT libc_pthread_getattr_np_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_getattr_np(SB)
TEXT libc_pthread_attr_init_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_attr_init(SB)
TEXT libc_pthread_attr_destroy_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_attr_destroy(SB)
TEXT libc_pthread_attr_getstack_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_attr_getstack(SB)
TEXT libc_pthread_attr_getstacksize_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_attr_getstacksize(SB)
TEXT libc_pthread_attr_setdetachstate_trampoline<>(SB),NOSPLIT|NOFRAME,$0-0
	JMP	libc_pthread_attr_setdetachstate(SB)

// Обработчики рантайма: их адреса — в переменных, которые иначе заполнил бы
// runtime/cgo. Рантайм объявляет их без значения, значение отсюда побеждает.
GLOBL	_cgo_init(SB), NOPTR, $8
DATA	_cgo_init(SB)/8, $x_cgo_init<>(SB)
GLOBL	_cgo_thread_start(SB), NOPTR, $8
DATA	_cgo_thread_start(SB)/8, $x_cgo_thread_start<>(SB)
GLOBL	_cgo_notify_runtime_init_done(SB), NOPTR, $8
DATA	_cgo_notify_runtime_init_done(SB)/8, $x_cgo_notify_runtime_init_done<>(SB)
GLOBL	_cgo_pthread_key_created(SB), NOPTR, $8
DATA	_cgo_pthread_key_created(SB)/8, $·keyCreated(SB)
GLOBL	runtime·_cgo_setenv(SB), NOPTR, $8
DATA	runtime·_cgo_setenv(SB)/8, $x_cgo_setenv<>(SB)
GLOBL	runtime·_cgo_unsetenv(SB), NOPTR, $8
DATA	runtime·_cgo_unsetenv(SB)/8, $x_cgo_unsetenv<>(SB)

// void x_cgo_init(G *g, void (*setg)(void*))
// Зовётся из rt0_go до всего: запомнить setg_gcc и поставить g->stacklo по
// настоящему стеку главного потока.
// Кадр, 112 байт: 0 R29, R30, 16 R19, R20, 32 pthread_attr_t, 96 адрес
// стека, 104 размер.
TEXT x_cgo_init<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$112, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	STP	(R19, R20), 16(RSP)
	MOVD	R0, R19
	MOVD	R1, ·setg_gcc(SB)

	ADD	$32, RSP, R0
	BL	libc_pthread_attr_init_trampoline<>(SB)
	BL	libc_pthread_self_trampoline<>(SB)
	ADD	$32, RSP, R1
	BL	libc_pthread_getattr_np_trampoline<>(SB)
	ADD	$32, RSP, R0
	ADD	$96, RSP, R1
	ADD	$104, RSP, R2
	BL	libc_pthread_attr_getstack_trampoline<>(SB)
	ADD	$32, RSP, R0
	BL	libc_pthread_attr_destroy_trampoline<>(SB)

	MOVD	96(RSP), R0
	MOVD	R0, 0(R19)

	LDP	16(RSP), (R19, R20)
	LDP	0(RSP), (R29, R30)
	ADD	$112, RSP
	RET

// void x_cgo_thread_start(ThreadStart *ts) — новый поток рантайма через
// pthread_create, с заблокированными сигналами на время создания.
// ThreadStart: 0 g, 8 tls, 16 fn.
// Кадр, 384 байта: 0 R29, R30, 16 R19, R20, 32 R21, R22, 48 pthread_attr_t,
// 112 sigset ign, 240 sigset old, 368 pthread_t, 376 размер стека.
TEXT x_cgo_thread_start<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$384, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	STP	(R19, R20), 16(RSP)
	STP	(R21, R22), 32(RSP)
	MOVD	R0, R20

	// своя копия ts: поток прочтёт её, когда этот вызов уже вернётся
	MOVD	$24, R0
	BL	libc_malloc_trampoline<>(SB)
	CBZ	R0, fail
	MOVD	R0, R19
	MOVD	0(R20), R1
	MOVD	R1, 0(R19)
	MOVD	8(R20), R1
	MOVD	R1, 8(R19)
	MOVD	16(R20), R1
	MOVD	R1, 16(R19)

	ADD	$112, RSP, R0
	BL	libc_sigfillset_trampoline<>(SB)
	MOVD	$2, R0 // SIG_SETMASK
	ADD	$112, RSP, R1
	ADD	$240, RSP, R2
	BL	libc_pthread_sigmask_trampoline<>(SB)

	ADD	$48, RSP, R0
	BL	libc_pthread_attr_init_trampoline<>(SB)
	ADD	$48, RSP, R0
	MOVD	$1, R1 // PTHREAD_CREATE_DETACHED
	BL	libc_pthread_attr_setdetachstate_trampoline<>(SB)
	// g->stackhi = размер стека потока; stacklo поставит mstart
	ADD	$48, RSP, R0
	ADD	$376, RSP, R1
	BL	libc_pthread_attr_getstacksize_trampoline<>(SB)
	MOVD	0(R19), R1
	MOVD	376(RSP), R2
	MOVD	R2, 8(R1)

	MOVD	$20, R21
retry:
	ADD	$368, RSP, R0
	ADD	$48, RSP, R1
	MOVD	$threadentry<>(SB), R2
	MOVD	R19, R3
	BL	libc_pthread_create_trampoline<>(SB)
	CMPW	$11, R0 // EAGAIN
	BNE	created
	SUB	$1, R21, R21
	CBNZ	R21, retry
created:
	MOVW	R0, R22

	ADD	$48, RSP, R0
	BL	libc_pthread_attr_destroy_trampoline<>(SB)
	MOVD	$2, R0
	ADD	$240, RSP, R1
	MOVD	ZR, R2
	BL	libc_pthread_sigmask_trampoline<>(SB)
	CBNZW	R22, fail

	LDP	32(RSP), (R21, R22)
	LDP	16(RSP), (R19, R20)
	LDP	0(RSP), (R29, R30)
	ADD	$384, RSP
	RET
fail:
	BL	libc_abort_trampoline<>(SB)
	RET

// void *threadentry(void *ts) — начало потока: освободить копию ts,
// поставить g (setg_gcc) и уйти в mstart. Как crosscall1 из runtime/cgo.
TEXT threadentry<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$96, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	STP	(R19, R20), 16(RSP)
	STP	(R21, R22), 32(RSP)
	STP	(R23, R24), 48(RSP)
	STP	(R25, R26), 64(RSP)
	STP	(R27, g), 80(RSP)

	MOVD	0(R0), R19
	MOVD	16(R0), R20
	BL	libc_free_trampoline<>(SB)
	MOVD	R19, R0
	MOVD	·setg_gcc(SB), R16
	BL	(R16)
	BL	(R20)

	LDP	80(RSP), (R27, g)
	LDP	64(RSP), (R25, R26)
	LDP	48(RSP), (R23, R24)
	LDP	32(RSP), (R21, R22)
	LDP	16(RSP), (R19, R20)
	LDP	0(RSP), (R29, R30)
	ADD	$96, RSP
	MOVD	ZR, R0
	RET

// void x_cgo_setenv(char **kv), x_cgo_unsetenv(char **k) — os.Setenv видно и
// библиотекам C (GDK_BACKEND и прочее читает GTK).
TEXT x_cgo_setenv<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$16, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	MOVD	8(R0), R1
	MOVD	0(R0), R0
	MOVD	$1, R2
	BL	libc_setenv_trampoline<>(SB)
	LDP	0(RSP), (R29, R30)
	ADD	$16, RSP
	RET

TEXT x_cgo_unsetenv<>(SB),NOSPLIT|NOFRAME,$0
	SUB	$16, RSP
	STP	(R29, R30), 0(RSP)
	MOVD	RSP, R29
	MOVD	0(R0), R0
	BL	libc_unsetenv_trampoline<>(SB)
	LDP	0(RSP), (R29, R30)
	ADD	$16, RSP
	RET

// Ждать готовности рантайма нужно только библиотекам c-shared — здесь нечего.
TEXT x_cgo_notify_runtime_init_done<>(SB),NOSPLIT|NOFRAME,$0
	RET
