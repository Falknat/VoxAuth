package vwv

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Person
import android.content.Context
import android.content.Intent
import android.content.pm.ShortcutInfo
import android.content.pm.ShortcutManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Paint
import android.graphics.Shader
import android.graphics.drawable.Icon
import android.media.AudioAttributes
import android.media.RingtoneManager
import android.os.Build
import android.util.LruCache
import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/**
 * Системные уведомления по описанию.
 *
 * Описание (spec) — объект с полями:
 * - tag — ключ: уведомление с тем же ключом заменяет предыдущее;
 * - channel — канал (заводятся через vwebview.socket.configure / notify.channels);
 * - title, text, icon (адрес картинки, относительный — от адреса приложения);
 * - target — куда вести по нажатию (путь от адреса приложения или полный адрес);
 * - category — категория системы (msg, social, err, …);
 * - conversation — { key, person, group, self }: стиль переписки с лицом
 *   собеседника и ярлыком беседы; строки одной беседы копятся в одном уведомлении.
 */
internal object Notify {

    const val ID_SERVICE = 1
    private const val ID = 2
    private const val MAX_LINES = 6

    private val cache = LruCache<String, Bitmap>(32)
    private val threads = HashMap<String, MutableList<Notification.MessagingStyle.Message>>()

    private fun manager(ctx: Context) = ctx.getSystemService(NotificationManager::class.java)

    fun allowed(ctx: Context): Boolean = manager(ctx)?.areNotificationsEnabled() ?: false

    /** Каналы: [{ id, name, importance: high|default|low|min, description }]. */
    fun channels(ctx: Context, list: JSONArray?) {
        val manager = manager(ctx) ?: return
        list ?: return
        val out = ArrayList<NotificationChannel>()
        for (i in 0 until list.length()) {
            val c = list.optJSONObject(i) ?: continue
            val id = c.optString("id")
            if (id.isBlank()) continue
            out.add(channel(id, c.optString("name").ifBlank { id }, importance(c.optString("importance")), c.optString("description")))
        }
        runCatching { manager.createNotificationChannels(out) }
            .onFailure { Log.warn("каналы уведомлений не заведены: ${it.message}") }
    }

    private fun importance(name: String) = when (name) {
        "min" -> NotificationManager.IMPORTANCE_MIN
        "low" -> NotificationManager.IMPORTANCE_LOW
        "default" -> NotificationManager.IMPORTANCE_DEFAULT
        else -> NotificationManager.IMPORTANCE_HIGH
    }

    // У канала без явных звука и вибрации всплывающей плашки не будет даже при
    // высокой важности.
    private fun channel(id: String, name: String, importance: Int, description: String) =
        NotificationChannel(id, name, importance).apply {
            if (description.isNotBlank()) this.description = description
            if (importance < NotificationManager.IMPORTANCE_HIGH) return@apply
            enableVibration(true)
            setShowBadge(true)
            lockscreenVisibility = Notification.VISIBILITY_PRIVATE
            setSound(
                RingtoneManager.getDefaultUri(RingtoneManager.TYPE_NOTIFICATION),
                AudioAttributes.Builder()
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                    .setUsage(AudioAttributes.USAGE_NOTIFICATION)
                    .build(),
            )
        }

    private fun ensure(ctx: Context, manager: NotificationManager, id: String, importance: Int) {
        if (manager.getNotificationChannel(id) != null) return
        manager.createNotificationChannel(channel(id, label(ctx), importance, ""))
    }

    private fun label(ctx: Context) = ctx.packageManager.getApplicationLabel(ctx.applicationInfo).toString()

    /** Монохромный значок из ресурсов приложения, иначе его иконка. */
    private fun smallIcon(ctx: Context): Int {
        val id = ctx.resources.getIdentifier("ic_notification", "drawable", ctx.packageName)
        return if (id != 0) id else ctx.applicationInfo.icon
    }

    /** Показать уведомление. Зовётся не из главного потока: картинка качается на месте. */
    fun show(ctx: Context, spec: JSONObject, home: String): Boolean {
        val manager = manager(ctx) ?: return false
        val channel = spec.optString("channel").ifBlank { "main" }
        ensure(ctx, manager, channel, NotificationManager.IMPORTANCE_HIGH)

        val title = spec.optString("title").ifBlank { label(ctx) }
        val text = spec.optString("text")
        val tag = spec.optString("tag").ifBlank { "vwv" }
        val target = spec.optString("target").ifBlank { "/" }
        val face = avatar(spec.optString("icon"), home)

        val builder = Notification.Builder(ctx, channel)
            .setContentTitle(title)
            .setContentText(text)
            .setSmallIcon(smallIcon(ctx))
            .setAutoCancel(true)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
            .setCategory(spec.optString("category").ifBlank { Notification.CATEGORY_SOCIAL })
            .setContentIntent(open(ctx, target, tag))

        val conv = spec.optJSONObject("conversation")
        if (conv != null && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            val key = conv.optString("key").ifBlank { tag }
            val name = conv.optString("person").ifBlank { title }
            val group = conv.optBoolean("group")
            val icon = face?.let { Icon.createWithBitmap(it) }
            val person = Person.Builder().setName(name).setKey(key).apply { icon?.let { setIcon(it) } }.build()

            // Ярлык беседы: по нему система признаёт уведомление перепиской и
            // рисует лицо собеседника вместо значка программы.
            shortcut(ctx, key, person, name, icon, target, tag)
            builder.setShortcutId(key)
            builder.setCategory(Notification.CATEGORY_MESSAGE)

            val lines = synchronized(threads) {
                val list = threads.getOrPut(key) { mutableListOf() }
                list.add(Notification.MessagingStyle.Message(text, System.currentTimeMillis(), person))
                while (list.size > MAX_LINES) list.removeAt(0)
                list.toList()
            }
            // Имя «себя» обязано быть непустым — на пустом система падает.
            val self = Person.Builder().setName(conv.optString("self").ifBlank { "Me" }).setKey("self").build()
            val style = Notification.MessagingStyle(self)
                .setGroupConversation(group)
                .setConversationTitle(if (group) title else null)
            lines.forEach { style.addMessage(it) }
            builder.setStyle(style)
        } else {
            builder.setStyle(Notification.BigTextStyle().bigText(text))
            face?.let { builder.setLargeIcon(it) }
        }

        return runCatching {
            manager.notify(tag, ID, builder.build())
            true
        }.getOrElse {
            Log.error("уведомление не показано: ${it.message}")
            false
        }
    }

    fun cancel(ctx: Context, tag: String) {
        manager(ctx)?.cancel(tag, ID)
        synchronized(threads) { threads.remove(tag) }
    }

    fun clear(ctx: Context) {
        manager(ctx)?.activeNotifications?.forEach { if (it.id == ID) manager(ctx)?.cancel(it.tag, ID) }
        clearHistory()
    }

    /** Показанное увидено: следующее уведомление беседы начнётся с чистого листа. */
    fun clearHistory() {
        synchronized(threads) { threads.clear() }
    }

    /** Несъёмная строка службы: { channel, title, text }. */
    fun service(ctx: Context, spec: JSONObject?): Notification {
        val manager = manager(ctx)
        val channel = spec?.optString("channel").orEmpty().ifBlank { "service" }
        if (manager != null) ensure(ctx, manager, channel, NotificationManager.IMPORTANCE_MIN)
        return Notification.Builder(ctx, channel)
            .setContentTitle(spec?.optString("title").orEmpty().ifBlank { label(ctx) })
            .setContentText(spec?.optString("text").orEmpty())
            .setSmallIcon(smallIcon(ctx))
            .setOngoing(true)
            .setShowWhen(false)
            .setCategory(Notification.CATEGORY_SERVICE)
            .setContentIntent(open(ctx, "", ""))
            .build()
    }

    private fun shortcut(ctx: Context, key: String, person: Person, name: String, icon: Icon?, target: String, tag: String) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return
        val manager = ctx.getSystemService(ShortcutManager::class.java) ?: return
        val intent = Intent(ctx, Main::class.java)
            .setAction(Intent.ACTION_VIEW)
            .putExtra(Main.EXTRA_TARGET, target)
            .putExtra(Main.EXTRA_TAG, tag)
        val info = ShortcutInfo.Builder(ctx, key)
            .setShortLabel(name.ifBlank { label(ctx) })
            .setLongLived(true)
            .setPerson(person)
            .setIntent(intent)
            .apply { icon?.let { setIcon(it) } }
            .build()
        runCatching { manager.pushDynamicShortcut(info) }
            .onFailure { Log.warn("ярлык беседы не заведён: ${it.message}") }
    }

    private fun open(ctx: Context, target: String, tag: String): PendingIntent {
        val intent = Intent(ctx, Main::class.java).apply {
            action = Intent.ACTION_VIEW
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP
            if (target.isNotEmpty()) putExtra(Main.EXTRA_TARGET, target)
            if (tag.isNotEmpty()) putExtra(Main.EXTRA_TAG, tag)
        }
        return PendingIntent.getActivity(
            ctx,
            (target + "\n" + tag).hashCode(),
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
    }

    /** Картинка кружком; не скачалась — null: уведомление важнее картинки. */
    private fun avatar(icon: String, home: String): Bitmap? {
        if (icon.isBlank()) return null
        val url = if (icon.startsWith("/")) home.trimEnd('/') + icon else icon
        cache[url]?.let { return it }
        val bytes = runCatching {
            val conn = URL(url).openConnection() as HttpURLConnection
            conn.connectTimeout = 8000
            conn.readTimeout = 8000
            try {
                if (conn.responseCode !in 200..299) null else conn.inputStream.use { it.readBytes() }
            } finally {
                conn.disconnect()
            }
        }.getOrElse {
            Log.warn("картинка уведомления не скачалась: ${it.message}")
            null
        } ?: return null
        val source = BitmapFactory.decodeByteArray(bytes, 0, bytes.size) ?: return null
        val round = circle(source)
        cache.put(url, round)
        return round
    }

    private fun circle(source: Bitmap): Bitmap {
        val size = minOf(source.width, source.height)
        val square = Bitmap.createBitmap(source, (source.width - size) / 2, (source.height - size) / 2, size, size)
        val out = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
        val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            shader = BitmapShader(square, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP)
        }
        val r = size / 2f
        Canvas(out).drawCircle(r, r, r, paint)
        return out
    }
}
