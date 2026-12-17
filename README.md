<p align="center">
  <img src="platforms/app/brand/icon.png" width="128" alt="VoxAuth">
</p>

<h1 align="center">
  VoxAuth
  <a href="README.md"><img src="https://img.shields.io/badge/English-178a5c?style=for-the-badge" alt="English"></a>
  <a href="README.ru.md"><img src="https://img.shields.io/badge/%D0%A0%D1%83%D1%81%D1%81%D0%BA%D0%B8%D0%B9-3a3f44?style=for-the-badge" alt="Русский"></a>
</h1>

<p align="center">
  Confirm logins and actions on your site from your phone — with one swipe.<br>
  Self-hosted push 2FA / MFA server and authenticator app for websites, SSH and proxies — no TOTP codes, SMS or cloud.
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-34e89e" alt="MIT"></a>
  <img src="https://img.shields.io/badge/platforms-Android%20%7C%20iOS%20%7C%20Windows%20%7C%20macOS%20%7C%20Linux-1fc983" alt="Android, iOS, Windows, macOS, Linux">
  <a href="platforms/sdk"><img src="https://img.shields.io/badge/SDK-PHP%20%7C%20Go%20%7C%20Python%20%7C%20Node.js-0d1613" alt="SDK: PHP, Go, Python, Node.js"></a>
  <img src="https://img.shields.io/badge/self--hosted-no%20cloud-0d1613" alt="Self-hosted">
</p>

<p align="center">
  <img src="platforms/app/brand/promo/en.png" alt="VoxAuth — requests, projects, allowed IPs">
</p>

<p align="center">
  <a href="https://apps.apple.com/app/voxauth/id6844810733"><img src="https://toolbox.marketingtools.apple.com/api/v2/badges/download-on-the-app-store/black/en-us" height="54" alt="Download on the App Store"></a>
  <br>
  <sub>Android, Windows, macOS, Linux — <a href="https://github.com/Falknat/VoxAuth/releases">Releases</a></sub>
</p>

<!-- swipe demo: put the recording into platforms/app/brand/promo/swipe.gif and uncomment
<p align="center">
  <img src="platforms/app/brand/promo/swipe.gif" width="320" alt="A login question arrives and is allowed with one swipe">
</p>
-->

**One request — and the answer from the user's phone:**

```sh
curl -sk https://127.0.0.1:8090/api/ask -H "Authorization: Bearer $VAUTH_KEY" -d '{
  "subject": "user1", "title": "Login to the panel", "wait": 60,
  "fields": [["IP", "1.2.3.4"], ["Country", "DE"], ["Browser", "Chrome"]],
  "buttons": [{"id": "allow", "label": "Allow", "style": "primary"}, {"id": "block", "label": "Block", "style": "danger"}]}'
# → {"status": "answered", "button": "allow", "device": {…}, "proof": {"sig": "…"}}
```

## Why not TOTP, SMS or a Telegram bot

| | TOTP code | SMS | Telegram bot | **VoxAuth** |
|---|---|---|---|---|
| What the user does | opens an app, retypes 6 digits | waits, retypes a code | taps a button | **one swipe** |
| What the user sees | nothing but a code | one line of text | your message | **title, text, up to 20 fields, your buttons** |
| Beyond login (payments, settings, IP allow-lists) | no | paid per message | yes | **yes, plus a list of linked items with revoke / extend** |
| Proof of who pressed what | no | no | trust Telegram | **ECDSA signature by the device key, checkable by you** |
| A code to type into a phishing page | yes | yes | no | **no** |
| Third parties and costs | — | SMS gateway, per message | Telegram, a bot token, regional blocks | **none: your site or your server** |

## Already in use

Not only websites — anything that has a login:

- **SOCKS5 proxy** — a connection from an unknown IP is held until the owner swipes: the phone shows
  the IP, city and account. Allowed IPs then live on the phone as a list with countdown timers —
  extend or revoke any of them in one tap.
- **SSH** — logging into a server waits for a swipe on the phone: a second factor on top of the key
  or password with no codes to type — a stolen key alone no longer opens the server — and a signed
  record of who let whom in.

## What it is

VoxAuth is an app for Android, iOS, Windows, macOS and Linux plus a small protocol for your site.
When something important happens — a login from a new IP, a payment, a settings change — your site
asks the phone a question. The user sees who asks and why, and swipes **Allow** or **Deny**.
Every answer is signed by the device's own key, so the site can prove later who pressed what.

```mermaid
sequenceDiagram
    participant U as User
    participant S as Your site
    participant A as VoxAuth app
    U->>S: Log in from a new IP
    S->>A: Question: "Login to the panel", IP, country, browser
    A->>U: Confirmation page opens, sound and vibration
    U->>A: Swipe "Allow"
    A->>S: Answer signed with the device key (ECDSA P-256)
    S->>U: Access granted
```

## Try it in a minute — no site needed

The app has a built-in test project: pairing, a question, the swipe and the signed answer work exactly
as with a real project, but nothing leaves the device.

<img src="demo-qr.png" width="160" align="right" alt="Test project QR code: vauth1:demo">

1. Install VoxAuth (Android, Windows, macOS, Linux — [Releases](https://github.com/Falknat/VoxAuth/releases);
   iOS — [App Store](https://apps.apple.com/app/voxauth/id6844810733)).
2. Tap **+** and scan this QR code — or paste `vauth1:demo` into the key field and tap **Continue**.
3. Tap **Pair**: **Test project** appears under **Projects**.
4. Tap its row or the bell — a sign-in request opens with sound (or as a notification when the app
   is hidden). Swipe **Allow** or **Deny**.

To remove it — the trash icon, as with any project.
<br clear="right">

## Features

- **Nothing to type** — no codes, no passwords, no switching between apps: the question opens on
  its own with sound and vibration, the user reads who asks and why, and swipes. Pairing is done
  once by scanning a QR code.
- **Every platform** — Android, iOS, Windows, macOS and Linux (Windows and Linux on x64 and ARM),
  one app with the same look everywhere. A native window on the system WebView, no Electron; on a
  computer it lives in the tray and shows questions as notifications.
- **Pairing by QR** — the site shows a QR code (and an optional 6-digit PIN), the app scans it
  inside an on-screen frame. The same string can be pasted by hand.
- **Rich questions** — title, text, up to 20 fields (IP, country, browser…), 1–3 buttons with
  their own labels and styles.
- **Signed answers** — ECDSA P-256; private keys are kept on the device in an encrypted database
  protected by the OS (DPAPI, Keychain, Secret Service, Android Keystore). The site keeps the
  signature as proof.
- **Biometrics** — a project can require a fingerprint / Face ID for every answer.
- **Links list** — the site can show the user what is tied to their account (allowed IPs,
  sessions, API keys) with timers; the user can revoke or extend any entry from the phone.
- **Transfer** — move all pairings to another device with a QR code, no server involved.
- **Many projects** in one app, each with its own name, icon and keys.
- **Privacy** — no accounts, no analytics, no history on the server: questions live in memory,
  the site decides what to store.
- **Extensible** — custom fields (`extra`) and custom request types (`onCall`) work without
  updating the app protocol or the SDK.

## Two ways to connect a site

| | Simple mode | `vauth-server` |
|---|---|---|
| What to install | nothing — one endpoint on your site | a separate server next to your project |
| How questions arrive | the app polls the site every 3 seconds while open | instantly, over a persistent connection |
| Code | one-file SDK for PHP, Go, Python, Node.js | HTTP API from any language |
| Good for | a single site, quick start | many projects, webhooks, devices that stay offline |

## What developers get

VoxAuth is a building block, not a black box: you decide what to ask, what each button means and
what to do with the answer. Out of the box:

- **One integration — every user** — the same API reaches phones and computers on Android, iOS,
  Windows, macOS and Linux; no per-platform code, no push certificates, no app-store accounts.
- **Pairing in one call** — a one-time string, a ready QR as PNG or SVG, an optional PIN that burns
  after 5 wrong tries, your own lifetime. Know the moment it's paired: status polling or a webhook.
- **Ask and get the answer in the same request** — title, text, up to 20 fields, 1–3 buttons in
  three styles. The request can wait for the answer up to 5 minutes; repeats with the same `key`
  merge into one question; a question lives up to a day and reaches a phone that comes online later.
- **Every word is yours** — question title and text, field names and values, button labels and
  styles (two buttons become a swipe with your labels), project name and pairing caption (updated
  on the phone without re-pairing), list title, revoke and extend button labels, each row's text.
  The app adds nothing of its own.
- **Live timers** — a question counts down on its card, highlights the last 30 seconds and locks
  its buttons when time is up; list rows count down to their expiry, highlight the last 5 minutes
  and disappear on their own. Timers follow your server's clock, not the phone's.
- **Private `meta`** — any JSON attached to a question that never reaches the device and comes back
  with the answer: what to block, what to allow.
- **Several devices per user** — the question goes to all of them, the first answer wins.
  No devices — you get `no_devices` and fall back to a regular login.
- **Proof of every click** — each answer and action carries the device's ECDSA signature. Verify it
  without the server and keep it as an audit trail of who pressed what.
- **Biometrics on demand** — per pairing: every answer only with a fingerprint or Face ID.
- **Device management** — a user's devices with online status and live connections, rename,
  unpair remotely: the phone drops the pairing instantly.
- **Your list on the user's phone** — sessions, allowed IPs, trusted browsers, API keys — with
  countdown timers and country flags. The user revokes or extends any entry from the phone; you
  receive it through a reliable queue with acknowledgement (survives restarts) or a webhook.
- **Signed webhooks** (HMAC-SHA256): `answered`, `paired`, `unpaired`, `action`.
- **Multi-tenant server** — any number of projects on one server, each with its own signing key and
  isolated API key; the API can be opened to other people, with brute-force protection.
- **Room to grow** — your own fields (`extra`) and new action types pass through the server and
  the SDK untouched: new app features don't require updating either.
- **All of it without a server, too** — in simple mode pairing, questions, the list, revoke,
  extend and custom calls work over one endpoint on your site. The SDK checks signatures, clocks
  and fields; storage stays yours. Self-signed HTTPS is supported via certificate pinning.

Every endpoint, field and error code: **[API reference](platforms/sdk/api.md)** (in Russian).

## Quick start (simple mode)

Pick your language in [`platforms/sdk/examples`](platforms/sdk/examples) — one file each, run
instructions are in the file header. For example, PHP:

```sh
cd platforms/sdk/examples
php -S 0.0.0.0:8000 example.php
```

1. Open `http://<your LAN IP>:8000` in a browser (not `localhost` — the phone must reach it).
2. Press **Connect phone**, then **+** in VoxAuth on the phone, scan the QR and enter the PIN.
3. Press **Ask phone** — the question appears on the phone; answer it and the page shows the result.

In your own project the SDK does the protocol, and you supply storage via handlers. Node.js:

```js
const VoxAuth = require('./voxauth')
const vox = new VoxAuth({ url: 'https://site.com/api/vauth', name: 'My site' })

vox.pairing(async (id) => db.pairingById(id))              // { key, ...your fields } or null
vox.onPair(async (inp) => { /* check token and PIN, save inp.key */ })
vox.onPoll(async (pairing) => ({ requests: await db.pendingFor(pairing.userId) }))
vox.onAnswer(async (pairing, requestId, button, proof) => { /* save the answer */ return true })

app.post('/api/vauth', vox.http)                            // before express.json()
```

| Language | SDK | Example |
|---|---|---|
| PHP 8.1+ | [`class_VoxAuth.php`](platforms/sdk/class_VoxAuth.php) | [`example.php`](platforms/sdk/examples/example.php) |
| Go 1.24+ | [`voxauth.go`](platforms/sdk/voxauth.go) | [`example.go`](platforms/sdk/examples/example.go) |
| Python 3 | [`voxauth.py`](platforms/sdk/voxauth.py) | [`example.py`](platforms/sdk/examples/example.py) |
| Node.js 18+ | [`voxauth.js`](platforms/sdk/voxauth.js) | [`example.js`](platforms/sdk/examples/example.js) |

## vauth-server

```sh
vauth-server                 # run; creates vauth.json next to it on first start
vauth-server --start         # install as a service with autostart (systemd / launchd / Windows)
vauth-server --infoproject   # list projects and show an API key
```

Then call the API with the project key: `POST /api/pair` to get a QR, `POST /api/ask` to ask a
question and wait for the answer. Details, config and webhooks are in
[`platforms/sdk/api.md`](platforms/sdk/api.md).

## Building

Requires Go, Node.js and git.

```sh
node build.js            # menu
node build.js windows    # build/windows — vAuth.exe (amd64, arm64)
node build.js mac        # build/mac — vAuth.app (Apple Silicon)
node build.js linux      # build/linux — amd64, arm64
node build.js android    # build/android — .apk and .aab
node build.js ios        # build/ios — .ipa (ad-hoc signed)
node build.js server     # build/server — vauth-server for all systems
node build.js all
```

The version (`platforms/app/version.go`) is shared by all platforms and bumped on every build.

## Repository layout

| Path | What |
|---|---|
| `front/` | app UI (Vue) — the same on every platform |
| `platforms/app/` | the app: Go core (pairings, keys, polling, transfer) and platform glue |
| `platforms/server/` | `vauth-server` |
| `platforms/sdk/` | SDKs, examples and the protocol docs |
| `platforms/vwebview/` | native window / WebView shell for all platforms — [vwebview](https://git.voxsel.ru/p/vwebview.git) |
| `platforms/dbvox/` | embedded encrypted database — [dbVox](https://git.voxsel.ru/p/dbvox.git) |
| `build.js` | build script for all targets |

## Built on

VoxAuth stands on two of the author's open libraries. Both are pure Go with no dependencies — take
them for your own projects.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://git.voxsel.ru/p/vwebview.git"><b>vwebview</b></a><br>
      A website as a native app on Windows, macOS, Linux, Android and iOS: a window on the system
      web engine and a bridge between the page and Go. Only the Go standard library — no cgo, no
      Rust, no npm, no Electron. Packs <code>.app</code>, APK and IPA with Go alone, from any OS,
      Windows included — no Xcode, no Android Studio. Tray, notifications, frameless shaped windows,
      biometric keys in Secure Enclave and Android Keystore, APNs push.
    </td>
    <td width="50%" valign="top">
      <a href="https://git.voxsel.ru/p/dbvox.git"><b>dbVox</b></a><br>
      An embedded database for Go: one file per database, no server. Typed tables with keys,
      unique fields and indexes, chained queries, all-or-nothing transactions that survive a crash,
      revisions against races, migrations, online backup and optional encryption of values with
      your own key.
    </td>
  </tr>
</table>

Their copies live in `platforms/vwebview` and `platforms/dbvox`, and `build.js` **updates them
automatically** from their repositories before every build: a new commit replaces the files, no
connection — the copy in the project is built. To build the copies as they are (for example, with
your own changes), set `AUTO_UPDATE_LIBS = false` at the top of `build.js`.

## More from the author

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://vonnect.ru"><b>Vonnect</b></a><br>
      All your remote machines in one window: RDP, SSH and web panels side by side in tabs, a
      folder tree of connections synced through an end-to-end encrypted cloud. Its own RDP stack
      written from scratch — H.264 4:4:4 on the GPU, 8-stream file transfer — and its own RDP
      server for Mac and Windows with 2FA. Free, no connection limits.
    </td>
    <td width="50%" valign="top">
      <a href="https://vserf.ru"><b>vSerf</b></a><br>
      The whole server in one panel: sites, mail, databases and virtual machines. A single
      dependency-free binary for Linux that replaces both a hosting panel and a hypervisor —
      nginx, multiple PHP versions, MySQL / PostgreSQL, automatic SSL, DKIM mail, KVM and LXC
      with a browser console and Proxmox backup import.
    </td>
  </tr>
</table>

## Contacts

I'm active on Telegram and glad to hear any feedback: bug reports, ideas, questions about integrating
VoxAuth into your project, or just your impressions — I answer personally.

- Telegram — [@voxsel_ru](https://t.me/voxsel_ru)
- Email — [info@voxsel.ru](mailto:info@voxsel.ru)
- Site — [voxsel.ru](https://voxsel.ru): all projects and contacts in one place

## License

[MIT](LICENSE) — free to use, modify and ship in your own projects, including commercial ones;
just keep the copyright notice.
