package vwv

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Хранилище ключ–значение приложения.
 *
 * Обычное — настройки и курсоры. Защищённое — то, что нельзя держать открытым
 * текстом (токены): значения шифруются AES-GCM ключом Android Keystore, который
 * из процесса не извлекается. Ключ пропал (сброс, перенос на другое устройство)
 * — значение просто считается отсутствующим.
 */
internal class Store(context: Context) {

    private val plain = context.getSharedPreferences("vwv.store", Context.MODE_PRIVATE)
    private val sealed = context.getSharedPreferences("vwv.secure", Context.MODE_PRIVATE)

    fun get(key: String): String? = plain.getString(key, null)

    fun set(key: String, value: String): Boolean {
        plain.edit().putString(key, value).apply()
        return true
    }

    fun remove(key: String) {
        plain.edit().remove(key).apply()
    }

    @Synchronized
    fun secret(key: String): String? {
        val raw = sealed.getString(key, null) ?: return null
        return try {
            decrypt(raw)
        } catch (e: Exception) {
            Log.warn("защищённое значение $key не расшифровалось: ${e.message}")
            sealed.edit().remove(key).apply()
            null
        }
    }

    @Synchronized
    /** sync — дождаться диска: значение, которое нельзя потерять (токен после ротации). */
    fun setSecret(key: String, value: String, sync: Boolean = false): Boolean = try {
        val edit = sealed.edit().putString(key, encrypt(value))
        if (sync) edit.commit() else {
            edit.apply()
            true
        }
    } catch (e: Exception) {
        Log.error("защищённое значение $key не сохранено: ${e.message}")
        false
    }

    @Synchronized
    fun removeSecret(key: String) {
        sealed.edit().remove(key).apply()
    }

    private fun key(): SecretKey {
        val store = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        (store.getEntry(ALIAS, null) as? KeyStore.SecretKeyEntry)?.let { return it.secretKey }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE)
        generator.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                // Читается и фоновой службой, когда подтверждать личность некому.
                .setUserAuthenticationRequired(false)
                .build(),
        )
        return generator.generateKey()
    }

    private fun encrypt(text: String): String {
        val cipher = Cipher.getInstance(TRANSFORM)
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val body = cipher.doFinal(text.toByteArray())
        return Base64.encodeToString(cipher.iv + body, Base64.NO_WRAP)
    }

    private fun decrypt(raw: String): String {
        val bytes = Base64.decode(raw, Base64.NO_WRAP)
        val cipher = Cipher.getInstance(TRANSFORM)
        cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(TAG_BITS, bytes, 0, IV_BYTES))
        return String(cipher.doFinal(bytes, IV_BYTES, bytes.size - IV_BYTES))
    }

    private companion object {
        const val KEYSTORE = "AndroidKeyStore"
        const val ALIAS = "vwv.secure"
        const val TRANSFORM = "AES/GCM/NoPadding"
        const val IV_BYTES = 12
        const val TAG_BITS = 128
    }
}
