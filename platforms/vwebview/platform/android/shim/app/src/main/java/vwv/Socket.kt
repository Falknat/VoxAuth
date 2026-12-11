package vwv

import android.app.AlarmManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference
import kotlin.math.min
import kotlin.random.Random

/**
 * Единый WebSocket приложения, который живёт и без экрана.
 *
 * Что делать с соединением, описывает страница (vwebview.socket.configure), и
 * описание хранится — служба поднимается и после выгрузки процесса, и после
 * перезагрузки телефона, когда страницы нет:
 *
 *   {
 *     url:   шаблон адреса,
 *     hello: { foreground, background } — первый кадр после открытия,
 *     modes: { foreground, background } — кадр при смене экрана без разрыва,
 *     ping:  секунды между пингами (25),
 *     probe: кадр проверки связи или { frame, timeout } — сервер обязан на
 *            него ответить. Есть — служба шлёт его будильником раз в ping
 *            (таймеры OkHttp во сне стоят), после сна, включения экрана и
 *            смены сети; нет ответа за timeout секунд (10) — соединение
 *            считается мёртвым и переоткрывается. Процессор держится только
 *            до ответа,
 *     backoff: { min, max } — паузы между повторами подключения, секунды
 *            (2, 60); без сети — сразу max,
 *     wake:  сколько секунд максимум держать процессор на подключении (30),
 *     rotate: { url, headers, token, key, payload, field, every } — смена токена
 *            перед подключением в фоне. Сервер может не пускать с токеном,
 *            который давно не меняли, а меняет его обычно страница — в фоне её
 *            нет. POST url с заголовками headers (шаблоны), тело
 *            { signature, ts }: payload, где {hash} — SHA-256 (hex) текущего
 *            токена, {ts} — секунды Unix, подписанный ключом key (Keys).
 *            Новое значение из поля field ответа пишется в secure:token до
 *            подключения, странице — событие socket:token. Не чаще раза в
 *            every секунд (60): повторы подключения идут пачкой,
 *     cursor: { field, store, reset } — курсор догона: значение поля field
 *            каждого кадра пишется в store, кадр reset (условие) обнуляет его.
 *            Без него после переподключения в фоне сервер получал бы курсор
 *            со времени последнего открытия экрана,
 *     channels: [...] — каналы уведомлений (см. Notify.channels),
 *     service:  { channel, title, text } — строка в шторке в фоне,
 *     notify:   [ правило ] — какие кадры показывать уведомлением,
 *     dismiss:  [ { match, root, tag } ] — по какому кадру снять показанное
 *               уведомление с этим тегом (прочитано на другом устройстве),
 *     stop:     [ условие ] — по какому кадру перестать подключаться
 *   }
 *
 * Правило уведомления: { match, root, foreground, channel, tag, title, text,
 * strip, icon, target, category, conversation: { match, key, person, group,
 * self } } — поля шаблонами (Tpl) от объекта root внутри кадра.
 *
 * Режим (vwebview.socket.keep): off — не держать; foreground — пока окно на
 * экране; always — всегда, в фоне со строкой в шторке (служба переднего плана).
 * Шаблон hello с пустой подстановкой (нет токена) — подключаться нечем.
 */
class Socket : Service() {

    private val app: App get() = application as App
    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()

    private var conf = JSONObject()
    private var http: OkHttpClient? = null
    private var socket: WebSocket? = null
    private var attempt = 0
    private var stopping = false
    private var authedBackground: Boolean? = null
    private var shownForeground = false
    private var wake: PowerManager.WakeLock? = null

    // Когда пришёл последний кадр — по часам, идущим и во сне.
    @Volatile
    private var lastRx = 0L
    private var probing: WebSocket? = null
    @Volatile
    private var rotating = false
    @Volatile
    private var lastRotate = 0L

    // Сокет открыт в старой сети, а телефон перешёл в новую (Wi-Fi ↔ мобильная):
    // старое соединение мертво, но OkHttp узнает об этом только на пинге.
    private val networkCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            main.post { if (!stopping) probe() }
        }

        override fun onLost(network: Network) {
            main.post { if (!stopping && socket != null) probe() }
        }
    }

    // Выход из сна: пока процессор спал, ни пинг, ни повтор не срабатывали, и
    // соединение могло тихо умереть — сервер закрыл его по таймауту, а NAT
    // оператора забыл.
    private val wakeReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            if (intent.action == PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED &&
                getSystemService(PowerManager::class.java).isDeviceIdleMode
            ) return
            main.post { if (!stopping) probe() }
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        instance.set(this)
        conf = config(app) ?: JSONObject()
        Notify.channels(this, conf.optJSONArray("channels"))
        watchNetwork()
        watchWake()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            stopSelf()
            return START_NOT_STICKY
        }
        if (intent?.action == ACTION_RETRY) {
            if (socket == null) connect()
            return if (keep(app) == KEEP_ALWAYS) START_STICKY else START_NOT_STICKY
        }
        if (intent?.action == ACTION_KEEPALIVE) {
            probe()
            scheduleKeepalive()
            return if (keep(app) == KEEP_ALWAYS) START_STICKY else START_NOT_STICKY
        }
        conf = config(app) ?: run {
            stopSelf()
            return START_NOT_STICKY
        }

        val asForeground = intent?.getBooleanExtra(EXTRA_FOREGROUND, wantForeground(app)) ?: wantForeground(app)
        if (asForeground) {
            startForegroundCompat()
            shownForeground = true
        } else if (shownForeground) {
            stopForeground(STOP_FOREGROUND_REMOVE)
            shownForeground = false
        }

        if (socket == null) connect(immediate = true) else screenMode()
        return if (keep(app) == KEEP_ALWAYS) START_STICKY else START_NOT_STICKY
    }

    override fun onDestroy() {
        stopping = true
        if (instance.get() === this) instance.set(null)
        main.removeCallbacksAndMessages(null)
        cancelRetry()
        cancelKeepalive()
        release()
        runCatching { connectivity().unregisterNetworkCallback(networkCallback) }
        runCatching { unregisterReceiver(wakeReceiver) }
        socket?.close(1000, null)
        socket = null
        authedBackground = null
        worker.shutdown()
        emitState(false)
        super.onDestroy()
    }

    private fun startForegroundCompat() {
        val notification = Notify.service(this, conf.optJSONObject("service"))
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                startForeground(Notify.ID_SERVICE, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
            } else {
                startForeground(Notify.ID_SERVICE, notification)
            }
        }.onFailure { Log.error("служба: не перейти на передний план: ${it.message}") }
    }

    private fun connectivity() = getSystemService(ConnectivityManager::class.java)

    private fun online(): Boolean = runCatching {
        val cm = connectivity()
        cm.getNetworkCapabilities(cm.activeNetwork)
            ?.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) == true
    }.getOrDefault(true)

    private fun watchNetwork() {
        val request = NetworkRequest.Builder().addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET).build()
        runCatching { connectivity().registerNetworkCallback(request, networkCallback) }
            .onFailure { Log.warn("служба: не следить за сетью: ${it.message}") }
    }

    private fun watchWake() {
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED)
        }
        runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                registerReceiver(wakeReceiver, filter, Context.RECEIVER_NOT_EXPORTED)
            } else {
                registerReceiver(wakeReceiver, filter)
            }
        }.onFailure { Log.warn("служба: не следить за пробуждением: ${it.message}") }
    }

    private fun pingSeconds() = conf.optLong("ping", 25).coerceAtLeast(5)

    // probe — строка кадра или { frame, timeout }.
    private fun probeFrame(): String =
        conf.optJSONObject("probe")?.optString("frame") ?: conf.optString("probe")

    private fun probeTimeoutMs() =
        (conf.optJSONObject("probe")?.optLong("timeout", 10) ?: 10L).coerceIn(2, 60) * 1000

    private fun rotateEveryMs() =
        (conf.optJSONObject("rotate")?.optLong("every", 60) ?: 60L).coerceAtLeast(10) * 1000

    private fun backoffMs(name: String, def: Long) =
        (conf.optJSONObject("backoff")?.optLong(name, def) ?: def).coerceAtLeast(1) * 1000

    private fun wakeMs() = conf.optLong("wake", 30).coerceIn(5, 120) * 1000

    private fun client(): OkHttpClient {
        http?.let { return it }
        // С кадром проверки пингует будильник: второй пинг от OkHttp лишь лишний
        // раз будил бы радио.
        val ping = if (probeFrame().isNotEmpty()) 0L else pingSeconds()
        return OkHttpClient.Builder()
            .pingInterval(ping, TimeUnit.SECONDS)
            .retryOnConnectionFailure(true)
            .build()
            .also { http = it }
    }

    private fun hello(background: Boolean): String {
        val hello = conf.optJSONObject("hello") ?: return ""
        return Tpl(app, null).render(hello.opt(if (background) "background" else "foreground"), escape = true)
    }

    private fun connect(immediate: Boolean = false) {
        if (stopping || socket != null || rotating) return
        val url = Tpl(app, null).render(conf.opt("url"))
        if (url.isBlank() || (conf.has("hello") && hello(!App.foreground).isBlank())) {
            Log.info("служба: подключаться нечем, останавливаюсь")
            stopSelf()
            return
        }
        if (!immediate) attempt++
        cancelRetry()
        hold()
        authedBackground = null
        // В фоне токен меняет служба: страницы нет, а со старым значением
        // сервер может не пустить. Не вышло — подключаемся с тем, что есть:
        // оно может быть ещё годным, а отказ уйдёт в обычный повтор.
        if (!App.foreground && conf.optJSONObject("rotate") != null &&
            SystemClock.elapsedRealtime() - lastRotate > rotateEveryMs()
        ) {
            rotating = true
            worker.execute {
                val ok = runCatching { rotate() }.getOrElse {
                    Log.warn("служба: смена токена: ${it.message}")
                    false
                }
                if (ok) lastRotate = SystemClock.elapsedRealtime()
                // Флаг снимаем здесь, а не в post: restart() выкидывает очередь
                // главного потока, и флаг остался бы поднятым навсегда.
                rotating = false
                main.post {
                    if (ok) App.emit("socket:token", "true")
                    open(url)
                }
            }
            return
        }
        open(url)
    }

    private fun open(url: String) {
        if (stopping || socket != null) return
        val request = runCatching { Request.Builder().url(url).build() }.getOrElse {
            Log.error("служба: неверный адрес сокета: $url")
            stopSelf()
            return
        }
        socket = client().newWebSocket(request, listener())
    }

    /**
     * Смена токена по описанию rotate (см. шапку). Зовётся не из главного
     * потока. Новое значение сначала ложится на диск и только потом идёт в
     * дело: сервер старое уже не примет, и потерять новое — значит потерять
     * сессию.
     */
    private fun rotate(): Boolean {
        val spec = conf.optJSONObject("rotate") ?: return false
        val key = spec.optString("token")
        val token = if (key.isEmpty()) "" else app.store.secret(key).orEmpty()
        if (token.isEmpty()) return false
        val t = Tpl(app, null)
        val url = t.render(spec.opt("url"))
        if (url.isBlank()) return false

        val body = JSONObject()
        val alias = spec.optString("key")
        if (alias.isNotEmpty()) {
            val ts = System.currentTimeMillis() / 1000
            val payload = spec.optString("payload")
                .replace("{hash}", sha256(token))
                .replace("{ts}", ts.toString())
            val signature = Keys.sign(alias, payload)
            if (signature.isNotEmpty()) body.put("signature", signature).put("ts", ts)
        }
        val request = Request.Builder().url(url)
            .post(body.toString().toRequestBody("application/json".toMediaType()))
        spec.optJSONObject("headers")?.let { headers ->
            for (name in headers.keys()) {
                val value = t.render(headers.opt(name))
                if (value.isNotEmpty()) request.header(name, value)
            }
        }

        client().newCall(request.build()).execute().use { res ->
            if (!res.isSuccessful) {
                Log.warn("служба: смена токена отклонена (${res.code})")
                return false
            }
            val next = runCatching { JSONObject(res.body?.string().orEmpty()) }.getOrNull()
                ?.optString(spec.optString("field").ifEmpty { "token" }).orEmpty()
            if (next.isEmpty()) return false
            if (!app.store.setSecret(key, next, sync = true)) return false
        }
        Log.info("служба: токен сменён")
        return true
    }

    private fun sha256(text: String): String =
        MessageDigest.getInstance("SHA-256").digest(text.toByteArray())
            .joinToString("") { "%02x".format(it) }

    private fun listener() = object : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            main.post {
                if (socket !== webSocket) return@post
                attempt = 0
                lastRx = SystemClock.elapsedRealtime()
                scheduleKeepalive()
                val background = !App.foreground
                val frame = hello(background)
                if (frame.isNotEmpty()) webSocket.send(frame)
                authedBackground = background
                Log.info("служба: соединение открыто (фон: $background)")
                emitState(true)
                release()
            }
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            lastRx = SystemClock.elapsedRealtime()
            // Ответ пришёл — процессор больше не нужен; ждать таймаута проверки
            // значило бы держать его без дела при каждом пинге.
            if (probing === webSocket) main.post {
                if (probing === webSocket) {
                    probing = null
                    release()
                }
            }
            handle(text)
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            Log.warn("служба: соединение оборвалось: ${t.message}")
            dropAndRetry(webSocket)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            Log.info("служба: соединение закрыто ($code)")
            dropAndRetry(webSocket)
        }
    }

    private fun dropAndRetry(webSocket: WebSocket) {
        main.post {
            if (socket !== webSocket) return@post
            socket = null
            authedBackground = null
            emitState(false)
            release()
            if (stopping) return@post
            // Сети нет — частить незачем, её появление поднимет onAvailable. Но
            // редкий повтор остаётся: в режиме сна система снимает с приложения
            // блокировку сети без нового onAvailable, и без него служба молчала
            // бы до следующей смены сети.
            if (!online()) {
                scheduleRetry(backoffMs("max", 60))
                return@post
            }
            val base = min(backoffMs("min", 2) shl min(attempt, 6), backoffMs("max", 60))
            scheduleRetry(base + Random.nextLong(base / 2))
        }
    }

    /**
     * Проверить, что соединение живо: кадр probe и ответ на него. Сокета нет —
     * подключиться. Ответа нет за probe.timeout — переоткрыть: тихо умершее
     * соединение OkHttp иначе держал бы открытым до своего пинга, а во сне тот
     * не срабатывает вовсе.
     */
    private fun probe() {
        val sock = socket ?: run { connect(immediate = true); return }
        val frame = probeFrame()
        if (frame.isEmpty() || probing === sock) return
        val sentAt = SystemClock.elapsedRealtime()
        hold()
        if (!sock.send(frame)) {
            restart()
            return
        }
        probing = sock
        main.postDelayed({
            if (probing === sock) probing = null
            if (socket !== sock) return@postDelayed
            if (lastRx < sentAt) {
                Log.warn("служба: соединение не отвечает, переподключаюсь")
                restart()
            } else {
                release()
            }
        }, probeTimeoutMs())
    }

    private fun keepaliveIntent(): PendingIntent = PendingIntent.getService(
        this, 1, Intent(this, Socket::class.java).setAction(ACTION_KEEPALIVE),
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )

    // Пинг будильником, а не таймером: во сне процессор стоит, и без пинга
    // сервер закрывает фоновое соединение по таймауту, а телефон об этом не
    // узнаёт. Нужен только в фоне — при открытом экране кадры шлёт страница.
    private fun scheduleKeepalive() {
        if (probeFrame().isEmpty() || keep(app) != KEEP_ALWAYS) return
        val at = SystemClock.elapsedRealtime() + pingSeconds() * 1000
        runCatching {
            getSystemService(AlarmManager::class.java)
                .setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, at, keepaliveIntent())
        }.onFailure { Log.warn("служба: будильник пинга не поставлен: ${it.message}") }
    }

    private fun cancelKeepalive() {
        runCatching { getSystemService(AlarmManager::class.java).cancel(keepaliveIntent()) }
    }

    // Handler считает по uptime, а он во сне телефона стоит — повтор не
    // наступил бы, пока не разбудят. Будильник будит процессор сам.
    private fun retryIntent(): PendingIntent = PendingIntent.getService(
        this, 0, Intent(this, Socket::class.java).setAction(ACTION_RETRY),
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )

    private fun scheduleRetry(delayMs: Long) {
        val at = SystemClock.elapsedRealtime() + delayMs
        runCatching {
            getSystemService(AlarmManager::class.java)
                .setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, at, retryIntent())
        }.onFailure {
            Log.warn("служба: будильник не поставлен: ${it.message}")
            main.postDelayed({ connect() }, delayMs)
        }
    }

    private fun cancelRetry() {
        runCatching { getSystemService(AlarmManager::class.java).cancel(retryIntent()) }
    }

    /** Не дать уснуть, пока идёт подключение: до onOpen/обрыва или таймаута. */
    private fun hold() {
        val lock = wake ?: getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "vwv:socket")
            .apply { setReferenceCounted(false) }
            .also { wake = it }
        runCatching { lock.acquire(wakeMs()) }
    }

    private fun release() {
        wake?.let { if (it.isHeld) runCatching { it.release() } }
    }

    /** Роль соединения под экран — кадром, без разрыва. */
    private fun screenMode() {
        val want = !App.foreground
        val sock = socket ?: return
        val current = authedBackground ?: return
        if (current == want) return
        val modes = conf.optJSONObject("modes") ?: return
        val frame = Tpl(app, null).render(modes.opt(if (want) "background" else "foreground"), escape = true)
        if (frame.isEmpty() || sock.send(frame)) authedBackground = want
    }

    private fun handle(text: String) {
        // Странице — всё как есть; сама служба разбирает только свои правила.
        App.emit("socket:message", JSONObject.quote(text))

        val event = runCatching { JSONObject(text) }.getOrNull() ?: return
        cursor(event)
        if (rules(conf.optJSONArray("stop")).any { Tpl.match(it, event) }) {
            Log.info("служба: кадр остановки")
            app.store.set(KEY_HALT, "1")
            main.post { stopSelf() }
            return
        }
        // Снимаем и при открытом экране: уведомление в шторке висит независимо
        // от того, что сейчас на экране.
        for (rule in rules(conf.optJSONArray("dismiss"))) {
            if (!Tpl.match(rule.optJSONObject("match"), event)) continue
            val root = Tpl.child(event, rule.optString("root")) ?: event
            val tag = Tpl(app, root).render(rule.opt("tag"))
            if (tag.isNotEmpty()) worker.execute { runCatching { Notify.cancel(this, tag) } }
            return
        }
        for (rule in rules(conf.optJSONArray("notify"))) {
            if (!Tpl.match(rule.optJSONObject("match"), event)) continue
            if (App.foreground && !rule.optBoolean("foreground")) return
            val root = Tpl.child(event, rule.optString("root")) ?: event
            val spec = spec(rule, root)
            val home = app.home()
            worker.execute { runCatching { Notify.show(this, spec, home) } }
            return
        }
    }

    /** Курсор догона — пишется и без страницы, иначе в фоне он стоял бы на месте. */
    private fun cursor(event: JSONObject) {
        val c = conf.optJSONObject("cursor") ?: return
        val key = c.optString("store")
        if (key.isEmpty()) return
        val reset = c.optJSONObject("reset")
        if (reset != null && Tpl.match(reset, event)) {
            app.store.set(key, "0")
            return
        }
        val v = event.optLong(c.optString("field"), 0)
        if (v > 0) app.store.set(key, v.toString())
    }

    private fun spec(rule: JSONObject, root: JSONObject): JSONObject {
        val t = Tpl(app, root)
        var text = t.render(rule.opt("text"))
        val strip = t.render(rule.opt("strip"))
        if (strip.isNotEmpty()) text = text.removePrefix(strip)
        val spec = JSONObject()
            .put("channel", rule.optString("channel"))
            .put("tag", t.render(rule.opt("tag")))
            .put("title", t.render(rule.opt("title")))
            .put("text", text)
            .put("icon", t.render(rule.opt("icon")))
            .put("target", t.render(rule.opt("target")))
            .put("category", t.render(rule.opt("category")))
        val conv = rule.optJSONObject("conversation")
        if (conv != null && Tpl.match(conv.optJSONObject("match"), root)) {
            spec.put(
                "conversation",
                JSONObject()
                    .put("key", t.render(conv.opt("key")))
                    .put("person", t.render(conv.opt("person")))
                    .put("group", !Tpl.empty(t.render(conv.opt("group"))))
                    .put("self", t.render(conv.opt("self"))),
            )
        }
        return spec
    }

    private fun emitState(open: Boolean) = App.emit("socket:state", open.toString())

    companion object {
        private const val ACTION_STOP = "vwv.socket.STOP"
        private const val ACTION_RETRY = "vwv.socket.RETRY"
        private const val ACTION_KEEPALIVE = "vwv.socket.KEEPALIVE"
        private const val EXTRA_FOREGROUND = "foreground"

        private const val KEY_CONFIG = "vwv.socket.config"
        private const val KEY_KEEP = "vwv.socket.keep"
        private const val KEY_HALT = "vwv.socket.halt"
        private const val KEEP_ALWAYS = "always"
        private const val KEEP_FOREGROUND = "foreground"

        private val instance = AtomicReference<Socket?>(null)

        private fun config(app: App): JSONObject? =
            app.store.get(KEY_CONFIG)?.let { runCatching { JSONObject(it) }.getOrNull() }

        private fun rules(list: JSONArray?): List<JSONObject> =
            if (list == null) emptyList() else (0 until list.length()).mapNotNull { list.optJSONObject(it) }

        fun keep(app: App): String = app.store.get(KEY_KEEP) ?: "off"

        private fun wantForeground(app: App) = keep(app) == KEEP_ALWAYS && !App.foreground

        /** Новое описание соединения. Изменилось — переподключиться с ним. */
        fun configure(app: App, json: String): Boolean {
            val next = runCatching { JSONObject(json) }.getOrNull() ?: return false
            val changed = app.store.get(KEY_CONFIG) != next.toString()
            app.store.set(KEY_CONFIG, next.toString())
            app.store.remove(KEY_HALT)
            Notify.channels(app, next.optJSONArray("channels"))
            val svc = instance.get()
            if (changed && svc != null) {
                svc.main.post {
                    svc.conf = next
                    svc.http = null
                    svc.restart()
                }
            }
            apply(app)
            return true
        }

        fun setKeep(app: App, mode: String) {
            app.store.set(KEY_KEEP, mode)
            app.store.remove(KEY_HALT)
            apply(app)
        }

        /** Поднять или погасить службу под режим и экран. */
        fun apply(app: App) {
            val keep = keep(app)
            val need = config(app) != null && app.store.get(KEY_HALT) == null &&
                (keep == KEEP_ALWAYS || (keep == KEEP_FOREGROUND && App.foreground))
            if (!need) {
                if (instance.get() != null) app.stopService(Intent(app, Socket::class.java))
                return
            }
            val fg = wantForeground(app)
            val svc = instance.get()
            if (svc != null && svc.shownForeground == fg) {
                svc.main.post { if (svc.socket == null) svc.connect(immediate = true) else svc.screenMode() }
                return
            }
            start(app, fg)
        }

        private fun start(ctx: Context, asForeground: Boolean) {
            val intent = Intent(ctx, Socket::class.java).putExtra(EXTRA_FOREGROUND, asForeground)
            runCatching {
                if (asForeground) ctx.startForegroundService(intent) else ctx.startService(intent)
            }.onFailure { Log.error("служба не запустилась: ${it.message}") }
        }

        fun isOpen(): Boolean = instance.get()?.socket != null

        fun send(text: String): Boolean = instance.get()?.socket?.send(text) ?: false

        fun reconnect() {
            val svc = instance.get() ?: return
            svc.main.post { svc.restart() }
        }
    }

    private fun restart() {
        main.removeCallbacksAndMessages(null)
        socket?.close(1000, "reconnect")
        socket = null
        authedBackground = null
        connect(immediate = true)
    }
}
