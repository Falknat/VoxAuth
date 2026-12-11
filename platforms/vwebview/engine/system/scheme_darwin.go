//go:build darwin && arm64 && !vwvios

package system

import (
	"errors"
	"strings"

	"vwebview/platform/darwin/objc"
)

// Схемы ссылок macOS берёт из Info.plist бандла (CFBundleURLTypes — их пишет
// cmd/vapp -scheme), а не из реестра. RegisterScheme только делает бандл
// обработчиком схемы по умолчанию. Ссылки приходят запущенному экземпляру —
// в AppOptions.OnSecondInstance.

var errNoBundleScheme = errors.New("system: схему объявляет Info.plist бандла .app (cmd/vapp -scheme)")

// RegisterScheme делает это приложение обработчиком схемы. Уже назначенное
// не трогает. description в macOS не нужен: подпись берётся из бандла.
func RegisterScheme(scheme, description string) (err error) {
	objc.Pool(func() { err = registerScheme(strings.ToLower(scheme)) })
	return err
}

func registerScheme(scheme string) error {
	bundle := objc.Class("NSBundle").Get("mainBundle")
	id := objc.GoStr(bundle.Get("bundleIdentifier"))
	if id == "" || !declaresScheme(bundle, scheme) {
		return errNoBundleScheme
	}
	lib := objc.Framework("CoreServices")
	copyHandler := objc.Symbol(lib, "LSCopyDefaultHandlerForURLScheme")
	setHandler := objc.Symbol(lib, "LSSetDefaultHandlerForURLScheme")
	register := objc.Symbol(lib, "LSRegisterURL")
	if copyHandler == 0 || setHandler == 0 || register == 0 {
		return errNoBundleScheme
	}
	if cur := objc.ID(objc.Call(copyHandler, objc.Str(scheme)).R0); cur != 0 {
		same := strings.EqualFold(objc.GoStr(cur), id)
		cur.Release()
		if same {
			return nil
		}
	}
	objc.Call(register, bundle.Get("bundleURL"), true)
	if st := int32(uint32(objc.Call(setHandler, objc.Str(scheme), objc.Str(id)).R0)); st != 0 {
		return errors.New("system: LaunchServices не назначил обработчик схемы")
	}
	return nil
}

func declaresScheme(bundle objc.ID, scheme string) bool {
	types := bundle.Send("objectForInfoDictionaryKey:", "CFBundleURLTypes")
	for _, t := range objc.Items(types) {
		for _, s := range objc.Items(t.Send("objectForKey:", "CFBundleURLSchemes")) {
			if strings.EqualFold(objc.GoStr(s), scheme) {
				return true
			}
		}
	}
	return false
}

// UnregisterScheme в macOS ничего не делает: схема объявлена в Info.plist и
// уходит вместе с приложением.
func UnregisterScheme(string) error { return nil }
