package ly.hall.writ.ssh

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_STRONG
import androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.interfaces.RSAPublicKey
import java.security.spec.RSAKeyGenParameterSpec
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlinx.coroutines.suspendCancellableCoroutine

/**
 * The approver's CA key: RSA-4096 in the Android Keystore, usable only for
 * one signature per biometric or device-credential check. It never leaves
 * the phone; the server only ever sees the public half.
 */
object CaKey {
    private const val ALIAS = "writ-ca"

    private fun keyStore() = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    fun exists(): Boolean = keyStore().containsAlias(ALIAS)

    /** Returns the CA public key, generating the key pair first if needed. RSA-4096 generation takes a while. */
    fun getOrCreate(): SshPublicKey {
        val ks = keyStore()
        if (!ks.containsAlias(ALIAS)) {
            val gen = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_RSA, "AndroidKeyStore")
            gen.initialize(
                KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_SIGN)
                    .setAlgorithmParameterSpec(RSAKeyGenParameterSpec(4096, RSAKeyGenParameterSpec.F4))
                    .setDigests(KeyProperties.DIGEST_SHA512)
                    .setSignaturePaddings(KeyProperties.SIGNATURE_PADDING_RSA_PKCS1)
                    .setUserAuthenticationRequired(true)
                    .setUserAuthenticationParameters(
                        0,
                        KeyProperties.AUTH_BIOMETRIC_STRONG or KeyProperties.AUTH_DEVICE_CREDENTIAL,
                    )
                    // The device credential can sign anyway, so a newly
                    // enrolled fingerprint is no extra risk.
                    .setInvalidatedByBiometricEnrollment(false)
                    .build(),
            )
            gen.generateKeyPair()
        }
        return SshPublicKey.rsa(ks.getCertificate(ALIAS).publicKey as RSAPublicKey)
    }

    fun publicKey(): SshPublicKey =
        SshPublicKey.rsa(keyStore().getCertificate(ALIAS).publicKey as RSAPublicKey)

    fun delete() {
        keyStore().deleteEntry(ALIAS)
    }

    /**
     * Signs data with the CA key after the user confirms with a fingerprint,
     * face or device credential. Returns the raw PKCS#1 v1.5 SHA-512
     * signature.
     */
    suspend fun sign(activity: FragmentActivity, title: String, subtitle: String, data: ByteArray): ByteArray {
        val signature = Signature.getInstance("SHA512withRSA")
        signature.initSign(keyStore().getKey(ALIAS, null) as PrivateKey)

        return suspendCancellableCoroutine { cont ->
            val prompt = BiometricPrompt(
                activity,
                ContextCompat.getMainExecutor(activity),
                object : BiometricPrompt.AuthenticationCallback() {
                    override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                        try {
                            val sig = result.cryptoObject!!.signature!!
                            sig.update(data)
                            cont.resume(sig.sign())
                        } catch (e: Exception) {
                            cont.resumeWithException(e)
                        }
                    }

                    override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                        cont.resumeWithException(SigningCancelled(errString.toString()))
                    }
                },
            )
            prompt.authenticate(
                BiometricPrompt.PromptInfo.Builder()
                    .setTitle(title)
                    .setSubtitle(subtitle)
                    .setAllowedAuthenticators(BIOMETRIC_STRONG or DEVICE_CREDENTIAL)
                    .setConfirmationRequired(true)
                    .build(),
                BiometricPrompt.CryptoObject(signature),
            )
            cont.invokeOnCancellation { prompt.cancelAuthentication() }
        }
    }
}

class SigningCancelled(message: String) : Exception(message)
