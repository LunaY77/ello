package ai.ello.android.data

import ai.ello.android.core.database.BotDao
import ai.ello.android.core.database.SessionDao
import ai.ello.android.core.database.SessionDelegationEntity
import ai.ello.android.core.database.SessionEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.model.CreateSessionRequest
import ai.ello.android.core.model.DeliveryMode
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.MessageIngressRequest
import ai.ello.android.core.model.MessageInputPart
import ai.ello.android.core.model.MessageSegment
import ai.ello.android.core.model.RecordItemView
import ai.ello.android.core.model.SessionDelegationView
import ai.ello.android.core.model.SessionKind
import ai.ello.android.core.model.SessionRecordParser
import ai.ello.android.core.model.SessionResyncEvent
import ai.ello.android.core.model.SessionStreamEvent
import ai.ello.android.core.model.SessionView
import ai.ello.android.core.model.StreamChannel
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.core.network.SseStreamClient
import ai.ello.android.core.network.SseStreamMessage
import ai.ello.android.ui.common.ElloMediaSupport
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.Base64
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.withContext
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.JsonObject
import java.io.ByteArrayOutputStream
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton
import kotlin.math.max
import kotlin.math.roundToInt

/** High-level events yielded from a live single-session SSE stream. */
sealed class SessionStreamUpdate {
    data object Connected : SessionStreamUpdate()
    data class Event(val event: SessionStreamEvent) : SessionStreamUpdate()
    data class ResyncRequired(val event: SessionResyncEvent? = null) : SessionStreamUpdate()
    data class Disconnected(val httpStatusCode: Int?, val cause: Throwable?) : SessionStreamUpdate()
}

/** Result of syncing DAG records from `GET /v1/sessions/{sid}/records`. */
data class RecordSyncResult(
    val latestRecordSeq: Long,
    val fetchedCount: Int,
    val hasMoreBefore: Boolean = false,
    val hasMoreAfter: Boolean = false,
)

/** Raw image input chosen by the user for compressed inline `input_image` submission. */
data class OutgoingChatImage(
    val filename: String,
    val rawBytes: ByteArray,
    val mimeTypeHint: String = "image/jpeg",
)

/**
 * Handles session resolution, single-Bot session & delegation queries, pure transcript record
 * caching (with retained `function_call` / `function_call_output` steps), compressed multimodal
 * image sending, generation stop, and single-session SSE streaming (`/v1/sessions/{sid}/stream`).
 */
@Singleton
class ChatRepository @Inject constructor(
    private val apiClient: ElloApiClient,
    private val sseClient: SseStreamClient,
    private val sessionDao: SessionDao,
    private val botDao: BotDao,
) : ChatDataSource {
    /** Returns the Bot's home/latest session, creating a home session if none exists yet. */
    override suspend fun resolveOrCreateBotSession(
        host: HostProfile,
        botId: String,
    ): SessionEntity {
        val list = apiClient.listSessions(host, botId).items
        val entities = list.map { it.toEntity(host.id) }
        if (entities.isNotEmpty()) {
            sessionDao.upsertSessions(entities)
            syncBotActivitySummary(host.id, botId, list)
        }
        val chosen = list.firstOrNull { it.sessionKind == SessionKind.HOME }
            ?: list.firstOrNull()
            ?: apiClient.createSession(
                host = host,
                request = CreateSessionRequest(botId = botId, sessionKind = SessionKind.HOME),
            )

        val chosenEntity = chosen.toEntity(host.id)
        sessionDao.upsertSessions(listOf(chosenEntity))
        if (list.isEmpty()) {
            syncBotActivitySummary(host.id, botId, listOf(chosen))
        }
        return chosenEntity
    }

    /** Refreshes all sessions belonging to [botId] for the single-Bot session switcher sheet. */
    override suspend fun refreshBotSessions(
        host: HostProfile,
        botId: String,
    ): List<SessionEntity> {
        val items = apiClient.listSessions(host, botId, includeHome = true, limit = 50).items
        val entities = items.map { it.toEntity(host.id) }
        if (entities.isNotEmpty()) {
            sessionDao.upsertSessions(entities)
            syncBotActivitySummary(host.id, botId, items)
        }
        return entities
    }

    private suspend fun syncBotActivitySummary(
        hostProfileId: String,
        botId: String,
        sessions: List<SessionView>,
    ) {
        val summary = ActiveHostCoordinator.aggregateBotActivityFromSessions(sessions)[botId] ?: return
        if (summary.lastPreview.isNotBlank() || summary.lastActivityAt.isNotBlank()) {
            botDao.updateBotSessionActivity(
                hostProfileId = hostProfileId,
                botId = botId,
                lastPreview = summary.lastPreview,
                lastActivityAt = summary.lastActivityAt,
            )
        }
    }

    /** Creates a new standalone side/project session for [botId] (`+ 新建会话`). */
    override suspend fun createNewChatSession(
        host: HostProfile,
        botId: String,
        title: String,
    ): SessionEntity {
        val created = apiClient.createSession(
            host = host,
            request = CreateSessionRequest(
                botId = botId,
                sessionKind = SessionKind.BTW,
                title = title,
            ),
        )
        val entity = created.toEntity(host.id)
        sessionDao.upsertSessions(listOf(entity))
        return entity
    }

    override fun observeSessionsForBot(hostProfileId: String, botId: String): Flow<List<SessionEntity>> =
        sessionDao.observeSessionsForBot(hostProfileId, botId)

    override fun observeDelegations(hostProfileId: String, parentSessionId: String): Flow<List<SessionDelegationEntity>> =
        sessionDao.observeDelegations(hostProfileId, parentSessionId)

    /** Pulls delegated child sessions (`GET /v1/sessions/{sid}/delegations`) and caches them per host. */
    override suspend fun refreshDelegations(
        host: HostProfile,
        parentSessionId: String,
    ): List<SessionDelegationView> {
        val items = apiClient.listSessionDelegations(host, parentSessionId).items
        val entities = items.map { del ->
            SessionDelegationEntity(
                hostProfileId = host.id,
                parentSessionId = parentSessionId,
                id = del.id,
                sessionId = del.sessionId,
                botId = del.botId,
                botName = del.botName.removePrefix("@"),
                botAvatarRef = del.botAvatarRef,
                originBotName = del.originBotName?.removePrefix("@"),
                title = del.title,
                brief = del.brief,
                branch = del.branch,
                status = del.status.wireValue,
                currentActivity = del.currentActivity,
                startedAt = del.startedAt,
                elapsedSeconds = del.elapsedSeconds,
                subWorkerCount = del.subWorkerCount,
                pendingInboxItemId = del.pendingDecision?.inboxItemId,
            )
        }
        sessionDao.replaceDelegationsForSession(host.id, parentSessionId, entities)
        return items
    }

    override fun observeCachedRecords(hostProfileId: String, sessionId: String): Flow<List<SessionRecordEntity>> =
        sessionDao.observeRecords(hostProfileId, sessionId)

    /**
     * Pulls records (incremental via [afterSeq] or deep-link context slice via [aroundSeq])
     * and persists them in Room with `source_kind` and extracted tool-call step metadata.
     */
    override suspend fun syncRecords(
        host: HostProfile,
        sessionId: String,
        afterSeq: Long?,
        aroundSeq: Long?,
        limit: Int,
    ): RecordSyncResult {
        val resp = apiClient.getSessionRecords(
            host = host,
            sessionId = sessionId,
            afterSeq = afterSeq,
            aroundSeq = aroundSeq,
            limit = limit,
        )
        val entities = mapRecordsToEntities(host.id, sessionId, resp.items)
        if (entities.isNotEmpty()) {
            sessionDao.upsertRecords(entities)
        }
        val latest = sessionDao.getLatestRecordSeq(host.id, sessionId) ?: 0L
        return RecordSyncResult(
            latestRecordSeq = latest,
            fetchedCount = entities.size,
            hasMoreBefore = resp.hasMoreBefore,
            hasMoreAfter = resp.hasMoreAfter,
        )
    }

    /**
     * Sends a user message with an `Idempotency-Key`, extracting `@bot` mention segments and
     * compressing any attached [images] into inline `parts: [{"type": "input_image", ...}]`.
     */
    override suspend fun sendMessage(
        host: HostProfile,
        sessionId: String,
        rawText: String,
        knownBotsByName: Map<String, String>,
        images: List<OutgoingChatImage>,
    ) {
        val textSegments = if (rawText.isNotBlank() || images.isEmpty()) {
            parseMessageSegments(rawText, knownBotsByName)
        } else {
            emptyList()
        }

        val compressedParts = if (images.isEmpty()) {
            null
        } else {
            withContext(Dispatchers.Default) {
                images.map { img ->
                    val (b64, mime) = compressImageForIngress(img.rawBytes, img.mimeTypeHint)
                    MessageInputPart.inputImage(
                        base64Data = b64,
                        mimeType = mime,
                        filename = img.filename,
                    )
                }
            }
        }

        val imageRefSegments = images.mapIndexed { index, img ->
            MessageSegment.ImageRef(
                index = index + 1, // 1-based index matching server/biz/service/session/presenter.go
                attachmentId = "att_${UUID.randomUUID().toString().take(12)}_${img.filename.take(24)}",
            )
        }

        apiClient.sendMessage(
            host = host,
            sessionId = sessionId,
            request = MessageIngressRequest(
                segments = textSegments + imageRefSegments,
                parts = compressedParts,
                deliveryMode = DeliveryMode.AUTO,
            ),
            idempotencyKey = UUID.randomUUID().toString(),
        )
    }

    override suspend fun stopGeneration(host: HostProfile, sessionId: String) {
        apiClient.stopSession(host, sessionId)
    }

    /** Opens a live Session SSE stream authenticated with a fresh 30s stream ticket. */
    override fun streamSession(
        host: HostProfile,
        sessionId: String,
        lastEventId: Long,
    ): Flow<SessionStreamUpdate> = flow {
        val ticket = apiClient.issueStreamTicket(host, StreamChannel.SESSION).ticket
        sseClient.openSessionStream(host, sessionId, ticket, lastEventId).collect { msg ->
            when (msg) {
                SseStreamMessage.Opened -> emit(SessionStreamUpdate.Connected)
                is SseStreamMessage.Event -> {
                    if (msg.isResyncRequired) {
                        val resyncEvent = runCatching {
                            ElloJson.decodeFromString(SessionResyncEvent.serializer(), msg.data)
                        }.getOrNull()
                        emit(SessionStreamUpdate.ResyncRequired(resyncEvent))
                    } else {
                        val parsed = runCatching {
                            ElloJson.decodeFromString(SessionStreamEvent.serializer(), msg.data)
                        }.getOrNull()
                        if (parsed != null) {
                            emit(SessionStreamUpdate.Event(parsed))
                        }
                    }
                }
                is SseStreamMessage.Closed -> emit(SessionStreamUpdate.Disconnected(msg.httpStatusCode, msg.cause))
            }
        }
    }

    private fun mapRecordsToEntities(
        hostProfileId: String,
        sessionId: String,
        items: List<RecordItemView>,
    ): List<SessionRecordEntity> {
        val transcriptByNodeId = SessionRecordParser.parseTranscriptViews(items)
            .associateBy { it.id }
        val stepListSerializer = ListSerializer(ai.ello.android.core.model.ParsedToolCallStep.serializer())

        return items.map { item ->
            val folded = transcriptByNodeId[item.nodeId]
            val toolJson = folded?.toolSteps?.takeIf { it.isNotEmpty() }?.let { steps ->
                ElloJson.encodeToString(stepListSerializer, steps)
            }
            SessionRecordEntity(
                hostProfileId = hostProfileId,
                sessionId = sessionId,
                nodeId = item.nodeId,
                seq = item.seq,
                kind = item.kind,
                role = item.role,
                runId = item.runId,
                sourceKind = item.sourceKind,
                hasImages = item.hasImages,
                toolStepsJson = toolJson,
                dataJson = ElloJson.encodeToString(JsonObject.serializer(), item.data),
                createdAt = item.createdAt,
            )
        }
    }

    private fun SessionView.toEntity(hostProfileId: String) = SessionEntity(
        hostProfileId = hostProfileId,
        id = id,
        botId = botId,
        botName = botName.removePrefix("@"),
        sessionKind = sessionKind.wireValue,
        harnessId = harnessId,
        title = title,
        branch = branch,
        originBotName = originBotName?.removePrefix("@"),
        parentSessionId = parentSessionId,
        lastMessagePreview = lastMessagePreview,
        latestSeq = latestSeq,
        unreadCount = unreadCount,
        pendingInboxCount = pendingInboxCount,
        pendingAskCount = pendingAskCount,
        workItemCount = workItemCount,
        activeRunId = activeRun?.id,
        activeRunStatus = activeRun?.status?.wireValue,
        revision = revision,
        updatedAt = updatedAt,
    )

    companion object {
        private val mentionRegex = Regex("@([A-Za-z0-9_-]+)")
        private const val MAX_INLINE_IMAGE_DIMENSION_PX = 1600
        private const val TARGET_INLINE_IMAGE_BYTES = 1_500_000

        /** Splits raw composer text into `Text` and `BotMention` segments for Ello's ingress API. */
        fun parseMessageSegments(
            rawText: String,
            knownBotsByName: Map<String, String>,
        ): List<MessageSegment> {
            val segments = mutableListOf<MessageSegment>()
            var cursor = 0
            for (match in mentionRegex.findAll(rawText)) {
                val botName = match.groupValues[1]
                val botId = knownBotsByName[botName] ?: continue
                if (match.range.first > cursor) {
                    segments += MessageSegment.Text(rawText.substring(cursor, match.range.first))
                }
                segments += MessageSegment.BotMention(botId = botId, name = botName)
                cursor = match.range.last + 1
            }
            if (cursor < rawText.length) {
                segments += MessageSegment.Text(rawText.substring(cursor))
            }
            if (segments.isEmpty()) {
                segments += MessageSegment.Text(rawText)
            }
            return segments
        }

        /**
         * Downscales and compresses an outgoing image on-device to <= ~1.5 MB JPEG Base64 using
         * two-pass `BitmapFactory.Options` (`inSampleSize`) and deterministic intermediate bitmap
         * recycling so high-megapixel photos transfer reliably without exhausting heap memory.
         */
        fun compressImageForIngress(
            rawBytes: ByteArray,
            mimeTypeHint: String = "image/jpeg",
        ): Pair<String, String> {
            val boundsOpts = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(rawBytes, 0, rawBytes.size, boundsOpts)

            if (
                rawBytes.size <= TARGET_INLINE_IMAGE_BYTES &&
                mimeTypeHint.startsWith("image/") &&
                boundsOpts.outWidth in 1..MAX_INLINE_IMAGE_DIMENSION_PX &&
                boundsOpts.outHeight in 1..MAX_INLINE_IMAGE_DIMENSION_PX
            ) {
                return Base64.encodeToString(rawBytes, Base64.NO_WRAP) to mimeTypeHint
            }

            val decodeOpts = BitmapFactory.Options().apply {
                inSampleSize = ElloMediaSupport.calculateInSampleSize(
                    srcWidth = boundsOpts.outWidth,
                    srcHeight = boundsOpts.outHeight,
                    reqMaxDimensionPx = MAX_INLINE_IMAGE_DIMENSION_PX,
                )
            }
            val decoded = runCatching {
                BitmapFactory.decodeByteArray(rawBytes, 0, rawBytes.size, decodeOpts)
            }.getOrNull() ?: return Base64.encodeToString(rawBytes, Base64.NO_WRAP) to mimeTypeHint.ifBlank { "image/jpeg" }

            val maxSide = max(decoded.width, decoded.height)
            val bitmap = if (maxSide > MAX_INLINE_IMAGE_DIMENSION_PX) {
                val ratio = MAX_INLINE_IMAGE_DIMENSION_PX.toFloat() / maxSide.toFloat()
                val targetW = (decoded.width * ratio).roundToInt().coerceAtLeast(1)
                val targetH = (decoded.height * ratio).roundToInt().coerceAtLeast(1)
                val scaled = Bitmap.createScaledBitmap(decoded, targetW, targetH, true)
                if (scaled !== decoded) {
                    decoded.recycle()
                }
                scaled
            } else {
                decoded
            }

            var quality = 85
            var outputBytes: ByteArray
            try {
                do {
                    val buffer = ByteArrayOutputStream()
                    bitmap.compress(Bitmap.CompressFormat.JPEG, quality, buffer)
                    outputBytes = buffer.toByteArray()
                    quality -= 15
                } while (outputBytes.size > TARGET_INLINE_IMAGE_BYTES && quality >= 40)
            } finally {
                bitmap.recycle()
            }

            return Base64.encodeToString(outputBytes, Base64.NO_WRAP) to "image/jpeg"
        }
    }
}
