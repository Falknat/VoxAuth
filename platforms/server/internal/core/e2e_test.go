package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vauth/client"
	"vauth/internal/api"
	"vauth/internal/config"
	"vauth/internal/core"
	"vauth/protocol"
)

var apiKey string

func apiCall(t *testing.T, base, method, path string, in, out any) int {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+path, body)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func TestFlow(t *testing.T) {
	cfg := &config.Config{Name: "Тест", Public: "127.0.0.1:1", Data: t.TempDir()}
	c, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	pub := httptest.NewServer(c.Handler())
	defer pub.Close()
	apiS := httptest.NewServer(api.Handler(c, false))
	defer apiS.Close()
	hc := pub.Client()

	var proj core.ProjectInfo
	if code := apiCall(t, apiS.URL, "POST", "/api/projects", map[string]string{"name": "Магазин"}, &proj); code != 200 || proj.APIKey == "" {
		t.Fatalf("проект: %d %+v", code, proj)
	}
	apiKey = proj.APIKey
	base := pub.URL + "/p/" + proj.ID

	var pr core.PairResult
	if code := apiCall(t, apiS.URL, "POST", "/api/pair", core.PairOptions{Subject: "u1", Comment: "Иван", PIN: true}, &pr); code != 200 {
		t.Fatalf("pair: %d", code)
	}
	p, err := protocol.ParsePairing(pr.String)
	if err != nil || len(pr.PIN) != 6 || pr.QRPNG == "" || p.Name != "Магазин" || !strings.HasSuffix(p.URLs[0], "/p/"+proj.ID) {
		t.Fatalf("строка: %v %+v %+v", err, pr, p)
	}
	projectKey, _ := protocol.DecodePublic(p.Key)

	// ключ ответов и ключ входа — разные
	devKey, _ := protocol.NewKey()
	devPub, _ := protocol.EncodePublic(&devKey.PublicKey)
	authKey, _ := protocol.NewKey()
	authPub, _ := protocol.EncodePublic(&authKey.PublicKey)

	// первый адрес мёртвый — Dial переходит ко второму
	s, n, err := client.Dial(ctx, hc, []string{"http://127.0.0.1:1", base}, 0, projectKey)
	if err != nil || n != 1 {
		t.Fatalf("dial: %v %d", err, n)
	}
	sig, _ := protocol.Sign(devKey, protocol.PairMessage(s.Binding(), p.Token, devPub, authPub))
	req := protocol.PairRequest{Token: p.Token, PIN: "000000x", DevicePub: devPub, AuthPub: authPub, DeviceName: "Pixel", Platform: "android", Sig: sig}
	resp, err := s.Pair(ctx, req)
	if client.Code(err) != protocol.ErrBadPIN || resp.Left != 4 {
		t.Fatalf("неверный PIN: %v %+v", err, resp)
	}
	req.PIN = pr.PIN
	if resp, err = s.Pair(ctx, req); err != nil || resp.PairingID == "" {
		t.Fatalf("привязка: %v %+v", err, resp)
	}
	var ps core.PairStatus
	apiCall(t, apiS.URL, "GET", "/api/pair/"+pr.ID, nil, &ps)
	if ps.Status != core.PairPaired || ps.Device == nil || ps.Device.Name != "Pixel" {
		t.Fatalf("статус привязки: %+v", ps)
	}

	events := make(chan protocol.Event, 16)
	go s.Events(ctx, func(e protocol.Event) { events <- e })
	next := func() protocol.Event {
		select {
		case e := <-events:
			return e
		case <-time.After(5 * time.Second):
			t.Fatal("нет события")
		}
		return protocol.Event{}
	}
	if e := next(); e.Type != protocol.EventAddresses || len(e.URLs) != 1 {
		t.Fatalf("ждали addresses: %+v", e)
	}
	if e := next(); e.Type != protocol.EventInfo || e.Name == "" {
		t.Fatalf("ждали info: %+v", e)
	}
	// новый комментарий — подключённому устройству сразу
	if code := apiCall(t, apiS.URL, "PUT", "/api/devices/"+resp.PairingID, map[string]string{"comment": "Привет, Иван"}, nil); code != 200 {
		t.Fatalf("comment: %d", code)
	}
	if e := next(); e.Type != protocol.EventInfo || e.Comment != "Привет, Иван" {
		t.Fatalf("ждали info с комментарием: %+v", e)
	}

	askDone := make(chan core.AskResult, 1)
	go func() {
		var r core.AskResult
		apiCall(t, apiS.URL, "POST", "/api/ask", map[string]any{
			"subject": "u1", "key": "login:u1:1.2.3.4", "title": "Вход", "fields": [][2]string{{"IP", "1.2.3.4"}},
			"buttons": []map[string]string{{"id": "allow", "label": "Пустить", "style": "primary"}, {"id": "block", "label": "Блок", "style": "danger"}},
			"meta":    map[string]string{"ip": "1.2.3.4"}, "wait": 10,
		}, &r)
		askDone <- r
	}()
	e := next()
	if e.Type != protocol.EventRequest || e.Request == nil || e.Request.Fields[0][1] != "1.2.3.4" {
		t.Fatalf("ждали request: %+v", e)
	}
	ts := time.Now().Unix()
	asig, _ := protocol.Sign(devKey, protocol.AnswerMessage(p.Key, e.Request.ID, "block", ts))
	if err := s.Answer(ctx, protocol.AnswerRequest{RequestID: e.Request.ID, Button: "nope", TS: ts, Sig: asig}); client.Code(err) != protocol.ErrButton {
		t.Fatalf("чужая кнопка: %v", err)
	}
	// ключом входа ответ не подписать
	wrong, _ := protocol.Sign(authKey, protocol.AnswerMessage(p.Key, e.Request.ID, "block", ts))
	if err := s.Answer(ctx, protocol.AnswerRequest{RequestID: e.Request.ID, Button: "block", TS: ts, Sig: wrong}); client.Code(err) != protocol.ErrBadSig {
		t.Fatalf("ответ ключом входа: %v", err)
	}
	if err := s.Answer(ctx, protocol.AnswerRequest{RequestID: e.Request.ID, Button: "block", TS: ts, Sig: asig}); err != nil {
		t.Fatalf("ответ: %v", err)
	}
	r := <-askDone
	if r.Status != core.StatusAnswered || r.Button != "block" || !strings.Contains(string(r.Meta), "1.2.3.4") || r.Proof == nil {
		t.Fatalf("итог: %+v", r)
	}
	dk, _ := protocol.DecodePublic(r.Proof.DevicePub)
	if protocol.Verify(dk, r.Proof.Message, r.Proof.Sig) != nil {
		t.Fatal("proof не проверяется")
	}
	if err := s.Answer(ctx, protocol.AnswerRequest{RequestID: e.Request.ID, Button: "block", TS: ts, Sig: asig}); client.Code(err) != protocol.ErrDecided {
		t.Fatalf("повтор ответа: %v", err)
	}
	// тот же key — сразу прежний ответ
	var again core.AskResult
	apiCall(t, apiS.URL, "POST", "/api/ask", map[string]any{"subject": "u1", "key": "login:u1:1.2.3.4", "title": "Вход",
		"buttons": []map[string]string{{"id": "allow", "label": "Пустить"}}}, &again)
	if again.Status != core.StatusAnswered || again.RequestID != r.RequestID {
		t.Fatalf("склейка по key: %+v", again)
	}
	var none core.AskResult
	apiCall(t, apiS.URL, "POST", "/api/ask", map[string]any{"subject": "nobody", "title": "x",
		"buttons": []map[string]string{{"id": "a", "label": "a"}}}, &none)
	if none.Status != core.StatusNoDevices {
		t.Fatalf("без устройств: %+v", none)
	}

	// повторный вход второй сессией — ключом входа; ключ ответов не подходит
	s2, err := client.Hello(ctx, hc, base, projectKey)
	if err != nil {
		t.Fatal(err)
	}
	bad, _ := protocol.Sign(devKey, protocol.AuthMessage(s2.Binding(), resp.PairingID))
	if err := s2.Auth(ctx, protocol.AuthRequest{PairingID: resp.PairingID, Sig: bad}); client.Code(err) != protocol.ErrBadSig {
		t.Fatalf("auth ключом ответов: %v", err)
	}
	asig2, _ := protocol.Sign(authKey, protocol.AuthMessage(s2.Binding(), resp.PairingID))
	if err := s2.Auth(ctx, protocol.AuthRequest{PairingID: resp.PairingID, Sig: asig2}); err != nil {
		t.Fatalf("auth: %v", err)
	}
	// подпись чужой сессии не подходит
	s3, _ := client.Hello(ctx, hc, base, projectKey)
	if err := s3.Auth(ctx, protocol.AuthRequest{PairingID: resp.PairingID, Sig: asig2}); client.Code(err) != protocol.ErrBadSig {
		t.Fatalf("auth чужой подписью: %v", err)
	}

	// отвязка проектом — устройство получает unpaired
	if code := apiCall(t, apiS.URL, "DELETE", "/api/devices/"+resp.PairingID, nil, nil); code != 200 {
		t.Fatalf("unpair: %d", code)
	}
	for {
		if e := next(); e.Type == protocol.EventUnpaired {
			break
		}
	}
	if code := apiCall(t, apiS.URL, "GET", "/api/ask/nokey", nil, nil); code != 404 {
		t.Fatalf("нет вопроса: %d", code)
	}
	noAuth, _ := http.NewRequest("GET", apiS.URL+"/api/devices", nil)
	if r, _ := http.DefaultClient.Do(noAuth); r.StatusCode != 401 {
		t.Fatalf("без токена: %d", r.StatusCode)
	}
}

// Ключ одного проекта не видит и не трогает привязки и вопросы другого, а сессия на адресе
// одного проекта не входит под привязкой другого.
func TestIsolation(t *testing.T) {
	cfg := &config.Config{Name: "Тест", Public: "127.0.0.1:1", Data: t.TempDir()}
	c, err := core.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	pub := httptest.NewServer(c.Handler())
	defer pub.Close()
	apiS := httptest.NewServer(api.Handler(c, false))
	defer apiS.Close()
	hc := pub.Client()

	var a, b core.ProjectInfo
	apiCall(t, apiS.URL, "POST", "/api/projects", map[string]string{"name": "A"}, &a)
	apiCall(t, apiS.URL, "POST", "/api/projects", map[string]string{"name": "B"}, &b)
	if a.Key == b.Key {
		t.Fatal("у проектов один ключ подписи")
	}

	// привязка к A
	apiKey = a.APIKey
	var pr core.PairResult
	apiCall(t, apiS.URL, "POST", "/api/pair", core.PairOptions{Subject: "u1"}, &pr)
	p, _ := protocol.ParsePairing(pr.String)
	aKey, _ := protocol.DecodePublic(p.Key)
	devKey, _ := protocol.NewKey()
	devPub, _ := protocol.EncodePublic(&devKey.PublicKey)
	authKey, _ := protocol.NewKey()
	authPub, _ := protocol.EncodePublic(&authKey.PublicKey)
	s, err := client.Hello(ctx, hc, pub.URL+"/p/"+a.ID, aKey)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := protocol.Sign(devKey, protocol.PairMessage(s.Binding(), p.Token, devPub, authPub))
	resp, err := s.Pair(ctx, protocol.PairRequest{Token: p.Token, DevicePub: devPub, AuthPub: authPub, DeviceName: "Pixel", Platform: "android", Sig: sig})
	if err != nil {
		t.Fatal(err)
	}

	// адрес B подписывает ключом B: ключ A его не примет
	if _, err := client.Hello(ctx, hc, pub.URL+"/p/"+b.ID, aKey); err == nil {
		t.Fatal("адрес B принят ключом A")
	}

	apiKey = b.APIKey
	var list []core.Device
	apiCall(t, apiS.URL, "GET", "/api/devices", nil, &list)
	if len(list) != 0 {
		t.Fatalf("B видит устройства A: %+v", list)
	}
	if code := apiCall(t, apiS.URL, "GET", "/api/pair/"+pr.ID, nil, nil); code != 404 {
		t.Fatalf("B видит выдачу A: %d", code)
	}
	if code := apiCall(t, apiS.URL, "DELETE", "/api/devices/"+resp.PairingID, nil, nil); code != 404 {
		t.Fatalf("B отвязал устройство A: %d", code)
	}
	var none core.AskResult
	apiCall(t, apiS.URL, "POST", "/api/ask", map[string]any{"subject": "u1", "title": "x",
		"buttons": []map[string]string{{"id": "a", "label": "a"}}}, &none)
	if none.Status != core.StatusNoDevices {
		t.Fatalf("вопрос B дошёл до субъекта A: %+v", none)
	}

	apiKey = a.APIKey
	apiCall(t, apiS.URL, "GET", "/api/devices", nil, &list)
	if len(list) != 1 {
		t.Fatalf("A не видит своё устройство: %+v", list)
	}
	if code := apiCall(t, apiS.URL, "DELETE", "/api/project", nil, nil); code != 200 {
		t.Fatalf("удаление проекта: %d", code)
	}
	if code := apiCall(t, apiS.URL, "GET", "/api/devices", nil, nil); code != 401 {
		t.Fatalf("ключ удалённого проекта работает: %d", code)
	}
}
