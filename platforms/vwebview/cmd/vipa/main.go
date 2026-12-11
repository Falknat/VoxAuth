// vipa — сборка приложения iOS (.ipa) с любой системы, без Xcode и cgo.
//
//	go run vwebview/cmd/vipa -app app.json -pkg ./cmd/myapp -o build/MyApp.ipa
//
// Исполняемый файл — -bin (уже собранный darwin/arm64) или -pkg (vipa
// соберёт его сам: GOOS=darwin GOARCH=arm64 CGO_ENABLED=0). Платформа в нём
// переписывается на iOS.
//
// Подпись:
//
//	без флагов              ad-hoc: на телефон .ipa ставят программы, которые
//	                        переподписывают его (Sideloadly, AltStore, SideStore)
//	-cert c.pem -key k.pem -profile app.mobileprovision
//	                        средствами Go, с любой системы: платный аккаунт
//	                        или экспортированные с Mac сертификат и профиль —
//	                        файл ставится как есть
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"vwebview/platform/darwin/macapp"
)

type options struct {
	app, bin, pkg       string
	icon                string
	version, build, out string
	cert, key, profile  string
}

func main() {
	var o options
	flag.StringVar(&o.app, "app", "app.json", "описание приложения (см. macapp.App, раздел ios)")
	flag.StringVar(&o.bin, "bin", "", "исполняемый файл darwin/arm64")
	flag.StringVar(&o.pkg, "pkg", "", "пакет Go: собрать исполняемый файл самому")
	flag.StringVar(&o.icon, "icon", "", "квадратный PNG иконки (пусто — заглушка)")
	flag.StringVar(&o.version, "version", "0.0.1", "CFBundleShortVersionString")
	flag.StringVar(&o.build, "build", "", "CFBundleVersion (пусто — как -version)")
	flag.StringVar(&o.out, "o", "build/app.ipa", "куда писать .ipa")
	flag.StringVar(&o.cert, "cert", "", "PEM: сертификат Apple Development/Distribution (можно с цепочкой)")
	flag.StringVar(&o.key, "key", "", "PEM: закрытый ключ к -cert")
	flag.StringVar(&o.profile, "profile", "", "embedded.mobileprovision главного приложения")
	flag.Parse()

	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "vipa:", err)
		os.Exit(1)
	}
}

func run(o options) error {
	a, err := macapp.Load(o.app)
	if err != nil {
		return err
	}
	a.Version, a.Build = o.version, o.build

	binary, err := binaryOf(o.bin, o.pkg)
	if err != nil {
		return err
	}

	var sign macapp.IOSSigning
	switch {
	case o.cert != "" || o.key != "" || o.profile != "":
		if o.cert == "" || o.key == "" {
			return errors.New("-cert и -key — вместе")
		}
		id, err := macapp.LoadIdentity(o.cert, o.key)
		if err != nil {
			return err
		}
		sign.Identity = id
		fmt.Printf("подпись: %s (команда %s)\n", id, id.TeamID())
		if o.profile != "" {
			if sign.Profile, err = os.ReadFile(o.profile); err != nil {
				return err
			}
		} else {
			fmt.Println("внимание: без -profile файл поставится только через переподпись")
		}
	default:
		fmt.Println("подпись: ad-hoc (поставить через Sideloadly/AltStore)")
	}

	cfg := macapp.IOSConfig{App: a, Binary: binary, Sign: sign}
	if o.icon != "" {
		if cfg.Icon, err = os.ReadFile(o.icon); err != nil {
			return err
		}
	}
	b, err := macapp.BuildIOS(cfg)
	if err != nil {
		return err
	}
	if err := b.WriteIPA(o.out); err != nil {
		return err
	}
	fmt.Printf("ipa: %s — %s %s\n", o.out, a.ID, a.Version)
	return nil
}

func binaryOf(bin, pkg string) ([]byte, error) {
	switch {
	case bin != "" && pkg != "":
		return nil, errors.New("-bin или -pkg, не оба")
	case bin != "":
		return os.ReadFile(bin)
	case pkg != "":
		tmp, err := os.MkdirTemp("", "vipa")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		file := filepath.Join(tmp, "app")
		// GOOS=darwin + tag vwvios: собирается iOS-реализация ядра (UIKit через
		// objc), а не macOS (AppKit). GOOS оставляем darwin — тогда линкует
		// внутренний линковщик Go, без clang; платформу в Mach-O меняет PatchIOS.
		cmd := exec.Command("go", "build", "-tags", "vwvios", "-trimpath", "-ldflags=-s -w", "-o", file, pkg)
		cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("go build %s: %w", pkg, err)
		}
		return os.ReadFile(file)
	}
	return nil, errors.New("нужен -bin или -pkg")
}
