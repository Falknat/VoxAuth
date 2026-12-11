//go:build !(darwin && arm64 && vwvios)

package system

import "vwebview/engine/domain"

// Biometry — биометрии здесь пока нет (см. biometric.go).
func Biometry() string { return "" }

// OpenBiometricKey — ключа входа здесь пока нет (см. biometric.go).
func OpenBiometricKey(string) (DeviceKey, error) { return DeviceKey{}, domain.ErrUnsupported }

// SignBiometricKey — ключа входа здесь пока нет (см. biometric.go).
func SignBiometricKey(string, string, string) (string, error) { return "", domain.ErrUnsupported }

// DeleteBiometricKey — ключа входа здесь пока нет (см. biometric.go).
func DeleteBiometricKey(string) error { return domain.ErrUnsupported }
