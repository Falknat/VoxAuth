//go:build darwin && arm64 && vwvios

// Приложение iOS: UIApplicationMain вместо NSApplication, одно окно на весь
// экран вместо нескольких NSWindow. Весь мост window.vwebview, навигация,
// Serve и Bind/Emit — те же, что на macOS; разъём к системе здесь — UIKit и
// WKWebView, а не AppKit.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync"

	"vwebview/engine/domain"
	"vwebview/engine/system"
	"vwebview/platform/darwin/objc"
)

// Главный поток закреплён за UIKit: окно, делегаты и обратные вызовы системы —
// только там.
func init() { runtime.LockOSThread() }

// App — приложение iOS.
type App struct {
	opts    AppOptions
	version string

	mu     sync.Mutex
	queue  []func()
	closed bool
	done   chan struct{}

	// Только главный поток.
	launched bool      // UIWindow поднят: окна создаются сразу
	pending  []*Window // окна, созданные до UIWindow
	windows  []*Window
	rootVC   objc.ID
	window   objc.ID // UIWindow
}

var current *App

func loadEngine() bool {
	return objc.Framework("UIKit") != 0 && objc.Framework("WebKit") != 0
}

// RuntimeVersion — версия WebKit в системе. На iOS движок встроен, поэтому
// ErrNoRuntime здесь — только если фреймворк не загрузился.
func RuntimeVersion() (string, error) {
	if !loadEngine() {
		return "", domain.ErrNoRuntime
	}
	return engineVersion(), nil
}

func engineVersion() (v string) {
	objc.Pool(func() {
		b := objc.Class("NSBundle").Send("bundleWithIdentifier:", "com.apple.WebKit")
		if b == 0 {
			return
		}
		for _, key := range []string{"CFBundleShortVersionString", "CFBundleVersion"} {
			if s := b.Send("objectForInfoDictionaryKey:", key); s != 0 {
				v = objc.GoStr(s)
				return
			}
		}
	})
	return v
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
	a := &App{
		opts:    opts,
		version: engineVersion(),
		done:    make(chan struct{}),
	}
	current = a
	return a, nil
}

// Run запускает цикл UIKit и не возвращается: UIApplicationMain крутит его до
// конца жизни процесса. Зовётся из main.
func (a *App) Run() {
	if !objc.IsMain() {
		panic("vwebview: Run зовут с главной горутины")
	}
	defineAppDelegate()
	defineSceneDelegate()
	// UIApplicationMain(argc, argv, principalClassName=nil, delegateClassName).
	uiMain := objc.Symbol(0, "UIApplicationMain")
	if uiMain == 0 {
		panic("vwebview: нет UIApplicationMain — это не iOS")
	}
	objc.Call(uiMain, 0, 0, 0, objc.Str("VWVAppDelegate"))
	// Сюда управление не возвращается.
}

var appDelegateOnce sync.Once

// UIBackgroundFetchResult — ответ системе на тихий пуш.
const (
	uiBackgroundFetchNewData = 0
	uiBackgroundFetchNoData  = 1
)

func defineAppDelegate() {
	appDelegateOnce.Do(func() {
		objc.Define("VWVAppDelegate", "UIResponder", []string{"UIApplicationDelegate"}, []objc.Method{
			{Sel: "application:didFinishLaunchingWithOptions:", Types: "B@:@@", Fn: func(f *objc.Frame) {
				if a := current; a != nil {
					objc.Pool(a.didLaunch)
				}
				f.ReturnBool(true)
			}},
			// Ответы APNs на registerForRemoteNotifications (App.RegisterPush).
			{Sel: "application:didRegisterForRemoteNotificationsWithDeviceToken:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				if a := current; a != nil && a.opts.OnPushToken != nil {
					a.opts.OnPushToken(objc.GoBytes(f.ArgID(1)), nil)
				}
			}},
			{Sel: "application:didFailToRegisterForRemoteNotificationsWithError:", Types: "v@:@@", Fn: func(f *objc.Frame) {
				if a := current; a != nil && a.opts.OnPushToken != nil {
					reason := objc.GoStr(f.ArgID(1).Get("localizedDescription"))
					a.opts.OnPushToken(nil, errors.New("vwebview: APNs не выдал токен: "+reason))
				}
			}},
			// Тихий пуш (AppOptions.OnRemoteNotification). Обработчик завершения
			// звать обязательно: без него iOS считает приложение зависшим и
			// перестаёт будить его тихими пушами.
			{Sel: "application:didReceiveRemoteNotification:fetchCompletionHandler:", Types: "v@:@@@?", Fn: func(f *objc.Frame) {
				done := objc.ID(f.Arg(2))
				result := uiBackgroundFetchNoData
				if a := current; a != nil && a.opts.OnRemoteNotification != nil {
					a.opts.OnRemoteNotification(system.JSONOf(f.ArgID(1)))
					result = uiBackgroundFetchNewData
				}
				objc.CallBlock(done, result)
			}},
		})
	})
}

// sceneDelegateClass — делегат сцены; имя записано в Info.plist (vipa,
// UIApplicationSceneManifest).
const sceneDelegateClass = "VWVSceneDelegate"

var sceneDelegateOnce sync.Once

// defineSceneDelegate — жизнь окна через сцены. Сборки с SDK iOS 27+ без
// сцен система не запускает: UIWindow поднимается, когда она подключает сцену,
// а не в didFinishLaunching.
func defineSceneDelegate() {
	sceneDelegateOnce.Do(func() {
		objc.Define(sceneDelegateClass, "UIResponder", []string{"UIWindowSceneDelegate"}, []objc.Method{
			{Sel: "scene:willConnectToSession:options:", Types: "v@:@@@", Fn: func(f *objc.Frame) {
				scene := f.ArgID(0)
				if a := current; a != nil {
					objc.Pool(func() { a.showWindow(scene) })
				}
			}},
			{Sel: "window", Types: "@@:", Fn: func(f *objc.Frame) {
				if a := current; a != nil {
					f.ReturnID(a.window)
				}
			}},
			// окно держит App, а не делегат: UIKit сам его не назначает
			{Sel: "setWindow:", Types: "v@:@", Fn: func(*objc.Frame) {}},
		})
	})
}

// usesScenes — в Info.plist описаны сцены: окно поднимет делегат сцены.
func usesScenes() bool {
	return objc.Class("NSBundle").Get("mainBundle").Send("objectForInfoDictionaryKey:", "UIApplicationSceneManifest") != 0
}

// didLaunch — делегат уведомлений и, если сцен нет, окно.
func (a *App) didLaunch() {
	// Делегат центра уведомлений — до конца запуска: иначе нажатие, которым
	// приложение и запустили, iOS никому не отдаст.
	system.WatchNotifications(func(userInfo json.RawMessage) {
		if a.opts.OnNotification != nil {
			a.opts.OnNotification(userInfo)
		}
	})
	if !usesScenes() {
		a.showWindow(0)
	}
}

// showWindow поднимает UIWindow в сцене scene (0 — без сцен, на весь экран) и
// переносит в него отложенные окна. Сцену система может отключить в фоне и
// подключить снова: тогда тот же UIWindow с той же страницей переезжает в
// новую. На iOS окно одно: первое созданное становится корневым, остальные
// игнорируются.
func (a *App) showWindow(scene objc.ID) {
	if a.window != 0 {
		if scene != 0 {
			a.window.Send("setWindowScene:", scene)
		}
		a.window.Send("makeKeyAndVisible")
		return
	}
	if scene != 0 {
		a.window = objc.Class("UIWindow").Send("alloc").Send("initWithWindowScene:", scene)
	} else {
		bounds := objc.Class("UIScreen").Get("mainScreen").Msg("bounds").Rect()
		a.window = objc.Class("UIWindow").Send("alloc").Send("initWithFrame:", bounds)
	}
	a.rootVC = objc.New("UIViewController")
	a.window.Send("setRootViewController:", a.rootVC)
	a.window.Send("makeKeyAndVisible")
	a.launched = true
	for _, w := range a.pending {
		a.attachSafe(w)
	}
	a.pending = nil
}

// attachSafe поднимает окно и ловит Go-панику, чтобы одно окно не роняло весь
// процесс молча.
func (a *App) attachSafe(w *Window) {
	defer func() {
		if r := recover(); r != nil {
			println("vwebview: паника при создании окна:", fmt.Sprint(r))
		}
	}()
	w.attach()
}

// NewWindow создаёт окно. До UIWindow окно откладывается и поднимается в
// showWindow; после — создаётся сразу на главном потоке.
func (a *App) NewWindow(opts WindowOptions) (*Window, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, domain.ErrClosed
	}
	a.mu.Unlock()

	w := newWindow(a, opts)
	done := func() {
		if len(a.windows) > 0 {
			return // iOS: окно одно
		}
		a.windows = append(a.windows, w)
		if a.launched {
			w.attach()
		} else {
			a.pending = append(a.pending, w)
		}
	}
	if objc.IsMain() {
		objc.Pool(done)
	} else {
		a.Dispatch(done)
	}
	return w, nil
}

// Quit на iOS не завершает процесс штатно (система сама управляет жизнью
// приложения): закрывает окна и будит ожидающих.
func (a *App) Quit() { a.Dispatch(func() { a.shutdown() }) }

// Dispatch выполняет fn на главном потоке.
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
		objc.Pool(fn)
	}
}

// Version — версия WebKit.
func (a *App) Version() string { return a.version }

// RegisterPush регистрирует устройство в APNs. Токен (или отказ) придёт в
// AppOptions.OnPushToken. Для этого подписи нужно право push (aps-environment
// в профиле), а показывать пуши человек разрешает отдельно —
// system.RequestNotifications.
func (a *App) RegisterPush() error {
	if !a.Dispatch(func() {
		objc.Class("UIApplication").Get("sharedApplication").Send("registerForRemoteNotifications")
	}) {
		return domain.ErrClosed
	}
	return nil
}

// sync выполняет fn на главном потоке и ждёт. С самого главного — сразу.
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

func (a *App) shutdown() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	a.mu.Unlock()
	close(a.done)
}

// NewTray — на iOS значков в области уведомлений нет.
func (a *App) NewTray(TrayOptions) (*Tray, error) { return nil, domain.ErrUnsupported }

// Tray — заглушка: на iOS трея нет.
type Tray struct{}

func (t *Tray) SetIcon(image.Image) {}
func (t *Tray) SetTooltip(string)   {}
func (t *Tray) SetMenu([]MenuItem)  {}
func (t *Tray) Remove()             {}
func (t *Tray) Destroy()            {}

// WorkArea — весь экран (панели задач на iOS нет).
func WorkArea() domain.Rect {
	var r domain.Rect
	objc.Main(func() {
		b := objc.Class("UIScreen").Get("mainScreen").Msg("bounds").Rect()
		r = domain.Rect{X: int(b.Origin.X), Y: int(b.Origin.Y), Width: int(b.Size.Width), Height: int(b.Size.Height)}
	})
	return r
}
