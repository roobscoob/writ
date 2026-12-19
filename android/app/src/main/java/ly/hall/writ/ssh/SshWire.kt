package ly.hall.writ.ssh

import java.io.ByteArrayOutputStream
import java.math.BigInteger
import java.security.interfaces.RSAPublicKey
import java.util.Base64

/** Writes the SSH wire encoding (RFC 4251 §5). */
class SshWriter {
    private val out = ByteArrayOutputStream()

    fun u32(v: Long): SshWriter {
        for (shift in intArrayOf(24, 16, 8, 0)) out.write(((v ushr shift) and 0xff).toInt())
        return this
    }

    fun u64(v: Long): SshWriter {
        for (shift in 56 downTo 0 step 8) out.write(((v ushr shift) and 0xff).toInt())
        return this
    }

    fun string(b: ByteArray): SshWriter {
        u32(b.size.toLong())
        out.write(b)
        return this
    }

    fun string(s: String): SshWriter = string(s.toByteArray(Charsets.UTF_8))

    fun mpint(v: BigInteger): SshWriter {
        require(v.signum() >= 0) { "negative mpint" }
        // BigInteger's two's-complement bytes are exactly an SSH mpint for
        // non-negative values, except that zero is the empty string.
        return string(if (v.signum() == 0) ByteArray(0) else v.toByteArray())
    }

    fun raw(b: ByteArray): SshWriter {
        out.write(b)
        return this
    }

    fun bytes(): ByteArray = out.toByteArray()
}

/** Reads the SSH wire encoding. */
class SshReader(private val b: ByteArray) {
    var pos = 0
        private set

    fun u32(): Long {
        require(pos + 4 <= b.size) { "truncated" }
        var v = 0L
        repeat(4) { v = (v shl 8) or (b[pos++].toLong() and 0xff) }
        return v
    }

    fun string(): ByteArray {
        val n = u32().toInt()
        require(n >= 0 && pos + n <= b.size) { "truncated" }
        return b.copyOfRange(pos, pos + n).also { pos += n }
    }

    fun rest(): ByteArray = b.copyOfRange(pos, b.size).also { pos = b.size }
}

/** An OpenSSH public key: its algorithm name and wire blob. */
class SshPublicKey(val type: String, val blob: ByteArray) {
    /** The authorized_keys form, without a comment. */
    fun authorizedKey(): String = "$type ${Base64.getEncoder().encodeToString(blob)}"

    companion object {
        /** Parses "type base64 [comment]". */
        fun parse(line: String): SshPublicKey {
            val parts = line.trim().split(Regex("\\s+"))
            require(parts.size >= 2) { "not an OpenSSH public key" }
            val blob = Base64.getDecoder().decode(parts[1])
            val type = String(SshReader(blob).string(), Charsets.UTF_8)
            require(type == parts[0]) { "key type $type doesn't match ${parts[0]}" }
            return SshPublicKey(type, blob)
        }

        fun rsa(key: RSAPublicKey): SshPublicKey =
            SshPublicKey(
                "ssh-rsa",
                SshWriter().string("ssh-rsa").mpint(key.publicExponent).mpint(key.modulus).bytes(),
            )
    }
}
