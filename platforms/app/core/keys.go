package core

import (
	"crypto/ecdsa"
	"crypto/x509"
	"errors"

	"vauth/protocol"
)

// Keys — ключи ответов. Где они живут, решает платформа: Keystore (подписывает страница через
// мост — External), Secure Enclave и биометрия iOS, файл под защитой системы на компьютере.
type Keys interface {
	// External — подписывает страница (Android: vwebview.keys / vwebview.bio), а не Go.
	External() bool
	// Biometry — вид биометрии на устройстве ("face", "touch", "fingerprint"); нет — пусто.
	Biometry() string
	// Create заводит ключ alias. priv — что сохранить в базе (программный ключ); у ключа в
	// железе — пусто.
	Create(alias string, biometric bool) (pub string, priv []byte, err error)
	// Sign подписывает msg; reason — текст запроса биометрии.
	Sign(alias string, priv []byte, biometric bool, msg, reason string) (string, error)
	// Delete удаляет ключ из железа; программный исчезает вместе с записью в базе.
	Delete(alias string, biometric bool)
}

// ErrNoBiometry — проект требует биометрию, а на устройстве её нет.
var ErrNoBiometry = errors.New("на этом устройстве нет биометрии, а проект требует подтверждать ею")

// SoftKeys — программные ключи P-256: закрытая часть лежит в базе, а база зашифрована ключом
// под защитой системы (DPAPI, Связка ключей, Secret Service). Компьютер и запасной путь.
type SoftKeys struct{}

func (SoftKeys) External() bool   { return false }
func (SoftKeys) Biometry() string { return "" }

func (SoftKeys) Create(_ string, biometric bool) (string, []byte, error) {
	if biometric {
		return "", nil, ErrNoBiometry
	}
	return newSoftKey()
}

func (SoftKeys) Sign(_ string, priv []byte, _ bool, msg, _ string) (string, error) {
	return signSoft(priv, msg)
}

func (SoftKeys) Delete(string, bool) {}

func newSoftKey() (string, []byte, error) {
	k, err := protocol.NewKey()
	if err != nil {
		return "", nil, err
	}
	pub, err := protocol.EncodePublic(&k.PublicKey)
	if err != nil {
		return "", nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	return pub, der, err
}

func parseSoft(priv []byte) (*ecdsa.PrivateKey, error) {
	k, err := x509.ParsePKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("ключ не ECDSA")
	}
	return ek, nil
}

func signSoft(priv []byte, msg string) (string, error) {
	k, err := parseSoft(priv)
	if err != nil {
		return "", err
	}
	return protocol.Sign(k, msg)
}
