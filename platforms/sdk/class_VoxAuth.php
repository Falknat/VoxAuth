<?php

/**
 * ====== VoxAuth — подтверждение действий с телефона, простой режим ======
 * Один файл, без зависимостей: PHP 8.1+, openssl. Сервер vauth-server не нужен: программа
 * VoxAuth сама опрашивает сайт раз в 3 секунды. Протокол — docs api.md, «Простой режим».
 * То же, что voxauth.go, voxauth.py и voxauth.js. Попробовать за 5 минут — examples/example.php.
 *
 * Класс НЕ хранит данные: база, таблицы, ORM — свои у сайта. Класс делает протокол:
 * строку для QR, проверку подписи и времени, разбор запросов программы, проверку полей и формат
 * ответов. Сайт отдаёт обработчики — что найти и что сохранить.
 *
 * Класс — только связь: новые возможности программы не требуют его обновлять. Свои поля сайт
 * кладёт в 'extra' (у вопроса, списка, строки, ответа onPoll) — программа получит их рядом с
 * остальными. Новый тип запроса программы приходит в onCall целиком.
 *
 * --- ИНСТРУКЦИИ ---
 * 1. ПРИ ДОБАВЛЕНИИ НОВЫХ МЕТОДОВ, ОБНОВИТЬ ИНСТРУКЦИЮ
 * 2. КЛАСС ПОЛНОСТЬЮ УНИВЕРСАЛЬНЫЙ: никакой базы и сущностей сайта внутри
 * 3. Подпись проверяется по СЫРОМУ телу запроса до вызова обработчиков — не менять порядок в handle()
 * 4. Не учить класс новым полям и типам запросов: им место в 'extra' и onCall
 *
 * --- ПОДКЛЮЧЕНИЕ ---
 *
 *   require 'class_VoxAuth.php';
 *   $vox = new VoxAuth(['url' => 'https://site.ru/api/vauth', 'name' => 'Мой сайт']);
 *
 *   // api/vauth.php — адрес для программы
 *   $vox->pairing(fn($id) => $db->pairingById($id))      // ['key' => ..., ваши поля] или null
 *       ->onPair(fn($in) => ...)
 *       ->onPoll(fn($pairing) => ['requests' => $db->pendingFor($pairing['user_id'])])
 *       ->onAnswer(fn($pairing, $requestId, $button, $proof) => ...)
 *       ->serve();
 *
 * --- ОПЦИИ КОНСТРУКТОРА ---
 *   url    — адрес, где вызывается serve(); уходит в QR. https с настоящим сертификатом; http —
 *            если сертификата нет (сервер по IP): ответы сайта тогда не защищены от посредника
 *   name   — название проекта в программе, до 100 символов
 *   skew   — допустимое расхождение часов устройства, секунды (300)
 *
 * --- ЧТО ХРАНИТ САЙТ (как угодно) ---
 *   токены привязки — token, user_id, хэш PIN, попытки, срок (10 минут), использован ли
 *   привязки        — id, user_id, key (открытый ключ из pair), device, platform
 *   вопросы         — массив из VoxAuth::request() + user_id, статус, ответ, proof
 *
 * ────────────────────────────────────────────────────
 * Обработчики (API для программы)
 * ────────────────────────────────────────────────────
 *
 * Последним аргументом каждый обработчик получает $in — весь запрос программы: поля, которых
 * класс не знает, тоже там.
 *
 *   pairing(fn(id): ?array)                       — ОБЯЗАТЕЛЬНО. Привязка по id: массив с 'key' (как пришёл
 *                                                   в pair) и любыми своими полями; нет — null.
 *                                                   Этот массив приходит в остальные обработчики как $pairing
 *
 *   onPair(fn(in): array|string)                  — привязать устройство. in: token, pin, key, device, platform
 *                                                   Сайт: найти токен, сверить PIN (VoxAuth::pinOk), сохранить
 *                                                   привязку с in['key'], пометить токен использованным.
 *                                                   Вернуть VoxAuth::paired(id) | VoxAuth::badPin(left) |
 *                                                   VoxAuth::BAD_TOKEN
 *
 *   onPoll(fn(pairing, in): array)                — что показать: ['requests' => [...], 'links' => [...]]
 *                                                   requests — висящие вопросы (из VoxAuth::request()),
 *                                                   links — список (необязательно, см. ниже)
 *                                                   Можно добавить 'name' и 'comment' — программа обновит их,
 *                                                   'extra' — свои поля ответа
 *
 *   onAnswer(fn(pairing, requestId, button, proof, in): true|string)
 *                                                   — ответ. Сайт: найти вопрос пользователя этой привязки,
 *                                                   проверить срок, статус, кнопку (VoxAuth::buttonOk),
 *                                                   сохранить ответ и proof — первым ответом.
 *                                                   Вернуть true | NOT_FOUND | EXPIRED | DECIDED | BAD_BUTTON
 *
 *   onRevoke(fn(pairing, linkId, proof, in): bool|string)
 *                                                 — человек отозвал строку списка. false или NOT_FOUND — строки нет
 *
 *   onExtend(fn(pairing, linkId, proof, in): int|string|false)
 *                                                 — человек продлил строку списка. На сколько — решает сайт:
 *                                                   сдвинуть срок у себя и вернуть новый (секунды Unix).
 *                                                   false или NOT_FOUND — строки нет; другой код — отказ
 *
 *   onCall(fn(type, pairing, in, proof): array|string|true)
 *                                                 — любой другой запрос программы (её новые возможности).
 *                                                   Массив уходит программе как есть, строка — код ошибки.
 *                                                   Нет обработчика — программа получит unsupported
 *
 *   onUnpair(fn(pairing, in): void)               — человек удалил проект в программе: удалить привязку
 *
 *   serve()                                       — прочитать запрос, ответить JSON, exit
 *   handle(body, sig)                             — то же без вывода, вернёт массив ответа (фреймворки).
 *                                                   body — сырое тело, sig — заголовок X-VAuth-Signature
 *
 * ────────────────────────────────────────────────────
 * Методы для сайта
 * ────────────────────────────────────────────────────
 *
 * --- Привязка ---
 *   VoxAuth::token()                              — новый токен привязки (128 бит)
 *   VoxAuth::pin()                                — PIN из 6 цифр; хранить VoxAuth::pinHash(pin)
 *   VoxAuth::pinHash(pin) / pinOk(pin, hash)      — хэш PIN и проверка
 *   VoxAuth::id(prefix)                           — случайный id: 'pr_' для привязки, 'rq_' для вопроса
 *   start(token, comment, pin, bio)               — строка для QR и ручного ввода
 *                                                   pin=true — программа спросит PIN (показать рядом с QR)
 *                                                   bio=true — ответы с устройства только по отпечатку
 *
 * --- Вопросы ---
 *   VoxAuth::request(id, title, opts)             — вопрос в формате программы (проверен), хранить как есть
 *                                                   opts: text, fields [['IP','1.2.3.4'], ...] (до 20),
 *                                                   buttons [['id'=>'allow','label'=>'Пустить','style'=>'primary'], ...] (1–3),
 *                                                   ttl (секунды, 180), created (секунды, сейчас),
 *                                                   extra — свои поля (до 4 КБ JSON)
 *                                                   без buttons — «Разрешить» (allow) и «Запретить» (deny)
 *   VoxAuth::buttonOk(request, button)            — есть ли такая кнопка у вопроса
 *   VoxAuth::expired(request)                     — истёк ли вопрос
 *
 * --- Список в программе ---
 *   В onPoll: 'links' => ['title' => 'Разрешённые IP', 'action' => 'Отозвать', 'extend' => 'Продлить',
 *                         'items' => [['id' => 'ip1', 'title' => '1.2.3.4', 'text' => 'Москва',
 *                                      'expires' => time() + 3600], ...]]
 *   expires — когда строка кончится (секунды Unix): программа покажет таймер и сама уберёт строку
 *   по сроку. extend — надпись кнопки продления у строк со сроком; нет — продлевать нельзя.
 *   Пусто или нет — значка в программе нет. Лишнее обрезается: 100 строк, title 200, text 500,
 *   id до 128 (длиннее — строка пропускается). У списка и строк может быть 'extra'
 *
 * --- Доказательство ---
 *   proof — ['body', 'sig', 'key', 'pairing']: тело и подпись запроса, ключ и id привязки.
 *   Хранить вместе с ответом — «кто и что нажал»
 *   VoxAuth::verifyProof(proof)                   — проверить доказательство заново (bool)
 *
 * --- Ответы обработчиков ---
 *   VoxAuth::paired(id, name, comment)            — успешная привязка (name, comment — необязательно)
 *   VoxAuth::badPin(left)                         — неверный PIN, осталось попыток. 0 — сжечь токен и BAD_TOKEN
 *   Коды: BAD_TOKEN, NOT_FOUND, EXPIRED, DECIDED, BAD_BUTTON
 *   В каждый ответ класс сам кладёт now — часы сайта: по ним программа считает таймеры
 *
 * --- ПРИМЕР: вход с подтверждением ---
 *   $rq = VoxAuth::request(VoxAuth::id('rq_'), 'Вход в кабинет', ['fields' => [['IP', $ip]]]);
 *   $db->saveQuestion($userId, $rq);                 // onPoll отдаст его телефону
 *   // страница ждёт, раз в 1–2 с спрашивает у сайта статус; onAnswer сохранил кнопку — пускать при 'allow'
 *
 * --- ПРИМЕР: разрешённый IP на час ---
 *   ->onPoll(fn($p) => ['requests' => [...], 'links' => ['title' => 'Разрешённые IP', 'action' => 'Отозвать',
 *       'extend' => 'Продлить', 'items' => $db->allowedIps($p['user_id'])]])   // id, title, expires
 *   ->onExtend(fn($p, $ip) => $db->extendIp($p['user_id'], $ip, 3600))           // новый срок или false
 *   ->onRevoke(fn($p, $ip) => $db->removeIp($p['user_id'], $ip))
 */

    class VoxAuth
    {
        // Коды ошибок, которые возвращают обработчики сайта. Программа по ним решает, что делать:
        // bad_token — попросит новый QR, not_found/expired/decided/bad_button — уберёт вопрос с экрана
        public const BAD_TOKEN = 'bad_token';    // токен неверный, использован или истёк
        public const NOT_FOUND = 'not_found';    // вопроса или строки списка нет
        public const EXPIRED = 'expired';        // срок вопроса вышел
        public const DECIDED = 'decided';        // уже ответили (с другого устройства)
        public const BAD_BUTTON = 'bad_button';  // такой кнопки у вопроса нет

        // Эти коды выставляет только сам класс — сайту их возвращать незачем
        private const BAD_REQUEST = 'bad_request';      // неверные поля или старый ts
        private const BAD_SIGNATURE = 'bad_signature';  // подпись не сошлась
        private const UNPAIRED = 'unpaired';            // привязки нет — программа удалит проект у себя
        private const UNSUPPORTED = 'unsupported';      // сайт такого запроса не знает — программа спрячет возможность

        // Запросы программы — короткий JSON; больше 64 КБ — не программа, не читаем
        private const MAX_BODY = 65536;
        // Свои поля одной записи ('extra') — до 4 КБ JSON
        private const MAX_EXTRA = 4096;
        // Кнопки, которые программа рисует, если у вопроса своих нет
        private const DEFAULT_BUTTONS = ['allow', 'deny'];
        private const STYLES = ['primary', 'danger', 'normal'];
        private const PLATFORMS = ['android', 'ios', 'windows', 'macos', 'linux'];

        // Поля, которые знает класс: 'extra' их не перекрывает, чтобы не обойти проверки
        private const REQUEST_KEYS = ['id', 'title', 'text', 'fields', 'buttons', 'created', 'expires', 'biometric'];
        private const LINK_KEYS = ['id', 'title', 'text', 'expires'];
        private const LINKS_KEYS = ['title', 'action', 'extend', 'items'];
        private const POLL_KEYS = ['requests', 'links', 'name', 'comment', 'now'];

        private string $url;   // адрес serve() — уходит в QR, программа шлёт на него все запросы
        private string $name;  // название проекта в программе
        private int $skew;     // насколько часы устройства могут расходиться с сервером

        // Обработчики сайта; класс сам ничего не хранит
        private mixed $pairingFn = null;
        private mixed $pairFn = null;
        private mixed $pollFn = null;
        private mixed $answerFn = null;
        private mixed $revokeFn = null;
        private mixed $extendFn = null;
        private mixed $callFn = null;
        private mixed $unpairFn = null;

        // Ошибки настройки — исключением сразу: с неверным url программа не сможет привязаться,
        // и лучше узнать это при разработке, а не по жалобам пользователей
        public function __construct(array $opt) {
            $this->url = (string)($opt['url'] ?? '');
            $this->name = trim((string)($opt['name'] ?? ''));
            $this->skew = (int)($opt['skew'] ?? 300);
            if (!self::urlOk($this->url)) {
                throw new \InvalidArgumentException('VoxAuth: url — https:// или http://');
            }
            if ($this->name === '' || mb_strlen($this->name) > 100) {
                throw new \InvalidArgumentException('VoxAuth: name — от 1 до 100 символов');
            }
        }

        // ====== ОБРАБОТЧИКИ ======
        // Возвращают $this — чтобы настраивать цепочкой и закончить ->serve()

        // Найти привязку по id. Нужен всегда: без открытого ключа привязки нельзя проверить подпись
        public function pairing(callable $fn): self { $this->pairingFn = $fn; return $this; }
        // Новое устройство сканировало QR
        public function onPair(callable $fn): self { $this->pairFn = $fn; return $this; }
        // Программа спрашивает вопросы (раз в 3 с, пока открыта)
        public function onPoll(callable $fn): self { $this->pollFn = $fn; return $this; }
        // Человек нажал кнопку
        public function onAnswer(callable $fn): self { $this->answerFn = $fn; return $this; }
        // Человек отозвал строку списка (сессию, IP)
        public function onRevoke(callable $fn): self { $this->revokeFn = $fn; return $this; }
        // Человек продлил строку списка
        public function onExtend(callable $fn): self { $this->extendFn = $fn; return $this; }
        // Запрос программы, которого класс не знает
        public function onCall(callable $fn): self { $this->callFn = $fn; return $this; }
        // Человек удалил проект в программе
        public function onUnpair(callable $fn): self { $this->unpairFn = $fn; return $this; }

        // ====== ПРИВЯЗКА ======

        // Строка для QR: vauth1: + base64url(JSON). m=poll говорит программе «опрашивай сайт сам»,
        // u — куда слать запросы, t — одноразовый токен, по которому сайт узнает пользователя в onPair.
        // PIN в строку не кладётся: его показывают отдельно, чтобы сфотографированного QR не хватило
        public function start(string $token, string $comment = '', bool $pin = false, bool $bio = false): string {
            $data = ['v' => 1, 'm' => 'poll', 'n' => $this->name, 'u' => [$this->url], 't' => $token];
            $comment = self::cut($comment, 200);
            if ($comment !== '') $data['c'] = $comment;
            if ($pin) $data['p'] = true;
            if ($bio) $data['b'] = true;
            return 'vauth1:' . self::b64url(self::json($data));
        }

        // Токен привязки: 128 бит из random_bytes — угадать нельзя, base64url — безопасен в QR и JSON
        public static function token(): string {
            return self::b64url(random_bytes(16));
        }

        // PIN из 6 цифр (random_int — криптостойкий). С 5 попытками шанс угадать — 1 из 200 000
        public static function pin(): string {
            return sprintf('%06d', random_int(0, 999999));
        }

        // PIN хранить хэшем, как пароль: утечка базы не даёт привязать чужой токен
        public static function pinHash(string $pin): string {
            return password_hash($pin, PASSWORD_DEFAULT);
        }

        // hash null — токен выдан без PIN (start(..., pin: false)), проверять нечего.
        // Пустой PIN при заданном хэше — сразу нет: password_verify не должен решать за нас
        public static function pinOk(string $pin, ?string $hash): bool {
            if ($hash === null) return true;
            return $pin !== '' && password_verify($pin, $hash);
        }

        // Случайный id привязки или вопроса. Случайный, а не автоинкремент: по id нельзя перебрать
        // чужие привязки (хотя без ключа устройства подпись всё равно не сойдётся)
        public static function id(string $prefix = ''): string {
            return $prefix . bin2hex(random_bytes(16));
        }

        // Ответ onPair при успехе. name и comment — если хотите сразу заменить то, что было в QR
        public static function paired(string $id, ?string $name = null, ?string $comment = null): array {
            $out = ['id' => $id];
            if ($name !== null) $out['name'] = $name;
            if ($comment !== null) $out['comment'] = $comment;
            return $out;
        }

        // Неверный PIN; left программа покажет человеку («осталось 3 попытки»)
        public static function badPin(int $left): array {
            return ['error' => 'bad_pin', 'left' => max(0, $left)];
        }

        // ====== ВОПРОСЫ ======

        // Вопрос в том виде, в каком его ждёт программа. Проверка здесь, при создании: ошибку
        // в полях сайт увидит сразу исключением, а не тем, что телефон молча не показал вопрос.
        // expires обязателен: по нему программа сама убирает вопрос, даже если сайт недоступен
        public static function request(string $id, string $title, array $o = []): array {
            $title = trim($title);
            if ($id === '' || strlen($id) > 128) {
                throw new \InvalidArgumentException('VoxAuth: id вопроса — от 1 до 128 символов');
            }
            if ($title === '' || mb_strlen($title) > 200) {
                throw new \InvalidArgumentException('VoxAuth: title — от 1 до 200 символов');
            }
            $created = (int)($o['created'] ?? time());
            $r = ['id' => $id, 'title' => $title, 'created' => $created,
                  'expires' => (int)($o['expires'] ?? $created + max(10, (int)($o['ttl'] ?? 180)))];

            $text = (string)($o['text'] ?? '');
            if ($text !== '') $r['text'] = $text;

            $fields = $o['fields'] ?? [];
            if (count($fields) > 20) {
                throw new \InvalidArgumentException('VoxAuth: fields — до 20');
            }
            if ($fields) {
                $r['fields'] = array_map(fn($f) => [(string)($f[0] ?? ''), (string)($f[1] ?? '')], array_values($fields));
            }

            $buttons = $o['buttons'] ?? null;
            if ($buttons !== null) {
                if (count($buttons) < 1 || count($buttons) > 3) {
                    throw new \InvalidArgumentException('VoxAuth: buttons — от 1 до 3');
                }
                $ids = [];
                $r['buttons'] = [];
                // id кнопки уникален: по нему сайт узнаёт, что нажали
                foreach ($buttons as $b) {
                    $bid = (string)($b['id'] ?? '');
                    $label = trim((string)($b['label'] ?? ''));
                    if ($bid === '' || strlen($bid) > 64 || in_array($bid, $ids, true) || $label === '') {
                        throw new \InvalidArgumentException('VoxAuth: у кнопки нужны уникальный id (до 64) и label');
                    }
                    $ids[] = $bid;
                    $style = (string)($b['style'] ?? 'normal');
                    $r['buttons'][] = ['id' => $bid, 'label' => $label, 'style' => in_array($style, self::STYLES, true) ? $style : 'normal'];
                }
            }

            $extra = $o['extra'] ?? null;
            if ($extra !== null && $extra !== []) {
                if (!self::extraOk($extra)) {
                    throw new \InvalidArgumentException('VoxAuth: extra — массив с ключами-строками, до 4 КБ JSON');
                }
                $r['extra'] = $extra;
            }
            return $r;
        }

        // Есть ли кнопка у вопроса. Проверять в onAnswer обязательно: подпись доказывает, кто
        // ответил, но не то, что такая кнопка вообще была
        public static function buttonOk(array $request, string $button): bool {
            $ids = !empty($request['buttons']) ? array_column($request['buttons'], 'id') : self::DEFAULT_BUTTONS;
            return in_array($button, $ids, true);
        }

        // Истёк ли вопрос: поздний ответ не должен пропустить, когда страница уже показала отказ
        public static function expired(array $request): bool {
            return (int)($request['expires'] ?? 0) <= time();
        }

        // ====== ДОКАЗАТЕЛЬСТВО ======

        // Проверить сохранённый proof в любой момент (спор «я не нажимал»): закрытый ключ есть
        // только на устройстве, значит подпись мог сделать только его владелец
        public static function verifyProof(?array $proof): bool {
            if (!$proof || !isset($proof['body'], $proof['sig'], $proof['key'])) return false;
            return self::verify((string)$proof['body'], (string)$proof['sig'], (string)$proof['key']);
        }

        // ====== API ДЛЯ ПРОГРАММЫ ======

        // Всё за сайт: прочитать запрос, обработать, ответить JSON. Для обычного PHP-файла
        public function serve(): never {
            if (($_SERVER['REQUEST_METHOD'] ?? '') !== 'POST') {
                $out = ['error' => self::BAD_REQUEST];
            } else {
                // На байт больше предела — чтобы handle() увидел, что тело длиннее, а не обрезанный JSON
                $body = (string)file_get_contents('php://input', false, null, 0, self::MAX_BODY + 1);
                // Ошибка в обработчике сайта (база упала) — в лог, наружу только код: текст исключения
                // с путями и SQL не должен уйти на чужое устройство
                try {
                    $out = $this->handle($body, (string)($_SERVER['HTTP_X_VAUTH_SIGNATURE'] ?? ''));
                } catch (\Throwable $e) {
                    error_log('VoxAuth: ' . $e);
                    http_response_code(500);
                    $out = ['error' => self::BAD_REQUEST];
                }
            }
            while (ob_get_level() > 0) ob_end_clean(); // предупреждения PHP испортят JSON
            header('Content-Type: application/json; charset=utf-8');
            header('Cache-Control: no-store'); // ответ — вопросы конкретного человека, кэшировать нельзя
            echo self::json($out);
            exit;
        }

        // Ядро: то же, что serve(), но без чтения и вывода — для фреймворков (Laravel, Slim, свой роутер).
        // now — часы сайта в каждом ответе: часы телефона могут уходить на минуты, а таймеры строк
        // программа считает от этих
        public function handle(string $body, string $sigHeader): array {
            $out = $this->route($body, $sigHeader);
            $out['now'] = time();
            return $out;
        }

        // Порядок шагов важен: обработчики сайта вызываются только для запроса с верной подписью,
        // поэтому в них можно доверять полям запроса
        private function route(string $body, string $sigHeader): array {
            if (!$this->pairingFn) {
                throw new \LogicException('VoxAuth: не задан обработчик pairing()');
            }
            // 1. Тело как есть — подпись считается от этих байтов. Разобранный и собранный заново
            //    JSON мог бы отличаться пробелами или порядком полей, и подпись бы не сошлась
            if (strlen($body) > self::MAX_BODY) return ['error' => self::BAD_REQUEST];
            $in = json_decode($body, true);
            if (!is_array($in) || !is_string($in['type'] ?? null) || !is_int($in['ts'] ?? null)) {
                return ['error' => self::BAD_REQUEST];
            }
            $type = $in['type'];

            // 2. Открытый ключ: у pair — из тела (привязки ещё нет; подпись им доказывает, что
            //    устройство владеет парным закрытым ключом), у остальных — сохранённый ключ привязки
            $pairing = null;
            if ($type === 'pair') {
                $key = $in['key'] ?? null;
                if (!is_string($key) || strlen($key) > 512 || !self::p256($key)) {
                    return ['error' => self::BAD_REQUEST];
                }
            } else {
                $id = $in['id'] ?? null;
                $pairing = is_string($id) && $id !== '' ? ($this->pairingFn)($id) : null;
                if (!is_array($pairing) || !is_string($pairing['key'] ?? null)) return ['error' => self::UNPAIRED];
                $key = $pairing['key'];
            }

            // 3. Подпись ECDSA P-256 SHA-256, DER в base64
            if (!self::verify($body, $sigHeader, $key)) return ['error' => self::BAD_SIGNATURE];

            // 4. Время устройства: перехваченный старый запрос нельзя повторить позже
            if (abs(time() - $in['ts']) > $this->skew) return ['error' => self::BAD_REQUEST];

            // 5. Действие. proof — тело, подпись и ключ: из них потом можно доказать, кто и что нажал.
            //    Неизвестный тип — не ошибка: это новая возможность программы, её решает onCall
            $proof = ['body' => $body, 'sig' => $sigHeader, 'key' => $key, 'pairing' => $in['id'] ?? null];
            return match ($type) {
                'pair'   => $this->doPair($in, $key),
                'poll'   => $this->doPoll($in, $pairing),
                'answer' => $this->doAnswer($in, $pairing, $proof),
                'revoke' => $this->doRevoke($in, $pairing, $proof),
                'extend' => $this->doExtend($in, $pairing, $proof),
                'unpair' => $this->doUnpair($in, $pairing),
                default  => $this->doCall($type, $in, $pairing, $proof),
            };
        }

        // Привязка: класс чистит поля устройства, сайт проверяет токен и PIN и сохраняет привязку.
        // Нет onPair — привязка на этом сайте выключена, любой токен неверный
        private function doPair(array $in, string $key): array {
            if (!$this->pairFn) return ['error' => self::BAD_TOKEN];
            $token = $in['token'] ?? null;
            if (!is_string($token) || $token === '') return ['error' => self::BAD_TOKEN];
            $platform = (string)($in['platform'] ?? '');
            $res = ($this->pairFn)([
                'token'    => $token,
                'pin'      => (string)($in['pin'] ?? ''),
                'key'      => $key,
                'device'   => self::cut((string)($in['device'] ?? ''), 100),
                'platform' => in_array($platform, self::PLATFORMS, true) ? $platform : '',
            ] + $in);
            if (is_string($res)) return ['error' => $res];               // код ошибки
            if (!is_array($res)) return ['error' => self::BAD_TOKEN];
            if (isset($res['error'])) return $res;                     // badPin()
            // Без id программа не сможет слать poll — это ошибка кода сайта, а не человека
            if (!is_string($res['id'] ?? null) || $res['id'] === '' || strlen($res['id']) > 128) {
                throw new \UnexpectedValueException('VoxAuth: onPair вернул привязку без id (до 128 символов)');
            }
            $res += ['name' => $this->name];
            return $res;
        }

        // Вопросы и список. Всё, что вернул сайт, проходит через ту же проверку, что request():
        // истёкшие и неверные вопросы отбрасываются здесь, чтобы один кривой вопрос в базе не
        // ломал показ остальных. Из вопросов уходят только поля программы и 'extra': свои колонки
        // сайта (user_id, status, proof) на телефон не попадут
        private function doPoll(array $in, array $pairing): array {
            $res = $this->pollFn ? ($this->pollFn)($pairing, $in) : [];
            $requests = [];
            foreach ((array)($res['requests'] ?? []) as $r) {
                if (!is_array($r) || self::expired($r)) continue;
                try {
                    $requests[] = self::flat(self::request((string)($r['id'] ?? ''), (string)($r['title'] ?? ''), $r), self::REQUEST_KEYS);
                } catch (\InvalidArgumentException) {
                    // вопрос с неверными полями программа всё равно не покажет
                }
            }
            // requests всегда, даже пустой: пропавший из списка вопрос программа убирает с экрана
            $out = ['requests' => $requests];
            if (isset($res['name'])) $out['name'] = (string)$res['name'];
            if (array_key_exists('comment', $res)) $out['comment'] = (string)$res['comment'];
            if ($links = self::links($res['links'] ?? null)) $out['links'] = $links;
            if (self::extraOk($res['extra'] ?? null)) $out['extra'] = $res['extra'];
            return self::flat($out, self::POLL_KEYS);
        }

        // Ответ на вопрос. Что вопрос принадлежит пользователю этой привязки, не истёк и отвечен
        // впервые — проверяет сайт: вопросы хранит он
        private function doAnswer(array $in, array $pairing, array $proof): array {
            $request = $in['request'] ?? null;
            $button = $in['button'] ?? null;
            if (!is_string($request) || $request === '' || !is_string($button) || $button === '') {
                return ['error' => self::BAD_REQUEST];
            }
            if (!$this->answerFn) return ['error' => self::NOT_FOUND];
            $res = ($this->answerFn)($pairing, $request, $button, $proof, $in);
            return $res === true ? ['ok' => true] : ['error' => is_string($res) ? $res : self::NOT_FOUND];
        }

        // Отзыв строки списка; not_found — программа просто уберёт строку
        private function doRevoke(array $in, array $pairing, array $proof): array {
            $link = $in['link'] ?? null;
            if (!$this->revokeFn || !is_string($link) || $link === '') return ['error' => self::NOT_FOUND];
            $res = ($this->revokeFn)($pairing, $link, $proof, $in);
            if (is_string($res)) return ['error' => $res];
            return $res ? ['ok' => true] : ['error' => self::NOT_FOUND];
        }

        // Продление строки списка. Срок решает сайт и отвечает новым: программа сразу покажет
        // его, не дожидаясь следующего poll
        private function doExtend(array $in, array $pairing, array $proof): array {
            $link = $in['link'] ?? null;
            if (!$this->extendFn || !is_string($link) || $link === '') return ['error' => self::NOT_FOUND];
            $res = ($this->extendFn)($pairing, $link, $proof, $in);
            if (is_string($res)) return ['error' => $res];
            if (is_int($res) && $res > 0) return ['ok' => true, 'expires' => $res];
            return ['error' => self::NOT_FOUND];
        }

        // Запрос, которого класс не знает: подпись, привязка и время уже проверены, остальное —
        // дело сайта. Так новые возможности программы работают без обновления класса
        private function doCall(string $type, array $in, array $pairing, array $proof): array {
            if (!$this->callFn) return ['error' => self::UNSUPPORTED];
            $res = ($this->callFn)($type, $pairing, $in, $proof);
            if (is_string($res)) return ['error' => $res];
            if (is_array($res)) return $res;
            return $res === true ? ['ok' => true] : ['error' => self::UNSUPPORTED];
        }

        // Программа удаляет проект у себя в любом случае, поэтому ответ всегда ok
        private function doUnpair(array $in, array $pairing): array {
            if ($this->unpairFn) ($this->unpairFn)($pairing, $in);
            return ['ok' => true];
        }

        // Список к пределам программы. Программа отбрасывает строку, нарушающую пределы, поэтому
        // длинное обрезается, а строки без id или с повтором id пропускаются
        private static function links(mixed $l): ?array {
            if (!is_array($l) || empty($l['items']) || !is_array($l['items'])) return null;
            $items = [];
            $seen = [];
            foreach ($l['items'] as $it) {
                if (!is_array($it)) continue;
                $id = (string)($it['id'] ?? '');
                $title = self::cut((string)($it['title'] ?? ''), 200);
                if ($id === '' || strlen($id) > 128 || isset($seen[$id]) || $title === '') continue;
                $seen[$id] = true;
                $row = ['id' => $id, 'title' => $title];
                $text = self::cut((string)($it['text'] ?? ''), 500);
                if ($text !== '') $row['text'] = $text;
                $expires = (int)($it['expires'] ?? 0);
                if ($expires > 0) $row['expires'] = $expires;
                if (self::extraOk($it['extra'] ?? null)) $row['extra'] = $it['extra'];
                $items[] = self::flat($row, self::LINK_KEYS);
                if (count($items) === 100) break;
            }
            if (!$items) return null;
            $out = ['items' => $items];
            if (($t = self::cut((string)($l['title'] ?? ''), 64)) !== '') $out['title'] = $t;
            if (($a = self::cut((string)($l['action'] ?? ''), 64)) !== '') $out['action'] = $a;
            if (($e = self::cut((string)($l['extend'] ?? ''), 64)) !== '') $out['extend'] = $e;
            if (self::extraOk($l['extra'] ?? null)) $out['extra'] = $l['extra'];
            return self::flat($out, self::LINKS_KEYS);
        }

        // ====== ВСПОМОГАТЕЛЬНЫЕ ======

        // 'extra' — к остальным полям записи. Поля из $known 'extra' не перекрывает, даже если их
        // нет: иначе своё поле обошло бы проверки id, сроков и кнопок
        private static function flat(array $r, array $known): array {
            $extra = $r['extra'] ?? null;
            unset($r['extra']);
            if (is_array($extra)) {
                foreach ($extra as $k => $v) {
                    if (is_string($k) && !in_array($k, $known, true) && !array_key_exists($k, $r)) $r[$k] = $v;
                }
            }
            return $r;
        }

        // extra — массив с ключами-строками, до 4 КБ JSON
        private static function extraOk(mixed $extra): bool {
            if (!is_array($extra) || !$extra || array_is_list($extra)) return false;
            return strlen(self::json($extra)) <= self::MAX_EXTRA;
        }

        // ECDSA P-256 + SHA-256. Программа шлёт ключ в SPKI DER base64, а openssl ждёт PEM —
        // это тот же base64, порезанный по 64 символа и обёрнутый заголовками.
        // Сравнение строго с 1: openssl_verify возвращает -1 при ошибке, а -1 в if — это true
        private static function verify(string $body, string $sigB64, string $keyB64): bool {
            $sig = base64_decode($sigB64, true);
            if ($sig === false || $sig === '') return false;
            return openssl_verify($body, $sig, self::pem($keyB64), OPENSSL_ALGO_SHA256) === 1;
        }

        // Ключ устройства — только EC P-256, как у программы. openssl_verify принял бы и RSA, и слабые
        // ключи: тогда доказательство ответа стоило бы столько, сколько самый слабый ключ
        private static function p256(string $keyB64): bool {
            if (base64_decode($keyB64, true) === false) return false;
            $k = openssl_pkey_get_public(self::pem($keyB64));
            if ($k === false) return false;
            $d = openssl_pkey_get_details($k);
            return ($d['type'] ?? null) === OPENSSL_KEYTYPE_EC && ($d['ec']['curve_name'] ?? '') === 'prime256v1';
        }

        private static function pem(string $keyB64): string {
            return "-----BEGIN PUBLIC KEY-----\n" . chunk_split($keyB64, 64, "\n") . "-----END PUBLIC KEY-----\n";
        }

        // base64 без +, / и = — их не надо экранировать в QR и ручном вводе
        public static function b64url(string $bin): string {
            return rtrim(strtr(base64_encode($bin), '+/', '-_'), '=');
        }

        // Кириллица как есть (QR короче), битый UTF-8 из базы заменяется, а не роняет json_encode в false
        private static function json(mixed $v): string {
            return json_encode($v, JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES | JSON_INVALID_UTF8_SUBSTITUTE);
        }

        // Обрезка по символам, а не байтам: substr разрезал бы букву кириллицы пополам
        private static function cut(string $s, int $max): string {
            $s = trim($s);
            return mb_strlen($s) > $max ? mb_substr($s, 0, $max) : $s;
        }

        // https или http — как решил сайт. По https программа узнаёт сайт по настоящему сертификату.
        // http — для сервера по IP без сертификата: запросы программы подписаны и ответ не подделать,
        // но ответы сайта не защищены — посредник может показать чужой вопрос или скрыть настоящий
        private static function urlOk(string $url): bool {
            $u = parse_url($url);
            if (!$u || empty($u['host']) || isset($u['user']) || isset($u['fragment'])) return false;
            $scheme = strtolower($u['scheme'] ?? '');
            return $scheme === 'https' || $scheme === 'http';
        }
    }
