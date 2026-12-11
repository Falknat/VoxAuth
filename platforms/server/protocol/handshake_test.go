package protocol

import (
	"errors"
	"testing"
)

func handshake(t *testing.T) (dev, proj *Channel) {
	key, _ := NewKey()
	d, err := StartHello()
	if err != nil {
		t.Fatal(err)
	}
	proj, reply, err := AcceptHello(d.Hello, key, "sess1")
	if err != nil {
		t.Fatal(err)
	}
	dev, err = d.Finish(reply, &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return dev, proj
}

func TestHandshakeChannel(t *testing.T) {
	dev, proj := handshake(t)
	if dev.Binding() != proj.Binding() || dev.Session() != "sess1" {
		t.Fatal("транскрипты разошлись")
	}

	f1, _ := dev.Seal(Requests, []byte("one"))
	f2, _ := dev.Seal(Requests, []byte("two"))
	if got, err := proj.Open(Requests, f1); err != nil || string(got) != "one" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := proj.Open(Requests, f1); !errors.Is(err, ErrReplay) {
		t.Fatalf("повтор принят: %v", err)
	}
	if got, err := proj.Open(Requests, f2); err != nil || string(got) != "two" {
		t.Fatalf("open: %q %v", got, err)
	}

	// потоки независимы: событие и ответ не мешают друг другу
	ev, _ := proj.SealEvent(Event{Type: EventPing})
	resp, _ := proj.SealJSON(Responses, Result{OK: true})
	var r Result
	if err := dev.OpenJSON(Responses, resp, &r); err != nil || !r.OK {
		t.Fatalf("ответ: %v", err)
	}
	var e Event
	if err := dev.OpenEvent(ev, &e); err != nil || e.Type != EventPing {
		t.Fatalf("событие: %v", err)
	}

	// чужой поток и порча
	if _, err := proj.Seal(Requests, nil); err == nil {
		t.Fatal("проект шифрует в поток устройства")
	}
	bad, _ := dev.Seal(Requests, []byte("x"))
	bad[len(bad)-1] ^= 1
	if _, err := proj.Open(Requests, bad); err == nil {
		t.Fatal("испорченный кадр принят")
	}
}

func TestHandshakeMITM(t *testing.T) {
	genuine, _ := NewKey()
	fake, _ := NewKey()
	d, _ := StartHello()
	_, reply, err := AcceptHello(d.Hello, fake, "s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Finish(reply, &genuine.PublicKey); err == nil {
		t.Fatal("подмена ключа проекта не замечена")
	}
	// подмена эфемерного ключа при верной подписи
	_, reply, _ = AcceptHello(d.Hello, genuine, "s")
	other, _ := StartHello()
	reply.Eph = other.Hello.Eph
	if _, err := d.Finish(reply, &genuine.PublicKey); err == nil {
		t.Fatal("подмена эфемерного ключа не замечена")
	}
}
