//go:build vwvios

package main

import (
	"errors"
	"os"
	"path/filepath"

	"vauth-app/core"

	"vwebview"
	"vwebview/engine/system"
)

const platform = "ios"

// appDir — Application Support в песочнице приложения.
func appDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, title)
	return dir, os.MkdirAll(dir, 0o755)
}

func noRuntime()                 {}
func noWindow(error)             {}
func inDock(*vwebview.App, bool) {}
func quitHides()                 {}

func newKeys() core.Keys { return enclaveKeys{} }

// enclaveKeys — ключи ответов в Secure Enclave: приватная часть не покидает телефон. С
// биометрией — ключ, который подписывает только после Face ID / Touch ID.
type enclaveKeys struct{}

func (enclaveKeys) External() bool   { return false }
func (enclaveKeys) Biometry() string { return system.Biometry() }

func (enclaveKeys) Create(alias string, biometric bool) (string, []byte, error) {
	var (
		k   system.DeviceKey
		err error
	)
	if biometric {
		k, err = system.OpenBiometricKey(alias)
	} else {
		k, err = system.OpenDeviceKey(alias)
	}
	if errors.Is(err, system.ErrBiometricUnavailable) {
		return "", nil, core.ErrNoBiometry
	}
	return k.Public, nil, err
}

func (enclaveKeys) Sign(alias string, _ []byte, biometric bool, msg, reason string) (string, error) {
	if biometric {
		return system.SignBiometricKey(alias, msg, reason)
	}
	return system.SignDeviceKey(alias, msg)
}

// Delete — ключ без биометрии system удалять не умеет: он остаётся в Secure Enclave неиспользуемым.
func (enclaveKeys) Delete(alias string, biometric bool) {
	if biometric {
		system.DeleteBiometricKey(alias)
	}
}
