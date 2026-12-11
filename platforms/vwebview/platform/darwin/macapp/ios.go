package macapp

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"vwebview/platform/darwin/provision"
)

// iOS: тот же исполняемый файл darwin/arm64 (обычный go build без cgo), у
// которого в LC_BUILD_VERSION платформа macOS заменена на iOS. Бандл
// плоский — Name.app/Info.plist и исполняемый файл рядом — и уходит в .ipa
// (zip с Payload/). Подпись ad-hoc: на телефон файл ставят программы,
// которые переподписывают его своим профилем (Sideloadly, AltStore).

// IOS — то, что есть только у iOS.
type IOS struct {
	// Minimum — MinimumOSVersion, по умолчанию 15.0.
	Minimum string `json:"minimum"`
	// Usage — свои тексты запросов разрешений: microphone, camera, location.
	Usage map[string]string `json:"usage"`
	// Plist — дополнительные ключи Info.plist как есть.
	Plist map[string]any `json:"plist"`
	// Capabilities — возможности подписи (entitlements), сверх базовых. Их же
	// Apple должна разрешить в профиле платного аккаунта:
	//   "appgroup" — общая группа group.<id>;
	//   "push"     — aps-environment (пуши);
	//   "keychain" — своя группа доступа к Keychain (по умолчанию и так есть).
	Capabilities []string `json:"capabilities"`
	// Entitlements — дополнительные entitlements подписи как есть.
	Entitlements map[string]any `json:"entitlements"`
}

const (
	lcBuildVersion    = 0x32
	lcVersionMinOSX   = 0x24
	lcLoadDylib       = 0xc
	lcLoadWeakDylib   = 0x80000018
	lcReexportDylib   = 0x8000001f
	lcLoadUpwardDylib = 0x80000023
	platformMacOS     = 1
	platformIOS       = 2
	iosSDKVersion     = "27.2" // App Store с апреля 2027 принимает сборки только с SDK iOS 27+ (ITMS-90725)
	iosDefaultMinimum = "15.0"
)

// rewriteDylibPath меняет в команде загрузки библиотеки macOS-путь
// (.framework/Versions/A/Name) на плоский iOS-путь (.framework/Name). Строка
// лежит внутри команды по смещению name_offset; новая короче — пишем её с
// нулём и добиваем нулями до конца команды, размер команды не трогаем.
func rewriteDylibPath(bin []byte, off, size int) {
	le := binary.LittleEndian
	nameOff := int(le.Uint32(bin[off+8:]))
	if nameOff < 24 || nameOff >= size {
		return
	}
	start := off + nameOff
	end := off + size
	if start >= end || end > len(bin) {
		return
	}
	n := 0
	for start+n < end && bin[start+n] != 0 {
		n++
	}
	path := string(bin[start : start+n])
	fixed := strings.Replace(path, "/Versions/A/", "/", 1)
	if fixed == path {
		return
	}
	b := []byte(fixed)
	copy(bin[start:end], b)
	for i := start + len(b); i < end; i++ {
		bin[i] = 0
	}
}

// iosPerm — как одно имя права из app.json раскладывается по iOS: тексты
// запросов в Info.plist (usage), фоновые режимы (bg → UIBackgroundModes) и
// ключи entitlements подписи (ent). Любое из полей может быть пустым.
type iosPerm struct {
	usage []string // ключи NS…UsageDescription
	text  string   // текст запроса по умолчанию (%s — имя приложения)
	bg    []string // значения UIBackgroundModes
	ent   func(teamID, bundle string, a App) dict
}

// iosPerms — все поддерживаемые права, настраиваемые одним списком
// permissions в app.json (как на Android). Для прав с entitlements их ещё
// должен разрешать профиль подписи.
var iosPerms = map[string]iosPerm{
	// --- Запросы доступа (Info.plist NS…UsageDescription). ---
	"camera":          {usage: []string{"NSCameraUsageDescription"}, text: "%s uses the camera."},
	"microphone":      {usage: []string{"NSMicrophoneUsageDescription"}, text: "%s uses the microphone."},
	"location":        {usage: []string{"NSLocationWhenInUseUsageDescription"}, text: "%s uses your location."},
	"location-always": {usage: []string{"NSLocationWhenInUseUsageDescription", "NSLocationAlwaysAndWhenInUseUsageDescription"}, text: "%s uses your location."},
	"photos":          {usage: []string{"NSPhotoLibraryUsageDescription"}, text: "%s needs access to your photos."},
	"photos-add":      {usage: []string{"NSPhotoLibraryAddUsageDescription"}, text: "%s saves photos to your library."},
	"contacts":        {usage: []string{"NSContactsUsageDescription"}, text: "%s needs access to your contacts."},
	"calendars":       {usage: []string{"NSCalendarsUsageDescription", "NSCalendarsFullAccessUsageDescription"}, text: "%s needs access to your calendar."},
	"reminders":       {usage: []string{"NSRemindersUsageDescription", "NSRemindersFullAccessUsageDescription"}, text: "%s needs access to your reminders."},
	"bluetooth":       {usage: []string{"NSBluetoothAlwaysUsageDescription", "NSBluetoothPeripheralUsageDescription"}, text: "%s uses Bluetooth."},
	"motion":          {usage: []string{"NSMotionUsageDescription"}, text: "%s uses motion data."},
	"speech":          {usage: []string{"NSSpeechRecognitionUsageDescription"}, text: "%s uses speech recognition."},
	"faceid":          {usage: []string{"NSFaceIDUsageDescription"}, text: "%s uses Face ID."},
	"localnetwork":    {usage: []string{"NSLocalNetworkUsageDescription"}, text: "%s uses your local network."},
	"tracking":        {usage: []string{"NSUserTrackingUsageDescription"}, text: "%s asks to track across apps and websites."},
	"media-library":   {usage: []string{"NSAppleMusicUsageDescription"}, text: "%s needs access to your media library."},
	"nfc":             {usage: []string{"NFCReaderUsageDescription"}, text: "%s reads NFC tags."},
	"health-read":     {usage: []string{"NSHealthShareUsageDescription"}, text: "%s reads your health data.", ent: entHealthKit},
	"health-write":    {usage: []string{"NSHealthUpdateUsageDescription"}, text: "%s updates your health data.", ent: entHealthKit},
	"homekit":         {usage: []string{"NSHomeKitUsageDescription"}, text: "%s controls your home accessories.", ent: entBool("com.apple.developer.homekit")},
	"siri":            {usage: []string{"NSSiriUsageDescription"}, text: "%s works with Siri.", ent: entBool("com.apple.developer.siri")},

	// --- Фоновые режимы (UIBackgroundModes). ---
	"background-audio":         {bg: []string{"audio"}},
	"background-location":      {bg: []string{"location"}},
	"background-fetch":         {bg: []string{"fetch"}},
	"background-processing":    {bg: []string{"processing"}},
	"background-voip":          {bg: []string{"voip"}},
	"background-notifications": {bg: []string{"remote-notification"}},
	"background-bluetooth":     {bg: []string{"bluetooth-central", "bluetooth-peripheral"}},

	// --- Возможности подписи (entitlements; нужен профиль). ---
	"appgroup": {ent: func(teamID, bundle string, a App) dict {
		return dict{"com.apple.security.application-groups": []any{"group." + a.ID}}
	}},
	// С профилем среду APNs берёт из него profileEntitlements; без профиля
	// (ad-hoc, переподпись) — песочница, как у профиля разработки.
	"push": {ent: func(teamID, bundle string, a App) dict {
		return dict{"aps-environment": provision.APSDevelopment}
	}},
	"healthkit": {ent: entHealthKit},
	"associated-domains": {ent: func(teamID, bundle string, a App) dict {
		if len(a.Links) == 0 {
			return nil
		}
		domains := make([]any, 0, len(a.Links))
		for _, h := range a.Links {
			domains = append(domains, "applinks:"+h)
		}
		return dict{"com.apple.developer.associated-domains": domains}
	}},
	// keychain добавляется в IOSEntitlements всегда при наличии teamID.
	"keychain": {},
	// notifications и background — псевдонимы Android-мира: отдельных записей
	// для простых локальных уведомлений iOS не требует.
	"notifications": {},
	"background":    {bg: []string{"fetch", "processing"}},
}

func entBool(key string) func(string, string, App) dict {
	return func(string, string, App) dict { return dict{key: true} }
}

func entHealthKit(teamID, bundle string, a App) dict {
	return dict{"com.apple.developer.healthkit": true}
}

// packVersion — "15.0" как в Mach-O: xxxx.yy.zz в nibble-полях.
func packVersion(v string) (uint32, error) {
	parts := strings.Split(v, ".")
	if len(parts) > 3 {
		return 0, fmt.Errorf("версия %q", v)
	}
	var n [3]uint32
	for i, p := range parts {
		x, err := strconv.ParseUint(p, 10, 16)
		if err != nil || (i > 0 && x > 255) {
			return 0, fmt.Errorf("версия %q", v)
		}
		n[i] = uint32(x)
	}
	return n[0]<<16 | n[1]<<8 | n[2], nil
}

// PatchIOS переписывает платформу Mach-O с macOS на iOS. Подпись после
// этого недействительна — Build подписывает файл заново.
func PatchIOS(bin []byte, minimum string) ([]byte, error) {
	if _, err := parseMachO(bin); err != nil {
		return nil, err
	}
	minos, err := packVersion(minimum)
	if err != nil {
		return nil, err
	}
	sdk, _ := packVersion(iosSDKVersion)
	out := bytes.Clone(bin)
	le := binary.LittleEndian
	ncmds := int(le.Uint32(out[16:]))
	off, found := 32, false
	for i := 0; i < ncmds; i++ {
		cmd, size := le.Uint32(out[off:]), int(le.Uint32(out[off+4:]))
		switch cmd {
		case lcVersionMinOSX:
			return nil, errors.New("Mach-O с LC_VERSION_MIN_MACOSX: соберите новым Go")
		case lcBuildVersion:
			if p := le.Uint32(out[off+8:]); p != platformMacOS && p != platformIOS {
				return nil, fmt.Errorf("Mach-O для платформы %d, а не macOS", p)
			}
			le.PutUint32(out[off+8:], platformIOS)
			le.PutUint32(out[off+12:], minos)
			le.PutUint32(out[off+16:], sdk)
			found = true
		case lcLoadDylib, lcLoadWeakDylib, lcReexportDylib, lcLoadUpwardDylib:
			// Go под darwin прописывает системные фреймворки по macOS-пути
			// (.framework/Versions/A/Name). На iOS его нет — там плоский путь
			// в dyld-кэше. Переписываем в самой команде (строка короче —
			// влезает, добиваем нулями, размер команды не меняем).
			rewriteDylibPath(out, off, size)
		}
		off += size
	}
	if !found {
		return nil, errors.New("в Mach-O нет LC_BUILD_VERSION")
	}
	out, err = moveCodeOffHeaderPage(out)
	if err != nil {
		return nil, err
	}
	addEncryptionInfo(out)
	alignSegments(out)
	return out, nil
}

// IOSInfoPlist — Info.plist приложения iOS.
func IOSInfoPlist(a App) []byte {
	version := a.Version
	if version == "" {
		version = "0.0.1"
	}
	build := a.Build
	if build == "" {
		build = version
	}
	minimum := a.IOS.Minimum
	if minimum == "" {
		minimum = iosDefaultMinimum
	}
	orientations := []any{
		"UIInterfaceOrientationPortrait",
		"UIInterfaceOrientationLandscapeLeft",
		"UIInterfaceOrientationLandscapeRight",
	}
	d := dict{
		"CFBundleDevelopmentRegion":     "en",
		"CFBundleDisplayName":           a.Name,
		"CFBundleExecutable":            a.executable(),
		"CFBundleIdentifier":            a.ID,
		"CFBundleInfoDictionaryVersion": "6.0",
		"CFBundleName":                  a.Name,
		"CFBundlePackageType":           "APPL",
		"CFBundleShortVersionString":    version,
		"CFBundleSupportedPlatforms":    []any{"iPhoneOS"},
		"CFBundleVersion":               build,
		"DTPlatformName":                "iphoneos",
		"DTPlatformVersion":             iosSDKVersion,
		"DTSDKName":                     "iphoneos" + iosSDKVersion,
		// Служебные ключи о сборке: их ждут проверяющие App Store и некоторые
		// signer-сервисы. Значения правдоподобные (собрано не Xcode).
		"DTCompiler":                            "com.apple.compilers.llvm.clang.1_0",
		// Xcode 27.2 (27B52) на macOS 27.2 (26B123) — как в Info.plist его сборок.
		// SDK в них — 24B8118, а не 24B118 со страницы релизов: App Store Connect
		// сверяет пару DTXcodeBuild + DTSDKBuild, и с 24B118 внешнее тестирование
		// TestFlight сборку не принимает («Unsupported SDK or Xcode version»).
		"DTPlatformBuild":     "24B8118",
		"DTSDKBuild":          "24B8118",
		"DTXcode":             "2720",
		"DTXcodeBuild":        "27B52",
		"BuildMachineOSBuild": "26B123",
		"LSRequiresIPhoneOS":                    true,
		"MinimumOSVersion":                      minimum,
		"UIDeviceFamily":                        []any{1, 2},
		"UILaunchScreen":                        dict{},
		"UIRequiredDeviceCapabilities":          []any{"arm64"},
		"UISupportedInterfaceOrientations":      orientations,
		"UISupportedInterfaceOrientations~ipad": append(orientations, "UIInterfaceOrientationPortraitUpsideDown"),
		// Окно — через сцену (engine/core, VWVSceneDelegate): с SDK iOS 27+ без
		// сцен приложение не запускается. Окно одно — одна сцена.
		"UIApplicationSceneManifest": dict{
			"UIApplicationSupportsMultipleScenes": false,
			"UISceneConfigurations": dict{
				"UIWindowSceneSessionRoleApplication": []any{dict{
					"UISceneConfigurationName": "Default",
					"UISceneDelegateClassName": "VWVSceneDelegate",
				}},
			},
		},
	}
	if a.Scheme != "" {
		d["CFBundleURLTypes"] = []any{dict{
			"CFBundleURLName":    a.ID,
			"CFBundleURLSchemes": []any{a.Scheme},
		}}
	}
	// Права из permissions → тексты запросов и фоновые режимы.
	var bgModes []any
	seenBG := map[string]bool{}
	for _, p := range a.Permissions {
		spec, ok := iosPerms[p]
		if !ok {
			continue
		}
		for _, k := range spec.usage {
			text := a.IOS.Usage[p]
			if text == "" {
				text = fmt.Sprintf(spec.text, a.Name)
			}
			d[k] = text
		}
		for _, mode := range spec.bg {
			if !seenBG[mode] {
				seenBG[mode] = true
				bgModes = append(bgModes, mode)
			}
		}
	}
	if len(bgModes) > 0 {
		d["UIBackgroundModes"] = bgModes
	}
	d["VWVPermissions"] = strs(a.Permissions)
	for k, v := range a.IOS.Plist {
		d[k] = plistJSON(v)
	}
	return plistDoc(d)
}

// iosCodeResources — печать плоского бандла: все файлы, кроме исполняемого
// и Info.plist.
func iosCodeResources(files map[string][]byte, exec string) []byte {
	v1, v2 := dict{}, dict{}
	for name, data := range files {
		if name == exec || name == "Info.plist" || strings.HasPrefix(name, "_CodeSignature/") {
			continue
		}
		h1 := sha1.Sum(data)
		h2 := sha256.Sum256(data)
		v1[name] = h1[:]
		v2[name] = dict{"hash": h1[:], "hash2": h2[:]}
	}
	return plistDoc(dict{
		"files":  v1,
		"files2": v2,
		"rules": dict{
			"^.*":            true,
			"^.*\\.lproj/":   ruleFlags("optional", true, "weight", 1000),
			"^Base\\.lproj/": ruleFlags("weight", 1010),
		},
		"rules2": dict{
			".*\\.dSYM($|/)":               ruleFlags("weight", 11),
			"^(.*/)?\\.DS_Store$":          ruleFlags("omit", true, "weight", 2000),
			"^.*":                          true,
			"^Info\\.plist$":               ruleFlags("omit", true, "weight", 20),
			"^PkgInfo$":                    ruleFlags("omit", true, "weight", 20),
			"^embedded\\.mobileprovision$": ruleFlags("weight", 20),
			"^[^/]+$":                      ruleFlags("nested", true, "weight", 10),
		},
	})
}

// IOSEntitlements — entitlements подписи приложения или расширения. caps —
// имена прав (permissions + ios.capabilities), чьи entitlements нужно внести.
// teamID пуст при ad-hoc: тогда остаётся только get-task-allow, остального
// Apple без профиля всё равно не разрешит.
func IOSEntitlements(a App, bundle, teamID string, caps []string, extra map[string]any) []byte {
	d := dict{"get-task-allow": true}
	if teamID != "" {
		d["application-identifier"] = teamID + "." + bundle
		d["com.apple.developer.team-identifier"] = teamID
		// Группа доступа к Keychain нужна secure-хранилищу всегда.
		d["keychain-access-groups"] = []any{teamID + "." + bundle}
	}
	seen := map[string]bool{}
	for _, c := range caps {
		if seen[c] {
			continue
		}
		seen[c] = true
		spec, ok := iosPerms[c]
		if !ok || spec.ent == nil {
			continue
		}
		for k, v := range spec.ent(teamID, bundle, a) {
			d[k] = v
		}
	}
	for k, v := range extra {
		d[k] = plistJSON(v)
	}
	return plistDoc(d)
}

// profileEntitlements — права, которые подпись обязана взять у профиля, а не
// придумать: среда APNs и get-task-allow у профиля разработки и у Ad Hoc/App
// Store разные, и расхождение iOS не установит. Заданное явно в
// ios.entitlements остаётся как есть.
func profileEntitlements(profile []byte, caps []string, extra map[string]any) error {
	p, err := provision.Parse(profile)
	if err != nil {
		return fmt.Errorf("профиль подписи: %w", err)
	}
	if _, set := extra["get-task-allow"]; !set {
		extra["get-task-allow"] = p.GetTaskAllow
	}
	if _, set := extra["aps-environment"]; !set && slices.Contains(caps, "push") {
		if p.APSEnvironment == "" {
			return fmt.Errorf("профиль %q не разрешает пуши: включи Push Notifications у App ID и перевыпусти профиль", p.Name)
		}
		extra["aps-environment"] = p.APSEnvironment
	}
	return nil
}

// iosCaps — объединённый список имён прав для entitlements: permissions и
// ios.capabilities вместе, без повторов.
func iosCaps(a App) []string {
	return append(append([]string{}, a.Permissions...), a.IOS.Capabilities...)
}

// IOSSigning — чем подписать .ipa. Identity nil — подпись ad-hoc (её на
// телефон ставят через Sideloadly/AltStore, они переподписывают сами). С
// Identity и Profile получается файл, который ставится как есть (платный
// аккаунт либо экспортированные с Mac сертификат и профиль).
type IOSSigning struct {
	Identity *Identity
	// Profile — embedded.mobileprovision главного приложения.
	Profile []byte
}

// IOSConfig — сборка приложения iOS.
type IOSConfig struct {
	App App
	// Binary — исполняемый файл darwin/arm64 (обычный go build без cgo).
	Binary []byte
	// Icon — квадратный PNG иконки приложения (лучше 1024×1024). Пусто —
	// генерируется простая заглушка: без иконки OTA-установщики и App Store
	// сборку отклоняют.
	Icon []byte
	// Resources — дополнительные файлы в корне бандла (путь внутри — ключ).
	Resources map[string][]byte
	Sign      IOSSigning
}

// iosIconSizes — PNG-иконки, которые actool кладёт рядом с Assets.car для
// иконки одним размером (имя без @Nx, точки, масштабы).
var iosIconSizes = []struct {
	pad    bool
	base   string
	points float64
	scales []int
}{
	{false, "AppIcon20x20", 20, []int{2, 3}},
	{false, "AppIcon29x29", 29, []int{2, 3}},
	{false, "AppIcon40x40", 40, []int{2, 3}},
	{false, "AppIcon60x60", 60, []int{2, 3}},
	{true, "AppIcon20x20", 20, []int{1, 2}},
	{true, "AppIcon29x29", 29, []int{1, 2}},
	{true, "AppIcon40x40", 40, []int{1, 2}},
	{true, "AppIcon76x76", 76, []int{1, 2}},
	{true, "AppIcon83.5x83.5", 83.5, []int{2}},
}

// iosIcons делает Assets.car, PNG-иконки iPhone и iPad и ключи Info.plist к
// ним. png пуст — рисуется заглушка. Прозрачное ложится на белый: альфа в
// иконке App Store запрещена.
func iosIcons(pngData []byte, minimum string) (map[string][]byte, map[string]any, error) {
	var src image.Image
	if len(pngData) > 0 {
		img, err := png.Decode(bytes.NewReader(pngData))
		if err != nil {
			return nil, nil, fmt.Errorf("иконка: %w", err)
		}
		src = img
	} else {
		src = defaultIcon()
	}
	opaque := carOpaque(src)
	files := map[string][]byte{"Assets.car": appIconCar(opaque, minimum)}
	phoneNames, padNames := []any{}, []any{}
	for _, s := range iosIconSizes {
		for _, scale := range s.scales {
			name := s.base + ".png"
			if scale > 1 {
				name = s.base + "@" + itoaScale(scale) + "x.png"
			}
			if _, done := files[name]; done {
				continue
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, resize(opaque, int(s.points*float64(scale)+0.5))); err != nil {
				return nil, nil, err
			}
			files[name] = buf.Bytes()
		}
		if s.pad {
			padNames = append(padNames, s.base)
		} else {
			phoneNames = append(phoneNames, s.base)
		}
	}
	primary := func(names []any) map[string]any {
		return map[string]any{
			"CFBundleIconName": iconName,
			"CFBundlePrimaryIcon": map[string]any{
				"CFBundleIconFiles": names,
				"CFBundleIconName":  iconName,
			},
		}
	}
	var all []any
	seen := map[any]bool{}
	for _, n := range append(append([]any{}, phoneNames...), padNames...) {
		if !seen[n] {
			seen[n] = true
			all = append(all, n)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].(string) < all[j].(string) })
	keys := map[string]any{
		"CFBundleIconName":   iconName,
		"CFBundleIconFiles":  all,
		"CFBundleIcons":      primary(phoneNames),
		"CFBundleIcons~ipad": primary(padNames),
	}
	return files, keys, nil
}

func itoaScale(n int) string {
	return string(rune('0' + n))
}

// defaultIcon — заглушка: сплошной квадрат фирменного цвета со светлой
// диагональю, 1024×1024. Нужна, когда своей иконки нет.
func defaultIcon() image.Image {
	const n = 1024
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	bg := color.NRGBA{R: 0x19, G: 0x87, B: 0xb6, A: 0xff}
	fg := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x33}
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			c := bg
			if (x+y)%256 < 64 {
				c = blend(bg, fg)
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func blend(base, over color.NRGBA) color.NRGBA {
	a := float64(over.A) / 255
	mix := func(b, o uint8) uint8 { return uint8(float64(b)*(1-a) + float64(o)*a) }
	return color.NRGBA{R: mix(base.R, over.R), G: mix(base.G, over.G), B: mix(base.B, over.B), A: 0xff}
}

// BuildIOS собирает плоский бандл Name.app: исполняемый файл, Info.plist,
// entitlements подписи, при наличии — расширение VPN в PlugIns и
// embedded.mobileprovision. Подпись — ad-hoc или сертификатом.
func BuildIOS(cfg IOSConfig) (*Bundle, error) {
	a := cfg.App
	if err := a.validate(); err != nil {
		return nil, err
	}
	if len(cfg.Binary) == 0 {
		return nil, errors.New("нет исполняемого файла")
	}
	exec := a.executable()
	files := map[string][]byte{}

	// Иконки: Assets.car, PNG и ключи Info.plist. Без них OTA-установщики и
	// App Store отклоняют сборку. Нет своей — рисуется заглушка.
	minimum := firstNonEmpty(a.IOS.Minimum, iosDefaultMinimum)
	iconFiles, iconKeys, err := iosIcons(cfg.Icon, minimum)
	if err != nil {
		return nil, err
	}
	for name, data := range iconFiles {
		files[name] = data
	}
	if a.IOS.Plist == nil {
		a.IOS.Plist = map[string]any{}
	}
	for k, v := range iconKeys {
		if _, ok := a.IOS.Plist[k]; !ok {
			a.IOS.Plist[k] = v
		}
	}

	info := IOSInfoPlist(a)
	files["Info.plist"] = info
	files["PkgInfo"] = []byte("APPL????")
	for name, data := range cfg.Resources {
		clean := filepath.ToSlash(filepath.Clean(name))
		if clean == "." || strings.HasPrefix(clean, "..") || strings.HasPrefix(clean, "/") {
			return nil, fmt.Errorf("ресурс %q вне бандла", name)
		}
		files[clean] = data
	}

	teamID := ""
	if cfg.Sign.Identity != nil {
		teamID = cfg.Sign.Identity.TeamID()
	}
	extra := map[string]any{}
	for k, v := range a.IOS.Entitlements {
		extra[k] = v
	}
	if len(cfg.Sign.Profile) > 0 {
		files["embedded.mobileprovision"] = cfg.Sign.Profile
		if err := profileEntitlements(cfg.Sign.Profile, iosCaps(a), extra); err != nil {
			return nil, err
		}
	}

	ent := IOSEntitlements(a, a.ID, teamID, iosCaps(a), extra)
	signed, err := signBundleExec(cfg.Binary, minimum, a.ID, info, exec, ent, files, cfg.Sign.Identity)
	if err != nil {
		return nil, err
	}
	files[exec] = signed
	return &Bundle{Name: a.Name + ".app", Files: files, Exec: exec}, nil
}

// signBundleExec печатает ресурсы бандла, дописывает CodeResources в files и
// подписывает исполняемый файл (ad-hoc или сертификатом).
func signBundleExec(binary []byte, minimum, bundleID string, info []byte, exec string, ent []byte, files map[string][]byte, id *Identity) ([]byte, error) {
	bin, err := PatchIOS(binary, minimum)
	if err != nil {
		return nil, err
	}
	resources := iosCodeResources(files, exec)
	files["_CodeSignature/CodeResources"] = resources

	p := signParams{
		identifier:    bundleID,
		infoPlist:     info,
		codeResources: resources,
		entitlements:  ent,
	}
	if id != nil {
		p.teamID = id.TeamID()
		p.cms = func(cd []byte) ([]byte, error) { return id.signCMS(cd, "") }
	}
	return signMachO(bin, p)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// WriteIPA пишет бандл в .ipa: zip с Payload/Name.app и правами unix.
func (b *Bundle) WriteIPA(file string) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	root := "Payload/" + b.Name + "/"
	dirs := map[string]bool{"Payload/": true, root: true}
	for name := range b.Files {
		for d := filepath.ToSlash(filepath.Dir(name)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			dirs[root+d+"/"] = true
		}
	}
	dirList := make([]string, 0, len(dirs))
	for d := range dirs {
		dirList = append(dirList, d)
	}
	sort.Strings(dirList)
	for _, d := range dirList {
		h := &zip.FileHeader{Name: d, Method: zip.Store}
		h.SetMode(os.ModeDir | 0o755)
		if _, err := zw.CreateHeader(h); err != nil {
			return err
		}
	}
	for _, name := range b.names() {
		h := &zip.FileHeader{Name: root + name, Method: zip.Deflate}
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
