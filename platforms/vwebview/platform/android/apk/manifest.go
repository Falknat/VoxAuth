package apk

import (
	"net/url"
	"sort"
	"strings"
)

// Идентификаторы атрибутов из android.R.attr (сверены по android.jar).
const (
	idTheme                = 0x01010000
	idLabel                = 0x01010001
	idIcon                 = 0x01010002
	idDrawable             = 0x01010199
	idName                 = 0x01010003
	idPermission           = 0x01010006
	idExported             = 0x01010010
	idAuthorities          = 0x01010018
	idGrantURIPermissions  = 0x0101001b
	idLaunchMode           = 0x0101001d
	idConfigChanges        = 0x0101001f
	idValue                = 0x01010024
	idScheme               = 0x01010027
	idHost                 = 0x01010028
	idMinSdk               = 0x0101020c
	idVersionCode          = 0x0101021b
	idVersionName          = 0x0101021c
	idSoftInput            = 0x0101022b
	idTargetSdk            = 0x01010270
	idMaxSdk               = 0x01010271
	idAllowBackup          = 0x01010280
	idRequired             = 0x0101028e
	idSupportsRtl          = 0x010103af
	idExtractNativeLibs    = 0x010104ea
	idAutoVerify           = 0x010104ee
	idNetworkSecurity      = 0x01010527
	idRoundIcon            = 0x0101052c
	idForegroundService    = 0x01010599
	idWindowBackground     = 0x01010054
	idSplashBackground     = 0x0101062c // windowSplashScreenBackground
	idSplashIcon           = 0x0101062d // windowSplashScreenAnimatedIcon
	idSplashDuration       = 0x0101062e // windowSplashScreenAnimationDuration
	androidTransparent     = 0x0106000d // @android:color/transparent
	idStatusBarColor       = 0x01010451
	idNavigationBarColor   = 0x01010452
	idWindowLightStatusBar = 0x010104e0
	idWindowLightNavBar    = 0x0101056c
	idCutoutMode           = 0x01010586

	themeMaterialDark  = 0x0103022e // Theme.Material.NoActionBar
	themeMaterialLight = 0x01030241 // Theme.Material.Light.NoActionBar

	launchSingleTask = 0x00000002
	adjustResize     = 0x00000010
	fgsSpecialUse    = 0x40000000
	fgsMicrophone    = 0x00000080
	// orientation|screenSize|screenLayout|keyboardHidden|uiMode|density|smallestScreenSize.
	configChanges = 0x00000080 | 0x00000400 | 0x00000100 | 0x00000020 | 0x00000200 | 0x00001000 | 0x00000800
)

// Возможности: короткое имя → системные разрешения и оборудование. Любое
// другое имя с точкой (android.permission.BLUETOOTH_CONNECT) идёт в манифест
// как есть.
var capabilities = map[string]struct {
	perms    []string
	features []string
}{
	"microphone":    {[]string{"android.permission.RECORD_AUDIO", "android.permission.MODIFY_AUDIO_SETTINGS"}, []string{"android.hardware.microphone"}},
	"camera":        {[]string{"android.permission.CAMERA"}, []string{"android.hardware.camera"}},
	"location":      {[]string{"android.permission.ACCESS_FINE_LOCATION", "android.permission.ACCESS_COARSE_LOCATION"}, []string{"android.hardware.location"}},
	"bluetooth":     {[]string{"android.permission.BLUETOOTH_CONNECT", "android.permission.BLUETOOTH_SCAN", "android.permission.BLUETOOTH@30", "android.permission.BLUETOOTH_ADMIN@30"}, []string{"android.hardware.bluetooth"}},
	"nearby":        {[]string{"android.permission.NEARBY_WIFI_DEVICES"}, nil},
	"contacts":      {[]string{"android.permission.READ_CONTACTS"}, nil},
	"vibrate":       {[]string{"android.permission.VIBRATE"}, nil},
	"notifications": {[]string{"android.permission.POST_NOTIFICATIONS"}, nil},
	// Вход по отпечатку (vwebview.bio): окно BiometricPrompt.
	"biometric": {[]string{"android.permission.USE_BIOMETRIC"}, nil},
	// Фоновое соединение: служба переднего плана, автозапуск после
	// перезагрузки, диалог «не экономить батарею».
	"background": {[]string{
		"android.permission.FOREGROUND_SERVICE",
		"android.permission.FOREGROUND_SERVICE_SPECIAL_USE",
		"android.permission.RECEIVE_BOOT_COMPLETED",
		"android.permission.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS",
		"android.permission.WAKE_LOCK",
	}, nil},
	// Установка своего обновления из APK.
	"install": {[]string{"android.permission.REQUEST_INSTALL_PACKAGES"}, nil},
	// Список всех установленных приложений (без него Android 11+ показывает
	// только часть). В Google Play — только с обоснованием.
	"apps": {[]string{"android.permission.QUERY_ALL_PACKAGES"}, nil},
	// Служба VpnService (vwv.Vpn): своих разрешений не нужно, согласие
	// человека — системный диалог (vwebview.vpn.prepare).
	"vpn": {nil, nil},
	// Служба микрофона (vwv.Mic): слушать в фоне и отдавать звук нативной программе.
	"listen": {[]string{
		"android.permission.RECORD_AUDIO",
		"android.permission.FOREGROUND_SERVICE",
		"android.permission.FOREGROUND_SERVICE_MICROPHONE",
		"android.permission.POST_NOTIFICATIONS",
	}, []string{"android.hardware.microphone"}},
}

// has — есть ли возможность в списке.
func (a App) has(name string) bool {
	for _, p := range a.Permissions {
		if p == name {
			return true
		}
	}
	return false
}

// permissions — системные разрешения и оборудование по списку приложения.
// Разрешение вида NAME@N действует до SDK N (maxSdkVersion).
func (a App) permissions() (perms, features []string) {
	seen := map[string]bool{}
	add := func(list *[]string, v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			*list = append(*list, v)
		}
	}
	add(&perms, "android.permission.INTERNET")
	add(&perms, "android.permission.ACCESS_NETWORK_STATE")
	for _, p := range a.Permissions {
		if c, ok := capabilities[p]; ok {
			for _, v := range c.perms {
				add(&perms, v)
			}
			for _, v := range c.features {
				add(&features, v)
			}
			continue
		}
		if strings.Contains(p, ".") {
			add(&perms, p)
		}
	}
	for _, f := range a.Features {
		add(&features, f)
	}
	return perms, features
}

// BuildManifest собирает AndroidManifest.xml под приложение.
func BuildManifest(a App, res Resources) []byte {
	return Marshal(manifestTree(a, res))
}

func manifestTree(a App, res Resources) *Node {
	m := &Node{Name: "manifest"}
	m.SetPlain("package", Str(a.ID))
	m.Set("versionCode", idVersionCode, Int(a.VersionCode))
	m.Set("versionName", idVersionName, Str(a.Version))

	sdk := m.Child("uses-sdk")
	sdk.Set("minSdkVersion", idMinSdk, Int(a.MinSdk))
	sdk.Set("targetSdkVersion", idTargetSdk, Int(a.TargetSdk))

	perms, features := a.permissions()
	for _, p := range perms {
		name, max, _ := strings.Cut(p, "@")
		el := m.Child("uses-permission").Set("name", idName, Str(name))
		if max != "" {
			el.Set("maxSdkVersion", idMaxSdk, Int(atoi(max)))
		}
	}
	for _, f := range features {
		m.Child("uses-feature").Set("name", idName, Str(f)).Set("required", idRequired, Bool(false))
	}

	app := m.Child("application")
	app.Set("name", idName, Str("vwv.App"))
	app.Set("label", idLabel, Str(a.Name))
	app.Set("icon", idIcon, Ref(res.Icon))
	app.Set("roundIcon", idRoundIcon, Ref(res.Icon))
	app.Set("theme", idTheme, Ref(res.Theme))
	app.Set("allowBackup", idAllowBackup, Bool(false))
	app.Set("supportsRtl", idSupportsRtl, Bool(true))
	if res.Network != 0 {
		app.Set("networkSecurityConfig", idNetworkSecurity, Ref(res.Network))
	}
	// Нативную программу запускают из nativeLibraryDir, а туда .so попадают,
	// только если система их распаковывает.
	if a.libs {
		app.Set("extractNativeLibs", idExtractNativeLibs, Bool(true))
	}

	meta := map[string]string{
		"vwv.site":   a.Site,
		"vwv.health": a.Health,
		"vwv.ua":     a.UserAgent,
		"vwv.color":  a.Color,
		"vwv.accent": a.Accent,
		"vwv.splash": a.Splash,
		"vwv.native": a.Native,
	}
	if a.WaitReady {
		meta["vwv.ready"] = "page"
	}
	keys := make([]string, 0, len(meta))
	for k, v := range meta {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		app.Child("meta-data").Set("name", idName, Str(k)).Set("value", idValue, Str(meta[k]))
	}

	act := app.Child("activity")
	act.Set("name", idName, Str("vwv.Main"))
	act.Set("exported", idExported, Bool(true))
	act.Set("launchMode", idLaunchMode, Hex(launchSingleTask))
	act.Set("configChanges", idConfigChanges, Hex(configChanges))
	act.Set("windowSoftInputMode", idSoftInput, Hex(adjustResize))

	launcher := act.Child("intent-filter")
	launcher.Child("action").Set("name", idName, Str("android.intent.action.MAIN"))
	launcher.Child("category").Set("name", idName, Str("android.intent.category.LAUNCHER"))

	if a.Scheme != "" {
		deep := viewFilter(act)
		deep.Child("data").Set("scheme", idScheme, Str(a.Scheme))
	}
	for _, h := range a.Links {
		link := viewFilter(act).Set("autoVerify", idAutoVerify, Bool(true))
		link.Child("data").Set("scheme", idScheme, Str("https")).Set("host", idHost, Str(h))
	}

	if a.has("background") {
		svc := app.Child("service")
		svc.Set("name", idName, Str("vwv.Socket"))
		svc.Set("exported", idExported, Bool(false))
		svc.Set("foregroundServiceType", idForegroundService, Hex(fgsSpecialUse))
		about := a.Background
		if about == "" {
			about = a.Name
		}
		svc.Child("property").
			Set("name", idName, Str("android.app.PROPERTY_SPECIAL_USE_FGS_SUBTYPE")).
			Set("value", idValue, Str(about))

		boot := app.Child("receiver")
		boot.Set("name", idName, Str("vwv.Boot"))
		boot.Set("exported", idExported, Bool(true))
		f := boot.Child("intent-filter")
		f.Child("action").Set("name", idName, Str("android.intent.action.BOOT_COMPLETED"))
		f.Child("action").Set("name", idName, Str("android.intent.action.MY_PACKAGE_REPLACED"))
	}

	// Постоянный VPN системы (Always-on) не поддержан: туннель настраивает
	// нативная программа, без неё служба поднять его не может.
	if a.has("vpn") {
		vpn := app.Child("service")
		vpn.Set("name", idName, Str("vwv.Vpn"))
		vpn.Set("exported", idExported, Bool(false))
		vpn.Set("permission", idPermission, Str("android.permission.BIND_VPN_SERVICE"))
		vpn.Child("intent-filter").Child("action").Set("name", idName, Str("android.net.VpnService"))
		vpn.Child("meta-data").
			Set("name", idName, Str("android.net.VpnService.SUPPORTS_ALWAYS_ON")).
			Set("value", idValue, Bool(false))
	}

	if a.has("listen") {
		mic := app.Child("service")
		mic.Set("name", idName, Str("vwv.Mic"))
		mic.Set("exported", idExported, Bool(false))
		mic.Set("foregroundServiceType", idForegroundService, Hex(fgsMicrophone))
	}

	if a.has("install") {
		p := app.Child("provider")
		p.Set("name", idName, Str("vwv.Provider"))
		p.Set("exported", idExported, Bool(false))
		p.Set("authorities", idAuthorities, Str(a.ID+".vwv.files"))
		p.Set("grantUriPermissions", idGrantURIPermissions, Bool(true))
	}
	return m
}

func viewFilter(act *Node) *Node {
	f := act.Child("intent-filter")
	f.Child("action").Set("name", idName, Str("android.intent.action.VIEW"))
	f.Child("category").Set("name", idName, Str("android.intent.category.DEFAULT"))
	f.Child("category").Set("name", idName, Str("android.intent.category.BROWSABLE"))
	return f
}

// networkConfig — res/xml/network_security_config.xml: http только этим хостам.
func networkTree(hosts []string) *Node {
	root := &Node{Name: "network-security-config"}
	dc := root.Child("domain-config").SetPlain("cleartextTrafficPermitted", Bool(true))
	for _, h := range hosts {
		d := dc.Child("domain").SetPlain("includeSubdomains", Bool(false))
		d.Text = h
	}
	return root
}

func networkConfig(hosts []string) []byte {
	return Marshal(networkTree(hosts))
}

// Host — хост адреса (для App Links по адресу сайта).
func Host(site string) string {
	u, err := url.Parse(site)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}
