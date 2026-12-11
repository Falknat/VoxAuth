//go:build darwin && arm64 && vwvios

package system

import (
	"os"
	"path/filepath"

	"vwebview/platform/darwin/objc"
	"vwebview/platform/darwin/provision"
)

// PushEnvironment — среда APNs, в которой выдан токен App.RegisterPush:
// "development" (api.sandbox.push.apple.com) или "production"
// (api.push.apple.com). Её решает профиль подписи. Его нет в бандле только у
// App Store, а там среда всегда боевая.
func PushEnvironment() string {
	var bundle string
	objc.Pool(func() { bundle = objc.GoStr(objc.Class("NSBundle").Get("mainBundle").Get("bundlePath")) })
	data, err := os.ReadFile(filepath.Join(bundle, "embedded.mobileprovision"))
	if err != nil {
		return provision.APSProduction
	}
	p, err := provision.Parse(data)
	if err != nil || p.APSEnvironment == "" {
		return provision.APSProduction
	}
	return p.APSEnvironment
}
