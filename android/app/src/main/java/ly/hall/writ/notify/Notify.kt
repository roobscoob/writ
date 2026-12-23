package ly.hall.writ.notify

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.app.RemoteInput
import androidx.core.content.ContextCompat
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import com.google.firebase.FirebaseApp
import com.google.firebase.messaging.FirebaseMessaging
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.tasks.await
import ly.hall.writ.ApproveActivity
import ly.hall.writ.BuildConfig
import ly.hall.writ.MainActivity
import ly.hall.writ.R
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.parseTime
import ly.hall.writ.ui.machinesLabel
import ly.hall.writ.ui.short

object Notify {
    // A new channel: once made, a channel's importance and alerts can't be
    // changed from the app.
    const val CHANNEL = "requests-waiting"
    private const val OLD_CHANNELS = "requests"
    const val EXTRA_GRANT = "grant_id"
    const val KEY_DENY_REASON = "deny_reason"
    private const val TAG = "writ"

    // Informational: an agent changed access it already had.
    const val CHANGES_CHANNEL = "access-changes"

    // Notifications are told apart by tag, the grant ID, and by ID: a request
    // waiting on you, or a change to one already approved.
    private const val ID = 1
    private const val CHANGE_ID = 2
    private const val FAILED_ID = 3

    fun createChannel(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java)
        nm.deleteNotificationChannel(OLD_CHANNELS)
        val channel = NotificationChannel(CHANNEL, "Agents waiting on you", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "An agent is blocked until you approve or deny its request for SSH access"
            enableVibration(true)
            vibrationPattern = longArrayOf(0, 300, 150, 300, 150, 600)
            enableLights(true)
            lockscreenVisibility = Notification.VISIBILITY_PRIVATE
            // Only takes effect if you also let the channel override Do Not
            // Disturb in the system settings.
            setBypassDnd(true)
        }
        nm.createNotificationChannel(channel)
        nm.createNotificationChannel(
            NotificationChannel(CHANGES_CHANNEL, "Access changes", NotificationManager.IMPORTANCE_DEFAULT).apply {
                description = "An agent extended its access, or another of your devices decided a request"
            },
        )
    }

    /**
     * Shows a pending request, pinned until it's decided: tapping it opens the
     * request without clearing it. alert makes it sound and vibrate; updates
     * to one already shown don't.
     */
    fun show(context: Context, g: Grant, alert: Boolean) {
        val until = parseTime(g.requestedExpiresAt)?.short()
        post(
            context, g.id,
            title = "${g.agent} is waiting on you",
            text = g.name,
            detail = "${g.name}\n${machinesLabel(g.requestedMachines)}" + (until?.let { ", until $it" } ?: ""),
            since = parseTime(g.createdAt)?.toEpochMilli(),
            alert = alert,
        )
    }

    /** As show, for a push whose grant couldn't be fetched. */
    fun showUnfetched(context: Context, grantId: String, title: String, text: String) =
        post(context, grantId, title, text, text, since = null, alert = true)

    private fun post(context: Context, grantId: String, title: String, text: String, detail: String, since: Long?, alert: Boolean) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) !=
            PackageManager.PERMISSION_GRANTED
        ) return
        val review = sheet(context, grantId, ApproveActivity.MODE_REVIEW)
        val approve = sheet(context, grantId, ApproveActivity.MODE_APPROVE)
        // Deny right from the notification, with an optional reason typed in.
        val denyIntent = Intent(context, DenyReceiver::class.java).putExtra(EXTRA_GRANT, grantId)
        val deny = PendingIntent.getBroadcast(
            context, requestCode(grantId, 3), denyIntent,
            PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val denyAction = NotificationCompat.Action.Builder(0, "Deny", deny)
            .addRemoteInput(RemoteInput.Builder(KEY_DENY_REASON).setLabel("Reason (optional)").build())
            .setAllowGeneratedReplies(false)
            .setSemanticAction(NotificationCompat.Action.SEMANTIC_ACTION_NONE)
            .build()
        val hidden = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("An agent is waiting on you")
            .setContentText("Unlock to review its request for SSH access")
            .build()
        val builder = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(detail))
            .setCategory(NotificationCompat.CATEGORY_REMINDER)
            .setPriority(NotificationCompat.PRIORITY_MAX)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(hidden)
            .setOngoing(true)
            .setAutoCancel(false)
            .setOnlyAlertOnce(!alert)
            .setContentIntent(review)
            .addAction(0, "Approve", approve)
            .addAction(denyAction)
            .addAction(0, "Review", review)
        // Over the lock screen or a sleeping phone, the sheet itself comes up.
        // Only on the first post: re-posting (each sync) mustn't relaunch it.
        if (alert) builder.setFullScreenIntent(review, true)
        if (since != null) {
            // Counts up from the request: how long the agent has been waiting.
            builder.setWhen(since).setShowWhen(true).setUsesChronometer(true)
        }
        NotificationManagerCompat.from(context).notify(grantId, ID, builder.build())
    }

    private fun requestCode(grantId: String, action: Int) = grantId.hashCode() * 31 + action

    /** Opens the approval sheet for a grant, in mode. */
    fun sheet(context: Context, grantId: String, mode: String): PendingIntent {
        val code = when (mode) {
            ApproveActivity.MODE_APPROVE -> 1
            ApproveActivity.MODE_DENY -> 2
            else -> 0
        }
        return PendingIntent.getActivity(
            context, requestCode(grantId, code), ApproveActivity.intent(context, grantId, mode),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
    }

    /** A deny from the notification didn't go through; tapping opens the sheet to try again. */
    fun denyFailed(context: Context, grantId: String, error: String) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) !=
            PackageManager.PERMISSION_GRANTED
        ) return
        val notification = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Couldn't deny the request")
            .setContentText("$error. Tap to try again.")
            .setCategory(NotificationCompat.CATEGORY_ERROR)
            .setAutoCancel(true)
            .setContentIntent(sheet(context, grantId, ApproveActivity.MODE_DENY))
            .build()
        NotificationManagerCompat.from(context).notify(grantId, FAILED_ID, notification)
    }

    /** Whether writ may put the sheet over other apps ("Display over other apps"). */
    fun canPopUp(context: Context): Boolean = android.provider.Settings.canDrawOverlays(context)

    /**
     * Brings the sheet up for a new request over whatever is on screen, if
     * the user allowed writ to display over other apps (which also lets it
     * start the sheet from the background). Otherwise the notification is
     * the heads-up, and on a locked phone its full-screen intent.
     */
    fun popUp(context: Context, grantId: String) {
        if (!canPopUp(context)) return
        runCatching { context.startActivity(ApproveActivity.intent(context, grantId, ApproveActivity.MODE_REVIEW)) }
            .onFailure { Log.w(TAG, "couldn't pop the sheet up", it) }
    }

    /** Whether the system lets the sheet come up full screen (Android 14+ asks the user). */
    fun canUseFullScreen(context: Context): Boolean =
        android.os.Build.VERSION.SDK_INT < 34 ||
            context.getSystemService(NotificationManager::class.java).canUseFullScreenIntent()

    fun cancel(context: Context, grantId: String) = NotificationManagerCompat.from(context).cancel(grantId, ID)

    /** Tells the user an agent extended an approved grant; tapping opens it, where Revoke is. */
    fun extended(context: Context, g: Grant) {
        val machines = machinesLabel(g.machines ?: g.requestedMachines)
        val until = parseTime(g.expiresAt)?.short()
        postChange(context, g.id, "${g.agent} extended access", if (until != null) "$machines until $until" else machines)
    }

    /** As extended, for a push whose grant couldn't be fetched. */
    fun extendedUnfetched(context: Context, grantId: String, title: String, text: String) =
        postChange(context, grantId, title, text)

    /**
     * Another device decided a request: stops asking about it here, and says
     * what was decided. g is null if it couldn't be fetched.
     */
    fun decided(context: Context, grantId: String, g: Grant?) {
        cancel(context, grantId)
        if (g == null) {
            postChange(context, grantId, "Request decided", "Another of your devices decided an access request.")
            return
        }
        val machines = machinesLabel(g.machines ?: g.requestedMachines)
        val by = (if (g.state == "revoked") g.revokedBy else g.approver) ?: "another device"
        val title = when (g.state) {
            "active" -> "Approved on $by"
            "denied" -> "Denied on $by"
            "revoked" -> "Revoked on $by"
            else -> "Decided on $by"
        }
        val until = if (g.state == "active") parseTime(g.expiresAt)?.short() else null
        postChange(context, grantId, title, "${g.name}\n$machines" + (until?.let { " until $it" } ?: ""))
    }

    private fun postChange(context: Context, grantId: String, title: String, text: String) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) !=
            PackageManager.PERMISSION_GRANTED
        ) return
        val intent = Intent(context, MainActivity::class.java)
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .putExtra(EXTRA_GRANT, grantId)
        val open = PendingIntent.getActivity(
            context, grantId.hashCode() + CHANGE_ID, intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val notification = NotificationCompat.Builder(context, CHANGES_CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(text))
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setAutoCancel(true)
            .setContentIntent(open)
            .build()
        NotificationManagerCompat.from(context).notify(grantId, CHANGE_ID, notification)
    }

    /**
     * Makes the notifications match the requests: every pending one shown
     * (alerting for ones not seen before), every other one cleared. grants
     * must include every pending grant.
     */
    fun sync(context: Context, grants: List<Grant>) {
        val pending = grants.filter { it.state == "pending" }
        val fresh = Prefs(context).newlyNotified(pending.map { it.id }).toSet()
        for (g in pending) show(context, g, alert = g.id in fresh)
        // A request not seen before: put it in front of the user. (Ones
        // that came by push were popped up then.)
        pending.firstOrNull { it.id in fresh }?.let { popUp(context, it.id) }
        val ids = pending.map { it.id }.toSet()
        val nm = context.getSystemService(NotificationManager::class.java)
        for (n in nm.activeNotifications) {
            // Only waiting-request notifications; change notices clear themselves.
            if (n.id == ID && n.tag != null && n.tag !in ids) nm.cancel(n.tag, n.id)
        }
    }

    /** Polling, as a backstop for push (or instead of it, without Firebase). */
    fun schedulePolling(context: Context) {
        WorkManager.getInstance(context).enqueueUniquePeriodicWork(
            "poll",
            ExistingPeriodicWorkPolicy.KEEP,
            PeriodicWorkRequestBuilder<PollWorker>(15, TimeUnit.MINUTES).build(),
        )
    }

    fun firebaseReady(context: Context): Boolean =
        BuildConfig.HAS_FIREBASE && FirebaseApp.getApps(context).isNotEmpty()

    suspend fun pushToken(context: Context): String? =
        if (!firebaseReady(context)) null
        else runCatching { FirebaseMessaging.getInstance().token.await() }
            .onFailure { Log.w(TAG, "no FCM token", it) }
            .getOrNull()

    /** Sends the current FCM token to the server, if there's one and we're paired. */
    fun registerPushToken(context: Context) {
        val prefs = Prefs(context)
        if (!prefs.paired || !firebaseReady(context)) return
        CoroutineScope(Dispatchers.IO).launch {
            val token = pushToken(context) ?: return@launch
            runCatching { prefs.api().setPushToken(token) }.onFailure { Log.w(TAG, "push token upload failed", it) }
        }
    }
}

class PollWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    override suspend fun doWork(): Result {
        val prefs = Prefs(applicationContext)
        if (!prefs.paired) return Result.success()
        val open = runCatching { prefs.api().grants(all = false) }.getOrElse { return Result.retry() }
        Notify.sync(applicationContext, open)
        return Result.success()
    }
}

class PushService : FirebaseMessagingService() {
    override fun onNewToken(token: String) {
        val prefs = Prefs(this)
        if (!prefs.paired) return
        CoroutineScope(Dispatchers.IO).launch {
            runCatching { prefs.api().setPushToken(token) }
        }
    }

    override fun onMessageReceived(message: RemoteMessage) {
        val data = message.data
        val id = data["grant_id"] ?: return
        val prefs = Prefs(this)
        if (data["type"] == "grant_extended") {
            val g = runBlocking { withTimeoutOrNull(10_000) { runCatching { prefs.api().grant(id) }.getOrNull() } }
            if (g != null) {
                Notify.extended(this, g)
            } else {
                Notify.extendedUnfetched(this, id, data["title"] ?: "Access extended", data["body"] ?: "Open writ to see the change.")
            }
            return
        }
        if (data["type"] == "grant_decided") {
            val g = runBlocking { withTimeoutOrNull(10_000) { runCatching { prefs.api().grant(id) }.getOrNull() } }
            Notify.decided(this, id, g)
            return
        }
        if (data["type"] != "grant_requested") return
        prefs.markNotified(id)
        // The push carries only the ID; the details come over the tailnet.
        val g = runBlocking { withTimeoutOrNull(10_000) { runCatching { prefs.api().grant(id) }.getOrNull() } }
        if (g != null) {
            if (g.state == "pending") {
                Notify.show(this, g, alert = true)
                Notify.popUp(this, g.id)
            }
        } else {
            Notify.showUnfetched(this, id, data["title"] ?: "An agent is waiting on you", data["body"] ?: "Open writ to review it.")
        }
    }
}
