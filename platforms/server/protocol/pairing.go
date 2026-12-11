package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"net/url"
	"strings"
)

// PairingPrefix — начало строки привязки (и QR, и ключа для ручного ввода).
const PairingPrefix = "vauth1:"

// ModePoll — простой режим: сайт сам отвечает программе по одному адресу, программа
// опрашивает его. Ключа проекта нет, подлинность сайта — по TLS (если сайт дал https); CRC в
// строке необязателен.
const ModePoll = "poll"

// Pairing — содержимое строки привязки. Секретны только Token (+ PIN, который в строку не
// входит): ключ и адреса проекта открыты, имени и комментарию программа доверяет — строку
// показывает сам проект в своей авторизованной зоне.
type Pairing struct {
	V         int      `json:"v"`
	Name      string   `json:"n"`
	Comment   string   `json:"c,omitempty"`
	URLs      []string `json:"u"`
	Key       string   `json:"k"` // открытый ключ проекта, SPKI DER base64
	Token     string   `json:"t"` // одноразовый токен привязки, base64url 128 бит
	PIN       bool     `json:"p,omitempty"`
	Biometric bool     `json:"b,omitempty"` // ключ привязки — только биометрический
	Mode      string   `json:"m,omitempty"` // "" — сервер vAuth, ModePoll — простой режим
	// Pin — простой режим: отпечаток ключа самоподписанного сертификата сайта (PinOf). Есть —
	// сайт узнаётся по нему, а не по цепочке до УЦ; пусто — сертификат проверяется как обычно.
	Pin string `json:"s,omitempty"`
}

// String — «vauth1:» + base64url(JSON ‖ CRC32 big-endian). CRC ловит опечатки при ручном вводе
// до обращения к сети; защиты не даёт и не должен.
func (p Pairing) String() string {
	p.V = 1
	j, _ := json.Marshal(p)
	buf := binary.BigEndian.AppendUint32(j, crc32.ChecksumIEEE(j))
	return PairingPrefix + b64.EncodeToString(buf)
}

// ParsePairing разбирает строку привязки. Пробелы и переносы (ручной ввод, копирование
// из письма) игнорируются. Ошибка — если строка испорчена, версия не та или нет обязательного.
func ParsePairing(s string) (Pairing, error) {
	var p Pairing
	s = strings.Join(strings.Fields(s), "")
	if !strings.HasPrefix(s, PairingPrefix) {
		return p, errors.New("protocol: это не ключ vAuth")
	}
	raw, err := b64.DecodeString(strings.TrimRight(s[len(PairingPrefix):], "="))
	if err != nil || len(raw) < 5 {
		return p, errors.New("protocol: ключ испорчен")
	}
	j, sum := raw[:len(raw)-4], binary.BigEndian.Uint32(raw[len(raw)-4:])
	crc := crc32.ChecksumIEEE(j) == sum
	if !crc {
		j = raw // простой режим: JSON без CRC
	}
	if err := json.Unmarshal(j, &p); err != nil || !crc && p.Mode != ModePoll {
		if !crc {
			return Pairing{}, errors.New("protocol: ключ испорчен (опечатка?)")
		}
		return Pairing{}, errors.New("protocol: ключ испорчен")
	}
	if p.V != 1 {
		return p, errors.New("protocol: ключ от другой версии vAuth")
	}
	if p.Mode == ModePoll {
		if len(p.URLs) != 1 || p.Token == "" {
			return p, errors.New("protocol: в ключе нет адреса или токена")
		}
		if err := CheckPollURL(p.URLs[0]); err != nil {
			return p, err
		}
		return p, CheckPin(p.URLs[0], p.Pin)
	}
	if p.Mode != "" {
		return p, errors.New("protocol: ключ от новой версии vAuth — обновите программу")
	}
	if len(p.URLs) == 0 || p.Key == "" || p.Token == "" {
		return p, errors.New("protocol: в ключе нет адреса, ключа проекта или токена")
	}
	if _, err := DecodePublic(p.Key); err != nil {
		return p, err
	}
	return p, nil
}

// CheckPollURL — адрес простого режима: https или http — как решил сайт. По https подлинность
// сайта — по сертификату. По http (сервер по IP без сертификата) запросы программы всё равно
// подписаны ключом устройства и ответ не подделать, но ответы сайта не защищены: кто сидит
// посередине, может показать чужой вопрос или скрыть настоящий.
func CheckPollURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("protocol: адрес сайта должен быть https:// или http://")
	}
	return nil
}

// PinOf — отпечаток открытого ключа сертификата: base64url(SHA-256(SPKI DER)) без «=». Берётся
// от ключа, а не от сертификата: сайт может перевыпускать сертификат на том же ключе (срок,
// новый IP), и привязанные устройства этого не заметят.
func PinOf(spki []byte) string {
	h := sha256.Sum256(spki)
	return b64.EncodeToString(h[:])
}

// CheckPin — отпечаток годится: пусто или 32 байта в base64url, и только при https.
func CheckPin(rawURL, pin string) error {
	if pin == "" {
		return nil
	}
	if raw, err := b64.DecodeString(pin); err != nil || len(raw) != sha256.Size {
		return errors.New("protocol: отпечаток сертификата испорчен")
	}
	if u, err := url.Parse(rawURL); err != nil || u.Scheme != "https" {
		return errors.New("protocol: отпечаток сертификата — только для https://")
	}
	return nil
}
