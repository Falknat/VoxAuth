//go:build darwin && arm64 && !vwvios

package system

import "vwebview/platform/darwin/objc"

// secretAccess — доступность записи в связке ключей. Связка macOS решает это
// сама, по учётной записи.
func secretAccess() (key, value objc.ID) { return 0, 0 }
