# vwebview

Сайт как приложение: окно с системным веб-движком и мост между страницей и Go. Только стандартная библиотека Go — без cgo, без Rust, без npm.

| Платформа | Статус | Сборка |
|---|---|---|
| Windows (x64, ARM64) | готово, WebView2 | `go build` |
| macOS (Apple Silicon, 12+) | готово, WebKit (WKWebView) | `go run vwebview/cmd/vapp` или `macapp.Build` |
| Android | готово, системный WebView | `go run vwebview/cmd/vapk` или `apk.Build` |
| iOS (15+) | окно, мост, Serve, Bind/Emit; WebKit (WKWebView) | `go run vwebview/cmd/vipa` или `macapp.BuildIOS` |
| Linux (amd64, arm64) | готово, WebKitGTK (GTK 3) | `go build` |
Для сборки нужен только Go 1.22+.

## Подключение

Пакет лежит рядом с приложением, со своим `go.mod`:

```go
// go.mod приложения
require vwebview v0.0.0-00010101000000-000000000000

replace vwebview => ../vwebview
```

## Windows

```go
package main

import (
	"encoding/json"

	"vwebview"
)

func main() {
	app, err := vwebview.New(vwebview.AppOptions{ID: "my.app"})
	if err != nil {
		panic(err)
	}
	win, _ := app.NewWindow(vwebview.WindowOptions{
		Title: "Моё приложение", Width: 1024, Height: 768,
		URL: "https://example.com",
	})
	win.Bind("hello", func(args json.RawMessage) (any, error) {
		return "привет из Go", nil
	})
	app.Run()
}
```

`New` и `Run` зовут из `main`: поток окон — главный поток программы. Остальное безопасно из любой горутины.

В странице:

```js
await vwebview.invoke('hello', { name: 'страница' }) // Go-функция из Bind
vwebview.on('tick', (v) => {})                       // события из win.Emit
await vwebview.paths(e.dataTransfer.files)           // пути перетащенных файлов и папок (Windows)
vwebview.window.minimize() / maximize() / close() / drag()
```

Что умеет:
- **Окно** (`WindowOptions`): без рамки (`Frameless`, перетаскивание за `-webkit-app-region: drag`; края тянет система, а не страница — на Windows левый, правый и нижний край — невидимая системная рамка снаружи окна, верхний — тонкая полоса поверх содержимого; `Shaped` на Windows — форму окна рисует страница: у окна нет своего фона, системных рамки, тени и скругления, прозрачное на странице прозрачно и на экране со сглаженными краями — скругления, тень, любой контур делает CSS; страница идёт через DirectComposition, мышь окно передаёт движку само, края тянутся на 6 px внутрь от края, перетаскивание файлов в страницу в этом режиме не работает), прозрачное, поверх всех, скрытое, тёмная рамка, цвет до первого кадра.
- **Страница**: `Init` (скрипты до скриптов страницы), `SetZoom` (масштаб, 1 — как есть), `Serve` (свой `http.Handler` на адрес — страница без сервера), `TrustOrigin` (кому доступен мост).
- **События**: `OnNavigate`, `OnNewWindow`, `OnLoad`, `OnPermission`, `OnClose` и другие.
- **Приложение**: единственный экземпляр (`AppOptions.ID`, `OnSecondInstance`), трей (`app.NewTray`) с меню.
- **Система** (пакет `vwebview/system`): открыть ссылку, показать в проводнике, диалоги, шифрование DPAPI, автозапуск, своя схема ссылок, время простоя, версия ОС.

Иконка и манифест exe — без сторонних инструментов:

```
go run vwebview/cmd/vres -png icon.png -o rsrc_windows_amd64.syso
# со сведениями о файле (свойства → «Подробно»): версия, описание, название, права
go run vwebview/cmd/vres -png icon.png -info version.json -o rsrc_windows_amd64.syso
```

`version.json` — `{"version":"1.2.3","product":"…","description":"…","company":"…","copyright":"…","file":"app.exe"}`.

`go build` сам подхватит `.syso`. Если WebView2 в системе нет, `vwebview.RuntimeVersion()` вернёт `ErrNoRuntime`; ссылка на установщик — `vwebview.RuntimeSetupURL`.

**Данные браузера рядом с exe (рекомендуется).** Без `DataDir` кеш, куки и `localStorage` лежат в `%LOCALAPPDATA%\<ID>\WebView2`: при удалении папки с программой они остаются в системе, а при переносе программы на другой компьютер не едут вместе с ней. Лучше держать их рядом с exe, в `data\webview`:

```go
exe, _ := os.Executable()
app, err := vwebview.New(vwebview.AppOptions{
	ID:      "my.app",
	DataDir: filepath.Join(filepath.Dir(exe), "data", "webview"),
})
```

Папка должна быть доступна на запись: если программа ставится в `Program Files`, оставь `DataDir` пустым.


## macOS

Тот же код, что для Windows, работает на Mac с Apple Silicon (macOS 12+). Ни cgo, ни Xcode, ни сторонних библиотек не нужно, а собирать можно с любой системы, в том числе с Windows.

### Быстрый старт

1. **Опиши приложение** в `app.json`. Это тот же файл, что для Android, с разделом `mac`:

   ```json
   {
     "id": "com.example.myapp",
     "name": "Моё приложение",
     "scheme": "myapp",
     "permissions": ["camera", "microphone", "location", "screen", "notifications"],
     "mac": {
       "usage": {
         "camera": "Для видеозвонков.",
         "microphone": "Для голосовых сообщений.",
         "location": "Чтобы показать ближайшие магазины."
       }
     }
   }
   ```

   В `permissions` перечисли только то, что странице действительно нужно (подробнее в разделе «Разрешения»). Тексты в `usage` macOS покажет человеку, когда будет спрашивать разрешение.

2. **Собери `.app`** одной командой. `vapp` сам соберёт программу под `darwin/arm64`, положит иконку, `Info.plist` и подпишет:

   ```
   go run vwebview/cmd/vapp -app app.json -icon icon.png -pkg ./cmd/myapp \
       -version 1.2.3 -build 7 -o build -zip build/MyApp.zip
   ```

   Иконка — квадратный PNG, лучше 1024×1024. `-version` — версия для человека, `-build` — номер сборки, растёт с каждой.

3. **Перенеси на Mac.**
   - **Собирал на Mac:** приложение уже лежит в `build/Моё приложение.app`.
   - **Собирал на Windows:** переноси zip (`-zip`), а не папку `.app`. В zip сохраняется право на запуск, а при копировании папки с Windows оно теряется, и программа внутри портится. Тогда macOS пишет «incorrect executable format» или `exec format error`.

4. **Запусти** на Mac:

   ```
   unzip -o MyApp.zip
   xattr -cr "Моё приложение.app"
   open "Моё приложение.app"
   ```

   `xattr -cr` снимает карантин, который macOS ставит на всё скачанное. Без подписи Developer ID без этого приложение не откроется.

Пока идёт разработка, программу можно запускать и голым файлом из терминала: `GOOS=darwin GOARCH=arm64 go build -o myapp ./cmd/myapp`, затем `./myapp`. Окно, мост и `Serve` работают и так. Камера, микрофон, геопозиция и уведомления работают только в `.app`: им нужен `Info.plist` с текстами запросов.

### Разрешения

Что странице можно, решает разработчик в `permissions` в `app.json`. Чего нет в списке, приложение странице не даст: запрос отклоняется ещё до `OnPermission`.

| В `permissions` | Что получает страница | Вид в `OnPermission` |
|---|---|---|
| `camera`, `microphone` | `navigator.mediaDevices.getUserMedia` | `PermissionCamera`, `PermissionMicrophone` |
| `location` | `navigator.geolocation` | `PermissionGeolocation` |
| `screen` | `getDisplayMedia`, выбор экрана или окна — системный | `PermissionScreen` |
| `notifications` | `Notification` на системных уведомлениях macOS | `PermissionNotifications` |
| `files` | ничего нового: это свои тексты вопросов macOS о папках (см. ниже) | — |

**Файлы.** Программа на Go работает с диском как любая программа macOS: пакеты `os`, `io/fs`, `path/filepath`, а странице это отдаётся через `Bind`. Песочницы нет. Ограничивает только сама macOS:
- **«Рабочий стол», «Документы», «Загрузки», iCloud Drive, флешки и сетевые диски** — при первом обращении macOS спросит человека. С `files` в `permissions` вопрос будет с твоим текстом из `mac.usage.files`, без него — общими словами.
- **Файлы, выбранные в «Открыть» или «Сохранить как» либо перетащенные в окно**, доступны всегда.
- **Чужие защищённые данные** (почта, сообщения, история Safari) доступны только с «Полным доступом к диску». Его программа запросить не может, человек включает его сам. Проверить и открыть нужный раздел: `vwebview.privacy.status('files')` и `vwebview.privacy.open('files')`.

У самой страницы прямого доступа к файлам нет: API `showOpenFilePicker` и `showDirectoryPicker` в WebKit нет.

Без разрешений работают:
- **полный экран** (`requestFullscreen`, выход — Esc);
- **скачивание файлов** — в «Загрузки», а если задан `OnDownload`, то туда, куда он скажет;
- **автовоспроизведение**.

Чего в WebKit нет совсем: MIDI, USB, Bluetooth, датчики, File System Access, локальные шрифты.

**Как спрашивает macOS.** Каждое разрешение macOS спрашивает у человека один раз, при первом запросе страницы. Ответ она запоминает навсегда. Если человек отказал, повторно спросить не может никто, ни наше приложение, ни Safari. Вернуть доступ можно только в «Системных настройках». Поэтому на отказ стоит отвечать кнопкой, которая открывает нужный раздел:

```js
const state = await vwebview.privacy.status('camera') // granted, denied, restricted, not-determined, unknown
if (state === 'denied' || state === 'restricted') {
  showMessage('Камера выключена в настройках')
  settingsButton.onclick = () => vwebview.privacy.open('camera') // откроет «Конфиденциальность → Камера»
}
```

Для `privacy.status` и `privacy.open` подходят `camera`, `microphone`, `location`, `screen`, `notifications` и `files` («Полный доступ к диску»). Из Go то же самое делают `system.PrivacyStatus(kind)` и `system.OpenPrivacySettings(kind)`. В Windows открывается раздел «Конфиденциальность» параметров, но состояние там всегда `unknown`.

**Уведомления.** Страница пользуется обычным API:

```js
if (await Notification.requestPermission() === 'granted') {
  new Notification('Заказ готов', { body: 'Заберите на кассе', tag: 'order-42' })
}
```

Из Go — `system.RequestNotifications()` (спросить и дождаться ответа человека) и `system.Notify(title, body, tag)`. Уведомление с тем же `tag` заменяет прежнее. Уведомления показываются и когда окно активно. Наклейку на значке в Dock (`Window.SetOverlay`) macOS показывает, только если в «Настройки → Уведомления → приложение» разрешены наклейки.

**Голый файл без бандла:** камера, микрофон и геопозиция закрыты (без текста запроса macOS убила бы приложение), уведомлений нет совсем.

### Подпись

| Как | Флаги `vapp` | Кому открывается |
|---|---|---|
| ad-hoc | без флагов | на своём Mac; у других — после `xattr -cr` |
| Developer ID средствами Go | `-cert dev.pem -key dev.pem` | всем; подписывать можно с любой системы, в том числе с Windows |
| Developer ID системным `codesign` | `-identity "Developer ID Application: Имя (TEAMID)"` | всем; подписывать только на Mac, сертификат из связки ключей |

Подпись сертификатом включает hardened runtime, кладёт entitlements для разрешений из `permissions` и ставит метку времени Apple; без метки (`-timestamp none`) нотаризация подпись не примет. Сертификат и ключ передаются в PEM. Из связки ключей их достают экспортом в `.p12` и командой `openssl pkcs12 -in dev.p12 -nodes -out dev.pem`: ключ и сертификат окажутся в одном файле, его можно отдать в оба флага. Промежуточные сертификаты Apple `vapp` скачивает сам по ссылке из сертификата.

Нотаризация делается на Mac системными `notarytool` и `stapler`. Один раз выполни `xcrun notarytool store-credentials профиль`, дальше добавляй к команде `vapp` флаг `-notarize профиль`. Нотаризованное приложение открывается у всех без `xattr`.

Связка ключей (`system.Protect`) узнаёт приложение по подписи. У ad-hoc-подписи она новая на каждой сборке, поэтому после пересборки macOS один раз спросит пароль («Разрешить»). С Developer ID этого не будет.

### Поле `mac` в `app.json`

| Поле | Смысл |
|---|---|
| `usage` | тексты запросов: `camera`, `microphone`, `location`, `files`; без них — общие английские |
| `minimum` | `LSMinimumSystemVersion`, по умолчанию 12.0 |
| `category` | категория в Finder и App Store (`public.app-category.productivity`) |
| `agent` | без значка в Dock (`LSUIElement`) — приложение из строки меню |
| `copyright` | строка об авторских правах |
| `executable` | имя файла в `Contents/MacOS`, по умолчанию `name` |
| `plist`, `entitlements` | свои ключи `Info.plist` и подписи как есть |

### Удаление и сброс

macOS не чистит за удалённым приложением ни данные, ни ответы на разрешения. Новая сборка с тем же `id` получит их обратно. Полный сброс для `com.example.myapp`:

```
tccutil reset All com.example.myapp                                   # камера, микрофон, запись экрана
security delete-generic-password -s vwebview.protect -a com.example.myapp  # ключ system.Protect
rm -rf ~/Library/WebKit/com.example.myapp ~/Library/Caches/com.example.myapp \
       ~/Library/HTTPStorages/com.example.myapp \
       "$HOME/Library/Saved Application State/com.example.myapp.savedState"
```

Уведомления и геопозицию сбрасывают руками в «Системных настройках»: «Уведомления» и «Конфиденциальность и безопасность → Службы геолокации». Агента автозапуска убирает `system.SetAutostart(name, false)`.

### Если что-то не так

| Что видно | Почему и что делать |
|---|---|
| «incorrect executable format», `exec format error` | `.app` скопирован с Windows папкой: переноси zip (`-zip`), собирай заново |
| «не удалось проверить разработчика», приложение не открывается | карантин: `xattr -cr App.app` или подпись Developer ID с нотаризацией |
| Камера: «not allowed by the user agent» без вопроса | доступ уже запрещён в настройках: `vwebview.privacy.open('camera')` или `tccutil reset Camera <id>` |
| `navigator.mediaDevices` нет | запуск голым файлом или нет `camera` в `permissions` |
| Уведомлений нет, `Notification.permission` — `denied` | «Системные настройки → Уведомления → приложение» → разрешить |
| Наклейки на значке нет | там же разрешить «Наклейки» |
| Вопрос пароля связки ключей после сборки | ad-hoc-подпись новая: «Разрешить»; с Developer ID не повторится |

### Отличия от Windows

- **Свои адреса (`Serve`).** WebKit не даёт перехватывать `https`, поэтому внутри движка `https://app.localhost/` превращается в `vwv-https://app.localhost/`. Наружу (`OnNavigate`, `URL`, `TrustOrigin`) адрес уходит в прежнем виде. Страница при этом считается защищённой (`isSecureContext`). Ссылки внутри страницы лучше делать относительными: абсолютную ссылку на свой адрес окно переводит само, а картинки и запросы по абсолютному `https://app.localhost/…` ушли бы в сеть. Куки (`Set-Cookie`) на своей схеме не работают.
- **Окно без рамки.** Заголовок остаётся, но он прозрачный и без кнопок, поэтому система сама даёт скруглённые углы, тень и растягивание за края. Тянуть окно можно за элементы с атрибутом `data-vwebview-drag` или CSS-свойством `--vwebview-drag: drag`. Свойство `-webkit-app-region` WebKit не понимает.
- **Окно поверх строки меню (`CoverMenuBar`, вместе с `Frameless`).** Развёрнутое окно занимает экран до самого верха, низ — над Dock; окно можно и затащить наверх. Пока оно в фокусе и заходит на строку меню, оно выше неё (`NSMainMenuWindowLevel + 2`) и закрывает её; ушло из фокуса — строка снова видна. Для этого окно без заголовка: с заголовком, даже прозрачным, система держит его под строкой меню. Тень и скруглённые углы — свои (у развёрнутого углы прямые), разворот и перетаскивание — свои, без прилипания к краям экрана. На ходу — `Window.SetCoverMenuBar(on)`; после переключения разворот остаётся своим и без флага (под строку меню). В других системах ничего не делает.
- **Dock.** `SetIcon` меняет значок приложения в Dock, `SetOverlay` — наклейку на нём (текст `description`), `Flash` — прыжки значка до активации. `SkipTaskbar` убирает окно из меню «Окно» и из Cmd+`.
- **`OnSecondInstance`.** Кроме повторного запуска сюда приходят щелчок по значку в Dock (пустой список), ссылки своей схемы и открытые приложением файлы.
- **DevTools** — инспектор Safari: «Проверить элемент» в контекстном меню или `OpenDevTools`.
- **Главное меню** (программа, «Правка», «Окно») ставится само: без него в WebView не работают Cmd+C, Cmd+V и Cmd+Q.
- **`vwebview.paths`** находит пути по имени и размеру среди перетащенных в окно и выбранных в `<input type=file>` файлов: сами пути WebKit странице не отдаёт.
- **`system`:**
  - `Protect` хранит ключ AES-256 в связке ключей;
  - `SetAutostart` пишет агента в `~/Library/LaunchAgents`;
  - `RegisterScheme` назначает бандл обработчиком схемы, объявленной в `Info.plist` (`scheme` в `app.json`);
  - диалоги, вызванные с другой горутины, ждут цикл `App.Run`.
- **Только Windows:** `DataDir`, `RuntimeDir` и `BrowserArgs`. **Только macOS:** `OnDownload`.

Вызовы Objective-C идут через свою прослойку `platform/darwin/objc`: переходники на ассемблере arm64 к `objc_msgSend` и функциям C, а обратные вызовы системы в Go — через `runtime·cgocallback`, как у cgo. Её тесты (`go test ./platform/darwin/objc`) запускаются на Mac.

## Linux

Тот же код, что для Windows и macOS, на amd64 и arm64. Сборка — обычный `go build` (`GOOS=linux`, без cgo, в том числе с Windows). Системные библиотеки подгружаются при запуске через `dlopen` — своя прослойка `platform/linux/ffi` (переходники на ассемблере и обратные вызовы, как у cgo).

Что нужно в системе:

| Библиотека | Для чего | Если нет |
|---|---|---|
| GTK 3, WebKitGTK (`webkit2gtk-4.1`, запасной — `4.0`) | окна и движок | `New` отвечает `ErrNoRuntime` |
| `libayatana-appindicator3` (или `libappindicator3`) | трей | `NewTray` — `ErrUnsupported` |
| `libsecret` (GNOME Keyring, KWallet) | `system.Protect` | ошибка `Protect` |

Работают окно (без рамки, прозрачное, поверх всех, полный экран), мост, `Serve` (как на macOS — внутри движка схема `vwv-https`), `SetZoom`, единственный экземпляр (общий с macOS код на unix-сокете), трей, а из `system` — ссылки и файловый менеджер (`xdg-open`), диалоги GTK, `Protect` через Secret Service, автозапуск (`.desktop` в `~/.config/autostart`), версия ядра, ожидание процесса.

Нет в Linux: встраивания (`Parent`, `SetParent`, `Capture`), профилей, `SetBackdrop`, `SetOverlay`, своей схемы ссылок (`RegisterScheme`), `Notify`, `OpenPrivacySettings` и времени простоя — `ErrUnsupported` или пустая операция.

## Android

Код Android-приложения — общая прокладка (`platform/android/shim.apk`, уже в git). Под каждое приложение Go пишет манифест, ресурсы и подпись. Само приложение описывается одним `app.json`:

```json
{
  "id": "com.example.app",
  "name": "Моё приложение",
  "site": "https://example.com",
  "scheme": "myapp",
  "links": ["example.com"],
  "color": "#0d0d12",
  "accent": "#1987b6",
  "health": "/api/health",
  "waitReady": false,
  "userAgent": "myapp",
  "permissions": ["microphone", "camera", "notifications", "background", "install"],
  "cleartext": ["10.0.2.2"],
  "background": "Зачем приложению фоновое соединение (для магазина)"
}
```

| Поле | Смысл |
|---|---|
| `id`, `name`, `site` | пакет, подпись под иконкой, адрес окна — обязательны |
| `scheme`, `links` | своя схема ссылок и хосты App Links |
| `color`, `accent` | фон окна и заставки, цвет индикатора |
| `health` | путь проверки сервера перед загрузкой |
| `waitReady` | заставка держится до `vwebview.app.ready()`, иначе — до загрузки |
| `permissions` | возможности или любые системные разрешения полным именем |
| `cleartext` | хосты, которым разрешён http |
| `native` | исполняемый файл из `Libs` (`libapp.so`), который запускается вместе с приложением |

Возможности в `permissions`: `microphone`, `camera`, `location`, `bluetooth`, `nearby`, `contacts`, `vibrate`, `notifications`, `biometric` (вход по отпечатку, `vwebview.bio`), `background` (фоновая служба, автозапуск, `WAKE_LOCK` для переподключения после сна), `install` (установка своего обновления), `vpn` (служба VpnService), `apps` (список всех установленных приложений — `QUERY_ALL_PACKAGES`; в Google Play только с обоснованием). Любое другое имя с точкой (`android.permission.…`) попадает в манифест как есть.

Сборка:

```
go run vwebview/cmd/vapk -app app.json -icon icon.png -script app.js -splash splash.html \
    -code 1 -name 0.0.1 -keystore keystore -format both -o app.apk
```

`keystore/` — `release.key.pem` (PKCS#8) и `release.cert.pem`. Один ключ на все версии приложения: им подписываются обновления. `-notify` — белый PNG для значка уведомлений; если его нет, будет круг. Из своей Go-программы то же делает `apk.Build(apk.Config{...})`, пример — `Platform/Android/main.go`.

В странице доступен `window.vwebview`: хранилища (обычное и Keystore), ключи устройства, разрешения, уведомления, фоновый сокет с правилами уведомлений, «сохранить как», установка обновления, отступы под вырез и клавиатуру, разрешение VPN и список приложений. Полный список — `platform/android/shim/README.md`. Свой скрипт (`-script`) ставится сразу после моста, до скриптов страницы: так поверх `vwebview` строится свой мост приложения.

### Своя программа и VPN

Приложению можно положить свою нативную программу — например Go-сервер, который окно открывает по `127.0.0.1`. Программа собирается обычным Go без cgo (`GOOS=linux GOARCH=arm64 CGO_ENABLED=0` — статический бинарник, ядро у Android то же), кладётся в APK как `lib/<abi>/lib<имя>.so` и указывается в `native`:

```
go run vwebview/cmd/vapk -app app.json ... -lib arm64-v8a/libapp.so=build/app-arm64
```

```go
apk.Build(apk.Config{App: a, Libs: map[string][]byte{"arm64-v8a/libapp.so": bin}, ...}) // a.Native = "libapp.so"
```

С такими файлами в манифест пишется `extractNativeLibs="true"`: запускать можно только распакованное в `nativeLibraryDir` (из папки данных Android 10+ исполнять не даёт). В AAB для Play то же — запрет держать `.so` несжатыми.

Прокладка запускает программу при старте приложения и перезапускает, если та упала (пауза от 1 до 60 с). Вывод программы попадает в logcat (метка `vwv`). В окружении:

| Переменная | Что |
|---|---|
| `VWV_CONTROL` | имя канала до прокладки |
| `VWV_DATA`, `VWV_CACHE` | папки данных и кэша приложения (`HOME`, `TMPDIR` — те же) |
| `VWV_PACKAGE`, `VWV_VERSION` | пакет и версия приложения |
| `VWV_TOKEN` | токен этого запуска; окно шлёт его cookie `vwv_token` на адрес `site` |

Сервер программы на `127.0.0.1` видят все приложения телефона, поэтому прокладка на каждый запуск придумывает токен: программе — в окружении (`native.Token()`), окну — cookie `vwv_token` (HttpOnly, SameSite=Strict) на адресе `site`. Пускать стоит только запросы с ним. Проверка `health` идёт без cookie — её путь должен отвечать и без токена.

Канал — unix-сокет в абстрактном пространстве имён, по строке JSON на сообщение. Имя случайное на каждый запуск, и обе стороны сверяют uid собеседника: чужое приложение подключиться не может. Go-сторона — пакет `vwebview/native` (только стандартная библиотека; вне Android `Dial` отвечает `ErrUnsupported`):

```go
c, err := native.Dial()
apps, _ := c.Apps(ctx)                     // установленные приложения с доступом в сеть
png, _ := c.Icon(ctx, "org.telegram.messenger", 96)
tun, err := c.StartVPN(ctx, native.VPN{
	Address: []string{"198.18.0.1/30"},
	Route:   []string{"0.0.0.0/0"},
	DNS:     []string{"1.1.1.1"},
	Allow:   []string{"org.telegram.messenger"}, // только они через VPN; пусто — все, кроме Disallow
})
// tun — *os.File дескриптора TUN: читать и писать IP-пакеты
uid, pkgs, _ := c.Owner(ctx, "tcp", local, remote) // чьё соединение (Android 10+, пока VPN включён)
// VPN{Self: true} — приложение само в туннеле (программа отвечает приложениям своими сокетами);
// тогда свои исходящие сокеты — мимо него:
d := net.Dialer{Control: func(_, _ string, rc syscall.RawConn) error {
	var err error
	rc.Control(func(fd uintptr) { err = c.Protect(int(fd)) })
	return err
}}
c.OnEvent(func(e native.Event) {})               // vpn.stopped: revoked — выключил человек или чужой VPN
<-c.Done()                                       // прокладки не стало — программе пора выходить
```

VPN по возможности `vpn` (служба `vwv.Vpn`). Перед первым включением человек разрешает VPN системным диалогом — его открывает страница: `await vwebview.vpn.prepare()`. Без разрешения `StartVPN` отвечает кодом `consent`. Без `Self` само приложение в туннель не попадает — соединения программы до своего сервера идут мимо VPN без `protect()`. Но тогда программа не может отвечать приложениям из туннеля своими сокетами (локальный проброс TCP): ответы её uid Android ведёт мимо VPN. Для этого — `VPN{Self: true}` и `Protect` на каждом своём исходящем сокете. Включать VPN нужно, пока окно на экране: службу из фона Android 8+ не запускает (код `background`). Постоянный VPN системы (Always-on) не поддержан: туннель настраивает программа, без неё служба поднять его не может.

## iOS

Тот же код окна, что для Windows и macOS: `vwebview.New`, `app.NewWindow`,
`win.Serve`, `win.Bind`, `win.Emit`, `app.Run`. Движок — WKWebView, он часть
системы. Ни cgo в коде приложения, ни сторонних библиотек нет; сборка `.ipa`
идёт с **любой** системы, в том числе с Windows. Собрать можно одной командой,
а вот подпись и установка на iPhone устроены иначе, чем на Android (см. ниже).

Код приложения — тот же, что для Windows и macOS (`New`, `NewWindow`, `Serve`,
`Bind`, `Emit`, `Run`); отличается только сборка (`vipa`) и подпись.

### Как это отличается от Android

На Android приложение — это `Activity`, которую запускает система, а Go живёт в
`.so`. На iOS всё проще: исполняемый файл приложения **и есть** ваша программа
на Go (как на Windows и macOS), она сама поднимает `UIApplicationMain`, окно и
WKWebView через `platform/darwin/objc` — ту же прослойку вызовов Objective-C без
cgo, что у macOS. Отдельной «прокладки», как `shim.apk`, на iOS нет: нечего
собирать заранее.

Из-за песочницы iOS часть возможностей Android недоступна: нескольких окон,
трея, списка установленных приложений (`apps`), VPN (Network Extension),
постоянного фонового сокета (iOS усыпляет приложение в фоне).

### Сборка

1. **Опиши приложение** в том же `app.json`, что для macOS и Android, с
   разделом `ios`:

   ```json
   {
     "id": "com.example.myapp",
     "name": "Моё приложение",
     "scheme": "myapp",
     "permissions": ["camera", "microphone", "location"],
     "ios": {
       "minimum": "15.0",
       "usage": {
         "camera": "Для видеозвонков.",
         "microphone": "Для голосовых сообщений.",
         "location": "Чтобы показать ближайшие магазины."
       },
       "capabilities": ["appgroup", "keychain"]
     }
   }
   ```

2. **Собери `.ipa`.** `vipa` сам соберёт программу под `darwin/arm64`
   (`CGO_ENABLED=0`), перепишет в ней платформу на iOS, соберёт `Info.plist`,
   entitlements и бандл:

   ```
   go run vwebview/cmd/vipa -app app.json -pkg ./cmd/myapp -version 1.2.3 -build 7 -o build/MyApp.ipa
   ```

   Без флагов подписи получится файл с подписью **ad-hoc** — его iPhone сам не
   примет, но ставят такие через Sideloadly, AltStore или SideStore (они
   переподписывают файл Apple ID на 7 дней). Это рабочий путь без платного
   аккаунта.

### Подпись своим сертификатом (платный аккаунт)

С платным аккаунтом Apple Developer Program файл подписывается прямо в `vipa`,
без Xcode и без входа в Apple ID, и ставится как есть. Один раз подготовь ключ,
сертификат и профиль (всё с Windows):

```
# 1. Ключ и запрос на сертификат (CSR). Нужен openssl.
openssl req -new -newkey rsa:2048 -nodes -keyout ios.key.pem -out ios.csr -subj "/CN=iOS Dev"

# 2. На developer.apple.com → Certificates: загрузи ios.csr, скачай ios.cer.
openssl x509 -inform der -in ios.cer -out ios.cert.pem

# 3. На developer.apple.com:
#    - Identifiers: App ID com.example.myapp с нужными возможностями
#      (App Groups, Network Extensions — если будет VPN);
#    - Devices: UDID телефона (его показывает Sideloadly, iTunes, 3uTools);
#    - Profiles: профиль Ad Hoc или Development на этот App ID и устройства,
#      скачай app.mobileprovision.

# 4. Подписанный .ipa:
go run vwebview/cmd/vipa -app app.json -pkg ./cmd/myapp \
    -cert ios.cert.pem -key ios.key.pem -profile app.mobileprovision \
    -o build/MyApp.ipa
```

`vipa` кладёт `embedded.mobileprovision` в бандл, собирает entitlements из
`ios.capabilities` и команды из сертификата, подписывает CodeDirectory тем же
CMS, что `vapp` для macOS. Куда девать готовый `.ipa`:

- **по ссылке** (профиль Ad Hoc, до 100 устройств): положи `.ipa` и
  `manifest.plist` на HTTPS и открой на iPhone ссылку
  `itms-services://?action=download-manifest&url=https://…/manifest.plist`;
- **по кабелю** с Windows: Apple Configurator, 3uTools, iMazing.

> Подпись сертификатом проверена по сборке бандла, но **запуск подписанного так
> файла нужно подтвердить на устройстве**: современные iOS (15+) могут требовать
> DER-кодированные entitlements в подписи. Путь ad-hoc + Sideloadly от этого не
> зависит (программа переподписывает файл сама), поэтому начинать проверку
> удобнее с него.

### Права — одним списком `permissions` (как на Android)

Всё, что нужно приложению, перечисляется в `permissions` в `app.json`. `vipa`
сам раскладывает каждое право по нужным местам iOS: тексты запросов в
`Info.plist`, фоновые режимы (`UIBackgroundModes`) и entitlements подписи.
Для прав с entitlements (помечены ✎) их должен разрешать профиль подписи.

| `permissions` | Что добавляется |
|---|---|
| `camera`, `microphone` | `NSCameraUsageDescription`, `NSMicrophoneUsageDescription` |
| `location`, `location-always` | `NSLocation…UsageDescription` |
| `photos`, `photos-add` | доступ к медиатеке фото |
| `contacts`, `calendars`, `reminders` | контакты, календарь, напоминания |
| `bluetooth` | `NSBluetooth…UsageDescription` |
| `motion`, `speech`, `faceid` | движение, распознавание речи, Face ID (нужно для входа по Face ID) |
| `localnetwork` | локальная сеть |
| `tracking` | `NSUserTrackingUsageDescription` (App Tracking Transparency) |
| `media-library`, `nfc` | Apple Music, чтение NFC |
| `health-read`, `health-write`, `healthkit` ✎ | HealthKit (тексты + entitlement) |
| `homekit` ✎, `siri` ✎ | HomeKit, Siri |
| `background-audio`, `-location`, `-fetch`, `-processing`, `-voip`, `-notifications`, `-bluetooth` | режимы `UIBackgroundModes` |
| `push` ✎ | `aps-environment` |
| `appgroup` ✎ | общая группа `group.<id>` |
| `associated-domains` ✎ | `applinks:` из `links` (универсальные ссылки) |
| `keychain` | группа доступа к Keychain (добавляется и так при подписи) |
| `notifications` | локальные уведомления (отдельных ключей не нужно) |

Пример:

```json
{
  "id": "com.example.myapp",
  "name": "Моё приложение",
  "links": ["example.com"],
  "permissions": ["camera", "microphone", "location", "background-audio", "push", "associated-domains"],
  "ios": {
    "usage": { "camera": "Для видеозвонков." }
  }
}
```

Тексты запросов берутся из `ios.usage` (иначе — разумный текст по умолчанию с
именем приложения). `permissions` также попадают в `Info.plist`
(`VWVPermissions`): странице доступны из них `camera`, `microphone`, `location`
(остальные — для нативной части). Чего нет в списке — странице не даётся.

### Остальной раздел `ios` в `app.json`

| Поле | Смысл |
|---|---|
| `minimum` | `MinimumOSVersion`, по умолчанию 15.0 |
| `usage` | свои тексты запросов по имени права |
| `capabilities` | дополнительные права-entitlements сверх `permissions` (те же имена) |
| `entitlements` | свои ключи entitlements как есть |
| `plist` | свои ключи `Info.plist` как есть |

### Что умеет окно

- **Страница**: `Serve` (свой `http.Handler` на `https://app.localhost/` —
  страница без сети, как на macOS; внутри движка адрес на схеме `vwv-https`),
  `Bind` (`vwebview.invoke`), `Emit` (`vwebview.on`), `Init`-скрипты,
  `TrustOrigin`.
- **Навигация**: `OnNavigate`, `OnNewWindow` (ссылки `_blank` — наружу или через
  колбэк), `OnLoad`, `OnTitle`.
- **Разрешения**: камера и микрофон через `getUserMedia` и `OnPermission`.
- **Отступы**: безопасные поля (вырез, строка состояния, домашний индикатор)
  приходят переменными CSS `--vwv-top/bottom/left/right` и событием
  `vwebview.on('insets', …)`, как на Android. В `<meta viewport>` ставь
  `viewport-fit=cover`.

Окно на iOS одно и во весь экран: `Show/Hide/Minimize/Maximize`, трей и
несколько окон — пустые операции или `ErrUnsupported`. Диалоги `alert`,
`confirm` и `prompt` — нативные (`UIAlertController`).

### Уведомления и пуши (APNs)

Права в `app.json`: `notifications` и `push`. Среду APNs (`aps-environment`) и
`get-task-allow` сборщик берёт из профиля подписи: у профиля разработки это
песочница, у Ad Hoc и App Store — боевая среда. Если профиль пушей не
разрешает, `vipa` скажет об этом сразу. У App ID должна быть включена Push
Notifications.

```go
app, _ := vwebview.New(vwebview.AppOptions{
	ID: "com.example.myapp",
	// Токен устройства (или отказ) — ответ на RegisterPush. Отдай его своему
	// серверу: по нему тот шлёт пуши в api.push.apple.com.
	OnPushToken: func(token []byte, err error) {},
	// Нажали на уведомление; приходит и при холодном старте этим нажатием.
	// userInfo — весь payload APNs в JSON (aps и свои ключи).
	OnNotification: func(userInfo json.RawMessage) {},
})

if system.RequestNotifications() == system.PrivacyGranted { // спросит человека один раз
	app.RegisterPush()
}
env := system.PushEnvironment()      // "development" | "production": куда слать по токену
system.Notify("Заказ готов", "Заберите на кассе", "order-42") // локальное уведомление
win.SetOverlay(nil, "3")             // число на значке, "" или "0" — снять
```

Пока приложение открыто, уведомление показывается баннером, со звуком и в
центре уведомлений (как на macOS). `system.PrivacyStatus("notifications")` —
разрешил ли человек.

### Ключ устройства и секреты

- `system.OpenDeviceKey(name)` — ключ P-256 в Secure Enclave: приватная часть
  не покидает телефон. `Public` — SPKI DER в base64, `Hardware` — ключ в
  Secure Enclave (на симуляторе — программный, в связке ключей).
- `system.SignDeviceKey(name, message)` — подпись: 64 байта r||s над SHA-256
  сообщения, base64url без дополнения. Форматы те же, что у `vwebview.keys` на
  Android.
- `system.Protect` / `Unprotect` — как на macOS: AES-GCM ключом из связки
  ключей. На iOS запись доступна после первой разблокировки и только на этом
  устройстве — ни в резервную копию, ни на новый телефон не уезжает.

### Вход по Face ID / Touch ID

Ключ входа — P-256 в Secure Enclave, подписать которым можно только после
Face ID или Touch ID. Окно Face ID показывает сама система. Сервер один раз
сохраняет публичную часть ключа, а при входе присылает одноразовый вызов
(challenge) и проверяет подпись: пароль и лицо никуда не уходят, украденная
подпись к следующему входу не подходит. Ниже — iOS; на Android то же по
отпечатку пальца, см. «Вход по отпечатку на Android».

Ключ привязан к лицам и пальцам, что были при его создании: добавили новое
лицо или палец — ключ больше не подписывает (`key-gone`), человек входит
паролем и включает Face ID заново. Ключ не покидает телефон и не попадает в
резервную копию; без код-пароля на устройстве его не завести.

**1. `app.json`** — право `faceid` (текст запроса Face ID; без него iOS
закрывает приложение при первом же Face ID):

```json
{
  "permissions": ["faceid"],
  "ios": { "usage": { "faceid": "Вход в приложение по лицу." } }
}
```

**2. Страница** — `window.vwebview.biometric`, доступен любому сайту в окне
(с учётом `TrustOrigin`), своего кода в приложении не нужно:

```js
const bio = window.vwebview?.biometric
const kind = bio ? await bio.type() : ''   // 'faceid' | 'touchid' | 'opticid' | '' — нет или не настроен

// Включить вход по лицу — после обычного входа паролем:
const { public: key } = await bio.enroll('login')   // SPKI DER, base64
await api('/biometric/register', { key })           // сервер сохраняет ключ за пользователем и устройством

// Войти:
const { id, challenge } = await api('/biometric/challenge')
try {
  const signature = await bio.sign('login', challenge, 'Вход в приложение')  // окно Face ID
  await api('/biometric/login', { id, signature })
} catch (e) {
  if (e.message.startsWith('canceled')) return       // нажали «Отменить»
  if (e.message.startsWith('key-gone')) showPassword() // ключа нет — вход паролем, затем enroll заново
}

// Выйти или отключить Face ID:
await bio.remove('login')
```

Ошибки начинаются с кода: `canceled` — отменили; `key-gone` — ключа нет
(не заводили, удалили, сменились лица или пальцы); `locked` — биометрия
заблокирована после неудачных попыток, нужен код телефона; `unavailable` —
Face ID и Touch ID не настроены; `no-permission` — нет `faceid` в `app.json`;
`unsupported` — не iOS.

**3. Go** — то же без страницы:

```go
k, err := system.OpenBiometricKey("login")                       // k.Public — серверу
sig, err := system.SignBiometricKey("login", challenge, "Вход")  // ждёт человека — не с главного потока
if errors.Is(err, system.ErrBiometricCanceled) { /* отменили */ }
system.DeleteBiometricKey("login")
system.Biometry()                                                // "faceid" | "touchid" | "opticid" | ""
```

**4. Сервер** проверяет подпись ECDSA P-256 над SHA-256 вызова. Подпись —
64 байта r||s в base64url без дополнения, ключ — SPKI DER в base64:

```go
der, _ := base64.StdEncoding.DecodeString(publicKey)
pub, _ := x509.ParsePKIXPublicKey(der)
raw, _ := base64.RawURLEncoding.DecodeString(signature)
r, s := new(big.Int).SetBytes(raw[:32]), new(big.Int).SetBytes(raw[32:])
sum := sha256.Sum256([]byte(challenge))
ok := len(raw) == 64 && ecdsa.Verify(pub.(*ecdsa.PublicKey), sum[:], r, s)
```

```js
// Node.js
const ok = crypto.verify('sha256', Buffer.from(challenge),
  { key: Buffer.from(publicKey, 'base64'), format: 'der', type: 'spki', dsaEncoding: 'ieee-p1363' },
  Buffer.from(signature, 'base64url'))
```

Вызов — случайный, одноразовый и короткоживущий (минута): сервер стирает его
после первой проверки. Ключей у пользователя может быть несколько — по одному
на устройство; «выйти на всех устройствах» — стереть их на сервере.

### Вход по отпечатку на Android

Возможность `biometric` в `permissions`, Android 10+. Ключ — P-256 в Keystore,
подписывает только после окна BiometricPrompt; новый палец гасит ключ. Форматы
ключа и подписи — те же, что на iOS, так что сервер общий. API страницы
другое — `window.vwebview.bio`:

```js
const bio = window.vwebview?.bio
if (bio && bio.kind() === 'fingerprint') {               // пусто — нет или не настроен
  const { public: key, error } = await bio.enable('login') // после входа паролем
  const { signature } = await bio.sign('login', challenge, 'Вход', 'Отмена')
  bio.remove('login')
}
```

Ответы — объекты с `public` / `signature` или `error`: `canceled`, `locked`,
`unavailable`, `gone` (ключа нет — вход паролем и `enable` заново), `failed`.

## Ограничения

- Есть то, что умеют системный движок и `window.vwebview`. Чего в WebView нет (Web Bluetooth, NFC, USB), один JSON не добавит — для этого в прокладку пишется нативный код, один раз для всех приложений.
- Прокладку Android пересобирают только при правке её кода (`platform/android/shim/build.ps1`, нужны JDK 17 и Android SDK). Для нового приложения это не нужно.

## Устройство

Структура по принципу: **`engine/`** — кросс-платформенный движок, **`platform/<ос>/`**
— всё для конкретной ОС (биндинги, упаковка, рантайм), **`cmd/`** — утилиты CLI.

| Каталог | Что внутри |
|---|---|
| `vwebview.go` | вход: типы, ошибки, `New` |
| `engine/domain/` | типы и ошибки |
| `engine/core/` | приложение, окна, мост, трей |
| `engine/system/` | системные функции |
| `platform/windows/` | WebView2, COM, Win32 |
| `platform/linux/ffi` | вызовы C без cgo: `dlopen`, переходники amd64/arm64, обратные вызовы |
| `platform/darwin/objc` | вызовы Objective-C и C без cgo, обратные вызовы, свои классы |
| `platform/darwin/macapp` | сборка и подпись .app и .ipa: Info.plist, icns, правка платформы на iOS, Mach-O, CMS, entitlements |
| `platform/darwin/provision` | разбор профиля подписи (.mobileprovision): права, среда APNs |
| `platform/android/` | прокладка Android: исходники `shim/` и `shim.apk` (`android.go`) |
| `platform/android/apk` | сборка и подпись APK |
| `platform/android/native` | нативная программа в Android-приложении: канал до прокладки, VPN, приложения |
| `cmd/vres`, `cmd/vapk`, `cmd/vapp`, `cmd/vipa` | иконка и версия exe, сборка APK, сборка .app, сборка .ipa |

## Изменения

### Окно своей формы (Windows)

- `WindowOptions.Shaped` (вместе с `Frameless`, не `Fixed`): форму окна рисует страница — скруглённые углы, контур, тень делает CSS, края сглажены. Прозрачное на странице (фон `html`, всё за `border-radius`) прозрачно и на экране. Без флага окна — как раньше. macOS, Linux, iOS и Android — ничего не делает.
- Окно без растрового буфера (`WS_EX_NOREDIRECTIONBITMAP`), страница — в корневом визуальном слое DirectComposition (`DCompositionCreateDevice2`, цель на окне), движок — `CreateCoreWebView2CompositionController` (`ICoreWebView2Environment3`, движок 1.0.774+), фон WebView2 прозрачный.
- DWM: без отрисовки неклиентской области (`DWMWA_NCRENDERING_POLICY`, иначе прямоугольная тень вокруг прозрачных углов), без скругления и контура Windows 11. Системной тени нет — нужна, рисуется в CSS.
- Дочернего окна движка нет: мышь (кнопки, двойной щелчок, колесо, уход курсора) окно передаёт движку само — `SendMouseInput`, на время зажатой кнопки — захват мыши; курсор — из `CursorChanged`. Клавиатура и фокус — как обычно. Перед перетаскиванием окна за `drag` странице уходит отпускание кнопки.
- Невидимой системной рамки нет: `WM_NCCALCSIZE` отдаёт всё окно странице, края ловит `WM_NCHITTEST` — полоса 6 px внутри окна, у углов (16 px) — в две стороны; полос края нет. Развёрнутое и на весь монитор — без краёв, страница сама делает углы прямыми (событие разворота).
- Перетаскивание файлов в страницу в этом режиме не работает. Нет `ICoreWebView2Environment3` или DirectComposition — окно с обычным дочерним окном движка, без прозрачных краёв.
- Класс окна — с `CS_DBLCLKS`: двойные щелчки нужны окну `Shaped`; у остальных окон мышь идёт в дочернее окно движка, им это ничего не меняет.

### Linux (amd64, arm64)

- `core`: приложение на `gtk_main`, окна и движок WebKitGTK (4.1, запасной 4.0), мост, `Serve` через схему `vwv-https`, полный экран, трей через AppIndicator. Единственный экземпляр — общий с macOS `instance_unix.go`.
- `system`: `xdg-open`, диалоги GTK, `Protect` через libsecret, автозапуск через `~/.config/autostart`, версия ядра, `WaitProcess`.
- `platform/linux/ffi`: `dlopen` и вызовы C без cgo, обратные вызовы через `fakecgo`.

### Масштаб страницы

- `Window.SetZoom(z)`: 1 — как есть. Windows — `ZoomFactor` контроллера WebView2 (как Ctrl+колесо, меняется и `devicePixelRatio`; до готовности контроллера значение запоминается), macOS — `pageZoom` WKWebView (`devicePixelRatio` не меняется), Linux — WebKitGTK. iOS — ничего не делает.

### Android: отпечаток и сокет после сна (мост `api` 4)

- `vwebview.bio` (`kind`, `enable`, `sign`, `remove`) и возможность `biometric` (`USE_BIOMETRIC`).
- Фоновый сокет переживает сон: повторы подключения — будильником `AlarmManager`, на подключение держится `WakeLock` (в `background` добавлен `WAKE_LOCK`); проверка `probe`, паузы `backoff`, курсор догона `cursor`, смена токена `rotate` и событие `socket:token` — подробно в `platform/android/shim/README.md`. `shim.apk` пересобран.

### Полный экран окна

- `Window.SetSpace(on)` и `Window.InSpace()`: системный полный экран Mac (зелёная кнопка) — окно на свой рабочий стол, переключение свайпом; переход анимированный, `InSpace` меняется после него. Windows и Linux — то же, что `SetFullscreen`.
- `Window.SetFullscreen(on)` и `Window.IsFullscreen()`: окно на весь монитор, где оно стоит, без рамки и поверх панели задач / строки меню и Dock; `false` — стиль и место окна, что были до этого. На ходу.
- Windows: стиль без `WS_CAPTION | WS_THICKFRAME`, место — `rcMonitor` монитора окна (панель задач Windows прячет сама, когда окно ровно во весь монитор и без рамки); у окна без рамки `WM_NCCALCSIZE` отдаёт всё окно содержимому, полоса верхнего края спрятана.
- macOS: рамка окна — `frame` его экрана, строка меню и Dock спрятаны `presentationOptions` программы (`HideDock | HideMenuBar`); отдельного Space системного полного экрана нет — с окном без рамки он работает плохо.
- Встроенные (`Parent`), iOS и прочие — ничего не делают.

### Стекло: системный фон окна

- `Window.SetBackdrop(kind) bool`: `"tabbed"` — Mica Alt (глубокая тонировка обоев, как у Проводника), `"mica"` — спокойный оттенок обоев, `"acrylic"` — живое размытое стекло (тонкое, для всплывающих окон), `""` — обычный фон (`Background`). Страница становится прозрачной: сколько видно сквозь неё, решает её CSS (полупрозрачные фоны). На ходу, без пересоздания окна.
- Windows 11 22H2+: `DWMWA_SYSTEMBACKDROP_TYPE`, рамка DWM на всё окно, фон WebView2 прозрачный, окно заливается чёрным (его DWM заменяет фоном). Раньше (Windows 10, 11 до 22H2) — `false`, окно не меняется. Без фокуса фон не гаснет: для DWM (`WM_NCACTIVATE`) окно с фоном всегда активно; фокус и `OnFocus` — как обычно.
- macOS: `NSVisualEffectView` (Acrylic — `HUDWindow`, Mica и Mica Alt — `UnderWindowBackground`) самым нижним подвидом страницы; `contentView` не меняется — вложенные в него виды остаются на месте. Окно — непрозрачным перестаёт.
- Встроенные (`Parent`) и `Transparent` окна, iOS и прочие — `false`.

### macOS: окно поверх строки меню

- `WindowOptions.CoverMenuBar` и `Window.SetCoverMenuBar(on)` (Windows, iOS и прочие — ничего не делают): окно без рамки закрывает строку меню — развёрнутое и перетащенное наверх, пока в фокусе. Без флага окна без рамки — как раньше.
- Окно с флагом — без заголовка (`NSWindowStyleMaskBorderless`), своя тень и скругление углов; `constrainFrameRect:toScreen:` пускает его на строку меню, но не выше экрана; уровень выше строки меню — пока окно на ней и в фокусе, и на время перетаскивания.
- Разворот окна с флагом — свой (признак и прежняя рамка, плавно через `NSAnimationContext`), а не `zoom:`: `isZoomed` AppKit с такой рамкой ошибался, и вторая кнопка снова разворачивала окно. Перетаскивание — свой цикл: `performWindowDragWithEvent:` на строку меню не пускает.
- `objc.Frame.ReturnRect` — `NSRect` результатом обратного вызова.

### Встроенный веб-вид, профили, прокси, сертификаты (Windows и macOS)

- `WindowOptions.Parent` — окно встраивается в чужое (HWND / NSView): без рамки и кнопки на
  панели задач, место — `Window.SetFrame(x, y, w, h)` (Windows — физические пиксели клиентской
  области родителя, macOS — точки; начало — левый верхний угол). `Show` / `Hide` показывают и
  прячут его (скрытый WebView2 не рисует). На выход после последнего окна не влияет.
  `Window.Capture(timeout)` — снимок видимой страницы JPEG в памяти (WebView2 `CapturePreview`,
  WebKit `takeSnapshot`), не с потока окон.
  `Window.SetParent(parent)` — перенос встроенного в другое окно (HWND / NSView) со страницей и
  её состоянием, скрытым.
- `App.NewProfile(ProfileOptions)` и `WindowOptions.Profile` — своё окружение. Windows: свои
  процессы WebView2, папка `DataDir` и ключи `BrowserArgs` (`--proxy-server=…`,
  `--disk-cache-size=…`) — через свой `ICoreWebView2EnvironmentOptions`, а не общую на процесс
  переменную окружения. macOS 14+: своё хранилище WebKit по `ID`.
- `Profile.SetProxies([]ProxyRule)` — macOS 14+: SOCKS5 с логином и паролем для доменов из
  `Domains` (и поддоменов), остальное напрямую; меняется на ходу. Windows — `ErrUnsupported`:
  там прокси задаётся ключом окружения.
- `WindowOptions.OnCertError(w, url, der) bool` — сертификат сайта не прошёл проверку системы
  (самоподписанный и т. п.): true — пустить. Windows — `ServerCertificateErrorDetected`
  (WebView2 1.0.1245+), macOS — проверка сервера в делегате навигации.
- `Window.GoBack`, `GoForward`, `CanGoBack`, `ParentMoved` (Windows: всплывающее страницы за
  сдвинутым родителем), `BrowserPID` (Windows: процесс браузера окружения; macOS — 0).

### iOS: пуши, значок, ключ устройства

- `AppOptions.OnPushToken` и `App.RegisterPush` — регистрация в APNs (делегат
  приложения); `AppOptions.OnNotification` — нажатие на уведомление, в том
  числе при холодном старте (делегат центра уведомлений ставится до конца
  запуска).
- `system`: уведомления, разрешения и `Protect` теперь общие для macOS и iOS
  (`notify_darwin.go`, `privacy_apple.go`, `secret_darwin.go`); на iOS —
  `PrivacyStatus` (камера, микрофон, геопозиция, уведомления),
  `RequestNotifications`, `Notify`, `SetBadge`, `PushEnvironment`,
  `OpenDeviceKey` / `SignDeviceKey` (Secure Enclave), `WatchNotifications`.
  Нажатие на уведомление отдаётся и на macOS.
- `Window.SetOverlay` на iOS — число на значке приложения.
- Вход по Face ID / Touch ID: `system.Biometry`, `OpenBiometricKey`,
  `SignBiometricKey`, `DeleteBiometricKey` (ключ в Secure Enclave с
  `biometryCurrentSet`, окно Face ID — при подписи) и на странице
  `vwebview.biometric` (`type`, `enroll`, `sign`, `remove`; ошибки с кодом).
- `platform/darwin/provision` — разбор .mobileprovision. `macapp.BuildIOS`
  берёт из профиля `aps-environment` и `get-task-allow`: с жёсткими
  development/true подпись Ad Hoc и App Store не совпадала с профилем, и iOS
  не ставила приложение.

### macOS на Apple Silicon

- `platform/darwin/objc`: вызовы `objc_msgSend` и функций C через `syscall.syscall` рантайма и свой переходник (x0–x7, d0–d7, лишние целые — на стек), обратные вызовы — таблица входов и `runtime·cgocallback`, свои классы (`Define`), строки, массивы, словари, блоки, очередь главного потока. Тесты — на Mac.
- `core`: приложение (`NSApplication`, меню, выход по Cmd+Q, единственный экземпляр через `flock` и unix-сокет), окно (`NSWindow`, без рамки — прозрачный заголовок), WebKit (мост, навигация, `alert`/`confirm`/`prompt`, выбор файлов, камера и микрофон, свои адреса через `WKURLSchemeHandler`, заголовок страницы), значок в строке меню.
- Мост: транспорт — параметр `bridgeScript` (WebView2 или WebKit), `vwebview.paths` по имени файла там, где движок не отдаёт файлы. Общее для систем — `callBind`, `serveRecorded`, `bestRoute`.
- `system` для macOS: ссылки и Finder, вопрос и «сохранить как», `Protect` через связку ключей и AES-GCM, автозапуск через LaunchAgent, своя схема через LaunchServices, простой, версия, ожидание процесса через kqueue.
- `macapp` и `cmd/vapp`: бандл .app, иконка .icns из PNG, печать ресурсов, подпись ad-hoc или Developer ID (hardened runtime, entitlements, метка времени) с любой системы, системный `codesign` и нотаризация на Mac.
- Разрешения по манифесту (`permissions` → `VWVPermissions` в `Info.plist`): камера, микрофон, геопозиция (через CoreLocation), показ экрана, уведомления (`Notification` на системных уведомлениях, показ и при активном окне). Без разрешений — полный экран и скачивание (`OnDownload`).
- `system.PrivacyStatus`, `system.OpenPrivacySettings`, `system.RequestNotifications`, `system.Notify`; из страницы — `vwebview.privacy.status` и `vwebview.privacy.open` (и в Windows).
- `objc`: блоки-ответы для обработчиков, которые система зовёт со своих потоков (`NewAnswer`, `NoopBlock`), и методы на готовых функциях C (`Method.IMP`).
- Пример: `app.json` для `vapp`, полоса заголовка с `data-vwebview-drag`.

### Android: своя программа и VPN (мост `api` 2)

Всё новое включается только полями `app.json`; приложение без `native`, `vpn` и `apps` собирается с тем же манифестом, что и раньше.

- `apk`: поле `native` и `Config.Libs` — нативные файлы в `lib/<abi>/` (проверка имён `lib*.so` и архитектур, порядок по имени), `extractNativeLibs="true"` при них, в AAB — запрет держать `.so` несжатыми. Возможности `vpn` (служба `vwv.Vpn` с `BIND_VPN_SERVICE`, Always-on выключен) и `apps` (`QUERY_ALL_PACKAGES`).
- `cmd/vapk`: флаг `-lib <abi>/lib*.so=<путь>` (повторяется).
- Прокладка: запуск и перезапуск программы (`Native.kt`), канал до неё со сверкой uid (`Control.kt`), VpnService со списком приложений через VPN или мимо (`Vpn.kt`), список и иконки приложений, владелец соединения (`Apps.kt`). `shim.apk` пересобран.
- Мост страницы: `vwebview.vpn` (`prepared`, `prepare`, `active`, `onState`), `vwebview.apps` (`list`, `icon`), событие `vpn:state`; `vwebview.api` — 2.
- Новый пакет `vwebview/native` — Go-сторона канала: `Dial`, `StartVPN`, `StopVPN`, `State`, `Apps`, `Icon`, `Owner`, `OnEvent`, `Done`, `Token`. Дескриптор TUN отдаётся неблокирующим: `Close` прерывает `Read` из другой горутины.
- VPN с самим приложением (`self` / `VPN.Self`) и `protect` своих сокетов (`Conn.Protect`, дескриптор по каналу → `VpnService.protect`): нужно программе, которая отвечает приложениям из туннеля своими сокетами.
- `vwebview.app.clipboard()` — текст из буфера обмена (системный WebView не даёт странице `navigator.clipboard.readText()`); мост — версия 3.
- Иконки приложений (`icon`, `vwebview.apps.icon`): адаптивная — квадратом на всю площадь без маски лаунчера, без прозрачных углов; форму задаёт страница.
- В списке приложений (`apps`, `native.App`) — признак `launcher`: есть значок на рабочем столе (приложение, а не служба).
- Токен запуска для своей программы: `VWV_TOKEN` в окружении и cookie `vwv_token` в окне — чтобы сервер на `127.0.0.1` не открывали другие приложения телефона.
