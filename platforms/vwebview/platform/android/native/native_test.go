package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestSplitterLinesAcrossReads(t *testing.T) {
	var s splitter
	got, _ := s.feed([]byte(`{"id":1}`+"\n"+`{"id"`), []int{7})
	if len(got) != 1 || string(got[0]) != `{"id":1}` {
		t.Fatalf("РїРµСЂРІР°СЏ РїРѕСЂС†РёСЏ: %q", got)
	}
	got, _ = s.feed([]byte(`:2}`+"\n\n"), nil)
	if len(got) != 2 || string(got[0]) != `{"id":2}` || len(got[1]) != 0 {
		t.Fatalf("РІС‚РѕСЂР°СЏ РїРѕСЂС†РёСЏ: %q", got)
	}
	if fd, ok := s.takeFD(); !ok || fd != 7 {
		t.Fatalf("РґРµСЃРєСЂРёРїС‚РѕСЂ: %d %v", fd, ok)
	}
	if _, ok := s.takeFD(); ok {
		t.Fatal("Р»РёС€РЅРёР№ РґРµСЃРєСЂРёРїС‚РѕСЂ")
	}
}

func TestSplitterTooLong(t *testing.T) {
	var s splitter
	if _, err := s.feed(make([]byte, maxLine+1), nil); err == nil {
		t.Fatal("Р¶РґР°Р»Рё РѕС€РёР±РєСѓ РЅР° Р±РµСЃРєРѕРЅРµС‡РЅРѕР№ СЃС‚СЂРѕРєРµ")
	}
}

// pipe вЂ” Р·Р°РїРёСЃСЊ Р·Р°РїСЂРѕСЃРѕРІ РїСЂРѕРіСЂР°РјРјС‹; РѕС‚РІРµС‚С‹ С‚РµСЃС‚ РєР»Р°РґС‘С‚ СЃР°Рј С‡РµСЂРµР· handle.
type pipe struct {
	reqs chan map[string]any
}

func (p *pipe) Write(b []byte) (int, error) {
	var m map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(b), &m); err != nil {
		return 0, err
	}
	p.reqs <- m
	return len(b), nil
}

func (p *pipe) Close() error { return nil }

func newTestConn() (*Conn, *pipe) {
	p := &pipe{reqs: make(chan map[string]any, 8)}
	return newConn(p), p
}

// stubFiles вЂ” РІРјРµСЃС‚Рѕ РЅР°СЃС‚РѕСЏС‰РёС… С„Р°Р№Р»РѕРІ Р·Р°РїРѕРјРёРЅР°РµРј РЅРѕРјРµСЂР°: Р·Р°РєСЂС‹РІР°С‚СЊ РІ С‚РµСЃС‚Рµ
// С‡СѓР¶РёРµ РґРµСЃРєСЂРёРїС‚РѕСЂС‹ РїСЂРѕС†РµСЃСЃР° РЅРµР»СЊР·СЏ.
func stubFiles(t *testing.T) (opened, closed chan int) {
	opened, closed = make(chan int, 4), make(chan int, 4)
	prevFile, prevClose := fdFile, closeFD
	fdFile = func(fd int) *os.File { opened <- fd; return os.Stdin }
	closeFD = func(fd int) { closed <- fd }
	t.Cleanup(func() { fdFile, closeFD = prevFile, prevClose })
	return opened, closed
}

func TestCallReplyAndFD(t *testing.T) {
	opened, _ := stubFiles(t)
	c, p := newTestConn()
	var s splitter
	go func() {
		req := <-p.reqs
		if req["op"] != "vpn.start" || req["allow"].([]any)[0] != "a.b" {
			t.Errorf("Р·Р°РїСЂРѕСЃ: %v", req)
		}
		// Р”РµСЃРєСЂРёРїС‚РѕСЂ РїСЂРёС€С‘Р» СЂР°РЅСЊС€Рµ РєРѕРЅС†Р° СЃС‚СЂРѕРєРё вЂ” С‚Р°Рє РµРіРѕ С€Р»С‘С‚ РїСЂРѕРєР»Р°РґРєР°.
		lines, _ := s.feed([]byte(`{"id":1,"ok":true,"fd":true}`+"\n"), []int{42})
		c.handle(&s, lines[0])
	}()
	f, err := c.StartVPN(context.Background(), VPN{Address: []string{"10.0.0.1/32"}, Allow: []string{"a.b"}})
	if err != nil || f == nil {
		t.Fatal(err)
	}
	if fd := <-opened; fd != 42 {
		t.Fatalf("РґРµСЃРєСЂРёРїС‚РѕСЂ %d, Р¶РґР°Р»Рё 42", fd)
	}
}

func TestCallError(t *testing.T) {
	c, p := newTestConn()
	var s splitter
	go func() {
		<-p.reqs
		c.handle(&s, []byte(`{"id":1,"ok":false,"error":"consent"}`))
	}()
	_, err := c.StartVPN(context.Background(), VPN{})
	var e *Error
	if !errors.As(err, &e) || e.Code != "consent" {
		t.Fatalf("РѕС€РёР±РєР° %v, Р¶РґР°Р»Рё consent", err)
	}
}

func TestCallDecodesFields(t *testing.T) {
	c, p := newTestConn()
	var s splitter
	go func() {
		req := <-p.reqs
		if req["op"] != "apps" {
			t.Errorf("op %v", req["op"])
		}
		c.handle(&s, []byte(`{"id":1,"ok":true,"apps":[{"id":"x.y","name":"РРєСЃ","system":true}]}`))
	}()
	apps, err := c.Apps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 1 || apps[0] != (App{ID: "x.y", Name: "РРєСЃ", System: true}) {
		t.Fatalf("РїСЂРёР»РѕР¶РµРЅРёСЏ: %+v", apps)
	}
}

// РћС‚РІРµС‚ РїСЂРёС€С‘Р» РїРѕСЃР»Рµ РѕС‚РјРµРЅС‹: РµРіРѕ РґРµСЃРєСЂРёРїС‚РѕСЂ РЅРµ РґРѕР»Р¶РµРЅ СѓС‚РµС‡СЊ.
func TestLateReplyClosesFD(t *testing.T) {
	opened, closed := stubFiles(t)
	c, p := newTestConn()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-p.reqs
		cancel()
	}()
	if _, err := c.StartVPN(ctx, VPN{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Р¶РґР°Р»Рё РѕС‚РјРµРЅСѓ, РїРѕР»СѓС‡РёР»Рё %v", err)
	}
	var s splitter
	lines, _ := s.feed([]byte(`{"id":1,"ok":true,"fd":true}`+"\n"), []int{9})
	c.handle(&s, lines[0])
	if fd := <-closed; fd != 9 {
		t.Fatalf("Р·Р°РєСЂС‹С‚ %d, Р¶РґР°Р»Рё 9", fd)
	}
	if len(opened) != 0 {
		t.Fatal("РёР· РЅРёС‡РµР№РЅРѕРіРѕ РґРµСЃРєСЂРёРїС‚РѕСЂР° СЃРґРµР»Р°РЅ С„Р°Р№Р»")
	}
	// Р”РµСЃРєСЂРёРїС‚РѕСЂ Р±РµР· СЃРѕРѕР±С‰РµРЅРёСЏ Р·Р°РєСЂС‹РІР°РµС‚СЃСЏ РІРјРµСЃС‚Рµ СЃ РєР°РЅР°Р»РѕРј.
	s.feed(nil, []int{10})
	s.drop()
	select {
	case fd := <-closed:
		if fd != 10 {
			t.Fatalf("Р·Р°РєСЂС‹С‚ %d, Р¶РґР°Р»Рё 10", fd)
		}
	case <-time.After(time.Second):
		t.Fatal("РЅРёС‡РµР№РЅС‹Р№ РґРµСЃРєСЂРёРїС‚РѕСЂ РЅРµ Р·Р°РєСЂС‹С‚")
	}
}

// protect уходит строкой вместе с дескриптором, по одному за раз.
func TestProtectSendsFD(t *testing.T) {
	c, _ := newTestConn()
	var s splitter
	sent := make(chan int, 1)
	c.wfd = func(b []byte, fd int) error {
		var m map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(b), &m); err != nil || m["op"] != "protect" {
			t.Errorf("запрос protect: %s", b)
		}
		sent <- fd
		go c.handle(&s, []byte(`{"id":1,"ok":true}`))
		return nil
	}
	if err := c.Protect(17); err != nil {
		t.Fatal(err)
	}
	if fd := <-sent; fd != 17 {
		t.Fatalf("ушёл дескриптор %d, ждали 17", fd)
	}
	c.wfd = nil
	if err := c.Protect(17); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("без передачи дескрипторов: %v", err)
	}
}

func TestEvents(t *testing.T) {
	c, _ := newTestConn()
	got := make(chan Event, 1)
	c.OnEvent(func(e Event) { got <- e })
	c.handle(&splitter{}, []byte(`{"event":"vpn.stopped","reason":"revoked"}`))
	if e := <-got; e != (Event{Name: "vpn.stopped", Reason: "revoked"}) {
		t.Fatalf("СЃРѕР±С‹С‚РёРµ %+v", e)
	}
}

func TestDialWithoutShim(t *testing.T) {
	t.Setenv("VWV_CONTROL", "")
	if _, err := Dial(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Р¶РґР°Р»Рё ErrUnsupported, РїРѕР»СѓС‡РёР»Рё %v", err)
	}
}
