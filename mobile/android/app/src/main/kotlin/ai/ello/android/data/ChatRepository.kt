package ai.ello.android.data

import ai.ello.android.core.database.SessionDao
import ai.ello.android.core.database.SessionEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.model.DeliveryMode
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.MessageIngressRequest
import ai.ello.android.core.model.MessageSegment
import ai.ello.android.core.model.SessionCreateRequest
import ai.ello.android.core.model.SessionKind
import ai.ello.android.core.model.SessionResyncEvent
import ai.ello.android.core.model.SessionStreamEvent
import ai.ello.android.core.model.StreamChannel
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.core.network.SseStreamClient
import ai.ello.android.core.network.SseStreamMessage
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.serialization.json.JsonObject
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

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
)

/**
 * Handles session resolution, historical record caching in Room, idempotent message sending,
 * generation stop, and single-session SSE streaming (`/v1/sessions/{sid}/stream`).
 */
@Singleton
class ChatRepository @Inject constructor(
    private val apiClient: ElloApiClient,
    private val sseClient: SseStreamClient,
    private val sessionDao: SessionDao,
) {
    /** Returns the bot's home/latest session, creating a home session if none exists yet. */
    suspend fun resolveOrCreateBotSession(
        host: HostProfile,
        botId: String,
    ): SessionEntity {
        val list = apiClient.listSessions(host, botId).items
        val chosen = list.firstOrNull { it.sessionKind == SessionKind.HOME }
            ?: list.firstOrNull()
            ?: apiClient.createSession(
                host = host,
                request = SessionCreateRequest(botId = botId, sessionKind = SessionKind.HOME),
            )

        val entity = SessionEntity(
            hostProfileId = host.id,
            id = chosen.id,
            botId = chosen.botId,
            botName = chosen.botName,
            sessionKind = ElloJson.encodeToString(SessionKind.serializer(), chosen.sessionKind).trim('"'),
            harnessId = chosen.harnessId,
            title = chosen.title,
            latestSeq = chosen.latestSeq,
            unreadCount = chosen.unreadCount,
            activeRunId = chosen.activeRun?.id,
            activeRunStatus = chosen.activeRun?.status?.name?.lowercase(),
            revision = chosen.revision,
            updatedAt = chosen.updatedAt,
        )
        sessionDao.upsertSessions(listOf(entity))
        return entity
    }

    fun observeCachedRecords(hostProfileId: String, sessionId: String): Flow<List<SessionRecordEntity>> =
        sessionDao.observeRecords(hostProfileId, sessionId)

    /** Pulls missing records after [afterSeq] (or full initial page) and caches them in Room. */
    suspend fun syncRecords(
        host: HostProfile,
        sessionId: String,
        afterSeq: Long? = null,
    ): RecordSyncResult {
        val resp = apiClient.getSessionRecords(host, sessionId, afterSeq = afterSeq, limit = 100)
        val entities = resp.items.map { item ->
            SessionRecordEntity(
                hostProfileId = host.id,
                sessionId = sessionId,
                nodeId = item.nodeId,
                seq = item.seq,
                kind = item.kind,
                role = item.role,
                runId = item.runId,
                dataJson = ElloJson.encodeToString(JsonObject.serializer(), item.data),
                createdAt = item.createdAt,
            )
        }
        if (entities.isNotEmpty()) {
            sessionDao.upsertRecords(entities)
        }
        val latest = sessionDao.getLatestRecordSeq(host.id, sessionId) ?: 0L
        return RecordSyncResult(latestRecordSeq = latest, fetchedCount = entities.size)
    }

    /** Sends a user message with an `Idempotency-Key`, extracting `@bot` mention tokens into structured segments. */
    suspend fun sendMessage(
        host: HostProfile,
        sessionId: String,
        rawText: String,
        knownBotsByName: Map<String, String>,
    ) {
        val segments = parseMessageSegments(rawText, knownBotsByName)
        apiClient.sendMessage(
            host = host,
            sessionId = sessionId,
            request = MessageIngressRequest(
                segments = segments,
                deliveryMode = DeliveryMode.AUTO,
            ),
            idempotencyKey = UUID.randomUUID().toString(),
        )
    }

    suspend fun stopGeneration(host: HostProfile, sessionId: String) {
        apiClient.stopSession(host, sessionId)
    }

    /** Opens a live Session SSE stream authenticated with a fresh 30s stream ticket. */
    fun streamSession(
        host: HostProfile,
        sessionId: String,
        lastEventId: Long,
    ): Flow<SessionStreamUpdate> = flow {
        val ticket = apiClient.issueStreamTicket(host, StreamChannel.SESSION).ticket
        sseClient.openSessionStream(host, sessionId, ticket, lastEventId).collect { msg ->
            when (msg) {
                SseStreamMessage.Opened -> emit(SessionStreamUpdate.Connected)
                is SseStreamMessage.Event -> {
                    if (msg.type == "resync_required") {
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

    companion object {
        private val mentionRegex = Regex("@([A-Za-z0-9_-]+)")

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
    }
}
