// Package native — сторона нативной программы в Android-приложении на
// прокладке vwebview: канал до прокладки (Control.kt), VPN, установленные
// приложения.
//
// Прокладка сама запускает программу (app.json → "native", файл
// lib/<abi>/lib….so из apk.Config.Libs) и передаёт ей в окружении имя канала
// (VWV_CONTROL) и папки (VWV_DATA, VWV_CACHE). Вне Android Dial отвечает
// ErrUnsupported — один и тот же код программы собирается и для компьютера.
//
//	c, err := native.Dial()
//	tun, err := c.StartVPN(ctx, native.VPN{Address: []string{"198.18.0.1/30"},
//	    Route: []string{"0.0.0.0/0"}, Allow: []string{"org.telegram.messenger"}})
//	// tun — дескриптор TUN: читать и писать IP-пакеты
//	<-c.Done() // прокладки не стало — пора выходить
package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"sync"
	"time"
)

// ErrUnsupported — прокладки нет: не Android или программа запущена не ею.
var ErrUnsupported = errors.New("vwebview/native: нет прокладки Android")

// ErrClosed — канал до прокладки закрыт.
var ErrClosed = errors.New("vwebview/native: канал закрыт")

// Error — отказ прокладки. Коды: consent (VPN не разрешён — нужен
// vwebview.vpn.prepare() в странице), background (служба не запускается из
// фона), no_service (в app.json нет возможности vpn), no_apps (ни одного
// приложения из allow нет), no_address, bad_cidr:…, unsupported, denied,
// failed.
type Error struct{ Code string }

func (e *Error) Error() string { return "vwebview/native: " + e.Code }

// DataDir — папка данных приложения (filesDir), CacheDir — кэша.
func DataDir() string  { return os.Getenv("VWV_DATA") }
func CacheDir() string { return os.Getenv("VWV_CACHE") }

// Package — имя пакета приложения.
func Package() string { return os.Getenv("VWV_PACKAGE") }

// TokenCookie — cookie, которую окно прокладки ставит на адресе vwv.site.
const TokenCookie = "vwv_token"

// Token — токен этого запуска: окно шлёт его cookie TokenCookie. Сервер программы на 127.0.0.1
// открыт всем приложениям телефона — пускать стоит только запросы с этим токеном.
func Token() string { return os.Getenv("VWV_TOKEN") }

// VPN — описание туннеля. Allow — только эти пакеты через VPN; пусто — все,
// кроме Disallow. Self — само приложение тоже в VPN: нужно, если программа сама
// отвечает приложениям из туннеля своими сокетами (локальный проброс TCP) —
// ответы её uid система ведёт в туннель, только если uid в VPN. Тогда все свои
// исходящие сокеты — через Protect, иначе они уйдут в собственный туннель.
type VPN struct {
	Session  string   `json:"session,omitempty"`
	MTU      int      `json:"mtu,omitempty"`
	Address  []string `json:"address"`
	Route    []string `json:"route"`
	DNS      []string `json:"dns,omitempty"`
	Allow    []string `json:"allow,omitempty"`
	Disallow []string `json:"disallow,omitempty"`
	Self     bool     `json:"self,omitempty"`
}

// State — VPN поднят; Prepared — человек его уже разрешил.
type State struct {
	Active   bool `json:"active"`
	Prepared bool `json:"prepared"`
}

// App — установленное приложение с доступом в сеть. Launcher — есть значок на
// рабочем столе (приложение, а не служба).
type App struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	System   bool   `json:"system"`
	Launcher bool   `json:"launcher"`
}

// Event — событие прокладки: vpn.stopped (Reason: revoked — выключил человек
// или другой VPN, stopped — по StopVPN); mic.stopped (stopped, closed, failed);
// mic.played — очередь MicPlay проиграна.
type Event struct {
	Name   string `json:"event"`
	Reason string `json:"reason"`
}

// Conn — канал до прокладки. Безопасен из нескольких горутин.
type Conn struct {
	w io.WriteCloser
	// wfd — запись с дескриптором (SCM_RIGHTS); nil — передавать дескрипторы нечем
	wfd func(b []byte, fd int) error

	wmu sync.Mutex // одна запись — одно сообщение
	// pmu — protect по одному: прокладка берёт дескриптор последнего чтения, и два
	// запроса подряд перепутали бы свои сокеты
	pmu sync.Mutex

	mu      sync.Mutex
	seq     int64
	pending map[int64]chan reply
	events  []func(Event)

	done     chan struct{}
	doneOnce sync.Once
}

type reply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	FD    bool   `json:"fd"`
	raw   []byte
	file  *os.File
}

func newConn(w io.WriteCloser) *Conn {
	return &Conn{w: w, pending: map[int64]chan reply{}, done: make(chan struct{})}
}

// Done закрывается, когда канала не стало: прокладка (процесс приложения)
// завершилась или Close.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close закрывает канал.
func (c *Conn) Close() error {
	err := c.w.Close()
	c.shutdown()
	return err
}

// OnEvent — подписка на события прокладки. Колбэк зовётся из горутины чтения:
// долгую работу уводить в свою.
func (c *Conn) OnEvent(fn func(Event)) {
	c.mu.Lock()
	c.events = append(c.events, fn)
	c.mu.Unlock()
}

// StartVPN поднимает или перенастраивает туннель и возвращает дескриптор TUN.
// Прежний дескриптор после перенастройки закрыть: прокладка свою копию уже
// закрыла.
func (c *Conn) StartVPN(ctx context.Context, cfg VPN) (*os.File, error) {
	f, err := c.call(ctx, "vpn.start", cfg, nil)
	if err == nil && f == nil {
		err = &Error{Code: "no_fd"}
	}
	return f, err
}

// Mic — запись звука в фоне (возможность listen в app.json). Rate — частота
// (по умолчанию 16000); Source — "voice" (для распознавания, по умолчанию) или
// "mic"; Title и Text — строка службы в шторке.
type Mic struct {
	Rate   int    `json:"rate,omitempty"`
	Source string `json:"source,omitempty"`
	Title  string `json:"title,omitempty"`
	Text   string `json:"text,omitempty"`
}

// StartMic включает службу микрофона и возвращает канал звука: PCM 16 бит, моно,
// little-endian, кусками по 100 мс. Закрыть файл — служба остановится сама.
// Android 14+ запускает службу микрофона только пока приложение на экране:
// иначе код background. Без разрешения на микрофон — denied (его спрашивает
// страница: vwebview.permissions.request('microphone')).
func (c *Conn) StartMic(ctx context.Context, cfg Mic) (*os.File, error) {
	f, err := c.call(ctx, "mic.start", cfg, nil)
	if err == nil && f == nil {
		err = &Error{Code: "no_fd"}
	}
	return f, err
}

// StopMic останавливает службу микрофона.
func (c *Conn) StopMic(ctx context.Context) error {
	_, err := c.call(ctx, "mic.stop", nil, nil)
	return err
}

// MicNotify меняет строку службы микрофона в шторке.
func (c *Conn) MicNotify(ctx context.Context, title, text string) error {
	_, err := c.call(ctx, "mic.notify", map[string]any{"title": title, "text": text}, nil)
	return err
}

// MicBeep — короткий сигнал телефона: "wake" (услышано имя), "send" (команда
// отправлена), "cancel" (отменено), "error". Громкость — как у уведомлений.
func (c *Conn) MicBeep(ctx context.Context, kind string) error {
	_, err := c.call(ctx, "mic.beep", map[string]any{"kind": kind}, nil)
	return err
}

// MicPlay ставит файл (wav, mp3, ogg) в очередь на проигрывание — например ответ
// голосом. После проигрывания прокладка удаляет файл; очередь опустела — событие
// mic.played. Файл должен лежать в папке приложения (CacheDir).
func (c *Conn) MicPlay(ctx context.Context, path string) error {
	_, err := c.call(ctx, "mic.play", map[string]any{"path": path}, nil)
	return err
}

// MicHush обрывает проигрывание и очищает очередь.
func (c *Conn) MicHush(ctx context.Context) error {
	_, err := c.call(ctx, "mic.hush", nil, nil)
	return err
}

// MicActive — служба микрофона пишет звук.
func (c *Conn) MicActive(ctx context.Context) (bool, error) {
	var out struct {
		Active bool `json:"active"`
	}
	_, err := c.call(ctx, "mic.state", nil, &out)
	return out.Active, err
}

// StopVPN выключает туннель. Свой дескриптор закрыть самим.
func (c *Conn) StopVPN(ctx context.Context) error {
	_, err := c.call(ctx, "vpn.stop", nil, nil)
	return err
}

// State — состояние VPN.
func (c *Conn) State(ctx context.Context) (State, error) {
	var s State
	_, err := c.call(ctx, "vpn.state", nil, &s)
	return s, err
}

// Apps — установленные приложения с доступом в сеть, по имени.
func (c *Conn) Apps(ctx context.Context) ([]App, error) {
	var out struct {
		Apps []App `json:"apps"`
	}
	_, err := c.call(ctx, "apps", nil, &out)
	return out.Apps, err
}

// Icon — иконка приложения PNG стороной size пикселей; нет приложения — nil.
func (c *Conn) Icon(ctx context.Context, app string, size int) ([]byte, error) {
	var out struct {
		PNG string `json:"png"`
	}
	if _, err := c.call(ctx, "icon", map[string]any{"app": app, "size": size}, &out); err != nil {
		return nil, err
	}
	if out.PNG == "" {
		return nil, nil
	}
	return base64.StdEncoding.DecodeString(out.PNG)
}

// protectTO — пометка сокета идёт внутри Dial: ждать прокладку дольше незачем.
const protectTO = 3 * time.Second

// Protect — сокет программы мимо VPN (VpnService.protect). Нужен, когда само
// приложение в туннеле (VPN.Self): соединения до своего сервера, «напрямую», DNS.
// VPN не поднят — прокладка отвечает «готово»: защищать не от чего. Удобно звать
// из net.Dialer.Control (через syscall.RawConn.Control).
func (c *Conn) Protect(fd int) error {
	if c.wfd == nil {
		return ErrUnsupported
	}
	c.pmu.Lock()
	defer c.pmu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), protectTO)
	defer cancel()
	_, err := c.send(ctx, "protect", nil, nil, fd)
	return err
}

// Owner — чьё соединение (proto "tcp" или "udp"): uid и пакеты этого uid.
// Android 10+, и только пока VPN приложения включён; не нашлось — uid < 0.
func (c *Conn) Owner(ctx context.Context, proto string, local, remote netip.AddrPort) (int, []string, error) {
	var out struct {
		UID      int      `json:"uid"`
		Packages []string `json:"packages"`
	}
	args := map[string]any{"proto": proto, "local": local.String(), "remote": remote.String()}
	_, err := c.call(ctx, "owner", args, &out)
	return out.UID, out.Packages, err
}

// call — запрос и ожидание ответа. Поля args (структура или map) — рядом с id и op.
func (c *Conn) call(ctx context.Context, op string, args, out any) (*os.File, error) {
	return c.send(ctx, op, args, out, -1)
}

// send — call с дескриптором при запросе (fd >= 0): он уходит с первым байтом строки.
func (c *Conn) send(ctx context.Context, op string, args, out any, fd int) (*os.File, error) {
	msg := map[string]any{}
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &msg); err != nil {
			return nil, err
		}
	}
	ch := make(chan reply, 1)
	c.mu.Lock()
	c.seq++
	id := c.seq
	c.pending[id] = ch
	c.mu.Unlock()
	msg["id"], msg["op"] = id, op

	line, err := json.Marshal(msg)
	if err != nil {
		c.forget(id)
		return nil, err
	}
	c.wmu.Lock()
	if fd >= 0 {
		err = c.wfd(append(line, '\n'), fd)
	} else {
		_, err = c.w.Write(append(line, '\n'))
	}
	c.wmu.Unlock()
	if err != nil {
		c.forget(id)
		return nil, err
	}

	select {
	case r := <-ch:
		if !r.OK {
			if r.file != nil {
				r.file.Close()
			}
			code := r.Error
			if code == "" {
				code = "failed"
			}
			return nil, &Error{Code: code}
		}
		if out != nil {
			if err := json.Unmarshal(r.raw, out); err != nil {
				if r.file != nil {
					r.file.Close()
				}
				return nil, err
			}
		}
		return r.file, nil
	case <-ctx.Done():
		c.forget(id)
		return nil, ctx.Err()
	case <-c.done:
		return nil, ErrClosed
	}
}

func (c *Conn) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// handle — одно сообщение прокладки. Дескриптор ответа берётся из очереди
// принятых: он приходит с первым байтом своего сообщения, то есть раньше конца
// строки. Ответ, которого уже не ждут (истёк ctx), — дескриптор закрывается.
func (c *Conn) handle(s *splitter, line []byte) {
	var head struct {
		ID    int64  `json:"id"`
		Event string `json:"event"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}
	if head.Event != "" {
		var ev Event
		if json.Unmarshal(line, &ev) != nil {
			return
		}
		c.mu.Lock()
		subs := append([]func(Event){}, c.events...)
		c.mu.Unlock()
		for _, fn := range subs {
			fn(ev)
		}
		return
	}
	var r reply
	if json.Unmarshal(line, &r) != nil {
		return
	}
	r.raw = line
	fd, hasFD := -1, false
	if r.FD {
		fd, hasFD = s.takeFD()
	}
	c.mu.Lock()
	ch, ok := c.pending[head.ID]
	delete(c.pending, head.ID)
	c.mu.Unlock()
	if !ok {
		if hasFD {
			closeFD(fd)
		}
		return
	}
	if hasFD {
		r.file = fdFile(fd)
	}
	ch <- r
}

// fdFile — принятый дескриптор как файл. Неблокирующий: тогда Go читает его через свой поллер,
// и Close прерывает Read из другой горутины (у TUN иначе чтение висело бы до пакета).
var fdFile = func(fd int) *os.File {
	setNonblock(fd)
	return os.NewFile(uintptr(fd), "vwv-fd")
}

func (c *Conn) shutdown() {
	c.doneOnce.Do(func() { close(c.done) })
}

// splitter режет поток на строки и копит пришедшие с ним дескрипторы.
type splitter struct {
	buf []byte
	fds []int
}

// maxLine — дальше это не сообщение прокладки, а сломанный поток.
const maxLine = 16 << 20

// feed — принятый кусок и дескрипторы при нём → готовые строки (без \n).
func (s *splitter) feed(data []byte, fds []int) (lines [][]byte, err error) {
	s.fds = append(s.fds, fds...)
	s.buf = append(s.buf, data...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, append([]byte(nil), s.buf[:i]...))
		s.buf = s.buf[i+1:]
	}
	if len(s.buf) > maxLine {
		return lines, errors.New("vwebview/native: слишком длинное сообщение")
	}
	return lines, nil
}

func (s *splitter) takeFD() (int, bool) {
	if len(s.fds) == 0 {
		return 0, false
	}
	fd := s.fds[0]
	s.fds = s.fds[1:]
	return fd, true
}

// drop закрывает дескрипторы, которые так и не нашли своё сообщение.
func (s *splitter) drop() {
	for _, fd := range s.fds {
		closeFD(fd)
	}
	s.fds = nil
}
