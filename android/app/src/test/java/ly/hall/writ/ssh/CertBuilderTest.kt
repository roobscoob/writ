package ly.hall.writ.ssh

import java.io.File
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.interfaces.RSAPublicKey
import java.util.Base64
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class CertBuilderTest {
    private fun rsa4096() = KeyPairGenerator.getInstance("RSA").apply { initialize(4096) }.generateKeyPair()

    @Test
    fun buildsAndSigns() {
        val ca = rsa4096()
        val agent = rsa4096()
        val caKey = SshPublicKey.rsa(ca.public as RSAPublicKey)
        val agentKey = SshPublicKey.rsa(agent.public as RSAPublicKey)
        val now = System.currentTimeMillis() / 1000

        val unsigned = CertBuilder.build(
            agentKey,
            caKey,
            CertBuilder.Terms(
                grantId = "abcdefghij23",
                serial = 7,
                machines = listOf("lights-pi", "kokuzo", "kokuzo"),
                validAfter = now - CertBuilder.BACKDATE_SECONDS,
                validBefore = now + 3600,
            ),
        )
        val sig = Signature.getInstance("SHA512withRSA").run {
            initSign(ca.private)
            update(unsigned.tbs)
            sign()
        }
        val line = unsigned.finish(sig)
        assertTrue(line.startsWith("ssh-rsa-cert-v01@openssh.com "))
        assertTrue(line.endsWith(" writ:abcdefghij23"))

        // Read it back field by field.
        val r = SshReader(Base64.getDecoder().decode(line.split(" ")[1]))
        assertEquals("ssh-rsa-cert-v01@openssh.com", String(r.string()))
        assertEquals(32, r.string().size) // nonce
        r.string(); r.string() // e, n
        r.u32(); r.u32() // serial (u64)
        assertEquals(1L, r.u32()) // user cert
        assertEquals("abcdefghij23", String(r.string()))
        assertEquals("agent", String(SshReader(r.string()).string()))
        r.u32(); r.u32(); r.u32(); r.u32() // validity
        val crit = SshReader(r.string())
        assertEquals("machines@writ", String(crit.string()))
        assertEquals("kokuzo,lights-pi", String(SshReader(crit.string()).string()))
        assertEquals(0, r.string().size) // extensions
        assertEquals(0, r.string().size) // reserved
        assertArrayEquals(caKey.blob, r.string())
        val sigBlob = SshReader(r.string())
        assertEquals("rsa-sha2-512", String(sigBlob.string()))
        assertEquals(512, sigBlob.string().size)

        // Leave the certificate and CA key for the Go cross-check, if asked.
        System.getenv("WRIT_CERT_OUT")?.let { dir ->
            File(dir, "cert.txt").writeText(line + "\n")
            File(dir, "ca.pub").writeText(caKey.authorizedKey() + "\n")
        }
    }

    @Test
    fun parsesAuthorizedKeys() {
        val key = SshPublicKey.rsa(rsa4096().public as RSAPublicKey)
        val parsed = SshPublicKey.parse(key.authorizedKey() + " writ")
        assertEquals("ssh-rsa", parsed.type)
        assertArrayEquals(key.blob, parsed.blob)
    }

    @Test(expected = IllegalArgumentException::class)
    fun refusesStarWithOthers() {
        CertBuilder.normalizeMachines(listOf("*", "kokuzo"))
    }
}
