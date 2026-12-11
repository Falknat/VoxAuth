//go:build darwin && arm64 && vwvios

package system

import "vwebview/platform/darwin/objc"

// secretAccess — ключ Protect читается после первой разблокировки (фоновые
// задачи тоже до него дотягиваются) и только на этом устройстве: ни в
// резервную копию, ни на новый телефон он не уезжает.
func secretAccess() (key, value objc.ID) {
	return objc.Const("kSecAttrAccessible"), objc.Const("kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly")
}
