package ly.hall.writ.data

import java.io.IOException
import java.time.Instant
import java.time.OffsetDateTime
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Base64
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody

// The approver API's JSON, as in internal/api/api.go.

@Serializable
data class Grant(
    val id: String,
    val serial: Long,
    val agent: String,
    val state: String,
    val name: String,
    val reason: String,
    @SerialName("public_key") val publicKey: String,
    @SerialName("public_key_fingerprint") val publicKeyFingerprint: String = "",
    @SerialName("requested_machines") val requestedMachines: List<String> = emptyList(),
    @SerialName("requested_expires_at") val requestedExpiresAt: String,
    @SerialName("created_at") val createdAt: String,
    @SerialName("decided_at") val decidedAt: String? = null,
    val approver: String? = null,
    @SerialName("deny_reason") val denyReason: String? = null,
    val certificate: String? = null,
    val machines: List<String>? = null,
    @SerialName("valid_after") val validAfter: String? = null,
    @SerialName("expires_at") val expiresAt: String? = null,
    // The ceiling the agent may extend expiresAt to without asking.
    @SerialName("extendable_until") val extendableUntil: String? = null,
    @SerialName("revoked_at") val revokedAt: String? = null,
    @SerialName("revoked_by") val revokedBy: String? = null,
    @SerialName("revoke_reason") val revokeReason: String? = null,
)

@Serializable
data class Session(
    val id: String,
    @SerialName("grant_id") val grantId: String,
    val machine: String,
    @SerialName("client_addr") val clientAddr: String = "",
    val command: String? = null,
    val subsystem: String? = null,
    @SerialName("started_at") val startedAt: String,
    @SerialName("ended_at") val endedAt: String? = null,
    @SerialName("exit_status") val exitStatus: Int? = null,
    @SerialName("end_reason") val endReason: String? = null,
)

@Serializable
data class Event(
    val seq: Long,
    val time: String,
    val kind: String,
    val data: String? = null, // base64
) {
    fun bytes(): ByteArray = data?.let { Base64.getDecoder().decode(it) } ?: ByteArray(0)
}

@Serializable
data class Events(val events: List<Event> = emptyList(), val ended: Boolean = false)

@Serializable
private data class PairRequest(
    val code: String,
    @SerialName("ca_key") val caKey: String,
    @SerialName("push_token") val pushToken: String? = null,
)

@Serializable
data class PairResponse(val token: String, val approver: String)

@Serializable
private data class ApproveRequest(
    val certificate: String,
    @SerialName("lease_until") val leaseUntil: String,
)

@Serializable
private data class ReasonRequest(val reason: String)

@Serializable
private data class PushTokenRequest(val token: String)

@Serializable
private data class ErrorBody(val error: String)

class ApiException(val code: Int, message: String) : IOException(message)

fun parseTime(s: String?): Instant? = s?.let { OffsetDateTime.parse(it).toInstant() }

val json = Json { ignoreUnknownKeys = true; explicitNulls = false }

class Api(private val baseUrl: String, private val token: String?) {
    private val jsonType = "application/json".toMediaType()

    private suspend fun call(method: String, path: String, body: String? = null): String =
        withContext(Dispatchers.IO) {
            val req = Request.Builder()
                .url(baseUrl.trimEnd('/') + path)
                .method(method, body?.toRequestBody(jsonType))
                .apply { token?.let { header("Authorization", "Bearer $it") } }
                .build()
            client.newCall(req).execute().use { resp ->
                val text = resp.body?.string().orEmpty()
                if (!resp.isSuccessful) {
                    val msg = runCatching { json.decodeFromString<ErrorBody>(text).error }.getOrNull()
                    throw ApiException(resp.code, msg ?: "HTTP ${resp.code}")
                }
                text
            }
        }

    suspend fun pair(code: String, caKey: String, pushToken: String?): PairResponse =
        json.decodeFromString(call("POST", "/api/pair", json.encodeToString(PairRequest(code, caKey, pushToken))))

    suspend fun grants(all: Boolean): List<Grant> =
        json.decodeFromString(call("GET", if (all) "/api/grants?state=all" else "/api/grants"))

    suspend fun grant(id: String): Grant = json.decodeFromString(call("GET", "/api/grants/$id"))

    /** Approves with certificate, which runs to the extension ceiling; access itself ends at leaseUntil. */
    suspend fun approve(id: String, certificate: String, leaseUntil: Instant): Grant {
        val lease = DateTimeFormatter.ISO_INSTANT.format(leaseUntil.truncatedTo(ChronoUnit.SECONDS))
        return json.decodeFromString(
            call("POST", "/api/grants/$id/approve", json.encodeToString(ApproveRequest(certificate, lease))),
        )
    }

    suspend fun deny(id: String, reason: String): Grant =
        json.decodeFromString(call("POST", "/api/grants/$id/deny", json.encodeToString(ReasonRequest(reason))))

    suspend fun revoke(id: String, reason: String): Grant =
        json.decodeFromString(call("POST", "/api/grants/$id/revoke", json.encodeToString(ReasonRequest(reason))))

    suspend fun sessions(grantId: String): List<Session> =
        json.decodeFromString(call("GET", "/api/grants/$grantId/sessions"))

    suspend fun session(id: String): Session = json.decodeFromString(call("GET", "/api/sessions/$id"))

    suspend fun events(sessionId: String, after: Long, waitSeconds: Int): Events =
        json.decodeFromString(call("GET", "/api/sessions/$sessionId/events?after=$after&wait=$waitSeconds"))

    suspend fun setPushToken(pushToken: String) {
        call("PUT", "/api/push-token", json.encodeToString(PushTokenRequest(pushToken)))
    }

    companion object {
        // Long enough for a 30 s long-poll.
        private val client = OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(60, TimeUnit.SECONDS)
            .build()
    }
}
