package core

import (
	"errors"
	"strings"
	"time"

	"vauth/protocol"
)

// Тестовый проект — целиком внутри программы, без сети: привязка по строке DemoString (QR или
// ручной ввод), вопрос — по кнопке на странице (DemoAsk). Для проверки программы без своего сайта
// (App Review, первый запуск): карточка, сигнал, уведомление и подпись ответа — как у настоящего
// проекта, только ответ никуда не уходит.

// DemoString — строка привязки тестового проекта.
const DemoString = "vauth1:demo"

const (
	modeDemo = "demo"
	// demoTTL — сколько живёт тестовый вопрос.
	demoTTL = 2 * time.Minute
)

var errNotDemo = errors.New("это не тестовый проект")

func isDemo(s string) bool { return strings.Join(strings.Fields(s), "") == DemoString }

func demoPairing() protocol.Pairing {
	return protocol.Pairing{V: 1, Name: T("Тестовый проект"), Comment: T("Проверка vAuth без сайта"), URLs: []string{}, Mode: modeDemo}
}

// finishDemoPair — привязка тестового проекта: ключ ответов уже заведён (d.devPub). Remote свой у
// каждой привязки: тестовых проектов может быть несколько. Под d.mu.
func (c *Core) finishDemoPair(d *draft) (*PairOutcome, error) {
	p := Pairing{
		ID: "p" + randHex(6), Remote: "demo-" + randHex(6), Mode: modeDemo, Name: d.p.Name, Comment: d.p.Comment, URLs: []string{},
		AuthKey: d.devPriv, Alias: d.alias, DeviceKey: d.devPriv, DevicePub: d.devPub, Created: time.Now().Unix(),
	}
	if err := c.st.pairings.Put(p.ID, p); err != nil {
		return nil, err
	}
	c.mu.Lock()
	delete(c.drafts, d.id)
	c.mu.Unlock()
	c.startLink(p, nil)
	c.changed()
	return &PairOutcome{Pairing: p.ID, Name: p.Name}, nil
}

// runDemo — связи нет и не нужно: проект всегда на связи.
func (l *link) runDemo() {
	l.setState(StateOnline, "")
	<-l.ctx.Done()
}

// DemoAsk — вопрос от тестового проекта id, как от настоящего: программа на экране — карточка и
// сигнал, спрятана — уведомление.
func (c *Core) DemoAsk(id string) error {
	c.mu.Lock()
	l := c.links[id]
	c.mu.Unlock()
	if l == nil {
		return errNoPairing
	}
	now := time.Now()
	r := protocol.Request{
		ID:    "demo-" + randHex(6),
		Title: T("Вход в панель"),
		Text:  T("Тестовый вопрос: так выглядит запрос на вход. Ответ никуда не отправляется."),
		Fields: [][2]string{
			{"IP", "203.0.113.42"},
			{T("Страна"), T("Нидерланды")},
			{T("Браузер"), "Chrome, macOS"},
			{T("Пользователь"), "demo"},
		},
		Buttons: []protocol.Button{
			{ID: "allow", Label: T("Разрешить"), Style: protocol.StylePrimary},
			{ID: "deny", Label: T("Запретить"), Style: protocol.StyleDanger},
		},
		Created: now.Unix(),
		Expires: now.Add(demoTTL).Unix(),
	}
	l.mu.Lock()
	if l.p.Mode != modeDemo {
		l.mu.Unlock()
		return errNotDemo
	}
	l.reqs[r.ID] = r
	p := l.p
	l.mu.Unlock()
	c.newRequest(p, r)
	c.changed()
	return nil
}
