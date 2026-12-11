package protocol

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

// Рукопожатие: устройство → hello{eph, nonce}; проект → {session, eph, nonce, sig}, где sig —
// подпись ключом проекта над транскриптом. Устройство проверяет её ключом из строки привязки:
// так подмена посередине видна и по голому http. Дальше обе стороны выводят из ECDH три ключа
// AES-256-GCM — по одному на поток (§ channel.go).

// Hello — первый запрос устройства. Всё — base64url.
type Hello struct {
	Eph   string `json:"eph"`   // эфемерный ключ ECDH P-256, несжатая точка
	Nonce string `json:"nonce"` // 32 случайных байта
}

// HelloReply — ответ проекта.
type HelloReply struct {
	Session string `json:"session"`
	Eph     string `json:"eph"`
	Nonce   string `json:"nonce"`
	Sig     string `json:"sig"` // подпись ключом проекта над HelloTranscript
}

// HelloTranscript — что подписывает проект. Сессия входит в транскрипт: подпись одной сессии
// не подходит к другой.
func HelloTranscript(h Hello, r HelloReply) string {
	return Message("vauth1-hello", h.Eph, h.Nonce, r.Eph, r.Nonce, r.Session)
}

// DeviceHello — состояние устройства между hello и ответом.
type DeviceHello struct {
	Hello Hello
	priv  *ecdh.PrivateKey
}

// StartHello — новый эфемерный ключ и hello для отправки.
func StartHello() (*DeviceHello, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	return &DeviceHello{
		Hello: Hello{Eph: b64.EncodeToString(priv.PublicKey().Bytes()), Nonce: b64.EncodeToString(nonce)},
		priv:  priv,
	}, nil
}

// Finish проверяет подпись проекта закреплённым ключом и открывает канал. Подпись не сошлась —
// ошибка: это подмена, соединение надо рвать.
func (d *DeviceHello) Finish(r HelloReply, project *ecdsa.PublicKey) (*Channel, error) {
	if err := Verify(project, HelloTranscript(d.Hello, r), r.Sig); err != nil {
		return nil, errors.New("protocol: подпись проекта не сошлась — подмена сервера")
	}
	peer, err := decodePoint(r.Eph)
	if err != nil {
		return nil, err
	}
	return newChannel(d.priv, peer, d.Hello, r, false)
}

// AcceptHello — сторона проекта: отвечает на hello и открывает канал. session выбирает
// вызывающий (случайный, уникальный).
func AcceptHello(h Hello, key *ecdsa.PrivateKey, session string) (*Channel, HelloReply, error) {
	var r HelloReply
	peer, err := decodePoint(h.Eph)
	if err != nil {
		return nil, r, err
	}
	if n, err := b64.DecodeString(h.Nonce); err != nil || len(n) < 16 {
		return nil, r, errors.New("protocol: неверный nonce")
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, r, err
	}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	r = HelloReply{Session: session, Eph: b64.EncodeToString(priv.PublicKey().Bytes()), Nonce: b64.EncodeToString(nonce)}
	if r.Sig, err = Sign(key, HelloTranscript(h, r)); err != nil {
		return nil, r, err
	}
	ch, err := newChannel(priv, peer, h, r, true)
	return ch, r, err
}

func decodePoint(s string) (*ecdh.PublicKey, error) {
	raw, err := b64.DecodeString(s)
	if err != nil {
		return nil, errors.New("protocol: неверный эфемерный ключ")
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, errors.New("protocol: неверный эфемерный ключ")
	}
	return pub, nil
}

func newChannel(priv *ecdh.PrivateKey, peer *ecdh.PublicKey, h Hello, r HelloReply, project bool) (*Channel, error) {
	secret, err := priv.ECDH(peer)
	if err != nil {
		return nil, err
	}
	th := sha256.Sum256([]byte(HelloTranscript(h, r)))
	ch := &Channel{session: r.Session, binding: b64.EncodeToString(th[:]), project: project}
	for i, info := range streamInfo {
		k, err := hkdf.Key(sha256.New, secret, th[:], info, 32)
		if err != nil {
			return nil, err
		}
		block, _ := aes.NewCipher(k)
		if ch.streams[i].aead, err = cipher.NewGCM(block); err != nil {
			return nil, err
		}
	}
	return ch, nil
}
