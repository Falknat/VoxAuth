//go:build windows

// Package webview2 — WebView2 без WebView2Loader.dll: движок ищется в реестре,
// окружение создаётся напрямую через его собственную библиотеку.
//
// Номера методов сверены с WebView2.h из пакета Microsoft.Web.WebView2.
package webview2

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"vwebview/platform/windows/com"
	"vwebview/platform/windows/w32"
)

var ErrNoRuntime = errors.New("WebView2 не установлен")

var (
	IIDEnvironmentCompleted = com.GUID("4e8a3389-c9d8-4bd2-b6b5-124fee6cc14d")
	IIDControllerCompleted  = com.GUID("6c4819f3-c9b7-4260-8127-c9f5bde7f68c")
	IIDNavigationStarting   = com.GUID("9adbe429-f36d-432b-9ddc-f8881fbd76e3")
	IIDNavigationCompleted  = com.GUID("d33a35bf-1c49-4f98-93ab-006e0533fe1c")
	IIDWebMessageReceived   = com.GUID("57213f19-00e6-49fa-8e07-898ea01ecbd2")
	IIDPermissionRequested  = com.GUID("15e1c6a3-c72a-4df3-91d7-d097fbec6bfd")
	IIDNewWindowRequested   = com.GUID("d4c185fe-c81c-4989-97af-2d3fa7ab5651")
	IIDDocumentTitleChanged = com.GUID("f5f2b923-953e-4042-9f95-f3a118e1afd4")
	IIDWebResourceRequested = com.GUID("ab00b74c-15f1-4646-80e8-e76341d25d71")
	IIDAddScriptCompleted   = com.GUID("b99369f3-9b11-47b5-bc6f-8e7895fcea17")
	IIDExecuteScriptDone    = com.GUID("49511172-cc67-4bca-9923-137112f4c4cc")
	IIDProcessFailed        = com.GUID("79e0aea4-990b-42d9-aa1d-0fcc2e5bc7f1")

	IIDController2 = com.GUID("c979903e-d4ca-4228-92eb-47ee3fa96eab")
	IIDSettings3   = com.GUID("fdb5ab74-af33-4854-84f0-0a631deb5eba")

	// ошибки сертификата сайта (ICoreWebView2_14, движок 1.0.1245+)
	IIDWebView14            = com.GUID("6daa4f10-4a90-4753-8898-77c5df534165")
	IIDServerCertificateErr = com.GUID("969b3a26-d85e-4795-8199-fef57344da22")

	IIDEnvironmentOptions = com.GUID("2fde08a8-1e9a-4766-8c05-95a9ceb9d1c5")

	IIDCapturePreviewCompleted = com.GUID("697e05e9-3d8f-45fa-96f4-8ffe1ededaf5")

	// объекты, переданные страницей вместе с сообщением (postMessageWithAdditionalObjects):
	// перетащенные или выбранные файлы и папки — с настоящими путями на диске
	IIDWebMessageReceivedArgs2 = com.GUID("06fc7ab7-c90c-4297-9389-33ca01cf6d5e")
	IIDObjectCollectionView    = com.GUID("0f36fd87-4f69-4415-98da-888f89fb9a33")
	IIDFile                    = com.GUID("f2c19559-6bc1-4583-a757-90021be9afec")
)

// ICoreWebView2Environment
const (
	EnvCreateController       = 3
	EnvCreateResourceResponse = 4
	EnvBrowserVersion         = 5
)

// ICoreWebView2Controller / Controller2
const (
	CtlPutIsVisible              = 4
	CtlPutBounds                 = 6
	CtlPutZoomFactor             = 8
	CtlMoveFocus                 = 12
	CtlNotifyParentPositionMoved = 23
	CtlClose                     = 24
	CtlCoreWebView2              = 25
	CtlPutBackground             = 27
)

// ICoreWebView2
const (
	WvSettings                = 3
	WvSource                  = 4
	WvNavigate                = 5
	WvNavigateToString        = 6
	WvAddNavigationStarting   = 7
	WvAddNavigationCompleted  = 15
	WvAddPermissionRequested  = 23
	WvAddProcessFailed        = 25
	WvAddScript               = 27
	WvExecuteScript           = 29
	WvCapturePreview          = 30
	CaptureJPEG               = 1
	WvReload                  = 31
	WvPostWebMessageAsJSON    = 32
	WvAddWebMessageReceived   = 34
	WvBrowserProcessID        = 37
	WvCanGoBack               = 38
	WvCanGoForward            = 39
	WvGoBack                  = 40
	WvGoForward               = 41
	WvAddNewWindowRequested   = 44
	WvAddDocumentTitleChanged = 46
	WvDocumentTitle           = 48
	WvOpenDevTools            = 51
	WvAddWebResourceRequested = 55
	WvAddWebResourceFilter    = 57
	WvRemoveWebResourceFilter = 58
	ResourceContextAll        = 0
	MoveFocusProgrammatic     = 0
	PermissionStateDefault    = 0
	PermissionStateAllow      = 1
	PermissionStateDeny       = 2

	// ICoreWebView2_14
	Wv14AddServerCertificateError = 106
)

// ICoreWebView2ServerCertificateErrorDetectedEventArgs, ICoreWebView2Certificate
const (
	CertErrRequestUri  = 4
	CertErrCertificate = 5
	CertErrPutAction   = 7

	CertActionAllow  = 0
	CertActionCancel = 1

	CertToPem = 9
)

// ICoreWebView2Settings / Settings3
const (
	SetPutScriptDialogs  = 8
	SetPutStatusBar      = 10
	SetPutDevTools       = 12
	SetPutContextMenus   = 14
	SetPutHostObjects    = 16
	SetPutZoomControl    = 18
	SetPutErrorPage      = 20
	SetPutAcceleratorKey = 24
)

// Аргументы событий.
const (
	NavStartUri       = 3
	NavStartPutCancel = 8

	NavDoneIsSuccess = 3

	MsgSource = 3
	MsgAsJSON = 4
	// ICoreWebView2WebMessageReceivedEventArgs2
	MsgAdditionalObjects = 6

	// ICoreWebView2ObjectCollectionView
	CollCount   = 3
	CollValueAt = 4

	// ICoreWebView2File
	FilePath = 3

	PermUri      = 3
	PermKind     = 4
	PermPutState = 7

	NewWinUri        = 3
	NewWinPutHandled = 6

	ResReqRequest     = 3
	ResReqPutResponse = 5
	ResReqDeferral    = 6

	ReqUri     = 3
	ReqMethod  = 5
	ReqContent = 7
	ReqHeaders = 9

	HeadersIterator = 8

	IterCurrent    = 3
	IterHasCurrent = 4
	IterMoveNext   = 5

	DeferralComplete = 3

	StreamRead = 3
)

// Каналы установки движка: стабильный первым. Остальные — на машинах, где
// стоит только предварительная сборка.
var channels = []string{
	"{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}",
	"{2CD8A007-E189-409D-A2C8-9AF4EF3C72AA}",
	"{0D50BFEC-CD6A-4F9A-964C-C7416E3ACB10}",
	"{65C35B14-6C1D-4122-AC46-7148CC9D6497}",
}

// Минимальная версия, с которой работает этот набор интерфейсов.
var minVersion = [4]int{86, 0, 616, 0}

const keyWow6432 = 0x0200

// Runtime — найденный движок: путь к его библиотеке и версия.
type Runtime struct {
	DLL     string
	Version string
	// Fixed — движок фиксированной версии, лежащий рядом с приложением.
	Fixed bool
}

// Find ищет движок. Каталог dir — движок фиксированной версии (распакованный
// рядом с приложением); пустой — установленный в систему.
func Find(dir string) (Runtime, error) {
	if dir != "" {
		if !filepath.IsAbs(dir) {
			if exe, err := os.Executable(); err == nil {
				dir = filepath.Join(filepath.Dir(exe), dir)
			}
		}
		dll := clientDLL(dir)
		if !exists(dll) {
			return Runtime{}, ErrNoRuntime
		}
		return Runtime{DLL: dll, Version: filepath.Base(dir), Fixed: true}, nil
	}

	for _, guid := range channels {
		for _, root := range []syscall.Handle{syscall.HKEY_CURRENT_USER, syscall.HKEY_LOCAL_MACHINE} {
			folder := regString(root, `Software\Microsoft\EdgeUpdate\ClientState\`+guid, "EBWebView")
			if folder == "" {
				continue
			}
			version := filepath.Base(folder)
			if !compatible(version) {
				continue
			}
			if dll := clientDLL(folder); exists(dll) {
				return Runtime{DLL: dll, Version: version}, nil
			}
		}
	}
	return Runtime{}, ErrNoRuntime
}

func clientDLL(folder string) string {
	arch := "x64"
	switch runtime.GOARCH {
	case "386":
		arch = "x86"
	case "arm64":
		arch = "arm64"
	}
	return filepath.Join(folder, "EBWebView", arch, "EmbeddedBrowserWebView.dll")
}

func compatible(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 4 {
		return false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		if n != minVersion[i] {
			return n > minVersion[i]
		}
	}
	return true
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func regString(root syscall.Handle, path, name string) string {
	var key syscall.Handle
	p, _ := syscall.UTF16PtrFromString(path)
	if syscall.RegOpenKeyEx(root, p, 0, syscall.KEY_READ|keyWow6432, &key) != nil {
		return ""
	}
	defer syscall.RegCloseKey(key)

	n, _ := syscall.UTF16PtrFromString(name)
	var typ, size uint32
	if syscall.RegQueryValueEx(key, n, nil, &typ, nil, &size) != nil || size == 0 {
		return ""
	}
	if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
		return ""
	}
	buf := make([]uint16, size/2+1)
	if syscall.RegQueryValueEx(key, n, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// CreateEnvironment зовёт внутреннюю точку входа движка — ту же, которую зовёт
// WebView2Loader.dll. Ответ придёт в handler через цикл сообщений. options — объект
// параметров (NewOptions) или 0.
func CreateEnvironment(rt Runtime, userDataDir string, options, handler uintptr) error {
	dll := syscall.NewLazyDLL(rt.DLL)
	proc := dll.NewProc("CreateWebViewEnvironmentWithOptionsInternal")
	if err := proc.Find(); err != nil {
		return err
	}

	var dataDir *uint16
	if userDataDir != "" {
		dataDir, _ = syscall.UTF16PtrFromString(userDataDir)
	}
	runtimeType := uintptr(0)
	if rt.Fixed {
		runtimeType = 1
	}
	hr, _, _ := proc.Call(1, runtimeType, uintptr(unsafe.Pointer(dataDir)), options, handler)
	return com.Err(hr)
}

// Options — ICoreWebView2EnvironmentOptions на Go: у него движок берёт ключи браузера своего
// окружения. Переменная WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS здесь не годится — она общая
// на процесс, а у каждого окружения ключи свои.
type Options struct {
	vtbl *optionsVtbl
	refs int32
	args string
}

type optionsVtbl struct {
	QueryInterface, AddRef, Release    uintptr
	GetArgs, PutArgs                   uintptr
	GetLanguage, PutLanguage           uintptr
	GetTargetVersion, PutTargetVersion uintptr
	GetSingleSignOn, PutSingleSignOn   uintptr
}

// targetVersion — версия SDK, под которую написаны интерфейсы (ICoreWebView2_14 — 1.0.1245).
const targetVersion = "105.0.1343.22"

var (
	optionsMu   sync.Mutex
	optionsLive = map[*Options]struct{}{}
	optionsTbl  = &optionsVtbl{
		QueryInterface:   syscall.NewCallback(optionsQuery),
		AddRef:           syscall.NewCallback(optionsAddRef),
		Release:          syscall.NewCallback(optionsRelease),
		GetArgs:          syscall.NewCallback(func(o *Options, out **uint16) uintptr { return taskStr(o.args, out) }),
		PutArgs:          syscall.NewCallback(func(*Options, uintptr) uintptr { return com.S_OK }),
		GetLanguage:      syscall.NewCallback(func(_ *Options, out **uint16) uintptr { return taskStr("", out) }),
		PutLanguage:      syscall.NewCallback(func(*Options, uintptr) uintptr { return com.S_OK }),
		GetTargetVersion: syscall.NewCallback(func(_ *Options, out **uint16) uintptr { return taskStr(targetVersion, out) }),
		PutTargetVersion: syscall.NewCallback(func(*Options, uintptr) uintptr { return com.S_OK }),
		GetSingleSignOn: syscall.NewCallback(func(_ *Options, out *int32) uintptr {
			*out = 0
			return com.S_OK
		}),
		PutSingleSignOn: syscall.NewCallback(func(*Options, uintptr) uintptr { return com.S_OK }),
	}
	iidUnknown = com.GUID("00000000-0000-0000-C000-000000000046")
)

// NewOptions — параметры с ключами args. Первая ссылка — у вызывающего (Release).
func NewOptions(args string) *Options {
	o := &Options{vtbl: optionsTbl, refs: 1, args: args}
	optionsMu.Lock()
	optionsLive[o] = struct{}{}
	optionsMu.Unlock()
	return o
}

func (o *Options) Ptr() uintptr { return uintptr(unsafe.Pointer(o)) }

func (o *Options) Release() { optionsRelease(o) }

func optionsQuery(o *Options, iid *w32.GUID, out **Options) uintptr {
	if *iid == iidUnknown || *iid == IIDEnvironmentOptions {
		*out = o
		optionsAddRef(o)
		return com.S_OK
	}
	*out = nil
	return com.E_NOINTERFACE
}

func optionsAddRef(o *Options) uintptr {
	optionsMu.Lock()
	defer optionsMu.Unlock()
	o.refs++
	return uintptr(o.refs)
}

func optionsRelease(o *Options) uintptr {
	optionsMu.Lock()
	defer optionsMu.Unlock()
	o.refs--
	if o.refs <= 0 {
		delete(optionsLive, o)
		return 0
	}
	return uintptr(o.refs)
}

// taskStr — строка, которую движок освободит сам (CoTaskMemFree).
func taskStr(s string, out **uint16) uintptr {
	u, _ := syscall.UTF16FromString(s)
	p, _, _ := w32.CoTaskMemAlloc.Call(uintptr(len(u) * 2))
	if p == 0 {
		*out = nil
		return 0x8007000E // E_OUTOFMEMORY
	}
	copy(unsafe.Slice((*uint16)(w32.Ptr(p)), len(u)), u)
	*out = (*uint16)(w32.Ptr(p))
	return com.S_OK
}
