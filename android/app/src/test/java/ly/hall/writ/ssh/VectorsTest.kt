package ly.hall.writ.ssh

import java.io.File
import java.util.Base64
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** The certificates the Go side and the Mac app build too (internal/grantcert/vectors_test.go). */
class VectorsTest {
    @Serializable
    private data class Vector(
        val name: String,
        @SerialName("agent_key") val agentKey: String,
        @SerialName("ca_key") val caKey: String,
        @SerialName("grant_id") val grantId: String,
        val serial: Long,
        val machines: List<String>,
        @SerialName("valid_after") val validAfter: Long,
        @SerialName("valid_before") val validBefore: Long,
        val nonce: String,
        val tbs: String,
        val signature: String,
        val certificate: String,
    )

    @Test
    fun matchesGo() {
        val file = generateSequence(File("").absoluteFile) { it.parentFile }
            .map { File(it, "internal/grantcert/testdata/vectors.json") }
            .first { it.exists() }
        val vectors = Json.decodeFromString<List<Vector>>(file.readText())
        assertTrue(vectors.isNotEmpty())
        val b64 = Base64.getDecoder()
        for (v in vectors) {
            val unsigned = CertBuilder.build(
                SshPublicKey.parse(v.agentKey),
                SshPublicKey.parse(v.caKey),
                CertBuilder.Terms(v.grantId, v.serial, v.machines, v.validAfter, v.validBefore),
                nonce = b64.decode(v.nonce),
            )
            assertArrayEquals(v.name, b64.decode(v.tbs), unsigned.tbs)
            assertEquals(v.name, v.certificate, unsigned.finish(b64.decode(v.signature)))
        }
    }
}
