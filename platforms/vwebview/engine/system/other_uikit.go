//go:build darwin && arm64 && vwvios

// Системные функции для iOS. Песочница iOS уже многого не даёт: автозапуска,
// своей схемы через LaunchServices, простоя и ожидания чужого процесса там
// нет — эти функции отвечают заглушками. Работают открытие ссылки, версия ОС
// и открытие настроек приложения; уведомления, разрешения, Protect и ключ
// устройства — общие с macOS или свои (notify_darwin.go, privacy_uikit.go,
// secret_darwin.go, devicekey_uikit.go).
package system

import (
	"strconv"
	"strings"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// OpenURL открывает ссылку системой: [UIApplication sharedApplication]
// openURL:options:completionHandler: — только на главном потоке.
func OpenURL(s string) error {
	u := objc.URL(s)
	if u == 0 {
		return domain.ErrUnsupported
	}
	objc.Main(func() {
		app := objc.Class("UIApplication").Get("sharedApplication")
		app.Send("openURL:options:completionHandler:", u, objc.New("NSDictionary").Autorelease(), nil)
	})
	return nil
}

// OpenPrivacySettings открывает настройки приложения в «Настройках» (разделов
// по возможностям там нет — ведёт на экран приложения).
func OpenPrivacySettings(string) error {
	s := objc.Const("UIApplicationOpenSettingsURLString")
	if s == 0 {
		return domain.ErrUnsupported
	}
	objc.Main(func() {
		app := objc.Class("UIApplication").Get("sharedApplication")
		app.Send("openURL:options:completionHandler:", objc.Class("NSURL").Send("URLWithString:", s),
			objc.New("NSDictionary").Autorelease(), nil)
	})
	return nil
}

// OSVersion — версия iOS из UIDevice.currentDevice.systemVersion ("17.0.1").
func OSVersion() Version {
	var v Version
	objc.Main(func() {
		s := objc.GoStr(objc.Class("UIDevice").Get("currentDevice").Get("systemVersion"))
		parts := strings.Split(s, ".")
		get := func(i int) int {
			if i < len(parts) {
				n, _ := strconv.Atoi(parts[i])
				return n
			}
			return 0
		}
		v = Version{Major: get(0), Minor: get(1), Build: get(2)}
	})
	return v
}

// Остального в песочнице iOS нет.
func Reveal(string) error                        { return domain.ErrUnsupported }
func Ask(uintptr, string, string) bool           { return false }
func SaveFile(SaveOptions) (string, bool)        { return "", false }
func AutostartEnabled(string) bool               { return false }
func SetAutostart(string, bool, ...string) error { return domain.ErrUnsupported }
func RegisterScheme(string, string) error        { return domain.ErrUnsupported }
func UnregisterScheme(string) error              { return domain.ErrUnsupported }
func IdleSeconds() int                           { return 0 }
func WaitProcess(int, uint32) bool               { return true }
