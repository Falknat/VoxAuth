package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func api(t *testing.T, method, path string, body any, out any) int {
	t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, "http://127.0.0.1:18090"+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer smoke-token")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

func TestSmoke(t *testing.T) {
	bin := os.Getenv("VAUTH_SERVER_BIN")
	if bin == "" {
		t.Skip("VAUTH_SERVER_BIN")
	}
	dir := t.TempDir()
	cfg := map[string]any{
		"name": "Smoke", "public": "127.0.0.1:18443", "api": "127.0.0.1:18090",
		"api_token": "smoke-token", "data": "data",
	}
	b, _ := json.Marshal(cfg)
	os.WriteFile(filepath.Join(dir, "vauth.json"), b, 0o600)
	cmd := exec.Command(bin, "--config", filepath.Join(dir, "vauth.json"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(700 * time.Millisecond)

	var pr struct {
		ID, String, PIN string
	}
	if code := api(t, "POST", "/api/pair", map[string]any{"subject": "u1", "comment": "тест", "pin": true}, &pr); code != 200 {
		t.Fatal("pair", code)
	}

	c, err := Open(Options{DataDir: filepath.Join(dir, "app"), Platform: "windows", Version: "t"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	st, err := c.StartPair(pr.String)
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.FinishPair(ctx, PairInput{Draft: st.Draft, PIN: "000000"})
	if err != nil || out.Error == "" {
		t.Fatalf("bad pin: %+v %v", out, err)
	}
	t.Logf("bad pin: %+v", out)
	out, err = c.FinishPair(ctx, PairInput{Draft: st.Draft, PIN: pr.PIN})
	if err != nil || out.Pairing == "" {
		t.Fatalf("pair: %+v %v", out, err)
	}

	ask := make(chan map[string]any, 1)
	go func() {
		var res map[string]any
		api(t, "POST", "/api/ask", map[string]any{
			"subject": "u1", "title": "Вход", "fields": [][2]string{{"IP", "1.2.3.4"}},
			"buttons": []map[string]string{{"id": "allow", "label": "Пустить", "style": "primary"}}, "wait": 20,
		}, &res)
		ask <- res
	}()
	var reqID string
	for i := 0; i < 100 && reqID == ""; i++ {
		time.Sleep(100 * time.Millisecond)
		for _, p := range c.State().Pairings {
			if len(p.Requests) > 0 {
				reqID = p.Requests[0].ID
			}
		}
	}
	if reqID == "" {
		t.Fatalf("no request: %+v", c.State())
	}
	ans, err := c.Answer(ctx, AnswerInput{Pairing: out.Pairing, Request: reqID, Button: "allow"})
	if err != nil || !ans.OK {
		t.Fatalf("answer: %+v %v", ans, err)
	}
	res := <-ask
	if res["status"] != "answered" || res["button"] != "allow" {
		t.Fatalf("ask: %v", res)
	}
	if err := c.Unpair(ctx, out.Pairing); err != nil {
		t.Fatal(err)
	}
	var devs struct {
		Devices []any `json:"devices"`
	}
	api(t, "GET", "/api/devices?subject=u1", nil, &devs)
	if len(devs.Devices) != 0 {
		t.Fatal("devices left", devs)
	}
}
