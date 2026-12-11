package vwv

import java.io.File
import kotlin.math.min

/**
 * Нативная программа приложения (meta-data vwv.native): исполняемый файл из
 * lib/<abi>/, который живёт рядом с окном — например локальный сервер, который
 * страница открывает по 127.0.0.1. Запускать можно только из nativeLibraryDir:
 * файлы из папки данных Android 10+ исполнять не даёт.
 *
 * С прокладкой программа говорит через Control (имя канала — в VWV_CONTROL).
 * Упала — перезапуск с растущей паузой. Останавливать её прокладка не умеет и
 * не должна: программа живёт, пока жив процесс приложения, и сама выходит,
 * когда канал закрылся (vwebview/native: Conn.Done).
 */
internal object Native {

    /** Cookie с токеном на адресе vwv.site: её ставит окно, её проверяет программа. */
    const val COOKIE = "vwv_token"

    /**
     * Токен на этот запуск процесса: программа получает его в VWV_TOKEN, окно — cookie. Сервер
     * программы на 127.0.0.1 видят все приложения телефона, а токен — только мы.
     */
    val token: String by lazy {
        val bytes = ByteArray(24)
        java.security.SecureRandom().nextBytes(bytes)
        bytes.joinToString("") { "%02x".format(it) }
    }

    private const val PAUSE_START_MS = 1_000L
    private const val PAUSE_MAX_MS = 60_000L
    // Проработала дольше — считаем, что запуск удался, и паузу сбрасываем.
    private const val STABLE_MS = 30_000L

    @Volatile
    private var started = false

    fun start(app: App) {
        synchronized(this) {
            if (started) return
            started = true
        }
        val file = File(app.applicationInfo.nativeLibraryDir, app.conf.native)
        if (!file.canExecute()) {
            Log.error("программа ${app.conf.native} не найдена в ${file.parent}")
            return
        }
        val control = Control.start(app) ?: return
        Thread({ supervise(app, file, control) }, "vwv-native").apply { isDaemon = true }.start()
    }

    private fun supervise(app: App, file: File, control: String) {
        var pause = PAUSE_START_MS
        while (true) {
            val began = System.currentTimeMillis()
            val code = runCatching { run(app, file, control) }
                .getOrElse {
                    Log.error("программа ${file.name} не запустилась: ${it.message}")
                    -1
                }
            if (System.currentTimeMillis() - began > STABLE_MS) pause = PAUSE_START_MS
            Log.warn("программа ${file.name} завершилась (код $code) — перезапуск через ${pause / 1000} с")
            Thread.sleep(pause)
            pause = min(pause * 2, PAUSE_MAX_MS)
        }
    }

    private fun run(app: App, file: File, control: String): Int {
        val builder = ProcessBuilder(file.absolutePath)
            .directory(app.filesDir)
            .redirectErrorStream(true)
        builder.environment().apply {
            put("VWV_CONTROL", control)
            put("VWV_TOKEN", token)
            put("VWV_DATA", app.filesDir.absolutePath)
            put("VWV_CACHE", app.cacheDir.absolutePath)
            put("VWV_PACKAGE", app.packageName)
            put("VWV_VERSION", app.conf.versionName)
            put("HOME", app.filesDir.absolutePath)
            put("TMPDIR", app.cacheDir.absolutePath)
        }
        val proc = builder.start()
        proc.outputStream.close()
        // Вывод программы — в журнал прокладки: другого у неё на телефоне нет.
        proc.inputStream.bufferedReader().useLines { lines -> lines.forEach { Log.info("${file.name}: $it") } }
        return proc.waitFor()
    }
}
