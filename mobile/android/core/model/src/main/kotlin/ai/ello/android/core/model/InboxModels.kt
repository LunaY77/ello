package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.doubleOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import java.util.Locale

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

/** Single labeled key-value metadata row shown on an approval card for mobile security review. */
data class InboxReviewField(
    val label: String,
    val value: String,
    val monospace: Boolean = false,
)

/**
 * Structured review fields extracted from [InboxItemView.payload] across all inbox kinds.
 *
 * Guarantees that every high-risk approval (`cmd`, `browser_write`, `computer_foreground`,
 * `browser_handoff`, `memory_candidate`, `fail`) surfaces its exact target and payload on mobile.
 */
data class InboxReviewDetails(
    val fields: List<InboxReviewField> = emptyList(),
    val primaryText: String = "",
    val codeBlock: String? = null,
)

/** Extracts structured UI fields from raw `InboxItemView.payload` safely without throwing. */
object InboxPayloadExtractor {
    fun extractChoiceQuestion(item: InboxItemView): String {
        val question = item.payload.stringOrNull("question")
            ?: item.payload.stringOrNull("prompt")
        return question?.takeIf { it.isNotBlank() } ?: item.summary.ifBlank { item.title }
    }

    fun extractChoiceOptions(item: InboxItemView): List<InboxChoiceOption> {
        val rawOptions = item.payload["options"] as? JsonArray ?: return emptyList()
        return rawOptions.mapIndexedNotNull { index, element ->
            val obj = runCatching { element.jsonObject }.getOrNull() ?: return@mapIndexedNotNull null
            val id = obj.stringOrNull("id") ?: (index + 1).toString()
            val label = obj.stringOrNull("label")
                ?: obj.stringOrNull("title")
                ?: obj.stringOrNull("text")
                ?: return@mapIndexedNotNull null
            val recommended = (obj["recommended"] as? JsonPrimitive)?.booleanOrNull ?: false
            InboxChoiceOption(id = id, label = label, recommended = recommended)
        }
    }

    /**
     * Extracts the command or tool arguments for `cmd` approval cards.
     *
     * Prioritizes the authoritative backend `CmdInboxPayload.command_or_args` field
     * (supporting both raw command strings and structured JSON argument maps), falling back
     * to legacy `command`/`cmd` keys and finally `item.summary`.
     */
    fun extractCommandText(item: InboxItemView): String {
        val primary = formatPayloadValue(item.payload["command_or_args"])
        if (!primary.isNullOrBlank()) return primary

        val legacyCommand = formatPayloadValue(item.payload["command"])
        if (!legacyCommand.isNullOrBlank()) return legacyCommand

        val legacyCmd = formatPayloadValue(item.payload["cmd"])
        if (!legacyCmd.isNullOrBlank()) return legacyCmd

        return item.summary
    }

    fun extractWorkingDirectory(item: InboxItemView): String? {
        return item.payload.stringOrNull("cwd")
            ?: item.payload.stringOrNull("workdir")
    }

    fun extractToolName(item: InboxItemView): String? = item.payload.stringOrNull("tool")

    fun extractRiskLevel(item: InboxItemView): String? = item.payload.stringOrNull("risk_level")

    /**
     * Extracts all security-critical review metadata for [item] according to its [InboxKind],
     * matching backend Pydantic schemas in `ello/services/inbox/models.py`.
     */
    fun extractReviewDetails(item: InboxItemView): InboxReviewDetails {
        return when (item.kind) {
            InboxKind.CMD -> {
                val fields = buildList {
                    extractToolName(item)?.let { add(InboxReviewField("工具", it, monospace = true)) }
                    extractRiskLevel(item)?.let { add(InboxReviewField("风险等级", it, monospace = true)) }
                    extractWorkingDirectory(item)?.let { add(InboxReviewField("工作目录", it, monospace = true)) }
                    val targets = extractStringList(item.payload["target_paths"])
                    if (targets.isNotEmpty()) {
                        add(InboxReviewField("目标路径", targets.joinToString(", "), monospace = true))
                    }
                    item.payload.stringOrNull("reason")?.let { add(InboxReviewField("说明", it)) }
                }
                InboxReviewDetails(
                    fields = fields,
                    primaryText = "",
                    codeBlock = extractCommandText(item).takeIf { it.isNotBlank() },
                )
            }

            InboxKind.BROWSER_WRITE -> {
                val fields = buildList {
                    item.payload.stringOrNull("origin")?.let { add(InboxReviewField("目标站点", it, monospace = true)) }
                    item.payload.stringOrNull("target_selector")?.let {
                        add(InboxReviewField("目标元素", it, monospace = true))
                    }
                }
                val actionSummary = item.payload.stringOrNull("action_summary") ?: item.summary
                val actionArgs = formatNonEmptyJsonObject(item.payload["action_args"])
                InboxReviewDetails(
                    fields = fields,
                    primaryText = actionSummary,
                    codeBlock = actionArgs,
                )
            }

            InboxKind.COMPUTER_FOREGROUND -> {
                val fields = buildList {
                    item.payload.stringOrNull("app_name")?.let { add(InboxReviewField("目标应用", it)) }
                    item.payload.stringOrNull("bundle_id")?.let { add(InboxReviewField("应用标识", it, monospace = true)) }
                }
                val actionSummary = item.payload.stringOrNull("action_summary") ?: item.summary
                val actionArgs = formatNonEmptyJsonObject(item.payload["action_args"])
                InboxReviewDetails(
                    fields = fields,
                    primaryText = actionSummary,
                    codeBlock = actionArgs,
                )
            }

            InboxKind.BROWSER_HANDOFF -> {
                val fields = buildList {
                    item.payload.stringOrNull("origin")?.let { add(InboxReviewField("目标站点", it, monospace = true)) }
                    item.payload.stringOrNull("reason")?.let {
                        add(InboxReviewField("接力原因", formatHandoffReason(it)))
                    }
                }
                val instruction = item.payload.stringOrNull("instruction") ?: item.summary
                InboxReviewDetails(
                    fields = fields,
                    primaryText = instruction,
                )
            }

            InboxKind.MEMORY_CANDIDATE -> {
                val fields = buildList {
                    item.payload.stringOrNull("topic_name")?.let { add(InboxReviewField("记忆主题", it)) }
                    val confidence = (item.payload["confidence"] as? JsonPrimitive)?.doubleOrNull
                    if (confidence != null) {
                        val pct = String.format(Locale.US, "%.0f%%", (confidence.coerceIn(0.0, 1.0) * 100.0))
                        add(InboxReviewField("置信度", pct, monospace = true))
                    }
                }
                val proposedDiff = item.payload.stringOrNull("proposed_diff")
                InboxReviewDetails(
                    fields = fields,
                    primaryText = item.summary,
                    codeBlock = proposedDiff,
                )
            }

            InboxKind.FAIL -> {
                val fields = buildList {
                    item.payload.stringOrNull("failure_source")?.let { add(InboxReviewField("异常来源", it)) }
                    item.payload.stringOrNull("error_code")?.let { add(InboxReviewField("错误码", it, monospace = true)) }
                    item.payload.stringOrNull("ref_id")?.let { add(InboxReviewField("关联对象", it, monospace = true)) }
                }
                val errorMessage = item.payload.stringOrNull("error_message") ?: item.summary
                InboxReviewDetails(
                    fields = fields,
                    primaryText = errorMessage,
                )
            }

            InboxKind.CHOICE -> InboxReviewDetails(
                primaryText = extractChoiceQuestion(item),
            )
        }
    }

    private fun JsonObject.stringOrNull(key: String): String? =
        (this[key] as? JsonPrimitive)?.contentOrNull?.takeIf { it.isNotBlank() }

    private fun extractStringList(element: JsonElement?): List<String> {
        val arr = element as? JsonArray ?: return emptyList()
        return arr.mapNotNull { (it as? JsonPrimitive)?.contentOrNull?.takeIf { s -> s.isNotBlank() } }
    }

    private fun formatPayloadValue(element: JsonElement?): String? {
        return when (element) {
            null -> null
            is JsonPrimitive -> element.contentOrNull?.takeIf { it.isNotBlank() }
            is JsonObject -> if (element.isEmpty()) {
                null
            } else {
                ElloJson.encodeToString(JsonObject.serializer(), element)
            }
            is JsonArray -> if (element.isEmpty()) {
                null
            } else {
                ElloJson.encodeToString(JsonArray.serializer(), element)
            }
        }
    }

    private fun formatNonEmptyJsonObject(element: JsonElement?): String? {
        val obj = element as? JsonObject ?: return null
        if (obj.isEmpty()) return null
        return ElloJson.encodeToString(JsonObject.serializer(), obj)
    }

    private fun formatHandoffReason(reason: String): String = when (reason) {
        "passkey" -> "Passkey 验证"
        "2fa" -> "双重验证 (2FA)"
        "captcha" -> "人机验证 (CAPTCHA)"
        "login" -> "账号登录"
        "payment" -> "支付确认"
        "permission" -> "站点权限"
        else -> reason
    }
}
