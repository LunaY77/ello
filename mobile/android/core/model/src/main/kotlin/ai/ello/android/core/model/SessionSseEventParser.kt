package ai.ello.android.core.model

import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.util.Locale

/** Parsed `run.state` Session SSE event supporting both `sse.RunStateEventPayload` and `nativeRunStatePayload`. */
data class ParsedRunStateEvent(
    val status: String,
    val isActive: Boolean,
    val isTerminal: Boolean,
)

/** Parsed `tool.started` Session SSE event aligned with Go `core.ToolStartedEventPayload` and `nativeToolStartedPayload`. */
data class ParsedToolStartedEvent(
    val callId: String,
    val toolName: String,
    val displayTitle: String,
    val displaySubtitle: String,
    val argumentsJson: String,
    val summary: String,
)

/** Parsed `tool.delta` Session SSE event aligned with Go HostBridge `hub.ToolDeltaEvent`. */
data class ParsedToolDeltaEvent(
    val callId: String,
    val chunk: String,
)

/** Parsed `tool.finished` Session SSE event aligned with Go `core.ToolFinishedEventPayload` and `nativeToolFinishedPayload`. */
data class ParsedToolFinishedEvent(
    val callId: String,
    val toolName: String?,
    val outcome: String,
    val isError: Boolean,
    val summary: String?,
    val outputText: String?,
)

/** Parsed `approval.resolved` Session SSE event aligned 1:1 with Go `core.ApprovalResolvedEventPayload`. */
data class ParsedApprovalResolvedEvent(
    val receiptId: String,
    val requestId: String?,
    val inboxItemId: String?,
    val approved: Boolean,
    val reason: String?,
    val receiptText: String,
)

/**
 * Exception-free Session SSE payload parser aligned 1:1 with real Go server structs in:
 * - `server/biz/service/harness/core/core.go`
 * - `server/biz/service/harness/native/run.go`
 * - `server/biz/service/hostbridge/hub/registry.go`
 * - `server/biz/service/session/sse/events.go`
 */
object SessionSseEventParser {
    private val activeRunStatuses = setOf(
        "running",
        "queued",
        "waiting_for_user",
        "waiting_for_peer",
        "streaming",
        "retrying",
        "compacting",
        "compaction_failed",
    )

    private val terminalRunStatuses = setOf(
        "completed",
        "failed",
        "cancelled",
        "interrupted",
    )

    private val errorToolOutcomes = setOf(
        "failed",
        "error",
        "denied",
        "timeout",
        "cancelled",
    )

    fun parseRunState(payload: JsonObject): ParsedRunStateEvent {
        val rawStatus = (payload["status"].asStringOrNull() ?: payload["state"].asStringOrNull())
            ?.trim()
            ?.lowercase(Locale.ROOT)
            .orEmpty()
        val isTerminal = rawStatus in terminalRunStatuses
        val isActive = !isTerminal && rawStatus in activeRunStatuses
        return ParsedRunStateEvent(
            status = rawStatus,
            isActive = isActive,
            isTerminal = isTerminal,
        )
    }

    fun parseDeltaText(payload: JsonObject): String =
        payload["delta"].asStringOrNull()
            ?: payload["text"].asStringOrNull()
            ?: ""

    fun parseToolStarted(event: SessionStreamEvent): ParsedToolStartedEvent {
        val payload = event.payload
        val toolName = payload["name"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["tool_name"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: "tool"
        val callId = payload["call_id"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["tool_call_id"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: event.seq.toString()
        val displayTitle = payload["display_title"].asStringOrNull()?.trim().orEmpty()
        val displaySubtitle = payload["display_subtitle"].asStringOrNull()?.trim().orEmpty()
        val argumentsJson = payload["arguments"].toDisplayText().orEmpty()
        val fallbackSummary = payload["summary"].asStringOrNull()?.trim().orEmpty()
            .ifBlank { payload["command"].asStringOrNull()?.trim().orEmpty() }

        val summary = when {
            displayTitle.isNotBlank() && displaySubtitle.isNotBlank() &&
                !displayTitle.equals(toolName, ignoreCase = true) ->
                "$displayTitle · $displaySubtitle"
            displaySubtitle.isNotBlank() -> displaySubtitle
            displayTitle.isNotBlank() && !displayTitle.equals(toolName, ignoreCase = true) -> displayTitle
            fallbackSummary.isNotBlank() -> fallbackSummary
            argumentsJson.isNotBlank() -> SessionRecordParser.buildNaturalToolActionTitle(toolName, argumentsJson)
            displayTitle.isNotBlank() -> displayTitle
            else -> toolName
        }

        return ParsedToolStartedEvent(
            callId = callId,
            toolName = toolName,
            displayTitle = displayTitle.ifBlank { toolName },
            displaySubtitle = displaySubtitle,
            argumentsJson = argumentsJson,
            summary = summary,
        )
    }

    fun parseToolDelta(payload: JsonObject): ParsedToolDeltaEvent? {
        val callId = payload["call_id"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["tool_call_id"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: return null
        val chunk = payload["data"].asStringOrNull()
            ?: payload["delta"].asStringOrNull()
            ?: payload["output"].toDisplayText()
            ?: ""
        return ParsedToolDeltaEvent(callId = callId, chunk = chunk)
    }

    fun parseToolFinished(payload: JsonObject): ParsedToolFinishedEvent? {
        val callId = payload["call_id"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["tool_call_id"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: return null
        val toolName = payload["name"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["tool_name"].asStringOrNull()?.takeIf { it.isNotBlank() }
        val outcome = (payload["outcome"].asStringOrNull() ?: payload["status"].asStringOrNull())
            ?.trim()
            ?.lowercase(Locale.ROOT)
            .orEmpty()
        val explicitIsError = payload["is_error"].asBooleanOrNull()
        val errorText = payload["error"].toDisplayText()?.takeIf { it.isNotBlank() }
        val isError = explicitIsError ?: (outcome in errorToolOutcomes || errorText != null)
        val summary = payload["summary"].asStringOrNull()?.trim()?.takeIf { it.isNotBlank() }

        val rawOutput = payload["output"]
        val formattedOutput = when (rawOutput) {
            null, is JsonNull -> null
            is JsonPrimitive -> rawOutput.asStringOrNull()
            is JsonObject, is JsonArray -> rawOutput.toDisplayText()
        }
        val combinedOutput = when {
            !formattedOutput.isNullOrBlank() && !errorText.isNullOrBlank() -> "$formattedOutput\n$errorText"
            !formattedOutput.isNullOrBlank() -> formattedOutput
            !errorText.isNullOrBlank() -> errorText
            else -> formattedOutput
        }

        return ParsedToolFinishedEvent(
            callId = callId,
            toolName = toolName,
            outcome = outcome,
            isError = isError,
            summary = summary,
            outputText = combinedOutput,
        )
    }

    fun parseApprovalResolved(event: SessionStreamEvent): ParsedApprovalResolvedEvent {
        val payload = event.payload
        val requestId = payload["request_id"].asStringOrNull()?.trim()?.takeIf { it.isNotBlank() }
        val inboxItemId = payload["inbox_item_id"].asStringOrNull()?.trim()?.takeIf { it.isNotBlank() }
            ?: payload["item_id"].asStringOrNull()?.trim()?.takeIf { it.isNotBlank() }

        val explicitApproved = payload["approved"].asBooleanOrNull()
        val outcomeFallback = payload["outcome"].asStringOrNull()?.trim()?.lowercase(Locale.ROOT).orEmpty()
        val approved = explicitApproved ?: (outcomeFallback != "denied" && outcomeFallback != "rejected")

        val reason = payload["reason"].asStringOrNull()?.trim()?.takeIf { it.isNotBlank() }
            ?: payload["summary"].asStringOrNull()?.trim()?.takeIf { it.isNotBlank() }

        val dedupeKey = inboxItemId ?: requestId ?: "sse_${event.seq}"
        val receiptId = "rcpt_$dedupeKey"
        val receiptText = if (approved) {
            if (reason != null) "已批准 · $reason" else "已批准审批"
        } else {
            if (reason != null) "已拒绝 · $reason" else "已拒绝审批"
        }

        return ParsedApprovalResolvedEvent(
            receiptId = receiptId,
            requestId = requestId,
            inboxItemId = inboxItemId,
            approved = approved,
            reason = reason,
            receiptText = receiptText,
        )
    }

    fun parseErrorMessage(payload: JsonObject): String =
        payload["detail"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["message"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: payload["title"].asStringOrNull()?.takeIf { it.isNotBlank() }
            ?: "执行遇到异常"
}
