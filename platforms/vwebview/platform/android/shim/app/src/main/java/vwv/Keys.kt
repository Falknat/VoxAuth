package vwv

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyInfo
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import android.util.Base64
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.spec.ECGenParameterSpec

/**
 * Неизвлекаемые ключи ECDSA P-256 в Android Keystore: StrongBox, если он есть,
 * иначе обычное хранилище. Приватная часть из устройства не выходит; странице
 * достаются открытый ключ и подписи.
 *
 * Форматы — как у WebCrypto: открытый ключ SPKI DER в base64, подпись — сырые
 * 64 байта r‖s в base64url без набивки.
 */
internal object Keys {

    private const val KEYSTORE = "AndroidKeyStore"
    private const val PREFIX = "vwv.key."

    fun publicKey(alias: String): String = try {
        val entry = entry(alias) ?: create(alias)
        if (entry == null) "" else Base64.encodeToString(entry.certificate.publicKey.encoded, Base64.NO_WRAP)
    } catch (e: Exception) {
        Log.warn("ключ $alias недоступен: ${e.message}")
        ""
    }

    /** Где лежит приватная часть: strongbox | tee | software | пусто (ключа нет). */
    fun storage(alias: String): String = try {
        val entry = entry(alias)
        if (entry == null) "" else level(entry.privateKey)
    } catch (e: Exception) {
        ""
    }

    fun sign(alias: String, payload: String): String = try {
        val key = entry(alias)?.privateKey
        if (key == null) {
            ""
        } else {
            val signer = Signature.getInstance("SHA256withECDSA")
            signer.initSign(key)
            signer.update(payload.toByteArray())
            Base64.encodeToString(derToRaw(signer.sign()), Base64.URL_SAFE or Base64.NO_WRAP or Base64.NO_PADDING)
        }
    } catch (e: Exception) {
        Log.warn("подпись ключом $alias не удалась: ${e.message}")
        ""
    }

    private fun entry(alias: String): KeyStore.PrivateKeyEntry? {
        val store = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        return store.getEntry(PREFIX + alias, null) as? KeyStore.PrivateKeyEntry
    }

    private fun create(alias: String): KeyStore.PrivateKeyEntry? {
        val strongBox = Build.VERSION.SDK_INT >= Build.VERSION_CODES.P
        for (useStrongBox in booleanArrayOf(strongBox, false)) {
            try {
                val spec = KeyGenParameterSpec.Builder(PREFIX + alias, KeyProperties.PURPOSE_SIGN)
                    .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                    .setDigests(KeyProperties.DIGEST_SHA256)
                    .setUserAuthenticationRequired(false)
                    .apply { if (useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) setIsStrongBoxBacked(true) }
                    .build()
                val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, KEYSTORE)
                generator.initialize(spec)
                generator.generateKeyPair()
                val entry = entry(alias) ?: return null
                Log.info("ключ $alias создан (${level(entry.privateKey)})")
                return entry
            } catch (e: Exception) {
                if (useStrongBox && isStrongBoxMissing(e)) {
                    Log.warn("StrongBox недоступен — ключ $alias в обычном Keystore")
                    continue
                }
                Log.warn("ключ $alias не создан: ${e.message}")
                return null
            }
        }
        return null
    }

    private fun isStrongBoxMissing(e: Exception): Boolean =
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.P && e is StrongBoxUnavailableException

    private fun level(key: PrivateKey): String = try {
        val info = KeyFactory.getInstance(key.algorithm, KEYSTORE).getKeySpec(key, KeyInfo::class.java)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            when (info.securityLevel) {
                KeyProperties.SECURITY_LEVEL_STRONGBOX -> "strongbox"
                KeyProperties.SECURITY_LEVEL_TRUSTED_ENVIRONMENT -> "tee"
                else -> "software"
            }
        } else {
            @Suppress("DEPRECATION")
            if (info.isInsideSecureHardware) "tee" else "software"
        }
    } catch (e: Exception) {
        "software"
    }

    // DER (0x30 len 0x02 rlen r 0x02 slen s) → r‖s по 32 байта.
    internal fun derToRaw(der: ByteArray): ByteArray {
        var i = 0
        require(der[i++].toInt() == 0x30) { "не DER-последовательность" }
        if (der[i].toInt() and 0xFF == 0x81) i++
        i++
        require(der[i++].toInt() == 0x02) { "нет INTEGER r" }
        val rLen = der[i++].toInt() and 0xFF
        val r = der.copyOfRange(i, i + rLen)
        i += rLen
        require(der[i++].toInt() == 0x02) { "нет INTEGER s" }
        val sLen = der[i++].toInt() and 0xFF
        val s = der.copyOfRange(i, i + sLen)
        val out = ByteArray(64)
        fixed(r, out, 0)
        fixed(s, out, 32)
        return out
    }

    private fun fixed(value: ByteArray, out: ByteArray, offset: Int) {
        val v = if (value.size > 32) value.copyOfRange(value.size - 32, value.size) else value
        System.arraycopy(v, 0, out, offset + (32 - v.size), v.size)
    }
}
