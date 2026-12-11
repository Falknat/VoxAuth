//go:build windows && !arm64

package core

import (
	"unsafe"

	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
	"vwebview/platform/windows/webview2"
)

// putBounds — put_Bounds принимает RECT по значению. На x64 структура больше
// восьми байт уходит указателем на копию.
func putBounds(ctrl *com.Object, r w32.RECT) {
	ctrl.Call(webview2.CtlPutBounds, uintptr(unsafe.Pointer(&r)))
}
