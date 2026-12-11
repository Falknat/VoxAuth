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
// настоящему стеку главного потока. Кадр, 80 байт: 0 pthread_attr_t,
// 64 адрес стека, 72 размер.
TEXT x_cgo_init<>(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	BX
	PUSHQ	R12
	PUSHQ	R13
	SUBQ	$80, SP
	MOVQ	DI, BX
	MOVQ	SI, ·setg_gcc(SB)

	MOVQ	SP, DI
	CALL	libc_pthread_attr_init_trampoline<>(SB)
	CALL	libc_pthread_self_trampoline<>(SB)
	MOVQ	AX, DI
	MOVQ	SP, SI
	CALL	libc_pthread_getattr_np_trampoline<>(SB)
	MOVQ	SP, DI
	LEAQ	64(SP), SI
	LEAQ	72(SP), DX
	CALL	libc_pthread_attr_getstack_trampoline<>(SB)
	MOVQ	SP, DI
	CALL	libc_pthread_attr_destroy_trampoline<>(SB)

	MOVQ	64(SP), AX
	MOVQ	AX, 0(BX)

	ADDQ	$80, SP
	POPQ	R13
	POPQ	R12
	POPQ	BX
	RET

// void x_cgo_thread_start(ThreadStart *ts) — новый поток рантайма через
// pthread_create, с заблокированными сигналами на время создания.
// ThreadStart: 0 g, 8 tls, 16 fn.
// Кадр, 328 байт: 0 pthread_attr_t, 64 sigset ign, 192 sigset old,
// 320 pthread_t / размер стека.
TEXT x_cgo_thread_start<>(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	BX
	PUSHQ	R12
	PUSHQ	R13
	PUSHQ	R14
	SUBQ	$328, SP
	MOVQ	DI, R12

	// своя копия ts: поток прочтёт её, когда этот вызов уже вернётся
	MOVQ	$24, DI
	CALL	libc_malloc_trampoline<>(SB)
	TESTQ	AX, AX
	JZ	fail
	MOVQ	AX, BX
	MOVQ	0(R12), CX
	MOVQ	CX, 0(BX)
	MOVQ	8(R12), CX
	MOVQ	CX, 8(BX)
	MOVQ	16(R12), CX
	MOVQ	CX, 16(BX)

	LEAQ	64(SP), DI
	CALL	libc_sigfillset_trampoline<>(SB)
	MOVL	$2, DI // SIG_SETMASK
	LEAQ	64(SP), SI
	LEAQ	192(SP), DX
	CALL	libc_pthread_sigmask_trampoline<>(SB)

	MOVQ	SP, DI
	CALL	libc_pthread_attr_init_trampoline<>(SB)
	MOVQ	SP, DI
	MOVL	$1, SI // PTHREAD_CREATE_DETACHED
	CALL	libc_pthread_attr_setdetachstate_trampoline<>(SB)
	// g->stackhi = размер стека потока; stacklo поставит mstart
	MOVQ	SP, DI
	LEAQ	320(SP), SI
	CALL	libc_pthread_attr_getstacksize_trampoline<>(SB)
	MOVQ	0(BX), CX
	MOVQ	320(SP), AX
	MOVQ	AX, 8(CX)

	MOVQ	$20, R13
retry:
	LEAQ	320(SP), DI
	MOVQ	SP, SI
	LEAQ	threadentry<>(SB), DX
	MOVQ	BX, CX
	CALL	libc_pthread_create_trampoline<>(SB)
	CMPL	AX, $11 // EAGAIN
	JNE	created
	DECQ	R13
	JNZ	retry
created:
	MOVL	AX, R14

	MOVQ	SP, DI
	CALL	libc_pthread_attr_destroy_trampoline<>(SB)
	MOVL	$2, DI
	LEAQ	192(SP), SI
	XORL	DX, DX
	CALL	libc_pthread_sigmask_trampoline<>(SB)
	TESTL	R14, R14
	JNZ	fail

	ADDQ	$328, SP
	POPQ	R14
	POPQ	R13
	POPQ	R12
	POPQ	BX
	RET
fail:
	CALL	libc_abort_trampoline<>(SB)
	RET

// void *threadentry(void *ts) — начало потока: освободить копию ts,
// поставить g (setg_gcc) и уйти в mstart. Как crosscall1 из runtime/cgo.
TEXT threadentry<>(SB),NOSPLIT|NOFRAME,$0
	PUSHQ	BX
	PUSHQ	BP
	PUSHQ	R12
	PUSHQ	R13
	PUSHQ	R14
	PUSHQ	R15
	SUBQ	$8, SP
	MOVQ	0(DI), R12
	MOVQ	16(DI), R13
	CALL	libc_free_trampoline<>(SB)
	MOVQ	R12, DI
	MOVQ	·setg_gcc(SB), AX
	CALL	AX
	CALL	R13
	ADDQ	$8, SP
	POPQ	R15
	POPQ	R14
	POPQ	R13
	POPQ	R12
	POPQ	BP
	POPQ	BX
	XORL	AX, AX
	RET

// void x_cgo_setenv(char **kv), x_cgo_unsetenv(char **k) — os.Setenv видно и
// библиотекам C (GDK_BACKEND и прочее читает GTK).
TEXT x_cgo_setenv<>(SB),NOSPLIT|NOFRAME,$0
	SUBQ	$8, SP
	MOVQ	8(DI), SI
	MOVQ	0(DI), DI
	MOVL	$1, DX
	CALL	libc_setenv_trampoline<>(SB)
	ADDQ	$8, SP
	RET

TEXT x_cgo_unsetenv<>(SB),NOSPLIT|NOFRAME,$0
	SUBQ	$8, SP
	MOVQ	0(DI), DI
	CALL	libc_unsetenv_trampoline<>(SB)
	ADDQ	$8, SP
	RET

// Ждать готовности рантайма нужно только библиотекам c-shared — здесь нечего.
TEXT x_cgo_notify_runtime_init_done<>(SB),NOSPLIT|NOFRAME,$0
	RET
