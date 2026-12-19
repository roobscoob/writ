package ly.hall.writ

import android.content.Context
import android.content.Intent
import android.os.Bundle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.mutableStateOf
import androidx.fragment.app.FragmentActivity
import ly.hall.writ.ui.ApproveSheet
import ly.hall.writ.ui.WritTheme

/**
 * The approval sheet: a small window over whatever is on screen (or the
 * lock screen) with one request and Approve/Deny. It opens from a request's
 * notification, its actions, the full-screen intent, and the app's own
 * Approve/Deny buttons. A FragmentActivity because BiometricPrompt needs one.
 */
class ApproveActivity : FragmentActivity() {
    private val request = mutableStateOf<Pair<String, String>?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setShowWhenLocked(true)
        setTurnScreenOn(true)
        request.value = read(intent)
        setContent {
            WritTheme {
                request.value?.let { (id, mode) ->
                    ApproveSheet(grantId = id, mode = mode, onClose = { finish() })
                }
            }
        }
        if (request.value == null) finish()
    }

    // Another request while the sheet is up: show that one instead.
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        read(intent)?.let { request.value = it }
    }

    private fun read(intent: Intent): Pair<String, String>? {
        val id = intent.getStringExtra(EXTRA_GRANT) ?: return null
        return id to (intent.getStringExtra(EXTRA_MODE) ?: MODE_REVIEW)
    }

    override fun finish() {
        super.finish()
        @Suppress("DEPRECATION")
        overridePendingTransition(0, android.R.anim.fade_out)
    }

    companion object {
        const val EXTRA_GRANT = "grant_id"
        const val EXTRA_MODE = "mode"

        /** Show the request; the user picks. */
        const val MODE_REVIEW = "review"

        /** Go straight to the fingerprint prompt, with the requested terms. */
        const val MODE_APPROVE = "approve"

        /** Go straight to denying. */
        const val MODE_DENY = "deny"

        fun intent(context: Context, grantId: String, mode: String = MODE_REVIEW): Intent =
            Intent(context, ApproveActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                .putExtra(EXTRA_GRANT, grantId)
                .putExtra(EXTRA_MODE, mode)
    }
}
