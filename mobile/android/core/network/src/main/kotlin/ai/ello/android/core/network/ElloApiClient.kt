package ai.ello.android.core.network

import ai.ello.android.core.model.AddWorkItemCommentRequest
import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.ApiErrorClassifier
import ai.ello.android.core.model.ApiProblemDetail
import ai.ello.android.core.model.BootstrapResponse
import ai.ello.android.core.model.BotPage
import ai.ello.android.core.model.ChangeEventsResponse
import ai.ello.android.core.model.ClassifiedApiError
import ai.ello.android.core.model.CreateSessionRequest
import ai.ello.android.core.model.DeviceListResponse
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.EndpointSecurityValidator
import ai.ello.android.core.model.FileContentResponse
import ai.ello.android.core.model.HostListResponse
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxListResponse
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxResolveResponse
import ai.ello.android.core.model.MessageIngressRequest
import ai.ello.android.core.model.MessageIngressResponse
import ai.ello.android.core.model.PairingExchangeRequest
import ai.ello.android.core.model.PairingExchangeResponse
import ai.ello.android.core.model.RenameDeviceRequest
import ai.ello.android.core.model.SessionDelegationsResponse
import ai.ello.android.core.model.SessionListResponse
import ai.ello.android.core.model.SessionRecordsResponse
import ai.ello.android.core.model.SessionView
import ai.ello.android.core.model.StopSessionView
import ai.ello.android.core.model.StreamChannel
import ai.ello.android.core.model.StreamTicketResponse
import ai.ello.android.core.model.UploadWorkItemAttachmentRequest
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.core.model.WorkItemArtifactListResponse
import ai.ello.android.core.model.WorkItemArtifactPathResolver
import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemAttachmentView
import ai.ello.android.core.model.WorkItemCommentListResponse
import ai.ello.android.core.model.WorkItemCommentView
import ai.ello.android.core.model.WorkItemDetailView
import ai.ello.android.core.model.WorkItemListResponse
import ai.ello.android.core.model.WorkItemStatus
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Structured HTTP error returned by `ello-server`, encapsulating the parsed RFC 9457
 * [ApiProblemDetail] and semantic [ClassifiedApiError] for 401 / three-way 409 / retryable handling.
 */
class ApiHttpException(
    val statusCode: Int,
    val responseBody: String,
    val problem: ApiProblemDetail = ApiProblemDetail.parseOrFallback(statusCode, responseBody),
    val classified: ClassifiedApiError = ApiErrorClassifier.classify(
        statusCode = statusCode,
        problem = problem,
    ),
    message: String = "HTTP $statusCode (${problem.code.ifBlank { "unclassified" }}): ${problem.detail.ifBlank { responseBody }}",
) : IOException(message) {
    val isUnauthorized: Boolean
        get() = statusCode == 401 || classified is ClassifiedApiError.UnauthorizedHostRevoked

    val isConflict: Boolean
        get() = statusCode == 409

    val retryAfterSeconds: Int?
        get() = problem.retryAfterSeconds ?: (classified as? ClassifiedApiError.RetryableTransient)?.retryAfterSeconds

    val userMessage: String
        get() = classified.userMessage

    companion object {
        fun fromResponse(
            statusCode: Int,
            rawBody: String,
            retryAfterHeader: String? = null,
            isPairingExchange: Boolean = false,
            isInboxOperation: Boolean = false,
        ): ApiHttpException {
            val headerSeconds = retryAfterHeader?.trim()?.toIntOrNull()?.takeIf { it > 0 }
            val problem = ApiProblemDetail.parseOrFallback(
                statusCode = statusCode,
                rawBody = rawBody,
                retryAfterHeaderSeconds = headerSeconds,
            )
            val classified = ApiErrorClassifier.classify(
                statusCode = statusCode,
                problem = problem,
                isPairingExchange = isPairingExchange,
                isInboxOperation = isInboxOperation,
            )
            return ApiHttpException(
                statusCode = statusCode,
                responseBody = rawBody,
                problem = problem,
                classified = classified,
            )
        }
    }
}

typealias ElloHttpException = ApiHttpException

/**
 * Shared OkHttp REST client for all `ello-server` `/v1` REST endpoints consumed by the Android companion app.
 *
 * Uses per-host credentials from [EncryptedHostStore] for authenticated calls, never attaches
 * existing Bearer tokens to `POST /v1/pairing/exchange`, and isolates HTTP 401 revocation to the
 * single affected `hostProfileId`.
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
            .header("Accept", "application/json, application/problem+json")
            .build()
        executeJson(
            request = httpReq,
            deserializer = PairingExchangeResponse.serializer(),
            isPairingExchange = true,
        )
    }

    suspend fun bootstrap(host: HostProfile): BootstrapResponse =
        authedGet(host, listOf("v1", "bootstrap"), emptyMap(), BootstrapResponse.serializer())

    /** Fetches full Bot views (including `avatar_ref` and `paused`) from `GET /v1/bots`. */
    suspend fun listBots(
        host: HostProfile,
        includePaused: Boolean = true,
        includeArchived: Boolean = false,
        cursor: String? = null,
        limit: Int = 200,
    ): BotPage {
        val params = buildMap {
            put("include_paused", includePaused.toString())
            put("include_archived", includeArchived.toString())
            put("limit", limit.toString())
            if (!cursor.isNullOrBlank()) put("cursor", cursor)
        }
        return authedGet(host, listOf("v1", "bots"), params, BotPage.serializer())
    }

    suspend fun issueStreamTicket(
        host: HostProfile,
        channel: StreamChannel,
    ): StreamTicketResponse {
        val wireChannel = channel.wireValue
        return authedPostEmpty(
            host = host,
            segments = listOf("v1", "auth", "stream-ticket"),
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
        segments = listOf("v1", "events", "changes"),
        queryParams = mapOf("after" to afterSeq.toString(), "limit" to limit.toString()),
        deserializer = ChangeEventsResponse.serializer(),
    )

    suspend fun listSessions(
        host: HostProfile,
        botId: String? = null,
        includeHome: Boolean = true,
        limit: Int = 50,
    ): SessionListResponse {
        val params = buildMap {
            if (!botId.isNullOrBlank()) put("bot_id", botId)
            put("include_home", includeHome.toString())
            put("limit", limit.toString())
        }
        return authedGet(
            host = host,
            segments = listOf("v1", "sessions"),
            queryParams = params,
            deserializer = SessionListResponse.serializer(),
        )
    }

    suspend fun createSession(
        host: HostProfile,
        request: CreateSessionRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): SessionView = authedPostJson(
        host = host,
        segments = listOf("v1", "sessions"),
        payloadJson = ElloJson.encodeToString(CreateSessionRequest.serializer(), request),
        deserializer = SessionView.serializer(),
        idempotencyKey = idempotencyKey,
    )

    /**
     * Fetches session journal records supporting incremental `after_seq`, historical `before_seq`,
     * and deep-link context slicing via `around_seq` (`查看原话 ↗`).
     */
    suspend fun getSessionRecords(
        host: HostProfile,
        sessionId: String,
        afterSeq: Long? = null,
        beforeSeq: Long? = null,
        aroundSeq: Long? = null,
        beforeLimit: Int? = null,
        afterLimit: Int? = null,
        limit: Int = 100,
    ): SessionRecordsResponse {
        val params = buildMap {
            put("limit", limit.toString())
            if (aroundSeq != null && aroundSeq > 0L) {
                put("around_seq", aroundSeq.toString())
                if (beforeLimit != null) put("before_limit", beforeLimit.toString())
                if (afterLimit != null) put("after_limit", afterLimit.toString())
            } else {
                if (afterSeq != null && afterSeq > 0L) put("after_seq", afterSeq.toString())
                if (beforeSeq != null && beforeSeq > 0L) put("before_seq", beforeSeq.toString())
            }
        }
        return authedGet(
            host = host,
            segments = listOf("v1", "sessions", sessionId, "records"),
            queryParams = params,
            deserializer = SessionRecordsResponse.serializer(),
        )
    }

    /** Lists delegated child sessions spawned from [sessionId] (`GET /v1/sessions/{sid}/delegations`). */
    suspend fun listSessionDelegations(
        host: HostProfile,
        sessionId: String,
    ): SessionDelegationsResponse = authedGet(
        host = host,
        segments = listOf("v1", "sessions", sessionId, "delegations"),
        queryParams = emptyMap(),
        deserializer = SessionDelegationsResponse.serializer(),
    )

    suspend fun sendMessage(
        host: HostProfile,
        sessionId: String,
        request: MessageIngressRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): MessageIngressResponse = authedPostJson(
        host = host,
        segments = listOf("v1", "sessions", sessionId, "messages"),
        payloadJson = ElloJson.encodeToString(MessageIngressRequest.serializer(), request),
        deserializer = MessageIngressResponse.serializer(),
        idempotencyKey = idempotencyKey,
    )

    suspend fun stopSession(
        host: HostProfile,
        sessionId: String,
    ): StopSessionView = authedPostEmpty(
        host = host,
        segments = listOf("v1", "sessions", sessionId, "stop"),
        queryParams = emptyMap(),
        deserializer = StopSessionView.serializer(),
    )

    suspend fun listPendingInbox(
        host: HostProfile,
        botId: String? = null,
        sessionId: String? = null,
        limit: Int = 100,
    ): InboxListResponse {
        val params = buildMap {
            put("state", "pending")
            put("limit", limit.toString())
            if (!botId.isNullOrBlank()) put("bot_id", botId)
            if (!sessionId.isNullOrBlank()) put("session_id", sessionId)
        }
        return authedGet(
            host = host,
            segments = listOf("v1", "inbox"),
            queryParams = params,
            deserializer = InboxListResponse.serializer(),
            isInboxOperation = true,
        )
    }

    /** Fetches the latest snapshot of a single Inbox card (used after `409 InboxParameterChanged`). */
    suspend fun getInboxItem(
        host: HostProfile,
        itemId: String,
    ): InboxItemView = authedGet(
        host = host,
        segments = listOf("v1", "inbox", itemId),
        queryParams = emptyMap(),
        deserializer = InboxItemView.serializer(),
        isInboxOperation = true,
    )

    suspend fun resolveInbox(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): InboxResolveResponse = authedPostJson(
        host = host,
        segments = listOf("v1", "inbox", itemId, "resolve"),
        payloadJson = ElloJson.encodeToString(InboxResolveRequest.serializer(), request),
        deserializer = InboxResolveResponse.serializer(),
        idempotencyKey = idempotencyKey,
        isInboxOperation = true,
    )

    suspend fun listWorkItems(
        host: HostProfile,
        status: WorkItemStatus? = null,
        ownerBotId: String? = null,
        query: String? = null,
        cursor: String? = null,
        limit: Int = 100,
    ): WorkItemListResponse {
        val params = buildMap {
            put("limit", limit.toString())
            if (status != null && status != WorkItemStatus.UNKNOWN) {
                put("status", status.wireValue)
            }
            if (!ownerBotId.isNullOrBlank()) put("owner_bot_id", ownerBotId)
            if (!query.isNullOrBlank()) put("q", query)
            if (!cursor.isNullOrBlank()) put("cursor", cursor)
        }
        return authedGet(host, listOf("v1", "items"), params, WorkItemListResponse.serializer())
    }

    /** Fetches full WorkItem detail including `done_means`, `artifacts[]`, `comments[]`, and `source`. */
    suspend fun getWorkItemDetail(
        host: HostProfile,
        itemId: String,
    ): WorkItemDetailView = authedGet(
        host = host,
        segments = listOf("v1", "items", itemId),
        queryParams = emptyMap(),
        deserializer = WorkItemDetailView.serializer(),
    )

    suspend fun listWorkItemComments(
        host: HostProfile,
        itemId: String,
        cursor: String? = null,
        limit: Int = 100,
    ): WorkItemCommentListResponse {
        val params = buildMap {
            put("limit", limit.toString())
            if (!cursor.isNullOrBlank()) put("cursor", cursor)
        }
        return authedGet(
            host = host,
            segments = listOf("v1", "items", itemId, "comments"),
            queryParams = params,
            deserializer = WorkItemCommentListResponse.serializer(),
        )
    }

    /** Appends a WorkItem comment or progress note (`plain = true` supplements without interrupting). */
    suspend fun addWorkItemComment(
        host: HostProfile,
        itemId: String,
        request: AddWorkItemCommentRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): WorkItemCommentView = authedPostJson(
        host = host,
        segments = listOf("v1", "items", itemId, "comments"),
        payloadJson = ElloJson.encodeToString(AddWorkItemCommentRequest.serializer(), request),
        deserializer = WorkItemCommentView.serializer(),
        idempotencyKey = idempotencyKey,
    )

    /** Lists shared artifacts registered on [itemId] (`GET /v1/items/{item_id}/artifacts`). */
    suspend fun listWorkItemArtifacts(
        host: HostProfile,
        itemId: String,
    ): WorkItemArtifactListResponse = authedGet(
        host = host,
        segments = listOf("v1", "items", itemId, "artifacts"),
        queryParams = emptyMap(),
        deserializer = WorkItemArtifactListResponse.serializer(),
    )

    /**
     * Reads a Markdown or text artifact from a WorkItem's shared file-scope root
     * (`GET /v1/worktrees/item_{itemId}/files/content?path={relPath}`).
     */
    suspend fun readWorkItemArtifactText(
        host: HostProfile,
        itemId: String,
        relPath: String,
        allowTruncated: Boolean = true,
    ): FileContentResponse = readWorktreeFileContent(
        host = host,
        worktreeId = "item_$itemId",
        relPath = relPath,
        allowTruncated = allowTruncated,
    )

    suspend fun readWorktreeFileContent(
        host: HostProfile,
        worktreeId: String,
        relPath: String,
        allowTruncated: Boolean = true,
    ): FileContentResponse = authedGet(
        host = host,
        segments = listOf("v1", "worktrees", worktreeId, "files", "content"),
        queryParams = mapOf(
            "path" to relPath,
            "allow_truncated" to allowTruncated.toString(),
        ),
        deserializer = FileContentResponse.serializer(),
    )

    /** Uploads an attachment (screenshot/file) to a WorkItem (`POST /v1/items/{item_id}/attachments`). */
    suspend fun uploadWorkItemAttachment(
        host: HostProfile,
        itemId: String,
        request: UploadWorkItemAttachmentRequest,
        idempotencyKey: String = UUID.randomUUID().toString(),
    ): WorkItemAttachmentView = authedPostJson(
        host = host,
        segments = listOf("v1", "items", itemId, "attachments"),
        payloadJson = ElloJson.encodeToString(UploadWorkItemAttachmentRequest.serializer(), request),
        deserializer = WorkItemAttachmentView.serializer(),
        idempotencyKey = idempotencyKey,
    )

    /** Downloads raw binary attachment bytes (`GET /v1/items/{item_id}/attachments/{filename}`). */
    suspend fun downloadWorkItemAttachmentBytes(
        host: HostProfile,
        itemId: String,
        filename: String,
    ): ByteArray = downloadRawSegments(
        host = host,
        segments = listOf("v1", "items", itemId, "attachments", filename),
    )

    /**
     * Downloads raw bytes for a shared [WorkItemArtifactView] while preserving nested subdirectory
     * paths (such as `screenshots/01.png`) through [WorkItemArtifactPathResolver].
     */
    suspend fun downloadWorkItemArtifactBytes(
        host: HostProfile,
        itemId: String,
        artifact: WorkItemArtifactView,
    ): ByteArray {
        val target = WorkItemArtifactPathResolver.resolve(itemId, artifact)
        return try {
            downloadRawSegments(host, target.primarySegments)
        } catch (err: ApiHttpException) {
            if (err.statusCode != 404) throw err

            val fallbackName = target.fallbackAttachmentFilename
            if (!fallbackName.isNullOrBlank()) {
                val retryResult = runCatching {
                    downloadRawSegments(host, listOf("v1", "items", itemId, "attachments", fallbackName))
                }
                retryResult.getOrNull()?.let { return it }
                val retryErr = retryResult.exceptionOrNull()
                if (retryErr is ApiHttpException && retryErr.isUnauthorized) throw retryErr
            }

            val worktreeRelPath = target.worktreeFallbackRelPath
            if (!worktreeRelPath.isNullOrBlank()) {
                val textResult = runCatching {
                    readWorkItemArtifactText(
                        host = host,
                        itemId = itemId,
                        relPath = worktreeRelPath,
                        allowTruncated = false,
                    )
                }
                val fileResp = textResult.getOrNull()
                val textContent = fileResp?.content
                if (fileResp != null && !fileResp.isBinary && textContent != null) {
                    return textContent.toByteArray(Charsets.UTF_8)
                }
                val textErr = textResult.exceptionOrNull()
                if (textErr is ApiHttpException && textErr.isUnauthorized) throw textErr
            }

            throw err
        }
    }

    private suspend fun downloadRawSegments(
        host: HostProfile,
        segments: List<String>,
    ): ByteArray = withContext(Dispatchers.IO) {
        val url = buildUrl(
            endpoint = host.endpoint,
            segments = segments,
            queryParams = emptyMap(),
        )
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .get()
            .header("Authorization", "Bearer $token")
            .build()
        httpClient.newCall(req).execute().use { response ->
            if (!response.isSuccessful) {
                val errBody = response.body?.string().orEmpty()
                val ex = ApiHttpException.fromResponse(
                    statusCode = response.code,
                    rawBody = errBody,
                    retryAfterHeader = response.header("Retry-After"),
                )
                if (ex.isUnauthorized) {
                    notifyAndClearUnauthorized(host.id)
                }
                throw ex
            }
            response.body?.bytes() ?: ByteArray(0)
        }
    }

    suspend fun listHosts(host: HostProfile): HostListResponse =
        authedGet(host, listOf("v1", "hosts"), emptyMap(), HostListResponse.serializer())

    suspend fun listDevices(
        host: HostProfile,
        includeRevoked: Boolean = false,
    ): DeviceListResponse = authedGet(
        host = host,
        segments = listOf("v1", "devices"),
        queryParams = if (includeRevoked) mapOf("include_revoked" to "true") else emptyMap(),
        deserializer = DeviceListResponse.serializer(),
    )

    suspend fun renameDevice(
        host: HostProfile,
        deviceId: String,
        newName: String,
    ): DeviceView = authedPatchJson(
        host = host,
        segments = listOf("v1", "devices", deviceId),
        payloadJson = ElloJson.encodeToString(RenameDeviceRequest.serializer(), RenameDeviceRequest(name = newName)),
        deserializer = DeviceView.serializer(),
    )

    suspend fun revokeDevice(host: HostProfile, deviceId: String) = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, listOf("v1", "devices", deviceId), emptyMap())
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .delete()
            .header("Accept", "application/json, application/problem+json")
            .header("Authorization", "Bearer $token")
            .build()
        httpClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                val errBody = resp.body?.string().orEmpty()
                val ex = ApiHttpException.fromResponse(
                    statusCode = resp.code,
                    rawBody = errBody,
                    retryAfterHeader = resp.header("Retry-After"),
                )
                if (ex.isUnauthorized) {
                    notifyAndClearUnauthorized(host.id)
                }
                throw ex
            }
        }
    }

    /** Fetches multi-engine 24h/7d/30d/90d usage report (`GET /v1/usage`). */
    suspend fun getUsageReport(
        host: HostProfile,
        window: String = "24h",
        botId: String? = null,
    ): UsageReportResponse {
        val params = buildMap {
            put("window", window)
            if (!botId.isNullOrBlank()) put("bot_id", botId)
        }
        return authedGet(host, listOf("v1", "usage"), params, UsageReportResponse.serializer())
    }

    suspend fun getAgyQuota(host: HostProfile): AgyQuotaSnapshotView =
        authedGet(host, listOf("v1", "harnesses", "agy", "quota"), emptyMap(), AgyQuotaSnapshotView.serializer())

    private suspend fun <T> authedGet(
        host: HostProfile,
        segments: List<String>,
        queryParams: Map<String, String>,
        deserializer: KSerializer<T>,
        isInboxOperation: Boolean = false,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, segments, queryParams)
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .get()
            .header("Accept", "application/json, application/problem+json")
            .header("Authorization", "Bearer $token")
            .build()
        executeAuthedJson(host, req, deserializer, isInboxOperation = isInboxOperation)
    }

    private suspend fun <T> authedPostEmpty(
        host: HostProfile,
        segments: List<String>,
        queryParams: Map<String, String>,
        deserializer: KSerializer<T>,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, segments, queryParams)
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .post(ByteArray(0).toRequestBody(null))
            .header("Accept", "application/json, application/problem+json")
            .header("Authorization", "Bearer $token")
            .build()
        executeAuthedJson(host, req, deserializer)
    }

    private suspend fun <T> authedPostJson(
        host: HostProfile,
        segments: List<String>,
        payloadJson: String,
        deserializer: KSerializer<T>,
        idempotencyKey: String? = null,
        isInboxOperation: Boolean = false,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, segments, emptyMap())
        val token = requireBearerToken(host)
        val builder = Request.Builder()
            .url(url)
            .post(payloadJson.toRequestBody(JSON_MEDIA_TYPE))
            .header("Accept", "application/json, application/problem+json")
            .header("Authorization", "Bearer $token")
        if (!idempotencyKey.isNullOrBlank()) {
            builder.header("Idempotency-Key", idempotencyKey)
        }
        executeAuthedJson(host, builder.build(), deserializer, isInboxOperation = isInboxOperation)
    }

    private suspend fun <T> authedPatchJson(
        host: HostProfile,
        segments: List<String>,
        payloadJson: String,
        deserializer: KSerializer<T>,
    ): T = withContext(Dispatchers.IO) {
        val url = buildUrl(host.endpoint, segments, emptyMap())
        val token = requireBearerToken(host)
        val req = Request.Builder()
            .url(url)
            .patch(payloadJson.toRequestBody(JSON_MEDIA_TYPE))
            .header("Accept", "application/json, application/problem+json")
            .header("Authorization", "Bearer $token")
            .build()
        executeAuthedJson(host, req, deserializer)
    }

    private suspend fun requireBearerToken(host: HostProfile): String {
        val creds = hostStore.getCredentials(host.id)
        if (creds == null || creds.deviceToken.isBlank()) {
            notifyAndClearUnauthorized(host.id)
            throw ApiHttpException.fromResponse(401, """{"code":"auth.unauthenticated","detail":"Missing or revoked device token"}""")
        }
        return creds.deviceToken
    }

    private suspend fun <T> executeAuthedJson(
        host: HostProfile,
        request: Request,
        deserializer: KSerializer<T>,
        isInboxOperation: Boolean = false,
    ): T {
        return try {
            executeJson(
                request = request,
                deserializer = deserializer,
                isPairingExchange = false,
                isInboxOperation = isInboxOperation,
            )
        } catch (e: ApiHttpException) {
            if (e.isUnauthorized) {
                notifyAndClearUnauthorized(host.id)
            }
            throw e
        }
    }

    private suspend fun notifyAndClearUnauthorized(hostProfileId: String) {
        hostStore.clearCredentialsForHost(hostProfileId)
        runCatching { onUnauthorizedListener?.invoke(hostProfileId) }
    }

    private fun <T> executeJson(
        request: Request,
        deserializer: KSerializer<T>,
        isPairingExchange: Boolean = false,
        isInboxOperation: Boolean = false,
    ): T {
        httpClient.newCall(request).execute().use { response ->
            val rawBody = response.body?.string().orEmpty()
            if (!response.isSuccessful) {
                throw ApiHttpException.fromResponse(
                    statusCode = response.code,
                    rawBody = rawBody,
                    retryAfterHeader = response.header("Retry-After"),
                    isPairingExchange = isPairingExchange,
                    isInboxOperation = isInboxOperation,
                )
            }
            return ElloJson.decodeFromString(deserializer, rawBody)
        }
    }

    private fun buildUrl(
        endpoint: String,
        segments: List<String>,
        queryParams: Map<String, String>,
    ): HttpUrl {
        val base = EndpointSecurityValidator.validateAndNormalize(endpoint).toHttpUrl()
        return base.newBuilder().apply {
            for (segment in segments) {
                addPathSegment(segment)
            }
            for ((key, value) in queryParams) {
                addQueryParameter(key, value)
            }
        }.build()
    }
}
