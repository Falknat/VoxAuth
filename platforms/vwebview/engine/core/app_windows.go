//go:build windows

package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"vwebview/engine/domain"
	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
	"vwebview/platform/windows/webview2"
)

// Окна живут на главном потоке программы: WebView2 и оконные сообщения
// привязаны к потоку, на котором их создали.
func init() { runtime.LockOSThread() }

const (
	msgDispatch = w32.WM_APP + 1
	// Сообщение служебного окна от значков трея: wParam — номер значка,
	// lParam — событие мыши.
	msgTray = w32.WM_APP + 2

	// Метка WM_COPYDATA от второго экземпляра.
	copyDataArgs = 0x76777631
)

var (
	iidTaskbarList3 = com.GUID("ea1afb91-9e28-4b86-90e9-9e9f8a5eefaf")
	clsidTaskbar    = com.GUID("56fdf344-fd6d-11d0-958a-006097c9a090")
)

// App — приложение: поток окон, движок и служебное окно.
type App struct {
	opts    AppOptions
	tid     uint32
	hwnd    uintptr
	env     *com.Object
	runtime webview2.Runtime

	mu     sync.Mutex
	queue  []func()
	closed bool
	done   chan struct{}

	closers    map[closer]struct{}
	windows    int
	trays      map[uint32]*Tray
	trayID     uint32
	taskbarMsg uint32
	taskbar    *com.Object
}

var current *App

// RuntimeVersion — версия веб-движка в системе. Проверка до New: сказать
// человеку, что движка нет, можно только системным окном.
func RuntimeVersion() (string, error) {
	rt, err := webview2.Find("")
	if err != nil {
		return "", domain.ErrNoRuntime
	}
	return rt.Version, nil
}

// New поднимает приложение. Зовётся из main, до Run.
func New(opts AppOptions) (*App, error) {
	if current != nil {
		return nil, domain.ErrAppExists
	}

	if opts.ID != "" {
		primary, err := claimInstance(opts.ID)
		if err != nil {
			return nil, err
		}
		if !primary {
			return nil, domain.ErrAlreadyRunning
		}
	}

	rt, err := webview2.Find(opts.RuntimeDir)
	if err != nil {
		return nil, domain.ErrNoRuntime
	}

	w32.SetProcessDpiAwarenessContext.Call(w32.DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2)
	w32.CoInitializeEx.Call(0, w32.COINIT_APARTMENTTHREADED)

	a := &App{
		opts:    opts,
		tid:     w32.ThreadID(),
		runtime: rt,
		done:    make(chan struct{}),
		closers: map[closer]struct{}{},
		trays:   map[uint32]*Tray{},
	}
	current = a

	if err := a.createHost(); err != nil {
		current = nil
		return nil, err
	}
	if err := a.createEnvironment(); err != nil {
		w32.DestroyWindow.Call(a.hwnd)
		current = nil
		return nil, err
	}
	return a, nil
}

// Run крутит цикл сообщений до Quit. Только из main.
func (a *App) Run() {
	if w32.ThreadID() != a.tid {
		panic("vwebview: Run зовут с главной горутины")
	}
	var m w32.MSG
	for {
		r, _, _ := w32.GetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		w32.TranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		w32.DispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	a.shutdown()
}

// Quit закрывает все окна и значки и выходит из Run.
func (a *App) Quit() {
	a.Dispatch(func() {
		a.closeAll()
		w32.PostQuitMessage.Call(0)
	})
}

// Dispatch выполняет fn на потоке окон, не дожидаясь. false — приложение уже
// закрыто.
func (a *App) Dispatch(fn func()) bool {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return false
	}
	a.queue = append(a.queue, fn)
	a.mu.Unlock()
	w32.PostMessageW.Call(a.hwnd, msgDispatch, 0, 0)
	return true
}

// Version — версия веб-движка.
func (a *App) Version() string { return a.runtime.Version }

// RegisterPush — пуши APNs есть только у iOS.
func (a *App) RegisterPush() error { return domain.ErrUnsupported }

// sync выполняет fn на потоке окон и ждёт её. С самого потока окон — сразу.
// false — приложение закрыто, fn не выполнялась.
func (a *App) sync(fn func()) bool {
	if w32.ThreadID() == a.tid {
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

// pump крутит сообщения, пока не выполнится условие. Нужен там, где движок
// отвечает асинхронно, а вызывающему нужен результат сразу.
func (a *App) pump(done func() bool) error {
	var m w32.MSG
	for !done() {
		r, _, _ := w32.GetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			// Выход попросили посреди ожидания: возвращаем его циклу Run.
			w32.PostQuitMessage.Call(m.WParam)
			return domain.ErrClosed
		}
		w32.TranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		w32.DispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

// track — окно или значок, который надо закрыть при выходе. window — это
// окно: после закрытия последнего приложение выходит (если не KeepRunning).
func (a *App) track(c closer, window bool) {
	a.closers[c] = struct{}{}
	if window {
		a.windows++
	}
}

// untrack — окно или значок закрыт сам.
func (a *App) untrack(c closer, window bool) {
	if _, ok := a.closers[c]; !ok {
		return
	}
	delete(a.closers, c)
	if window {
		a.windows--
		if a.windows == 0 && !a.opts.KeepRunning {
			w32.PostQuitMessage.Call(0)
		}
	}
}

// taskbarList — ITaskbarList3 для значков поверх кнопки на панели задач.
func (a *App) taskbarList() *com.Object {
	if a.taskbar != nil {
		return a.taskbar
	}
	var tb *com.Object
	hr, _, _ := w32.CoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidTaskbar)), 0, w32.CLSCTX_INPROC_SERVER,
		uintptr(unsafe.Pointer(&iidTaskbarList3)), uintptr(unsafe.Pointer(&tb)))
	if com.Failed(hr) || tb == nil {
		return nil
	}
	tb.Call(3) // HrInit
	a.taskbar = tb
	return tb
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
	a.taskbar.Release()
	a.taskbar = nil
	a.env.Release()
	a.env = nil
	w32.DestroyWindow.Call(a.hwnd)
}

func hostClassFor(id string) string { return "vwebview.host." + id }

func (a *App) hostClass() string {
	if a.opts.ID != "" {
		return hostClassFor(a.opts.ID)
	}
	return "vwebview.host." + strconv.Itoa(os.Getpid())
}

// createHost — скрытое окно верхнего уровня: очередь Dispatch, трей,
// сообщения второго экземпляра. Не «только для сообщений»: меню трея требует
// окна, которое может стать активным.
func (a *App) createHost() error {
	instance, _, _ := w32.GetModuleHandleW.Call(0)
	cls := w32.Str(a.hostClass())
	wc := w32.WNDCLASSEXW{
		WndProc:   syscall.NewCallback(hostProc),
		Instance:  instance,
		ClassName: cls,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := w32.RegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return err
	}

	hwnd, _, err := w32.CreateWindowExW.Call(
		w32.WS_EX_TOOLWINDOW, uintptr(unsafe.Pointer(cls)), 0, w32.WS_POPUP,
		0, 0, 0, 0, 0, 0, instance, 0,
	)
	if hwnd == 0 {
		return err
	}
	a.hwnd = hwnd

	r, _, _ := w32.RegisterWindowMessageW.Call(uintptr(unsafe.Pointer(w32.Str("TaskbarCreated"))))
	a.taskbarMsg = uint32(r)
	return nil
}

func hostProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	a := current
	if a == nil || hwnd != a.hwnd {
		r, _, _ := w32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
		return r
	}
	switch {
	case msg == msgDispatch:
		a.runQueue()
		return 0
	case msg == msgTray:
		if t := a.trays[uint32(wparam)]; t != nil {
			t.handle(uint32(lparam))
		}
		return 0
	case msg == w32.WM_COPYDATA:
		cds := (*w32.COPYDATASTRUCT)(w32.Ptr(lparam))
		if cds.Data != copyDataArgs {
			return 0
		}
		raw := unsafe.Slice((*byte)(w32.Ptr(cds.Ptr)), cds.Size)
		var args []string
		if json.Unmarshal(raw, &args) == nil && a.opts.OnSecondInstance != nil {
			a.opts.OnSecondInstance(args)
		}
		return 1
	case a.taskbarMsg != 0 && uint32(msg) == a.taskbarMsg:
		// Проводник перезапустился — значки трея пропали вместе с ним.
		for _, t := range a.trays {
			t.add()
		}
		return 0
	}
	r, _, _ := w32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

func (a *App) createEnvironment() error {
	dir := a.opts.DataDir
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			base = os.TempDir()
		}
		name := a.opts.ID
		if name == "" {
			exe, _ := os.Executable()
			name = strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
		}
		dir = filepath.Join(base, name, "WebView2")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if a.opts.BrowserArgs != "" {
		os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", a.opts.BrowserArgs)
	}
	env, err := a.newEnvironment(dir, 0)
	if err != nil {
		return err
	}
	a.env = env
	return nil
}

// newEnvironment — окружение WebView2 с папкой dir и параметрами options (0 — без них).
// Только поток окон: ответ движка приходит через цикл сообщений.
func (a *App) newEnvironment(dir string, options uintptr) (*com.Object, error) {
	var (
		finished bool
		result   error
		out      *com.Object
	)
	handler := com.NewHandler(webview2.IIDEnvironmentCompleted, func(hr uintptr, env unsafe.Pointer) uintptr {
		finished = true
		if com.Failed(hr) || env == nil {
			result = com.Err(hr)
			if result == nil {
				result = domain.ErrNoRuntime
			}
			return 0
		}
		out = (*com.Object)(env)
		out.AddRef()
		return 0
	})
	defer handler.Release()

	if err := webview2.CreateEnvironment(a.runtime, dir, options, handler.Ptr()); err != nil {
		return nil, err
	}
	if err := a.pump(func() bool { return finished }); err != nil {
		return nil, err
	}
	return out, result
}

// claimInstance — единственный экземпляр. Второй отдаёт свои аргументы первому.
func claimInstance(id string) (bool, error) {
	name := w32.Str(`Local\vwebview.` + id)
	h, _, err := w32.CreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return false, err
	}
	if errno, ok := err.(syscall.Errno); !ok || errno != w32.ERROR_ALREADY_EXISTS {
		return true, nil
	}
	syscall.CloseHandle(syscall.Handle(h))

	payload, _ := json.Marshal(os.Args[1:])
	cls := w32.Str(hostClassFor(id))
	// Первый экземпляр может ещё подниматься: его окна пока нет.
	for i := 0; i < 30; i++ {
		hwnd, _, _ := w32.FindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
		if hwnd != 0 {
			var pid uint32
			w32.GetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			w32.AllowSetForegroundWindow.Call(uintptr(pid))
			cds := w32.COPYDATASTRUCT{Data: copyDataArgs, Size: uint32(len(payload))}
			if len(payload) > 0 {
				cds.Ptr = uintptr(unsafe.Pointer(&payload[0]))
			}
			var res uintptr
			w32.SendMessageTimeoutW.Call(hwnd, w32.WM_COPYDATA, 0, uintptr(unsafe.Pointer(&cds)),
				w32.SMTO_ABORTIFHUNG, 5000, uintptr(unsafe.Pointer(&res)))
			return false, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false, nil
}
