package vwv

import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Color
import android.os.Build
import android.os.Bundle

/**
 * Настройки приложения. Прокладка общая для всех приложений, поэтому всё, чем
 * они отличаются, приходит снаружи: meta-data манифеста (её пишет vwebview/apk)
 * и файлы в assets/vwv/.
 *
 * - vwv.site    — адрес, который открывает окно;
 * - vwv.health  — путь проверки сервера перед загрузкой (пусто — без проверки);
 * - vwv.ready   — "page": заставка ждёт vwebview.app.ready(), иначе — загрузки;
 * - vwv.ua      — метка в User-Agent: "<метка>/<версия>";
 * - vwv.color   — фон окна и заставки, #rrggbb;
 * - vwv.accent  — цвет индикатора на заставке, #rrggbb;
 * - vwv.native  — имя исполняемого файла из lib/<abi>/ (libapp.so), который
 *   запускается вместе с приложением (Native); пусто — своей программы нет;
 * - assets/vwv/app.js      — скрипт приложения, ставится в страницу после моста;
 * - assets/vwv/splash.html — заставка на время подключения.
 */
internal class Conf(
    val site: String,
    val health: String,
    val waitReady: Boolean,
    val userAgent: String,
    val color: Int,
    val accent: Int,
    val splashColor: Int,
    val script: String,
    val splash: Boolean,
    val native: String,
    val versionName: String,
    val versionCode: Long,
) {
    companion object {
        const val SCRIPT = "vwv/app.js"
        const val SPLASH = "vwv/splash.html"

        fun load(ctx: Context): Conf {
            val meta = runCatching {
                @Suppress("DEPRECATION")
                ctx.packageManager.getApplicationInfo(ctx.packageName, PackageManager.GET_META_DATA).metaData
            }.getOrNull() ?: Bundle()
            fun str(key: String) = meta.getString(key).orEmpty()
            fun color(key: String, fallback: Int) = runCatching { Color.parseColor(str(key)) }.getOrDefault(fallback)

            val info = runCatching { ctx.packageManager.getPackageInfo(ctx.packageName, 0) }.getOrNull()
            val code = when {
                info == null -> 0L
                Build.VERSION.SDK_INT >= Build.VERSION_CODES.P -> info.longVersionCode
                else -> @Suppress("DEPRECATION") info.versionCode.toLong()
            }

            return Conf(
                site = str("vwv.site").trimEnd('/'),
                health = str("vwv.health"),
                waitReady = str("vwv.ready") == "page",
                userAgent = str("vwv.ua"),
                color = color("vwv.color", Color.BLACK),
                accent = color("vwv.accent", Color.WHITE),
                splashColor = if (str("vwv.splash").isEmpty()) 0 else color("vwv.splash", 0),
                script = asset(ctx, SCRIPT),
                splash = asset(ctx, SPLASH).isNotEmpty(),
                native = str("vwv.native"),
                versionName = info?.versionName.orEmpty(),
                versionCode = code,
            )
        }

        private fun asset(ctx: Context, path: String): String =
            runCatching { ctx.assets.open(path).use { String(it.readBytes()) } }.getOrDefault("")
    }
}
