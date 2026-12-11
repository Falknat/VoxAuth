# Прокладка Android

Общий код Android-приложений на vwebview: окно с WebView, мост `window.vwebview`, фоновый сокет, уведомления, хранилища, ключи, файлы, обновление, своя нативная программа и VPN. Ничего от конкретного приложения здесь нет.

Скомпилированная прокладка — `../shim.apk` — лежит в git. APK приложений собирает один Go (`vwebview/apk`, `go run vwebview/cmd/vapk`), он же пишет манифест, ресурсы и подпись под приложение.

## Когда пересобирать

Только при правке кода в `app/src`. Для нового приложения, бренда или разрешений пересборка не нужна: всё это описывает `app.json` приложения.

```powershell
.\build.ps1
```

Нужны JDK 17 и Android SDK (платформа 35). Скрипт кладёт `../shim.apk` и удаляет `build`, `.gradle`, `.kotlin`.

## Что получает страница

- `vwebview.app`: `info`, `home`/`setHome`, `ready`, `reload`, `background`, `systemBars`, `insets`, `link`, `battery`, `open`, `log`, `clipboard` (текст из буфера обмена: `navigator.clipboard.readText()` системный WebView странице не даёт).
- `vwebview.store`, `vwebview.secure`: ключ–значение; `secure` шифруется ключом Keystore.
- `vwebview.keys`: ECDSA P-256 в Keystore или StrongBox; `publicKey`, `storage`, `sign`.
- `vwebview.permissions`: `check` и `request` по имени возможности (`microphone`, `camera`, `location`, `bluetooth`, `notifications`) или полному имени разрешения.
- `vwebview.qr.scan({ hint, torch })` — сканер QR на весь экран поверх страницы (`Scan.kt`: Camera2 с непрерывным автофокусом и ZXing). Это промис: `{ text }` или `{ error }`, где `error` — `canceled` (крестик, «Назад», уход в фон), `denied` (нет разрешения камеры — сначала `permissions.request('camera')`), `unavailable`, `busy`. `hint` — подпись под рамкой, `torch` — текст кнопки фонарика; без него кнопки нет. Код ищется только внутри рамки.
- `vwebview.qr.scan({ view, frame, radius, scale })` — тот же сканер, но только картинка камеры в прямоугольнике страницы, без своих рамок и кнопок: как выглядит, решает страница. `view` и `frame` — `{ x, y, w, h }` в CSS-пикселях от угла окна (`getBoundingClientRect()`); `frame` — где искать код (нет — весь `view`), `radius` — скругление углов, `scale` — `devicePixelRatio`. Картинка лежит поверх WebView, поэтому свои рамки и кнопки страница рисует рядом с `view`, а не на нём. Место обновлять `qr.move({ view, frame, radius, scale })` при прокрутке и смене размеров; `qr.stop()` — закрыть (промис scan ответит `canceled`), `qr.torch(on)` — фонарик, `qr.hasTorch()` — есть ли он. «Назад» встроенный сканер не закрывает — это дело страницы.
- `vwebview.notify`: `allowed`, `channels`, `show`, `cancel`, `clear`.
- `vwebview.socket`: `configure` (адрес, кадры, правила уведомлений — работают и без страницы), `keep` (`off`, `foreground`, `always`), `send`, `isOpen`, `reconnect`, `onMessage`, `onState`.
- `vwebview.files.save`, `vwebview.update.install`.
- `vwebview.vpn`: `prepared()` — VPN уже разрешён; `prepare()` — системный диалог «разрешить VPN» (промис, `true`/`false`); `active()`; `onState`. Сам туннель включает нативная программа (см. ниже), страница его не видит.
- `vwebview.apps`: `list()` — `[{ id, name, system, launcher }]` установленных приложений с доступом в сеть, без самого приложения; `icon(id, size)` — `data:image/png;base64,…` или пусто.
- События через `vwebview.on`: `insets`, `link`, `notify:click`, `socket:message`, `socket:state`, `socket:token`, `vpn:state`.

## Фоновый сокет (`Socket.kt`)

Служба держит соединение без страницы по описанию из `socket.configure`. Полная схема полей — в шапке `Socket.kt`. Ниже — то, что отвечает за жизнь после сна.

- **`ping`** (секунды) — пинг OkHttp. Если задан `probe`, OkHttp не пингует: в фоне это делает будильник keepalive (`setAndAllowWhileIdle`, только при `keep: always`). В Doze Android пропускает его не чаще раза в 9–15 минут.
- **`probe`** — кадр проверки «соединение живо», строкой или `{ frame, timeout }`. Служба шлёт его при включении экрана, выходе из Doze, смене сети и на keepalive. Если за `timeout` секунд (по умолчанию 10) с сервера ничего не пришло, служба переподключается. Процессор держится только до первого ответа. Без проверки телефон после сна держит мёртвый сокет и не знает об этом. Сервер должен на этот кадр отвечать и не рвать соединение.
- **`backoff`** — `{ min, max }`, паузы между повторами подключения в секундах (2 и 60). Без сети служба сразу ждёт `max`.
- **`wake`** — сколько секунд максимум держать процессор на подключении (30).

Расход батареи в фоне задают в основном `ping` (как часто будится радио) и `probe.timeout` (сколько процессор ждёт, если сервер молчит). Интервал `ping` согласуйте с таймаутом тишины на сервере: тот должен пережить хотя бы один пропущенный пинг.
- **`cursor`** — `{ field, store, reset }`. Служба пишет поле `field` каждого кадра в `store:` (курсор догона для URL), а на кадр, совпавший с `reset`, — `"0"`. Без этого курсор двигала бы только страница, и после переподключения в фоне сервер досылал бы уже показанное.
- **`rotate`** — `{ url, headers, token, key, payload, field, every }`. Это смена токена перед подключением, когда окна нет, не чаще раза в `every` секунд (по умолчанию 60). Служба шлёт POST на `url`. В теле — `{ signature, ts }`: строка `payload`, где `{hash}` заменяется на SHA-256 (hex) текущего токена, а `{ts}` — на секунды Unix, подписанная ключом `key` из `vwebview.keys`. Новое значение из поля `field` ответа синхронно записывается в `secure:<token>`, только потом служба подключается. Страница получает событие `socket:token` и обязана забрать новое значение из `secure` себе: предъявлять старое серверу нельзя. Если смена не удалась, служба подключается с тем токеном, что есть.

`vwebview.api` — версия моста: 2 — с `vpn` и `apps`; 3 — с `app.clipboard`; 4 — с `bio` (вход по отпечатку); 5 — с `qr` (сканер); 6 — сканер в странице (`view`, `move`, `stop`, `torch`, `hasTorch`).

## Нативная программа (`Native.kt`, `Control.kt`, `Vpn.kt`, `Apps.kt`)

Если в манифесте есть `vwv.native`, прокладка при старте процесса запускает `nativeLibraryDir/<имя>` и перезапускает её с паузой, если она упала. Токен запуска уходит программе в `VWV_TOKEN`, окно ставит его cookie `vwv_token` на адрес `vwv.site` до первой загрузки. Канал до программы — `LocalServerSocket` со случайным абстрактным именем (`VWV_CONTROL`), подключение с чужим uid закрывается. Сообщения — строки JSON:

| `op` | Поля запроса | Ответ |
|---|---|---|
| `vpn.start` | `session`, `mtu`, `address[]`, `route[]`, `dns[]`, `allow[]`, `disallow[]`, `self` | `fd: true` + дескриптор TUN (SCM_RIGHTS) |
| `protect` | дескриптор сокета (SCM_RIGHTS) с самим запросом; по одному за раз | — (`VpnService.protect`; VPN не поднят — тоже `ok`) |
| `vpn.stop` | — | — |
| `vpn.state` | — | `active`, `prepared` |
| `apps` | — | `apps: [{ id, name, system, launcher }]` (`launcher` — есть значок на рабочем столе) |
| `icon` | `app`, `size` | `png` (base64); адаптивная иконка — квадратом без маски лаунчера (форму задаёт страница) |
| `owner` | `proto` (`tcp`/`udp`), `local`, `remote` (`адрес:порт`) | `uid`, `packages[]` |

Ответ — `{ id, ok, error? }` плюс поля. Коды ошибок: `consent`, `background`, `no_service`, `no_apps`, `no_address`, `bad_cidr:…`, `unsupported`, `denied`, `bad_proto`, `bad_address`, `unknown_op:…`, `failed`. Событие `{ event: "vpn.stopped", reason: "revoked" | "stopped" }` приходит без запроса.

`allow` пуст — через VPN все, кроме `disallow`. Само приложение в туннель не попадает, если не задан `self`. С `self` оно в VPN: так программа может отвечать приложениям из туннеля своими сокетами (ответы её uid Android ведёт в туннель, только если uid в VPN), а свои исходящие сокеты помечает `protect` — иначе они уйдут в её же туннель. Ни одного приложения из `allow` не нашлось — отказ `no_apps`, а не «все»: пустой список разрешённых система поняла бы как «все приложения».

Скрипт приложения (`assets/vwv/app.js`, в `vapk` — ключ `-script`) ставится сразу после моста, до скриптов страницы.
