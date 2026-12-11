//go:build linux && (amd64 || arm64) && !cgo

package ffi

import _ "unsafe" // go:linkname

// Вместо runtime/cgo. Рантайм с iscgo создаёт потоки через _cgo_thread_start
// (pthread_create — у потока есть TLS glibc, и в нём же лежит g), а на старте
// зовёт _cgo_init. Сами обработчики — fakecgo_linux_*.s.
//
// Обработчики завязаны на внутренности рантайма (go:linkname, порядок полей
// G и ThreadStart): новую версию Go проверять запуском окна.

//go:cgo_import_dynamic libc_malloc malloc "libc.so.6"
//go:cgo_import_dynamic libc_free free "libc.so.6"
//go:cgo_import_dynamic libc_abort abort "libc.so.6"
//go:cgo_import_dynamic libc_setenv setenv "libc.so.6"
//go:cgo_import_dynamic libc_unsetenv unsetenv "libc.so.6"
//go:cgo_import_dynamic libc_sigfillset sigfillset "libc.so.6"
//go:cgo_import_dynamic libc_pthread_self pthread_self "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_create pthread_create "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_sigmask pthread_sigmask "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_getattr_np pthread_getattr_np "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_attr_init pthread_attr_init "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_attr_destroy pthread_attr_destroy "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_attr_getstack pthread_attr_getstack "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_attr_getstacksize pthread_attr_getstacksize "libpthread.so.0"
//go:cgo_import_dynamic libc_pthread_attr_setdetachstate pthread_attr_setdetachstate "libpthread.so.0"
//go:cgo_import_dynamic _ _ "libpthread.so.0"

//go:linkname _iscgo runtime.iscgo
var _iscgo = true

// x_crosscall2_ptr нужен только потокам C, которые сами входят в Go и
// выходят (c-shared): здесь им незачем.
//
//go:linkname _set_crosscall2 runtime.set_crosscall2
var _set_crosscall2 = setCrosscall2

func setCrosscall2() {}

var (
	// setg_gcc — функция рантайма, которая ставит g потоку; её даёт x_cgo_init.
	setg_gcc uintptr
	// keyCreated — 0: ключа pthread для отвязки M при выходе потока C нет,
	// запасной M рантайм отпускает после каждого обратного вызова.
	keyCreated uintptr
)
