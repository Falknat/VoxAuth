// Package client — сторона устройства в протоколе vAuth: рукопожатие, вызовы в шифрованном
// канале и поток событий. Подписи делает вызывающий: ключи у программы живут в разных местах
// (Keystore, Secure Enclave, файл под защитой системы), а сюда приходит только готовая подпись.
package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"vauth/protocol"
)

// callTimeout — предел одного вызова в канале. События ограничены не им, а тишиной (eventsIdle).
const callTimeout = 20 * time.Second

// eventsIdle — сколько ждать хоть чего-то в потоке событий. Сервер шлёт ping раз в 25 с: две
// пропущенные отметки — соединение мёртвое, даже если TCP этого ещё не заметил.
const eventsIdle = 60 * time.Second

// ErrSession — сервер не знает сессию (перезапустился, сессия истекла): начать с hello заново.
var ErrSession = errors.New("client: сессия неизвестна серверу")

// Error — отказ сервера кодом протокола (protocol.Err*).
type Error struct{ Code string }

func (e *Error) Error() string { return "vauth: " + e.Code }

// Code — код отказа сервера; не отказ — пусто.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Session — открытый канал с одним адресом проекта. Вызовы идут по очереди: счётчики потока
// Requests должны приходить на сервер по порядку.
type Session struct {
	base string
	hc   *http.Client
	ch   *protocol.Channel
	mu   sync.Mutex
}

// Hello — рукопожатие с адресом base; подпись сервера проверяется ключом проекта из привязки.
func Hello(ctx context.Context, hc *http.Client, base string, project *ecdsa.PublicKey) (*Session, error) {
	base = strings.TrimRight(base, "/")
	dh, err := protocol.StartHello()
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(dh.Hello)
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+protocol.PathHello, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("client: hello — HTTP %d", resp.StatusCode)
	}
	var r protocol.HelloReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&r); err != nil {
		return nil, fmt.Errorf("client: hello — %w", err)
	}
	ch, err := dh.Finish(r, project)
	if err != nil {
		return nil, err
	}
	return &Session{base: base, hc: hc, ch: ch}, nil
}

// Dial — hello по адресам urls по очереди, начиная с from: первый ответивший. Возвращает и
// номер адреса — с него и начинать в следующий раз.
func Dial(ctx context.Context, hc *http.Client, urls []string, from int, project *ecdsa.PublicKey) (*Session, int, error) {
	if len(urls) == 0 {
		return nil, 0, errors.New("client: у проекта нет адресов")
	}
	var last error
	for i := range urls {
		n := (from + i) % len(urls)
		s, err := Hello(ctx, hc, urls[n], project)
		if err == nil {
			return s, n, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, 0, last
}

// Binding — привязка подписей к этой сессии (PairMessage, AuthMessage).
func (s *Session) Binding() string { return s.ch.Binding() }

// Base — адрес, с которым открыт канал.
func (s *Session) Base() string { return s.base }

// call — запрос в канале: in уходит кадром Requests, ответ кадром Responses — в out.
func (s *Session) call(ctx context.Context, path string, in, out any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	frame, err := s.ch.SealJSON(protocol.Requests, in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	u := s.base + path + "?" + protocol.QuerySession + "=" + url.QueryEscape(s.ch.Session())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(frame))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrSession
	default:
		return fmt.Errorf("client: %s — HTTP %d", path, resp.StatusCode)
	}
	return s.ch.OpenJSON(protocol.Responses, body, out)
}

func result(r protocol.Result, err error) error {
	if err != nil {
		return err
	}
	if !r.OK {
		code := r.Error
		if code == "" {
			code = protocol.ErrBadInput
		}
		return &Error{Code: code}
	}
	return nil
}

// Pair — новая привязка. Отказ — *Error; при bad_pin в ответе ещё и Left.
func (s *Session) Pair(ctx context.Context, r protocol.PairRequest) (protocol.PairResponse, error) {
	var out protocol.PairResponse
	if err := s.call(ctx, protocol.PathPair, r, &out); err != nil {
		return out, err
	}
	if out.Error != "" {
		return out, &Error{Code: out.Error}
	}
	return out, nil
}

// Auth — вход привязки r.PairingID; r.Sig — ключом входа над protocol.AuthMessage(s.Binding(), id).
func (s *Session) Auth(ctx context.Context, r protocol.AuthRequest) error {
	var out protocol.Result
	return result(out, s.call(ctx, protocol.PathAuth, r, &out))
}

// Answer — нажатая кнопка; sig — ключом ответов над protocol.AnswerMessage.
func (s *Session) Answer(ctx context.Context, r protocol.AnswerRequest) error {
	var out protocol.Result
	return result(out, s.call(ctx, protocol.PathAnswer, r, &out))
}

// Action — действие со строкой списка привязок или своё; sig — ключом ответов над
// protocol.ActionMessage.
func (s *Session) Action(ctx context.Context, r protocol.ActionRequest) error {
	var out protocol.Result
	err := s.call(ctx, protocol.PathAction, r, &out)
	return result(out, err)
}

// Unpair — устройство отвязывается само.
func (s *Session) Unpair(ctx context.Context) error {
	var out protocol.Result
	return result(out, s.call(ctx, protocol.PathUnpair, struct{}{}, &out))
}

// Events — поток событий сессии; каждое (и ping) — в fn. Возвращается, когда поток оборвался:
// ctx отменён, сервер закрыл соединение или замолчал дольше eventsIdle.
func (s *Session) Events(ctx context.Context, fn func(protocol.Event)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	u := s.base + protocol.PathEvents + "?" + protocol.QuerySession + "=" + url.QueryEscape(s.ch.Session())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrSession
	case http.StatusUnauthorized:
		return &Error{Code: protocol.ErrNotAuth}
	default:
		return fmt.Errorf("client: events — HTTP %d", resp.StatusCode)
	}

	idle := time.AfterFunc(eventsIdle, cancel)
	defer idle.Stop()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		idle.Reset(eventsIdle)
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev protocol.Event
		if err := s.ch.OpenEvent(data, &ev); err != nil {
			return err
		}
		fn(ev)
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return errors.New("client: поток событий оборвался")
}
