package core

import (
	"encoding/json"
	"image"

	"vwebview/engine/domain"
)

// AppOptions — настройки приложения.
type AppOptions struct {
	// ID — постоянный идентификатор приложения. Непустой включает единственный
	// экземпляр: второй запуск отдаёт аргументы первому и получает
	// ErrAlreadyRunning.
	ID string
	// DataDir — каталог данных движка (кеш, куки, localStorage). Пусто —
	// %LOCALAPPDATA%\<ID или имя exe>\WebView2. В macOS каталог выбирает
	// WebKit сам (~/Library/WebKit), а с ID на macOS 14+ у приложения своё
	// хранилище.
	DataDir string
	// RuntimeDir — движок фиксированной версии рядом с приложением. Пусто —
	// установленный в систему. Только Windows.
	RuntimeDir string
	// BrowserArgs — дополнительные ключи движка, через пробел. Только Windows.
	BrowserArgs string
	// KeepRunning — не выходить, когда закрыто последнее окно (живёт трей).
	KeepRunning bool
	// OnSecondInstance — повторный запуск: его аргументы командной строки.
	// Вызывается на потоке окон. В macOS сюда же приходят щелчок по значку в
	// Dock (пустой список) и ссылки своей схемы и открытые файлы (адреса и
	// пути): их система отдаёт запущенному экземпляру.
	OnSecondInstance func(args []string)
	// OnPushToken — ответ на App.RegisterPush: токен устройства в APNs (его
	// приложение отдаёт своему серверу, тот шлёт по нему пуши) или ошибка.
	// Токен может смениться — iOS тогда присылает новый сюда же. Только iOS;
	// вызывается на потоке окон.
	OnPushToken func(token []byte, err error)
	// OnNotification — человек нажал на уведомление. userInfo — его данные в
	// JSON: у пуша весь payload APNs (aps и свои ключи), у локального — то, что
	// в нём было. Приходит и при холодном старте, если приложение запустилось
	// этим нажатием. Только iOS; вызывается на потоке окон.
	OnNotification func(userInfo json.RawMessage)
	// OnRemoteNotification — тихий пуш (aps.content-available): система
	// разбудила приложение в фоне, userInfo — весь payload APNs в JSON. Когда
	// функция вернётся, система узнаёт, что работа сделана, и может снова
	// усыпить приложение — на всё у неё около 30 секунд. Нужен фоновый режим
	// remote-notification (право background-notifications в app.json). Только
	// iOS; вызывается на потоке окон.
	OnRemoteNotification func(userInfo json.RawMessage)
}

// WindowOptions — настройки окна. Размеры и координаты — логические пиксели.
type WindowOptions struct {
	Title string
	// Width, Height — размер содержимого. Ноль — 1024×768.
	Width, Height       int
	MinWidth, MinHeight int
	// Position — положение окна. nil или точка вне экранов — по центру.
	Position *domain.Point

	// Frameless — без системной рамки: заголовок рисует страница.
	Frameless bool
	// CoverMenuBar — macOS, вместе с Frameless: окно может закрывать строку меню —
	// развёрнутое и перетащенное на неё (пока в фокусе). Окно тогда без заголовка: тень,
	// скруглённые углы, разворот и перетаскивание — свои, без прилипания к краям экрана.
	// В других системах ничего не делает.
	CoverMenuBar bool
	// Shaped — Windows, вместе с Frameless (и не Fixed): форму окна рисует страница. У окна нет
	// своего фона, системных рамки, тени и скругления; прозрачное на странице (фон html и body,
	// углы с border-radius) прозрачно и на экране, со сглаженными краями. Края тянутся на
	// 6 px внутрь от края окна. Страница выводится через DirectComposition (движок 1.0.774+),
	// перетаскивание файлов в страницу в этом режиме не работает. В других системах ничего не
	// делает.
	Shaped bool
	// Fixed — размер окна не меняется.
	Fixed bool
	// Transparent — прозрачный фон: видно то, что под окном.
	Transparent bool
	AlwaysOnTop bool
	// SkipTaskbar — без кнопки на панели задач.
	SkipTaskbar bool
	// NoActivate — показ окна не забирает фокус (карточки уведомлений).
	NoActivate bool
	// Hidden — создать скрытым; показать — Show.
	Hidden    bool
	Maximized bool
	// Dark — тёмная системная рамка (для окон с рамкой).
	Dark bool
	// Background — цвет окна до первого кадра страницы.
	Background domain.Color
	Icon       image.Image

	// Parent — встроить в чужое окно: HWND (Windows) или NSView (macOS). Без рамки, кнопки на
	// панели задач и иконки; место внутри родителя — SetFrame. Оконные методы (Minimize,
	// SetTitle, SetBounds…) у встроенного ничего не делают; закрытие родителя закрывает и
	// его. На выход приложения после последнего окна встроенные не влияют.
	Parent uintptr
	// Profile — своё окружение движка (App.NewProfile): папка данных, ключи, прокси. nil —
	// окружение приложения.
	Profile *Profile

	// URL или HTML — что открыть сразу.
	URL  string
	HTML string
	// Init — скрипты, выполняемые в каждом документе до его собственных.
	Init []string

	DevTools bool
	// NoContextMenu — без контекстного меню движка.
	NoContextMenu bool
	// NoInputAccessory — без полосы над клавиатурой (стрелки по полям и
	// «Готово»), которую WebKit добавляет к полям страницы: клавиатура как в
	// обычном приложении. Только iOS.
	NoInputAccessory bool
	// Zoom — масштаб страницы колесом и Ctrl+±.
	Zoom bool
	// NoBrowserKeys — без сочетаний браузера (Ctrl+F, Ctrl+P, F5, …).
	NoBrowserKeys bool
	// TitleFromPage — заголовок окна берётся из document.title.
	TitleFromPage bool
	// TrustOrigin — каким источникам доступен мост (invoke и команды окна).
	// nil — всем.
	TrustOrigin func(origin string) bool

	// OnNavigate — переход на адрес; false отменяет его.
	OnNavigate func(w *Window, url string) bool
	// OnNewWindow — страница открывает новое окно (target=_blank, window.open).
	// Задан — окно движка не создаётся.
	OnNewWindow func(w *Window, url string)
	// OnLoad — страница догрузилась (ok) или не загрузилась.
	OnLoad func(w *Window, url string, ok bool)
	// OnTitle — у страницы сменился document.title.
	OnTitle func(w *Window, title string)
	// OnCertError — сертификат сайта не прошёл проверку системы (самоподписанный, чужое имя,
	// истёк): der — сертификат сервера. true — пустить (до перезапуска окружения), false —
	// страница ошибки движка. Зовётся на потоке окон и ждать человека не должна: отказать,
	// спросить, а после согласия — Reload. nil — всегда отказ.
	OnCertError func(w *Window, url string, der []byte) bool
	// OnPermission — страница просит разрешение.
	OnPermission func(w *Window, kind domain.Permission, origin string) domain.Decision
	// OnDownload — страница скачивает файл: путь, куда его сохранить. Пусто —
	// в «Загрузки» под предложенным именем, "-" — не скачивать. Только macOS:
	// в Windows загрузками ведает WebView2.
	OnDownload func(w *Window, url, name string) string
	// OnClose — окно просят закрыть; false оставляет его открытым.
	OnClose   func(w *Window) bool
	OnFocus   func(w *Window, focused bool)
	OnResize  func(w *Window)
	OnMove    func(w *Window)
	OnDestroy func(w *Window)
}

// TrayOptions — значок в области уведомлений.
type TrayOptions struct {
	Icon          image.Image
	Tooltip       string
	OnClick       func()
	OnDoubleClick func()
	// Menu — меню по правой кнопке.
	Menu []MenuItem
}

// MenuItem — пункт меню. Separator — разделитель, остальные поля не нужны.
type MenuItem struct {
	Label     string
	Disabled  bool
	Checked   bool
	Separator bool
	OnClick   func()
}

// closer — то, что приложение закрывает при выходе: окна и значки трея.
type closer interface{ Destroy() }
