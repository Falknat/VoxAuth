"""
====== VoxAuth — подтверждение действий с телефона, простой режим ======
Один файл: Python 3.9+, зависимость одна — cryptography (pip install cryptography). Сервер
vauth-server не нужен: программа VoxAuth сама опрашивает сайт раз в 3 секунды. Протокол — docs
api.md, «Простой режим». То же, что class_VoxAuth.php, voxauth.go и voxauth.js; попробовать за 5 минут —
examples/example.py.

Модуль НЕ хранит данные: база, таблицы, ORM — свои у сайта. Модуль делает протокол: строку для
QR, проверку подписи и времени, разбор запросов программы, проверку полей и формат ответов.
Сайт отдаёт обработчики — что найти и что сохранить.

Модуль — только связь: новые возможности программы не требуют его обновлять. Свои поля сайт
кладёт в 'extra' (у вопроса, списка, строки, ответа on_poll) — программа получит их рядом с
остальными. Новый тип запроса программы приходит в on_call целиком.

--- ИНСТРУКЦИИ ---
1. ПРИ ДОБАВЛЕНИИ НОВЫХ МЕТОДОВ, ОБНОВИТЬ ИНСТРУКЦИЮ
2. МОДУЛЬ ПОЛНОСТЬЮ УНИВЕРСАЛЬНЫЙ: никакой базы и сущностей сайта внутри
3. Подпись проверяется по СЫРОМУ телу запроса до вызова обработчиков — не менять порядок в handle()
4. Не учить модуль новым полям и типам запросов: им место в 'extra' и on_call

--- ПОДКЛЮЧЕНИЕ ---

    from voxauth import VoxAuth
    vox = VoxAuth(url='https://site.ru/api/vauth', name='Мой сайт')

    @vox.pairing
    def find(pairing_id):                      # {'key': ..., ваши поля} или None
        return db.pairing_by_id(pairing_id)

    @vox.on_pair
    def pair(inp): ...                         # VoxAuth.paired(id) | VoxAuth.bad_pin(left) | VoxAuth.BAD_TOKEN

    @vox.on_poll
    def poll(pairing, inp):
        return {'requests': db.pending_for(pairing['user_id'])}

    @vox.on_answer
    def answer(pairing, request_id, button, proof, inp): ...   # True или код

    Адрес для программы — одно из:
      Flask:    @app.post('/api/vauth')
                def vauth(): return vox.response(request.get_data(), request.headers.get('X-VAuth-Signature', ''))
                (response вернёт (тело, статус, заголовки) — Flask примет кортеж как есть)
      Django:   status, body = vox.respond(request.body, request.headers.get('X-VAuth-Signature', ''))
                return HttpResponse(body, status=status, content_type='application/json')
      WSGI:     vox — само WSGI-приложение: app.wsgi_app = DispatcherMiddleware(app.wsgi_app, {'/api/vauth': vox})
      Свой:     vox.handle(body, sig) — словарь ответа; body — сырые байты, sig — заголовок X-VAuth-Signature

--- ПАРАМЕТРЫ КОНСТРУКТОРА ---
  url   — адрес обработчика; уходит в QR. https с настоящим сертификатом; http — если сертификата
          нет (сервер по IP): ответы сайта тогда не защищены от посредника
  name  — название проекта в программе, до 100 символов
  pin   — сайт сам отдаёт https с самоподписанным сертификатом: VoxAuth.pin_of(cert_der) уходит в
          QR, программа узнаёт сайт по ключу сертификата, а не по УЦ. None — обычная проверка
  skew  — допустимое расхождение часов устройства, секунды (300)
  log   — куда писать ошибки обработчиков сайта (logging.getLogger('voxauth').exception)

--- ЧТО ХРАНИТ САЙТ (как угодно) ---
  токены привязки — token, user_id, хэш PIN, попытки, срок (10 минут), использован ли
  привязки        — id, user_id, key (открытый ключ из pair), device, platform
  вопросы         — словарь из VoxAuth.request() + user_id, статус, ответ, proof

────────────────────────────────────────────────────
Обработчики (API для программы)
────────────────────────────────────────────────────

Регистрируются декоратором (@vox.on_poll) или вызовом (vox.on_poll(fn)). Последним аргументом
каждый получает inp — весь запрос программы: поля, которых модуль не знает, тоже там.

  pairing(fn(id) -> dict | None)              — ОБЯЗАТЕЛЬНО. Привязка по id: словарь с 'key' (как пришёл
                                                в pair) и любыми своими полями; нет — None.
                                                Этот словарь приходит в остальные обработчики как pairing

  on_pair(fn(inp) -> dict | str)              — привязать устройство. inp: token, pin, key, device, platform
                                                Сайт: найти токен, сверить PIN (VoxAuth.pin_ok), сохранить
                                                привязку с inp['key'], пометить токен использованным.
                                                Вернуть VoxAuth.paired(id) | VoxAuth.bad_pin(left) | VoxAuth.BAD_TOKEN

  on_poll(fn(pairing, inp) -> dict)           — что показать: {'requests': [...], 'links': {...}}
                                                requests — висящие вопросы (из VoxAuth.request()),
                                                links — список (необязательно, см. ниже)
                                                Можно добавить 'name' и 'comment' — программа обновит их,
                                                'extra' — свои поля ответа

  on_answer(fn(pairing, request_id, button, proof, inp) -> True | str)
                                              — ответ. Сайт: найти вопрос пользователя этой привязки,
                                                проверить срок, статус, кнопку (VoxAuth.button_ok),
                                                сохранить ответ и proof — первым ответом.
                                                Вернуть True | NOT_FOUND | EXPIRED | DECIDED | BAD_BUTTON

  on_revoke(fn(pairing, link_id, proof, inp) -> bool | str)
                                              — человек отозвал строку списка. False или NOT_FOUND — строки нет

  on_extend(fn(pairing, link_id, proof, inp) -> int | str | False)
                                              — человек продлил строку списка. На сколько — решает сайт:
                                                сдвинуть срок у себя и вернуть новый (секунды Unix).
                                                False или NOT_FOUND — строки нет; другой код — отказ

  on_call(fn(type, pairing, inp, proof) -> dict | str | True)
                                              — любой другой запрос программы (её новые возможности).
                                                Словарь уходит программе как есть, строка — код ошибки.
                                                Нет обработчика — программа получит unsupported

  on_unpair(fn(pairing, inp))                 — человек удалил проект в программе: удалить привязку

  handle(body, sig) -> dict                   — ответ на запрос программы (словарь для JSON)
  respond(body, sig) -> (status, bytes)       — то же JSON-байтами; ошибка обработчика — в log, 500
  response(body, sig) -> (bytes, status, headers) — то же для Flask
  vox(environ, start_response)                — WSGI-приложение

────────────────────────────────────────────────────
Функции для сайта
────────────────────────────────────────────────────

--- Привязка ---
  VoxAuth.token()                             — новый токен привязки (128 бит)
  VoxAuth.pin()                               — PIN из 6 цифр; хранить VoxAuth.pin_hash(pin)
  VoxAuth.pin_hash(pin) / pin_ok(pin, hash)   — хэш PIN и проверка (hash None — PIN не нужен).
                                                Формат — как у voxauth.go: pbkdf2-sha256$итерации$соль$хэш
  VoxAuth.id(prefix)                          — случайный id: 'pr_' для привязки, 'rq_' для вопроса
  VoxAuth.pin_of(cert_der)                    — отпечаток ключа самоподписанного сертификата для pin=
  vox.start(token, comment, pin, bio)         — строка для QR и ручного ввода
                                                pin=True — программа спросит PIN (показать рядом с QR)
                                                bio=True — ответы с устройства только по отпечатку

--- Вопросы ---
  VoxAuth.request(id, title, **opts)          — вопрос в формате программы (проверен), хранить как есть
                                                opts: text, fields [['IP', '1.2.3.4'], ...] (до 20),
                                                buttons [{'id': 'allow', 'label': 'Пустить', 'style': 'primary'}, ...] (1–3),
                                                ttl (секунды, 180), created (секунды, сейчас), expires,
                                                extra — свои поля (до 4 КБ JSON)
                                                без buttons — «Разрешить» (allow) и «Запретить» (deny)
  VoxAuth.button_ok(request, button)          — есть ли такая кнопка у вопроса
  VoxAuth.expired(request)                    — истёк ли вопрос

--- Список в программе ---
  В on_poll: 'links': {'title': 'Разрешённые IP', 'action': 'Отозвать', 'extend': 'Продлить',
                       'items': [{'id': 'ip1', 'title': '1.2.3.4', 'text': 'Москва',
                                  'expires': int(time.time()) + 3600}, ...]}
  expires — когда строка кончится (секунды Unix): программа покажет таймер и сама уберёт строку
  по сроку. extend — надпись кнопки продления у строк со сроком; нет — продлевать нельзя.
  Пусто или нет — значка в программе нет. Лишнее обрезается: 100 строк, title 200, text 500,
  id до 128 (длиннее — строка пропускается). У списка и строк может быть 'extra'

--- Доказательство ---
  proof — {'body', 'sig', 'key', 'pairing'}: тело и подпись запроса, ключ и id привязки.
  Хранить вместе с ответом (это JSON) — «кто и что нажал»
  VoxAuth.verify_proof(proof)                 — проверить доказательство заново (bool)

--- Ответы обработчиков ---
  VoxAuth.paired(id, name, comment)           — успешная привязка (name, comment — необязательно)
  VoxAuth.bad_pin(left)                       — неверный PIN, осталось попыток. 0 — сжечь токен и BAD_TOKEN
  Коды: BAD_TOKEN, NOT_FOUND, EXPIRED, DECIDED, BAD_BUTTON
  В каждый ответ модуль сам кладёт now — часы сайта: по ним программа считает таймеры

--- ПРИМЕР: вход с подтверждением ---
  rq = VoxAuth.request(VoxAuth.id('rq_'), 'Вход в кабинет', fields=[['IP', ip]])
  db.save_question(user_id, rq)                 # on_poll отдаст его телефону
  # страница ждёт, раз в 1–2 с спрашивает у сайта статус; on_answer сохранил кнопку — пускать при 'allow'

--- ПРИМЕР: разрешённый IP на час ---
  @vox.on_extend
  def extend(p, ip, proof, inp):
      return db.extend_ip(p['user_id'], ip, 3600) or VoxAuth.NOT_FOUND   # новый срок
"""

import base64
import hashlib
import hmac
import json
import logging
import secrets
import time
from typing import Any, Callable, Optional
from urllib.parse import urlsplit

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat, load_der_public_key
from cryptography.x509 import load_der_x509_certificate

__all__ = ["VoxAuth"]


class VoxAuth:
    # Коды ошибок, которые возвращают обработчики сайта. Программа по ним решает, что делать:
    # bad_token — попросит новый QR, not_found/expired/decided/bad_button — уберёт вопрос с экрана
    BAD_TOKEN = "bad_token"    # токен неверный, использован или истёк
    NOT_FOUND = "not_found"    # вопроса или строки списка нет
    EXPIRED = "expired"        # срок вопроса вышел
    DECIDED = "decided"        # уже ответили (с другого устройства)
    BAD_BUTTON = "bad_button"  # такой кнопки у вопроса нет

    # Эти коды выставляет только сам модуль — сайту их возвращать незачем
    _BAD_REQUEST = "bad_request"      # неверные поля или старый ts
    _BAD_SIGNATURE = "bad_signature"  # подпись не сошлась
    _UNPAIRED = "unpaired"            # привязки нет — программа удалит проект у себя
    _UNSUPPORTED = "unsupported"      # сайт такого запроса не знает — программа спрячет возможность

    # Запросы программы — короткий JSON; больше 64 КБ — не программа, не читаем
    MAX_BODY = 65536
    # Свои поля одной записи ('extra') — до 4 КБ JSON
    _MAX_EXTRA = 4096
    # Кнопки, которые программа рисует, если у вопроса своих нет
    _DEFAULT_BUTTONS = ("allow", "deny")
    _STYLES = ("primary", "danger", "normal")
    _PLATFORMS = ("android", "ios", "windows", "macos", "linux")
    _PIN_ITER = 100_000

    # Поля, которые знает модуль: 'extra' их не перекрывает, чтобы не обойти проверки
    _REQUEST_KEYS = ("id", "title", "text", "fields", "buttons", "created", "expires", "biometric")
    _LINK_KEYS = ("id", "title", "text", "expires")
    _LINKS_KEYS = ("title", "action", "extend", "items")
    _POLL_KEYS = ("requests", "links", "name", "comment", "now")

    # Ошибки настройки — исключением сразу: с неверным url программа не сможет привязаться,
    # и лучше узнать это при разработке, а не по жалобам пользователей
    def __init__(self, url: str, name: str, pin: Optional[str] = None, skew: int = 300,
                 log: Optional[Callable[[BaseException], None]] = None):
        self.url = str(url)
        self.name = str(name).strip()
        # не self.pin: так называется функция PIN
        self.cert_pin = pin or None
        self.skew = int(skew)
        self.log = log or (lambda e: logging.getLogger("voxauth").error("VoxAuth: %r", e, exc_info=e))
        if not self._url_ok(self.url):
            raise ValueError("VoxAuth: url — https:// или http://")
        if self.cert_pin is not None:
            try:
                raw = base64.urlsafe_b64decode(self.cert_pin + "=" * (-len(self.cert_pin) % 4))
            except ValueError:
                raw = b""
            if len(raw) != 32 or not self.url.lower().startswith("https://"):
                raise ValueError("VoxAuth: pin — из pin_of() и только с https://")
        if not self.name or len(self.name) > 100:
            raise ValueError("VoxAuth: name — от 1 до 100 символов")
        self._pairing_fn = self._pair_fn = self._poll_fn = self._answer_fn = None
        self._revoke_fn = self._extend_fn = self._call_fn = self._unpair_fn = None

    # ====== ОБРАБОТЧИКИ ======
    # Возвращают саму функцию — годятся декоратором

    # Найти привязку по id. Нужен всегда: без открытого ключа привязки нельзя проверить подпись
    def pairing(self, fn):
        self._pairing_fn = fn
        return fn

    # Новое устройство сканировало QR
    def on_pair(self, fn):
        self._pair_fn = fn
        return fn

    # Программа спрашивает вопросы (раз в 3 с, пока открыта)
    def on_poll(self, fn):
        self._poll_fn = fn
        return fn

    # Человек нажал кнопку
    def on_answer(self, fn):
        self._answer_fn = fn
        return fn

    # Человек отозвал строку списка (сессию, IP)
    def on_revoke(self, fn):
        self._revoke_fn = fn
        return fn

    # Человек продлил строку списка
    def on_extend(self, fn):
        self._extend_fn = fn
        return fn

    # Запрос программы, которого модуль не знает
    def on_call(self, fn):
        self._call_fn = fn
        return fn

    # Человек удалил проект в программе
    def on_unpair(self, fn):
        self._unpair_fn = fn
        return fn

    # ====== ПРИВЯЗКА ======

    # Строка для QR: vauth1: + base64url(JSON). m=poll говорит программе «опрашивай сайт сам»,
    # u — куда слать запросы, t — одноразовый токен, по которому сайт узнает пользователя в on_pair.
    # PIN в строку не кладётся: его показывают отдельно, чтобы сфотографированного QR не хватило
    def start(self, token: str, comment: str = "", pin: bool = False, bio: bool = False) -> str:
        data: dict = {"v": 1, "m": "poll", "n": self.name, "u": [self.url], "t": token}
        comment = self._cut(comment, 200)
        if comment:
            data["c"] = comment
        if pin:
            data["p"] = True
        if bio:
            data["b"] = True
        if self.cert_pin:
            data["s"] = self.cert_pin
        return "vauth1:" + self.b64url(self._json(data))

    # Токен привязки: 128 бит из secrets — угадать нельзя, base64url — безопасен в QR и JSON
    @staticmethod
    def token() -> str:
        return VoxAuth.b64url(secrets.token_bytes(16))

    # PIN из 6 цифр. С 5 попытками шанс угадать — 1 из 200 000
    @staticmethod
    def pin() -> str:
        return f"{secrets.randbelow(1_000_000):06d}"

    # PIN хранить хэшем, как пароль: утечка базы не даёт привязать чужой токен
    @staticmethod
    def pin_hash(pin: str) -> str:
        salt = secrets.token_bytes(16)
        it = VoxAuth._PIN_ITER
        dk = hashlib.pbkdf2_hmac("sha256", pin.encode(), salt, it, 32)
        enc = lambda b: base64.b64encode(b).decode().rstrip("=")
        return f"pbkdf2-sha256${it}${enc(salt)}${enc(dk)}"

    # hash None или пусто — токен выдан без PIN, проверять нечего.
    # Пустой PIN при заданном хэше — сразу нет
    @staticmethod
    def pin_ok(pin: str, hash: Optional[str]) -> bool:
        if not hash:
            return True
        parts = hash.split("$")
        if not pin or len(parts) != 4 or parts[0] != "pbkdf2-sha256":
            return False
        try:
            it = int(parts[1])
            dec = lambda s: base64.b64decode(s + "=" * (-len(s) % 4))
            salt, want = dec(parts[2]), dec(parts[3])
        except ValueError:
            return False
        if not 1 <= it <= 10_000_000:
            return False
        got = hashlib.pbkdf2_hmac("sha256", pin.encode(), salt, it, len(want))
        return hmac.compare_digest(got, want)

    # Случайный id привязки или вопроса. Случайный, а не автоинкремент: по id нельзя перебрать
    # чужие привязки (хотя без ключа устройства подпись всё равно не сойдётся)
    @staticmethod
    def id(prefix: str = "") -> str:
        return prefix + secrets.token_hex(16)

    # Отпечаток для pin=: base64url(SHA-256) открытого ключа сертификата (DER). От ключа, а не от
    # сертификата: перевыпуск на том же ключе привязки не ломает, новый ключ — ломает
    @staticmethod
    def pin_of(cert_der: bytes) -> str:
        spki = load_der_x509_certificate(cert_der).public_key().public_bytes(
            Encoding.DER, PublicFormat.SubjectPublicKeyInfo)
        return VoxAuth.b64url(hashlib.sha256(spki).digest())

    # Ответ on_pair при успехе. name и comment — если хотите сразу заменить то, что было в QR
    @staticmethod
    def paired(id: str, name: Optional[str] = None, comment: Optional[str] = None) -> dict:
        out = {"id": id}
        if name is not None:
            out["name"] = name
        if comment is not None:
            out["comment"] = comment
        return out

    # Неверный PIN; left программа покажет человеку («осталось 3 попытки»)
    @staticmethod
    def bad_pin(left: int) -> dict:
        return {"error": "bad_pin", "left": max(0, int(left))}

    # ====== ВОПРОСЫ ======

    # Вопрос в том виде, в каком его ждёт программа. Проверка здесь, при создании: ошибку
    # в полях сайт увидит сразу исключением, а не тем, что телефон молча не показал вопрос.
    # expires обязателен: по нему программа сама убирает вопрос, даже если сайт недоступен
    @staticmethod
    def request(id: str, title: str, text: str = "", fields: Optional[list] = None,
                buttons: Optional[list] = None, ttl: int = 180, created: Optional[int] = None,
                expires: Optional[int] = None, extra: Optional[dict] = None, **_: Any) -> dict:
        id, title = str(id), str(title).strip()
        if not id or len(id) > 128:
            raise ValueError("VoxAuth: id вопроса — от 1 до 128 символов")
        if not title or len(title) > 200:
            raise ValueError("VoxAuth: title — от 1 до 200 символов")
        created = int(created if created is not None else time.time())
        r: dict = {"id": id, "title": title, "created": created,
                   "expires": int(expires if expires is not None else created + max(10, int(ttl or 180)))}

        if text:
            r["text"] = str(text)

        fields = list(fields or [])
        if len(fields) > 20:
            raise ValueError("VoxAuth: fields — до 20")
        if fields:
            r["fields"] = [[str(f[0]) if len(f) > 0 else "", str(f[1]) if len(f) > 1 else ""] for f in fields]

        if buttons is not None:
            if not 1 <= len(buttons) <= 3:
                raise ValueError("VoxAuth: buttons — от 1 до 3")
            ids: list = []
            r["buttons"] = []
            # id кнопки уникален: по нему сайт узнаёт, что нажали
            for b in buttons:
                bid, label = str(b.get("id", "")), str(b.get("label", "")).strip()
                if not bid or len(bid) > 64 or bid in ids or not label:
                    raise ValueError("VoxAuth: у кнопки нужны уникальный id (до 64) и label")
                ids.append(bid)
                style = str(b.get("style", "normal"))
                r["buttons"].append({"id": bid, "label": label,
                                     "style": style if style in VoxAuth._STYLES else "normal"})

        if extra:
            if not VoxAuth._extra_ok(extra):
                raise ValueError("VoxAuth: extra — словарь с ключами-строками, до 4 КБ JSON")
            r["extra"] = extra
        return r

    # Есть ли кнопка у вопроса. Проверять в on_answer обязательно: подпись доказывает, кто
    # ответил, но не то, что такая кнопка вообще была
    @staticmethod
    def button_ok(request: dict, button: str) -> bool:
        ids = [b.get("id") for b in request.get("buttons") or []] or list(VoxAuth._DEFAULT_BUTTONS)
        return button in ids

    # Истёк ли вопрос: поздний ответ не должен пропустить, когда страница уже показала отказ
    @staticmethod
    def expired(request: dict) -> bool:
        return int(request.get("expires") or 0) <= time.time()

    # ====== ДОКАЗАТЕЛЬСТВО ======

    # Проверить сохранённый proof в любой момент (спор «я не нажимал»): закрытый ключ есть
    # только на устройстве, значит подпись мог сделать только его владелец
    @staticmethod
    def verify_proof(proof: Optional[dict]) -> bool:
        if not proof or not all(k in proof for k in ("body", "sig", "key")):
            return False
        return VoxAuth._verify(str(proof["body"]).encode(), str(proof["sig"]), str(proof["key"]))

    # ====== API ДЛЯ ПРОГРАММЫ ======

    # WSGI: прочитать запрос, обработать, ответить JSON
    def __call__(self, environ, start_response):
        if environ.get("REQUEST_METHOD") != "POST":
            status, body = 200, self._json({"error": self._BAD_REQUEST, "now": int(time.time())})
        else:
            try:
                size = int(environ.get("CONTENT_LENGTH") or 0)
            except ValueError:
                size = 0
            # На байт больше предела — чтобы handle() увидел, что тело длиннее, а не обрезанный JSON
            raw = environ["wsgi.input"].read(min(size, self.MAX_BODY + 1)) if size > 0 else b""
            status, body = self.respond(raw, environ.get("HTTP_X_VAUTH_SIGNATURE", ""))
        start_response(f"{status} {'OK' if status == 200 else 'Internal Server Error'}", [
            ("Content-Type", "application/json; charset=utf-8"),
            ("Cache-Control", "no-store"),  # ответ — вопросы конкретного человека, кэшировать нельзя
            ("Content-Length", str(len(body))),
        ])
        return [body]

    # handle() JSON-байтами. Ошибка в обработчике сайта (база упала) — в log, наружу только код:
    # текст исключения с путями и SQL не должен уйти на чужое устройство
    def respond(self, body: bytes, sig: str) -> "tuple[int, bytes]":
        try:
            return 200, self._json(self.handle(body, sig))
        except Exception as e:  # noqa: BLE001
            self.log(e)
            return 500, self._json({"error": self._BAD_REQUEST, "now": int(time.time())})

    # Для Flask: return vox.response(request.get_data(), request.headers.get('X-VAuth-Signature', ''))
    def response(self, body: bytes, sig: str) -> "tuple[bytes, int, dict]":
        status, out = self.respond(body, sig)
        return out, status, {"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store"}

    # Ядро: ответ без чтения и вывода — для своего роутера. now — часы сайта в каждом ответе:
    # часы телефона могут уходить на минуты, а таймеры строк программа считает от этих
    def handle(self, body: bytes, sig: str) -> dict:
        out = self._route(bytes(body), str(sig or ""))
        out["now"] = int(time.time())
        return out

    # Порядок шагов важен: обработчики сайта вызываются только для запроса с верной подписью,
    # поэтому в них можно доверять полям запроса
    def _route(self, body: bytes, sig: str) -> dict:
        if not self._pairing_fn:
            raise RuntimeError("VoxAuth: не задан обработчик pairing()")
        # 1. Тело как есть — подпись считается от этих байтов. Разобранный и собранный заново
        #    JSON мог бы отличаться пробелами или порядком полей, и подпись бы не сошлась
        if len(body) > self.MAX_BODY:
            return {"error": self._BAD_REQUEST}
        try:
            text = body.decode("utf-8")
            inp = json.loads(text)
        except ValueError:
            return {"error": self._BAD_REQUEST}
        ts = inp.get("ts") if isinstance(inp, dict) else None
        if not isinstance(inp, dict) or not isinstance(inp.get("type"), str) \
                or not isinstance(ts, int) or isinstance(ts, bool):
            return {"error": self._BAD_REQUEST}
        kind = inp["type"]

        # 2. Открытый ключ: у pair — из тела (привязки ещё нет; подпись им доказывает, что
        #    устройство владеет парным закрытым ключом), у остальных — сохранённый ключ привязки
        pairing = None
        if kind == "pair":
            key = inp.get("key")
            if not isinstance(key, str) or len(key) > 512 or not self._p256(key):
                return {"error": self._BAD_REQUEST}
        else:
            pid = inp.get("id")
            pairing = self._pairing_fn(pid) if isinstance(pid, str) and pid else None
            if not isinstance(pairing, dict) or not isinstance(pairing.get("key"), str):
                return {"error": self._UNPAIRED}
            key = pairing["key"]

        # 3. Подпись ECDSA P-256 SHA-256, DER в base64
        if not self._verify(body, sig, key):
            return {"error": self._BAD_SIGNATURE}

        # 4. Время устройства: перехваченный старый запрос нельзя повторить позже
        if abs(time.time() - ts) > self.skew:
            return {"error": self._BAD_REQUEST}

        # 5. Действие. proof — тело, подпись и ключ: из них потом можно доказать, кто и что нажал.
        #    Неизвестный тип — не ошибка: это новая возможность программы, её решает on_call
        proof = {"body": text, "sig": sig, "key": key, "pairing": inp.get("id")}
        if kind == "pair":
            return self._do_pair(inp, key)
        if kind == "poll":
            return self._do_poll(inp, pairing)
        if kind == "answer":
            return self._do_answer(inp, pairing, proof)
        if kind == "revoke":
            return self._do_revoke(inp, pairing, proof)
        if kind == "extend":
            return self._do_extend(inp, pairing, proof)
        if kind == "unpair":
            return self._do_unpair(inp, pairing)
        return self._do_call(kind, inp, pairing, proof)

    # Привязка: модуль чистит поля устройства, сайт проверяет токен и PIN и сохраняет привязку.
    # Нет on_pair — привязка на этом сайте выключена, любой токен неверный
    def _do_pair(self, inp: dict, key: str) -> dict:
        if not self._pair_fn:
            return {"error": self.BAD_TOKEN}
        token = inp.get("token")
        if not isinstance(token, str) or not token:
            return {"error": self.BAD_TOKEN}
        platform = str(inp.get("platform") or "")
        res = self._pair_fn({**inp, "token": token, "pin": str(inp.get("pin") or ""), "key": key,
                             "device": self._cut(str(inp.get("device") or ""), 100),
                             "platform": platform if platform in self._PLATFORMS else ""})
        if isinstance(res, str):
            return {"error": res}                  # код ошибки
        if not isinstance(res, dict):
            return {"error": self.BAD_TOKEN}
        if "error" in res:
            return res                             # bad_pin()
        # Без id программа не сможет слать poll — это ошибка кода сайта, а не человека
        pid = res.get("id")
        if not isinstance(pid, str) or not pid or len(pid) > 128:
            raise ValueError("VoxAuth: on_pair вернул привязку без id (до 128 символов)")
        return {"name": self.name, **res}

    # Вопросы и список. Всё, что вернул сайт, проходит через ту же проверку, что request():
    # истёкшие и неверные вопросы отбрасываются здесь, чтобы один кривой вопрос в базе не
    # ломал показ остальных. Из вопросов уходят только поля программы и 'extra': свои колонки
    # сайта (user_id, status, proof) на телефон не попадут
    def _do_poll(self, inp: dict, pairing: dict) -> dict:
        res = (self._poll_fn(pairing, inp) if self._poll_fn else None) or {}
        requests = []
        for r in res.get("requests") or []:
            if not isinstance(r, dict) or self.expired(r):
                continue
            try:
                rq = self.request(r.get("id", ""), r.get("title", ""), text=r.get("text", ""),
                                  fields=r.get("fields"), buttons=r.get("buttons"),
                                  created=r.get("created"), expires=r.get("expires"), extra=r.get("extra"))
                requests.append(self._flat(rq, self._REQUEST_KEYS))
            except (ValueError, TypeError, AttributeError):
                pass  # вопрос с неверными полями программа всё равно не покажет
        # requests всегда, даже пустой: пропавший из списка вопрос программа убирает с экрана
        out: dict = {"requests": requests}
        if res.get("name") is not None:
            out["name"] = str(res["name"])
        if "comment" in res:
            out["comment"] = str(res["comment"] or "")
        links = self._links(res.get("links"))
        if links:
            out["links"] = links
        if self._extra_ok(res.get("extra")):
            out["extra"] = res["extra"]
        return self._flat(out, self._POLL_KEYS)

    # Ответ на вопрос. Что вопрос принадлежит пользователю этой привязки, не истёк и отвечен
    # впервые — проверяет сайт: вопросы хранит он
    def _do_answer(self, inp: dict, pairing: dict, proof: dict) -> dict:
        request, button = inp.get("request"), inp.get("button")
        if not isinstance(request, str) or not request or not isinstance(button, str) or not button:
            return {"error": self._BAD_REQUEST}
        if not self._answer_fn:
            return {"error": self.NOT_FOUND}
        res = self._answer_fn(pairing, request, button, proof, inp)
        if res is True:
            return {"ok": True}
        return {"error": res if isinstance(res, str) else self.NOT_FOUND}

    # Отзыв строки списка; not_found — программа просто уберёт строку
    def _do_revoke(self, inp: dict, pairing: dict, proof: dict) -> dict:
        link = inp.get("link")
        if not self._revoke_fn or not isinstance(link, str) or not link:
            return {"error": self.NOT_FOUND}
        res = self._revoke_fn(pairing, link, proof, inp)
        if isinstance(res, str):
            return {"error": res}
        return {"ok": True} if res else {"error": self.NOT_FOUND}

    # Продление строки списка. Срок решает сайт и отвечает новым: программа сразу покажет
    # его, не дожидаясь следующего poll
    def _do_extend(self, inp: dict, pairing: dict, proof: dict) -> dict:
        link = inp.get("link")
        if not self._extend_fn or not isinstance(link, str) or not link:
            return {"error": self.NOT_FOUND}
        res = self._extend_fn(pairing, link, proof, inp)
        if isinstance(res, str):
            return {"error": res}
        if isinstance(res, int) and not isinstance(res, bool) and res > 0:
            return {"ok": True, "expires": res}
        return {"error": self.NOT_FOUND}

    # Запрос, которого модуль не знает: подпись, привязка и время уже проверены, остальное —
    # дело сайта. Так новые возможности программы работают без обновления модуля
    def _do_call(self, kind: str, inp: dict, pairing: dict, proof: dict) -> dict:
        if not self._call_fn:
            return {"error": self._UNSUPPORTED}
        res = self._call_fn(kind, pairing, inp, proof)
        if isinstance(res, str):
            return {"error": res}
        if isinstance(res, dict):
            return dict(res)
        return {"ok": True} if res is True else {"error": self._UNSUPPORTED}

    # Программа удаляет проект у себя в любом случае, поэтому ответ всегда ok
    def _do_unpair(self, inp: dict, pairing: dict) -> dict:
        if self._unpair_fn:
            self._unpair_fn(pairing, inp)
        return {"ok": True}

    # Список к пределам программы. Программа отбрасывает строку, нарушающую пределы, поэтому
    # длинное обрезается, а строки без id или с повтором id пропускаются
    @classmethod
    def _links(cls, l: Any) -> Optional[dict]:
        if not isinstance(l, dict) or not isinstance(l.get("items"), list) or not l["items"]:
            return None
        items, seen = [], set()
        for it in l["items"]:
            if not isinstance(it, dict):
                continue
            lid = str(it.get("id") or "")
            title = cls._cut(str(it.get("title") or ""), 200)
            if not lid or len(lid) > 128 or lid in seen or not title:
                continue
            seen.add(lid)
            row: dict = {"id": lid, "title": title}
            text = cls._cut(str(it.get("text") or ""), 500)
            if text:
                row["text"] = text
            try:
                exp = int(it.get("expires") or 0)
            except (TypeError, ValueError):
                exp = 0
            if exp > 0:
                row["expires"] = exp
            if cls._extra_ok(it.get("extra")):
                row["extra"] = it["extra"]
            items.append(cls._flat(row, cls._LINK_KEYS))
            if len(items) == 100:
                break
        if not items:
            return None
        out: dict = {"items": items}
        for k in ("title", "action", "extend"):
            v = cls._cut(str(l.get(k) or ""), 64)
            if v:
                out[k] = v
        if cls._extra_ok(l.get("extra")):
            out["extra"] = l["extra"]
        return cls._flat(out, cls._LINKS_KEYS)

    # ====== ВСПОМОГАТЕЛЬНЫЕ ======

    # 'extra' — к остальным полям записи. Поля из known 'extra' не перекрывает, даже если их
    # нет: иначе своё поле обошло бы проверки id, сроков и кнопок
    @staticmethod
    def _flat(r: dict, known: tuple) -> dict:
        r = dict(r)
        extra = r.pop("extra", None)
        if isinstance(extra, dict):
            for k, v in extra.items():
                if isinstance(k, str) and k not in known and k not in r:
                    r[k] = v
        return r

    # extra — словарь с ключами-строками, до 4 КБ JSON
    @staticmethod
    def _extra_ok(extra: Any) -> bool:
        if not isinstance(extra, dict) or not extra or not all(isinstance(k, str) for k in extra):
            return False
        try:
            return len(VoxAuth._json(extra)) <= VoxAuth._MAX_EXTRA
        except (TypeError, ValueError):
            return False

    # ECDSA P-256 + SHA-256: подпись — DER в base64, ключ — SPKI DER в base64
    @staticmethod
    def _verify(body: bytes, sig_b64: str, key_b64: str) -> bool:
        try:
            sig = base64.b64decode(sig_b64, validate=True)
            pub = VoxAuth._load(key_b64)
            if not sig or pub is None:
                return False
            pub.verify(sig, body, ec.ECDSA(hashes.SHA256()))
            return True
        except (InvalidSignature, ValueError, TypeError):
            return False

    # Ключ устройства — только EC P-256, как у программы: иначе доказательство ответа стоило бы
    # столько, сколько самый слабый ключ, который сайт согласился принять
    @staticmethod
    def _p256(key_b64: str) -> bool:
        return VoxAuth._load(key_b64) is not None

    @staticmethod
    def _load(key_b64: str):
        try:
            pub = load_der_public_key(base64.b64decode(key_b64, validate=True))
        except (ValueError, TypeError):
            return None
        if not isinstance(pub, ec.EllipticCurvePublicKey) or pub.curve.name != "secp256r1":
            return None
        return pub

    # base64 без +, / и = — их не надо экранировать в QR и ручном вводе
    @staticmethod
    def b64url(raw: bytes) -> str:
        return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()

    # Кириллица как есть (QR короче)
    @staticmethod
    def _json(v: Any) -> bytes:
        return json.dumps(v, ensure_ascii=False, separators=(",", ":")).encode("utf-8", "replace")

    # Обрезка по символам: str в Python и так символы, а не байты
    @staticmethod
    def _cut(s: str, n: int) -> str:
        s = s.strip()
        return s[:n]

    # https или http — как решил сайт. По https программа узнаёт сайт по настоящему сертификату.
    # http — для сервера по IP без сертификата: запросы программы подписаны и ответ не подделать,
    # но ответы сайта не защищены — посредник может показать чужой вопрос или скрыть настоящий
    @staticmethod
    def _url_ok(url: str) -> bool:
        try:
            u = urlsplit(url)
        except ValueError:
            return False
        if not u.hostname or u.username or u.fragment:
            return False
        return u.scheme.lower() in ("https", "http")
