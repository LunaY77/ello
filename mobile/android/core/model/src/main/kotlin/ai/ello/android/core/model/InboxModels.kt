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
import kotlinx.serialization.json.intOrNull
import java.util.Locale

/**
 * All 9 canonical Inbox approval kinds (`InboxKind` in OpenAPI & `server/biz/service/bot/inbox/types.go`),
 * plus [UNKNOWN] read-only fallback so newer server kinds never crash deserialization.
 */
@Serializable(with = InboxKindSerializer::class)
enum class InboxKind(val wireValue: String) {
    CMD("cmd"),
    CHOICE("choice"),
    FAIL("fail"),
    MEMORY_CANDIDATE("memory_candidate"),
    BROWSER_HANDOFF("browser_handoff"),
    BROWSER_WRITE("browser_write"),
    COMPUTER_FOREGROUND("computer_foreground"),
    SOUL_EDIT("soul_edit"),
    BOT_OFFER("bot_offer"),
    UNKNOWN("unknown"),
    ;

    val isHighRiskCommandOrGui: Boolean
        get() = this == CMD || this == BROWSER_WRITE || this == COMPUTER_FOREGROUND

    companion object {
        fun knownEntries(): List<InboxKind> = entries.filter { it != UNKNOWN }

        fun fromWire(raw: String): InboxKind =
            knownEntries().firstOrNull { it.wireValue == raw } ?: UNKNOWN
    }
}

object InboxKindSerializer : FallbackEnumSerializer<InboxKind>(
    serialName = "ai.ello.android.core.model.InboxKind",
    wireValueOf = { it.wireValue },
    entries = InboxKind.entries,
    fallback = InboxKind.UNKNOWN,
)

/**
 * All 8 canonical Inbox lifecycle states (`InboxState` in OpenAPI & `server/biz/service/bot/inbox/types.go`),
 * plus [UNKNOWN_READONLY] safety fallback.
 *
 * Security invariant: unrecognized wire values MUST map strictly to [UNKNOWN_READONLY] and
 * NEVER fall back to [PENDING] or enable interactive submission controls.
 */
@Serializable(with = InboxStateSerializer::class)
enum class InboxState(
    val wireValue: String,
    val chineseLabel: String,
) {
    PENDING("pending", "待处理"),
    RESOLVED("resolved", "已处理"),
    APPROVED("approved", "已批准"),
    REJECTED("rejected", "已拒绝"),
    CANCELLED("cancelled", "已取消"),
    SUPERSEDED("superseded", "已更新替代"),
    IGNORED("ignored", "已忽略"),
    EXPIRED("expired", "已过期"),
    UNKNOWN_READONLY("unknown_readonly", "只读状态"),
    ;

    /** Only genuine [PENDING] items count toward Needs You badges or enter actionable decks. */
    val isActionablePending: Boolean
        get() = this == PENDING

    val isPositiveReceipt: Boolean
        get() = this == RESOLVED || this == APPROVED

    companion object {
        fun knownEntries(): List<InboxState> = entries.filter { it != UNKNOWN_READONLY }

        fun fromWire(raw: String): InboxState =
            knownEntries().firstOrNull { it.wireValue == raw } ?: UNKNOWN_READONLY
    }
}

object InboxStateSerializer : FallbackEnumSerializer<InboxState>(
    serialName = "ai.ello.android.core.model.InboxState",
    wireValueOf = { it.wireValue },
    entries = InboxState.entries,
    fallback = InboxState.UNKNOWN_READONLY,
)

/** Client surface that resolved an inbox item (`InboxDecidedVia` in OpenAPI), with unknown fallback. */
@Serializable(with = InboxDecidedViaSerializer::class)
enum class InboxDecidedVia(val wireValue: String) {
    APP("app"),
    DESKTOP("desktop"),
    CLI("cli"),
    AGENT_CLI("agent_cli"),
    CONNECTOR("connector"),
    API("api"),
    SYSTEM("system"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<InboxDecidedVia> = entries.filter { it != UNKNOWN }
    }
}

object InboxDecidedViaSerializer : FallbackEnumSerializer<InboxDecidedVia>(
    serialName = "ai.ello.android.core.model.InboxDecidedVia",
    wireValueOf = { it.wireValue },
    entries = InboxDecidedVia.entries,
    fallback = InboxDecidedVia.UNKNOWN,
)

/** Outcome of resolving an inbox approval (`InboxResolutionOutcome` in OpenAPI), with unknown fallback. */
@Serializable(with = InboxResolutionOutcomeSerializer::class)
enum class InboxResolutionOutcome(val wireValue: String) {
    APPROVED("approved"),
    DENIED("denied"),
    SELECTED("selected"),
    DISMISSED("dismissed"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<InboxResolutionOutcome> = entries.filter { it != UNKNOWN }
    }
}

object InboxResolutionOutcomeSerializer : FallbackEnumSerializer<InboxResolutionOutcome>(
    serialName = "ai.ello.android.core.model.InboxResolutionOutcome",
    wireValueOf = { it.wireValue },
    entries = InboxResolutionOutcome.entries,
    fallback = InboxResolutionOutcome.UNKNOWN,
)

/** How the paused run resumed after resolution (`ResumeMode` in OpenAPI), with unknown fallback. */
@Serializable(with = ResumeModeSerializer::class)
enum class ResumeMode(val wireValue: String) {
    INLINE("inline"),
    DURABLE_RESUME("durable_resume"),
    NONE("none"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<ResumeMode> = entries.filter { it != UNKNOWN }
    }
}

object ResumeModeSerializer : FallbackEnumSerializer<ResumeMode>(
    serialName = "ai.ello.android.core.model.ResumeMode",
    wireValueOf = { it.wireValue },
    entries = ResumeMode.entries,
    fallback = ResumeMode.UNKNOWN,
)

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
    val revision: Long = 1L,
    @SerialName("created_at") val createdAt: String,
    @SerialName("args_hash") val argsHash: String? = null,
    @SerialName("call_id") val callId: String? = null,
    @SerialName("run_id") val runId: String? = null,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("expires_at") val expiresAt: String? = null,
    @SerialName("decided_via") val decidedVia: String? = null,
    val outcome: InboxResolutionOutcome? = null,
    val resolution: JsonObject? = null,
    @SerialName("resolved_at") val resolvedAt: String? = null,
) {
    /** True only when the item is genuinely [InboxState.PENDING] and its [InboxKind] is supported. */
    val isActionable: Boolean
        get() = state.isActionablePending && kind != InboxKind.UNKNOWN
}

/** `GET /v1/inbox` cursor-paginated response. */
@Serializable
data class InboxListResponse(
    val items: List<InboxItemView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** `POST /v1/inbox/{item_id}/resolve` response body (`InboxResolveResponse` in OpenAPI). */
@Serializable
data class InboxResolveResponse(
    val item: InboxItemView,
    val outcome: InboxResolutionOutcome,
    val resolution: JsonObject = JsonObject(emptyMap()),
    @SerialName("resumed_via") val resumedVia: ResumeMode = ResumeMode.NONE,
)

/**
 * Strongly typed resolution payload for `POST /v1/inbox/{item_id}/resolve`.
 *
 * Each subtype serializes into a subset of OpenAPI `ResolveInboxItemRequest` while strictly
 * obeying `server/biz/handler/bot/inbox.go`'s per-kind `rejectDisallowedFields` whitelist.
 */
@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
sealed class InboxResolveRequest {
    abstract val decidedVia: InboxDecidedVia
    abstract val expectedRevision: Long?
    abstract val expectedArgsHash: String?
    abstract val note: String?

    @Serializable
    @SerialName("cmd")
    data class Cmd(
        val decision: String,
        @SerialName("remember_scope") val rememberScope: String = "once",
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("choice")
    data class Choice(
        val decision: String = "selected",
        @SerialName("selected_option_ids") val selectedOptionIds: List<String> = emptyList(),
        val attachments: List<String>? = null,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("fail")
    data class Fail(
        val action: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("memory_candidate")
    data class MemoryCandidate(
        val action: String,
        @SerialName("edited_body") val editedBody: String? = null,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("browser_handoff")
    data class BrowserHandoff(
        val action: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("browser_write")
    data class BrowserWrite(
        val decision: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("computer_foreground")
    data class ComputerForeground(
        val decision: String,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("soul_edit")
    data class SoulEdit(
        val decision: String,
        val action: String? = null,
        val force: Boolean? = null,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()

    @Serializable
    @SerialName("bot_offer")
    data class BotOffer(
        val decision: String,
        val action: String? = null,
        @SerialName("decided_via") override val decidedVia: InboxDecidedVia = InboxDecidedVia.APP,
        @SerialName("expected_revision") override val expectedRevision: Long? = null,
        @SerialName("expected_args_hash") override val expectedArgsHash: String? = null,
        override val note: String? = null,
    ) : InboxResolveRequest()
}

/** Parsed option row extracted from a `choice` (`Needs You`) inbox payload. */
data class InboxChoiceOption(
    val id: String,
    val label: String,
    val description: String? = null,
    val recommended: Boolean = false,
)

/** Complete parsed `choice` payload supporting multi-select, open free-form note, and attachments. */
data class InboxChoiceDetails(
    val question: String,
    val context: String? = null,
    val multiSelect: Boolean = false,
    val allowNote: Boolean = true,
    val options: List<InboxChoiceOption> = emptyList(),
    val workItemId: String? = null,
)

/** Parsed `bot_offer` proposal details with explicit connector authorization list. */
data class InboxBotOfferDetails(
    val offerId: String,
    val proposerBotId: String,
    val proposerBotName: String,
    val candidateName: String,
    val candidateRole: String,
    val candidateAvatarRef: String? = null,
    val initialSoul: String = "",
    val defaultHarnessId: String = "native",
    val defaultModel: String? = null,
    val defaultEffort: String = "medium",
    val defaultPermissionMode: String = "smart_auto",
    val projectIds: List<String> = emptyList(),
    val connectorIds: List<String> = emptyList(),
    val offeredAt: String = "",
)

/** Parsed `soul_edit` Unified Diff proposal details. */
data class InboxSoulEditDetails(
    val botId: String,
    val botName: String,
    val baseRevision: String? = null,
    val baseSha256: String = "",
    val proposedSha256: String = "",
    val unifiedDiff: String = "",
    val addedLines: Int = 0,
    val removedLines: Int = 0,
    val reason: String? = null,
)

/** Parsed `browser_handoff` desktop continuation details. */
data class InboxBrowserHandoffDetails(
    val browserTabId: String,
    val origin: String,
    val domain: String? = null,
    val reason: String,
    val reasonLabel: String,
    val instruction: String,
    val triggerAction: String? = null,
    val initiatedByBotName: String? = null,
)

/** Single labeled key-value metadata row shown on an approval card for mobile security review. */
data class InboxReviewField(
    val label: String,
    val value: String,
    val monospace: Boolean = false,
)

/**
 * Structured review fields extracted from [InboxItemView.payload] across all 9 inbox kinds.
 */
data class InboxReviewDetails(
    val headerBadgeLabel: String = "",
    val fields: List<InboxReviewField> = emptyList(),
    val primaryText: String = "",
    val codeBlock: String? = null,
    val choiceDetails: InboxChoiceDetails? = null,
    val botOfferDetails: InboxBotOfferDetails? = null,
    val soulEditDetails: InboxSoulEditDetails? = null,
    val browserHandoffDetails: InboxBrowserHandoffDetails? = null,
)

/** Extracts structured UI fields from raw `InboxItemView.payload` safely across all 9 kinds. */
object InboxPayloadExtractor {
    fun extractChoiceQuestion(item: InboxItemView): String {
        val question = item.payload.stringOrNull("question")
            ?: item.payload.stringOrNull("prompt")
        return question?.takeIf { it.isNotBlank() } ?: item.summary.ifBlank { item.title }
    }

    fun extractChoiceOptions(item: InboxItemView): List<InboxChoiceOption> {
        val rawOptions = item.payload["options"] as? JsonArray ?: return emptyList()
        val topRecommendedId = item.payload.stringOrNull("recommended")
        return rawOptions.mapIndexedNotNull { index, element ->
            val obj = element.asJsonObjectOrNull() ?: return@mapIndexedNotNull null
            val id = obj.stringOrNull("id") ?: (index + 1).toString()
            val label = obj.stringOrNull("label")
                ?: obj.stringOrNull("title")
                ?: obj.stringOrNull("text")
                ?: return@mapIndexedNotNull null
            val description = obj.stringOrNull("description")
            val recommended = ((obj["recommended"] as? JsonPrimitive)?.booleanOrNull ?: false) ||
                (topRecommendedId != null && topRecommendedId == id)
            InboxChoiceOption(
                id = id,
                label = label,
                description = description,
                recommended = recommended,
            )
        }
    }

    fun extractChoiceDetails(item: InboxItemView): InboxChoiceDetails {
        val multiSelect = (item.payload["multi_select"] as? JsonPrimitive)?.booleanOrNull ?: false
        val allowNote = (item.payload["allow_note"] as? JsonPrimitive)?.booleanOrNull ?: true
        val context = item.payload.stringOrNull("context")
        val workItemId = item.payload.stringOrNull("work_item_id") ?: item.payload.stringOrNull("item_id")
        return InboxChoiceDetails(
            question = extractChoiceQuestion(item),
            context = context,
            multiSelect = multiSelect,
            allowNote = allowNote,
            options = extractChoiceOptions(item),
            workItemId = workItemId,
        )
    }

    fun extractBotOfferDetails(item: InboxItemView): InboxBotOfferDetails {
        val proposal = (item.payload["proposal"] as? JsonObject) ?: JsonObject(emptyMap())
        val proposerName = (item.payload.stringOrNull("proposer_bot_name") ?: item.botId).removePrefix("@")
        return InboxBotOfferDetails(
            offerId = item.payload.stringOrNull("offer_id").orEmpty(),
            proposerBotId = item.payload.stringOrNull("proposer_bot_id") ?: item.botId,
            proposerBotName = proposerName,
            candidateName = (proposal.stringOrNull("name") ?: item.title).removePrefix("@"),
            candidateRole = proposal.stringOrNull("role") ?: item.summary,
            candidateAvatarRef = proposal.stringOrNull("avatar_ref"),
            initialSoul = proposal.stringOrNull("initial_soul").orEmpty(),
            defaultHarnessId = proposal.stringOrNull("default_harness_id") ?: "native",
            defaultModel = proposal.stringOrNull("default_model"),
            defaultEffort = proposal.stringOrNull("default_effort") ?: "medium",
            defaultPermissionMode = proposal.stringOrNull("default_permission_mode") ?: "smart_auto",
            projectIds = extractStringList(proposal["project_ids"]),
            connectorIds = extractStringList(proposal["connector_ids"]),
            offeredAt = item.payload.stringOrNull("offered_at") ?: item.createdAt,
        )
    }

    fun extractSoulEditDetails(item: InboxItemView): InboxSoulEditDetails {
        val botName = (item.payload.stringOrNull("bot_name") ?: item.botId).removePrefix("@")
        val diff = item.payload.stringOrNull("unified_diff").orEmpty()
        val added = (item.payload["added_lines"] as? JsonPrimitive)?.intOrNull ?: countDiffLines(diff, '+')
        val removed = (item.payload["removed_lines"] as? JsonPrimitive)?.intOrNull ?: countDiffLines(diff, '-')
        return InboxSoulEditDetails(
            botId = item.payload.stringOrNull("bot_id") ?: item.botId,
            botName = botName,
            baseRevision = item.payload.stringOrNull("base_revision"),
            baseSha256 = item.payload.stringOrNull("base_sha256").orEmpty(),
            proposedSha256 = item.payload.stringOrNull("proposed_sha256").orEmpty(),
            unifiedDiff = diff,
            addedLines = added.coerceAtLeast(0),
            removedLines = removed.coerceAtLeast(0),
            reason = item.payload.stringOrNull("reason") ?: item.summary.takeIf { it.isNotBlank() },
        )
    }

    fun extractBrowserHandoffDetails(item: InboxItemView): InboxBrowserHandoffDetails {
        val rawReason = item.payload.stringOrNull("reason") ?: "other"
        val explicitLabel = item.payload.stringOrNull("reason_label")
        val label = explicitLabel ?: formatHandoffReason(rawReason)
        val origin = item.payload.stringOrNull("origin").orEmpty()
        val domain = item.payload.stringOrNull("domain")
        val instruction = item.payload.stringOrNull("instruction")
            ?: item.summary.ifBlank { "请在桌面端 Ello 浏览器窗口完成操作，完成后返回此处继续" }
        return InboxBrowserHandoffDetails(
            browserTabId = item.payload.stringOrNull("browser_tab_id").orEmpty(),
            origin = origin,
            domain = domain,
            reason = rawReason,
            reasonLabel = label,
            instruction = instruction,
            triggerAction = item.payload.stringOrNull("trigger_action"),
            initiatedByBotName = item.payload.stringOrNull("initiated_by_bot_name")?.removePrefix("@"),
        )
    }

    /**
     * Extracts the command or tool arguments for `cmd` approval cards.
     *
     * Prioritizes `command_or_args` from `server/biz/service/bot/inbox`, supporting both raw
     * command strings and structured JSON argument maps, with compatible fallback keys.
     */
    fun extractCommandText(item: InboxItemView): String {
        val primary = formatPayloadValue(item.payload["command_or_args"])
        if (!primary.isNullOrBlank()) return primary

        val altCommand = formatPayloadValue(item.payload["command"])
        if (!altCommand.isNullOrBlank()) return altCommand

        val shortCmd = formatPayloadValue(item.payload["cmd"])
        if (!shortCmd.isNullOrBlank()) return shortCmd

        return item.summary
    }

    fun extractWorkingDirectory(item: InboxItemView): String? =
        item.payload.stringOrNull("cwd") ?: item.payload.stringOrNull("workdir")

    fun extractToolName(item: InboxItemView): String? = item.payload.stringOrNull("tool")

    fun extractRiskLevel(item: InboxItemView): String? = item.payload.stringOrNull("risk_level")

    /**
     * Extracts all security-critical review metadata for [item] according to its [InboxKind],
     * matching `server/biz/service/bot/inbox/` payload schemas across all 9 kinds + [InboxKind.UNKNOWN].
     */
    fun extractReviewDetails(item: InboxItemView): InboxReviewDetails {
        return when (item.kind) {
            InboxKind.CMD -> {
                val fields = buildList {
                    extractToolName(item)?.let { add(InboxReviewField("工具", it, monospace = true)) }
                    extractWorkingDirectory(item)?.let { add(InboxReviewField("工作目录", it, monospace = true)) }
                    val targets = extractStringList(item.payload["target_paths"])
                    if (targets.isNotEmpty()) {
                        add(InboxReviewField("目标路径", targets.joinToString(", "), monospace = true))
                    }
                    extractRiskLevel(item)?.let { add(InboxReviewField("风险等级", it, monospace = true)) }
                    item.payload.stringOrNull("reason")?.let { add(InboxReviewField("操作说明", it)) }
                }
                InboxReviewDetails(
                    headerBadgeLabel = "命令执行审批",
                    fields = fields,
                    primaryText = "",
                    codeBlock = extractCommandText(item).takeIf { it.isNotBlank() },
                )
            }

            InboxKind.CHOICE -> {
                val choice = extractChoiceDetails(item)
                InboxReviewDetails(
                    headerBadgeLabel = "待你处理",
                    primaryText = choice.question,
                    choiceDetails = choice,
                )
            }

            InboxKind.BOT_OFFER -> {
                val offer = extractBotOfferDetails(item)
                val modelDisplay = buildString {
                    append(offer.defaultHarnessId)
                    if (!offer.defaultModel.isNullOrBlank()) {
                        append(" · ")
                        append(offer.defaultModel)
                    }
                }
                val fields = buildList {
                    add(InboxReviewField("运行模型", modelDisplay, monospace = true))
                    add(InboxReviewField("权限策略", offer.defaultPermissionMode, monospace = true))
                    if (offer.projectIds.isNotEmpty()) {
                        add(InboxReviewField("工作目录", offer.projectIds.joinToString(", "), monospace = true))
                    }
                }
                InboxReviewDetails(
                    headerBadgeLabel = "新建 Bot 提案",
                    fields = fields,
                    primaryText = offer.candidateRole,
                    botOfferDetails = offer,
                )
            }

            InboxKind.SOUL_EDIT -> {
                val soul = extractSoulEditDetails(item)
                val fields = buildList {
                    add(InboxReviewField("变更统计", "+${soul.addedLines} / -${soul.removedLines}", monospace = true))
                }
                InboxReviewDetails(
                    headerBadgeLabel = "人设修改 · ${soul.botName}",
                    fields = fields,
                    primaryText = soul.reason.orEmpty(),
                    codeBlock = soul.unifiedDiff.takeIf { it.isNotBlank() },
                    soulEditDetails = soul,
                )
            }

            InboxKind.BROWSER_HANDOFF -> {
                val handoff = extractBrowserHandoffDetails(item)
                val fields = buildList {
                    if (handoff.origin.isNotBlank()) {
                        add(InboxReviewField("目标站点", handoff.origin, monospace = true))
                    } else if (!handoff.domain.isNullOrBlank()) {
                        add(InboxReviewField("目标域名", handoff.domain, monospace = true))
                    }
                    add(InboxReviewField("接力原因", handoff.reasonLabel))
                    handoff.initiatedByBotName?.let { add(InboxReviewField("发起 Bot", it)) }
                }
                InboxReviewDetails(
                    headerBadgeLabel = "桌面浏览器接力",
                    fields = fields,
                    primaryText = handoff.instruction,
                    browserHandoffDetails = handoff,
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
                    headerBadgeLabel = "浏览器写操作审批",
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
                    headerBadgeLabel = "桌面应用操作审批",
                    fields = fields,
                    primaryText = actionSummary,
                    codeBlock = actionArgs,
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
                    headerBadgeLabel = "长期记忆入库审批",
                    fields = fields,
                    primaryText = item.summary,
                    codeBlock = proposedDiff,
                )
            }

            InboxKind.FAIL -> {
                val fields = buildList {
                    item.payload.stringOrNull("failure_source")?.let { add(InboxReviewField("异常来源", it)) }
                    item.payload.stringOrNull("ref_id")?.let { add(InboxReviewField("关联对象", it, monospace = true)) }
                }
                val errorMessage = item.payload.stringOrNull("error_message") ?: item.summary
                InboxReviewDetails(
                    headerBadgeLabel = "运行异常需处理",
                    fields = fields,
                    primaryText = errorMessage,
                )
            }

            InboxKind.UNKNOWN -> InboxReviewDetails(
                headerBadgeLabel = "只读审批通知",
                primaryText = item.summary.ifBlank {
                    "当前客户端暂不支持直接操作此审批类型，请在桌面端处理或更新应用"
                },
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

    private fun countDiffLines(diff: String, prefix: Char): Int {
        if (diff.isBlank()) return 0
        val triple = "$prefix$prefix$prefix"
        return diff.lineSequence().count { line ->
            line.startsWith(prefix) && !line.startsWith(triple)
        }
    }

    fun formatHandoffReason(reason: String): String = when (reason.lowercase(Locale.ROOT)) {
        "passkey" -> "Passkey 验证"
        "2fa" -> "双重验证"
        "captcha" -> "人机验证"
        "login" -> "账号登录"
        "payment" -> "支付确认"
        "permission" -> "站点权限"
        else -> reason
    }
}
