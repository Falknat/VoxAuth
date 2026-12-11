/*
====== VoxAuth — подтверждение действий с телефона, простой режим ======
Один файл: Node.js 18+, без зависимостей (только crypto). Сервер vauth-server не нужен: программа
VoxAuth сама опрашивает сайт раз в 3 секунды. Протокол — docs api.md, «Простой режим». То же, что
class_VoxAuth.php, voxauth.go и voxauth.py; попробовать за 5 минут — examples/example.js.

Модуль НЕ хранит данные: база, таблицы, ORM — свои у сайта. Модуль делает протокол: строку для
QR, проверку подписи и времени, разбор запросов программы, проверку полей и формат ответов.
Сайт отдаёт обработчики — что найти и что сохранить. Обработчики могут быть async.

Модуль — только связь: новые возможности программы не требуют его обновлять. Свои поля сайт
кладёт в 'extra' (у вопроса, списка, строки, ответа onPoll) — программа получит их рядом с
остальными. Новый тип запроса программы приходит в onCall целиком.

--- ИНСТРУКЦИИ ---
1. ПРИ ДОБАВЛЕНИИ НОВЫХ МЕТОДОВ, ОБНОВИТЬ ИНСТРУКЦИЮ
2. МОДУЛЬ ПОЛНОСТЬЮ УНИВЕРСАЛЬНЫЙ: никакой базы и сущностей сайта внутри
3. Подпись проверяется по СЫРОМУ телу запроса до вызова обработчиков — не менять порядок в handle()
4. Не учить модуль новым полям и типам запросов: им место в 'extra' и onCall

--- ПОДКЛЮЧЕНИЕ ---

  const VoxAuth = require('./voxauth')
  const vox = new VoxAuth({ url: 'https://site.ru/api/vauth', name: 'Мой сайт' })

  vox.pairing(async (id) => db.pairingById(id))          // { key, ваши поля } или null
  vox.onPair(async (inp) => { ... })                      // VoxAuth.paired(id) | VoxAuth.badPin(left) | VoxAuth.BAD_TOKEN
  vox.onPoll(async (pairing, inp) => ({ requests: await db.pendingFor(pairing.userId) }))
  vox.onAnswer(async (pairing, requestId, button, proof, inp) => { ... })   // true или код

  Адрес для программы — одно из:
    node:http  if (req.url === '/api/vauth') return vox.http(req, res)
    Express:   app.post('/api/vauth', vox.http)
               (до express.json(): модулю нужно сырое тело; или express.raw({ type: () => true }))
    Свой:      const { status, body } = await vox.respond(rawBody, req.headers['x-vauth-signature'])
               vox.handle(rawBody, sig) — объект ответа; rawBody — Buffer, как пришёл

--- ПАРАМЕТРЫ КОНСТРУКТОРА ---
  url   — адрес обработчика; уходит в QR. https с настоящим сертификатом; http — если сертификата
          нет (сервер по IP): ответы сайта тогда не защищены от посредника
  name  — название проекта в программе, до 100 символов
  pin   — сайт сам отдаёт https с самоподписанным сертификатом: VoxAuth.pinOf(certDer) уходит в
          QR, программа узнаёт сайт по ключу сертификата, а не по УЦ. Нет — обычная проверка
  skew  — допустимое расхождение часов устройства, секунды (300)
  log   — куда писать ошибки обработчиков сайта (console.error)

--- ЧТО ХРАНИТ САЙТ (как угодно) ---
  токены привязки — token, userId, хэш PIN, попытки, срок (10 минут), использован ли
  привязки        — id, userId, key (открытый ключ из pair), device, platform
  вопросы         — объект из VoxAuth.request() + userId, статус, ответ, proof

────────────────────────────────────────────────────
Обработчики (API для программы)
────────────────────────────────────────────────────

Регистрируются вызовом (vox.onPoll(fn)), возвращают vox — можно цепочкой. Последним аргументом
каждый получает inp — весь запрос программы: поля, которых модуль не знает, тоже там.

  pairing(fn(id) -> object | null)            — ОБЯЗАТЕЛЬНО. Привязка по id: объект с key (как пришёл
                                                в pair) и любыми своими полями; нет — null.
                                                Этот объект приходит в остальные обработчики как pairing

  onPair(fn(inp) -> object | string)          — привязать устройство. inp: token, pin, key, device, platform
                                                Сайт: найти токен, сверить PIN (VoxAuth.pinOk), сохранить
                                                привязку с inp.key, пометить токен использованным.
                                                Вернуть VoxAuth.paired(id) | VoxAuth.badPin(left) | VoxAuth.BAD_TOKEN

  onPoll(fn(pairing, inp) -> object)          — что показать: { requests: [...], links: {...} }
                                                requests — висящие вопросы (из VoxAuth.request()),
                                                links — список (необязательно, см. ниже)
                                                Можно добавить name и comment — программа обновит их,
                                                extra — свои поля ответа

  onAnswer(fn(pairing, requestId, button, proof, inp) -> true | string)
                                              — ответ. Сайт: найти вопрос пользователя этой привязки,
                                                проверить срок, статус, кнопку (VoxAuth.buttonOk),
                                                сохранить ответ и proof — первым ответом.
                                                Вернуть true | NOT_FOUND | EXPIRED | DECIDED | BAD_BUTTON

  onRevoke(fn(pairing, linkId, proof, inp) -> boolean | string)
                                              — человек отозвал строку списка. false или NOT_FOUND — строки нет

  onExtend(fn(pairing, linkId, proof, inp) -> number | string | false)
                                              — человек продлил строку списка. На сколько — решает сайт:
                                                сдвинуть срок у себя и вернуть новый (секунды Unix).
                                                false или NOT_FOUND — строки нет; другой код — отказ

  onCall(fn(type, pairing, inp, proof) -> object | string | true)
                                              — любой другой запрос программы (её новые возможности).
                                                Объект уходит программе как есть, строка — код ошибки.
                                                Нет обработчика — программа получит unsupported

  onUnpair(fn(pairing, inp))                  — человек удалил проект в программе: удалить привязку

  handle(body, sig) -> Promise<object>        — ответ на запрос программы (объект для JSON)
  respond(body, sig) -> Promise<{status, body}> — то же строкой JSON; ошибка обработчика — в log, 500
  http(req, res) -> Promise                   — обработчик для node:http и Express (прочитает тело сам)

────────────────────────────────────────────────────
Функции для сайта
────────────────────────────────────────────────────

--- Привязка ---
  VoxAuth.token()                             — новый токен привязки (128 бит)
  VoxAuth.pin()                               — PIN из 6 цифр; хранить VoxAuth.pinHash(pin)
  VoxAuth.pinHash(pin) / pinOk(pin, hash)     — хэш PIN и проверка (hash пустой — PIN не нужен).
                                                Формат — как у voxauth.go: pbkdf2-sha256$итерации$соль$хэш
  VoxAuth.id(prefix)                          — случайный id: 'pr_' для привязки, 'rq_' для вопроса
  VoxAuth.pinOf(certDer)                      — отпечаток ключа самоподписанного сертификата для pin
  vox.start(token, { comment, pin, bio })     — строка для QR и ручного ввода
                                                pin: true — программа спросит PIN (показать рядом с QR)
                                                bio: true — ответы с устройства только по отпечатку

--- Вопросы ---
  VoxAuth.request(id, title, opts)            — вопрос в формате программы (проверен), хранить как есть
                                                opts: text, fields [['IP', '1.2.3.4'], ...] (до 20),
                                                buttons [{ id: 'allow', label: 'Пустить', style: 'primary' }, ...] (1–3),
                                                ttl (секунды, 180), created (секунды, сейчас), expires,
                                                extra — свои поля (до 4 КБ JSON)
                                                без buttons — «Разрешить» (allow) и «Запретить» (deny)
  VoxAuth.buttonOk(request, button)           — есть ли такая кнопка у вопроса
  VoxAuth.expired(request)                    — истёк ли вопрос

--- Список в программе ---
  В onPoll: links: { title: 'Разрешённые IP', action: 'Отозвать', extend: 'Продлить',
                     items: [{ id: 'ip1', title: '1.2.3.4', text: 'Москва', expires: now + 3600 }, ...] }
  expires — когда строка кончится (секунды Unix): программа покажет таймер и сама уберёт строку
  по сроку. extend — надпись кнопки продления у строк со сроком; нет — продлевать нельзя.
  Пусто или нет — значка в программе нет. Лишнее обрезается: 100 строк, title 200, text 500,
  id до 128 (длиннее — строка пропускается). У списка и строк может быть extra

--- Доказательство ---
  proof — { body, sig, key, pairing }: тело и подпись запроса, ключ и id привязки.
  Хранить вместе с ответом (это JSON) — «кто и что нажал»
  VoxAuth.verifyProof(proof)                  — проверить доказательство заново (boolean)

--- Ответы обработчиков ---
  VoxAuth.paired(id, name, comment)           — успешная привязка (name, comment — необязательно)
  VoxAuth.badPin(left)                        — неверный PIN, осталось попыток. 0 — сжечь токен и BAD_TOKEN
  Коды: BAD_TOKEN, NOT_FOUND, EXPIRED, DECIDED, BAD_BUTTON
  В каждый ответ модуль сам кладёт now — часы сайта: по ним программа считает таймеры

--- ПРИМЕР: вход с подтверждением ---
  const rq = VoxAuth.request(VoxAuth.id('rq_'), 'Вход в кабинет', { fields: [['IP', ip]] })
  await db.saveQuestion(userId, rq)             // onPoll отдаст его телефону
  // страница ждёт, раз в 1–2 с спрашивает у сайта статус; onAnswer сохранил кнопку — пускать при 'allow'

--- ПРИМЕР: разрешённый IP на час ---
  vox.onExtend(async (p, ip) => (await db.extendIp(p.userId, ip, 3600)) || VoxAuth.NOT_FOUND)   // новый срок
*/

'use strict'

const crypto = require('crypto')

// Запросы программы — короткий JSON; больше 64 КБ — не программа, не читаем
const MAX_BODY = 65536
// Свои поля одной записи (extra) — до 4 КБ JSON
const MAX_EXTRA = 4096
// Кнопки, которые программа рисует, если у вопроса своих нет
const DEFAULT_BUTTONS = ['allow', 'deny']
const STYLES = ['primary', 'danger', 'normal']
const PLATFORMS = ['android', 'ios', 'windows', 'macos', 'linux']
const PIN_ITER = 100000

// Поля, которые знает модуль: extra их не перекрывает, чтобы не обойти проверки
const REQUEST_KEYS = ['id', 'title', 'text', 'fields', 'buttons', 'created', 'expires', 'biometric']
const LINK_KEYS = ['id', 'title', 'text', 'expires']
const LINKS_KEYS = ['title', 'action', 'extend', 'items']
const POLL_KEYS = ['requests', 'links', 'name', 'comment', 'now']

// Эти коды выставляет только сам модуль — сайту их возвращать незачем
const BAD_REQUEST = 'bad_request' // неверные поля или старый ts
const BAD_SIGNATURE = 'bad_signature' // подпись не сошлась
const UNPAIRED = 'unpaired' // привязки нет — программа удалит проект у себя
const UNSUPPORTED = 'unsupported' // сайт такого запроса не знает — программа спрячет возможность

const B64 = /^[A-Za-z0-9+/]*={0,2}$/

const now = () => Math.floor(Date.now() / 1000)
const isObj = (v) => v !== null && typeof v === 'object' && !Array.isArray(v)
const str = (v) => (v === undefined || v === null ? '' : String(v))

// Целое из числа или строки цифр; иначе исключение — как int() у Python-версии
function toInt(v) {
  const n = typeof v === 'string' && v.trim() !== '' ? Number(v) : v
  if (typeof n !== 'number' || !Number.isFinite(n)) throw new TypeError('VoxAuth: ожидалось число')
  return Math.trunc(n)
}

class VoxAuth {
  // Ошибки настройки — исключением сразу: с неверным url программа не сможет привязаться,
  // и лучше узнать это при разработке, а не по жалобам пользователей
  constructor({ url, name, pin = null, skew = 300, log = null } = {}) {
    this.url = str(url)
    this.name = str(name).trim()
    // не this.pin: так называется функция PIN
    this.certPin = pin || null
    this.skew = toInt(skew)
    this.log = log || ((e) => console.error('VoxAuth:', e))
    if (!VoxAuth._urlOk(this.url)) throw new Error('VoxAuth: url — https:// или http://')
    if (this.certPin !== null) {
      const raw = /^[A-Za-z0-9_-]+$/.test(this.certPin) ? Buffer.from(this.certPin, 'base64url') : Buffer.alloc(0)
      if (raw.length !== 32 || !this.url.toLowerCase().startsWith('https://')) {
        throw new Error('VoxAuth: pin — из pinOf() и только с https://')
      }
    }
    if (!this.name || [...this.name].length > 100) throw new Error('VoxAuth: name — от 1 до 100 символов')
    this._fn = {}
    // Готовый обработчик для app.post(path, vox.http): this привязан
    this.http = this.http.bind(this)
  }

  // ====== ОБРАБОТЧИКИ ======
  // Возвращают vox — можно цепочкой

  // Найти привязку по id. Нужен всегда: без открытого ключа привязки нельзя проверить подпись
  pairing(fn) { this._fn.pairing = fn; return this }
  // Новое устройство сканировало QR
  onPair(fn) { this._fn.pair = fn; return this }
  // Программа спрашивает вопросы (раз в 3 с, пока открыта)
  onPoll(fn) { this._fn.poll = fn; return this }
  // Человек нажал кнопку
  onAnswer(fn) { this._fn.answer = fn; return this }
  // Человек отозвал строку списка (сессию, IP)
  onRevoke(fn) { this._fn.revoke = fn; return this }
  // Человек продлил строку списка
  onExtend(fn) { this._fn.extend = fn; return this }
  // Запрос программы, которого модуль не знает
  onCall(fn) { this._fn.call = fn; return this }
  // Человек удалил проект в программе
  onUnpair(fn) { this._fn.unpair = fn; return this }

  // ====== ПРИВЯЗКА ======

  // Строка для QR: vauth1: + base64url(JSON). m=poll говорит программе «опрашивай сайт сам»,
  // u — куда слать запросы, t — одноразовый токен, по которому сайт узнает пользователя в onPair.
  // PIN в строку не кладётся: его показывают отдельно, чтобы сфотографированного QR не хватило
  start(token, { comment = '', pin = false, bio = false } = {}) {
    const data = { v: 1, m: 'poll', n: this.name, u: [this.url], t: str(token) }
    const c = VoxAuth._cut(comment, 200)
    if (c) data.c = c
    if (pin) data.p = true
    if (bio) data.b = true
    if (this.certPin) data.s = this.certPin
    return 'vauth1:' + Buffer.from(JSON.stringify(data)).toString('base64url')
  }

  // Токен привязки: 128 бит из crypto — угадать нельзя, base64url — безопасен в QR и JSON
  static token() {
    return crypto.randomBytes(16).toString('base64url')
  }

  // PIN из 6 цифр. С 5 попытками шанс угадать — 1 из 200 000
  static pin() {
    return String(crypto.randomInt(1000000)).padStart(6, '0')
  }

  // PIN хранить хэшем, как пароль: утечка базы не даёт привязать чужой токен
  static pinHash(pin) {
    const salt = crypto.randomBytes(16)
    const dk = crypto.pbkdf2Sync(str(pin), salt, PIN_ITER, 32, 'sha256')
    const enc = (b) => b.toString('base64').replace(/=+$/, '')
    return `pbkdf2-sha256$${PIN_ITER}$${enc(salt)}$${enc(dk)}`
  }

  // hash пустой — токен выдан без PIN, проверять нечего. Пустой PIN при заданном хэше — сразу нет
  static pinOk(pin, hash) {
    if (!hash) return true
    const parts = String(hash).split('$')
    if (!pin || parts.length !== 4 || parts[0] !== 'pbkdf2-sha256') return false
    if (!/^\d+$/.test(parts[1]) || !B64.test(parts[2]) || !B64.test(parts[3])) return false
    const it = Number(parts[1])
    if (it < 1 || it > 10000000) return false
    const salt = Buffer.from(parts[2], 'base64')
    const want = Buffer.from(parts[3], 'base64')
    if (!want.length) return false
    const got = crypto.pbkdf2Sync(String(pin), salt, it, want.length, 'sha256')
    return crypto.timingSafeEqual(got, want)
  }

  // Случайный id привязки или вопроса. Случайный, а не автоинкремент: по id нельзя перебрать
  // чужие привязки (хотя без ключа устройства подпись всё равно не сойдётся)
  static id(prefix = '') {
    return prefix + crypto.randomBytes(16).toString('hex')
  }

  // Отпечаток для pin: base64url(SHA-256) открытого ключа сертификата (DER). От ключа, а не от
  // сертификата: перевыпуск на том же ключе привязки не ломает, новый ключ — ломает
  static pinOf(certDer) {
    const spki = new crypto.X509Certificate(certDer).publicKey.export({ type: 'spki', format: 'der' })
    return crypto.createHash('sha256').update(spki).digest('base64url')
  }

  // Ответ onPair при успехе. name и comment — если хотите сразу заменить то, что было в QR
  static paired(id, name, comment) {
    const out = { id }
    if (name !== undefined && name !== null) out.name = name
    if (comment !== undefined && comment !== null) out.comment = comment
    return out
  }

  // Неверный PIN; left программа покажет человеку («осталось 3 попытки»)
  static badPin(left) {
    return { error: 'bad_pin', left: Math.max(0, toInt(left)) }
  }

  // ====== ВОПРОСЫ ======

  // Вопрос в том виде, в каком его ждёт программа. Проверка здесь, при создании: ошибку
  // в полях сайт увидит сразу исключением, а не тем, что телефон молча не показал вопрос.
  // expires обязателен: по нему программа сама убирает вопрос, даже если сайт недоступен
  static request(id, title, { text = '', fields = null, buttons = null, ttl = 180, created = null, expires = null, extra = null } = {}) {
    id = str(id)
    title = str(title).trim()
    if (!id || id.length > 128) throw new Error('VoxAuth: id вопроса — от 1 до 128 символов')
    if (!title || [...title].length > 200) throw new Error('VoxAuth: title — от 1 до 200 символов')
    created = created === null || created === undefined ? now() : toInt(created)
    const r = {
      id,
      title,
      created,
      expires: expires === null || expires === undefined ? created + Math.max(10, toInt(ttl || 180)) : toInt(expires),
    }

    if (text) r.text = String(text)

    fields = fields || []
    if (!Array.isArray(fields)) throw new TypeError('VoxAuth: fields — массив пар')
    if (fields.length > 20) throw new Error('VoxAuth: fields — до 20')
    if (fields.length) {
      r.fields = fields.map((f) => {
        if (!Array.isArray(f)) throw new TypeError('VoxAuth: поле — пара [название, значение]')
        return [str(f[0]), str(f[1])]
      })
    }

    if (buttons !== null && buttons !== undefined) {
      if (!Array.isArray(buttons) || buttons.length < 1 || buttons.length > 3) {
        throw new Error('VoxAuth: buttons — от 1 до 3')
      }
      const ids = []
      // id кнопки уникален: по нему сайт узнаёт, что нажали
      r.buttons = buttons.map((b) => {
        const bid = str(b && b.id)
        const label = str(b && b.label).trim()
        if (!bid || bid.length > 64 || ids.includes(bid) || !label) {
          throw new Error('VoxAuth: у кнопки нужны уникальный id (до 64) и label')
        }
        ids.push(bid)
        const style = str(b.style || 'normal')
        return { id: bid, label, style: STYLES.includes(style) ? style : 'normal' }
      })
    }

    if (extra && !(isObj(extra) && Object.keys(extra).length === 0)) {
      if (!VoxAuth._extraOk(extra)) throw new Error('VoxAuth: extra — объект, до 4 КБ JSON')
      r.extra = extra
    }
    return r
  }

  // Есть ли кнопка у вопроса. Проверять в onAnswer обязательно: подпись доказывает, кто
  // ответил, но не то, что такая кнопка вообще была
  static buttonOk(request, button) {
    const list = (request && Array.isArray(request.buttons) && request.buttons.map((b) => b && b.id)) || []
    return (list.length ? list : DEFAULT_BUTTONS).includes(button)
  }

  // Истёк ли вопрос: поздний ответ не должен пропустить, когда страница уже показала отказ
  static expired(request) {
    const e = Number(request && request.expires)
    return !Number.isFinite(e) || e <= Date.now() / 1000
  }

  // ====== ДОКАЗАТЕЛЬСТВО ======

  // Проверить сохранённый proof в любой момент (спор «я не нажимал»): закрытый ключ есть
  // только на устройстве, значит подпись мог сделать только его владелец
  static verifyProof(proof) {
    if (!isObj(proof) || !('body' in proof) || !('sig' in proof) || !('key' in proof)) return false
    return VoxAuth._verify(Buffer.from(str(proof.body), 'utf8'), str(proof.sig), str(proof.key))
  }

  // ====== API ДЛЯ ПРОГРАММЫ ======

  // node:http и Express: прочитать запрос, обработать, ответить JSON. Если тело уже разобрал
  // express.json(), подпись проверить нечем — нужен express.raw() или подключение до него
  async http(req, res) {
    let status = 200
    let body
    if (req.method !== 'POST') {
      body = JSON.stringify({ error: BAD_REQUEST, now: now() })
    } else {
      let raw
      if (Buffer.isBuffer(req.body)) raw = req.body
      else if (req.body !== undefined && typeof req.body !== 'string') raw = null
      else if (typeof req.body === 'string') raw = Buffer.from(req.body, 'utf8')
      else raw = await VoxAuth._read(req)
      if (raw === null) {
        this.log(new Error('VoxAuth: тело уже разобрано (express.json?) — нужно сырое тело запроса'))
        status = 500
        body = JSON.stringify({ error: BAD_REQUEST, now: now() })
      } else {
        ;({ status, body } = await this.respond(raw, req.headers['x-vauth-signature']))
      }
    }
    res.writeHead(status, {
      'Content-Type': 'application/json; charset=utf-8',
      'Cache-Control': 'no-store', // ответ — вопросы конкретного человека, кэшировать нельзя
      'Content-Length': Buffer.byteLength(body),
    })
    res.end(body)
  }

  // handle() строкой JSON. Ошибка в обработчике сайта (база упала) — в log, наружу только код:
  // текст исключения с путями и SQL не должен уйти на чужое устройство
  async respond(body, sig) {
    try {
      return { status: 200, body: JSON.stringify(await this.handle(body, sig)) }
    } catch (e) {
      this.log(e)
      return { status: 500, body: JSON.stringify({ error: BAD_REQUEST, now: now() }) }
    }
  }

  // Ядро: ответ без чтения и вывода — для своего роутера. now — часы сайта в каждом ответе:
  // часы телефона могут уходить на минуты, а таймеры строк программа считает от этих
  async handle(body, sig) {
    const raw = Buffer.isBuffer(body) ? body : Buffer.from(str(body), 'utf8')
    const out = await this._route(raw, str(sig))
    out.now = now()
    return out
  }

  // Порядок шагов важен: обработчики сайта вызываются только для запроса с верной подписью,
  // поэтому в них можно доверять полям запроса
  async _route(body, sig) {
    if (!this._fn.pairing) throw new Error('VoxAuth: не задан обработчик pairing()')
    // 1. Тело как есть — подпись считается от этих байтов. Разобранный и собранный заново
    //    JSON мог бы отличаться пробелами или порядком полей, и подпись бы не сошлась
    if (body.length > MAX_BODY) return { error: BAD_REQUEST }
    const text = body.toString('utf8')
    let inp
    try {
      inp = JSON.parse(text)
    } catch {
      return { error: BAD_REQUEST }
    }
    if (!isObj(inp) || typeof inp.type !== 'string' || !Number.isInteger(inp.ts)) return { error: BAD_REQUEST }
    const kind = inp.type

    // 2. Открытый ключ: у pair — из тела (привязки ещё нет; подпись им доказывает, что
    //    устройство владеет парным закрытым ключом), у остальных — сохранённый ключ привязки
    let pairing = null
    let key
    if (kind === 'pair') {
      key = inp.key
      if (typeof key !== 'string' || key.length > 512 || !VoxAuth._load(key)) return { error: BAD_REQUEST }
    } else {
      const pid = inp.id
      pairing = typeof pid === 'string' && pid ? await this._fn.pairing(pid) : null
      if (!isObj(pairing) || typeof pairing.key !== 'string') return { error: UNPAIRED }
      key = pairing.key
    }

    // 3. Подпись ECDSA P-256 SHA-256, DER в base64
    if (!VoxAuth._verify(body, sig, key)) return { error: BAD_SIGNATURE }

    // 4. Время устройства: перехваченный старый запрос нельзя повторить позже
    if (Math.abs(Date.now() / 1000 - inp.ts) > this.skew) return { error: BAD_REQUEST }

    // 5. Действие. proof — тело, подпись и ключ: из них потом можно доказать, кто и что нажал.
    //    Неизвестный тип — не ошибка: это новая возможность программы, её решает onCall
    const proof = { body: text, sig, key, pairing: inp.id ?? null }
    switch (kind) {
      case 'pair': return this._doPair(inp, key)
      case 'poll': return this._doPoll(inp, pairing)
      case 'answer': return this._doAnswer(inp, pairing, proof)
      case 'revoke': return this._doRevoke(inp, pairing, proof)
      case 'extend': return this._doExtend(inp, pairing, proof)
      case 'unpair': return this._doUnpair(inp, pairing)
      default: return this._doCall(kind, inp, pairing, proof)
    }
  }

  // Привязка: модуль чистит поля устройства, сайт проверяет токен и PIN и сохраняет привязку.
  // Нет onPair — привязка на этом сайте выключена, любой токен неверный
  async _doPair(inp, key) {
    if (!this._fn.pair) return { error: VoxAuth.BAD_TOKEN }
    const token = inp.token
    if (typeof token !== 'string' || !token) return { error: VoxAuth.BAD_TOKEN }
    const platform = str(inp.platform)
    const res = await this._fn.pair({
      ...inp,
      token,
      pin: str(inp.pin),
      key,
      device: VoxAuth._cut(inp.device, 100),
      platform: PLATFORMS.includes(platform) ? platform : '',
    })
    if (typeof res === 'string') return { error: res } // код ошибки
    if (!isObj(res)) return { error: VoxAuth.BAD_TOKEN }
    if ('error' in res) return res // badPin()
    // Без id программа не сможет слать poll — это ошибка кода сайта, а не человека
    if (typeof res.id !== 'string' || !res.id || res.id.length > 128) {
      throw new Error('VoxAuth: onPair вернул привязку без id (до 128 символов)')
    }
    return { name: this.name, ...res }
  }

  // Вопросы и список. Всё, что вернул сайт, проходит через ту же проверку, что request():
  // истёкшие и неверные вопросы отбрасываются здесь, чтобы один кривой вопрос в базе не
  // ломал показ остальных. Из вопросов уходят только поля программы и extra: свои колонки
  // сайта (userId, status, proof) на телефон не попадут
  async _doPoll(inp, pairing) {
    let res = this._fn.poll ? await this._fn.poll(pairing, inp) : null
    if (!isObj(res)) res = {}
    const requests = []
    for (const r of Array.isArray(res.requests) ? res.requests : []) {
      if (!isObj(r) || VoxAuth.expired(r)) continue
      try {
        const rq = VoxAuth.request(r.id, r.title, {
          text: r.text, fields: r.fields, buttons: r.buttons, created: r.created, expires: r.expires, extra: r.extra,
        })
        requests.push(VoxAuth._flat(rq, REQUEST_KEYS))
      } catch {
        // вопрос с неверными полями программа всё равно не покажет
      }
    }
    // requests всегда, даже пустой: пропавший из списка вопрос программа убирает с экрана
    const out = { requests }
    if (res.name !== undefined && res.name !== null) out.name = String(res.name)
    if ('comment' in res) out.comment = str(res.comment)
    const links = VoxAuth._links(res.links)
    if (links) out.links = links
    if (VoxAuth._extraOk(res.extra)) out.extra = res.extra
    return VoxAuth._flat(out, POLL_KEYS)
  }

  // Ответ на вопрос. Что вопрос принадлежит пользователю этой привязки, не истёк и отвечен
  // впервые — проверяет сайт: вопросы хранит он
  async _doAnswer(inp, pairing, proof) {
    const { request, button } = inp
    if (typeof request !== 'string' || !request || typeof button !== 'string' || !button) return { error: BAD_REQUEST }
    if (!this._fn.answer) return { error: VoxAuth.NOT_FOUND }
    const res = await this._fn.answer(pairing, request, button, proof, inp)
    if (res === true) return { ok: true }
    return { error: typeof res === 'string' ? res : VoxAuth.NOT_FOUND }
  }

  // Отзыв строки списка; not_found — программа просто уберёт строку
  async _doRevoke(inp, pairing, proof) {
    const link = inp.link
    if (!this._fn.revoke || typeof link !== 'string' || !link) return { error: VoxAuth.NOT_FOUND }
    const res = await this._fn.revoke(pairing, link, proof, inp)
    if (typeof res === 'string') return { error: res }
    return res ? { ok: true } : { error: VoxAuth.NOT_FOUND }
  }

  // Продление строки списка. Срок решает сайт и отвечает новым: программа сразу покажет
  // его, не дожидаясь следующего poll
  async _doExtend(inp, pairing, proof) {
    const link = inp.link
    if (!this._fn.extend || typeof link !== 'string' || !link) return { error: VoxAuth.NOT_FOUND }
    const res = await this._fn.extend(pairing, link, proof, inp)
    if (typeof res === 'string') return { error: res }
    if (Number.isInteger(res) && res > 0) return { ok: true, expires: res }
    return { error: VoxAuth.NOT_FOUND }
  }

  // Запрос, которого модуль не знает: подпись, привязка и время уже проверены, остальное —
  // дело сайта. Так новые возможности программы работают без обновления модуля
  async _doCall(kind, inp, pairing, proof) {
    if (!this._fn.call) return { error: UNSUPPORTED }
    const res = await this._fn.call(kind, pairing, inp, proof)
    if (typeof res === 'string') return { error: res }
    if (isObj(res)) return { ...res }
    return res === true ? { ok: true } : { error: UNSUPPORTED }
  }

  // Программа удаляет проект у себя в любом случае, поэтому ответ всегда ok
  async _doUnpair(inp, pairing) {
    if (this._fn.unpair) await this._fn.unpair(pairing, inp)
    return { ok: true }
  }

  // Список к пределам программы. Программа отбрасывает строку, нарушающую пределы, поэтому
  // длинное обрезается, а строки без id или с повтором id пропускаются
  static _links(l) {
    if (!isObj(l) || !Array.isArray(l.items) || !l.items.length) return null
    const items = []
    const seen = new Set()
    for (const it of l.items) {
      if (!isObj(it)) continue
      const lid = str(it.id)
      const title = VoxAuth._cut(it.title, 200)
      if (!lid || lid.length > 128 || seen.has(lid) || !title) continue
      seen.add(lid)
      const row = { id: lid, title }
      const text = VoxAuth._cut(it.text, 500)
      if (text) row.text = text
      let exp = 0
      try {
        exp = it.expires ? toInt(it.expires) : 0
      } catch {
        exp = 0
      }
      if (exp > 0) row.expires = exp
      if (VoxAuth._extraOk(it.extra)) row.extra = it.extra
      items.push(VoxAuth._flat(row, LINK_KEYS))
      if (items.length === 100) break
    }
    if (!items.length) return null
    const out = { items }
    for (const k of ['title', 'action', 'extend']) {
      const v = VoxAuth._cut(l[k], 64)
      if (v) out[k] = v
    }
    if (VoxAuth._extraOk(l.extra)) out.extra = l.extra
    return VoxAuth._flat(out, LINKS_KEYS)
  }

  // ====== ВСПОМОГАТЕЛЬНЫЕ ======

  // extra — к остальным полям записи. Поля из known extra не перекрывает, даже если их
  // нет: иначе своё поле обошло бы проверки id, сроков и кнопок
  static _flat(r, known) {
    const { extra, ...out } = r
    if (isObj(extra)) {
      for (const [k, v] of Object.entries(extra)) {
        if (!known.includes(k) && !(k in out)) out[k] = v
      }
    }
    return out
  }

  // extra — непустой объект, до 4 КБ JSON
  static _extraOk(extra) {
    if (!isObj(extra) || !Object.keys(extra).length) return false
    try {
      return Buffer.byteLength(JSON.stringify(extra)) <= MAX_EXTRA
    } catch {
      return false
    }
  }

  // ECDSA P-256 + SHA-256: подпись — DER в base64, ключ — SPKI DER в base64
  static _verify(body, sigB64, keyB64) {
    if (!sigB64 || !B64.test(sigB64)) return false
    const pub = VoxAuth._load(keyB64)
    if (!pub) return false
    try {
      return crypto.verify('sha256', body, pub, Buffer.from(sigB64, 'base64'))
    } catch {
      return false
    }
  }

  // Ключ устройства — только EC P-256, как у программы: иначе доказательство ответа стоило бы
  // столько, сколько самый слабый ключ, который сайт согласился принять
  static _load(keyB64) {
    if (typeof keyB64 !== 'string' || !keyB64 || !B64.test(keyB64)) return null
    try {
      const pub = crypto.createPublicKey({ key: Buffer.from(keyB64, 'base64'), format: 'der', type: 'spki' })
      if (pub.asymmetricKeyType !== 'ec' || pub.asymmetricKeyDetails?.namedCurve !== 'prime256v1') return null
      return pub
    } catch {
      return null
    }
  }

  // Тело запроса: на байт больше предела — чтобы handle() увидел, что тело длиннее, а не обрезанный JSON
  static _read(req) {
    return new Promise((resolve, reject) => {
      const chunks = []
      let size = 0
      req.on('data', (c) => {
        if (size > MAX_BODY) return
        size += c.length
        chunks.push(c)
      })
      req.on('end', () => resolve(Buffer.concat(chunks).subarray(0, MAX_BODY + 1)))
      req.on('error', reject)
    })
  }

  // Обрезка по символам, а не по UTF-16: эмодзи не разрезается пополам
  static _cut(s, n) {
    return [...str(s).trim()].slice(0, n).join('')
  }

  // https или http — как решил сайт. По https программа узнаёт сайт по настоящему сертификату.
  // http — для сервера по IP без сертификата: запросы программы подписаны и ответ не подделать,
  // но ответы сайта не защищены — посредник может показать чужой вопрос или скрыть настоящий
  static _urlOk(url) {
    let u
    try {
      u = new URL(url)
    } catch {
      return false
    }
    if (!u.hostname || u.username || u.password || u.hash || url.includes('#')) return false
    return u.protocol === 'https:' || u.protocol === 'http:'
  }
}

// Коды ошибок, которые возвращают обработчики сайта. Программа по ним решает, что делать:
// bad_token — попросит новый QR, not_found/expired/decided/bad_button — уберёт вопрос с экрана
VoxAuth.BAD_TOKEN = 'bad_token' // токен неверный, использован или истёк
VoxAuth.NOT_FOUND = 'not_found' // вопроса или строки списка нет
VoxAuth.EXPIRED = 'expired' // срок вопроса вышел
VoxAuth.DECIDED = 'decided' // уже ответили (с другого устройства)
VoxAuth.BAD_BUTTON = 'bad_button' // такой кнопки у вопроса нет
VoxAuth.MAX_BODY = MAX_BODY

module.exports = VoxAuth
module.exports.VoxAuth = VoxAuth
module.exports.default = VoxAuth
