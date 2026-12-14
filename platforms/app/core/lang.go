package core

import (
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
)

// Язык текстов программы — язык системы: "ru" или "en", правило то же, что у страницы
// (front/src/lib/i18n.js). До страницы — то, что нашла платформа (SetLang в main); дальше —
// заголовок X-Lang каждого запроса страницы: у неё navigator.languages — тот же язык системы.
//
// Тексты в коде — русские. T переводит их на выходе: ошибки ответа (fail), состояние привязки,
// причины запроса отпечатка, кнопки по умолчанию, окна и трей. Составные ошибки («сайт недоступен:
// …») переводятся по кускам, поэтому куски — отдельными строками enParts.
var lang atomic.Value // string

// SetLang — язык по коду системы или страницы: "ru", "ru-RU", "en-US"…
func SetLang(code string) {
	l := "en"
	if c := strings.ToLower(code); c == "ru" || strings.HasPrefix(c, "ru-") || strings.HasPrefix(c, "ru_") {
		l = "ru"
	}
	lang.Store(l)
}

// Lang — "ru" или "en"; не задан — "en".
func Lang() string {
	if l, _ := lang.Load().(string); l != "" {
		return l
	}
	return "en"
}

// T — текст на языке программы: точная фраза из enText, иначе замена известных кусков enParts.
func T(s string) string {
	if s == "" || Lang() == "ru" {
		return s
	}
	if v, ok := enText[s]; ok {
		return v
	}
	for _, p := range enParts {
		s = strings.ReplaceAll(s, p[0], p[1])
	}
	return s
}

// withLang — язык из заголовка X-Lang запроса страницы.
func withLang(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l := r.Header.Get("X-Lang"); l != "" {
			SetLang(l)
		}
		h.ServeHTTP(w, r)
	})
}

// enText — целые фразы: короткие слова, форматы со %s и подписи.
var enText = map[string]string{
	"Разрешить": "Allow",
	"Запретить": "Deny",
	"отменить":  "revoke",
	"продлить":  "extend",
	"Выход":     "Quit",

	"Открыть vAuth":                     "Open vAuth",
	"Убрать в строку меню":              "Hide to Menu Bar",
	"Перенос «%s» на другое устройство": "Transfer “%s” to another device",

	// тестовый проект (demo.go)
	"Тестовый проект":          "Test project",
	"Проверка vAuth без сайта": "Try vAuth without a website",
	"Вход в панель":            "Panel sign-in",
	"Тестовый вопрос: так выглядит запрос на вход. Ответ никуда не отправляется.": "Test request: this is what a sign-in request looks like. The answer is not sent anywhere.",
	"Страна":       "Country",
	"Нидерланды":   "Netherlands",
	"Браузер":      "Browser",
	"Пользователь": "User",

	"Для окна vAuth нужен Microsoft Edge WebView2 Runtime — в системе его нет.\n\nОткрыть страницу загрузки?": "vAuth needs Microsoft Edge WebView2 Runtime, which is not installed.\n\nOpen the download page?",

	"Не найден WebKitGTK: установите пакет webkit2gtk-4.1 (Arch: webkit2gtk-4.1, Debian и Ubuntu: libwebkit2gtk-4.1-0, Fedora: webkit2gtk4.1).": "WebKitGTK not found: install webkit2gtk-4.1 (Arch: webkit2gtk-4.1, Debian and Ubuntu: libwebkit2gtk-4.1-0, Fedora: webkit2gtk4.1).",

	"Не удалось загрузить WebKit: vAuth нужен macOS 12 или новее на Apple Silicon.": "Could not load WebKit: vAuth needs macOS 12 or newer on Apple Silicon.",
}

// enParts — фразы ошибок и их куски; длинные заменяются раньше коротких (init).
var enParts = [][2]string{
	// сайт простого режима
	{"сертификат сайта не тот, что при привязке — привяжите проект заново", "the site's certificate differs from the one at pairing — pair the project again"},
	{"сертификат не подтверждён (самоподписанный, а в QR нет отпечатка — обновите сайт или программу)", "certificate not trusted (self-signed and the QR has no fingerprint — update the site or the app)"},
	{"по этому адресу отвечают без https", "this address answers without https"},
	{"не отвечает (порт закрыт фаерволом или адрес не тот)", "no response (port blocked by a firewall or wrong address)"},
	{"сайт недоступен", "site unreachable"},
	{"сайт ответил не JSON", "the site did not reply with JSON"},
	{"сайт ответил HTTP", "the site replied HTTP"},
	{"сайт не прислал id привязки", "the site did not send a pairing id"},
	{"подпись испорчена", "signature is corrupted"},

	// сервер проекта
	{"нет связи с сервером проекта", "no connection to the project server"},
	{"сервер проекта недоступен", "project server unreachable"},
	{"сервер проекта сбрасывает сессию — попробуйте ещё раз", "the project server keeps resetting the session — try again"},
	{"ключ проекта испорчен", "project key is corrupted"},

	// привязка
	{"привязка устарела — отсканируйте код заново", "the pairing has expired — scan the code again"},
	{"страница не дала ключ отпечатка", "the page did not provide a fingerprint key"},
	{"привязки нет", "no such pairing"},
	{"папки нет", "no such folder"},
	{"нужно название папки", "a folder name is required"},
	{"имя длиннее 64 знаков", "the name is longer than 64 characters"},
	{"неверное имя иконки", "invalid icon name"},
	{"отпечаток не подтверждён", "fingerprint not confirmed"},
	{"на этом устройстве нет биометрии, а проект требует подтверждать ею", "this device has no biometrics, but the project requires them"},
	{"ключ не ECDSA", "the key is not ECDSA"},
	{"ключами на Android ведает страница", "on Android the page manages the keys"},

	// перенос
	{"нет привязанных проектов", "no paired projects"},
	{"ключ в железе телефона — привяжите проект на новом устройстве заново", "the key is stored in the phone's hardware — pair the project again on the new device"},
	{"ключ испорчен", "the key is corrupted"},
	{"уже привязан", "already paired"},
	{"данные испорчены", "the data is corrupted"},
	{"проект от новой версии vAuth — обновите программу", "the project comes from a newer vAuth — update the app"},
	{"ключ отпечатка не заведён", "no fingerprint key set up"},
	{"это не код переноса vAuth", "this is not a vAuth transfer code"},
	{"код переноса испорчен", "the transfer code is corrupted"},
	{"тестовый проект не переносится — привяжите его заново", "the test project is not transferred — pair it again"},
	{"это не тестовый проект", "this is not a test project"},

	// база и запуск
	{"программа уже запущена", "the app is already running"},
	{"запись испорчена", "a record is corrupted"},
	{"ключ базы не защитить", "cannot protect the database key"},
	{"ключ базы не открыть (другой пользователь или компьютер?)", "cannot open the database key (another user or computer?)"},
	{"ключ базы испорчен", "the database key is corrupted"},
	{"не создать папку", "cannot create folder"},
	{"Нет папки для данных vAuth:", "No data folder for vAuth:"},
	{"vAuth не запустился:", "vAuth failed to start:"},
	{"Не удалось открыть окно vAuth:", "Could not open the vAuth window:"},
	{"Открыть страницу загрузки WebView2 Runtime?", "Open the WebView2 Runtime download page?"},

	// запросы страницы
	{"это не картинка", "not an image"},
	{"неверный запрос", "invalid request"},
}

func init() {
	sort.SliceStable(enParts, func(i, j int) bool { return len(enParts[i][0]) > len(enParts[j][0]) })
}
