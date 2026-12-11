<?php

/**
 * ====== VoxAuth за 5 минут — простой режим, один файл ======
 * Привязать телефон, задать вопрос, увидеть ответ. Без базы: всё лежит в JSON-файле во временной
 * папке. Только для пробы — в своём проекте хранилище своё (см. шапку class_VoxAuth.php).
 *
 * Запуск (PHP 8.1+, openssl), из папки platforms/sdk/examples:
 *   php -S 0.0.0.0:8000 example.php
 *
 * 1. Открыть в браузере http://<IP компьютера в локальной сети>:8000 — не localhost: адрес
 *    страницы уходит в QR, и телефон должен до него достучаться (одна Wi-Fi сеть).
 * 2. «Подключить телефон» → в VoxAuth на телефоне «+» → навести камеру на QR (или вставить
 *    строку под ним) → ввести PIN со страницы.
 * 3. «Спросить телефон» → на телефоне появится вопрос → нажать кнопку → страница покажет ответ.
 */

require __DIR__ . '/../class_VoxAuth.php';

const DATA = 'voxauth-example.json';

// store — данные примера под блокировкой: fn меняет массив по ссылке и возвращает результат
function store(callable $fn): mixed {
    $f = fopen(sys_get_temp_dir() . '/' . DATA, 'c+');
    flock($f, LOCK_EX);
    $d = json_decode(stream_get_contents($f) ?: '', true) ?: ['tokens' => [], 'pairings' => [], 'requests' => []];
    $out = $fn($d);
    ftruncate($f, 0);
    rewind($f);
    fwrite($f, json_encode($d, JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES));
    flock($f, LOCK_UN);
    fclose($f);
    return $out;
}

function reply(array $v): never {
    header('Content-Type: application/json; charset=utf-8');
    echo json_encode($v, JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES);
    exit;
}

$host = $_SERVER['HTTP_HOST'] ?? 'localhost:8000';
$vox = new VoxAuth(['url' => "http://$host/api/vauth", 'name' => 'Пример VoxAuth']);
$path = parse_url($_SERVER['REQUEST_URI'] ?? '/', PHP_URL_PATH);

// ====== Адрес для программы ======
if ($path === '/api/vauth') {
    $vox->pairing(fn($id) => store(fn(&$d) => isset($d['pairings'][$id]) ? ['id' => $id] + $d['pairings'][$id] : null))
        ->onPair(fn($in) => store(function (&$d) use ($in) {
            $t = $d['tokens'][$in['token']] ?? null;
            if (!$t || $t['expires'] < time()) return VoxAuth::BAD_TOKEN;
            if (!VoxAuth::pinOk((string)$in['pin'], $t['pin_hash'])) {
                $left = 4 - $t['attempts'];
                if ($left > 0) $d['tokens'][$in['token']]['attempts']++;
                else unset($d['tokens'][$in['token']]);
                return $left > 0 ? VoxAuth::badPin($left) : VoxAuth::BAD_TOKEN;
            }
            unset($d['tokens'][$in['token']]);
            $id = VoxAuth::id('pr_');
            $d['pairings'][$id] = ['key' => $in['key'], 'device' => $in['device'], 'platform' => $in['platform'], 'at' => time()];
            return VoxAuth::paired($id);
        }))
        ->onPoll(fn($p) => store(fn(&$d) => [
            'requests' => array_values(array_map(
                fn($r) => $r['rq'],
                array_filter($d['requests'], fn($r) => $r['status'] === 'pending' && !VoxAuth::expired($r['rq'])),
            )),
        ]))
        ->onAnswer(fn($p, $requestId, $button, $proof) => store(function (&$d) use ($p, $requestId, $button, $proof) {
            $r = $d['requests'][$requestId] ?? null;
            if (!$r) return VoxAuth::NOT_FOUND;
            if ($r['status'] !== 'pending') return VoxAuth::DECIDED;
            if (VoxAuth::expired($r['rq'])) return VoxAuth::EXPIRED;
            if (!VoxAuth::buttonOk($r['rq'], $button)) return VoxAuth::BAD_BUTTON;
            $d['requests'][$requestId] = ['status' => 'answered', 'button' => $button, 'device' => $p['device'], 'proof' => $proof] + $r;
            return true;
        }))
        ->onUnpair(fn($p) => store(function (&$d) use ($p) { unset($d['pairings'][$p['id']]); }))
        ->serve();
}

// ====== Страница ======
if ($path === '/pair' && $_SERVER['REQUEST_METHOD'] === 'POST') {
    $token = VoxAuth::token();
    $pin = VoxAuth::pin();
    store(function (&$d) use ($token, $pin) {
        $d['tokens'][$token] = ['pin_hash' => VoxAuth::pinHash($pin), 'expires' => time() + 600, 'attempts' => 0];
    });
    reply(['string' => $vox->start($token, 'Проба с ' . gethostname(), pin: true), 'pin' => $pin]);
}

if ($path === '/ask' && $_SERVER['REQUEST_METHOD'] === 'POST') {
    $rq = VoxAuth::request(VoxAuth::id('rq_'), 'Вход в кабинет', [
        'text' => 'Проверка из example.php. Если это вы — разрешите.',
        'fields' => [['IP', $_SERVER['REMOTE_ADDR'] ?? ''], ['Время', date('H:i:s')]],
        'buttons' => [
            ['id' => 'allow', 'label' => 'Пустить', 'style' => 'primary'],
            ['id' => 'block', 'label' => 'Заблокировать', 'style' => 'danger'],
        ],
        'ttl' => 120,
    ]);
    $devices = store(function (&$d) use ($rq) {
        $d['requests'][$rq['id']] = ['rq' => $rq, 'status' => 'pending'];
        return count($d['pairings']);
    });
    reply(['id' => $rq['id'], 'devices' => $devices]);
}

if ($path === '/status') {
    $id = (string)($_GET['id'] ?? '');
    reply(store(function (&$d) use ($id) {
        $r = $d['requests'][$id] ?? null;
        if (!$r) return ['status' => 'not_found'];
        if ($r['status'] === 'pending' && VoxAuth::expired($r['rq'])) return ['status' => 'expired'];
        return ['status' => $r['status'], 'button' => $r['button'] ?? null, 'device' => $r['device'] ?? null,
                'signed' => isset($r['proof']) && VoxAuth::verifyProof($r['proof'])];
    }));
}

if ($path !== '/') {
    http_response_code(404);
    exit;
}

$pairings = store(fn(&$d) => $d['pairings']);
$local = preg_match('/^(localhost|127\.|\[::1\])/', $host);
?>
<!doctype html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>VoxAuth — пример</title>
<script src="https://cdn.jsdelivr.net/npm/qrcodejs@1.0.0/qrcode.min.js"></script>
<style>
  body { font: 16px/1.5 system-ui, sans-serif; max-width: 560px; margin: 40px auto; padding: 0 16px; color: #222; }
  button { font: inherit; padding: 10px 18px; border-radius: 10px; border: 0; background: #2f6df6; color: #fff; cursor: pointer; }
  .card { border: 1px solid #ddd; border-radius: 14px; padding: 16px 20px; margin: 16px 0; }
  .warn { background: #fff4d6; border-color: #f0c040; }
  .muted { color: #777; font-size: 14px; }
  #qr { margin: 12px 0; }
  textarea { width: 100%; font: 12px monospace; }
  .pin { font: 600 28px monospace; letter-spacing: 4px; }
</style>

<h1>VoxAuth — пример</h1>

<?php if ($local): ?>
<div class="card warn">Страница открыта как <b><?= htmlspecialchars($host) ?></b> — телефон по такому адресу сайт
  не найдёт. Откройте её по IP компьютера в локальной сети, например <b>http://192.168.1.10:8000</b>.</div>
<?php endif ?>

<div class="card">
  <h2>1. Привязка</h2>
  <p class="muted">Привязано устройств: <?= count($pairings) ?>
    <?php foreach ($pairings as $p): ?> · <?= htmlspecialchars($p['device'] . ' (' . $p['platform'] . ')') ?><?php endforeach ?></p>
  <button onclick="pair()">Подключить телефон</button>
  <div id="pair" hidden>
    <div id="qr"></div>
    <p>PIN: <span class="pin" id="pin"></span></p>
    <p class="muted">В VoxAuth: «+» → камера на QR или вставить строку:</p>
    <textarea id="str" rows="3" readonly onclick="this.select()"></textarea>
    <p class="muted">Привязали — обновите страницу.</p>
  </div>
</div>

<div class="card">
  <h2>2. Вопрос</h2>
  <button onclick="ask()">Спросить телефон</button>
  <p id="answer"></p>
</div>

<script>
async function pair() {
  const r = await (await fetch('/pair', { method: 'POST' })).json()
  document.getElementById('pair').hidden = false
  document.getElementById('pin').textContent = r.pin
  document.getElementById('str').value = r.string
  const box = document.getElementById('qr')
  box.innerHTML = ''
  new QRCode(box, { text: r.string, width: 260, height: 260, correctLevel: QRCode.CorrectLevel.M })
}

let timer = 0
async function ask() {
  clearInterval(timer)
  const out = document.getElementById('answer')
  const r = await (await fetch('/ask', { method: 'POST' })).json()
  if (!r.devices) return (out.textContent = 'Сначала привяжите телефон')
  out.textContent = 'Ждём ответа на телефоне…'
  timer = setInterval(async () => {
    const s = await (await fetch('/status?id=' + r.id)).json()
    if (s.status === 'pending') return
    clearInterval(timer)
    out.textContent = s.status === 'answered'
      ? `Ответ: ${s.button === 'allow' ? 'пустить' : 'заблокировать'} (${s.device}), подпись ${s.signed ? 'верна' : 'НЕ сошлась'}`
      : 'Ответа нет: ' + s.status
  }, 1500)
}
</script>
