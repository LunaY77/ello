package ai.ello.android.core.network

import ai.ello.android.core.model.AgyQuotaSnapshot
import ai.ello.android.core.model.BootstrapResponse
import ai.ello.android.core.model.ChangeEventsResponse
import ai.ello.android.core.model.DeviceListResponse
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.EndpointSecurityValidator
import ai.ello.android.core.model.HostListResponse
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxListResponse
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxResolveResponse
import ai.ello.android.core.model.MessageIngressRequest
import ai.ello.android.core.model.MessageIngressResponse
import ai.ello.android.core.model.PairingExchangeRequest
import ai.ello.android.core.model.PairingExchangeResponse
import ai.ello.android.core.model.SessionCreateRequest
import ai.ello.android.core.model.SessionListResponse
import ai.ello.android.core.model.SessionRecordsResponse
import ai.ello.android.core.model.SessionResponse
import ai.ello.android.core.model.StopSessionResponse
import ai.ello.android.core.model.StreamChannel
import ai.ello.android.core.model.StreamTicketResponse
import ai.ello.android.core.model.WorkItemListResponse
import ai.ello.android.core.model.WorkItemStatus
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

/** HTTP error returned by the Ello main brain, preserving status code for 401/409 handling. */
class ElloHttpException(
    val statusCode: Int,
    val responseBody: String,
    message: String = "HTTP $statusCode: $responseBody",
) : IOException(message) {
    val isUnauthorized: Boolean get() = statusCode == 401
    val isConflict: Boolean get() = statusCode == 409
}

/**
 * Shared OkHttp REST client for all Ello brain endpoints consumed by the Android companion app.
 *
 * Uses per-host credentials from [EncryptedHostStore] for authenticated calls and never attaches
 * old Bearer tokens to `POST /v1/pairing/exchange`.
 */
@Singleton
class ElloApiClient @Inject constructor(
    private val httpClient: OkHttpClient,
    private val hostStore: EncryptedHostStore,
) {
    companion object {
        private val JSON_MEDIA_TYPE = "application/json; charset=utf-8".toMediaType()
    }

    @Volatile
    private var onUnauthorizedListener: (suspend (String) -> Unit)? = null

    /**
     * Registers a global callback invoked whenever ANY authenticated REST call encounters
     * HTTP 401 or a missing/revoked device token for a given `hostProfileId`.
     */
    fun setUnauthorizedListener(listener: suspend (String) -> Unit) {
        onUnauthorizedListener = listener
    }

    /** Exchanges a one-time pairing code and local 128-bit challenge (unauthenticated). */
    suspend fun exchangePairingCode(
        endpoint: String,
        request: PairingExchangeRequest,
    ): PairingExchangeResponse = withContext(Dispatchers.IO) {
        val safeEndpoint = EndpointSecurityValidator.validateAndNormalize(endpoint)
        val url = "$safeEndpoint/v1/pairing/exchange"
        val body = ElloJson.encodeToString(PairingExchangeRequest.serializer(), request)
            .toRequestBody(JSON_MEDIA_TYPE)
        val httpReq = Request.Builder()
            .url(url)
            .post(body)
            .header("Accept", "application/json")
            .build()
        executeJson(httpReq, PairingExchangeResponse.serializer())
    }

    suspend fun bootstrap(host: HostProfile): BootstrapResponse =
        authedGet(host, "/v1/bootstrap", emptyMap(), BootstrapResponse.serializer())

    suspend fun issueStreamTicket(
        host: HostProfile,
        channel: StreamChannel,
    ): StreamTicketResponse {
        val wireChannel = ElloJson.encodeToString(StreamChannel.serializer(), channel).trim('"')
        return authedPostEmpty(
            host = host,
            path = "/v1/auth/stream-ticket",
            queryParams = mapOf("channel" to wireChannel),
            deserializer = StreamTicketResponse.serializer(),
        )
    }

    suspend fun getChanges(
        host: HostProfile,
        afterSeq: Long,
        limit: Int = 200,
    ): ChangeEventsResponse = authedGet(
        host = host,
        path = "/v1/events/changes",
        queryParams = mapOf("after" to afterSeq.toString(), "limit" to limit.toString()),
        deserializer = ChangeEventsResponse.serializer(),
    )

    suspend fun listSessions(
        host: HostProfile,
        botId: String,
    ): SessionListResponse = authedGet(
        host = host,
        path = "/v1/sessions",
        queryParams = mapOf("bot_id" to botId, "include_home" to "true", "limit" to "20"),
        deserializer = SessionListResponse.serializer(),
    )

    suspend fun createSession(
        host: HostProfile,
        request: SessionCreateRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): SessionResponse = authedPostJson(
        host = host,
        path = "/v1/sessions",
        payloadJson = ElloJson.encodeToString(SessionCreateRequest.serializer(), request),
        deserializer = SessionResponse.serializer(),
        idempotencyKey = idempotencyKey,
    )

    suspend fun getSessionRecords(
        host: HostProfile,
        sessionId: String,
        afterSeq: Long? = null,
        limit: Int = 100,
    ): SessionRecordsResponse {
        val params = buildMap {
            put("limit", limit.toString())
            if (afterSeq != null && afterSeq > 0) {
                put("after_seq", afterSeq.toString())
            }
        }
        return authedGet(
            host = host,
            path = "/v1/sessions/$sessionId/records",
            queryParams = params,
            deserializer = SessionRecordsResponse.serializer(),
        )
    }

    suspend fun sendMessage(
        host: HostProfile,
        sessionId: String,
        request: MessageIngressRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): MessageIngressResponse = authedPostJson(
        host = host,
        path = "/v1/sessions/$sessionId/messages",
        payloadJson = ElloJson.encodeToString(MessageIngressRequest.serializer(), request),
        deserializer = MessageIngressResponse.serializer(),
        idempotencyKey = idempotencyKey,
    )

    suspend fun stopSession(
        host: HostProfile,
        sessionId: String,
    ): StopSessionResponse = authedPostEmpty(
        host = host,
        path = "/v1/sessions/$sessionId/stop",
        queryParams = emptyMap(),
        deserializer = StopSessionResponse.serializer(),
    )

    suspend fun listPendingInbox(host: HostProfile): InboxListResponse = authedGet(
        host = host,
        path = "/v1/inbox",
        queryParams = mapOf("state" to "pending", "limit" to "100"),
        deserializer = InboxListResponse.serializer(),
    )

    suspend fun resolveInbox(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): InboxResolveResponse = authedPostJson(
        host = host,
        path = "/v1/inbox/$itemId/resolve",
        payloadJson = ElloJson.encodeToString(InboxResolveRequest.serializer(), request),
        deserializer = InboxResolveResponse.serializer(),
        idempotencyKey = idempotencyKey,
    )

    suspend fun listWorkItems(
        host: HostProfile,
        status: WorkItemStatus? = null,
    ): WorkItemListResponse {
        val params = buildMap {
            put("limit", "100")
            if (status != null) {
                put("status", ElloJson.encodeToString(WorkItemStatus.serializer(), status).trim('"'))
            }
        }
        return authedGet(host, "/v1/items", params, WorkItemListResponse.serializer())
    }

    suspend fun listHosts(host: HostProfile): HostListResponse =
        authedGet(host, "/v1/hosts", emptyMap(), HostListResponse.serializer())

    suspend fun listDevices(host: HostProfile): DeviceListResponse =
        authedGet(host, "/v1/devices", emptyMap(), DeviceListResponse.serializer())

    suspend fun revokeDevice(host: HostProfile, deviceId: String) = withContext(Dispatchers.IO) {
        // Validate endpoint transport security before reading credentials or touching network.
        val url = buildUrl(host.endpoint, "/v1/devices/$deviceId", emptyMap())
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .delete()
            .header("Authorization", "Bearer $token")
            .build()
        httpClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                val errBody = resp.body?.string().orEmpty()
                if (resp.code == 401) {
                    hostStore.clearCredentialsForHost(host.id)
                    runCatching { onUnauthorizedListener?.invoke(host.id) }
                }
                throw ElloHttpException(resp.code, errBody)
            }
        }
    }

    suspend fun getAgyQuota(host: HostProfile): AgyQuotaSnapshot =
        authedGet(host, "/v1/harnesses/agy/quota", emptyMap(), AgyQuotaSnapshot.serializer())

    private suspend fun <T> authedGet(
        host: HostProfile,
        path: String,
        queryParams: Map<String, String>,
        deserializer: KSerializer<T>,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, path, queryParams)
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .get()
            .header("Accept", "application/json")
            .header("Authorization", "Bearer $token")
            .build()
        executeAuthedJson(host, req, deserializer)
    }

    private suspend fun <T> authedPostEmpty(
        host: HostProfile,
        path: String,
        queryParams: Map<String, String>,
        deserializer: KSerializer<T>,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, path, queryParams)
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .post(ByteArray(0).toRequestBody(null))
            .header("Accept", "application/json")
            .header("Authorization", "Bearer $token")
            .build()
        executeAuthedJson(host, req, deserializer)
    }

    private suspend fun <T> authedPostJson(
        host: HostProfile,
        path: String,
        payloadJson: String,
        deserializer: KSerializer<T>,
        idempotencyKey: String? = null,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, path, emptyMap())
        val token = requireBearerToken(host)
        val builder = Request.Builder()
            .url(url)
            .post(payloadJson.toRequestBody(JSON_MEDIA_TYPE))
            .header("Accept", "application/json")
            .header("Authorization", "Bearer $token")
        if (!idempotencyKey.isNullOrBlank()) {
            builder.header("Idempotency-Key", idempotencyKey)
        }
        executeAuthedJson(host, builder.build(), deserializer)
    }

    private suspend fun requireBearerToken(host: HostProfile): String {
        val creds = hostStore.getCredentials(host.id)
        if (creds == null || creds.deviceToken.isBlank()) {
            runCatching { onUnauthorizedListener?.invoke(host.id) }
            throw ElloHttpException(401, "Missing or revoked device token")
        }
        return creds.deviceToken
    }

    private suspend fun <T> executeAuthedJson(
        host: HostProfile,
        request: Request,
        deserializer: KSerializer<T>,
    ): T {
        return try {
            executeJson(request, deserializer)
        } catch (e: ElloHttpException) {
            if (e.isUnauthorized) {
                // Immediately drop the revoked host's token while preserving all other hosts,
                // then notify ActiveHostCoordinator to halt Global SSE and surface Unauthorized401.
                hostStore.clearCredentialsForHost(host.id)
                runCatching { onUnauthorizedListener?.invoke(host.id) }
            }
            throw e
        }
    }

    private fun <T> executeJson(request: Request, deserializer: KSerializer<T>): T {
        httpClient.newCall(request).execute().use { response ->
            val rawBody = response.body?.string().orEmpty()
            if (!response.isSuccessful) {
                throw ElloHttpException(response.code, rawBody)
            }
            return ElloJson.decodeFromString(deserializer, rawBody)
        }
    }

    private fun buildUrl(
        endpoint: String,
        path: String,
        queryParams: Map<String, String>,
    ) = "${EndpointSecurityValidator.validateAndNormalize(endpoint)}$path".toHttpUrl().newBuilder().apply {
        for ((key, value) in queryParams) {
            addQueryParameter(key, value)
        }
    }.build()
}
