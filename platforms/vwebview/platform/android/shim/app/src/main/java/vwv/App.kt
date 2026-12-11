package vwv

import android.app.Application
import android.net.Uri
import org.json.JSONObject

/**
 * Состояние, живущее дольше экрана: его читают и окно, и фоновая служба, и
 * приёмник загрузки телефона, у которых экрана нет.
 */
class App : Application() {

    internal lateinit var conf: Conf
        private set

    internal val store: Store by lazy { Store(this) }

    override fun onCreate() {
        super.onCreate()
        conf = Conf.load(this)
        if (conf.native.isNotEmpty()) Native.start(this)
    }

    /** Адрес, который открывает окно: выбранный страницей, иначе vwv.site. */
    internal fun home(): String = store.get(KEY_HOME).orEmpty().ifBlank { conf.site }.trimEnd('/')

    internal fun setHome(url: String) {
        if (url.isBlank()) store.remove(KEY_HOME) else store.set(KEY_HOME, url.trim().trimEnd('/'))
    }

    /** Сведения о приложении и системе — для vwebview.app.info(). */
    internal fun info(): JSONObject = JSONObject()
        .put("platform", "android")
        .put("id", packageName)
        .put("name", packageManager.getApplicationLabel(applicationInfo).toString())
        .put("version", conf.versionName)
        .put("versionCode", conf.versionCode)
        .put("os", "Android")
        .put("osVersion", android.os.Build.VERSION.RELEASE)
        .put("sdk", android.os.Build.VERSION.SDK_INT)
        .put("arch", android.os.Build.SUPPORTED_ABIS.firstOrNull().orEmpty())
        .put("model", android.os.Build.MODEL)
        .put("api", Bridge.VERSION)

    companion object {
        private const val KEY_HOME = "vwv.home"

        /** Окно сейчас перед человеком. */
        @Volatile
        var foreground = false
            internal set

        /** Куда отдавать события странице; ставит окно, пока оно живо. */
        @Volatile
        internal var sink: ((name: String, json: String) -> Unit)? = null

        internal fun emit(name: String, json: String) {
            sink?.invoke(name, json)
        }

        /** scheme://host[:port] — для правил вставки скрипта. */
        internal fun origin(url: String): String {
            val uri = runCatching { Uri.parse(url) }.getOrNull() ?: return ""
            val scheme = uri.scheme ?: return ""
            val authority = uri.encodedAuthority ?: return ""
            return "$scheme://$authority"
        }
    }
}
