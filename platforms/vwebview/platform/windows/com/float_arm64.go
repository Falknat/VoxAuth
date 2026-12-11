//go:build windows && arm64

package com

import (
	"math"
	"syscall"
	"unsafe"
)

// floatTrampAddr — floatTramp (float_arm64.s): X1 → D0 и прыжок в X2.
var floatTrampAddr uintptr

// CallFloat зовёт метод с одним аргументом double (put_ZoomFactor). ARM64: дробные — в D0…D7,
// а вызов Windows из Go кладёт только X0…X7, поэтому — через переходник: биты числа во втором
// целом, метод — в третьем.
func (o *Object) CallFloat(index int, f float64) uintptr {
	r, _, _ := syscall.SyscallN(floatTrampAddr, uintptr(unsafe.Pointer(o)), uintptr(math.Float64bits(f)), o.Vtbl[index])
	return r
}
