// Package vwebview — окно с системным веб-движком и мостом между страницей и Go.
//
// Только стандартная библиотека, без cgo и без DLL рядом с программой.
// Реализованы Windows (WebView2, встроен в Windows 10/11, x64 и ARM64) и macOS
// на Apple Silicon (WebKit, macOS 12+); остальные системы собираются, но New
// отвечает ErrUnsupported.
//
// Поток окон один, и это главный поток программы: пакет закрепляет его в init.
// Поэтому New и Run зовут из main. Остальные методы безопасны из любой горутины.
//
// Страница видит объект window.vwebview:
//
//	await vwebview.invoke('name', args)   // вызов Go-функции, привязанной Bind
//	vwebview.on('event', fn)              // события, отправленные Emit
//	await vwebview.paths(files)           // пути перетащенных или выбранных файлов и папок
//	vwebview.window.minimize() / maximize() / close() / drag()
//
// У окна без рамки перетаскивание — за элементы с -webkit-app-region: drag или
// атрибутом data-vwebview-drag, размер меняется за края окна.
//
// Этот файл — только вход: типы и ошибки живут в domain, механика — в core,
// привязка к системе — в platform, системные мелочи — в system.
package vwebview

import (
	"vwebview/engine/core"
	"vwebview/engine/domain"
)

type (
	App     = core.App
	Window  = core.Window
	Tray    = core.Tray
	Profile = core.Profile

	AppOptions     = core.AppOptions
	WindowOptions  = core.WindowOptions
	TrayOptions    = core.TrayOptions
	MenuItem       = core.MenuItem
	ProfileOptions = core.ProfileOptions
	ProxyRule      = core.ProxyRule

	Color      = domain.Color
	Point      = domain.Point
	Rect       = domain.Rect
	Permission = domain.Permission
	Decision   = domain.Decision
	BindFunc   = domain.BindFunc
)

const (
	PermissionUnknown            = domain.PermissionUnknown
	PermissionMicrophone         = domain.PermissionMicrophone
	PermissionCamera             = domain.PermissionCamera
	PermissionGeolocation        = domain.PermissionGeolocation
	PermissionNotifications      = domain.PermissionNotifications
	PermissionOtherSensors       = domain.PermissionOtherSensors
	PermissionClipboardRead      = domain.PermissionClipboardRead
	PermissionAutomaticDownloads = domain.PermissionAutomaticDownloads
	PermissionFileReadWrite      = domain.PermissionFileReadWrite
	PermissionAutoplay           = domain.PermissionAutoplay
	PermissionLocalFonts         = domain.PermissionLocalFonts
	PermissionMIDI               = domain.PermissionMIDI
	PermissionWindowManagement   = domain.PermissionWindowManagement
	PermissionPersistentStorage  = domain.PermissionPersistentStorage
	PermissionScreen             = domain.PermissionScreen

	DecisionDefault = domain.DecisionDefault
	DecisionAllow   = domain.DecisionAllow
	DecisionDeny    = domain.DecisionDeny

	RuntimeSetupURL = domain.RuntimeSetupURL
)

var (
	ErrUnsupported    = domain.ErrUnsupported
	ErrNoRuntime      = domain.ErrNoRuntime
	ErrAlreadyRunning = domain.ErrAlreadyRunning
	ErrClosed         = domain.ErrClosed
	ErrInvalid        = domain.ErrInvalid
)

// New поднимает приложение. Зовётся из main, до Run.
func New(opts AppOptions) (*App, error) { return core.New(opts) }

// RuntimeVersion — версия веб-движка в системе; ErrNoRuntime, если его нет.
func RuntimeVersion() (string, error) { return core.RuntimeVersion() }

// WorkArea — рабочая область главного монитора без панели задач.
func WorkArea() Rect { return core.WorkArea() }
