//go:build windows && arm64

package core

import (
	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
	"vwebview/platform/windows/webview2"
)

// putBounds — put_Bounds принимает RECT по значению. На ARM64 шестнадцать
// байт уходят в двух регистрах.
func putBounds(ctrl *com.Object, r w32.RECT) {
	lo := uintptr(uint32(r.Left)) | uintptr(uint32(r.Top))<<32
	hi := uintptr(uint32(r.Right)) | uintptr(uint32(r.Bottom))<<32
	ctrl.Call(webview2.CtlPutBounds, lo, hi)
}
