package vwv

import android.app.Activity
import android.content.Context
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.Build
import android.os.CancellationSignal
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import android.util.Base64
import org.json.JSONObject
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.Signature
import java.security.spec.ECGenParameterSpec

/**
 * Ключ входа по биометрии: ECDSA P-256 в Keystore, подписать которым можно только
 * после отпечатка (BiometricPrompt с CryptoObject). Добавили новый палец — ключ
 * погас (setInvalidatedByBiometricEnrollment), его заводят заново после входа
 * паролем. Форматы — как у Keys: SPKI DER base64, подпись r‖s base64url.
 *
 * Только Android 10+ (BiometricManager); ниже — kind() пуст, и страница кнопку
 * не показывает. Ответы — JSON: {public}/{signature} или {error}, где error —
 * canceled | locked | unavailable | gone | failed.
 */
internal object Bio {

    private const val KEYSTORE = "AndroidKeyStore"
    private const val PREFIX = "vwv.bio."

    /** "fingerprint", если сильная биометрия настроена; иначе пусто. */
    fun kind(ctx: Context): String {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return ""
        val bm = ctx.getSystemService(BiometricManager::class.java) ?: return ""
        val status = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            bm.canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_STRONG)
        } else {
            @Suppress("DEPRECATION") bm.canAuthenticate()
        }
        return if (status == BiometricManager.BIOMETRIC_SUCCESS) "fingerprint" else ""
    }

    /** Заводит ключ заново (прежний стирается) и отдаёт открытую часть. */
    fun enable(ctx: Context, alias: String): String {
        if (kind(ctx).isEmpty()) return err("unavailable")
        remove(alias)
        val strongBox = Build.VERSION.SDK_INT >= Build.VERSION_CODES.P
        for (useStrongBox in booleanArrayOf(strongBox, false)) {
            try {
                val spec = KeyGenParameterSpec.Builder(PREFIX + alias, KeyProperties.PURPOSE_SIGN)
                    .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                    .setDigests(KeyProperties.DIGEST_SHA256)
                    .setUserAuthenticationRequired(true)
                    .setInvalidatedByBiometricEnrollment(true)
                    .apply {
                        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                            setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
                        }
                        if (useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) setIsStrongBoxBacked(true)
                    }
                    .build()
                val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, KEYSTORE)
                generator.initialize(spec)
                val pair = generator.generateKeyPair()
                return JSONObject().put("public", Base64.encodeToString(pair.public.encoded, Base64.NO_WRAP)).toString()
            } catch (e: Exception) {
                if (useStrongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P && e is StrongBoxUnavailableException) continue
                Log.warn("ключ входа $alias не создан: ${e.message}")
                return err("failed")
            }
        }
        return err("failed")
    }

    fun remove(alias: String) {
        try {
            KeyStore.getInstance(KEYSTORE).apply { load(null) }.deleteEntry(PREFIX + alias)
        } catch (e: Exception) {
            Log.warn("ключ входа $alias не удалён: ${e.message}")
        }
    }

    /**
     * Окно отпечатка и подпись message. Только из главного потока; ответ — в done
     * (тоже в главном потоке).
     */
    fun sign(activity: Activity, alias: String, message: String, title: String, cancel: String, done: (String) -> Unit) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q || kind(activity).isEmpty()) return done(err("unavailable"))
        val key = try {
            (KeyStore.getInstance(KEYSTORE).apply { load(null) }.getEntry(PREFIX + alias, null) as? KeyStore.PrivateKeyEntry)?.privateKey
        } catch (e: Exception) {
            null
        } ?: return done(err("gone"))

        val signer = Signature.getInstance("SHA256withECDSA")
        try {
            signer.initSign(key)
        } catch (e: KeyPermanentlyInvalidatedException) {
            return done(err("gone"))
        } catch (e: Exception) {
            Log.warn("ключ входа $alias не готов к подписи: ${e.message}")
            return done(err("failed"))
        }

        val executor = activity.mainExecutor
        val prompt = BiometricPrompt.Builder(activity)
            .setTitle(title)
            .setNegativeButton(cancel, executor) { _, _ -> done(err("canceled")) }
            .apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                    setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
                }
            }
            .build()

        var answered = false
        val reply = { json: String -> if (!answered) { answered = true; done(json) } }
        prompt.authenticate(BiometricPrompt.CryptoObject(signer), CancellationSignal(), executor,
            object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                    try {
                        val s = result.cryptoObject?.signature ?: return reply(err("failed"))
                        s.update(message.toByteArray())
                        val raw = Keys.derToRaw(s.sign())
                        reply(JSONObject().put("signature",
                            Base64.encodeToString(raw, Base64.URL_SAFE or Base64.NO_WRAP or Base64.NO_PADDING)).toString())
                    } catch (e: Exception) {
                        Log.warn("подпись ключом входа не удалась: ${e.message}")
                        reply(err("failed"))
                    }
                }

                override fun onAuthenticationError(code: Int, text: CharSequence?) {
                    reply(err(when (code) {
                        BiometricPrompt.BIOMETRIC_ERROR_USER_CANCELED,
                        BiometricPrompt.BIOMETRIC_ERROR_CANCELED,
                        BiometricPrompt.BIOMETRIC_ERROR_TIMEOUT -> "canceled"
                        BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT,
                        BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT_PERMANENT -> "locked"
                        BiometricPrompt.BIOMETRIC_ERROR_NO_BIOMETRICS,
                        BiometricPrompt.BIOMETRIC_ERROR_HW_NOT_PRESENT,
                        BiometricPrompt.BIOMETRIC_ERROR_HW_UNAVAILABLE -> "unavailable"
                        else -> "failed"
                    }))
                }
            })
    }

    private fun err(code: String) = JSONObject().put("error", code).toString()
}
