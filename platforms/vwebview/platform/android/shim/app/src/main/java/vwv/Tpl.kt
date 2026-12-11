package vwv

import org.json.JSONArray
import org.json.JSONObject

/**
 * Шаблоны настроек сокета и уведомлений.
 *
 * Прокладка не знает, что за приложение над ней, поэтому всё, что она делает
 * без страницы (подключается в фоне, рисует уведомления), описано данными:
 * страница отдаёт их один раз (vwebview.socket.configure), а прокладка хранит.
 *
 * Значение — строка с подстановками {{имя}} или массив таких строк. Из массива
 * берётся первая строка, у которой все подстановки непустые; пустыми считаются
 * отсутствующее значение, "", "0", "false" и null. Так записывается «ссылка на
 * чат, если он есть, иначе адрес из события, иначе корень».
 *
 * Имена подстановок:
 * - поле события по пути через точку: title, payload.chat_id;
 * - secure:K, store:K — значения хранилищ;
 * - home, home:ws — адрес приложения (во втором http заменён на ws);
 * - app:name, app:version, app:versionCode, app:id.
 */
internal class Tpl(private val app: App, private val root: JSONObject?) {

    /** escape — значения экранируются под строку JSON (для кадров сокета). */
    fun render(spec: Any?, escape: Boolean = false): String = when (spec) {
        null, JSONObject.NULL -> ""
        is JSONArray -> {
            var out = ""
            for (i in 0 until spec.length()) {
                val r = one(spec.optString(i), escape)
                if (r != null) {
                    out = r
                    break
                }
            }
            out
        }
        else -> one(spec.toString(), escape).orEmpty()
    }

    private fun one(text: String, escape: Boolean): String? {
        val out = StringBuilder()
        var at = 0
        while (true) {
            val open = text.indexOf("{{", at)
            val close = if (open < 0) -1 else text.indexOf("}}", open + 2)
            if (close < 0) {
                out.append(text, at, text.length)
                break
            }
            out.append(text, at, open)
            val value = value(text.substring(open + 2, close).trim())
            if (empty(value)) return null
            out.append(if (escape) quote(value!!) else value)
            at = close + 2
        }
        return out.toString()
    }

    private fun value(name: String): String? = when {
        name.startsWith("secure:") -> app.store.secret(name.removePrefix("secure:"))
        name.startsWith("store:") -> app.store.get(name.removePrefix("store:"))
        name == "home" -> app.home()
        name == "home:ws" -> app.home().replaceFirst("http", "ws")
        name == "app:name" -> app.packageManager.getApplicationLabel(app.applicationInfo).toString()
        name == "app:version" -> app.conf.versionName
        name == "app:versionCode" -> app.conf.versionCode.toString()
        name == "app:id" -> app.packageName
        else -> path(root, name)
    }

    companion object {
        fun empty(v: String?) = v == null || v.isEmpty() || v == "0" || v == "false" || v == "null"

        private fun quote(v: String): String = JSONObject.quote(v).let { it.substring(1, it.length - 1) }

        /** Значение по пути a.b.c строкой; null — нет такого поля. */
        fun path(obj: JSONObject?, name: String): String? {
            var cur: Any? = obj ?: return null
            for (part in name.split('.')) {
                cur = (cur as? JSONObject)?.opt(part) ?: return null
            }
            return when (val v = cur) {
                null, JSONObject.NULL -> null
                is Double -> if (v % 1.0 == 0.0) v.toLong().toString() else v.toString()
                else -> v.toString()
            }
        }

        fun child(obj: JSONObject, name: String): JSONObject? {
            if (name.isEmpty()) return obj
            var cur: JSONObject = obj
            for (part in name.split('.')) cur = cur.optJSONObject(part) ?: return null
            return cur
        }

        /**
         * Подходит ли объект под правило: каждое поле правила — значение или
         * массив допустимых значений; сравнение строковое. Пустое правило
         * подходит всему.
         */
        fun match(rule: JSONObject?, obj: JSONObject?): Boolean {
            if (rule == null) return true
            for (key in rule.keys()) {
                val actual = path(obj, key).orEmpty()
                val want = rule.opt(key)
                val ok = if (want is JSONArray) {
                    (0 until want.length()).any { want.optString(it) == actual }
                } else {
                    want?.toString() == actual
                }
                if (!ok) return false
            }
            return true
        }
    }
}
