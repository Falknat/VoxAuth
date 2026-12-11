//go:build linux && amd64

package ffi

// System V: целые — rdi, rsi, rdx, rcx, r8, r9.
const intRegs = 6

// callbackEntrySize — байт на вход: CALL callbackasm1 (E8 rel32). Номер входа
// callbackasm1 узнаёт по адресу возврата.
const callbackEntrySize = 5
