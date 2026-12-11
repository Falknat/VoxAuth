//go:build darwin && arm64

package main

import "vwebview/platform/darwin/objc"

// systemLang — первый язык из настроек macOS и iOS («ru-RU», «en-US») для core.SetLang:
// у программ из Finder и с экрана «Домой» переменной LANG нет.
func systemLang() string {
	var code string
	objc.Pool(func() {
		if list := objc.Items(objc.Class("NSLocale").Get("preferredLanguages")); len(list) > 0 {
			code = objc.GoStr(list[0])
		}
	})
	return code
}
