// vapp — сборка и подпись приложения macOS (.app) с любой системы.
//
//	go run vwebview/cmd/vapp -app app.json -icon icon.png -pkg ./cmd/myapp \
//	    -version 1.2.3 -build 7 -o build -zip build/MyApp.zip
//
// Исполняемый файл — -bin (уже собранный darwin/arm64) или -pkg (vapp
// соберёт его сам: GOOS=darwin GOARCH=arm64 CGO_ENABLED=0).
//
// Подпись:
//
//	без флагов              ad-hoc: свой Mac и те, кто снимет карантин
//	-cert c.pem -key k.pem  Developer ID средствами Go, с любой системы:
//	                        hardened runtime и метка времени Apple
//	-identity "Developer ID Application: …"
//	                        системный codesign из связки ключей (только macOS)
//	-notarize профиль       после подписи: notarytool и stapler (только macOS;
//	                        профиль — xcrun notarytool store-credentials)
//
// На Windows у файлов нет признака исполняемости: на Mac переносите zip.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"vwebview/platform/darwin/macapp"
)

// resFlags — повторяемый -res <путь в Resources>=<файл>.
type resFlags map[string]string

func (r resFlags) String() string { return "" }

func (r resFlags) Set(v string) error {
	name, file, ok := strings.Cut(v, "=")
	if !ok || name == "" || file == "" {
		return fmt.Errorf("нужно <путь в Resources>=<файл>, а не %q", v)
	}
	r[name] = file
	return nil
}

type options struct {
	app, bin, pkg, icon        string
	version, build             string
	out, zip                   string
	cert, key, identity, tsa   string
	notarize, entitlementsFile string
	res                        resFlags
}

func main() {
	var o options
	o.res = resFlags{}
	flag.StringVar(&o.app, "app", "app.json", "описание приложения (см. macapp.App)")
	flag.StringVar(&o.bin, "bin", "", "исполняемый файл darwin/arm64")
	flag.StringVar(&o.pkg, "pkg", "", "пакет Go: собрать исполняемый файл самому")
	flag.StringVar(&o.icon, "icon", "icon.png", "квадратный PNG, лучше 1024×1024 (пусто — без иконки)")
	flag.StringVar(&o.version, "version", "0.0.1", "CFBundleShortVersionString — для человека")
	flag.StringVar(&o.build, "build", "", "CFBundleVersion — растёт с каждой сборкой (пусто — как -version)")
	flag.StringVar(&o.out, "o", "build", "каталог, куда писать <name>.app")
	flag.StringVar(&o.zip, "zip", "", "ещё и zip с бандлом (с правами unix)")
	flag.StringVar(&o.cert, "cert", "", "PEM: сертификат Developer ID Application (можно с цепочкой)")
	flag.StringVar(&o.key, "key", "", "PEM: закрытый ключ к -cert")
	flag.StringVar(&o.identity, "identity", "", "подписать системным codesign этим сертификатом из связки ключей")
	flag.StringVar(&o.tsa, "timestamp", "", "служба меток времени для -cert; none — без метки")
	flag.StringVar(&o.notarize, "notarize", "", "профиль notarytool: нотаризовать и прикрепить билет")
	flag.StringVar(&o.entitlementsFile, "entitlements", "", "свои entitlements (plist) для -identity вместо собранных из app.json")
	flag.Var(o.res, "res", "файл в Contents/Resources: <путь>=<файл> (повторяется)")
	flag.Parse()

	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "vapp:", err)
		os.Exit(1)
	}
}

func run(o options) error {
	a, err := macapp.Load(o.app)
	if err != nil {
		return err
	}
	a.Version, a.Build = o.version, o.build

	cfg := macapp.Config{App: a, Resources: map[string][]byte{}}
	if cfg.Binary, err = binary(o); err != nil {
		return err
	}
	if o.icon != "" {
		if cfg.Icon, err = os.ReadFile(o.icon); err != nil {
			return err
		}
	}
	for name, file := range o.res {
		if cfg.Resources[name], err = os.ReadFile(file); err != nil {
			return err
		}
	}

	switch {
	case o.cert != "" || o.key != "":
		if o.cert == "" || o.key == "" || o.identity != "" {
			return errors.New("-cert и -key — вместе и без -identity")
		}
		id, err := macapp.LoadIdentity(o.cert, o.key)
		if err != nil {
			return err
		}
		cfg.Sign = macapp.Signing{Identity: id, Timestamp: o.tsa}
		fmt.Printf("подпись: %s (команда %s)\n", id, id.TeamID())
	case o.identity != "":
		fmt.Println("подпись: codesign —", o.identity)
	default:
		fmt.Println("подпись: ad-hoc")
	}

	b, err := macapp.Build(cfg)
	if err != nil {
		return err
	}
	dir, err := b.WriteDir(o.out)
	if err != nil {
		return err
	}

	if o.identity != "" {
		if err := codesign(dir, o, a); err != nil {
			return err
		}
	}
	if o.zip != "" {
		if err := writeZip(b, dir, o); err != nil {
			return err
		}
	}
	if o.notarize != "" {
		if err := notarize(dir, o); err != nil {
			return err
		}
	}
	fmt.Printf("app: %s — %s %s\n", dir, a.ID, a.Version)
	if o.zip != "" {
		fmt.Println("zip:", o.zip)
	}
	return nil
}

func binary(o options) ([]byte, error) {
	switch {
	case o.bin != "" && o.pkg != "":
		return nil, errors.New("-bin или -pkg, не оба")
	case o.bin != "":
		return os.ReadFile(o.bin)
	case o.pkg != "":
		tmp, err := os.MkdirTemp("", "vapp")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		out := filepath.Join(tmp, "app")
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", out, o.pkg)
		cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("go build %s: %w", o.pkg, err)
		}
		return os.ReadFile(out)
	}
	return nil, errors.New("нужен -bin или -pkg")
}

func onMac(what string) error {
	if runtime.GOOS != "darwin" {
		return errors.New(what + " — только на macOS (нужны системные codesign и xcrun)")
	}
	return nil
}

// codesign подписывает бандл системным codesign: сертификат и ключ берутся
// из связки ключей.
func codesign(dir string, o options, a macapp.App) error {
	if err := onMac("-identity"); err != nil {
		return err
	}
	args := []string{"--force", "--timestamp", "--options", "runtime", "--sign", o.identity}
	ent := o.entitlementsFile
	if ent == "" {
		if data := macapp.Entitlements(a); data != nil {
			f, err := os.CreateTemp("", "vapp-*.entitlements")
			if err != nil {
				return err
			}
			defer os.Remove(f.Name())
			f.Write(data)
			f.Close()
			ent = f.Name()
		}
	}
	if ent != "" {
		args = append(args, "--entitlements", ent)
	}
	return command("codesign", append(args, dir)...)
}

// writeZip — zip бандла. После системного codesign бандл перечитывается с
// диска: подпись в нём уже другая.
func writeZip(b *macapp.Bundle, dir string, o options) error {
	if o.identity == "" {
		return b.WriteZip(o.zip)
	}
	if err := os.MkdirAll(filepath.Dir(o.zip), 0o755); err != nil {
		return err
	}
	os.Remove(o.zip)
	return command("ditto", "-c", "-k", "--keepParent", dir, o.zip)
}

func notarize(dir string, o options) error {
	if err := onMac("-notarize"); err != nil {
		return err
	}
	if o.cert == "" && o.identity == "" {
		return errors.New("-notarize — только для подписи Developer ID (-cert или -identity)")
	}
	zip := o.zip
	if zip == "" {
		tmp, err := os.MkdirTemp("", "vapp")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		zip = filepath.Join(tmp, "app.zip")
		if err := command("ditto", "-c", "-k", "--keepParent", dir, zip); err != nil {
			return err
		}
	}
	if err := command("xcrun", "notarytool", "submit", zip, "--keychain-profile", o.notarize, "--wait"); err != nil {
		return err
	}
	if err := command("xcrun", "stapler", "staple", dir); err != nil {
		return err
	}
	// Билет прикреплён к бандлу — zip для раздачи собирается заново.
	if o.zip != "" {
		os.Remove(o.zip)
		return command("ditto", "-c", "-k", "--keepParent", dir, o.zip)
	}
	return nil
}

func command(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}
