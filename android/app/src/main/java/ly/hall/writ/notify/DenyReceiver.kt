package ly.hall.writ.notify

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import androidx.core.app.RemoteInput
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeout
import ly.hall.writ.data.Prefs

/**
 * Deny from the notification itself, with the optional reason typed into
 * it: no app, no fingerprint (denying only takes access away).
 */
class DenyReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = intent.getStringExtra(Notify.EXTRA_GRANT) ?: return
        val reason = RemoteInput.getResultsFromIntent(intent)?.getCharSequence(Notify.KEY_DENY_REASON)?.toString()?.trim().orEmpty()
        val pending = goAsync()
        val app = context.applicationContext
        CoroutineScope(Dispatchers.IO).launch {
            try {
                withTimeout(9_000) { Prefs(app).api().deny(id, reason) }
                Notify.cancel(app, id)
            } catch (e: Exception) {
                Log.w("writ", "deny from notification failed", e)
                // Clear the spinner, and say what happened: tapping opens the sheet.
                Notify.cancel(app, id)
                Notify.denyFailed(app, id, e.message ?: e.toString())
            } finally {
                pending.finish()
            }
        }
    }
}
