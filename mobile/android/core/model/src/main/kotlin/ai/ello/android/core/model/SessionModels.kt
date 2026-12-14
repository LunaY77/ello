package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.json.JsonObject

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
        val uri: String? = null,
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
