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
import java.util.Locale

/**
 * Session kind (`SessionKind` in OpenAPI: `home`, `project`, `btw`, `delegation`, `automation`),
 * with [UNKNOWN] fallback for forward compatibility.
 */
@Serializable(with = SessionKindSerializer::class)
enum class SessionKind(val wireValue: String) {
    HOME("home"),
    PROJECT("project"),
    BTW("btw"),
    DELEGATION("delegation"),
    AUTOMATION("automation"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<SessionKind> = entries.filter { it != UNKNOWN }

        fun fromWire(raw: String): SessionKind =
            knownEntries().firstOrNull { it.wireValue == raw } ?: UNKNOWN
    }
}

object SessionKindSerializer : FallbackEnumSerializer<SessionKind>(
    serialName = "ai.ello.android.core.model.SessionKind",
    wireValueOf = { it.wireValue },
    entries = SessionKind.entries,
    fallback = SessionKind.UNKNOWN,
)

/** Run lifecycle status (`RunStatus` in OpenAPI), with unknown fallback. */
@Serializable(with = RunStatusSerializer::class)
enum class RunStatus(val wireValue: String) {
    QUEUED("queued"),
    RUNNING("running"),
    WAITING_FOR_USER("waiting_for_user"),
    WAITING_FOR_PEER("waiting_for_peer"),
    COMPLETED("completed"),
    FAILED("failed"),
    CANCELLED("cancelled"),
    INTERRUPTED("interrupted"),
    UNKNOWN("unknown"),
    ;

    val isActive: Boolean
        get() = this == QUEUED || this == RUNNING || this == WAITING_FOR_USER || this == WAITING_FOR_PEER

    companion object {
        private val activeWireStatuses = setOf(
            "queued",
            "running",
            "waiting_for_user",
            "waiting_for_peer",
        )

        fun knownEntries(): List<RunStatus> = entries.filter { it != UNKNOWN }

        fun isActiveWireStatus(raw: String?): Boolean =
            raw?.trim()?.lowercase(Locale.ROOT) in activeWireStatuses
    }
}

object RunStatusSerializer : FallbackEnumSerializer<RunStatus>(
    serialName = "ai.ello.android.core.model.RunStatus",
    wireValueOf = { it.wireValue },
    entries = RunStatus.entries,
    fallback = RunStatus.UNKNOWN,
)

/** Message delivery mode (`DeliveryMode` in OpenAPI), with unknown fallback. */
@Serializable(with = DeliveryModeSerializer::class)
enum class DeliveryMode(val wireValue: String) {
    AUTO("auto"),
    STEER("steer"),
    QUEUE("queue"),
    INTERRUPT("interrupt"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<DeliveryMode> = entries.filter { it != UNKNOWN }
    }
}

object DeliveryModeSerializer : FallbackEnumSerializer<DeliveryMode>(
    serialName = "ai.ello.android.core.model.DeliveryMode",
    wireValueOf = { it.wireValue },
    entries = DeliveryMode.entries,
    fallback = DeliveryMode.UNKNOWN,
)

/** Message ingress disposition (`SubmissionDisposition` in OpenAPI), with unknown fallback. */
@Serializable(with = SubmissionDispositionSerializer::class)
enum class SubmissionDisposition(val wireValue: String) {
    STARTED("started"),
    STEERED("steered"),
    QUEUED("queued"),
    INTERRUPTING("interrupting"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<SubmissionDisposition> = entries.filter { it != UNKNOWN }
    }
}

object SubmissionDispositionSerializer : FallbackEnumSerializer<SubmissionDisposition>(
    serialName = "ai.ello.android.core.model.SubmissionDisposition",
    wireValueOf = { it.wireValue },
    entries = SubmissionDisposition.entries,
    fallback = SubmissionDisposition.UNKNOWN,
)

/** Child delegation session status (`DelegationStatus` in OpenAPI). */
@Serializable(with = DelegationStatusSerializer::class)
enum class DelegationStatus(val wireValue: String) {
    NEEDS_YOU("needs_you"),
    RUNNING("running"),
    FAILED("failed"),
    COMPLETED("completed"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<DelegationStatus> = entries.filter { it != UNKNOWN }

        fun fromWire(raw: String): DelegationStatus =
            knownEntries().firstOrNull { it.wireValue == raw } ?: UNKNOWN
    }
}

object DelegationStatusSerializer : FallbackEnumSerializer<DelegationStatus>(
    serialName = "ai.ello.android.core.model.DelegationStatus",
    wireValueOf = { it.wireValue },
    entries = DelegationStatus.entries,
    fallback = DelegationStatus.UNKNOWN,
)

/** Pending decision summary attached to a delegated child session (`DelegationPendingDecisionView`). */
@Serializable
data class DelegationPendingDecisionView(
    @SerialName("ask_id") val askId: String,
    @SerialName("inbox_item_id") val inboxItemId: String,
    val question: String,
    val options: List<WorkItemAskOptionView> = emptyList(),
    val revision: Long = 1L,
    @SerialName("args_hash") val argsHash: String? = null,
)

/** Child delegation session summary returned by `GET /v1/sessions/{sid}/delegations` (`SessionDelegationView`). */
@Serializable
data class SessionDelegationView(
    val id: String,
    @SerialName("session_id") val sessionId: String,
    @SerialName("bot_id") val botId: String,
    @SerialName("bot_name") val botName: String,
    @SerialName("bot_avatar_ref") val botAvatarRef: String? = null,
    @SerialName("origin_bot_name") val originBotName: String? = null,
    val title: String,
    val brief: String? = null,
    val branch: String? = null,
    @SerialName("task_id") val taskId: String? = null,
    val status: DelegationStatus = DelegationStatus.RUNNING,
    @SerialName("current_activity") val currentActivity: String? = null,
    @SerialName("started_at") val startedAt: String = "",
    @SerialName("elapsed_seconds") val elapsedSeconds: Long = 0L,
    @SerialName("sub_worker_count") val subWorkerCount: Int = 0,
    @SerialName("pending_decision") val pendingDecision: DelegationPendingDecisionView? = null,
)

/** `GET /v1/sessions/{sid}/delegations` response envelope (`SessionDelegationsResponse` in OpenAPI). */
@Serializable
data class SessionDelegationsResponse(
    val items: List<SessionDelegationView> = emptyList(),
)

/** Summary of a session's active run (`ActiveRunSummary` in OpenAPI). */
@Serializable
data class ActiveRunSummary(
    val id: String,
    val status: RunStatus,
    @SerialName("started_at") val startedAt: String? = null,
    @SerialName("current_activity") val currentActivity: String? = null,
)

/** Unified session view (`SessionView` in OpenAPI). */
@Serializable
data class SessionView(
    val id: String,
    @SerialName("session_kind") val sessionKind: SessionKind,
    @SerialName("bot_id") val botId: String,
    @SerialName("bot_name") val botName: String,
    @SerialName("harness_id") val harnessId: String = "native",
    val title: String = "",
    val branch: String? = null,
    @SerialName("last_message_preview") val lastMessagePreview: String = "",
    @SerialName("origin_bot_id") val originBotId: String? = null,
    @SerialName("origin_bot_name") val originBotName: String? = null,
    @SerialName("parent_session_id") val parentSessionId: String? = null,
    @SerialName("origin_automation_id") val originAutomationId: String? = null,
    @SerialName("origin_automation_name") val originAutomationName: String? = null,
    val pinned: Boolean = false,
    val muted: Boolean = false,
    val ephemeral: Boolean = false,
    @SerialName("latest_seq") val latestSeq: Long = 0L,
    @SerialName("last_read_seq") val lastReadSeq: Long = 0L,
    @SerialName("unread_count") val unreadCount: Int = 0,
    @SerialName("queued_count") val queuedCount: Int = 0,
    @SerialName("pending_inbox_count") val pendingInboxCount: Int = 0,
    @SerialName("pending_ask_count") val pendingAskCount: Int = 0,
    @SerialName("work_item_count") val workItemCount: Int = 0,
    @SerialName("active_run") val activeRun: ActiveRunSummary? = null,
    val revision: Long = 1L,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

typealias SessionResponse = SessionView

/** `GET /v1/sessions` cursor-paginated response (`SessionListResponse` in OpenAPI). */
@Serializable
data class SessionListResponse(
    val items: List<SessionView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
    val total: Int = 0,
)

/** `POST /v1/sessions` session creation payload (`CreateSessionRequest` in OpenAPI). */
@Serializable
data class CreateSessionRequest(
    @SerialName("bot_id") val botId: String,
    @SerialName("session_kind") val sessionKind: SessionKind = SessionKind.HOME,
    val title: String = "",
)

typealias SessionCreateRequest = CreateSessionRequest

/** Single DAG journal record returned by `GET /v1/sessions/{sid}/records` (`RecordItemView` in OpenAPI). */
@Serializable
data class RecordItemView(
    @SerialName("node_id") val nodeId: String,
    val seq: Long,
    val kind: String,
    val uri: String = "",
    @SerialName("created_at") val createdAt: String,
    val data: JsonObject = JsonObject(emptyMap()),
    val role: String? = null,
    @SerialName("run_id") val runId: String? = null,
    @SerialName("input_id") val inputId: String? = null,
    @SerialName("parent_node_id") val parentNodeId: String? = null,
    @SerialName("reply_to_node_id") val replyToNodeId: String? = null,
    @SerialName("source_kind") val sourceKind: String? = null,
    @SerialName("source_connector_id") val sourceConnectorId: String? = null,
    @SerialName("git_checkpoint_ref") val gitCheckpointRef: String? = null,
    @SerialName("has_file_changes") val hasFileChanges: Boolean = false,
    @SerialName("has_file_changes_after") val hasFileChangesAfter: Boolean = false,
    @SerialName("has_images") val hasImages: Boolean = false,
    @SerialName("token_estimate") val tokenEstimate: Int = 0,
    @SerialName("is_on_active_branch") val isOnActiveBranch: Boolean = true,
)

typealias RecordItemResponse = RecordItemView

/** `GET /v1/sessions/{sid}/records` response envelope (`SessionRecordsResponse` in OpenAPI). */
@Serializable
data class SessionRecordsResponse(
    val items: List<RecordItemView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("has_more_before") val hasMoreBefore: Boolean = false,
    @SerialName("has_more_after") val hasMoreAfter: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/**
 * Flat segment representation matching OpenAPI `MessageSegmentInput` (`server/biz/service/session/presenter.go`).
 */
@Serializable
data class MessageSegmentInput(
    val type: String,
    val text: String? = null,
    @SerialName("bot_id") val botId: String? = null,
    val name: String? = null,
    val path: String? = null,
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("start_line") val startLine: Int? = null,
    @SerialName("end_line") val endLine: Int? = null,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("node_id") val nodeId: String? = null,
    val title: String? = null,
    val args: String? = null,
    val source: String? = null,
    val index: Int? = null,
    @SerialName("attachment_id") val attachmentId: String? = null,
)

/**
 * Strongly typed message segment union serializing into exact `MessageSegmentInput` subsets.
 */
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

    /** 1-based [index] referencing the corresponding `input_image` entry in [MessageIngressRequest.parts]. */
    @Serializable
    @SerialName("image_ref")
    data class ImageRef(
        val index: Int,
        @SerialName("attachment_id") val attachmentId: String,
    ) : MessageSegment()
}

/**
 * Inline multimodal content part inside [MessageIngressRequest.parts], matching
 * `server/biz/service/harness/core/multimodal.go` (`type = "input_image"` + `data:<mime>;base64,...`).
 */
@Serializable
data class MessageInputPart(
    val type: String = "input_image",
    @SerialName("image_url") val imageUrl: String? = null,
    val filename: String? = null,
    val text: String? = null,
) {
    companion object {
        fun inputImage(
            base64Data: String,
            mimeType: String = "image/jpeg",
            filename: String? = null,
        ): MessageInputPart {
            val cleanMime = mimeType.ifBlank { "image/jpeg" }
            val dataUrl = if (base64Data.startsWith("data:", ignoreCase = true)) {
                base64Data
            } else {
                "data:$cleanMime;base64,$base64Data"
            }
            return MessageInputPart(
                type = "input_image",
                imageUrl = dataUrl,
                filename = filename,
            )
        }
    }
}

/** `POST /v1/sessions/{sid}/messages` request body (`SendSessionMessageRequest` in OpenAPI). */
@Serializable
data class MessageIngressRequest(
    val segments: List<MessageSegment>? = null,
    val parts: List<MessageInputPart>? = null,
    @SerialName("delivery_mode") val deliveryMode: DeliveryMode = DeliveryMode.AUTO,
    @SerialName("reply_to_node_id") val replyToNodeId: String? = null,
)

/** `POST /v1/sessions/{sid}/messages` response body (`MessageIngressResponse` in OpenAPI). */
@Serializable
data class MessageIngressResponse(
    @SerialName("session_id") val sessionId: String,
    val disposition: SubmissionDisposition,
    @SerialName("delivery_mode") val deliveryMode: DeliveryMode,
    @SerialName("input_id") val inputId: String,
    @SerialName("rendered_text") val renderedText: String,
    @SerialName("run_id") val runId: String? = null,
    @SerialName("node_id") val nodeId: String? = null,
    @SerialName("queue_item_id") val queueItemId: String? = null,
    val replayed: Boolean = false,
)

/** `POST /v1/sessions/{sid}/stop` response body (`StopSessionView` in OpenAPI). */
@Serializable
data class StopSessionView(
    @SerialName("session_id") val sessionId: String,
    val stopped: Boolean,
    @SerialName("run_id") val runId: String? = null,
    val status: RunStatus? = null,
)

typealias StopSessionResponse = StopSessionView

/** Tool category used for folding consecutive process summaries (`读取 N 个文件 · 运行 M 条命令`). */
enum class ProcessToolCategory {
    READ,
    COMMAND,
    OTHER,
}

/** Preserved `function_call` + `function_call_output` step for Paseo `60% / 95%` detail drawer. */
@Serializable
data class ParsedToolCallStep(
    val callId: String,
    val toolName: String,
    val actionTitle: String,
    val argumentsJson: String = "",
    val output: String = "",
    val finished: Boolean = true,
    val isError: Boolean = false,
    val durationSeconds: Double? = null,
)

/** Parsed inline image attachment extracted from `input_image` content blocks. */
@Serializable
data class ParsedImageAttachment(
    val imageUrl: String? = null,
    val filename: String? = null,
)

/** Single displayable record or merged transcript turn produced by [SessionRecordParser]. */
data class ParsedSessionRecord(
    val id: String = "",
    val seq: Long = 0L,
    val runId: String? = null,
    val isUser: Boolean,
    val markdownText: String,
    val thinkingText: String = "",
    val processSummary: String = "",
    val toolSteps: List<ParsedToolCallStep> = emptyList(),
    val images: List<ParsedImageAttachment> = emptyList(),
    val isNeedsYouAnchor: Boolean = false,
)

/**
 * Pure transcript filter and unpacker aligned 1:1 with desktop `deck-live-helpers.ts`
 * and `server/biz/service/session/journal` record structure:
 * - Filters `system.notice` / `session.activity` (`kind != "item"` for structured journal rows);
 * - Filters internal `item_*` / `work_item_*` tool calls and their `function_call_output`s;
 * - Filters internal wake headers (`work_item_ask_answered`, `work_item_comment`, `mailbox`,
 *   `event_wait`) without swallowing user-typed `[work_item_*]` text when `source_kind` is `"app"` / `"connector"`;
 * - Unwraps `<event kind="...">\n...\n</event>` envelopes and strips protocol metadata lines;
 * - Retains `function_call` and `function_call_output` pairs for the Paseo `60% / 95%` tool drawer
 *   while folding consecutive `reasoning` + tool steps into concise summaries;
 * - Extracts multimodal `input_image` parts.
 */
object SessionRecordParser {
    private val eventOpenRegex = Regex("^<event((?:\\s+[\\w.-]+=\"[^\"]*\")*)\\s*>\\s*$")
    private val eventKindAttrRegex = Regex("\\bkind=\"([^\"]*)\"")
    private val eventFileExtraRegex = Regex("^\\[file] (.+?) \\((.+), (\\d+) bytes\\)$")
    private val eventCarriedExtraRegex = Regex("^\\[earlier message from you, sent ([^\\]]+)] ?(.*)$")
    private val eventScheduleExtraRegex = Regex("^\\[schedule] (.+)$")
    private val eventSentBeforeExtraRegex = Regex("^\\[sent before, ([^\\]]+)] ?(.*)$")
    private val eventDelegationExtraRegex = Regex("^\\[delegation (\\S+) (\\S+) (\\S+)]$")
    private val eventApprovalExtraRegex = Regex("^\\[approval (\\S+) (\\S+)]$")

    private val internalWakeSourceKinds = setOf(
        "work_item_ask_answered",
        "work_item_comment",
        "mailbox",
        "event_wait",
    )
    private val workItemWakeHeaderRegex =
        Regex("^\\[work_item_(?:ask_answered|comment)]\\s*(.*)$", RegexOption.IGNORE_CASE)
    private val workItemWakeItemRegex = Regex("(?:^|\\s)item=([^\\s(]+)", RegexOption.IGNORE_CASE)
    private val workItemWakeStatusRegex = Regex("(?:^|\\s)status=([^\\s]+)", RegexOption.IGNORE_CASE)
    private val workItemWakeCommentIdRegex = Regex("(?:^|\\s)comment_id=([^\\s]+)", RegexOption.IGNORE_CASE)
    private val mailWakeHeaderRegex =
        Regex("^\\[mail:[\\w.-]+]\\s+.*\\b(?:from|id)=\\S+.*$", RegexOption.IGNORE_CASE)
    private val eventWaitWakeHeaderRegex =
        Regex("^\\[event_wait:[\\w.-]+](?:\\s+.*)?$", RegexOption.IGNORE_CASE)

    /** Input envelope for sequence-level transcript folding across `RecordItemView` or Room entities. */
    data class RawRecordInput(
        val nodeId: String,
        val seq: Long,
        val kind: String,
        val role: String?,
        val runId: String?,
        val sourceKind: String?,
        val data: JsonObject,
    )

    /**
     * Projects an ordered list of session records into clean chat items, merging consecutive
     * `reasoning` + `function_call` + `function_call_output` steps into folded process traces
     * and pairing tool calls with their outputs by `call_id`.
     */
    fun parseTranscriptViews(
        records: List<RecordItemView>,
        pendingQuestionPrompt: String? = null,
    ): List<ParsedSessionRecord> {
        val inputs = records.map { rec ->
            RawRecordInput(
                nodeId = rec.nodeId,
                seq = rec.seq,
                kind = rec.kind,
                role = rec.role,
                runId = rec.runId,
                sourceKind = rec.sourceKind,
                data = rec.data,
            )
        }
        return parseTranscript(inputs, pendingQuestionPrompt = pendingQuestionPrompt)
    }

    fun parseTranscript(
        records: List<RawRecordInput>,
        pendingQuestionPrompt: String? = null,
    ): List<ParsedSessionRecord> {
        val sorted = records.sortedBy { it.seq }
        val activePrompt = pendingQuestionPrompt?.trim()?.takeIf { it.isNotEmpty() }

        var targetNeedsYouAskSeq: Long? = null
        if (activePrompt != null) {
            for (rec in sorted) {
                if (rec.kind != "item") continue
                val item = rec.data["item"] as? JsonObject ?: continue
                val type = item.stringOrNull("type")
                val name = item.stringOrNull("name")
                if (type == "function_call" && name == "ask_user") {
                    targetNeedsYouAskSeq = rec.seq
                }
            }
        }

        // Pre-index function_call_output by call_id so every retained function_call carries its output.
        val outputsByCallId = LinkedHashMap<String, Pair<String, Boolean>>()
        val ignoredInternalCallIds = HashSet<String>()
        for (rec in sorted) {
            if (rec.kind != "item") continue
            val item = rec.data["item"] as? JsonObject ?: continue
            when (item.stringOrNull("type")) {
                "function_call" -> {
                    val callId = item.stringOrNull("call_id").orEmpty()
                    val name = item.stringOrNull("name").orEmpty()
                    if (isInternalHiddenToolCall(name)) {
                        if (callId.isNotEmpty()) ignoredInternalCallIds += callId
                    }
                }
                "function_call_output" -> {
                    val callId = item.stringOrNull("call_id").orEmpty()
                    if (callId.isNotEmpty() && callId !in ignoredInternalCallIds) {
                        val outputText = extractFunctionCallOutputText(item["output"])
                        val isError = (item["is_error"] as? JsonPrimitive)?.contentOrNull == "true"
                        outputsByCallId[callId] = outputText to isError
                    }
                }
            }
        }

        data class ProcessAccumulator(
            val firstNodeId: String,
            val firstSeq: Long,
            val runId: String?,
            val thoughts: MutableList<String> = mutableListOf(),
            var thoughtCount: Int = 0,
            var readCount: Int = 0,
            var cmdCount: Int = 0,
            var otherCount: Int = 0,
            val steps: MutableList<ParsedToolCallStep> = mutableListOf(),
        ) {
            fun buildSummary(): String {
                val parts = mutableListOf<String>()
                if (thoughtCount > 0) parts += "已思考"
                if (readCount > 0) parts += "读取了 $readCount 个文件"
                if (cmdCount > 0) parts += "运行了 $cmdCount 条命令"
                if (otherCount > 0) parts += "执行了 $otherCount 项操作"
                return parts.joinToString(" · ")
            }
        }

        val out = mutableListOf<ParsedSessionRecord>()
        var bucket: ProcessAccumulator? = null

        fun flushStandaloneBucket() {
            val b = bucket ?: return
            bucket = null
            val summary = b.buildSummary()
            if (summary.isNotEmpty() || b.steps.isNotEmpty() || b.thoughts.isNotEmpty()) {
                out += ParsedSessionRecord(
                    id = "proc:${b.firstNodeId}:${b.firstSeq}",
                    seq = b.firstSeq,
                    runId = b.runId,
                    isUser = false,
                    markdownText = "",
                    thinkingText = b.thoughts.joinToString("\n\n"),
                    processSummary = summary,
                    toolSteps = b.steps.toList(),
                )
            }
        }

        for (rec in sorted) {
            // Strictly drop system.notice / session.activity; allow flat fallback records only when kind is *_message.
            if (rec.kind != "item") {
                if (rec.kind == "user_message" || rec.kind == "assistant_message") {
                    val flat = parse(rec.kind, rec.role, rec.data, rec.sourceKind)
                    if (flat != null) {
                        flushStandaloneBucket()
                        out += flat.copy(id = rec.nodeId, seq = rec.seq, runId = rec.runId)
                    }
                }
                continue
            }

            val meta = rec.data["meta"] as? JsonObject
            val effectiveRunId = rec.runId ?: meta?.stringOrNull("run_id")
            val metaEventKind = (meta?.get("event") as? JsonObject)?.stringOrNull("kind")
            val item = rec.data["item"] as? JsonObject
            if (item == null) {
                val flat = parse(rec.kind, rec.role, rec.data, rec.sourceKind)
                if (flat != null) {
                    flushStandaloneBucket()
                    out += flat.copy(id = rec.nodeId, seq = rec.seq, runId = effectiveRunId)
                }
                continue
            }

            when (item.stringOrNull("type")) {
                "message" -> {
                    val effectiveRole = item.stringOrNull("role") ?: rec.role
                    when (effectiveRole) {
                        "user" -> {
                            val images = extractImageAttachments(item["content"])
                            val rawText = extractUserInputText(item["content"]).ifBlank { extractFlatText(item) }
                            val unwrapped = unwrapCleanUserMessage(
                                rawText = rawText,
                                metaEventKind = metaEventKind,
                                sourceKind = rec.sourceKind,
                            )
                            if (unwrapped == null && images.isEmpty()) continue
                            // Even with images, if sourceKind explicitly marks an internal wake, skip it.
                            if (isExplicitInternalWake(metaEventKind, rec.sourceKind)) continue

                            flushStandaloneBucket()
                            out += ParsedSessionRecord(
                                id = rec.nodeId,
                                seq = rec.seq,
                                runId = effectiveRunId,
                                isUser = true,
                                markdownText = unwrapped.orEmpty(),
                                images = images,
                            )
                        }
                        "assistant" -> {
                            val text = extractAssistantOutputText(item["content"]).ifBlank { extractFlatText(item) }
                            val images = extractImageAttachments(item["content"])
                            val inlineThinking = item.stringOrNull("thinking")
                                ?: rec.data.stringOrNull("thinking")
                                ?: ""
                            if (text.isBlank() && images.isEmpty() && inlineThinking.isBlank()) continue

                            // Fold preceding process bucket of the same run directly onto this assistant message!
                            val attachedBucket = if (bucket != null && bucket!!.runId == effectiveRunId) {
                                val b = bucket
                                bucket = null
                                b
                            } else {
                                flushStandaloneBucket()
                                null
                            }

                            val mergedThinking = buildList {
                                attachedBucket?.thoughts?.filter { it.isNotBlank() }?.let { addAll(it) }
                                if (inlineThinking.isNotBlank()) add(inlineThinking)
                            }.joinToString("\n\n")

                            out += ParsedSessionRecord(
                                id = rec.nodeId,
                                seq = rec.seq,
                                runId = effectiveRunId,
                                isUser = false,
                                markdownText = text,
                                thinkingText = mergedThinking,
                                processSummary = attachedBucket?.buildSummary().orEmpty(),
                                toolSteps = attachedBucket?.steps?.toList().orEmpty(),
                                images = images,
                            )
                        }
                        else -> Unit
                    }
                }

                "reasoning" -> {
                    if (bucket == null || bucket!!.runId != effectiveRunId) {
                        flushStandaloneBucket()
                        bucket = ProcessAccumulator(rec.nodeId, rec.seq, effectiveRunId)
                    }
                    bucket!!.thoughtCount += 1
                    val summary = extractReasoningSummary(item["summary"])
                    if (summary.isNotBlank()) {
                        bucket!!.thoughts += summary
                    }
                }

                "function_call" -> {
                    val toolName = item.stringOrNull("name").orEmpty()
                    if (toolName.isBlank() || isWorkItemToolCallName(toolName)) continue

                    if (toolName == "ask_user") {
                        if (activePrompt != null && rec.seq == targetNeedsYouAskSeq) {
                            val prompt = extractAskUserQuestionFromArgs(item.stringOrNull("arguments").orEmpty())
                                ?: activePrompt
                            flushStandaloneBucket()
                            out += ParsedSessionRecord(
                                id = rec.nodeId,
                                seq = rec.seq,
                                runId = effectiveRunId,
                                isUser = false,
                                markdownText = prompt,
                                isNeedsYouAnchor = true,
                            )
                        }
                        continue
                    }

                    if (bucket == null || bucket!!.runId != effectiveRunId) {
                        flushStandaloneBucket()
                        bucket = ProcessAccumulator(rec.nodeId, rec.seq, effectiveRunId)
                    }
                    val category = classifyProcessToolCall(toolName)
                    when (category) {
                        ProcessToolCategory.READ -> bucket!!.readCount += 1
                        ProcessToolCategory.COMMAND -> bucket!!.cmdCount += 1
                        ProcessToolCategory.OTHER -> bucket!!.otherCount += 1
                    }
                    val callId = item.stringOrNull("call_id") ?: "${rec.nodeId}:${rec.seq}"
                    val argsJson = formatArgumentsElement(item["arguments"])
                    val (outputText, isErr) = outputsByCallId[callId] ?: ("" to false)
                    bucket!!.steps += ParsedToolCallStep(
                        callId = callId,
                        toolName = toolName,
                        actionTitle = buildNaturalToolActionTitle(toolName, argsJson),
                        argumentsJson = argsJson,
                        output = outputText,
                        finished = outputsByCallId.containsKey(callId),
                        isError = isErr,
                    )
                }

                "function_call_output" -> {
                    // Paired via outputsByCallId; if an orphan output appears without a preceding function_call,
                    // preserve it unless its call_id belonged to an internal work_item_* tool.
                    val callId = item.stringOrNull("call_id").orEmpty()
                    if (callId.isNotEmpty() && callId !in ignoredInternalCallIds) {
                        val alreadyAttached = bucket?.steps?.any { it.callId == callId } == true ||
                            out.any { msg -> msg.toolSteps.any { it.callId == callId } }
                        if (!alreadyAttached) {
                            if (bucket == null || bucket!!.runId != effectiveRunId) {
                                flushStandaloneBucket()
                                bucket = ProcessAccumulator(rec.nodeId, rec.seq, effectiveRunId)
                            }
                            val outputText = extractFunctionCallOutputText(item["output"])
                            if (outputText.isNotBlank()) {
                                bucket!!.otherCount += 1
                                bucket!!.steps += ParsedToolCallStep(
                                    callId = callId,
                                    toolName = "tool_output",
                                    actionTitle = "工具执行输出",
                                    output = outputText,
                                    finished = true,
                                )
                            }
                        }
                    }
                }
            }
        }

        flushStandaloneBucket()
        return out
    }

    /**
     * Single-record parser preserving compatibility for direct record inspection while applying
     * `<event>` unwrapping, internal wake filtering, `function_call` retention, and `input_image` extraction.
     */
    fun parse(
        kind: String,
        role: String?,
        data: JsonObject,
        sourceKind: String? = null,
    ): ParsedSessionRecord? {
        if (kind == "system.notice" || kind == "session.activity") return null

        val nestedItem = data["item"] as? JsonObject
        if (nestedItem != null) {
            if (kind != "item") return null
            val meta = data["meta"] as? JsonObject
            val metaEventKind = (meta?.get("event") as? JsonObject)?.stringOrNull("kind")
            return parseNestedItem(
                recordRole = role,
                item = nestedItem,
                outerData = data,
                metaEventKind = metaEventKind,
                sourceKind = sourceKind,
            )
        }

        val isUser = role == "user" || kind == "user_message"
        val isAssistant = role == "assistant" || kind == "assistant_message"
        if (!isUser && !isAssistant) return null

        val rawText = extractFlatText(data)
        val cleanText = if (isUser) {
            unwrapCleanUserMessage(rawText, metaEventKind = null, sourceKind = sourceKind).orEmpty()
        } else {
            rawText
        }
        val thinking = data["thinking"].asStringOrNull().orEmpty()
        if (cleanText.isBlank() && thinking.isBlank()) return null

        return ParsedSessionRecord(
            isUser = isUser,
            markdownText = cleanText,
            thinkingText = thinking,
        )
    }

    /** Unwraps `<event kind="...">` envelopes and returns `null` when the message is an internal wake. */
    fun unwrapCleanUserMessage(
        rawText: String,
        metaEventKind: String? = null,
        sourceKind: String? = null,
    ): String? {
        if (isExplicitInternalWake(metaEventKind, sourceKind)) {
            return null
        }

        var body = rawText.trim()
        if (metaEventKind.isNullOrBlank() && isStructuredInternalWakeText(body, sourceKind)) {
            return null
        }

        val lines = body.split('\n')
        val openMatch = eventOpenRegex.matchEntire(lines.firstOrNull().orEmpty())
        if (openMatch != null) {
            val attrKind = eventKindAttrRegex.find(openMatch.groupValues[1])
                ?.groupValues?.getOrNull(1)?.trim()?.lowercase(Locale.ROOT).orEmpty()
            val normalizedMeta = metaEventKind?.trim()?.lowercase(Locale.ROOT).orEmpty()
            val effectiveKind = normalizedMeta.ifEmpty { attrKind }.ifEmpty { null }
            if (isInternalEventKind(effectiveKind)) {
                return null
            }

            var end = lines.size
            while (end > 1 && lines[end - 1].trim().isEmpty()) {
                end -= 1
            }
            val hasClose = lines[end - 1].trim() == "</event>"
            val inner = lines.subList(1, if (hasClose) end - 1 else end)
            val bodyLines = mutableListOf<String>()
            val extractedFiles = mutableListOf<String>()
            for (line in inner) {
                val fileMatch = eventFileExtraRegex.matchEntire(line)
                if (fileMatch != null) {
                    val fileName = fileMatch.groupValues.getOrNull(2).orEmpty()
                    if (fileName.isNotEmpty()) extractedFiles += fileName
                    continue
                }
                if (isEventProtocolExtraLine(line, effectiveKind)) {
                    continue
                }
                bodyLines += line
            }
            body = bodyLines.joinToString("\n").trim()
            if (metaEventKind.isNullOrBlank() && isStructuredInternalWakeText(body, sourceKind)) {
                return null
            }
            if (body.isEmpty() && extractedFiles.isNotEmpty()) {
                return extractedFiles.joinToString(", ")
            }
        }

        return body.takeIf { it.isNotEmpty() }
    }

    fun isWorkItemToolCallName(name: String): Boolean {
        val lower = name.trim().lowercase(Locale.ROOT)
        return lower.startsWith("item_") || lower.startsWith("work_item_")
    }

    fun classifyProcessToolCall(name: String): ProcessToolCategory {
        return when (name.trim().lowercase(Locale.ROOT)) {
            "read", "read_file", "view_file", "glob", "grep", "search", "find" -> ProcessToolCategory.READ
            "bash", "shell", "run_command", "exec" -> ProcessToolCategory.COMMAND
            else -> ProcessToolCategory.OTHER
        }
    }

    private fun isInternalHiddenToolCall(name: String): Boolean =
        isWorkItemToolCallName(name) || name.trim().equals("ask_user", ignoreCase = true)

    private fun isExplicitInternalWake(metaEventKind: String?, sourceKind: String?): Boolean {
        val normMeta = metaEventKind?.trim()?.lowercase(Locale.ROOT).orEmpty()
        if (isInternalEventKind(normMeta)) return true
        val normSource = sourceKind?.trim()?.lowercase(Locale.ROOT).orEmpty()
        return normSource.isNotEmpty() && normSource in internalWakeSourceKinds
    }

    private fun isInternalEventKind(kind: String?): Boolean {
        val k = kind?.trim()?.lowercase(Locale.ROOT).orEmpty()
        if (k.isEmpty()) return false
        return k.startsWith("work_item.") ||
            k.startsWith("item.") ||
            k.startsWith("mailbox.") ||
            k.startsWith("mail.") ||
            k.startsWith("event_wait.")
    }

    private fun isStructuredInternalWakeText(text: String, sourceKind: String?): Boolean {
        val normSource = sourceKind?.trim()?.lowercase(Locale.ROOT).orEmpty()
        if (normSource.isNotEmpty()) {
            // Explicit non-internal source_kind (e.g. "app", "connector") protects user-typed bracket text!
            return normSource in internalWakeSourceKinds
        }
        val firstLine = text.trim().lineSequence().firstOrNull()?.trim().orEmpty()
        if (firstLine.isEmpty()) return false
        val workMatch = workItemWakeHeaderRegex.matchEntire(firstLine)
        if (workMatch != null) {
            val rest = workMatch.groupValues[1]
            return workItemWakeItemRegex.containsMatchIn(rest) &&
                (workItemWakeCommentIdRegex.containsMatchIn(rest) || workItemWakeStatusRegex.containsMatchIn(rest))
        }
        if (mailWakeHeaderRegex.matches(firstLine)) return true
        if (eventWaitWakeHeaderRegex.matches(firstLine)) return true
        return false
    }

    private fun isEventProtocolExtraLine(line: String, eventKind: String?): Boolean {
        if (eventFileExtraRegex.matches(line) || eventCarriedExtraRegex.matches(line)) {
            return true
        }
        if (eventKind == "timer.due" && (eventScheduleExtraRegex.matches(line) || eventSentBeforeExtraRegex.matches(line))) {
            return true
        }
        if (eventKind == "delegation.done" && eventDelegationExtraRegex.matches(line)) {
            return true
        }
        if (eventKind == "approval.answered" && eventApprovalExtraRegex.matches(line)) {
            return true
        }
        return false
    }

    private fun parseNestedItem(
        recordRole: String?,
        item: JsonObject,
        outerData: JsonObject,
        metaEventKind: String?,
        sourceKind: String?,
    ): ParsedSessionRecord? {
        return when (item.stringOrNull("type")) {
            "reasoning" -> {
                val summaryText = extractReasoningSummary(item["summary"])
                if (summaryText.isBlank()) return null
                ParsedSessionRecord(
                    isUser = false,
                    markdownText = "",
                    thinkingText = summaryText,
                    processSummary = "已思考",
                )
            }

            "function_call" -> {
                val toolName = item.stringOrNull("name").orEmpty()
                if (toolName.isBlank() || isInternalHiddenToolCall(toolName)) return null
                val callId = item.stringOrNull("call_id") ?: "call"
                val argsJson = formatArgumentsElement(item["arguments"])
                val step = ParsedToolCallStep(
                    callId = callId,
                    toolName = toolName,
                    actionTitle = buildNaturalToolActionTitle(toolName, argsJson),
                    argumentsJson = argsJson,
                    finished = false,
                )
                val summary = when (classifyProcessToolCall(toolName)) {
                    ProcessToolCategory.READ -> "读取了 1 个文件"
                    ProcessToolCategory.COMMAND -> "运行了 1 条命令"
                    ProcessToolCategory.OTHER -> "执行了 1 项操作"
                }
                ParsedSessionRecord(
                    isUser = false,
                    markdownText = "",
                    processSummary = summary,
                    toolSteps = listOf(step),
                )
            }

            "function_call_output" -> {
                val callId = item.stringOrNull("call_id") ?: "output"
                val outputText = extractFunctionCallOutputText(item["output"])
                if (outputText.isBlank()) return null
                ParsedSessionRecord(
                    isUser = false,
                    markdownText = "",
                    processSummary = "执行了 1 项操作",
                    toolSteps = listOf(
                        ParsedToolCallStep(
                            callId = callId,
                            toolName = "tool_output",
                            actionTitle = "工具执行输出",
                            output = outputText,
                            finished = true,
                        ),
                    ),
                )
            }

            null, "message" -> {
                val effectiveRole = item.stringOrNull("role") ?: recordRole
                val isUser = effectiveRole == "user"
                val isAssistant = effectiveRole == "assistant"
                if (!isUser && !isAssistant) return null

                val images = extractImageAttachments(item["content"])
                if (isUser) {
                    if (isExplicitInternalWake(metaEventKind, sourceKind)) return null
                    val rawText = extractUserInputText(item["content"]).ifBlank { extractFlatText(item) }
                    val clean = unwrapCleanUserMessage(rawText, metaEventKind, sourceKind)
                    if (clean == null && images.isEmpty()) return null
                    ParsedSessionRecord(
                        isUser = true,
                        markdownText = clean.orEmpty(),
                        images = images,
                    )
                } else {
                    val text = extractAssistantOutputText(item["content"]).ifBlank { extractFlatText(item) }
                    val thinking = item.stringOrNull("thinking")
                        ?: outerData.stringOrNull("thinking")
                        ?: ""
                    if (text.isBlank() && thinking.isBlank() && images.isEmpty()) return null
                    ParsedSessionRecord(
                        isUser = false,
                        markdownText = text,
                        thinkingText = thinking,
                        images = images,
                    )
                }
            }

            else -> null
        }
    }

    private fun extractUserInputText(element: JsonElement?): String {
        return when (element) {
            is JsonPrimitive -> if (element.isString) element.content.trim() else ""
            is JsonArray -> element.mapNotNull { part ->
                when (part) {
                    is JsonPrimitive -> if (part.isString) part.content.trim().takeIf { it.isNotEmpty() } else null
                    is JsonObject -> {
                        val partType = part.stringOrNull("type")
                        if (partType == "input_image" || partType == "image") {
                            null
                        } else {
                            (part.stringOrNull("text") ?: part.stringOrNull("content"))
                                ?.trim()
                                ?.takeIf { it.isNotEmpty() }
                        }
                    }
                    else -> null
                }
            }.joinToString("\n")
            else -> ""
        }
    }

    private fun extractAssistantOutputText(element: JsonElement?): String {
        return when (element) {
            is JsonPrimitive -> if (element.isString) element.content.trim() else ""
            is JsonArray -> element.mapNotNull { part ->
                when (part) {
                    is JsonPrimitive -> if (part.isString) part.content.trim().takeIf { it.isNotEmpty() } else null
                    is JsonObject -> {
                        when (part.stringOrNull("type")) {
                            "output_text", "input_text", "text" -> part.stringOrNull("text")?.trim()
                            "refusal" -> (part.stringOrNull("refusal") ?: part.stringOrNull("text"))?.trim()
                            "input_image", "image" -> null
                            else -> (part.stringOrNull("text") ?: part.stringOrNull("content"))?.trim()
                        }?.takeIf { it.isNotEmpty() }
                    }
                    else -> null
                }
            }.joinToString("\n\n")
            else -> ""
        }
    }

    private fun extractImageAttachments(element: JsonElement?): List<ParsedImageAttachment> {
        val arr = element as? JsonArray ?: return emptyList()
        return arr.mapNotNull { part ->
            val obj = part as? JsonObject ?: return@mapNotNull null
            val type = obj.stringOrNull("type")?.lowercase(Locale.ROOT)
            if (type != "input_image" && type != "image") return@mapNotNull null
            val url = obj.stringOrNull("image_url") ?: obj.stringOrNull("url")
            val filename = obj.stringOrNull("filename")
            ParsedImageAttachment(imageUrl = url, filename = filename)
        }
    }

    private fun extractFlatText(data: JsonObject): String {
        data.stringOrNull("rendered_text")?.let { return it }
        data.stringOrNull("text")?.let { return it }
        extractAssistantOutputText(data["content"]).takeIf { it.isNotBlank() }?.let { return it }
        extractAssistantOutputText(data["parts"]).takeIf { it.isNotBlank() }?.let { return it }
        return ""
    }

    private fun extractReasoningSummary(element: JsonElement?): String {
        val summaryArray = element as? JsonArray ?: return ""
        return summaryArray.mapNotNull { part ->
            when (part) {
                is JsonPrimitive -> if (part.isString) part.content.takeIf { it.isNotBlank() } else null
                is JsonObject -> part.stringOrNull("text")
                else -> null
            }
        }.joinToString("\n\n")
    }

    private fun extractFunctionCallOutputText(element: JsonElement?): String {
        return when (element) {
            null -> ""
            is JsonPrimitive -> if (element.isString) element.content else element.toString()
            is JsonArray -> extractAssistantOutputText(element).ifBlank {
                ElloJson.encodeToString(JsonArray.serializer(), element)
            }
            is JsonObject -> element.stringOrNull("output")
                ?: element.stringOrNull("text")
                ?: ElloJson.encodeToString(JsonObject.serializer(), element)
        }
    }

    private fun formatArgumentsElement(element: JsonElement?): String {
        return when (element) {
            null -> ""
            is JsonPrimitive -> element.contentOrNull.orEmpty()
            is JsonObject -> ElloJson.encodeToString(JsonObject.serializer(), element)
            is JsonArray -> ElloJson.encodeToString(JsonArray.serializer(), element)
        }
    }

    private fun extractAskUserQuestionFromArgs(rawArgs: String): String? {
        if (rawArgs.isBlank()) return null
        val obj = runCatching { ElloJson.decodeFromString(JsonObject.serializer(), rawArgs) }.getOrNull()
            ?: return null
        return obj.stringOrNull("question") ?: obj.stringOrNull("prompt")
    }

    fun buildNaturalToolActionTitle(toolName: String, argsJson: String): String {
        val argsObj = runCatching {
            if (argsJson.trim().startsWith("{")) {
                ElloJson.decodeFromString(JsonObject.serializer(), argsJson)
            } else {
                null
            }
        }.getOrNull()

        val lower = toolName.trim().lowercase(Locale.ROOT)
        return when (lower) {
            "read", "read_file", "view_file" -> {
                val path = argsObj?.stringOrNull("path") ?: argsObj?.stringOrNull("file_path")
                val base = path?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
                if (base != null) "读取 $base" else "读取文件"
            }
            "glob", "grep", "search", "find" -> {
                val q = argsObj?.stringOrNull("pattern") ?: argsObj?.stringOrNull("query")
                if (q != null) "搜索 $q" else "搜索代码"
            }
            "bash", "shell", "run_command", "exec" -> {
                val cmd = argsObj?.stringOrNull("command") ?: argsObj?.stringOrNull("cmd")
                if (cmd != null) "运行 ${cmd.lineSequence().first().take(42)}" else "运行终端命令"
            }
            "edit", "edit_file", "write", "write_file" -> {
                val path = argsObj?.stringOrNull("path") ?: argsObj?.stringOrNull("file_path")
                val base = path?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
                if (base != null) "修改 $base" else "编辑文件"
            }
            else -> toolName
        }
    }

    private fun JsonObject.stringOrNull(key: String): String? =
        (this[key] as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() }
}

/**
 * Strictly separates persistent SQLite DAG record sequence numbers ([lastRecordSeq], used ONLY
 * for `GET /v1/sessions/{sid}/records?after_seq=...`) from ephemeral in-memory `SessionEventBus`
 * SSE frame sequence numbers ([lastSseEventSeq], used ONLY for `/v1/sessions/{sid}/stream`
 * `Last-Event-ID`).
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
