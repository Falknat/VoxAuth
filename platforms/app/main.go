//go:build !vauthandroid

// vAuth — программа на компьютере (Windows, macOS, Linux) и iPhone: окно vwebview с фронтом
// (Serve, без порта), логика — в core. data/ — в appDir (host_*.go). Android — main_android.go:
// там Go — отдельная программа рядом с прокладкой, а окно — её WebView.
//
// Сборка — build.js: windows (иконка → vres → .syso, -H windowsgui), mac (darwin/arm64 → .app
// через vwebview/cmd/vapp), linux (tar.gz), ios (vwebview/cmd/vipa, тег vwvios), android
// (тег vauthandroid, vwebview/cmd/vapk).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"vauth-app/brand"
	"vauth-app/core"
	"vauth-app/web"

	"vwebview"
	"vwebview/engine/system"
)

// DevTools — инструменты разработчика (F12): "0" — выключены. build.js ставит по своему DEV_TOOLS.
var DevTools = "1"

func devTools() bool { return DevTools != "0" }

// base — свой адрес фронта внутри окна: запросы к нему отдаёт Serve, в сеть они не уходят.
const base = "https://vauth.localhost/"

func main() {
	core.SetLang(systemLang())
	dir, err := appDir()
	if err != nil {
		system.Ask(0, title, core.T("Нет папки для данных vAuth:\n"+err.Error()))
		return
	}
	// падение — в data/log/crash.log: у окна без консоли вывод ошибки иначе пропадает
	if err := os.MkdirAll(filepath.Join(dir, "data", "log"), 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(dir, "data", "log", "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
			debug.SetCrashOutput(f, debug.CrashOptions{})
			f.Close()
		}
	}
	if _, err := vwebview.RuntimeVersion(); err != nil {
		noRuntime()
		return
	}

	var (
		vw  *vwebview.App
		win atomic.Pointer[vwebview.Window]
	)
	show := func() {
		w := win.Load()
		if w == nil {
			return
		}
		if w.IsMinimized() {
			w.Restore()
		}
		inDock(vw, true)
		w.Show()
		w.Focus()
	}
	// visible — окно программы на экране: не в трее и не свёрнуто
	visible := func() bool {
		w := win.Load()
		return w != nil && w.IsVisible() && !w.IsMinimized()
	}
	emit := func(e core.Event) {
		if w := win.Load(); w != nil {
			w.Emit("vauth", e)
		}
	}

	vw, err = vwebview.New(vwebview.AppOptions{
		ID:               instanceID(dir),
		DataDir:          filepath.Join(dir, "data", "webview"),
		OnSecondInstance: func([]string) { show() },
		// iOS: нажали на уведомление — страница открывает вопросы
		OnNotification: func(json.RawMessage) { emit(core.Event{Type: "open"}) },
	})
	if errors.Is(err, vwebview.ErrAlreadyRunning) {
		return
	}
	if err != nil {
		noWindow(err)
		return
	}
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM, os.Interrupt)
	go func() {
		<-term
		vw.Quit()
	}()

	tray := &trayIcon{show: show, quit: vw.Quit}
	c, err := core.Open(core.Options{
		DataDir:    filepath.Join(dir, "data"),
		Platform:   platform,
		Version:    Version,
		DeviceName: deviceName(),
		Protect:    system.Protect,
		Unprotect:  system.Unprotect,
		Keys:       newKeys(),
		Notify:     newNotifier(vw, emit, show, visible),
		Visible:    onScreen(visible),
		Alert:      nativeAlert(),
		Emit:       emit,
		Show:       show,
		Web:        web.FS(),
	})
	if err != nil {
		system.Ask(0, title, core.T("vAuth не запустился:\n"+err.Error()))
		return
	}
	defer c.Close()

	// iOS: WKWebView поднимается в Run, Navigate до него теряется — адрес в параметрах окна
	startURL := ""
	if platform == "ios" {
		startURL = base
	}
	w, err := vw.NewWindow(vwebview.WindowOptions{
		Title: title,
		URL:   startURL,
		// окно как телефон: интерфейс один на все устройства; пропорции — iPhone Pro (19,5:9).
		// Размер не меняется, но не Fixed: с ним Windows теряет Shaped и прозрачные углы.
		// Меньше не даёт система (Min), больше и разворот — возвращаем (OnResize)
		Width:     winWidth,
		Height:    winHeight,
		MinWidth:  winWidth,
		MinHeight: winHeight,
		// зовётся в потоке окна, а методы окна ждут этот поток — из своей горутины
		OnResize: func(w *vwebview.Window) {
			go func() {
				if w.IsMaximized() {
					w.Restore()
					return
				}
				w.SetSize(winWidth, winHeight)
			}()
		},
		// крестик прячет окно в трей: вопросы должны приходить и дальше. Значка нет — закрывается
		OnClose: func(w *vwebview.Window) bool {
			if !tray.ready() {
				return true
			}
			w.Hide()
			inDock(vw, false)
			return false
		},
		// без системной рамки: шапку с кнопками окна и скруглённые углы рисует фронт (Shaped — Windows)
		Frameless:        true,
		Shaped:           true,
		Dark:             true,
		Background:       vwebview.Color{R: 0x0d, G: 0x16, B: 0x13, A: 0xff},
		Icon:             brand.Icon,
		NoContextMenu:    true,
		NoInputAccessory: true,
		NoBrowserKeys:    !devTools(),
		DevTools:         devTools(),
		TrustOrigin:      func(origin string) bool { return strings.HasPrefix(origin+"/", base) },
		OnNavigate: func(_ *vwebview.Window, url string) bool {
			if strings.HasPrefix(url, base) || strings.HasPrefix(url, "about:") {
				return true
			}
			system.OpenURL(url)
			return false
		},
		OnNewWindow: func(_ *vwebview.Window, url string) { system.OpenURL(url) },
		// камера — читать QR привязки, уведомления — вопросы (Windows, Linux)
		OnPermission: func(_ *vwebview.Window, kind vwebview.Permission, origin string) vwebview.Decision {
			if !strings.HasPrefix(origin+"/", base) {
				return vwebview.DecisionDeny
			}
			switch kind {
			case vwebview.PermissionCamera, vwebview.PermissionNotifications, vwebview.PermissionClipboardRead:
				return vwebview.DecisionAllow
			}
			return vwebview.DecisionDefault
		},
	})
	if err != nil {
		noWindow(err)
		return
	}
	win.Store(w)
	noResize(vw, w)
	if platform != "ios" {
		w.SetZoom(winZoom)
	}
	if devTools() {
		w.Bind("devtools", func(json.RawMessage) (any, error) {
			w.OpenDevTools()
			return nil, nil
		})
	}
	w.Serve(base, c.Handler())
	if startURL == "" {
		w.Navigate(base)
	}
	tray.start(vw)
	if tray.ready() {
		quitHides()
	}
	go askNotifications()

	vw.Run()
}

// trayIcon — значок в трее: щелчок — окно, меню — открыть / выход. В iOS трея нет.
type trayIcon struct {
	show, quit func()

	mu sync.Mutex
	t  *vwebview.Tray
}

func (ti *trayIcon) start(vw *vwebview.App) {
	t, err := vw.NewTray(vwebview.TrayOptions{
		Icon:          brand.Icon,
		Tooltip:       title,
		OnClick:       ti.show,
		OnDoubleClick: ti.show,
		Menu: []vwebview.MenuItem{
			{Label: core.T("Открыть vAuth"), OnClick: ti.show},
			{Separator: true},
			{Label: core.T("Выход"), OnClick: ti.quit},
		},
	})
	if err != nil {
		return
	}
	ti.mu.Lock()
	ti.t = t
	ti.mu.Unlock()
}

func (ti *trayIcon) ready() bool {
	ti.mu.Lock()
	defer ti.mu.Unlock()
	return ti.t != nil
}

// Размер окна программы на компьютере, логические пиксели.
const (
	winWidth  = 350
	winHeight = 760
	// winZoom — масштаб страницы в окне: шрифт и всё остальное мельче, раскладка как на
	// экране шириной winWidth/winZoom (~390 — iPhone)
	winZoom = 0.9
)

// onScreen — core.Options.Visible: на компьютере окно бывает в трее, на iOS программа на экране
// всегда, пока опрашивает сайты (nil).
func onScreen(visible func() bool) func() bool {
	if platform == "ios" {
		return nil
	}
	return visible
}

// instanceID — имя для mutex и окна-хозяина vwebview: только буквы и цифры, без пути.
func instanceID(dir string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(filepath.Clean(dir))))
	return fmt.Sprintf("vauth.%08x", h.Sum32())
}

// deviceName — имя устройства для проекта по умолчанию: имя компьютера.
func deviceName() string {
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		return strings.TrimSuffix(h, ".local")
	}
	return title
}
