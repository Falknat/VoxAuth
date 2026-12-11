// Package macapp — сборка и подпись приложения macOS (.app) без Xcode и
// сторонних инструментов, с любой системы.
//
// Бандл — Info.plist, исполняемый файл darwin/arm64 (обычный go build),
// иконка .icns из PNG и печать ресурсов. Подпись — ad-hoc (без сертификата:
// запускается на своём Mac и у тех, кто снимет карантин) или сертификатом
// «Developer ID Application» с hardened runtime и меткой времени — такую
// принимает нотаризация Apple.
package macapp

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// App — описание приложения. Тот же app.json, что у Android (id, name,
// scheme, permissions), плюс раздел mac.
type App struct {
	// ID — CFBundleIdentifier: com.example.app.
	ID string `json:"id"`
	// Name — имя в Finder, Dock и строке меню.
	Name string `json:"name"`
	// Scheme — своя схема ссылок (myapp://…).
	Scheme string `json:"scheme"`
	// Links — хосты универсальных ссылок (applinks) для entitlement
	// associated-domains на iOS. Совпадает с полем links в app.json Android.
	Links []string `json:"links"`
	// Permissions — что странице можно: microphone, camera, location, screen
	// (показ экрана), notifications, files (свои тексты вопросов про
	// «Рабочий стол», «Документы», «Загрузки», флешки и сетевые диски). Попадают в Info.plist (VWVPermissions и
	// тексты запросов), а при hardened runtime — в entitlements. Чего нет в
	// списке, приложение странице не даст.
	Permissions []string `json:"permissions"`
	Mac         Mac      `json:"mac"`
	IOS         IOS      `json:"ios"`

	// Version — CFBundleShortVersionString (1.2.3), Build — CFBundleVersion.
	Version string `json:"-"`
	Build   string `json:"-"`
}

// Mac — то, что есть только у macOS.
type Mac struct {
	// Executable — имя исполняемого файла в Contents/MacOS. Пусто — Name.
	Executable string `json:"executable"`
	// Minimum — LSMinimumSystemVersion, по умолчанию 12.0.
	Minimum string `json:"minimum"`
	// Category — LSApplicationCategoryType (public.app-category.productivity).
	Category string `json:"category"`
	// Agent — без значка в Dock и меню (LSUIElement): приложение из трея.
	Agent bool `json:"agent"`
	// Copyright — NSHumanReadableCopyright.
	Copyright string `json:"copyright"`
	// Usage — свои тексты запросов разрешений: microphone, camera, location, files.
	Usage map[string]string `json:"usage"`
	// Plist — дополнительные ключи Info.plist как есть (строки, числа,
	// true/false, массивы и словари из них).
	Plist map[string]any `json:"plist"`
	// Entitlements — дополнительные entitlements подписи.
	Entitlements map[string]any `json:"entitlements"`
}

// Load читает app.json.
func Load(file string) (App, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return App{}, err
	}
	var a App
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")), &a); err != nil {
		return App{}, fmt.Errorf("%s: %w", file, err)
	}
	return a, nil
}

// Signing — чем подписать.
type Signing struct {
	// Identity — сертификат Developer ID. nil — подпись ad-hoc.
	Identity *Identity
	// Timestamp — служба меток времени; пусто — DefaultTimestampURL, "none" —
	// без метки (нотаризация такую не примет).
	Timestamp string
	// Runtime — hardened runtime. С Identity включается всегда.
	Runtime bool
}

// Config — сборка.
type Config struct {
	App App
	// Binary — исполняемый файл darwin/arm64.
	Binary []byte
	// Icon — квадратный PNG, лучше 1024×1024.
	Icon []byte
	// Resources — дополнительные файлы в Contents/Resources (путь внутри — ключ).
	Resources map[string][]byte
	Sign      Signing
}

// Bundle — собранное приложение: файлы относительно корня Name.app.
type Bundle struct {
	Name  string // Name.app
	Files map[string][]byte
	Exec  string // путь исполняемого файла внутри бандла
}

const iconName = "AppIcon"

// permissionUsage — тексты запросов в Info.plist и текст по умолчанию.
var permissionUsage = map[string]struct {
	keys []string
	text string
}{
	"microphone": {[]string{"NSMicrophoneUsageDescription"}, "%s uses the microphone."},
	"camera":     {[]string{"NSCameraUsageDescription"}, "%s uses the camera."},
	"location":   {[]string{"NSLocationUsageDescription", "NSLocationWhenInUseUsageDescription"}, "%s uses your location."},
	// Папки, которые macOS охраняет: спросит при первом обращении.
	"files": {[]string{
		"NSDesktopFolderUsageDescription", "NSDocumentsFolderUsageDescription", "NSDownloadsFolderUsageDescription",
		"NSRemovableVolumesUsageDescription", "NSNetworkVolumesUsageDescription",
	}, "%s works with your files."},
}

var permissionEntitlement = map[string]string{
	"microphone": "com.apple.security.device.audio-input",
	"camera":     "com.apple.security.device.camera",
	"location":   "com.apple.security.personal-information.location",
}

func (a App) executable() string {
	name := a.Mac.Executable
	if name == "" {
		name = a.Name
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == ':' || r < 0x20 {
			return '_'
		}
		return r
	}, name)
}

func (a App) validate() error {
	switch {
	case a.ID == "":
		return errors.New("нет id (CFBundleIdentifier)")
	case a.Name == "":
		return errors.New("нет name")
	case strings.ContainsAny(a.ID, " /:"):
		return fmt.Errorf("id %q — только буквы, цифры, точки и дефисы", a.ID)
	}
	return nil
}

// InfoPlist — Info.plist приложения.
func InfoPlist(a App) []byte {
	version := a.Version
	if version == "" {
		version = "0.0.1"
	}
	build := a.Build
	if build == "" {
		build = version
	}
	minimum := a.Mac.Minimum
	if minimum == "" {
		minimum = "12.0"
	}
	d := dict{
		"CFBundleDevelopmentRegion":            "en",
		"CFBundleDisplayName":                  a.Name,
		"CFBundleExecutable":                   a.executable(),
		"CFBundleIconFile":                     iconName,
		"CFBundleIdentifier":                   a.ID,
		"CFBundleInfoDictionaryVersion":        "6.0",
		"CFBundleName":                         a.Name,
		"CFBundlePackageType":                  "APPL",
		"CFBundleShortVersionString":           version,
		"CFBundleSupportedPlatforms":           []any{"MacOSX"},
		"CFBundleVersion":                      build,
		"LSMinimumSystemVersion":               minimum,
		"NSHighResolutionCapable":              true,
		"NSPrincipalClass":                     "NSApplication",
		"NSSupportsAutomaticGraphicsSwitching": true,
	}
	if a.Scheme != "" {
		d["CFBundleURLTypes"] = []any{dict{
			"CFBundleURLName":    a.ID,
			"CFBundleURLSchemes": []any{a.Scheme},
		}}
	}
	if a.Mac.Category != "" {
		d["LSApplicationCategoryType"] = a.Mac.Category
	}
	if a.Mac.Agent {
		d["LSUIElement"] = true
	}
	if a.Mac.Copyright != "" {
		d["NSHumanReadableCopyright"] = a.Mac.Copyright
	}
	for _, p := range a.Permissions {
		u, ok := permissionUsage[p]
		if !ok {
			continue
		}
		text := a.Mac.Usage[p]
		if text == "" {
			text = fmt.Sprintf(u.text, a.Name)
		}
		for _, k := range u.keys {
			d[k] = text
		}
	}
	// Список возможностей для приложения: странице достаётся только он.
	d["VWVPermissions"] = strs(a.Permissions)
	for k, v := range a.Mac.Plist {
		d[k] = plistJSON(v)
	}
	return plistDoc(d)
}

// Entitlements — entitlements подписи: разрешения из Permissions (их
// hardened runtime иначе не пустит) и свои из Mac.Entitlements. nil — нет ни
// одного.
func Entitlements(a App) []byte {
	d := dict{}
	for _, p := range a.Permissions {
		if e, ok := permissionEntitlement[p]; ok {
			d[e] = true
		}
	}
	for k, v := range a.Mac.Entitlements {
		d[k] = plistJSON(v)
	}
	if len(d) == 0 {
		return nil
	}
	return plistDoc(d)
}

// plistJSON — значение из JSON в значение plist.
func plistJSON(v any) any {
	switch x := v.(type) {
	case string, bool:
		return x
	case float64:
		return int(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = plistJSON(item)
		}
		return out
	case map[string]any:
		out := dict{}
		for k, item := range x {
			out[k] = plistJSON(item)
		}
		return out
	}
	return fmt.Sprint(v)
}

// Build собирает и подписывает бандл в памяти.
func Build(cfg Config) (*Bundle, error) {
	a := cfg.App
	if err := a.validate(); err != nil {
		return nil, err
	}
	if len(cfg.Binary) == 0 {
		return nil, errors.New("нет исполняемого файла")
	}

	contents := map[string][]byte{}
	info := InfoPlist(a)
	contents["Info.plist"] = info
	contents["PkgInfo"] = []byte("APPL????")
	if len(cfg.Icon) > 0 {
		icns, err := ICNS(cfg.Icon)
		if err != nil {
			return nil, err
		}
		contents["Resources/"+iconName+".icns"] = icns
	}
	for name, data := range cfg.Resources {
		clean := path.Clean("/" + filepath.ToSlash(name))[1:]
		if clean == "" || strings.HasPrefix(clean, "..") {
			return nil, fmt.Errorf("ресурс %q вне Resources", name)
		}
		contents["Resources/"+clean] = data
	}

	resources := codeResources(contents)
	contents["_CodeSignature/CodeResources"] = resources

	p := signParams{
		identifier:    a.ID,
		infoPlist:     info,
		codeResources: resources,
		runtime:       cfg.Sign.Runtime || cfg.Sign.Identity != nil,
	}
	if p.runtime {
		p.entitlements = Entitlements(a)
	}
	if id := cfg.Sign.Identity; id != nil {
		p.teamID = id.TeamID()
		tsa := cfg.Sign.Timestamp
		switch tsa {
		case "":
			tsa = DefaultTimestampURL
		case "none":
			tsa = ""
		}
		p.cms = func(cd []byte) ([]byte, error) { return id.signCMS(cd, tsa) }
	}
	exec := "MacOS/" + a.executable()
	signed, err := signMachO(cfg.Binary, p)
	if err != nil {
		return nil, err
	}
	contents[exec] = signed

	b := &Bundle{Name: a.Name + ".app", Files: map[string][]byte{}, Exec: "Contents/" + exec}
	for name, data := range contents {
		b.Files["Contents/"+name] = data
	}
	return b, nil
}

func (b *Bundle) names() []string {
	names := make([]string, 0, len(b.Files))
	for n := range b.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// WriteDir пишет бандл в dir/Name.app (старый удаляется). На Windows у
// файлов нет признака исполняемости: переносить на Mac лучше WriteZip.
func (b *Bundle) WriteDir(dir string) (string, error) {
	root := filepath.Join(dir, b.Name)
	if err := os.RemoveAll(root); err != nil {
		return "", err
	}
	for _, name := range b.names() {
		dst := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		mode := os.FileMode(0o644)
		if name == b.Exec {
			mode = 0o755
		}
		if err := os.WriteFile(dst, b.Files[name], mode); err != nil {
			return "", err
		}
	}
	return root, nil
}

// WriteZip пишет бандл в zip с правами unix: Finder и ditto распакуют
// исполняемый файл исполняемым.
func (b *Bundle) WriteZip(file string) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	dirs := map[string]bool{}
	addDir := func(name string) error {
		for d := path.Dir(name); d != "." && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
		return nil
	}
	for _, name := range b.names() {
		addDir(b.Name + "/" + name)
	}
	dirList := make([]string, 0, len(dirs))
	for d := range dirs {
		dirList = append(dirList, d)
	}
	sort.Strings(dirList)
	for _, d := range dirList {
		h := &zip.FileHeader{Name: d + "/", Method: zip.Store}
		h.SetMode(os.ModeDir | 0o755)
		if _, err := zw.CreateHeader(h); err != nil {
			return err
		}
	}
	for _, name := range b.names() {
		h := &zip.FileHeader{Name: b.Name + "/" + name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if name == b.Exec {
			mode = 0o755
		}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := w.Write(b.Files[name]); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, buf.Bytes(), 0o644)
}
