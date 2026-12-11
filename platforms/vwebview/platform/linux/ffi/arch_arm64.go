//go:build linux && arm64

package ffi

// AAPCS64: целые — x0–x7.
const intRegs = 8

// callbackEntrySize — байт на вход: MOVD $i, R12 и B.
const callbackEntrySize = 8
