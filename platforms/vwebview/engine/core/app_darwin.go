//go:build darwin && arm64 && !vwvios

package core

import (
	"runtime"
	"strings"
	"sync"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// AppKit живёт на главном потоке: окна, меню и делегаты — только там. Он же
// принимает обратные вызовы системы, поэтому закреплён навсегда.
func init() { runtime.LockOSThread() }

// App — приложение: NSApplication, его делегат и очередь Dispatch.
type App struct {
	opts     AppOptions
	ns       objc.ID
	delegate objc.ID
	version  string

	mu     sync.Mutex
	queue  []func()
	closed bool
	done   chan struct{}

	// Только главный поток.
	closers  map[closer]struct{}
	windows  int
	running  bool
	stopping bool
	powerOff bool

	instance *instance
}

var current *App

// loadEngine загружает AppKit и WebKit: без них окон нет.
func loadEngine() bool {
	return objc.Framework("AppKit") != 0 && objc.Framework("WebKit") != 0
}

func engineVersion() (v string) {
	objc.Pool(func() {
		b := objc.Class("NSBundle").Send("bundleWithIdentifier:", "com.apple.WebKit")
		for _, key := range []string{"CFBundleShortVersionString", "CFBundleVersion"} {
			if s := b.Send("objectForInfoDictionaryKey:", key); s != 0 {
				v = objc.GoStr(s)
				return
			}
		}
	})
	return v
}

// RuntimeVersion — версия WebKit. Он часть системы, ErrNoRuntime здесь —
// только если фреймворк не загрузился.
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
	if !objc.IsMain() {
		panic("vwebview: New зовут с главной горутины")
	}
	if !loadEngine() {
		return nil, domain.ErrNoRuntime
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
	objc.Pool(a.setup)
	if inst != nil {
		inst.serve(func(args []string) {
			a.Dispatch(func() { a.secondInstance(args) })
		})
	}
	return a, nil
}

func (a *App) setup() {
	defineAppClass()
	a.ns = objc.Class("NSApplication").Get("sharedApplication")
	// LSUIElement в Info.plist — приложение из строки меню, без Dock.
	policy := 0 // NSApplicationActivationPolicyRegular
	if v := objc.Class("NSBundle").Get("mainBundle").Send("objectForInfoDictionaryKey:", "LSUIElement"); v != 0 && v.Bool("boolValue") {
		policy = 1 // NSApplicationActivationPolicyAccessory
	}
	a.ns.Send("setActivationPolicy:", policy)
	a.delegate = appDelegateClass.Get("new")
	a.ns.Send("setDelegate:", a.delegate)
	// Вкладки окон AppKit добавил бы в меню «Окно» сам — у приложения их нет.
	objc.Class("NSWindow").Send("setAllowsAutomaticWindowTabbing:", false)

	center := objc.Class("NSWorkspace").Get("sharedWorkspace").Get("notificationCenter")
	center.Send("addObserver:selector:name:object:", a.delegate, objc.Sel("vwvPowerOff:"),
		objc.Const("NSWorkspaceWillPowerOffNotification"), nil)

	a.ns.Send("setMainMenu:", a.mainMenu())
}

var (
	appClassOnce     sync.Once
	appDelegateClass objc.ID
)

func defineAppClass() {
	appClassOnce.Do(func() {
		appDelegateClass = objc.Define("VWVAppDelegate", "NSObject", []string{"NSApplicationDelegate"}, []objc.Method{
			// Cmd+Q и «Завершить» в Dock: как Quit — Run возвращается, main
			// доделывает своё. При выключении и выходе из системы — сразу.
			{Sel: "applicationShouldTerminate:", Types: "Q@:@", Fn: func(f *objc.Frame) {
				a := current
				if a == nil || a.powerOff {
					f.Return(1) // NSTerminateNow
					return
				}
				a.quitNow()
				f.Return(0) // NSTerminateCancel
			}},
			// Щелчок по значку в Dock у запущенного приложения — то же, что
			// повторный запуск в Windows.
			{Sel: "applicationShouldHandleReopen:hasVisibleWindows:", Types: "B@:@B", Fn: func(f *objc.Frame) {
				if a := current; a != nil {
					a.secondInstance([]string{})
				}
				f.ReturnBool(true)
			}},
			// Своя схема ссылок и файлы, открытые приложением: macOS отдаёт их
			// запущенному экземпляру, а не новому процессу.
			{Sel: "application:openURLs:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				a := current
				if a == nil {
					return
				}
				var args []string
				for _, u := range objc.Items(f.ArgID(1)) {
					if u.Bool("isFileURL") {
						args = append(args, objc.GoStr(u.Get("path")))
					} else {
						args = append(args, objc.GoURL(u))
					}
				}
				a.secondInstance(args)
			}},
			{Sel: "applicationSupportsSecureRestorableState:", Types: "B@:@", Fn: func(f *objc.Frame) {
				f.ReturnBool(true)
			}},
			{Sel: "vwvPowerOff:", Types: "v@:@", Fn: func(*objc.Frame) {
				if a := current; a != nil {
					a.powerOff = true
				}
			}},
		})
	})
}

func (a *App) secondInstance(args []string) {
	if a.opts.OnSecondInstance != nil {
		a.opts.OnSecondInstance(args)
	}
}

// Run крутит цикл приложения до Quit. Только из main.
func (a *App) Run() {
	if !objc.IsMain() {
		panic("vwebview: Run зовут с главной горутины")
	}
	if !a.stopping {
		a.running = true
		a.ns.Send("run")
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

// stop останавливает цикл. Он проверяет флаг только после очередного события,
// поэтому следом идёт пустое событие.
func (a *App) stop() {
	if a.stopping {
		return
	}
	a.stopping = true
	if !a.running {
		return
	}
	objc.Pool(func() {
		a.ns.Send("stop:", nil)
		ev := objc.Class("NSEvent").Send(
			"otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:",
			15, objc.Point{}, 0, 0.0, 0, nil, 0, 0, 0) // NSEventTypeApplicationDefined
		a.ns.Send("postEvent:atStart:", ev, true)
	})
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
	if first {
		objc.Async(a.runQueue)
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

// Version — версия WebKit.
func (a *App) Version() string { return a.version }

// RegisterPush — пуши APNs подключены только у iOS.
func (a *App) RegisterPush() error { return domain.ErrUnsupported }

// sync выполняет fn на главном потоке и ждёт её. С самого главного — сразу.
// false — приложение закрыто, fn не выполнялась.
func (a *App) sync(fn func()) bool {
	if objc.IsMain() {
		objc.Pool(fn)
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

	objc.Pool(a.closeAll)
	if a.instance != nil {
		a.instance.close()
	}
}

// --- Меню. ---

const (
	modShift   = 1 << 17
	modControl = 1 << 18
	modOption  = 1 << 19
	modCommand = 1 << 20
)

// russian — первым в настройках системы стоит русский язык.
var russian = sync.OnceValue(func() (ru bool) {
	objc.Pool(func() {
		langs := objc.Items(objc.Class("NSLocale").Get("preferredLanguages"))
		ru = len(langs) > 0 && strings.HasPrefix(objc.GoStr(langs[0]), "ru")
	})
	return ru
})

func tr(ru, en string) string {
	if russian() {
		return ru
	}
	return en
}

// appName — имя приложения: из Info.plist бандла или имя процесса.
func appName() string {
	if s := objc.Class("NSBundle").Get("mainBundle").Send("objectForInfoDictionaryKey:", "CFBundleName"); s != 0 {
		if name := objc.GoStr(s); name != "" {
			return name
		}
	}
	return objc.GoStr(objc.Class("NSProcessInfo").Get("processInfo").Get("processName"))
}

func newMenu(title string) objc.ID {
	return objc.Class("NSMenu").Send("alloc").Send("initWithTitle:", title).Autorelease()
}

func addMenuItem(menu objc.ID, title, action, key string, mods int) objc.ID {
	var sel objc.SEL
	if action != "" {
		sel = objc.Sel(action)
	}
	item := menu.Send("addItemWithTitle:action:keyEquivalent:", title, sel, key)
	if mods != 0 {
		item.Send("setKeyEquivalentModifierMask:", mods)
	}
	return item
}

func addSubmenu(bar, menu objc.ID) {
	item := bar.Send("addItemWithTitle:action:keyEquivalent:", menu.Get("title"), objc.SEL(0), "")
	item.Send("setSubmenu:", menu)
}

func addSeparator(menu objc.ID) {
	menu.Send("addItem:", objc.Class("NSMenuItem").Get("separatorItem"))
}

// mainMenu — строка меню. Без «Правки» в WebView не работают Cmd+C, Cmd+V и
// остальные сочетания: AppKit ищет их в меню.
func (a *App) mainMenu() objc.ID {
	name := appName()
	bar := newMenu("")

	app := newMenu(name)
	addMenuItem(app, tr("О программе «", "About ")+name+tr("»", ""), "orderFrontStandardAboutPanel:", "", 0)
	addSeparator(app)
	addMenuItem(app, tr("Скрыть «", "Hide ")+name+tr("»", ""), "hide:", "h", 0)
	addMenuItem(app, tr("Скрыть остальные", "Hide Others"), "hideOtherApplications:", "h", modOption|modCommand)
	addMenuItem(app, tr("Показать все", "Show All"), "unhideAllApplications:", "", 0)
	addSeparator(app)
	addMenuItem(app, tr("Завершить «", "Quit ")+name+tr("»", ""), "terminate:", "q", 0)
	addSubmenu(bar, app)

	edit := newMenu(tr("Правка", "Edit"))
	addMenuItem(edit, tr("Отменить", "Undo"), "undo:", "z", 0)
	addMenuItem(edit, tr("Повторить", "Redo"), "redo:", "Z", 0)
	addSeparator(edit)
	addMenuItem(edit, tr("Вырезать", "Cut"), "cut:", "x", 0)
	addMenuItem(edit, tr("Скопировать", "Copy"), "copy:", "c", 0)
	addMenuItem(edit, tr("Вставить", "Paste"), "paste:", "v", 0)
	addMenuItem(edit, tr("Выбрать все", "Select All"), "selectAll:", "a", 0)
	addSubmenu(bar, edit)

	win := newMenu(tr("Окно", "Window"))
	addMenuItem(win, tr("Свернуть", "Minimize"), "performMiniaturize:", "m", 0)
	addMenuItem(win, tr("Изменить масштаб", "Zoom"), "performZoom:", "", 0)
	addSeparator(win)
	addMenuItem(win, tr("Закрыть", "Close"), "performClose:", "w", 0)
	addSubmenu(bar, win)
	a.ns.Send("setWindowsMenu:", win)
	return bar
}
