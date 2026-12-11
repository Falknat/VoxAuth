//go:build !(darwin && arm64 && vwvios)

package system

// PushEnvironment — пуши APNs подключены только у iOS.
func PushEnvironment() string { return "" }
