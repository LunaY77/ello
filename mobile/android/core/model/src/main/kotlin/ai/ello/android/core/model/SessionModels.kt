package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive

/** Session kind (`SessionKind` in OpenAPI). */
@Serializable
enum class SessionKind {
    @SerialName("home")
    HOME,

    @SerialName("project")
    PROJECT,

    @SerialName("btw")
    BTW,

    @SerialName("delegation")
    DELEGATION,

    @SerialName("workflow")
    WORKFLOW,
}

/** Run lifecycle status (`RunStatus` in OpenAPI). */
@Serializable
enum class RunStatus {
    @SerialName("queued")
    QUEUED,

    @SerialName("running")
    RUNNING,

    @SerialName("waiting_for_user")
    WAITING_FOR_USER,

    @SerialName("waiting_for_peer")
    WAITING_FOR_PEER,

    @SerialName("completed")
    COMPLETED,

    @SerialName("failed")
    FAILED,

    @SerialName("cancelled")
    CANCELLED,

    @SerialName("interrupted")
    INTERRUPTED,
}

/** Message delivery mode (`DeliveryMode` in OpenAPI). */
@Serializable
enum class DeliveryMode {
    @SerialName("auto")
    AUTO,

    @SerialName("steer")
    STEER,

    @SerialName("queue")
    QUEUE,

    @SerialName("interrupt")
    INTERRUPT,
}

/** Message ingress disposition (`SubmissionDisposition` in OpenAPI). */
@Serializable
enum class SubmissionDisposition {
    @SerialName("started")
    STARTED,

    @SerialName("steered")
    STEERED,

    @SerialName("queued")
    QUEUED,

    @SerialName("interrupting")
    INTERRUPTING,
}

/** Summary of a session's active run (`ActiveRunSummary` in OpenAPI). */
@Serializable
data class ActiveRunSummary(
    val id: String,
    val status: RunStatus,
    @SerialName("started_at") val startedAt: String? = null,
)

/** Unified session view (`SessionResponse` in OpenAPI). */
@Serializable
data class SessionResponse(
    val id: String,
    @SerialName("session_kind") val sessionKind: SessionKind,
    @SerialName("bot_id") val botId: String,
    @SerialName("bot_name") val botName: String,
    @SerialName("harness_id") val harnessId: String,
    val title: String = "",
    val pinned: Boolean = false,
    val muted: Boolean = false,
    @SerialName("latest_seq") val latestSeq: Long = 0,
    @SerialName("last_read_seq") val lastReadSeq: Long = 0,
    @SerialName("unread_count") val unreadCount: Int = 0,
    @SerialName("queued_count") val queuedCount: Int = 0,
    @SerialName("active_run") val activeRun: ActiveRunSummary? = null,
    val revision: Int = 1,
    @SerialName("created_at") val createdAt: String,
    @SerialName("updated_at") val updatedAt: String,
)

/** `GET /v1/sessions` cursor-paginated response. */
@Serializable
data class SessionListResponse(
    val items: List<SessionResponse> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** `POST /v1/sessions` session creation payload. */
@Serializable
data class SessionCreateRequest(
    @SerialName("bot_id") val botId: String,
    @SerialName("session_kind") val sessionKind: SessionKind = SessionKind.HOME,
    val title: String = "",
)

/** Single record returned by `GET /v1/sessions/{sid}/records` (`RecordItemResponse`). */
@Serializable
data class RecordItemResponse(
    @SerialName("node_id") val nodeId: String,
    val seq: Long,
    val kind: String,
    val uri: String,
    @SerialName("created_at") val createdAt: String,
    val data: JsonObject = JsonObject(emptyMap()),
    val role: String? = null,
    @SerialName("run_id") val runId: String? = null,
    @SerialName("input_id") val inputId: String? = null,
    @SerialName("parent_node_id") val parentNodeId: String? = null,
    @SerialName("reply_to_node_id") val replyToNodeId: String? = null,
    @SerialName("is_on_active_branch") val isOnActiveBranch: Boolean = true,
)

/** `GET /v1/sessions/{sid}/records` response envelope. */
@Serializable
data class SessionRecordsResponse(
    val items: List<RecordItemResponse> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** Polymorphic message segment matching OpenAPI `MessageSegment` (`discriminator = type`). */
@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("type")
sealed class MessageSegment {
    @Serializable
    @SerialName("text")
    data class Text(val text: String) : MessageSegment()

    @Serializable
    @SerialName("bot")
    data class BotMention(
        @SerialName("bot_id") val botId: String? = null,
        val name: String? = null,
    ) : MessageSegment()

    @Serializable
    @SerialName("file")
    data class FileMention(
        val path: String,
        @SerialName("project_id") val projectId: String? = null,
        @SerialName("start_line") val startLine: Int? = null,
        @SerialName("end_line") val endLine: Int? = null,
    ) : MessageSegment()

    @Serializable
    @SerialName("chat")
    data class ChatMention(
        @SerialName("session_id") val sessionId: String,
        @SerialName("node_id") val nodeId: String? = null,
        val title: String? = null,
    ) : MessageSegment()

    @Serializable
    @SerialName("cmd")
    data class Command(
        val name: String,
        val args: String = "",
    ) : MessageSegment()

    @Serializable
    @SerialName("skill")
    data class Skill(
        val name: String,
        val source: String? = null,
    ) : MessageSegment()

    @Serializable
    @SerialName("image_ref")
    data class ImageRef(
        val index: Int,
        @SerialName("attachment_id") val attachmentId: String,
    ) : MessageSegment()
}

/** `POST /v1/sessions/{sid}/messages` request body. */
@Serializable
data class MessageIngressRequest(
    val segments: List<MessageSegment>? = null,
    @SerialName("delivery_mode") val deliveryMode: DeliveryMode = DeliveryMode.AUTO,
    @SerialName("reply_to_node_id") val replyToNodeId: String? = null,
)

/** `POST /v1/sessions/{sid}/messages` response body. */
@Serializable
data class MessageIngressResponse(
    @SerialName("session_id") val sessionId: String,
    val disposition: SubmissionDisposition,
    @SerialName("delivery_mode") val deliveryMode: DeliveryMode,
    @SerialName("input_id") val inputId: String,
    @SerialName("rendered_text") val renderedText: String,
    @SerialName("run_id") val runId: String? = null,
    @SerialName("node_id") val nodeId: String? = null,
    val replayed: Boolean = false,
)

/** `POST /v1/sessions/{sid}/stop` response body. */
@Serializable
data class StopSessionResponse(
    @SerialName("session_id") val sessionId: String,
    val stopped: Boolean,
    @SerialName("run_id") val runId: String? = null,
    val status: RunStatus? = null,
)

/** Parsed chat bubble payload extracted from a DAG v4 [RecordItemResponse] or cached Room record. */
data class ParsedSessionRecord(
    val isUser: Boolean,
    val markdownText: String,
    val thinkingText: String = "",
)

/**
 * Unpacks Ello DAG v4 session records (`records_v4.py` `ItemDataV4` where `kind == "item"` and
 * message payloads live under `data["item"]["content"]`), while preserving fallback compatibility
 * for flat legacy fields (`rendered_text`, `text`, `content`, `parts`).
 */
object SessionRecordParser {

    /**
     * Parses a session record's [kind], [role], and [data] into a displayable [ParsedSessionRecord],
     * or returns `null` for non-display records (e.g., `session.created`, `run.started`, system prompts,
     * raw tool calls, or empty records).
     */
    fun parse(kind: String, role: String?, data: JsonObject): ParsedSessionRecord? {
        val nestedItem = data["item"] as? JsonObject
        if (nestedItem != null) {
            return parseNestedItemV4(recordRole = role, item = nestedItem, outerData = data)
        }

        val isUser = role == "user" || kind == "user_message"
        val isAssistant = role == "assistant" || kind == "assistant_message"
        if (!isUser && !isAssistant) return null

        val text = extractFlatText(data)
        val thinking = data["thinking"]?.jsonPrimitive?.contentOrNull.orEmpty()
        if (text.isBlank() && thinking.isBlank()) return null

        return ParsedSessionRecord(
            isUser = isUser,
            markdownText = text,
            thinkingText = thinking,
        )
    }

    private fun parseNestedItemV4(
        recordRole: String?,
        item: JsonObject,
        outerData: JsonObject,
    ): ParsedSessionRecord? {
        val itemType = (item["type"] as? JsonPrimitive)?.contentOrNull

        if (itemType == "reasoning") {
            val summaryText = extractReasoningSummary(item["summary"])
            if (summaryText.isBlank()) return null
            return ParsedSessionRecord(
                isUser = false,
                markdownText = "",
                thinkingText = summaryText,
            )
        }

        // Only render user/assistant message items; skip function_call / function_call_output / system.
        if (itemType != null && itemType != "message") return null

        val effectiveRole = (item["role"] as? JsonPrimitive)?.contentOrNull ?: recordRole
        val isUser = effectiveRole == "user"
        val isAssistant = effectiveRole == "assistant"
        if (!isUser && !isAssistant) return null

        val text = extractContentElement(item["content"])
            .ifBlank { extractFlatText(item) }
        val thinking = (item["thinking"] as? JsonPrimitive)?.contentOrNull
            ?: (outerData["thinking"] as? JsonPrimitive)?.contentOrNull
            ?: ""
        if (text.isBlank() && thinking.isBlank()) return null

        return ParsedSessionRecord(
            isUser = isUser,
            markdownText = text,
            thinkingText = thinking,
        )
    }

    private fun extractFlatText(data: JsonObject): String {
        (data["rendered_text"] as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() }?.let { return it }
        (data["text"] as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() }?.let { return it }
        extractContentElement(data["content"]).takeIf { it.isNotBlank() }?.let { return it }
        extractContentElement(data["parts"]).takeIf { it.isNotBlank() }?.let { return it }
        return ""
    }

    /**
     * Matches backend `ello_agent.messages.content_text`: handles raw strings and `ContentPart`
     * arrays (`input_text`, `output_text`, `refusal`, or generic `text`/`content` objects),
     * joining multi-part text blocks with `\n\n`.
     */
    private fun extractContentElement(element: JsonElement?): String {
        return when (element) {
            is JsonPrimitive -> if (element.isString) element.content else ""
            is JsonArray -> element.mapNotNull { part ->
                when (part) {
                    is JsonPrimitive -> if (part.isString) part.content.takeIf { it.isNotBlank() } else null
                    is JsonObject -> {
                        val partType = (part["type"] as? JsonPrimitive)?.contentOrNull
                        when (partType) {
                            "input_text", "output_text" ->
                                (part["text"] as? JsonPrimitive)?.contentOrNull
                            "refusal" ->
                                (part["refusal"] as? JsonPrimitive)?.contentOrNull
                                    ?: (part["text"] as? JsonPrimitive)?.contentOrNull
                            else ->
                                (part["text"] as? JsonPrimitive)?.contentOrNull
                                    ?: (part["content"] as? JsonPrimitive)?.contentOrNull
                        }?.takeIf { it.isNotBlank() }
                    }
                    else -> null
                }
            }.joinToString("\n\n")
            else -> ""
        }
    }

    private fun extractReasoningSummary(element: JsonElement?): String {
        val summaryArray = element as? JsonArray ?: return ""
        return summaryArray.mapNotNull { part ->
            when (part) {
                is JsonPrimitive -> if (part.isString) part.content.takeIf { it.isNotBlank() } else null
                is JsonObject -> (part["text"] as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() }
                else -> null
            }
        }.joinToString("\n\n")
    }
}

/**
 * Strictly separates persistent SQLite DAG record sequence numbers ([lastRecordSeq], used ONLY
 * for `GET /v1/sessions/{sid}/records?after_seq=...`) from ephemeral in-memory `SessionEventBus`
 * SSE frame sequence numbers ([lastSseEventSeq], used ONLY for `/v1/sessions/{sid}/stream`
 * `Last-Event-ID`).
 *
 * Keeping the two namespaces independent prevents `cursor_ahead` on initial stream subscribe and
 * ensures newly persisted assistant records (e.g. `recordSeq = 6`) are never skipped after a high
 * streaming token count (e.g. `sseEventSeq = 500`).
 */
class SessionCursorTracker {
    /** Highest persisted DAG record sequence cached locally for `/records?after_seq=`. */
    var lastRecordSeq: Long = 0L
        private set

    /** Highest ephemeral SessionEventBus SSE frame sequence observed on `/stream`. */
    var lastSseEventSeq: Long = 0L
        private set

    fun reset() {
        lastRecordSeq = 0L
        lastSseEventSeq = 0L
    }

    /** Advances [lastRecordSeq] after syncing `/records`; returns `true` if newer records arrived. */
    fun onRecordsSynced(latestRecordSeq: Long): Boolean {
        val advanced = latestRecordSeq > lastRecordSeq
        if (advanced) {
            lastRecordSeq = latestRecordSeq
        }
        return advanced
    }

    /** Advances [lastSseEventSeq] on a live `/stream` SSE event without touching [lastRecordSeq]. */
    fun onSseEvent(eventSeq: Long) {
        if (eventSeq > lastSseEventSeq) {
            lastSseEventSeq = eventSeq
        }
    }

    /**
     * Re-aligns ONLY [lastSseEventSeq] to `SessionResyncEvent.latest_seq` on `resync_required`,
     * leaving [lastRecordSeq] intact so the caller can recover every missed DAG record cleanly.
     */
    fun onSseResyncRequired(serverLatestSseSeq: Long?) {
        lastSseEventSeq = (serverLatestSseSeq ?: 0L).coerceAtLeast(0L)
    }
}
