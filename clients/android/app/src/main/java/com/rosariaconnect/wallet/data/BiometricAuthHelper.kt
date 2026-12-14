package com.rosariaconnect.wallet.data

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Hardware-backed AndroidKeyStore + BiometricPrompt helper for encrypting and unlocking
 * the wallet passphrase without storing plaintext secrets.
 */
class BiometricAuthHelper(private val ctx: Context) {

    companion object {
        private const val KEY_ALIAS = "rosaria_biometric_key"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"
        private const val PREFS = "rosaria_bio_prefs"
        private const val KEY_CIPHER = "enc_pass"
        private const val KEY_IV = "enc_iv"
    }

    private val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    fun isAvailable(): Boolean {
        val bm = BiometricManager.from(ctx)
        return bm.canAuthenticate(BiometricManager.Authenticators.BIOMETRIC_STRONG) ==
            BiometricManager.BIOMETRIC_SUCCESS
    }

    fun isEnabled(): Boolean =
        prefs.getString(KEY_CIPHER, null) != null && prefs.getString(KEY_IV, null) != null

    fun disable() {
        prefs.edit().clear().apply()
        try {
            val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            if (ks.containsAlias(KEY_ALIAS)) ks.deleteEntry(KEY_ALIAS)
        } catch (_: Throwable) {
        }
    }

    fun enable(
        activity: FragmentActivity,
        passphrase: String,
        onSuccess: () -> Unit,
        onError: (String) -> Unit
    ) {
        try {
            val key = getOrCreateKey()
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.ENCRYPT_MODE, key)

            val prompt = BiometricPrompt(
                activity,
                ContextCompat.getMainExecutor(activity),
                object : BiometricPrompt.AuthenticationCallback() {
                    override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                        try {
                            val authedCipher = result.cryptoObject?.cipher ?: error("Missing cipher")
                            val encrypted = authedCipher.doFinal(passphrase.toByteArray(Charsets.UTF_8))
                            prefs.edit()
                                .putString(KEY_CIPHER, Base64.encodeToString(encrypted, Base64.NO_WRAP))
                                .putString(KEY_IV, Base64.encodeToString(authedCipher.iv, Base64.NO_WRAP))
                                .apply()
                            onSuccess()
                        } catch (t: Throwable) {
                            onError(t.message ?: "Failed to encrypt passphrase")
                        }
                    }

                    override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                        onError(errString.toString())
                    }
                }
            )
            val info = BiometricPrompt.PromptInfo.Builder()
                .setTitle("Enable Biometric Unlock")
                .setSubtitle("Authenticate to protect your RosariaConnect wallet")
                .setNegativeButtonText("Cancel")
                .build()
            prompt.authenticate(info, BiometricPrompt.CryptoObject(cipher))
        } catch (t: Throwable) {
            onError(t.message ?: "Biometric setup failed")
        }
    }

    fun authenticateAndDecrypt(
        activity: FragmentActivity,
        onPassphrase: (String) -> Unit,
        onError: (String) -> Unit
    ) {
        val encB64 = prefs.getString(KEY_CIPHER, null)
        val ivB64 = prefs.getString(KEY_IV, null)
        if (encB64 == null || ivB64 == null) {
            onError("Biometric unlock is not configured")
            return
        }
        try {
            val key = getOrCreateKey()
            val iv = Base64.decode(ivB64, Base64.NO_WRAP)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, iv))

            val prompt = BiometricPrompt(
                activity,
                ContextCompat.getMainExecutor(activity),
                object : BiometricPrompt.AuthenticationCallback() {
                    override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                        try {
                            val authedCipher = result.cryptoObject?.cipher ?: error("Missing cipher")
                            val plain = authedCipher.doFinal(Base64.decode(encB64, Base64.NO_WRAP))
                            onPassphrase(String(plain, Charsets.UTF_8))
                        } catch (t: Throwable) {
                            onError(t.message ?: "Biometric decryption failed")
                        }
                    }

                    override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                        onError(errString.toString())
                    }
                }
            )
            val info = BiometricPrompt.PromptInfo.Builder()
                .setTitle("Unlock RosariaConnect")
                .setSubtitle("Use biometrics to unlock your wallet")
                .setNegativeButtonText("Use Passphrase")
                .build()
            prompt.authenticate(info, BiometricPrompt.CryptoObject(cipher))
        } catch (t: Throwable) {
            onError(t.message ?: "Biometric unlock failed")
        }
    }

    private fun getOrCreateKey(): SecretKey {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        (ks.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }

        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        val spec = KeyGenParameterSpec.Builder(
            KEY_ALIAS,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .setUserAuthenticationRequired(true)
            .build()
        gen.init(spec)
        return gen.generateKey()
    }
}
