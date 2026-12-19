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
    private const val TAG = "writ"

    // Notifications are told apart by tag, the grant ID; the ID is constant.
    private const val ID = 1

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
        val intent = Intent(context, MainActivity::class.java)
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .putExtra(EXTRA_GRANT, grantId)
        val open = PendingIntent.getActivity(
            context, grantId.hashCode(), intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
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
            .setContentIntent(open)
            .addAction(0, "Review", open)
        if (since != null) {
            // Counts up from the request: how long the agent has been waiting.
            builder.setWhen(since).setShowWhen(true).setUsesChronometer(true)
        }
        NotificationManagerCompat.from(context).notify(grantId, ID, builder.build())
    }

    fun cancel(context: Context, grantId: String) = NotificationManagerCompat.from(context).cancel(grantId, ID)

    /**
     * Makes the notifications match the requests: every pending one shown
     * (alerting for ones not seen before), every other one cleared. grants
     * must include every pending grant.
     */
    fun sync(context: Context, grants: List<Grant>) {
        val pending = grants.filter { it.state == "pending" }
        val fresh = Prefs(context).newlyNotified(pending.map { it.id }).toSet()
        for (g in pending) show(context, g, alert = g.id in fresh)
        val ids = pending.map { it.id }.toSet()
        val nm = context.getSystemService(NotificationManager::class.java)
        for (n in nm.activeNotifications) {
            if (n.tag != null && n.tag !in ids) nm.cancel(n.tag, n.id)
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
        if (data["type"] != "grant_requested") return
        val id = data["grant_id"] ?: return
        val prefs = Prefs(this)
        prefs.markNotified(id)
        // The push carries only the ID; the details come over the tailnet.
        val g = runBlocking { withTimeoutOrNull(10_000) { runCatching { prefs.api().grant(id) }.getOrNull() } }
        if (g != null) {
            if (g.state == "pending") Notify.show(this, g, alert = true)
        } else {
            Notify.showUnfetched(this, id, data["title"] ?: "An agent is waiting on you", data["body"] ?: "Open writ to review it.")
        }
    }
}
