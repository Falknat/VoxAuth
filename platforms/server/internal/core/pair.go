package core

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"
	"unicode/utf8"

	"vauth/internal/store"
	"vauth/protocol"
	"vauth/qr"
)

const (
	pinAttempts = 5
	ticketKeep  = 10 * time.Minute // сколько после срока помнить итог выдачи — для GET /api/pair/{id}
)

// Статусы выдачи строки привязки.
const (
	PairWaiting = "waiting"
	PairPaired  = "paired"
	PairExpired = "expired"
)

// ticket — выданная строка привязки. Токен в памяти только как хеш: сравнение по хешу из карты
// не даёт подбирать токен по времени ответа.
type ticket struct {
	id        string
	project   string
	subject   string
	comment   string
	tokenHash string
	pin       string
	biometric bool
	expires   time.Time
	attempts  int
	status    string
	device    string
}

// PairOptions — параметры новой строки привязки.
type PairOptions struct {
	Subject   string `json:"subject"`
	Comment   string `json:"comment"`
	PIN       bool   `json:"pin"`
	Biometric bool   `json:"biometric"`
	TTL       int    `json:"ttl"` // секунды; 0 — 600, больше 3600 — 3600
}

// PairResult — выданная строка привязки.
type PairResult struct {
	ID      string `json:"id"`
	String  string `json:"string"`
	QRPNG   string `json:"qr_png"` // base64
	QRSVG   string `json:"qr_svg"`
	PIN     string `json:"pin,omitempty"`
	Expires int64  `json:"expires"`
}

// ErrNoURLs — в public нет IP: устройству некуда подключаться.
var ErrNoURLs = errors.New("в public не указан IP (нужно IP:порт) — устройству некуда подключаться")

// ErrNoProject — проекта нет (удалён, пока шёл запрос).
var ErrNoProject = errors.New("проекта нет")

// Pair выдаёт строку привязки субъекта проекта.
func (c *Core) Pair(projectID string, o PairOptions) (*PairResult, error) {
	if o.Subject == "" || len(o.Subject) > 256 {
		return nil, errors.New("subject пуст или длиннее 256")
	}
	if len(o.Comment) > 200 {
		return nil, errors.New("comment длиннее 200")
	}
	ttl := time.Duration(o.TTL) * time.Second
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	ttl = min(ttl, time.Hour)

	tok := make([]byte, 16)
	rand.Read(tok)
	token := base64.RawURLEncoding.EncodeToString(tok)
	t := &ticket{
		id: randID("p_"), project: projectID, subject: o.Subject, comment: o.Comment, tokenHash: hashToken(token),
		biometric: o.Biometric, expires: time.Now().Add(ttl), status: PairWaiting,
	}
	if o.PIN {
		n, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
		t.pin = fmt.Sprintf("%06d", n.Int64())
	}

	c.mu.Lock()
	p := c.projects[projectID]
	if p == nil {
		c.mu.Unlock()
		return nil, ErrNoProject
	}
	urls := c.urls(p)
	if len(urls) == 0 {
		c.mu.Unlock()
		return nil, ErrNoURLs
	}
	s := protocol.Pairing{
		Name: p.Name, Comment: o.Comment, URLs: urls,
		Key: p.pub, Token: token, PIN: o.PIN, Biometric: o.Biometric,
	}.String()
	c.tickets[t.id] = t
	c.byToken[t.tokenHash] = t
	c.mu.Unlock()

	code, err := qr.Encode([]byte(s), qr.M)
	if err != nil {
		return nil, err
	}
	return &PairResult{
		ID: t.id, String: s, QRPNG: base64.StdEncoding.EncodeToString(code.PNG(8)), QRSVG: code.SVG(),
		PIN: t.pin, Expires: t.expires.Unix(),
	}, nil
}

// PairStatus — состояние выдачи. Нет такой (не было или забыта через 10 минут после срока) — nil.
type PairStatus struct {
	Status string  `json:"status"`
	Device *Device `json:"device,omitempty"`
}

func (c *Core) PairStatus(projectID, id string) *PairStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tickets[id]
	if !ok || t.project != projectID {
		return nil
	}
	ps := &PairStatus{Status: t.status}
	if p := c.pairings[t.device]; p != nil {
		d := c.device(p)
		ps.Device = &d
	}
	return ps
}

// expireTickets — истёкшие выдачи сгорают, старые забываются. Под c.mu.
func (c *Core) expireTickets(now time.Time) {
	for id, t := range c.tickets {
		if t.status == PairWaiting && now.After(t.expires) {
			c.burn(t)
		}
		if now.After(t.expires.Add(ticketKeep)) {
			delete(c.tickets, id)
		}
	}
}

func (c *Core) burn(t *ticket) {
	t.status = PairExpired
	delete(c.byToken, t.tokenHash)
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// pairDevice — привязка с устройства в канале сессии s.
func (c *Core) pairDevice(s *session, r protocol.PairRequest) protocol.PairResponse {
	fail := func(code string) protocol.PairResponse { return protocol.PairResponse{Error: code} }
	if r.DeviceName == "" || len(r.DeviceName) > 64 || len(r.Platform) > 16 || len(r.PIN) > 16 {
		return fail(protocol.ErrBadInput)
	}
	pub, err := protocol.DecodePublic(r.DevicePub)
	if err != nil {
		return fail(protocol.ErrBadInput)
	}
	if _, err := protocol.DecodePublic(r.AuthPub); err != nil {
		return fail(protocol.ErrBadInput)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.byToken[hashToken(r.Token)]
	if t == nil || t.project != s.project.ID || t.status != PairWaiting || time.Now().After(t.expires) {
		return fail(protocol.ErrBadToken)
	}
	if t.pin != "" && subtle.ConstantTimeCompare([]byte(t.pin), []byte(r.PIN)) != 1 {
		t.attempts++
		if t.attempts >= pinAttempts {
			c.burn(t)
			return fail(protocol.ErrBadToken)
		}
		return protocol.PairResponse{Error: protocol.ErrBadPIN, Left: pinAttempts - t.attempts}
	}
	if protocol.Verify(pub, protocol.PairMessage(s.ch.Binding(), r.Token, r.DevicePub, r.AuthPub), r.Sig) != nil {
		return fail(protocol.ErrBadSig)
	}

	p := &store.Pairing{
		ID: randID("d_"), Project: t.project, Subject: t.subject, Comment: t.comment, Name: r.DeviceName, Platform: r.Platform,
		PubKey: r.DevicePub, AuthKey: r.AuthPub, Biometric: t.biometric, Created: time.Now().Unix(),
	}
	if err := c.st.PutPairing(p); err != nil {
		return fail("internal")
	}
	c.pairings[p.ID] = p
	t.status = PairPaired
	t.device = p.ID
	delete(c.byToken, t.tokenHash)
	s.pairing = p.ID
	s.name, s.platform = r.DeviceName, r.Platform
	c.hook(s.project, map[string]any{"event": "paired", "pair_id": t.id, "device": c.device(p)})
	return protocol.PairResponse{PairingID: p.ID, Name: s.project.Name}
}

// authDevice — вход существующей привязки в канале сессии s.
func (c *Core) authDevice(s *session, r protocol.AuthRequest) protocol.Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pairings[r.PairingID]
	if p == nil || p.Project != s.project.ID {
		return protocol.Result{Error: protocol.ErrUnpaired}
	}
	pub, err := protocol.DecodePublic(p.AuthKey)
	if err != nil || protocol.Verify(pub, protocol.AuthMessage(s.ch.Binding(), p.ID), r.Sig) != nil {
		return protocol.Result{Error: protocol.ErrBadSig}
	}
	s.pairing = p.ID
	s.name, s.platform = clip(r.DeviceName, 64), clip(r.Platform, 16)
	return protocol.Result{OK: true}
}

// clip — строка от устройства не длиннее n байт (по границе символа).
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// unpairDevice — устройство отвязывается само.
func (c *Core) unpairDevice(s *session) protocol.Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pairings[s.pairing]
	if p == nil {
		return protocol.Result{Error: protocol.ErrUnpaired}
	}
	if err := c.st.DeletePairing(p.ID); err != nil {
		return protocol.Result{Error: "internal"}
	}
	delete(c.pairings, p.ID)
	for sid, o := range c.sessions {
		if o.pairing == p.ID {
			o.dropStream()
			if o != s {
				delete(c.sessions, sid)
			}
		}
	}
	s.pairing = ""
	c.hook(s.project, map[string]any{"event": "unpaired", "by": "device", "device": c.device(p)})
	return protocol.Result{OK: true}
}

func sortDevices(d []Device) {
	sort.Slice(d, func(i, j int) bool { return d[i].Paired < d[j].Paired })
}
