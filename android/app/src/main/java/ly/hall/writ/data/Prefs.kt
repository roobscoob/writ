package ly.hall.writ.data

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.security.KeyStore
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * The pairing (server URL, approver name, bearer token) and which grants
 * have been notified. The token is encrypted with a Keystore AES key, so a
 * copy of the app's files alone doesn't yield it.
 */
class Prefs(context: Context) {
    private val prefs = context.getSharedPreferences("writ", Context.MODE_PRIVATE)

    val serverUrl: String? get() = prefs.getString("server_url", null)
    val approver: String? get() = prefs.getString("approver", null)
    val token: String? get() = prefs.getString("token", null)?.let(::decrypt)
    val paired: Boolean get() = serverUrl != null && prefs.contains("token")

    fun savePairing(serverUrl: String, approver: String, token: String) {
        prefs.edit()
            .putString("server_url", serverUrl)
            .putString("approver", approver)
            .putString("token", encrypt(token))
            .commit()
    }

    fun clear() {
        prefs.edit().clear().apply()
    }

    fun api(): Api = Api(serverUrl ?: error("not paired"), token)

    /** The user closed the "show requests full screen" banner. */
    var fullScreenBannerDismissed: Boolean
        get() = prefs.getBoolean("full_screen_banner_dismissed", false)
        set(v) {
            prefs.edit().putBoolean("full_screen_banner_dismissed", v).apply()
        }

    /**
     * Given the grants pending now, returns those not yet notified and
     * records them. Forgets grants no longer pending, so the set stays small.
     */
    fun newlyNotified(pendingIds: Collection<String>): List<String> {
        val seen = prefs.getStringSet("notified", emptySet())!!
        val fresh = pendingIds.filter { it !in seen }
        prefs.edit().putStringSet("notified", pendingIds.toSet()).apply()
        return fresh
    }

    fun markNotified(id: String) {
        val seen = prefs.getStringSet("notified", emptySet())!!
        prefs.edit().putStringSet("notified", seen + id).apply()
    }

    private fun key(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(PREFS_KEY, null) as SecretKey?)?.let { return it }
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").run {
            init(
                KeyGenParameterSpec.Builder(PREFS_KEY, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                    .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                    .setKeySize(256)
                    .build(),
            )
            generateKey()
        }
    }

    private fun encrypt(plain: String): String {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key()) }
        val enc = Base64.getEncoder()
        return enc.encodeToString(cipher.iv) + ":" + enc.encodeToString(cipher.doFinal(plain.toByteArray()))
    }

    private fun decrypt(stored: String): String? = runCatching {
        val (iv, ct) = stored.split(":").map { Base64.getDecoder().decode(it) }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding").apply {
            init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv))
        }
        String(cipher.doFinal(ct))
    }.getOrNull()

    private companion object {
        const val PREFS_KEY = "writ-prefs"
    }
}
