package ai.ello.android.core.model

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonNames

/** WorkItem lifecycle status (`WorkItemStatus` in OpenAPI). */
@Serializable
enum class WorkItemStatus {
    @SerialName("planned")
    PLANNED,

    @SerialName("in_progress")
    IN_PROGRESS,

    @SerialName("needs_you")
    NEEDS_YOU,

    @SerialName("waiting")
    WAITING,

    @SerialName("done")
    DONE,

    @SerialName("cancelled")
    CANCELLED,
}

/** WorkItem priority (`WorkItemPriority` in OpenAPI). */
@Serializable
enum class WorkItemPriority {
    @SerialName("p0")
    P0,

    @SerialName("p1")
    P1,

    @SerialName("p2")
    P2,

    @SerialName("p3")
    P3,
}

/** Progress counts summary (`WorkItemProgressSummary` in OpenAPI). */
@Serializable
data class WorkItemProgressSummary(
    val total: Int = 0,
    val done: Int = 0,
    @SerialName("in_progress") val inProgress: Int = 0,
    @SerialName("needs_you") val needsYou: Int = 0,
    val waiting: Int = 0,
    val cancelled: Int = 0,
)

/** GitHub PR/Issue snapshot attached to a WorkItem (`GitHubLinkSnapshotView` in OpenAPI). */
@Serializable
data class GitHubLinkSnapshotView(
    val owner: String = "",
    val repo: String = "",
    val number: Int = 0,
    @SerialName("synced_at") val syncedAt: String = "",
    val title: String = "",
    val url: String = "",
    val state: String = "open",
    @SerialName("ci_status") val ciStatus: String = "neutral",
    @SerialName("ci_summary") val ciSummary: String = "",
)

/** Option inside a WorkItem ask (`WorkItemAskOptionView` in OpenAPI). */
@Serializable
data class WorkItemAskOptionView(
    val id: String,
    val label: String,
    val description: String? = null,
    val recommended: Boolean = false,
)

/** Active question attached to a WorkItem (`WorkItemAskView` in OpenAPI). */
@Serializable
data class WorkItemAskView(
    @SerialName("comment_id") val commentId: String = "",
    @SerialName("inbox_item_id") val inboxItemId: String = "",
    val question: String = "",
    val state: String = "pending",
    @SerialName("multi_select") val multiSelect: Boolean = false,
    val recommended: String? = null,
    val options: List<WorkItemAskOptionView> = emptyList(),
    @SerialName("created_at") val createdAt: String = "",
)

/** Source session message pointer for `查看原话 ↗` (`WorkItemSourceView` in OpenAPI). */
@Serializable
data class WorkItemSourceView(
    @SerialName("session_id") val sessionId: String,
    @SerialName("node_id") val nodeId: String,
    val seq: Long = 0L,
    @SerialName("run_id") val runId: String? = null,
    val reachable: Boolean = true,
)

/**
 * Strictly flat WorkItem view returned by `GET /v1/items` (`WorkItemView` in OpenAPI).
 *
 * Contains zero tree/hierarchy or dependency fields.
 */
@Serializable
data class WorkItemView(
    val id: String,
    @SerialName("owner_bot_id") val ownerBotId: String,
    @SerialName("owner_bot_name") val ownerBotName: String,
    @SerialName("origin_bot_id") val originBotId: String? = null,
    @SerialName("origin_bot_name") val originBotName: String? = null,
    val title: String,
    val status: WorkItemStatus,
    val priority: WorkItemPriority = WorkItemPriority.P2,
    val revision: Long = 1L,
    @SerialName("created_at") val createdAt: String,
    @SerialName("updated_at") val updatedAt: String,
    @SerialName("closed_at") val closedAt: String? = null,
    val description: String = "",
    @SerialName("done_means") val doneMeans: String = "",
    @SerialName("waiting_note") val waitingNote: String? = null,
    @SerialName("waiting_since") val waitingSince: String? = null,
    @SerialName("pending_inbox_count") val pendingInboxCount: Int = 0,
    @SerialName("pending_inbox_ids") val pendingInboxIds: List<String> = emptyList(),
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("worktree_id") val worktreeId: String? = null,
    @SerialName("worktree_branch") val worktreeBranch: String? = null,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("swarm_task_id") val swarmTaskId: String? = null,
    @SerialName("active_ask") val activeAsk: WorkItemAskView? = null,
    val source: WorkItemSourceView? = null,
    val progress: WorkItemProgressSummary = WorkItemProgressSummary(),
    @SerialName("github_pr_snapshot") val githubPrSnapshot: GitHubLinkSnapshotView? = null,
)

/** `GET /v1/items` cursor-paginated response (`WorkItemListResponse` in OpenAPI). */
@Serializable
data class WorkItemListResponse(
    val items: List<WorkItemView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** Shared artifact entry registered on a WorkItem (`WorkItemArtifactView` / Go `ArtifactView`). */
@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class WorkItemArtifactView(
    @SerialName("item_id") val itemId: String = "",
    val filename: String = "",
    @SerialName("rel_path") @JsonNames("path", "rel_path") val relPath: String = "",
    @SerialName("content_type") val contentType: String = "application/octet-stream",
    @SerialName("size_bytes") val sizeBytes: Long = 0L,
    val sha256: String? = null,
    val label: String? = null,
    val kind: String? = null,
    @SerialName("producer_bot_id") val producerBotId: String? = null,
    val source: String = "artifacts",
    val uri: String = "",
    @SerialName("created_at") @JsonNames("updated_at", "created_at") val createdAt: String = "",
)

/** `GET /v1/items/{item_id}/artifacts` response (`WorkItemArtifactListResponse` / Go `ArtifactListResponse`). */
@OptIn(ExperimentalSerializationApi::class)
@Serializable
data class WorkItemArtifactListResponse(
    @SerialName("item_id") val itemId: String = "",
    @SerialName("artifacts_dir") val artifactsDir: String = "",
    @JsonNames("artifacts", "items") val items: List<WorkItemArtifactView> = emptyList(),
)

/** Structured progress milestone payload (`WorkItemProgressPayload` in OpenAPI). */
@Serializable
data class WorkItemProgressPayload(
    val percent: Int,
    val note: String? = null,
)

/** Single timeline entry on a WorkItem (`WorkItemCommentView` in OpenAPI). */
@Serializable
data class WorkItemCommentView(
    val id: String,
    @SerialName("item_id") val itemId: String,
    @SerialName("author_kind") val authorKind: String = "user",
    @SerialName("author_bot_id") val authorBotId: String? = null,
    val kind: String = "comment",
    val body: String = "",
    val attachments: List<String> = emptyList(),
    val ask: WorkItemAskView? = null,
    val progress: WorkItemProgressPayload? = null,
    val source: WorkItemSourceView? = null,
    @SerialName("reply_to_comment_id") val replyToCommentId: String? = null,
    @SerialName("reply_to_question") val replyToQuestion: String? = null,
    @SerialName("created_at") val createdAt: String,
)

/** `GET /v1/items/{item_id}/comments` response (`WorkItemCommentListResponse` in OpenAPI). */
@Serializable
data class WorkItemCommentListResponse(
    val items: List<WorkItemCommentView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/**
 * `POST /v1/items/{item_id}/comments` payload (`AddWorkItemCommentRequest` in OpenAPI).
 *
 * When [plain] is `true`, appends a supplemental note without waking or interrupting the active Bot.
 */
@Serializable
data class AddWorkItemCommentRequest(
    val body: String,
    val plain: Boolean? = null,
    val kind: String? = null,
    val progress: WorkItemProgressPayload? = null,
    val attachments: List<String>? = null,
)

/** External link attached to a WorkItem (`WorkItemLinkView` in OpenAPI). */
@Serializable
data class WorkItemLinkView(
    val id: String,
    @SerialName("item_id") val itemId: String,
    val label: String = "",
    @SerialName("link_kind") val linkKind: String = "url",
    @SerialName("target_ref") val targetRef: String = "",
    @SerialName("inbox_item_id") val inboxItemId: String? = null,
    @SerialName("github_snapshot") val githubSnapshot: GitHubLinkSnapshotView? = null,
    @SerialName("created_at") val createdAt: String = "",
)

/** Full flat WorkItem detail returned by `GET /v1/items/{item_id}` (`WorkItemDetailView` in OpenAPI). */
@Serializable
data class WorkItemDetailView(
    val id: String,
    @SerialName("owner_bot_id") val ownerBotId: String,
    @SerialName("owner_bot_name") val ownerBotName: String,
    @SerialName("origin_bot_id") val originBotId: String? = null,
    @SerialName("origin_bot_name") val originBotName: String? = null,
    val title: String,
    val status: WorkItemStatus,
    val priority: WorkItemPriority = WorkItemPriority.P2,
    val revision: Long = 1L,
    @SerialName("created_at") val createdAt: String,
    @SerialName("updated_at") val updatedAt: String,
    @SerialName("closed_at") val closedAt: String? = null,
    val description: String = "",
    @SerialName("done_means") val doneMeans: String = "",
    @SerialName("waiting_note") val waitingNote: String? = null,
    @SerialName("waiting_since") val waitingSince: String? = null,
    @SerialName("pending_inbox_count") val pendingInboxCount: Int = 0,
    @SerialName("pending_inbox_ids") val pendingInboxIds: List<String> = emptyList(),
    @SerialName("project_id") val projectId: String? = null,
    @SerialName("worktree_id") val worktreeId: String? = null,
    @SerialName("worktree_branch") val worktreeBranch: String? = null,
    @SerialName("session_id") val sessionId: String? = null,
    @SerialName("swarm_id") val swarmId: String? = null,
    @SerialName("swarm_task_id") val swarmTaskId: String? = null,
    @SerialName("active_ask") val activeAsk: WorkItemAskView? = null,
    val source: WorkItemSourceView? = null,
    val progress: WorkItemProgressSummary = WorkItemProgressSummary(),
    @SerialName("github_pr_snapshot") val githubPrSnapshot: GitHubLinkSnapshotView? = null,
    @SerialName("artifacts_dir") val artifactsDir: String? = null,
    val artifacts: List<WorkItemArtifactView> = emptyList(),
    val comments: List<WorkItemCommentView> = emptyList(),
    val links: List<WorkItemLinkView> = emptyList(),
)

/** `POST /v1/items/{item_id}/attachments` request (`UploadWorkItemAttachmentRequest` in OpenAPI). */
@Serializable
data class UploadWorkItemAttachmentRequest(
    val filename: String,
    @SerialName("content_type") val contentType: String = "application/octet-stream",
    @SerialName("data_base64") val dataBase64: String,
)

/** `POST /v1/items/{item_id}/attachments` response (`WorkItemAttachmentView` in OpenAPI). */
@Serializable
data class WorkItemAttachmentView(
    @SerialName("item_id") val itemId: String,
    val filename: String,
    @SerialName("content_type") val contentType: String,
    @SerialName("size_bytes") val sizeBytes: Long,
    val uri: String,
    @SerialName("data_base64") val dataBase64: String? = null,
)

/**
 * `GET /v1/worktrees/{worktree_id}/files/content` response (`FileContentResponse` in OpenAPI),
 * used to read Markdown/text shared artifacts under `item_<item_id>`.
 */
@Serializable
data class FileContentResponse(
    val path: String,
    val content: String? = null,
    val etag: String = "",
    val language: String = "",
    @SerialName("size_bytes") val sizeBytes: Long = 0L,
    @SerialName("is_binary") val isBinary: Boolean = false,
    val truncated: Boolean = false,
)

/** Execution node lease metadata (`HostLeaseMetadata` in OpenAPI). */
@Serializable
data class HostLeaseMetadata(
    val platform: String? = null,
    @SerialName("app_version") val appVersion: String? = null,
    @SerialName("electron_version") val electronVersion: String? = null,
    @SerialName("lease_id") val leaseId: String? = null,
)

/** Online execution host info returned by `GET /v1/hosts` (`HostInfo` in OpenAPI). */
@Serializable
data class HostInfo(
    @SerialName("host_id") val hostId: String,
    @SerialName("connection_id") val connectionId: String,
    @SerialName("display_name") val displayName: String? = null,
    @SerialName("device_id") val deviceId: String? = null,
    @SerialName("node_kind") val nodeKind: String = "desktop",
    val os: String? = null,
    val arch: String? = null,
    val transport: String = "direct",
    val capabilities: List<String> = emptyList(),
    val healthy: Boolean = true,
    @SerialName("active_jobs") val activeJobs: Int = 0,
    @SerialName("lease_epoch") val leaseEpoch: Long = 0L,
    @SerialName("cdp_ws_url") val cdpWsUrl: String? = null,
    @SerialName("connected_at") val connectedAt: String,
    @SerialName("last_heartbeat_at") val lastHeartbeatAt: String,
    val lease: HostLeaseMetadata? = null,
)

/** `GET /v1/hosts` response envelope (`HostListResponse` in OpenAPI). */
@Serializable
data class HostListResponse(
    val items: List<HostInfo> = emptyList(),
)

/** AGY quota model bucket (`AgyQuotaBucketView` in OpenAPI). */
@Serializable
data class AgyQuotaBucketView(
    val id: String,
    val group: String,
    val label: String,
    val window: String,
    @SerialName("window_minutes") val windowMinutes: Int,
    @SerialName("remaining_fraction") val remainingFraction: Double,
    @SerialName("used_percent") val usedPercent: Int,
    @SerialName("resets_at") val resetsAt: String? = null,
)

/** `GET /v1/harnesses/agy/quota` snapshot (`AgyQuotaSnapshotView` in OpenAPI). */
@Serializable
data class AgyQuotaSnapshotView(
    val status: String = "unavailable",
    val stale: Boolean = false,
    @SerialName("fetched_at") val fetchedAt: String? = null,
    @SerialName("most_constrained_percent") val mostConstrainedPercent: Int? = null,
    @SerialName("error_message") val errorMessage: String? = null,
    val buckets: List<AgyQuotaBucketView> = emptyList(),
)

/** Per-harness 24h usage row inside [UsageReportResponse] (`UsageByHarnessItemView` in OpenAPI). */
@Serializable
data class UsageByHarnessItemView(
    val harness: String,
    @SerialName("total_tokens") val totalTokens: Long = 0L,
    @SerialName("input_tokens") val inputTokens: Long = 0L,
    @SerialName("output_tokens") val outputTokens: Long = 0L,
    @SerialName("cache_read_tokens") val cacheReadTokens: Long = 0L,
    @SerialName("cache_write_tokens") val cacheWriteTokens: Long = 0L,
    @SerialName("cost_usd_est") val costUsdEst: Double = 0.0,
    @SerialName("cache_savings_usd_est") val cacheSavingsUsdEst: Double = 0.0,
    @SerialName("token_share") val tokenShare: Double = 0.0,
    @SerialName("cost_share") val costShare: Double = 0.0,
    @SerialName("run_count") val runCount: Long = 0L,
    @SerialName("session_count") val sessionCount: Long = 0L,
)

/** Per-model usage row inside [UsageReportResponse] (`UsageByModelItemView` in OpenAPI). */
@Serializable
data class UsageByModelItemView(
    val harness: String,
    val model: String,
    @SerialName("total_tokens") val totalTokens: Long = 0L,
    @SerialName("input_tokens") val inputTokens: Long = 0L,
    @SerialName("output_tokens") val outputTokens: Long = 0L,
    @SerialName("cached_tokens") val cachedTokens: Long = 0L,
    @SerialName("cache_read_tokens") val cacheReadTokens: Long = 0L,
    @SerialName("cache_write_tokens") val cacheWriteTokens: Long = 0L,
    @SerialName("cost_usd_est") val costUsdEst: Double = 0.0,
    @SerialName("cache_savings_usd_est") val cacheSavingsUsdEst: Double = 0.0,
    @SerialName("run_count") val runCount: Long = 0L,
    @SerialName("session_count") val sessionCount: Long = 0L,
)

/** Per-bot usage row inside [UsageReportResponse] (`UsageByBotItemView` in OpenAPI). */
@Serializable
data class UsageByBotItemView(
    @SerialName("bot_id") val botId: String,
    @SerialName("bot_name") val botName: String,
    @SerialName("total_tokens") val totalTokens: Long = 0L,
    @SerialName("input_tokens") val inputTokens: Long = 0L,
    @SerialName("output_tokens") val outputTokens: Long = 0L,
    @SerialName("cache_read_tokens") val cacheReadTokens: Long = 0L,
    @SerialName("cache_write_tokens") val cacheWriteTokens: Long = 0L,
    @SerialName("cost_usd_est") val costUsdEst: Double = 0.0,
    @SerialName("cache_savings_usd_est") val cacheSavingsUsdEst: Double = 0.0,
    @SerialName("run_count") val runCount: Long = 0L,
    @SerialName("session_count") val sessionCount: Long = 0L,
)

/** Provider quota/rate limit bar item inside [UsageReportResponse] (`UsageLimitItemView` in OpenAPI). */
@Serializable
data class UsageLimitItemView(
    val id: String,
    val label: String,
    val harness: String? = null,
    val used: Double = 0.0,
    val limit: Double = 0.0,
    val unit: String = "",
    @SerialName("used_percent") val usedPercent: Double = 0.0,
    @SerialName("resets_at") val resetsAt: String? = null,
)

/** Multi-engine usage aggregation returned by `GET /v1/usage` (`UsageReportResponse` in OpenAPI). */
@Serializable
data class UsageReportResponse(
    val window: String = "24h",
    @SerialName("window_start") val windowStart: String = "",
    @SerialName("window_end") val windowEnd: String = "",
    @SerialName("total_tokens") val totalTokens: Long = 0L,
    @SerialName("input_tokens") val inputTokens: Long = 0L,
    @SerialName("output_tokens") val outputTokens: Long = 0L,
    @SerialName("cache_read_tokens") val cacheReadTokens: Long = 0L,
    @SerialName("cache_write_tokens") val cacheWriteTokens: Long = 0L,
    @SerialName("cost_usd_est") val costUsdEst: Double = 0.0,
    @SerialName("cache_savings_usd_est") val cacheSavingsUsdEst: Double = 0.0,
    @SerialName("run_count") val runCount: Long = 0L,
    @SerialName("session_count") val sessionCount: Long = 0L,
    @SerialName("active_days") val activeDays: Int = 0,
    @SerialName("current_streak") val currentStreak: Int = 0,
    @SerialName("by_harness") val byHarness: List<UsageByHarnessItemView> = emptyList(),
    @SerialName("by_model") val byModel: List<UsageByModelItemView> = emptyList(),
    @SerialName("by_bot") val byBot: List<UsageByBotItemView> = emptyList(),
    val limits: List<UsageLimitItemView> = emptyList(),
)
