package ly.hall.writ.notify

import android.Manifest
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
import kotlinx.coroutines.tasks.await
import ly.hall.writ.BuildConfig
import ly.hall.writ.MainActivity
import ly.hall.writ.R
import ly.hall.writ.data.Prefs

object Notify {
    const val CHANNEL = "requests"
    const val EXTRA_GRANT = "grant_id"
    private const val TAG = "writ"

    fun createChannel(context: Context) {
        val channel = NotificationChannel(CHANNEL, "Access requests", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "An agent is asking for SSH access"
        }
        context.getSystemService(NotificationManager::class.java).createNotificationChannel(channel)
    }

    fun grantRequested(context: Context, grantId: String, title: String, body: String) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) !=
            PackageManager.PERMISSION_GRANTED
        ) return
        val intent = Intent(context, MainActivity::class.java)
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .putExtra(EXTRA_GRANT, grantId)
        val pending = PendingIntent.getActivity(
            context, grantId.hashCode(), intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val notification = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(body))
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setAutoCancel(true)
            .setContentIntent(pending)
            .build()
        NotificationManagerCompat.from(context).notify(grantId.hashCode(), notification)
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
        val pending = runCatching { prefs.api().grants(all = false) }.getOrElse { return Result.retry() }
            .filter { it.state == "pending" }
        val fresh = prefs.newlyNotified(pending.map { it.id }).toSet()
        for (g in pending.filter { it.id in fresh }) {
            Notify.grantRequested(applicationContext, g.id, "${g.agent} wants SSH access", g.name)
        }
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
        Prefs(this).markNotified(id)
        Notify.grantRequested(
            this, id,
            data["title"] ?: "SSH access requested",
            data["body"] ?: "Open writ to review it.",
        )
    }
}
