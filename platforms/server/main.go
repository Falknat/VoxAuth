// vauth-server — сервер vAuth, который проект запускает у себя: наружу — протокол для программ
// на телефонах и компьютерах, внутрь — HTTP API для кода проекта на любом языке.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"vauth/internal/api"
	"vauth/internal/config"
	"vauth/internal/core"
	"vauth/internal/service"
	"vauth/internal/store"
)

// Version подставляется при сборке через -ldflags -X.
var Version = "0.0.01"

func main() {
	cfgPath := ""
	cmd := ""
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--config", "-config", "-c":
			if i+1 >= len(args) {
				fmt.Println("✗ после --config нужен путь")
				os.Exit(2)
			}
			i++
			cfgPath = args[i]
		case "--start", "--stop", "--restart", "--infoproject", "--version", "-v", "--help", "-h":
			cmd = a
		default:
			fmt.Printf("неизвестный аргумент %q\n\n", a)
			usage()
			os.Exit(2)
		}
	}

	var err error
	switch cmd {
	case "--start":
		var svcArgs []string
		if cfgPath != "" {
			abs, _ := filepath.Abs(cfgPath)
			svcArgs = []string{"--config", abs}
		}
		err = service.Start(svcArgs)
	case "--stop":
		err = service.Stop()
	case "--restart":
		err = service.Restart()
	case "--infoproject":
		if cfgPath == "" {
			cfgPath = config.Default()
		}
		err = infoProject(cfgPath)
	case "--version", "-v":
		fmt.Println("vauth-server", Version)
	case "--help", "-h":
		usage()
	default:
		if cfgPath == "" {
			cfgPath = config.Default()
		}
		if err := run(cfgPath); err != nil {
			slog.Error("fatal", "err", err)
			os.Exit(1)
		}
		return
	}
	if err != nil {
		fmt.Println("✗", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println("vauth-server", Version, "— сервер vAuth: подтверждение действий с телефона")
	fmt.Println()
	fmt.Println("  (без аргументов)   запустить сервер")
	fmt.Println("  --config <файл>    конфиг (по умолчанию vauth.json рядом с бинарником; нет — создаётся)")
	fmt.Println("  --start            установить службу с автозапуском и запустить")
	fmt.Println("  --stop             остановить и удалить службу (конфиг и data не трогаются)")
	fmt.Println("  --restart          перезапустить службу")
	fmt.Println("  --infoproject      проекты на сервере: выбрать номер — показать ключ API")
	fmt.Println("  --version          версия")
	fmt.Println("  --help             эта справка")
}

func run(cfgPath string) error {
	slog.Info("vauth-server", "version", Version)
	cfg, created, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if created {
		slog.Info("создан конфиг с параметрами по умолчанию — впишите IP в public", "path", cfg.File())
	}
	if cfg.URL() == "" {
		slog.Warn("в public нет IP: привязка не выдаётся, пока не задан IP:порт")
	}

	c, err := core.New(cfg)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	go c.Run(ctx)

	pub := &http.Server{
		Addr:              cfg.Public,
		Handler:           c.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// WriteTimeout нет: SSE живёт часами; зависшего читателя ловит дедлайн на каждую запись
		// контекст запросов гаснет с сигналом остановки — открытые SSE закрываются сразу
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	apiSrv := &http.Server{
		Addr:              cfg.API,
		Handler:           api.Handler(c, cfg.APIGuard),
		ReadHeaderTimeout: 10 * time.Second,
		// ask с wait держит запрос до 5 минут
	}

	var cert, key string
	scheme := "http"
	if cfg.HTTPS {
		if cert, key, err = cfg.TLSFiles(); err != nil {
			return fmt.Errorf("сертификат: %w", err)
		}
		scheme = "https"
	}
	serve := func(s *http.Server) error {
		if cfg.HTTPS {
			return s.ListenAndServeTLS(cert, key)
		}
		return s.ListenAndServe()
	}

	errCh := make(chan error, 2)
	go func() {
		slog.Info("протокол", "addr", cfg.Public, "scheme", scheme)
		if err := serve(pub); !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("протокол %s: %w", cfg.Public, err)
		}
	}()
	go func() {
		slog.Info("api", "addr", cfg.API, "scheme", scheme)
		if err := serve(apiSrv); !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("api %s: %w", cfg.API, err)
		}
	}()

	select {
	case err = <-errCh:
	case <-ctx.Done():
		slog.Info("остановка")
	}
	shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shCancel()
	pub.Shutdown(shCtx)
	apiSrv.Shutdown(shCtx)
	return err
}

// infoProject — список проектов из базы (снимок, сервер может работать); введённый номер —
// ключ API этого проекта. Только на самом сервере: по сети ключ не показывается.
func infoProject(cfgPath string) error {
	cfg, _, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	st, err := store.OpenReadOnly(cfg.Abs(cfg.Data))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("базы нет — сервер ещё не запускался")
	}
	if err != nil {
		return err
	}
	defer st.Close()
	list, err := st.Projects()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("проектов нет")
	}
	pairings, err := st.Pairings()
	if err != nil {
		return err
	}
	keys := map[string]int{}
	for _, p := range pairings {
		keys[p.Project]++
	}
	for i, p := range list {
		online := "—"
		if n, ok := connections(cfg, p.APIKey); ok {
			online = strconv.Itoa(n)
		}
		fmt.Printf("  %d. %s  (%s, ключей: %d, устройств: %s)\n", i+1, p.Name, p.ID, keys[p.ID], online)
	}
	fmt.Print("\nНомер проекта: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(list) {
		return errors.New("нет проекта с таким номером")
	}
	p := list[n-1]
	fmt.Println()
	fmt.Println("  Проект:    ", p.Name)
	fmt.Println("  ID:        ", p.ID)
	if addr := cfg.URL(); addr != "" {
		fmt.Println("  Адрес:     ", addr+"/p/"+p.ID)
	}
	fmt.Println("  Webhook:   ", p.Webhook)
	fmt.Println("  Ключ API:  ", p.APIKey)
	return nil
}

// connections — сколько устройств сейчас на связи у проекта: подключения живут только в памяти
// сервера, поэтому спрашиваем запущенный сервер его же API. Сервер не ответил — false.
func connections(cfg *config.Config, apiKey string) (int, bool) {
	host, port, err := net.SplitHostPort(cfg.API)
	if err != nil {
		return 0, false
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	scheme := "http"
	if cfg.HTTPS {
		scheme = "https"
	}
	hc := &http.Client{
		Timeout: 3 * time.Second,
		// свой же сервер, сертификат часто самоподписанный
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	req, _ := http.NewRequest(http.MethodGet, scheme+"://"+net.JoinHostPort(host, port)+"/api/devices", nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := hc.Do(req)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	var list []core.Device
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil {
		return 0, false
	}
	n := 0
	for _, d := range list {
		n += len(d.Connections)
	}
	return n, true
}
