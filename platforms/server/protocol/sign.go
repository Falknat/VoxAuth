// Package protocol — общее для сервера проекта и программы на устройстве: строка привязки,
// рукопожатие, шифрованный канал, подписи и сообщения.
//
// Подписываемые сообщения — строки (части через «\n»), а не бинарные склейки: телефон подписывает
// их ключом из Keystore / Secure Enclave через мост vwebview, а мост принимает строку. Формат
// подписи тот же, что у vwebview: ECDSA P-256 над SHA-256, 64 байта r||s, base64url без «=».
package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"math/big"
	"strings"
)

var (
	b64  = base64.RawURLEncoding
	std  = base64.StdEncoding
	errB = errors.New("protocol: неверная подпись")
)

// Message склеивает части подписываемого сообщения. Части — base64url или простые строки без
// «\n»: так склейка однозначна.
func Message(parts ...string) string { return strings.Join(parts, "\n") }

// NewKey — новый ключ P-256.
func NewKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// EncodePublic — открытый ключ в SPKI DER, base64 (стандартный, как у vwebview.keys).
func EncodePublic(pub *ecdsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	return std.EncodeToString(der), nil
}

// DecodePublic разбирает SPKI DER в base64; принимается и base64url — телефоны отдают по-разному.
// Не P-256 — ошибка.
func DecodePublic(s string) (*ecdsa.PublicKey, error) {
	der, err := std.DecodeString(s)
	if err != nil {
		if der, err = base64.RawStdEncoding.DecodeString(s); err != nil {
			if der, err = b64.DecodeString(strings.TrimRight(s, "=")); err != nil {
				return nil, errors.New("protocol: ключ не в base64")
			}
		}
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, errors.New("protocol: нужен ключ ECDSA P-256")
	}
	return pub, nil
}

// Sign подписывает сообщение: 64 байта r||s, base64url.
func Sign(key *ecdsa.PrivateKey, msg string) (string, error) {
	h := sha256.Sum256([]byte(msg))
	r, s, err := ecdsa.Sign(rand.Reader, key, h[:])
	if err != nil {
		return "", err
	}
	out := make([]byte, 64)
	r.FillBytes(out[:32])
	s.FillBytes(out[32:])
	return b64.EncodeToString(out), nil
}

// Verify проверяет подпись r||s (base64url, «=» в конце допускается). Не сошлось — ошибка.
func Verify(pub *ecdsa.PublicKey, msg, sig string) error {
	raw, err := b64.DecodeString(strings.TrimRight(sig, "="))
	if err != nil || len(raw) != 64 {
		return errB
	}
	h := sha256.Sum256([]byte(msg))
	r := new(big.Int).SetBytes(raw[:32])
	s := new(big.Int).SetBytes(raw[32:])
	if !ecdsa.Verify(pub, h[:], r, s) {
		return errB
	}
	return nil
}
