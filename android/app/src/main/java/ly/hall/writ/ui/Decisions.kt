package ly.hall.writ.ui

import android.app.KeyguardManager
import androidx.fragment.app.FragmentActivity
import java.time.Duration
import java.time.Instant
import kotlin.coroutines.resume
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import ly.hall.writ.data.Grant
import ly.hall.writ.data.Prefs
import ly.hall.writ.data.parseTime
import ly.hall.writ.ssh.CaKey
import ly.hall.writ.ssh.CertBuilder
import ly.hall.writ.ssh.SigningCancelled
import ly.hall.writ.ssh.SshPublicKey

/** How far the agent may extend access without asking: the certificate's lifetime. */
val EXTENSION_CEILING: Duration = Duration.ofDays(7)

/** What a quick approval grants when the requested end has already passed. */
val FALLBACK_LEASE: Duration = Duration.ofHours(1)

/**
 * The end a quick approval uses: the requested one, or [FALLBACK_LEASE] from
 * now if that has passed (or is under a minute away). The flag says which.
 */
fun requestedLease(g: Grant, now: Instant = Instant.now()): Pair<Instant, Boolean> {
    val requested = parseTime(g.requestedExpiresAt)
    return if (requested != null && requested.isAfter(now.plusSeconds(60))) requested to false
    else now.plus(FALLBACK_LEASE) to true
}

/**
 * Builds the certificate, has the user confirm with a fingerprint or device
 * credential, signs it on the phone, and sends it. The certificate runs to
 * the extension ceiling; the server ends access at the lease, which the
 * agent may extend up to the ceiling.
 */
suspend fun approveGrant(
    prefs: Prefs,
    activity: FragmentActivity,
    g: Grant,
    machines: List<String>,
    until: Instant,
): Grant {
    val now = Instant.now()
    val ceiling = now.plus(EXTENSION_CEILING)
    val lease = if (until.isAfter(ceiling)) ceiling else until
    val unsigned = withContext(Dispatchers.Default) {
        CertBuilder.build(
            agentKey = SshPublicKey.parse(g.publicKey),
            caKey = CaKey.publicKey(),
            terms = CertBuilder.Terms(
                grantId = g.id,
                serial = g.serial,
                machines = machines,
                validAfter = now.epochSecond - CertBuilder.BACKDATE_SECONDS,
                validBefore = ceiling.epochSecond,
            ),
        )
    }
    val signature = CaKey.sign(
        activity,
        title = "Approve ${g.agent}'s request",
        subtitle = "${machinesLabel(CertBuilder.normalizeMachines(machines))} until ${lease.short()}, extendable to ${ceiling.short()}",
        data = unsigned.tbs,
    )
    return prefs.api().approve(g.id, unsigned.finish(signature), lease)
}

/**
 * Asks the system to dismiss the keyguard, so the fingerprint prompt isn't
 * shown over the lock screen. Returns once it's gone; throws
 * [SigningCancelled] if the user backs out.
 */
suspend fun dismissKeyguard(activity: FragmentActivity) {
    val km = activity.getSystemService(KeyguardManager::class.java)
    if (!km.isKeyguardLocked) return
    val ok = suspendCancellableCoroutine { cont ->
        km.requestDismissKeyguard(activity, object : KeyguardManager.KeyguardDismissCallback() {
            override fun onDismissSucceeded() = cont.resume(true)
            override fun onDismissCancelled() = cont.resume(false)
            override fun onDismissError() = cont.resume(false)
        })
    }
    if (!ok) throw SigningCancelled("Unlock to approve")
}
