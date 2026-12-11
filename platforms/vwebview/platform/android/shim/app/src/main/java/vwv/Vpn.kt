package vwv

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import android.system.Os
import org.json.JSONObject
import java.io.FileDescriptor
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

/**
 * Служба VPN (возможность vpn в app.json). Сама пакеты не читает: настраивает
 * интерфейс по запросу нативной программы (Control, vpn.start) и отдаёт ей
 * дескриптор TUN; прокладка держит свою копию и закрывает её при выключении.
 *
 * Описание туннеля — поля запроса vpn.start:
 *   session  — подпись в системных настройках (пусто — имя приложения);
 *   mtu      — MTU интерфейса;
 *   address  — ["198.18.0.1/30", …] адреса интерфейса;
 *   route    — ["0.0.0.0/0", …] что заворачивать в туннель;
 *   dns      — ["1.1.1.1", …] DNS на время VPN;
 *   allow    — пакеты, которые идут через VPN (только они);
 *   disallow — пакеты мимо VPN, если allow пуст (остальные — через VPN);
 *   self     — само приложение тоже в VPN.
 * Без self само приложение в туннель не попадает: соединения программы до
 * сервера идут мимо него сами. С self программа отвечает приложениям из
 * туннеля своими сокетами (локальный проброс TCP: ответы её uid система ведёт
 * в туннель, только если uid в VPN), а свои исходящие сокеты обязана пометить
 * protect (Control, op protect) — иначе они уйдут в её же туннель.
 *
 * Служба запускается обычным startService: после establish() её держит
 * система (как службу переднего плана), отдельная строка в шторке не нужна.
 * Запуск из фона Android 8+ запрещает — тогда ответ "background".
 */
class Vpn : VpnService() {

    private var iface: ParcelFileDescriptor? = null

    override fun onCreate() {
        super.onCreate()
        instance = this
        created.complete(this)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int = START_NOT_STICKY

    // Человек выключил VPN в настройках или включил чужой.
    override fun onRevoke() {
        close("revoked")
        super.onRevoke()
    }

    override fun onDestroy() {
        close("stopped")
        if (instance === this) {
            instance = null
            created = CompletableFuture()
        }
        super.onDestroy()
    }

    private fun close(reason: String) {
        val old = synchronized(lock) { iface.also { iface = null } } ?: return
        runCatching { old.close() }
        Log.info("vpn: выключен ($reason)")
        Control.emit(JSONObject().put("event", "vpn.stopped").put("reason", reason))
        App.emit("vpn:state", "false")
    }

    private fun establish(spec: JSONObject): ParcelFileDescriptor {
        val b = Builder()
        b.setSession(spec.optString("session").ifBlank { packageManager.getApplicationLabel(applicationInfo).toString() })
        spec.optInt("mtu", 0).takeIf { it > 0 }?.let { b.setMtu(it) }
        val addresses = strings(spec, "address")
        if (addresses.isEmpty()) throw ControlError("no_address")
        for (a in addresses) cidr(a).let { b.addAddress(it.first, it.second) }
        for (r in strings(spec, "route")) cidr(r).let { b.addRoute(it.first, it.second) }
        for (d in strings(spec, "dns")) b.addDnsServer(d)

        val self = spec.optBoolean("self")
        val allow = strings(spec, "allow").filter { it != packageName }
        if (allow.isNotEmpty()) {
            var added = 0
            for (pkg in allow) {
                runCatching { b.addAllowedApplication(pkg) }
                    .onSuccess { added++ }
                    .onFailure { Log.warn("vpn: приложения $pkg нет — пропускаю") }
            }
            // Пустой список разрешённых для системы значит «все» — вместе с нами.
            if (added == 0) throw ControlError("no_apps")
            if (self) b.addAllowedApplication(packageName)
        } else {
            val except = strings(spec, "disallow").filter { it != packageName } + if (self) emptyList() else listOf(packageName)
            for (pkg in except.distinct()) {
                runCatching { b.addDisallowedApplication(pkg) }
            }
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) b.setMetered(false)
        b.setConfigureIntent(
            PendingIntent.getActivity(this, 0, Intent(this, Main::class.java), PendingIntent.FLAG_IMMUTABLE),
        )

        val pfd = b.establish() ?: throw ControlError("consent")
        val old = synchronized(lock) { iface.also { iface = pfd } }
        runCatching { old?.close() }
        Log.info("vpn: включён (${if (allow.isEmpty()) "все приложения" else "${allow.size} прил."})")
        App.emit("vpn:state", "true")
        return pfd
    }

    companion object {
        private const val START_TIMEOUT_S = 10L
        private val lock = Any()

        @Volatile
        private var instance: Vpn? = null

        @Volatile
        private var created = CompletableFuture<Vpn>()

        /** Человек уже разрешил приложению VPN (системный диалог пройден). */
        fun prepared(ctx: Context): Boolean = runCatching { VpnService.prepare(ctx) == null }.getOrDefault(false)

        fun active(): Boolean = instance?.let { synchronized(lock) { it.iface != null } } ?: false

        /** Поднять или перенастроить туннель. Зовётся не из главного потока. */
        internal fun start(app: App, spec: JSONObject): ParcelFileDescriptor {
            if (!prepared(app)) throw ControlError("consent")
            // startService и для живой службы: так отменяется её stopSelf, если
            // туннель только что выключили.
            val started = runCatching { app.startService(Intent(app, Vpn::class.java)) }
                .getOrElse { throw ControlError("background") }
            if (started == null) throw ControlError("no_service")
            val svc = runCatching { created.get(START_TIMEOUT_S, TimeUnit.SECONDS) }
                .getOrElse { throw ControlError("no_service") }
            return svc.establish(spec)
        }

        fun stop() {
            val svc = instance ?: return
            svc.close("stopped")
            svc.stopSelf()
        }

        /**
         * Сокет программы — мимо туннеля (VpnService.protect). fd — копия, пришедшая по каналу:
         * пометка ложится на сам сокет, общий у копий. Службы нет — VPN не поднят, и защищать
         * не от чего: true.
         */
        internal fun protect(fd: FileDescriptor): Boolean {
            val pfd = ParcelFileDescriptor.dup(fd)
            runCatching { Os.close(fd) }
            return pfd.use { instance?.protect(it.fd) ?: true }
        }

        private fun strings(spec: JSONObject, key: String): List<String> {
            val list = spec.optJSONArray(key) ?: return emptyList()
            return (0 until list.length()).map { list.optString(it).trim() }.filter { it.isNotEmpty() }
        }

        /** "10.0.0.1/24" → адрес и длина; без длины — один адрес. */
        private fun cidr(s: String): Pair<String, Int> {
            val ip = s.substringBefore('/')
            val full = if (ip.contains(':')) 128 else 32
            val len = if (s.contains('/')) s.substringAfter('/').toIntOrNull() ?: -1 else full
            if (len !in 0..full) throw ControlError("bad_cidr:$s")
            return ip to len
        }
    }
}
