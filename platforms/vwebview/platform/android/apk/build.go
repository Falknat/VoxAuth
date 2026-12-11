// Package apk — сборка и подпись APK без Android SDK: только Go.
//
// Код — общая прокладка vwebview (platform/android/shim.apk, собрана один раз
// и лежит в git). Всё, чем приложения отличаются, описывает App (обычно
// app.json рядом с приложением): адрес, цвета, разрешения, ссылки. Под это
// описание здесь пишутся манифест (manifest.go, формат AXML — axml.go),
// таблица ресурсов (arsc.go), zip с выравниванием (zip.go) и подпись v2
// (sign.go).
package apk

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"vwebview/platform/android"
)

// App — описание приложения. Поля JSON — ключи app.json.
type App struct {
	// ID — applicationId: имя пакета в системе и магазине.
	ID string `json:"id"`
	// Name — подпись под иконкой.
	Name string `json:"name"`
	// Site — адрес, который открывает окно.
	Site string `json:"site"`
	// Scheme — своя схема ссылок (myapp://…), необязательно.
	Scheme string `json:"scheme"`
	// Links — хосты App Links: https-ссылки на них открывает приложение.
	Links []string `json:"links"`

	Version     string `json:"-"`
	VersionCode int    `json:"-"`
	MinSdk      int    `json:"minSdk"`
	TargetSdk   int    `json:"targetSdk"`

	// Health — путь проверки сервера перед загрузкой (/api/health).
	Health string `json:"health"`
	// WaitReady — заставка держится до vwebview.app.ready(), а не до загрузки.
	WaitReady bool `json:"waitReady"`
	// UserAgent — метка в User-Agent: «<метка>/<версия>».
	UserAgent string `json:"userAgent"`
	// Color — фон окна и заставки, Accent — индикатор на заставке (#rrggbb).
	Color  string `json:"color"`
	Accent string `json:"accent"`
	// Splash — цвет системной заставки Android 12 (#rrggbb). Пусто — берётся Color.
	// Иконка приложения на ней не показывается: сразу виден этот фон, затем splash.html.
	Splash string `json:"-"`

	// Permissions — возможности (microphone, camera, location, bluetooth,
	// notifications, background, install, …) и любые системные разрешения
	// полным именем.
	Permissions []string `json:"permissions"`
	// Features — дополнительное оборудование (uses-feature, необязательное).
	Features []string `json:"features"`
	// Cleartext — хосты, которым разрешён http (dev-сервер и т. п.).
	Cleartext []string `json:"cleartext"`
	// Background — зачем приложению фоновая служба (для магазина).
	Background string `json:"background"`
	// Native — исполняемый файл из Config.Libs (libapp.so), который прокладка
	// запускает вместе с приложением и с которым говорит через свой канал
	// (vwebview/native). Пусто — своей программы нет.
	Native string `json:"native"`

	// libs — в APK есть нативные файлы (ставит Build).
	libs bool
}

// Load читает описание приложения из JSON.
func Load(path string) (App, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return App{}, err
	}
	var a App
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &a); err != nil {
		return App{}, fmt.Errorf("%s: %w", path, err)
	}
	return a, nil
}

// Config — что собрать.
type Config struct {
	App App
	// Icon — квадратный PNG иконки.
	Icon []byte
	// NotifyIcon — белый PNG с прозрачностью для строки состояния; пусто —
	// значок по умолчанию.
	NotifyIcon []byte
	// Script — скрипт приложения: ставится в страницу сразу после моста.
	Script []byte
	// Splash — заставка на время подключения (html); пусто — иконка и индикатор.
	Splash []byte
	// Assets — прочие файлы в assets/ (путь → содержимое).
	Assets map[string][]byte
	// Libs — нативные файлы: "arm64-v8a/libapp.so" → содержимое, в APK —
	// lib/<abi>/<имя>. Имя обязано быть lib*.so: другие система не распакует.
	Libs map[string][]byte
	// KeystoreDir — каталог с release.key.pem и release.cert.pem.
	KeystoreDir string
	// Out — путь APK или AAB.
	Out string
	// Format — apk, aab или both. Пусто — apk.
	Format string
}

// Resources — идентификаторы ресурсов, на которые ссылается манифест.
type Resources struct {
	Icon, Theme, Network uint32
}

const (
	iconPath    = "res/mipmap/ic_launcher.xml"
	iconFgPath  = "res/mipmap/ic_launcher_foreground.png"
	notifyPath  = "res/drawable/ic_notification.png"
	networkPath = "res/xml/network_security_config.xml"
)

// Build собирает, выравнивает и подписывает APK.
func Build(cfg Config) error {
	a := cfg.App
	a.Splash = splashThemeColor(cfg.Splash)
	if a.ID == "" || a.Name == "" || a.Site == "" {
		return errors.New("apk: нужны id, name и site")
	}
	if a.VersionCode <= 0 || a.Version == "" {
		return errors.New("apk: не задана версия")
	}
	if a.MinSdk == 0 {
		a.MinSdk = 26
	}
	if a.TargetSdk == 0 {
		a.TargetSdk = 36
	}
	if a.Color == "" {
		a.Color = "#000000"
	}
	bg, err := parseColor(a.Color)
	if err != nil {
		return err
	}
	if len(cfg.Icon) == 0 {
		return errors.New("apk: нет иконки")
	}
	libs, err := libEntries(cfg.Libs, a.Native)
	if err != nil {
		return err
	}
	a.libs = len(libs) > 0
	notify := cfg.NotifyIcon
	if len(notify) == 0 {
		notify = defaultNotifyIcon()
	}
	signer, err := LoadSigner(filepath.Join(cfg.KeystoreDir, "release.key.pem"), filepath.Join(cfg.KeystoreDir, "release.cert.pem"))
	if err != nil {
		return err
	}

	// Таблица ресурсов: иконка, значок уведомлений, тема окна цвета
	// приложения и, если нужно, правила http.
	light := luminance(bg) > 0.6
	parent := uint32(themeMaterialDark)
	if light {
		parent = themeMaterialLight
	}
	// Обычный PNG система с Android 8 вписывает в белый скруглённый квадрат.
	// Адаптивная иконка заполняет маску лаунчера: картинка — передний план,
	// цвет её края — фон в углах, которые маска обрезает.
	fill := Color(iconFill(cfg.Icon))
	types := []ResType{
		{Name: "mipmap", Entries: []ResEntry{
			{Name: "ic_launcher", File: iconPath},
			{Name: "ic_launcher_foreground", File: iconFgPath},
		}},
		{Name: "color", Entries: []ResEntry{{Name: "ic_launcher_background", Value: &fill}}},
		{Name: "drawable", Entries: []ResEntry{{Name: "ic_notification", File: notifyPath}}},
		{Name: "style", Entries: []ResEntry{{Name: "vwv_theme", Style: &Style{Parent: parent, Items: themeItems(bg, light, a.Splash)}}}},
	}
	res := Resources{Icon: ResID(0, 0), Theme: ResID(3, 0)}
	entries := []Entry{
		{Name: iconPath, Data: adaptiveIcon(ResID(1, 0), ResID(0, 1))},
		{Name: iconFgPath, Data: cfg.Icon, Store: true},
		{Name: notifyPath, Data: notify, Store: true},
	}
	xmlProto := map[string][]byte{
		iconPath: protoXML(iconTree(ResID(1, 0), ResID(0, 1))),
	}
	if len(a.Cleartext) > 0 {
		types = append(types, ResType{Name: "xml", Entries: []ResEntry{{Name: "network_security_config", File: networkPath}}})
		res.Network = ResID(4, 0)
		entries = append(entries, Entry{Name: networkPath, Data: networkConfig(a.Cleartext)})
		xmlProto[networkPath] = protoXML(networkTree(a.Cleartext))
	}

	// resources.arsc — несжатый и выровненный: Android 11+ читает его прямо
	// из APK и иначе отказывается ставить пакет.
	files := []Entry{
		{Name: "AndroidManifest.xml", Data: BuildManifest(a, res)},
		{Name: "resources.arsc", Data: Table(a.ID, types), Store: true},
	}
	code, err := shimCode()
	if err != nil {
		return err
	}
	files = append(files, code...)
	files = append(files, entries...)
	files = append(files, libs...)
	if len(cfg.Script) > 0 {
		files = append(files, Entry{Name: "assets/vwv/app.js", Data: cfg.Script})
	}
	if len(cfg.Splash) > 0 {
		files = append(files, Entry{Name: "assets/vwv/splash.html", Data: cfg.Splash})
	}
	for name, data := range cfg.Assets {
		files = append(files, Entry{Name: "assets/" + strings.TrimPrefix(name, "/"), Data: data})
	}

	format := cfg.Format
	if format == "" {
		format = "apk"
	}
	write := func(path string, data []byte) error {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o644)
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(cfg.Out, ".apk"), ".aab")
	if format == "apk" || format == "both" {
		data, cd := Zip(files)
		signed, err := signer.Sign(data, cd)
		if err != nil {
			return err
		}
		apkOut := cfg.Out
		if format == "both" || strings.HasSuffix(cfg.Out, ".aab") {
			apkOut = stem + ".apk"
		}
		if err := write(apkOut, signed); err != nil {
			return err
		}
	}
	if format == "aab" || format == "both" {
		blob, err := bundle(a.ID, manifestTree(a, res), types, files, xmlProto, signer, a.libs)
		if err != nil {
			return err
		}
		if err := write(stem+".aab", blob); err != nil {
			return err
		}
	}
	return nil
}

// abis — архитектуры, каталоги которых Android знает в lib/.
var abis = map[string]bool{"arm64-v8a": true, "armeabi-v7a": true, "x86_64": true, "x86": true}

// libEntries — нативные файлы в lib/<abi>/ по порядку имён (одинаковый APK
// из одинаковых данных). Сжатые: при extractNativeLibs система их распакует.
func libEntries(libs map[string][]byte, native string) ([]Entry, error) {
	if native != "" && (strings.Contains(native, "/") || !libName(native)) {
		return nil, fmt.Errorf("apk: native %q — нужно имя файла lib*.so", native)
	}
	keys := make([]string, 0, len(libs))
	for k := range libs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	found := native == ""
	out := make([]Entry, 0, len(keys))
	for _, k := range keys {
		abi, name, ok := strings.Cut(k, "/")
		if !ok || !abis[abi] || strings.Contains(name, "/") || !libName(name) {
			return nil, fmt.Errorf("apk: нативный файл %q — нужно <abi>/lib*.so (abi: arm64-v8a, armeabi-v7a, x86_64, x86)", k)
		}
		if len(libs[k]) == 0 {
			return nil, fmt.Errorf("apk: нативный файл %q пустой", k)
		}
		found = found || name == native
		out = append(out, Entry{Name: "lib/" + k, Data: libs[k]})
	}
	if !found {
		return nil, fmt.Errorf("apk: native %q нет среди нативных файлов", native)
	}
	return out, nil
}

func libName(name string) bool {
	return len(name) > len("lib.so") && strings.HasPrefix(name, "lib") && strings.HasSuffix(name, ".so")
}

// shimCode — код прокладки из shim.apk: dex и ресурсы Java-библиотек. Манифест,
// таблица ресурсов и res/ сборки прокладки не нужны — их пишет Build.
func shimCode() ([]Entry, error) {
	zr, err := zip.NewReader(bytes.NewReader(android.Shim), int64(len(android.Shim)))
	if err != nil {
		return nil, fmt.Errorf("apk: shim.apk: %w", err)
	}
	var out []Entry
	for _, f := range zr.File {
		n := f.Name
		if strings.HasSuffix(n, "/") || n == "AndroidManifest.xml" || n == "resources.arsc" ||
			strings.HasPrefix(n, "res/") || strings.HasPrefix(n, "META-INF/") || n == "kotlin-tooling-metadata.json" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, Entry{Name: n, Data: data})
	}
	return out, nil
}

// adaptiveIcon — иконка лаунчера на весь значок, а не картинка внутри белого.
func iconTree(background, foreground uint32) *Node {
	root := &Node{Name: "adaptive-icon"}
	root.Child("background").Set("drawable", idDrawable, Ref(background))
	root.Child("foreground").Set("drawable", idDrawable, Ref(foreground))
	return root
}

func adaptiveIcon(background, foreground uint32) []byte {
	return Marshal(iconTree(background, foreground))
}

// iconFill — цвет края картинки: им закрашиваются углы, которые маска
// лаунчера обрезает. У круглой иконки край квадрата прозрачный, поэтому
// берётся непрозрачное в этой полосе.
func iconFill(data []byte) uint32 {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return 0xFF000000
	}
	b := img.Bounds()
	w := b.Dx()
	band := w / 10
	if band < 1 {
		band = 1
	}
	var r, g, bl, n uint64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if x >= b.Min.X+band && x < b.Max.X-band && y >= b.Min.Y+band && y < b.Max.Y-band {
				continue
			}
			rr, gg, bb, aa := img.At(x, y).RGBA()
			if aa < 0xC000 {
				continue
			}
			r += uint64(rr >> 8)
			g += uint64(gg >> 8)
			bl += uint64(bb >> 8)
			n++
		}
	}
	if n == 0 {
		return 0xFF000000
	}
	return 0xFF000000 | uint32(r/n)<<16 | uint32(g/n)<<8 | uint32(bl/n)
}

// themeItems — тема окна. Если задан цвет splash.html, системная заставка
// Android 12 (фон и иконка приложения до первого кадра) остаётся без иконки
// и в цвет страницы загрузки.
func themeItems(bg uint32, light bool, splash string) map[uint32]Value {
	items := map[uint32]Value{
		idWindowBackground:     Color(bg),
		idStatusBarColor:       Color(0),
		idNavigationBarColor:   Color(0),
		idWindowLightStatusBar: Bool(light),
		idWindowLightNavBar:    Bool(light),
		idCutoutMode:           Int(1), // shortEdges
	}
	if splash == "" {
		return items
	}
	screen, err := parseColor(splash)
	if err != nil {
		return items
	}
	items[idSplashBackground] = Color(screen)
	items[idSplashIcon] = Ref(androidTransparent)
	items[idSplashDuration] = Int(0)
	return items
}

// splashThemeColor — meta theme-color из splash.html.
func splashThemeColor(html []byte) string {
	s := string(html)
	i := strings.Index(s, "theme-color")
	if i < 0 {
		return ""
	}
	rest := s[i:]
	q := strings.Index(rest, "content=")
	if q < 0 {
		return ""
	}
	rest = rest[q+len("content="):]
	if rest == "" {
		return ""
	}
	quote := rest[0]
	if quote != '"' && quote != '\'' {
		return ""
	}
	rest = rest[1:]
	end := strings.IndexByte(rest, quote)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func parseColor(s string) (uint32, error) {
	h := strings.TrimPrefix(s, "#")
	if len(h) != 6 {
		return 0, fmt.Errorf("apk: цвет %q — нужен #rrggbb", s)
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return 0, fmt.Errorf("apk: цвет %q: %w", s, err)
	}
	return 0xFF000000 | uint32(v), nil
}

func luminance(argb uint32) float64 {
	r := float64(argb>>16&0xFF) / 255
	g := float64(argb>>8&0xFF) / 255
	b := float64(argb&0xFF) / 255
	return 0.2126*r + 0.7152*g + 0.0722*b
}

// defaultNotifyIcon — белый круг: значок строки состояния обязан быть
// одноцветным, и цветная иконка приложения там стала бы белым квадратом.
func defaultNotifyIcon() []byte {
	const size = 96
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	c := float64(size) / 2
	r := c - 10
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)+0.5-c, float64(y)+0.5-c
			d := r - math.Sqrt(dx*dx+dy*dy)
			if d <= -1 {
				continue
			}
			alpha := 255.0
			if d < 1 {
				alpha = (d + 1) / 2 * 255
			}
			img.SetNRGBA(x, y, color.NRGBA{255, 255, 255, uint8(alpha)})
		}
	}
	buf := &bytes.Buffer{}
	_ = png.Encode(buf, img)
	return buf.Bytes()
}
