package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

/** Inbox approval item kind (`InboxKind` in OpenAPI). */
@Serializable
enum class InboxKind {
    @SerialName("cmd")
    CMD,

    @SerialName("choice")
    CHOICE,

    @SerialName("fail")
    FAIL,

    @SerialName("memory_candidate")
    MEMORY_CANDIDATE,

    @SerialName("browser_handoff")
    BROWSER_HANDOFF,

    @SerialName("browser_write")
    BROWSER_WRITE,

    @SerialName("computer_foreground")
    COMPUTER_FOREGROUND,
}

/** Inbox approval lifecycle state (`InboxState` in OpenAPI). */
@Serializable
enum class InboxState {
    @SerialName("pending")
    PENDING,

    @SerialName("resolved")
    RESOLVED,

    @SerialName("rejected")
    REJECTED,

    @SerialName("ignored")
    IGNORED,

    @SerialName("expired")
    EXPIRED,
}

/** Client surface that resolved an inbox item (`InboxDecidedVia` in OpenAPI). */
@Serializable
enum class InboxDecidedVia {
    @SerialName("app")
    APP,

    @SerialName("desktop")
    DESKTOP,

    @SerialName("cli")
    CLI,

    @SerialName("agent_cli")
    AGENT_CLI,

    @SerialName("connector")
    CONNECTOR,

    @SerialName("api")
    API,

    @SerialName("system")
    SYSTEM,
}

/** Outcome of resolving an inbox approval (`InboxResolutionOutcome` in OpenAPI). */
@Serializable
enum class InboxResolutionOutcome {
    @SerialName("approved")
    APPROVED,

    @SerialName("denied")
    DENIED,

    @SerialName("selected")
    SELECTED,

    @SerialName("dismissed")
    DISMISSED,
}

/** How the paused run resumed after resolution (`ResumeMode` in OpenAPI). */
@Serializable
enum class ResumeMode {
    @SerialName("inline")
    INLINE,

    @SerialName("durable_resume")
    DURABLE_RESUME,

    @SerialName("none")
    NONE,
}

/** Single inbox item (`InboxItemView` in OpenAPI). */
@Serializable
data class InboxItemView(
    val id: String,
    val kind: InboxKind,
    val state: InboxState,
    @SerialName("bot_id") val botId: String,
    val title: String,
    val summary: String = "",
    val payload: JsonObject = JsonObject(emptyMap()),
    val revision: Int,
    @SerialName("created_at") val createdAt: String,
    @SerialName("args_hash") val argsHash: String? = null,
    @SerialName("call_id") val callId: String? = null,
    @SerialName("run_id") val runId: String? = null,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("expires_at") val expiresAt: String? = null,
    @SerialName("decided_via") val decidedVia: String? = null,
    val outcome: InboxResolutionOutcome? = null,
    @SerialName("resolved_at") val resolvedAt: String? = null,
)

/** `GET /v1/inbox` cursor-paginated response. */
@Serializable
data class InboxListResponse(
    val items: List<InboxItemView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** `POST /v1/inbox/{item_id}/resolve` response body. */
@Serializable
data class InboxResolveResponse(
    val item: InboxItemView,
    val outcome: InboxResolutionOutcome,
    val resolution: JsonObject = JsonObject(emptyMap()),
    @SerialName("resumed_via") val resumedVia: ResumeMode,
)

/**
 * Discriminated union for `POST /v1/inbox/{item_id}/resolve` (`discriminator = kind`).
 *
 * Always serialize via [InboxResolveRequest.serializer] so kotlinx.serialization emits
 * the exact `"kind"` discriminator matching OpenAPI's `oneOf` mapping.
 */
@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
sealed class InboxResolveRequest {
    abstract val decidedVia: InboxDecidedVia
    abstract val expectedRevision: Int?
    abstract val expectedArgsHash: String?
    abstract val note: String?

    @Serializable
    @SerialName("cmd")
    data class Cmd(
        val decision: String,
        @SerialName("remember_scope") val rememberScope: String = "once",
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("choice")
    data class Choice(
        val decision: String = "selected",
        @SerialName("selected_option_ids") val selectedOptionIds: List<String> = emptyList(),
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("fail")
    data class Fail(
        val action: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("memory_candidate")
    data class MemoryCandidate(
        val action: String,
        @SerialName("edited_body") val editedBody: String? = null,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("browser_handoff")
    data class BrowserHandoff(
        val action: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("browser_write")
    data class BrowserWrite(
        val decision: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("computer_foreground")
    data class ComputerForeground(
        val decision: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Int? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()
}

/** Parsed option button extracted from a `choice` (`Needs You`) inbox payload. */
data class InboxChoiceOption(
    val id: String,
    val label: String,
    val recommended: Boolean = false,
)

/** Extracts structured UI fields from raw `InboxItemView.payload` safely without throwing. */
object InboxPayloadExtractor {
    fun extractChoiceQuestion(item: InboxItemView): String {
        val question = item.payload["question"]?.jsonPrimitive?.contentOrNull
            ?: item.payload["prompt"]?.jsonPrimitive?.contentOrNull
        return question?.takeIf { it.isNotBlank() } ?: item.summary.ifBlank { item.title }
    }

    fun extractChoiceOptions(item: InboxItemView): List<InboxChoiceOption> {
        val rawOptions = item.payload["options"] as? JsonArray ?: return emptyList()
        return rawOptions.mapIndexedNotNull { index, element ->
            val obj = runCatching { element.jsonObject }.getOrNull() ?: return@mapIndexedNotNull null
            val id = obj["id"]?.jsonPrimitive?.contentOrNull ?: (index + 1).toString()
            val label = obj["label"]?.jsonPrimitive?.contentOrNull
                ?: obj["title"]?.jsonPrimitive?.contentOrNull
                ?: obj["text"]?.jsonPrimitive?.contentOrNull
                ?: return@mapIndexedNotNull null
            val recommended = obj["recommended"]?.jsonPrimitive?.booleanOrNull ?: false
            InboxChoiceOption(id = id, label = label, recommended = recommended)
        }
    }

    fun extractCommandText(item: InboxItemView): String {
        return item.payload["command"]?.jsonPrimitive?.contentOrNull
            ?: item.payload["cmd"]?.jsonPrimitive?.contentOrNull
            ?: item.summary
    }

    fun extractWorkingDirectory(item: InboxItemView): String? {
        return item.payload["cwd"]?.jsonPrimitive?.contentOrNull
            ?: item.payload["workdir"]?.jsonPrimitive?.contentOrNull
    }
}
