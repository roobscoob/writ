package ly.hall.writ

import android.util.Log
import android.app.NotificationManager
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.work.ListenableWorker
import androidx.work.testing.TestListenableWorkerBuilder
import ly.hall.writ.notify.PollWorker
import androidx.test.platform.app.InstrumentationRegistry
import java.math.BigInteger
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import kotlinx.coroutines.runBlocking
import ly.hall.writ.data.Api
import ly.hall.writ.data.Prefs
import ly.hall.writ.ssh.CaKey
import ly.hall.writ.ssh.SshReader
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith

/**
 * What can be checked on a real phone without a person: the Keystore CA key,
 * that it refuses to sign unconfirmed, the token's encryption, and pairing
 * against a server. Run with a local server reachable at localhost through
 * adb reverse:
 *
 *   adb shell am instrument -w -e server http://localhost:18081 -e code ABCD-EFGH \
 *     ly.hall.writ.test/androidx.test.runner.AndroidJUnitRunner
 */
@RunWith(AndroidJUnit4::class)
class DeviceTest {
    private val args = InstrumentationRegistry.getArguments()
    private val context = InstrumentationRegistry.getInstrumentation().targetContext

    @Test
    fun caKeyAndPairing() = runBlocking<Unit> {
        val server = args.getString("server")
        val code = args.getString("code")
        assumeTrue("needs -e server and -e code", server != null && code != null)

        val start = System.nanoTime()
        val ca = CaKey.getOrCreate()
        Log.i("writ-test", "CA key ready in ${(System.nanoTime() - start) / 1_000_000} ms")
        val r = SshReader(ca.blob)
        assertEquals("ssh-rsa", String(r.string()))
        r.string() // e
        assertEquals(4096, BigInteger(1, r.string()).bitLength())

        // Per-use authentication: with no confirmation, signing must fail.
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        val sig = Signature.getInstance("SHA512withRSA")
        sig.initSign(ks.getKey("writ-ca", null) as PrivateKey)
        val refused = runCatching { sig.update(ByteArray(16)); sig.sign() }.isFailure
        assertTrue("signed without user confirmation", refused)

        val resp = Api(server!!, null).pair(code!!, ca.authorizedKey(), null)
        val prefs = Prefs(context)
        prefs.savePairing(server, resp.approver, resp.token)
        assertEquals(resp.token, prefs.token)
        val grants = prefs.api().grants(all = true)
        Log.i("writ-test", "paired as ${resp.approver}; ${grants.size} grants: ${grants.map { it.id + ":" + it.state }}")
    }

    /** With the app paired and a grant pending, the poll worker notifies about it once. */
    @Test
    fun pollNotifies() = runBlocking<Unit> {
        val prefs = Prefs(context)
        assumeTrue("needs a paired app (run caKeyAndPairing first)", prefs.paired && args.getString("poll") != null)
        val pending = prefs.api().grants(all = false).filter { it.state == "pending" }
        assumeTrue("needs a pending grant", pending.isNotEmpty())

        val worker = TestListenableWorkerBuilder<PollWorker>(context).build()
        assertEquals(ListenableWorker.Result.success(), worker.doWork())
        val shown = context.getSystemService(NotificationManager::class.java).activeNotifications
        Log.i("writ-test", "notifications: ${shown.map { it.notification.extras.getString("android.title") + " / " + it.notification.extras.getString("android.text") }}")
        assertTrue(shown.any { it.id == pending[0].id.hashCode() })

        // A second run doesn't notify again.
        context.getSystemService(NotificationManager::class.java).cancelAll()
        worker.doWork()
        assertTrue(context.getSystemService(NotificationManager::class.java).activeNotifications.isEmpty())
    }
}
