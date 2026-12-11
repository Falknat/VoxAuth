//go:build windows && !arm64

package com

import "math"

// CallFloat зовёт метод с одним аргументом double (put_ZoomFactor). x64: вызов Windows кладёт
// первые четыре аргумента и в целые регистры, и в XMM — хватает битов числа.
func (o *Object) CallFloat(index int, f float64) uintptr {
	return o.Call(index, uintptr(math.Float64bits(f)))
}
