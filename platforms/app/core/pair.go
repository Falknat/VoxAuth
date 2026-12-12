package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"vauth/client"
	"vauth/protocol"
)

// draftTTL — сколько помнить начатую привязку (человек ищет PIN, отвлёкся).
const draftTTL = 15 * time.Minute

// draft — привязка между «прочитали строку» и «сервер принял». Сессия с сервером открывается
// при первой попытке и переживает неверный PIN.
type draft struct {
	id      string
	p       protocol.Pairing
	created time.Time
	alias   string
	authKey []byte
	authPub string

	mu      sync.Mutex
	sess    *client.Session
	devPub  string
	devPriv []byte
	gatePub string
}

// SignRequest — что подписать странице (Android): текст, ключ и нужна ли биометрия.
type SignRequest struct {
	Message   string `json:"message"`
	Alias     string `json:"alias"`
	Biometric bool   `json:"biometric,omitempty"`
	Reason    string `json:"reason"`
	TS        int64  `json:"ts,omitempty"`
}

// PairStart — разобранная строка привязки: что показать человеку перед подтверждением.
type PairStart struct {
	Draft     string   `json:"draft"`
	Name      string   `json:"name"`
	Comment   string   `json:"comment,omitempty"`
	URLs      []string `json:"urls"`
	PIN       bool     `json:"pin"`
	Biometric bool     `json:"biometric"`
	Alias     string   `json:"alias"`
}

// StartPair разбирает строку привязки (из QR или введённую руками).
func (c *Core) StartPair(s string) (*PairStart, error) {
	p := demoPairing()
	if !isDemo(s) {
		var err error
		if p, err = protocol.ParsePairing(s); err != nil {
			return nil, userError(err)
		}
	}
	if p.Biometric && !c.opt.Keys.External() && c.opt.Keys.Biometry() == "" {
		return nil, ErrNoBiometry
	}
	authPub, authKey, err := newSoftKey()
	if err != nil {
		return nil, err
	}
	d := &draft{id: randHex(8), p: p, created: time.Now(), alias: "vauth." + randHex(8), authKey: authKey, authPub: authPub}
	c.mu.Lock()
	c.drafts[d.id] = d
	c.mu.Unlock()
	return &PairStart{Draft: d.id, Name: p.Name, Comment: p.Comment, URLs: p.URLs, PIN: p.PIN, Biometric: p.Biometric, Alias: d.alias}, nil
}

// userError — ошибка разбора строки без префикса пакета: её читает человек.
func userError(err error) error {
	return errors.New(strings.TrimPrefix(err.Error(), "protocol: "))
}

// PairInput — подтверждение привязки. DevicePub, Message и Sig — от страницы, когда ключи у неё.
type PairInput struct {
	Draft     string `json:"draft"`
	PIN       string `json:"pin"`
	DevicePub string `json:"device_pub"`
	Model     string `json:"model"` // модель устройства от страницы (Android)
	Message   string `json:"message"`
	Sig       string `json:"sig"`
}

// PairOutcome — итог шага: подписать (Sign), отказ сервера (Error, Left) или готовая привязка.
type PairOutcome struct {
	Sign    *SignRequest `json:"sign,omitempty"`
	Error   string       `json:"error,omitempty"`
	Left    int          `json:"left,omitempty"`
	Pairing string       `json:"pairing,omitempty"`
	Name    string       `json:"name,omitempty"`
}

// FinishPair — hello, подпись ключом ответов и привязка на сервере.
func (c *Core) FinishPair(ctx context.Context, in PairInput) (*PairOutcome, error) {
	c.mu.Lock()
	d := c.drafts[in.Draft]
	c.mu.Unlock()
	if d == nil {
		return nil, errors.New("привязка устарела — отсканируйте код заново")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	keys := c.opt.Keys

	// ключ ответов — программный (переносится на другое устройство); биометрия — ключ-замок в
	// железе, без его подписи (отпечаток, Face ID) программный ключ не подписывает
	if d.devPub == "" {
		if d.p.Biometric {
			if keys.External() {
				if _, err := protocol.DecodePublic(in.DevicePub); err != nil {
					return nil, errors.New("страница не дала ключ отпечатка")
				}
				d.gatePub = in.DevicePub
			} else {
				pub, _, err := keys.Create(d.alias, true)
				if err != nil {
					return nil, err
				}
				d.gatePub = pub
			}
		}
		pub, priv, err := newSoftKey()
		if err != nil {
			return nil, err
		}
		d.devPub, d.devPriv = pub, priv
	}

	if d.p.Mode == modeDemo {
		return c.finishDemoPair(d)
	}
	name := c.deviceName(in.Model)
	if d.p.Mode == protocol.ModePoll {
		return c.finishPollPair(ctx, d, strings.TrimSpace(in.PIN), name)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if d.sess == nil {
			project, err := protocol.DecodePublic(d.p.Key)
			if err != nil {
				return nil, err
			}
			s, _, err := client.Dial(ctx, c.hc, d.p.URLs, 0, project)
			if err != nil {
				return nil, fmt.Errorf("сервер проекта недоступен: %w", err)
			}
			d.sess = s
		}
		sig, err := signSoft(d.devPriv, protocol.PairMessage(d.sess.Binding(), d.p.Token, d.devPub, d.authPub))
		if err != nil {
			return nil, err
		}
		resp, err := d.sess.Pair(ctx, protocol.PairRequest{
			Token: d.p.Token, PIN: strings.TrimSpace(in.PIN), DevicePub: d.devPub, AuthPub: d.authPub,
			DeviceName: name, Platform: c.opt.Platform, Sig: sig,
		})
		if errors.Is(err, client.ErrSession) {
			d.sess = nil
			continue
		}
		switch code := client.Code(err); {
		case code == protocol.ErrBadPIN:
			return &PairOutcome{Error: code, Left: resp.Left}, nil
		case code != "":
			c.forgetDraft(d)
			return &PairOutcome{Error: code}, nil
		case err != nil:
			return nil, err
		}

		name := resp.Name
		if name == "" {
			name = d.p.Name
		}
		p := Pairing{
			ID: "p" + randHex(6), Remote: resp.PairingID, Name: name, Comment: d.p.Comment, URLs: d.p.URLs,
			Project: d.p.Key, AuthKey: d.authKey, Alias: d.alias, DeviceKey: d.devPriv, DevicePub: d.devPub,
			GatePub: d.gatePub, Biometric: d.p.Biometric, Created: time.Now().Unix(),
		}
		if err := c.st.pairings.Put(p.ID, p); err != nil {
			return nil, err
		}
		c.mu.Lock()
		delete(c.drafts, d.id)
		c.mu.Unlock()
		c.startLink(p, d.sess)
		c.changed()
		return &PairOutcome{Pairing: p.ID, Name: name}, nil
	}
	return nil, errors.New("сервер проекта сбрасывает сессию — попробуйте ещё раз")
}

// CancelPair — человек передумал.
func (c *Core) CancelPair(id string) {
	c.mu.Lock()
	d := c.drafts[id]
	c.mu.Unlock()
	if d != nil {
		d.mu.Lock()
		c.forgetDraft(d)
		d.mu.Unlock()
	}
}

// forgetDraft — черновик больше не нужен; ключ в железе, заведённый под него, — тоже. Под d.mu.
func (c *Core) forgetDraft(d *draft) {
	c.mu.Lock()
	delete(c.drafts, d.id)
	c.mu.Unlock()
	if d.devPub != "" && !c.opt.Keys.External() {
		c.opt.Keys.Delete(d.alias, d.p.Biometric)
	}
}

// Unpair — отвязать: сказать серверу (если есть связь) и забыть у себя.
func (c *Core) Unpair(ctx context.Context, id string) error {
	c.mu.Lock()
	l := c.links[id]
	c.mu.Unlock()
	if l == nil {
		return errNoPairing
	}
	l.unpair(ctx)
	l.stop()
	c.dropPairing(id)
	return nil
}

// Forget — убрать привязку только с устройства: проект не узнаёт и считает устройство привязанным
// (сервер недоступен навсегда, проект закрыт). Его вопросы сюда больше не придут.
func (c *Core) Forget(id string) error {
	c.mu.Lock()
	l := c.links[id]
	c.mu.Unlock()
	if l == nil {
		return errNoPairing
	}
	l.stop()
	c.dropPairing(id)
	return nil
}

var errNoPairing = errors.New("привязки нет")

// dropPairing — привязку забыть: запись, ключ, связь, уведомления. Связь только отменяется, без
// ожидания: сюда приходят и из её же горутины (сервер прислал unpaired).
func (c *Core) dropPairing(id string) {
	c.mu.Lock()
	l := c.links[id]
	delete(c.links, id)
	c.mu.Unlock()
	if l == nil {
		return
	}
	l.cancel()
	p, reqs := l.snapshot()
	for _, r := range reqs {
		if c.opt.Notify != nil {
			c.opt.Notify.Cancel(r.ID)
		}
	}
	c.st.pairings.Delete(id)
	c.opt.Keys.Delete(p.Alias, p.Biometric)
	c.changed()
}

// Rename — своё имя привязки (видно только здесь).
func (c *Core) Rename(id, label string) error {
	label = strings.TrimSpace(label)
	if len([]rune(label)) > 64 {
		return errors.New("имя длиннее 64 знаков")
	}
	return c.update(id, func(p *Pairing) { p.Label = label })
}

// SetIcon — своя иконка привязки: имя иконки из набора страницы, "" — обычная.
func (c *Core) SetIcon(id, icon string) error {
	if len(icon) > 64 || strings.ContainsFunc(icon, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) {
		return errors.New("неверное имя иконки")
	}
	return c.update(id, func(p *Pairing) { p.Icon = icon })
}

// update меняет привязку и сохраняет её.
func (c *Core) update(id string, fn func(p *Pairing)) error {
	c.mu.Lock()
	l := c.links[id]
	c.mu.Unlock()
	if l == nil {
		return errNoPairing
	}
	l.mu.Lock()
	fn(&l.p)
	p := l.p
	l.mu.Unlock()
	if err := c.st.pairings.Put(p.ID, p); err != nil {
		return err
	}
	c.changed()
	return nil
}

// signAs — подпись msg ключом ответов привязки p. Программный ключ с биометрией подписывает только
// после подтверждения ключом-замком в железе (отпечаток, Face ID). Старые привязки — ключ в железе.
// Ключи у страницы (Android): подпись или подтверждение присылает она, ask — что ей подписать.
func (c *Core) signAs(p Pairing, msg, reason, pageMsg, pageSig string, ts int64) (sig string, ask *SignRequest, err error) {
	keys := c.opt.Keys
	soft := len(p.DeviceKey) > 0
	if keys.External() && (!soft || p.Biometric) && (pageSig == "" || pageMsg != msg) {
		return "", &SignRequest{Message: msg, Alias: p.Alias, Biometric: p.Biometric, Reason: reason, TS: ts}, nil
	}
	if !soft {
		if keys.External() {
			return pageSig, nil, nil
		}
		sig, err = keys.Sign(p.Alias, nil, p.Biometric, msg, reason)
		return sig, nil, err
	}
	if p.Biometric {
		if keys.External() {
			gate, err := protocol.DecodePublic(p.GatePub)
			if err != nil || protocol.Verify(gate, msg, pageSig) != nil {
				return "", nil, errors.New("отпечаток не подтверждён")
			}
		} else if _, err := keys.Sign(p.Alias, nil, true, msg, reason); err != nil {
			return "", nil, err
		}
	}
	sig, err = signSoft(p.DeviceKey, msg)
	return sig, nil, err
}

// AnswerInput — нажатая кнопка; Message, Sig, TS — от страницы, когда ключи у неё.
type AnswerInput struct {
	Pairing string `json:"pairing"`
	Request string `json:"request"`
	Button  string `json:"button"`
	Message string `json:"message"`
	Sig     string `json:"sig"`
	TS      int64  `json:"ts"`
}

// AnswerOutcome — подписать (Sign), отказ сервера (Error) или готово.
type AnswerOutcome struct {
	Sign  *SignRequest `json:"sign,omitempty"`
	Error string       `json:"error,omitempty"`
	OK    bool         `json:"ok,omitempty"`
}

// Answer — ответ на вопрос.
func (c *Core) Answer(ctx context.Context, in AnswerInput) (*AnswerOutcome, error) {
	c.mu.Lock()
	l := c.links[in.Pairing]
	c.mu.Unlock()
	if l == nil {
		return nil, errNoPairing
	}
	p, r, ok := l.request(in.Request)
	if !ok {
		return &AnswerOutcome{Error: protocol.ErrNotFound}, nil
	}
	var btn *protocol.Button
	for i := range r.Buttons {
		if r.Buttons[i].ID == in.Button {
			btn = &r.Buttons[i]
		}
	}
	if btn == nil {
		return &AnswerOutcome{Error: protocol.ErrButton}, nil
	}
	ts := in.TS
	if ts == 0 || in.Sig == "" {
		ts = time.Now().Unix()
	}
	poll := p.Mode == protocol.ModePoll
	msg := protocol.AnswerMessage(p.Project, r.ID, btn.ID, ts)
	if poll {
		msg = pollAnswerBody(p.Remote, r.ID, btn.ID, ts)
	}
	sig, ask, err := c.signAs(p, msg, fmt.Sprintf("%s: «%s»", r.Title, btn.Label), in.Message, in.Sig, ts)
	if err != nil {
		return nil, err
	}
	if ask != nil {
		return &AnswerOutcome{Sign: ask}, nil
	}
	switch {
	case p.Mode == modeDemo:
		// тестовый проект: ответ подписан, как настоящий, но отправлять его некуда
	case poll:
		if sig, err = rsToDER(sig); err == nil {
			_, err = l.pollSend(ctx, msg, sig)
		}
	default:
		err = l.answer(ctx, protocol.AnswerRequest{RequestID: r.ID, Button: btn.ID, TS: ts, Sig: sig})
	}
	code := client.Code(err)
	if err != nil && code == "" {
		return nil, err
	}
	// решён этим ответом или уже не решается — вопрос с экрана уходит в любом случае
	if code != protocol.ErrBadSig && code != protocol.ErrBadInput && code != protocol.ErrNotAuth {
		l.remove(r.ID)
		l.forget(r.ID)
		c.changed()
	}
	if code != "" {
		return &AnswerOutcome{Error: code}, nil
	}
	return &AnswerOutcome{OK: true}, nil
}

// ActionInput — действие человека: со строкой списка привязок (revoke, extend) или своё, которое
// понимает проект. Data — JSON-объект для проекта, необязательно. Message, Sig, TS — от страницы,
// когда ключи у неё.
type ActionInput struct {
	Pairing string          `json:"pairing"`
	Type    string          `json:"type"`
	Link    string          `json:"link"`
	Data    json.RawMessage `json:"data,omitempty"`
	Message string          `json:"message"`
	Sig     string          `json:"sig"`
	TS      int64           `json:"ts"`
}

// ActionOutcome — как AnswerOutcome; Expires — новый срок строки по часам устройства, если проект
// сообщил его сразу (простой режим, extend).
type ActionOutcome struct {
	Sign    *SignRequest `json:"sign,omitempty"`
	Error   string       `json:"error,omitempty"`
	OK      bool         `json:"ok,omitempty"`
	Expires int64        `json:"expires,omitempty"`
}

// pollTypes — типы запросов простого режима: действие так называться не может, в теле запроса
// к сайту оно идёт полем type.
var pollTypes = []string{"pair", "poll", "answer", "unpair"}

// Action — действие человека: подпись ключом ответов, как у ответа на вопрос (с отпечатком, если
// проект его требует). Отзыв убирает строку сразу, продление в простом режиме сразу ставит срок
// из ответа сайта; в режиме сервера новый срок приходит со списком от проекта.
func (c *Core) Action(ctx context.Context, in ActionInput) (*ActionOutcome, error) {
	data, ok := actionData(in.Data)
	if !ok || !protocol.ValidAction(in.Type) || slices.Contains(pollTypes, in.Type) ||
		in.Link == "" && (in.Type == protocol.ActionRevoke || in.Type == protocol.ActionExtend) {
		return &ActionOutcome{Error: protocol.ErrBadInput}, nil
	}
	c.mu.Lock()
	l := c.links[in.Pairing]
	c.mu.Unlock()
	if l == nil {
		return nil, errNoPairing
	}
	p, it, ok := l.linkItem(in.Link)
	if in.Link != "" && !ok || p.Mode == modeDemo {
		return &ActionOutcome{Error: protocol.ErrNotFound}, nil
	}
	ts := in.TS
	if ts == 0 || in.Sig == "" {
		ts = time.Now().Unix()
	}
	poll := p.Mode == protocol.ModePoll
	msg := protocol.ActionMessage(p.Project, p.Remote, in.Type, it.ID, data, ts)
	if poll {
		msg = pollActionBody(p.Remote, in.Type, it.ID, data, ts)
	}
	sig, ask, err := c.signAs(p, msg, actionReason(p, in.Type, it), in.Message, in.Sig, ts)
	if err != nil {
		return nil, err
	}
	if ask != nil {
		return &ActionOutcome{Sign: ask}, nil
	}
	var rep pollReply
	if poll {
		if sig, err = rsToDER(sig); err == nil {
			rep, err = l.pollSend(ctx, msg, sig)
		}
	} else {
		err = l.action(ctx, protocol.ActionRequest{Type: in.Type, Link: it.ID, Data: data, TS: ts, Sig: sig})
	}
	code := client.Code(err)
	if err != nil && code == "" {
		return nil, err
	}
	if it.ID != "" && (code == protocol.ErrNotFound || code == "" && in.Type == protocol.ActionRevoke) {
		l.dropLink(it.ID)
	}
	if code != "" {
		return &ActionOutcome{Error: code}, nil
	}
	out := &ActionOutcome{OK: true}
	if poll {
		switch {
		case rep.Links != nil:
			l.setLinks(rep.Links, rep.Now)
		case it.ID != "" && rep.Expires > 0:
			l.setLinkExpires(it.ID, rep.Expires, rep.Now)
		}
		if rep.Expires > 0 {
			out.Expires = l.localTime(rep.Expires)
		}
	}
	return out, nil
}

// actionData — Data действия в том виде, в каком его подписывают: сжатый JSON-объект с тем же
// экранированием, что даёт encoding/json при отправке (иначе подпись разойдётся с телом).
func actionData(raw json.RawMessage) ([]byte, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	var compact, out bytes.Buffer
	if json.Compact(&compact, raw) != nil || !bytes.HasPrefix(compact.Bytes(), []byte("{")) {
		return nil, false
	}
	json.HTMLEscape(&out, compact.Bytes())
	return out.Bytes(), out.Len() <= protocol.MaxActionData
}

// actionReason — что показать в окне отпечатка.
func actionReason(p Pairing, typ string, it protocol.Link) string {
	verb := typ
	switch typ {
	case protocol.ActionRevoke:
		verb = T("отменить")
	case protocol.ActionExtend:
		verb = T("продлить")
	}
	if it.ID == "" {
		return fmt.Sprintf("%s: %s", p.Title(), verb)
	}
	return fmt.Sprintf("%s: %s «%s»", p.Title(), verb, it.Title)
}
