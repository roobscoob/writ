package ly.hall.writ.ssh

import java.security.SecureRandom
import java.util.Base64

/**
 * Builds a writ certificate exactly as the Go side's grantcert.New and
 * x/crypto's Certificate.Marshal do (see internal/grantcert), so the server
 * and the outposts accept it. Change one and you change the other.
 */
object CertBuilder {
    const val PRINCIPAL = "agent"
    const val MACHINES_OPTION = "machines@writ"
    const val ALL_MACHINES = "*"
    const val BACKDATE_SECONDS = 5 * 60L
    const val SIGNATURE_FORMAT = "rsa-sha2-512"

    private val certTypes = mapOf(
        "ssh-rsa" to "ssh-rsa-cert-v01@openssh.com",
        "ecdsa-sha2-nistp384" to "ecdsa-sha2-nistp384-cert-v01@openssh.com",
        "ecdsa-sha2-nistp521" to "ecdsa-sha2-nistp521-cert-v01@openssh.com",
    )

    data class Terms(
        val grantId: String,
        val serial: Long,
        val machines: List<String>,
        val validAfter: Long, // unix seconds
        val validBefore: Long,
    )

    /** The part of a certificate that gets signed. */
    class Unsigned(val certType: String, val grantId: String, val tbs: ByteArray) {
        /** Appends the signature and returns the authorized_keys line. */
        fun finish(signature: ByteArray): String {
            val sigBlob = SshWriter().string(SIGNATURE_FORMAT).string(signature).bytes()
            val cert = SshWriter().raw(tbs).string(sigBlob).bytes()
            return "$certType ${Base64.getEncoder().encodeToString(cert)} writ:$grantId"
        }
    }

    /** Sorts and dedupes machines; "*" must stand alone. */
    fun normalizeMachines(machines: Collection<String>): List<String> {
        require(machines.isNotEmpty()) { "no machines" }
        if (ALL_MACHINES in machines) {
            require(machines.size == 1) { "\"*\" must be the only machine" }
            return listOf(ALL_MACHINES)
        }
        return machines.toSortedSet().toList()
    }

    fun build(
        agentKey: SshPublicKey,
        caKey: SshPublicKey,
        terms: Terms,
        nonce: ByteArray = ByteArray(32).also { SecureRandom().nextBytes(it) },
    ): Unsigned {
        val certType = certTypes[agentKey.type]
            ?: throw IllegalArgumentException("unsupported key type ${agentKey.type}")
        val machines = normalizeMachines(terms.machines)

        val keyFields = SshReader(agentKey.blob).run { string(); rest() }
        val principals = SshWriter().string(PRINCIPAL).bytes()
        // Critical options: name, then the value wrapped in its own string.
        val critical = SshWriter()
            .string(MACHINES_OPTION)
            .string(SshWriter().string(machines.joinToString(",")).bytes())
            .bytes()

        val tbs = SshWriter()
            .string(certType)
            .string(nonce)
            .raw(keyFields)
            .u64(terms.serial)
            .u32(1) // user certificate
            .string(terms.grantId)
            .string(principals)
            .u64(terms.validAfter)
            .u64(terms.validBefore)
            .string(critical)
            .string(ByteArray(0)) // extensions: none
            .string(ByteArray(0)) // reserved
            .string(caKey.blob)
            .bytes()
        return Unsigned(certType, terms.grantId, tbs)
    }
}
