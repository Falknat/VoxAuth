package vwv

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.drawable.AdaptiveIconDrawable
import android.net.ConnectivityManager
import android.os.Build
import android.system.OsConstants
import android.util.Base64
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.net.InetAddress
import java.net.InetSocketAddress

/**
 * Установленные приложения — для выбора, что пускать через VPN. Полный список
 * — с возможностью apps (QUERY_ALL_PACKAGES), без неё Android 11+ отдаёт часть.
 */
internal object Apps {

    const val ICON_SIZE = 96

    /**
     * [{ id, name, system, launcher }] — только те, кому разрешена сеть, без самого приложения.
     * launcher — есть значок на рабочем столе: так человек отличает приложения от служб.
     */
    fun list(ctx: Context): JSONArray {
        val pm = ctx.packageManager
        val packages: List<PackageInfo> = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.getInstalledPackages(PackageManager.PackageInfoFlags.of(PackageManager.GET_PERMISSIONS.toLong()))
        } else {
            @Suppress("DEPRECATION")
            pm.getInstalledPackages(PackageManager.GET_PERMISSIONS)
        }
        val home = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
        val launchers = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.queryIntentActivities(home, PackageManager.ResolveInfoFlags.of(0))
        } else {
            @Suppress("DEPRECATION")
            pm.queryIntentActivities(home, 0)
        }.mapTo(HashSet()) { it.activityInfo.packageName }
        val rows = packages.mapNotNull { p ->
            val info = p.applicationInfo ?: return@mapNotNull null
            if (p.packageName == ctx.packageName) return@mapNotNull null
            if (p.requestedPermissions?.contains(Manifest.permission.INTERNET) != true) return@mapNotNull null
            val system = info.flags and ApplicationInfo.FLAG_SYSTEM != 0 &&
                info.flags and ApplicationInfo.FLAG_UPDATED_SYSTEM_APP == 0
            JSONObject()
                .put("id", p.packageName)
                .put("name", pm.getApplicationLabel(info).toString())
                .put("system", system)
                .put("launcher", p.packageName in launchers)
        }.sortedWith(compareBy(String.CASE_INSENSITIVE_ORDER) { it.optString("name") })
        return JSONArray(rows)
    }

    /**
     * Иконка приложения PNG в base64; нет такого — пусто. Адаптивная иконка — квадратом на всю
     * площадь, без маски лаунчера: форму (скругление) задаёт страница, и прозрачных углов между
     * картинкой и её рамкой нет.
     */
    fun icon(ctx: Context, id: String, size: Int): String {
        val px = size.coerceIn(16, 256)
        val drawable = runCatching { ctx.packageManager.getApplicationIcon(id) }.getOrNull() ?: return ""
        val bmp = Bitmap.createBitmap(px, px, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(bmp)
        if (drawable is AdaptiveIconDrawable) {
            // слои — 108 dp, из них видно 72 по центру: шире картинки на четверть с каждой стороны
            val inset = px / 4
            for (layer in listOfNotNull(drawable.background, drawable.foreground)) {
                layer.setBounds(-inset, -inset, px + inset, px + inset)
                layer.draw(canvas)
            }
        } else {
            drawable.setBounds(0, 0, px, px)
            drawable.draw(canvas)
        }
        val out = ByteArrayOutputStream()
        bmp.compress(Bitmap.CompressFormat.PNG, 100, out)
        bmp.recycle()
        return Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP)
    }

    /**
     * Чьё соединение (proto tcp|udp, local и remote — "адрес:порт"): uid и его
     * пакеты. Android 10+, и только пока VPN этого приложения включён — так
     * система отвечает на getConnectionOwnerUid.
     */
    fun owner(ctx: Context, req: JSONObject): Pair<Int, JSONArray> {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) throw ControlError("unsupported")
        val proto = when (req.optString("proto")) {
            "tcp" -> OsConstants.IPPROTO_TCP
            "udp" -> OsConstants.IPPROTO_UDP
            else -> throw ControlError("bad_proto")
        }
        val cm = ctx.getSystemService(ConnectivityManager::class.java) ?: throw ControlError("unsupported")
        val uid = runCatching { cm.getConnectionOwnerUid(proto, address(req.optString("local")), address(req.optString("remote"))) }
            .getOrElse { if (it is SecurityException) throw ControlError("denied") else throw it }
        val packages = if (uid < 0) emptyArray() else ctx.packageManager.getPackagesForUid(uid) ?: emptyArray()
        return uid to JSONArray(packages.toList())
    }

    /** "1.2.3.4:80" или "[::1]:80" — только адрес цифрами, без DNS. */
    private fun address(s: String): InetSocketAddress {
        val at = s.lastIndexOf(':')
        if (at <= 0) throw ControlError("bad_address")
        val host = s.substring(0, at).removePrefix("[").removeSuffix("]")
        val port = s.substring(at + 1).toIntOrNull() ?: throw ControlError("bad_address")
        if (host.isEmpty() || !(host[0].isDigit() || host.contains(':'))) throw ControlError("bad_address")
        return InetSocketAddress(InetAddress.getByName(host), port)
    }
}
