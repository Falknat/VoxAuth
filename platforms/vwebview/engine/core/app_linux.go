//go:build linux && (amd64 || arm64)

package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/linux/ffi"
)

// GTK живёт на потоке, который его поднял: окна и сигналы — только там. Это
// главный поток, он закреплён за главной горутиной навсегда.
func init() { runtime.LockOSThread() }

// App — приложение: gtk_main, общий контекст WebKit и очередь Dispatch.
type App struct {
	opts    AppOptions
	version string
	ctx     uintptr // WebKitWebContext: свои схемы, данные страниц

	mu     sync.Mutex
	queue  []func()
	closed bool
	done   chan struct{}

	// Только главный поток.
	closers  map[closer]struct{}
	windows  int
	running  bool
	stopping bool

	instance *instance
}

var current *App

func engineVersion() string {
	return strconv.Itoa(call(wkGetMajor).Int()) + "." + strconv.Itoa(call(wkGetMinor).Int()) + "." +
		strconv.Itoa(call(wkGetMicro).Int())
}

// RuntimeVersion — версия WebKitGTK. ErrNoRuntime — его нет в системе
// (пакет webkit2gtk-4.1 или webkit2gtk-4.0).
func RuntimeVersion() (string, error) {
	if !loadEngine() {
		return "", domain.ErrNoRuntime
	}
	return engineVersion(), nil
}

// New поднимает приложение. Зовётся из main, до Run.
func New(opts AppOptions) (*App, error) {
	if current != nil {
		return nil, domain.ErrAppExists
	}
	if !ffi.IsMain() {
		panic("vwebview: New зовут с главной горутины")
	}
	if !loadEngine() {
		return nil, domain.ErrNoRuntime
	}
	// Нет экрана (сеанс без графики, нет DISPLAY и WAYLAND_DISPLAY).
	if !call(gtkInitCheck, uintptr(0), uintptr(0)).Bool() {
		return nil, domain.ErrUnsupported
	}

	var inst *instance
	if opts.ID != "" {
		var (
			primary bool
			err     error
		)
		inst, primary, err = claimInstance(opts.ID)
		if err != nil {
			return nil, err
		}
		if !primary {
			return nil, domain.ErrAlreadyRunning
		}
	}

	a := &App{
		opts:     opts,
		version:  engineVersion(),
		done:     make(chan struct{}),
		closers:  map[closer]struct{}{},
		instance: inst,
	}
	current = a
	defineCallbacks()
	a.ctx = webContext(opts)
	if inst != nil {
		inst.serve(func(args []string) {
			a.Dispatch(func() { a.secondInstance(args) })
		})
	}
	return a, nil
}

// webContext — контекст WebKit приложения. Свой каталог данных — если задан
// DataDir или ID, иначе общий контекст процесса.
func webContext(opts AppOptions) uintptr {
	var ctx uintptr
	dir := opts.DataDir
	if dir == "" && opts.ID != "" {
		if base, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(base, opts.ID, "WebKit")
		}
	}
	if dir != "" {
		mgr := call(wkDataManagerNew,
			cstr("base-data-directory"), cstr(dir),
			cstr("base-cache-directory"), cstr(filepath.Join(dir, "Cache")), uintptr(0)).R0
		ctx = call(wkContextNewWithManager, mgr).R0
		call(gObjectUnref, mgr)
	} else {
		ctx = call(wkContextGetDefault).R0
	}
	sec := call(wkContextGetSecurityManager, ctx).R0
	for _, s := range servedSchemes {
		call(wkContextRegisterScheme, ctx, cstr(s), cbScheme, uintptr(0), uintptr(0))
		// Свои схемы — как https: crypto.subtle, камера и прочее только для
		// защищённых адресов; fetch между своими адресами — по CORS.
		call(wkSecurityRegisterSecure, sec, cstr(s))
		call(wkSecurityRegisterCORS, sec, cstr(s))
	}
	return ctx
}

func (a *App) secondInstance(args []string) {
	if a.opts.OnSecondInstance != nil {
		a.opts.OnSecondInstance(args)
	}
}

// Run крутит цикл приложения до Quit. Только из main.
func (a *App) Run() {
	if !ffi.IsMain() {
		panic("vwebview: Run зовут с главной горутины")
	}
	if !a.stopping {
		a.running = true
		call(gtkMain)
		a.running = false
	}
	a.shutdown()
}

// Quit закрывает все окна и значки и выходит из Run.
func (a *App) Quit() { a.Dispatch(a.quitNow) }

func (a *App) quitNow() {
	a.closeAll()
	a.stop()
}

func (a *App) stop() {
	if a.stopping {
		return
	}
	a.stopping = true
	if a.running {
		call(gtkMainQuit)
	}
}

// Dispatch выполняет fn на главном потоке, не дожидаясь. false — приложение
// уже закрыто.
func (a *App) Dispatch(fn func()) bool {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return false
	}
	first := len(a.queue) == 0
	a.queue = append(a.queue, fn)
	a.mu.Unlock()
	// g_idle_add можно звать с любого потока: цикл GTK проснётся сам.
	if first {
		call(gIdleAdd, cbIdle, uintptr(0))
	}
	return true
}

func (a *App) runQueue() {
	a.mu.Lock()
	queue := a.queue
	a.queue = nil
	a.mu.Unlock()
	for _, fn := range queue {
		fn()
	}
}

// Version — версия WebKitGTK.
func (a *App) Version() string { return a.version }

// RegisterPush — пуши APNs подключены только у iOS.
func (a *App) RegisterPush() error { return domain.ErrUnsupported }

// sync выполняет fn на главном потоке и ждёт её. С самого главного — сразу.
// false — приложение закрыто, fn не выполнялась.
func (a *App) sync(fn func()) bool {
	if ffi.IsMain() {
		fn()
		return true
	}
	ran := make(chan struct{})
	if !a.Dispatch(func() { defer close(ran); fn() }) {
		return false
	}
	select {
	case <-ran:
		return true
	case <-a.done:
		return false
	}
}

// track — окно или значок, который надо закрыть при выходе. window — это
// окно: после закрытия последнего приложение выходит (если не KeepRunning).
func (a *App) track(c closer, window bool) {
	a.closers[c] = struct{}{}
	if window {
		a.windows++
	}
}

func (a *App) untrack(c closer, window bool) {
	if _, ok := a.closers[c]; !ok {
		return
	}
	delete(a.closers, c)
	if window {
		a.windows--
		if a.windows == 0 && !a.opts.KeepRunning {
			a.stop()
		}
	}
}

func (a *App) closeAll() {
	for c := range a.closers {
		c.Destroy()
	}
}

func (a *App) shutdown() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	a.mu.Unlock()
	close(a.done)

	a.closeAll()
	if a.instance != nil {
		a.instance.close()
	}
}

// WorkArea — рабочая область главного экрана без панелей. В Wayland главного
// экрана может не быть — тогда первый.
func WorkArea() domain.Rect {
	a := current
	if a == nil {
		return domain.Rect{}
	}
	var r gdkRect
	a.sync(func() {
		display := call(gdkDisplayGetDefault).R0
		if display == 0 {
			return
		}
		mon := call(gdkDisplayGetPrimaryMonitor, display).R0
		if mon == 0 {
			mon = call(gdkDisplayGetMonitor, display, 0).R0
		}
		if mon != 0 {
			call(gdkMonitorGetWorkarea, mon, unsafe.Pointer(&r))
		}
	})
	return domain.Rect{X: int(r.X), Y: int(r.Y), Width: int(r.Width), Height: int(r.Height)}
}

// russian — язык системы русский.
var russian = sync.OnceValue(func() bool {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return strings.HasPrefix(v, "ru")
		}
	}
	return false
})

func tr(ru, en string) string {
	if russian() {
		return ru
	}
	return en
}