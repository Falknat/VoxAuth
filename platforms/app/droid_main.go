//go:build vauthandroid

// vAuth на Android: Go — программа рядом с прокладкой vwebview (app.json → native: libapp.so).
// Прокладка запускает её вместе с процессом приложения и поднимает заново, если она упала.
// Окно открывает фронт с http://127.0.0.1:47801/ (vwv.site).
//
// Связь с серверами проектов держит Go, пока программа запущена: фоновой службы нет. Ключи
// ответов — в Keystore, подписывает страница (vwebview.keys, vwebview.bio): Go присылает ей что
// подписать.
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"vauth-app/core"
	"vauth-app/web"

	"vwebview/platform/android/native"
)

// listen — адрес программы; тот же — site в app.json.
const listen = "127.0.0.1:47801"

func main() {
	useDNS()
	dir := native.DataDir()
	if dir == "" {
		dir = "." // запуск на компьютере для отладки
	}
	conn, err := native.Dial()
	if err != nil && !errors.Is(err, native.ErrUnsupported) {
		log.Fatal(err)
	}
	data := filepath.Join(dir, "vauth")
	os.Remove(filepath.Join(data, "socket.key"))
	c, err := core.Open(core.Options{
		DataDir:    data,
		Platform:   "android",
		Version:    Version,
		DeviceName: "Android",
		Keys:       pageKeys{},
		Web:        web.FS(),
	})
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.Handle("/", c.Handler())
	srv := &http.Server{Handler: guard(native.Token(), mux), ReadHeaderTimeout: 10 * time.Second}

	ln, err := listenRetry()
	if err != nil {
		log.Fatal(err)
	}
	go srv.Serve(ln)

	if conn != nil {
		<-conn.Done()
	} else {
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM, os.Interrupt)
		<-term
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	c.Close()
}

// listenRetry — прежний экземпляр (прокладка перезапустила программу) мог ещё не отпустить порт.
func listenRetry() (net.Listener, error) {
	var err error
	for range 20 {
		var ln net.Listener
		if ln, err = net.Listen("tcp", listen); err == nil {
			return ln, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, err
}

// guard — 127.0.0.1 открыт всем приложениям телефона: пускать только окно прокладки (cookie с
// токеном запуска). /health — проверка прокладки перед загрузкой.
func guard(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.URL.Path != "/health" {
			ck, err := r.Cookie(native.TokenCookie)
			if err != nil || subtle.ConstantTimeCompare([]byte(ck.Value), []byte(token)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// pageKeys — ключи в Keystore: создаёт и подписывает страница, Go только присылает ей что подписать.
type pageKeys struct{}

var errPageKeys = errors.New("ключами на Android ведает страница")

func (pageKeys) External() bool                                            { return true }
func (pageKeys) Biometry() string                                          { return "" }
func (pageKeys) Create(string, bool) (string, []byte, error)               { return "", nil, errPageKeys }
func (pageKeys) Sign(string, []byte, bool, string, string) (string, error) { return "", errPageKeys }
func (pageKeys) Delete(string, bool)                                       {}
