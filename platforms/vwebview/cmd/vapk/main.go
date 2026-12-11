// vapk — сборка и подпись APK любого приложения на прокладке vwebview.
//
//	go run vwebview/cmd/vapk -app app.json -icon icon.png -script app.js \
//	    -code 10 -name 0.0.10 -keystore keystore -format both -o app.apk
//
// -format apk (по умолчанию), aab или both. При both рядом с app.apk пишется app.aab.
// -lib arm64-v8a/libapp.so=путь — нативный файл, флаг повторяется.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"vwebview/platform/android/apk"
)

// libFlags — повторяемый -lib <abi>/<имя>=<путь>.
type libFlags map[string]string

func (l libFlags) String() string { return "" }

func (l libFlags) Set(v string) error {
	name, path, ok := strings.Cut(v, "=")
	if !ok || name == "" || path == "" {
		return fmt.Errorf("нужно <abi>/lib*.so=<путь>, а не %q", v)
	}
	l[name] = path
	return nil
}

func main() {
	appPath := flag.String("app", "app.json", "описание приложения (см. apk.App)")
	iconPath := flag.String("icon", "icon.png", "квадратный PNG — иконка приложения")
	notifyPath := flag.String("notify", "", "белый PNG — значок уведомлений (необязательно)")
	scriptPath := flag.String("script", "", "скрипт приложения для страницы (необязательно)")
	splashPath := flag.String("splash", "", "заставка html (необязательно)")
	code := flag.Int("code", 1, "versionCode — целое, растёт с каждой сборкой")
	name := flag.String("name", "0.0.1", "versionName — для человека")
	keystore := flag.String("keystore", "keystore", "каталог с release.key.pem и release.cert.pem")
	out := flag.String("o", "app.apk", "куда писать APK")
	format := flag.String("format", "apk", "apk, aab или both")
	libs := libFlags{}
	flag.Var(libs, "lib", "нативный файл <abi>/lib*.so=<путь> (повторяется)")
	flag.Parse()

	a, err := apk.Load(*appPath)
	if err == nil {
		a.VersionCode, a.Version = *code, *name
		err = build(a, *iconPath, *notifyPath, *scriptPath, *splashPath, *keystore, *out, *format, libs)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "vapk:", err)
		os.Exit(1)
	}
	fmt.Printf("%s: %s — %s %s (%d)\n", *format, *out, a.ID, a.Version, a.VersionCode)
}

func build(a apk.App, icon, notify, script, splash, keystore, out, format string, libs libFlags) error {
	cfg := apk.Config{App: a, KeystoreDir: keystore, Out: out, Format: format}
	var err error
	if cfg.Icon, err = os.ReadFile(icon); err != nil {
		return err
	}
	for path, dst := range map[string]*[]byte{notify: &cfg.NotifyIcon, script: &cfg.Script, splash: &cfg.Splash} {
		if path == "" {
			continue
		}
		if *dst, err = os.ReadFile(path); err != nil {
			return err
		}
	}
	if len(libs) > 0 {
		cfg.Libs = map[string][]byte{}
		for name, path := range libs {
			if cfg.Libs[name], err = os.ReadFile(path); err != nil {
				return err
			}
		}
	}
	return apk.Build(cfg)
}
