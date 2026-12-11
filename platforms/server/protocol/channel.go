package protocol

import (
	"crypto/cipher"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sync"
)

// Stream — направление в канале. Ключ и счётчик у каждого свои: ответы на запросы и события SSE
// приходят по разным соединениям и могут обгонять друг друга — общий счётчик ломал бы проверку
// повтора.
type Stream int

const (
	Requests  Stream = iota // устройство → проект: тела POST
	Responses               // проект → устройство: ответы на POST
	Events                  // проект → устройство: события SSE
)

var streamInfo = [3]string{"vauth1 requests", "vauth1 responses", "vauth1 events"}

// ErrReplay — кадр с уже виденным счётчиком: повтор или перестановка внутри потока.
var ErrReplay = errors.New("protocol: повтор сообщения")

// Channel — шифрованный канал сессии. Кадр: счётчик (8 байт big-endian) ‖ AES-256-GCM.
// Nonce GCM — 4 нулевых байта ‖ счётчик; доп. данные — id сессии и номер потока. Принимается
// только счётчик больше последнего: повтор и откат отбрасываются. Отправитель внутри потока
// обязан слать по порядку (устройство — не больше одного POST за раз).
type Channel struct {
	session string
	binding string
	project bool
	mu      sync.Mutex
	streams [3]struct {
		aead cipher.AEAD
		ctr  uint64 // отправитель: следующий; получатель: минимально допустимый
	}
}

// Session — id сессии.
func (c *Channel) Session() string { return c.session }

// Binding — SHA-256 транскрипта рукопожатия, base64url. Входит в подписи pair и auth: подпись
// привязана к этой сессии, перехваченная к другой не подходит.
func (c *Channel) Binding() string { return c.binding }

func (c *Channel) sends(s Stream) bool { return (s == Requests) != c.project }

// Seal шифрует сообщение в поток s. Поток должен быть «своим» для этой стороны.
func (c *Channel) Seal(s Stream, plain []byte) ([]byte, error) {
	if s < 0 || s > Events || !c.sends(s) {
		return nil, errors.New("protocol: чужой поток")
	}
	c.mu.Lock()
	st := &c.streams[s]
	n := st.ctr
	st.ctr++
	c.mu.Unlock()
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[4:], n)
	out := make([]byte, 8, 8+len(plain)+st.aead.Overhead())
	copy(out, nonce[4:])
	return st.aead.Seal(out, nonce, plain, c.aad(s)), nil
}

// Open расшифровывает кадр потока s. Испорчен, чужой или повтор — ошибка.
func (c *Channel) Open(s Stream, frame []byte) ([]byte, error) {
	if s < 0 || s > Events || c.sends(s) {
		return nil, errors.New("protocol: чужой поток")
	}
	if len(frame) < 8 {
		return nil, errors.New("protocol: кадр испорчен")
	}
	st := &c.streams[s]
	n := binary.BigEndian.Uint64(frame[:8])
	nonce := make([]byte, 12)
	copy(nonce[4:], frame[:8])
	plain, err := st.aead.Open(nil, nonce, frame[8:], c.aad(s))
	if err != nil {
		return nil, errors.New("protocol: кадр испорчен")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if n < st.ctr {
		return nil, ErrReplay
	}
	st.ctr = n + 1
	return plain, nil
}

// SealJSON — Seal от JSON значения.
func (c *Channel) SealJSON(s Stream, v any) ([]byte, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return c.Seal(s, j)
}

// OpenJSON — Open с разбором JSON в v.
func (c *Channel) OpenJSON(s Stream, frame []byte, v any) error {
	plain, err := c.Open(s, frame)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, v)
}

// SealEvent — кадр события для строки SSE «data:» (base64url).
func (c *Channel) SealEvent(v any) (string, error) {
	f, err := c.SealJSON(Events, v)
	if err != nil {
		return "", err
	}
	return b64.EncodeToString(f), nil
}

// OpenEvent разбирает строку «data:» события SSE в v.
func (c *Channel) OpenEvent(data string, v any) error {
	f, err := b64.DecodeString(data)
	if err != nil {
		return errors.New("protocol: событие испорчено")
	}
	return c.OpenJSON(Events, f, v)
}

func (c *Channel) aad(s Stream) []byte { return append([]byte(c.session), byte(s)) }
