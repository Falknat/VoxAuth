package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"time"

	"vauth/client"
	"vauth/protocol"
)

// Простой режим (protocol.ModePoll, platforms/sdk/api.md «Простой режим»): сервера vAuth нет, сайт отвечает сам по
// одному адресу из строки привязки. Программа шлёт туда POST с JSON, подписанным ключом ответов
// (заголовок X-VAuth-Signature, ECDSA P-256 над SHA-256 тела, DER, base64), и опрашивает вопросы,
// пока окно на экране. Подлинность сайта — по сертификату TLS, а если в строке был отпечаток —
// только по нему (самоподписанный сертификат сервера по IP).

const (
	pollEvery   = 3 * time.Second
	pollMaxWait = 30 * time.Second
	// pollMaxRequests — больше вопросов от сайта разом не берём.
	pollMaxRequests = 20
	// pollGone — столько помнить снятый у себя вопрос: сайт, ещё не узнавший об ответе, не вернёт его.
	pollGone = 10 * time.Minute
)

const pollSigHeader = "X-VAuth-Signature"

// errPinMismatch — сертификат сайта не с тем ключом: сайт сменил ключ или кто-то посередине.
var errPinMismatch = errors.New("сертификат сайта не тот, что при привязке — привяжите проект заново")

// pollBody — тело запроса к сайту. Поля, которых у типа нет, не уходят.
type pollBody struct {
	Type     string          `json:"type"` // pair, poll, answer, unpair или действие (revoke, extend, …)
	ID       string          `json:"id,omitempty"`
	Token    string          `json:"token,omitempty"`
	PIN      string          `json:"pin,omitempty"`
	Key      string          `json:"key,omitempty"`
	Device   string          `json:"device,omitempty"`
	Platform string          `json:"platform,omitempty"`
	Request  string          `json:"request,omitempty"`
	Button   string          `json:"button,omitempty"`
	Link     string          `json:"link,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
	TS       int64           `json:"ts"`
}

func (b pollBody) String() string {
	j, _ := json.Marshal(b)
	return string(j)
}

// pollReply — ответ сайта. Comment == nil — комментарий не менялся. Поля, которых здесь нет,
// программа пропускает: новые версии сайта и SDK старой программе не мешают.
type pollReply struct {
	OK       bool               `json:"ok"`
	Error    string             `json:"error"`
	Left     int                `json:"left"`
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Comment  *string            `json:"comment"`
	Requests []protocol.Request `json:"requests"`
	Links    *protocol.Links    `json:"links"`   // nil — сайт списка привязок не ведёт
	Now      int64              `json:"now"`     // часы сайта: по ним считаются сроки строк
	Expires  int64              `json:"expires"` // ответ на extend — новый срок строки
}

func newPollClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			ForceAttemptHTTP2:   true,
			MaxIdleConnsPerHost: 2,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		},
		// перенаправление POST превращается в GET или уводит на http — не идём
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// newPinnedClient — клиент к сайту с самоподписанным сертификатом: цепочка, имя и срок не
// проверяются, ключ сертификата должен дать ровно этот отпечаток. Строже обычной проверки:
// подойдёт только ключ из строки привязки, никакой УЦ его не заменит.
func newPinnedClient(pin string) *http.Client {
	hc := newPollClient()
	hc.Transport.(*http.Transport).TLSClientConfig = &tls.Config{
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || protocol.PinOf(cs.PeerCertificates[0].RawSubjectPublicKeyInfo) != pin {
				return errPinMismatch
			}
			return nil
		},
	}
	return hc
}

// pollClient — клиент под отпечаток: пусто — общий, иначе свой на каждый отпечаток (соединения
// к разным сайтам не смешиваются).
func (c *Core) pollClient(pin string) *http.Client {
	if pin == "" {
		return c.pc
	}
	if hc, ok := c.pinned.Load(pin); ok {
		return hc.(*http.Client)
	}
	hc, _ := c.pinned.LoadOrStore(pin, newPinnedClient(pin))
	return hc.(*http.Client)
}

// pollPost — запрос к сайту. Отказ сайта ({"error": код}) — *client.Error, ответ при этом тоже
// разобран (left у bad_pin).
func (c *Core) pollPost(ctx context.Context, url, pin, body, sig string) (pollReply, error) {
	var rep pollReply
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return rep, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(pollSigHeader, sig)
	resp, err := c.pollClient(pin).Do(req)
	if err != nil {
		return rep, pollNetErr(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return rep, errors.New("сайт недоступен")
	}
	if json.Unmarshal(bytes.TrimSpace(raw), &rep) != nil {
		rep = pollReply{}
		if resp.StatusCode/100 != 2 {
			return rep, fmt.Errorf("сайт ответил HTTP %d", resp.StatusCode)
		}
		return rep, errors.New("сайт ответил не JSON")
	}
	if rep.Error != "" {
		return rep, &client.Error{Code: rep.Error}
	}
	if resp.StatusCode/100 != 2 {
		return rep, fmt.Errorf("сайт ответил HTTP %d", resp.StatusCode)
	}
	return rep, nil
}

// pollNetErr — причина, по которой до сайта не дошли, словами: без неё «сайт недоступен» не
// отличить закрытый порт от сертификата, которому программа не верит.
func pollNetErr(err error) error {
	var cve *tls.CertificateVerificationError
	var rhe tls.RecordHeaderError
	var ne net.Error
	var oe *net.OpError
	switch {
	case errors.Is(err, errPinMismatch):
		return errPinMismatch
	case errors.As(err, &cve):
		return errors.New("сайт недоступен: сертификат не подтверждён (самоподписанный, а в QR нет отпечатка — обновите сайт или программу)")
	case errors.As(err, &rhe):
		return errors.New("сайт недоступен: по этому адресу отвечают без https")
	case errors.As(err, &ne) && ne.Timeout():
		return errors.New("сайт недоступен: не отвечает (порт закрыт фаерволом или адрес не тот)")
	case errors.As(err, &oe) && oe.Op == "dial":
		return fmt.Errorf("сайт недоступен: %v", oe.Err)
	}
	return fmt.Errorf("сайт недоступен: %v", err)
}

// signDER — подпись тела ключом ответов: DER, стандартный base64 (так её проверяет openssl).
func signDER(priv []byte, msg string) (string, error) {
	sig, err := signSoft(priv, msg)
	if err != nil {
		return "", err
	}
	return rsToDER(sig)
}

// rsToDER — подпись r||s (base64url) в DER (base64).
func rsToDER(sig string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(sig, "="))
	if err != nil || len(raw) != 64 {
		return "", errors.New("подпись испорчена")
	}
	der, err := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(raw[:32]), new(big.Int).SetBytes(raw[32:])})
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// finishPollPair — привязка в простом режиме: ключ ответов уже заведён (d.devPub). Под d.mu.
func (c *Core) finishPollPair(ctx context.Context, d *draft, pin, device string) (*PairOutcome, error) {
	body := pollBody{Type: "pair", Token: d.p.Token, PIN: pin, Key: d.devPub, Device: device,
		Platform: c.opt.Platform, TS: time.Now().Unix()}.String()
	sig, err := signDER(d.devPriv, body)
	if err != nil {
		return nil, err
	}
	rep, err := c.pollPost(ctx, d.p.URLs[0], d.p.Pin, body, sig)
	switch code := client.Code(err); {
	case code == protocol.ErrBadPIN:
		return &PairOutcome{Error: code, Left: rep.Left}, nil
	case code != "":
		c.forgetDraft(d)
		return &PairOutcome{Error: code}, nil
	case err != nil:
		return nil, err
	}
	if rep.ID == "" {
		return nil, errors.New("сайт не прислал id привязки")
	}
	name, comment := rep.Name, d.p.Comment
	if name == "" {
		name = d.p.Name
	}
	if rep.Comment != nil {
		comment = *rep.Comment
	}
	p := Pairing{
		ID: "p" + randHex(6), Remote: rep.ID, Mode: protocol.ModePoll, Name: name, Comment: comment, URLs: d.p.URLs, Pin: d.p.Pin,
		AuthKey: d.devPriv, Alias: d.alias, DeviceKey: d.devPriv, DevicePub: d.devPub,
		GatePub: d.gatePub, Biometric: d.p.Biometric, Created: time.Now().Unix(),
	}
	if err := c.st.pairings.Put(p.ID, p); err != nil {
		return nil, err
	}
	c.mu.Lock()
	delete(c.drafts, d.id)
	c.mu.Unlock()
	c.startLink(p, nil)
	c.changed()
	return &PairOutcome{Pairing: p.ID, Name: name}, nil
}

// pollAnswerBody — тело ответа: его же подписывает ключ ответов (и ключ-замок биометрии).
func pollAnswerBody(remote, request, button string, ts int64) string {
	return pollBody{Type: "answer", ID: remote, Request: request, Button: button, TS: ts}.String()
}

// pollActionBody — тело действия: тип действия идёт полем type (revoke, extend, …).
func pollActionBody(remote, typ, link string, data []byte, ts int64) string {
	return pollBody{Type: typ, ID: remote, Link: link, Data: data, TS: ts}.String()
}

// pollSend — подписанный запрос сайту (ответ, действие); body и sig (DER) — готовые.
func (l *link) pollSend(ctx context.Context, body, sig string) (pollReply, error) {
	l.mu.Lock()
	url, pin := l.p.URLs[0], l.p.Pin
	l.mu.Unlock()
	rep, err := l.c.pollPost(ctx, url, pin, body, sig)
	if client.Code(err) == "" && err != nil {
		return rep, errOffline
	}
	l.wake()
	return rep, err
}

// SetActive — окно на экране или нет (Android). Сайты простого режима опрашиваются только на
// экране; вернулось — сразу.
func (c *Core) SetActive(on bool) {
	if c.active.Swap(on) == on || !on {
		return
	}
	c.mu.Lock()
	links := c.linkList()
	c.mu.Unlock()
	for _, l := range links {
		if l.p.Mode == protocol.ModePoll {
			l.wake()
		}
	}
}

// wake — опросить сразу.
func (l *link) wake() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// runPoll — опрос сайта: раз в pollEvery, пока окно на экране; ошибка — пауза растёт до pollMaxWait.
func (l *link) runPoll() {
	wait := pollEvery
	for l.ctx.Err() == nil {
		if !l.c.active.Load() {
			select {
			case <-l.ctx.Done():
				return
			case <-l.kick:
			}
			continue
		}
		err := l.pollOnce()
		if l.ctx.Err() != nil {
			return
		}
		if client.Code(err) == protocol.ErrUnpaired {
			l.c.dropPairing(l.p.ID)
			return
		}
		if err != nil {
			l.setState(StateOffline, errText(err))
			wait = min(wait*2, pollMaxWait)
		} else {
			wait = pollEvery
		}
		select {
		case <-l.ctx.Done():
			return
		case <-l.kick:
		case <-time.After(wait):
		}
	}
}

func (l *link) pollOnce() error {
	l.mu.Lock()
	p := l.p
	l.mu.Unlock()
	body := pollBody{Type: "poll", ID: p.Remote, TS: time.Now().Unix()}.String()
	sig, err := signDER(p.DeviceKey, body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(l.ctx, 10*time.Second)
	defer cancel()
	rep, err := l.c.pollPost(ctx, p.URLs[0], p.Pin, body, sig)
	if err != nil {
		return err
	}
	l.setState(StateOnline, "")
	l.pollInfo(rep)
	l.pollSync(rep.Requests)
	l.setLinks(rep.Links, rep.Now)
	return nil
}

// pollInfo — имя проекта и комментарий привязки, если сайт их прислал и они другие.
func (l *link) pollInfo(rep pollReply) {
	l.mu.Lock()
	same := (rep.Name == "" || rep.Name == l.p.Name) && (rep.Comment == nil || *rep.Comment == l.p.Comment)
	if !same {
		if rep.Name != "" {
			l.p.Name = rep.Name
		}
		if rep.Comment != nil {
			l.p.Comment = *rep.Comment
		}
	}
	p := l.p
	l.mu.Unlock()
	if !same {
		l.c.st.pairings.Put(p.ID, p)
		l.c.changed()
	}
}

// pollSync — вопросы сайта заменяют свои: новые — уведомление, пропавшие — сняты.
func (l *link) pollSync(list []protocol.Request) {
	now := time.Now()
	if len(list) > pollMaxRequests {
		list = list[:pollMaxRequests]
	}
	l.mu.Lock()
	for id, t := range l.gone {
		if now.Sub(t) > pollGone {
			delete(l.gone, id)
		}
	}
	var fresh []protocol.Request
	seen := map[string]bool{}
	for _, r := range list {
		if r.ID == "" || seen[r.ID] || !l.gone[r.ID].IsZero() || r.Expires > 0 && r.Expires < now.Unix() {
			continue
		}
		seen[r.ID] = true
		if len(r.Buttons) == 0 {
			r.Buttons = []protocol.Button{
				{ID: "allow", Label: T("Разрешить"), Style: protocol.StylePrimary},
				{ID: "deny", Label: T("Запретить"), Style: protocol.StyleDanger},
			}
		}
		if r.Created == 0 {
			r.Created = now.Unix()
			if old, ok := l.reqs[r.ID]; ok {
				r.Created = old.Created
			}
		}
		if _, had := l.reqs[r.ID]; !had {
			fresh = append(fresh, r)
		}
		l.reqs[r.ID] = r
	}
	var lost []string
	for id := range l.reqs {
		if !seen[id] {
			lost = append(lost, id)
		}
	}
	p := l.p
	l.mu.Unlock()
	for _, id := range lost {
		l.remove(id)
	}
	for _, r := range fresh {
		l.c.newRequest(p, r)
	}
	if len(fresh) > 0 || len(lost) > 0 {
		l.c.changed()
	}
}

// pollUnpair — сказать сайту, что устройство отвязывается; нет связи — не ждать.
func (l *link) pollUnpair(ctx context.Context) {
	l.mu.Lock()
	p := l.p
	l.mu.Unlock()
	body := pollBody{Type: "unpair", ID: p.Remote, TS: time.Now().Unix()}.String()
	sig, err := signDER(p.DeviceKey, body)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	l.c.pollPost(ctx, p.URLs[0], p.Pin, body, sig)
}
