package ai.ello.android.core.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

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

/** Child progress counts (`WorkItemProgressSummary` in OpenAPI). */
@Serializable
data class WorkItemProgressSummary(
    val total: Int = 0,
    val done: Int = 0,
    @SerialName("in_progress") val inProgress: Int = 0,
    @SerialName("needs_you") val needsYou: Int = 0,
    val waiting: Int = 0,
    val cancelled: Int = 0,
)

/** GitHub PR/Issue snapshot attached to a WorkItem (`GitHubLinkSnapshotView`). */
@Serializable
data class GitHubLinkSnapshotView(
    val owner: String,
    val repo: String,
    val number: Int,
    @SerialName("synced_at") val syncedAt: String,
    val title: String = "",
    val url: String = "",
    val state: String = "open",
    @SerialName("ci_status") val ciStatus: String = "neutral",
    @SerialName("ci_summary") val ciSummary: String = "",
)

/** WorkItem view returned by `GET /v1/items` (`WorkItemView` in OpenAPI). */
@Serializable
data class WorkItemView(
    val id: String,
    val depth: Int = 0,
    @SerialName("owner_bot_id") val ownerBotId: String,
    @SerialName("owner_bot_name") val ownerBotName: String,
    val title: String,
    val status: WorkItemStatus,
    val priority: WorkItemPriority = WorkItemPriority.P2,
    val revision: Int,
    @SerialName("created_at") val createdAt: String,
    @SerialName("updated_at") val updatedAt: String,
    val description: String = "",
    @SerialName("done_means") val doneMeans: String = "",
    @SerialName("parent_item_id") val parentItemId: String? = null,
    @SerialName("waiting_note") val waitingNote: String? = null,
    @SerialName("pending_inbox_count") val pendingInboxCount: Int = 0,
    val progress: WorkItemProgressSummary = WorkItemProgressSummary(),
    @SerialName("github_pr_snapshot") val githubPrSnapshot: GitHubLinkSnapshotView? = null,
)

/** `GET /v1/items` cursor-paginated response. */
@Serializable
data class WorkItemListResponse(
    val items: List<WorkItemView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** Execution node lease metadata (`HostLeaseMetadata` in OpenAPI). */
@Serializable
data class HostLeaseMetadata(
    val platform: String? = null,
    @SerialName("app_version") val appVersion: String? = null,
    @SerialName("lease_id") val leaseId: String? = null,
)

/** Online execution host info returned by `GET /v1/hosts` (`DesktopHostInfo`). */
@Serializable
data class DesktopHostInfo(
    @SerialName("host_id") val hostId: String,
    @SerialName("connection_id") val connectionId: String,
    val capabilities: List<String> = emptyList(),
    val healthy: Boolean = true,
    @SerialName("connected_at") val connectedAt: String,
    @SerialName("last_heartbeat_at") val lastHeartbeatAt: String,
    val lease: HostLeaseMetadata? = null,
)

/** `GET /v1/hosts` response envelope. */
@Serializable
data class HostListResponse(
    val items: List<DesktopHostInfo> = emptyList(),
)

/** AGY quota model bucket (`AgyQuotaBucket` in OpenAPI). */
@Serializable
data class AgyQuotaBucket(
    val id: String,
    val group: String,
    val label: String,
    val window: String,
    @SerialName("window_minutes") val windowMinutes: Int,
    @SerialName("remaining_fraction") val remainingFraction: Double,
    @SerialName("used_percent") val usedPercent: Int,
    @SerialName("resets_at") val resetsAt: String? = null,
)

/** `GET /v1/harnesses/agy/quota` snapshot (`AgyQuotaSnapshot`). */
@Serializable
data class AgyQuotaSnapshot(
    val status: String = "unavailable",
    val stale: Boolean = false,
    @SerialName("fetched_at") val fetchedAt: String? = null,
    @SerialName("most_constrained_percent") val mostConstrainedPercent: Int? = null,
    @SerialName("error_message") val errorMessage: String? = null,
    val buckets: List<AgyQuotaBucket> = emptyList(),
)
