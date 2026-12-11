//go:build !vwvios && !vauthandroid

package main

import "vauth-app/core"

// newKeys — на компьютере ключи программные: база под защитой системы (DPAPI, Связка ключей,
// Secret Service).
func newKeys() core.Keys { return core.SoftKeys{} }
