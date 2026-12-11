//go:build !(darwin && arm64 && vwvios)

package system

import "vwebview/engine/domain"

// OpenDeviceKey — ключа устройства здесь пока нет (см. DeviceKey).
func OpenDeviceKey(string) (DeviceKey, error) { return DeviceKey{}, domain.ErrUnsupported }

// SignDeviceKey — ключа устройства здесь пока нет (см. DeviceKey).
func SignDeviceKey(string, string) (string, error) { return "", domain.ErrUnsupported }
