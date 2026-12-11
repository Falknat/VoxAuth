package vwv

import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.OpenableColumns
import android.util.Base64
import java.io.File
import java.io.FileNotFoundException

/**
 * Приём файла из страницы кусками base64 во временный файл: мост передаёт
 * только строки, а держать вложение целиком в памяти вторым экземпляром нельзя.
 * Дальше файл либо пишется туда, куда укажет человек («сохранить как»), либо
 * отдаётся системному установщику.
 */
internal class Files(private val context: Context) {

    private val pending = HashMap<String, File>()
    private var seq = 0

    @Synchronized
    fun begin(): String = runCatching {
        val dir = File(context.cacheDir, OUTGOING).apply { mkdirs() }
        val token = "f${++seq}"
        val file = File(dir, "$token.part")
        file.delete()
        file.createNewFile()
        pending[token] = file
        token
    }.getOrElse {
        Log.error("не завести временный файл: ${it.message}")
        ""
    }

    @Synchronized
    fun append(token: String, base64: String): Boolean {
        val file = pending[token] ?: return false
        return runCatching {
            file.appendBytes(Base64.decode(base64, Base64.DEFAULT))
            true
        }.getOrElse {
            Log.error("не дописать временный файл: ${it.message}")
            drop(token)
            false
        }
    }

    @Synchronized
    fun finish(token: String, target: Uri): Boolean {
        val file = pending.remove(token) ?: return false
        return runCatching {
            context.contentResolver.openOutputStream(target).use { out ->
                requireNotNull(out) { "поток не открылся" }
                file.inputStream().use { it.copyTo(out) }
            }
            true
        }.getOrElse {
            Log.error("не записать $target: ${it.message}")
            false
        }.also { file.delete() }
    }

    @Synchronized
    fun drop(token: String) {
        pending.remove(token)?.delete()
    }

    @Synchronized
    fun take(token: String): File? = pending.remove(token)

    /** Обрывки прошлых передач и отработавшая сборка обновления. */
    fun sweep() {
        runCatching { File(context.cacheDir, OUTGOING).deleteRecursively() }
        runCatching { File(context.cacheDir, UPDATE).deleteRecursively() }
    }

    companion object {
        private const val OUTGOING = "vwv-outgoing"
        const val UPDATE = "vwv-update"
        const val APK = "update.apk"
    }
}

/**
 * Content-адрес сборки обновления для системного установщика: путь к файлу из
 * чужого процесса не читается. Отдаёт ровно один файл и только на чтение.
 */
class Provider : ContentProvider() {

    override fun onCreate(): Boolean = true

    private fun file(uri: Uri): File {
        if (uri.lastPathSegment != Files.APK) throw FileNotFoundException(uri.toString())
        val f = File(File(context!!.cacheDir, Files.UPDATE), Files.APK)
        if (!f.exists()) throw FileNotFoundException(uri.toString())
        return f
    }

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        if (mode != "r") throw SecurityException("только чтение")
        return ParcelFileDescriptor.open(file(uri), ParcelFileDescriptor.MODE_READ_ONLY)
    }

    override fun getType(uri: Uri): String = MIME_APK

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?, args: Array<out String>?, sort: String?): Cursor {
        val f = file(uri)
        val cols = projection ?: arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
        val cursor = MatrixCursor(cols)
        cursor.addRow(cols.map { if (it == OpenableColumns.SIZE) f.length() else f.name }.toTypedArray<Any>())
        return cursor
    }

    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun delete(uri: Uri, selection: String?, args: Array<out String>?): Int = 0
    override fun update(uri: Uri, values: ContentValues?, selection: String?, args: Array<out String>?): Int = 0

    companion object {
        const val MIME_APK = "application/vnd.android.package-archive"

        fun uri(ctx: Context): Uri = Uri.parse("content://${ctx.packageName}.vwv.files/${Files.APK}")
    }
}
