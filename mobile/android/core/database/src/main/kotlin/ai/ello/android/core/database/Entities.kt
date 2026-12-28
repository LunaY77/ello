package ai.ello.android.core.database

import androidx.room.ColumnInfo
import androidx.room.Entity
import androidx.room.Index

/**
 * Room entities partitioned strictly by `host_profile_id` composite primary keys so multi-host
 * switching and single-host 401 revocation guarantee zero cross-host data leakage.
 */

@Entity(
    tableName = "bot_folders",
    primaryKeys = ["host_profile_id", "id"],
)
data class BotFolderEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val id: String,
    val name: String,
    val position: Int,
    val revision: Long,
    @ColumnInfo(name = "updated_at") val updatedAt: String,
)

@Entity(
    tableName = "bots",
    primaryKeys = ["host_profile_id", "id"],
    indices = [Index(value = ["host_profile_id", "folder_id"])],
)
data class BotEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val id: String,
    val name: String,
    val role: String,
    val icon: String,
    val color: String,
    @ColumnInfo(name = "avatar_ref") val avatarRef: String? = null,
    val enabled: Boolean,
    val paused: Boolean,
    val muted: Boolean,
    @ColumnInfo(name = "folder_id") val folderId: String?,
    @ColumnInfo(name = "folder_position") val folderPosition: Int,
    @ColumnInfo(name = "default_harness_id") val defaultHarnessId: String,
    @ColumnInfo(name = "default_model") val defaultModel: String,
    @ColumnInfo(name = "active_run_count") val activeRunCount: Int,
    @ColumnInfo(name = "pending_inbox_count") val pendingInboxCount: Int,
    @ColumnInfo(name = "unread_session_count") val unreadSessionCount: Int,
    @ColumnInfo(name = "current_activity") val currentActivity: String = "",
    @ColumnInfo(name = "last_preview") val lastPreview: String = "",
    @ColumnInfo(name = "last_activity_at") val lastActivityAt: String = "",
    val revision: Long,
)

@Entity(
    tableName = "sessions",
    primaryKeys = ["host_profile_id", "id"],
    indices = [Index(value = ["host_profile_id", "bot_id"])],
)
data class SessionEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val id: String,
    @ColumnInfo(name = "bot_id") val botId: String,
    @ColumnInfo(name = "bot_name") val botName: String,
    @ColumnInfo(name = "session_kind") val sessionKind: String,
    @ColumnInfo(name = "harness_id") val harnessId: String,
    val title: String,
    val branch: String? = null,
    @ColumnInfo(name = "origin_bot_name") val originBotName: String? = null,
    @ColumnInfo(name = "parent_session_id") val parentSessionId: String? = null,
    @ColumnInfo(name = "last_message_preview") val lastMessagePreview: String = "",
    @ColumnInfo(name = "latest_seq") val latestSeq: Long,
    @ColumnInfo(name = "unread_count") val unreadCount: Int,
    @ColumnInfo(name = "pending_inbox_count") val pendingInboxCount: Int = 0,
    @ColumnInfo(name = "pending_ask_count") val pendingAskCount: Int = 0,
    @ColumnInfo(name = "work_item_count") val workItemCount: Int = 0,
    @ColumnInfo(name = "active_run_id") val activeRunId: String?,
    @ColumnInfo(name = "active_run_status") val activeRunStatus: String?,
    val revision: Long,
    @ColumnInfo(name = "updated_at") val updatedAt: String,
)

@Entity(
    tableName = "session_delegations",
    primaryKeys = ["host_profile_id", "parent_session_id", "id"],
    indices = [Index(value = ["host_profile_id", "parent_session_id"])],
)
data class SessionDelegationEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    @ColumnInfo(name = "parent_session_id") val parentSessionId: String,
    val id: String,
    @ColumnInfo(name = "session_id") val sessionId: String,
    @ColumnInfo(name = "bot_id") val botId: String,
    @ColumnInfo(name = "bot_name") val botName: String,
    @ColumnInfo(name = "bot_avatar_ref") val botAvatarRef: String? = null,
    @ColumnInfo(name = "origin_bot_name") val originBotName: String? = null,
    val title: String,
    val brief: String? = null,
    val branch: String? = null,
    val status: String,
    @ColumnInfo(name = "current_activity") val currentActivity: String? = null,
    @ColumnInfo(name = "started_at") val startedAt: String,
    @ColumnInfo(name = "elapsed_seconds") val elapsedSeconds: Long,
    @ColumnInfo(name = "sub_worker_count") val subWorkerCount: Int,
    @ColumnInfo(name = "pending_inbox_item_id") val pendingInboxItemId: String? = null,
)

@Entity(
    tableName = "session_records",
    primaryKeys = ["host_profile_id", "session_id", "node_id"],
    indices = [Index(value = ["host_profile_id", "session_id", "seq"])],
)
data class SessionRecordEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    @ColumnInfo(name = "session_id") val sessionId: String,
    @ColumnInfo(name = "node_id") val nodeId: String,
    val seq: Long,
    val kind: String,
    val role: String?,
    @ColumnInfo(name = "run_id") val runId: String?,
    @ColumnInfo(name = "source_kind") val sourceKind: String? = null,
    @ColumnInfo(name = "has_images") val hasImages: Boolean = false,
    @ColumnInfo(name = "tool_steps_json") val toolStepsJson: String? = null,
    @ColumnInfo(name = "data_json") val dataJson: String,
    @ColumnInfo(name = "created_at") val createdAt: String,
)

@Entity(
    tableName = "inbox_items",
    primaryKeys = ["host_profile_id", "id"],
    indices = [Index(value = ["host_profile_id", "state"])],
)
data class InboxItemEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val id: String,
    val kind: String,
    val state: String,
    @ColumnInfo(name = "bot_id") val botId: String,
    val title: String,
    val summary: String,
    @ColumnInfo(name = "payload_json") val payloadJson: String,
    val revision: Long,
    @ColumnInfo(name = "args_hash") val argsHash: String?,
    @ColumnInfo(name = "session_id") val sessionId: String?,
    @ColumnInfo(name = "expires_at") val expiresAt: String?,
    @ColumnInfo(name = "created_at") val createdAt: String,
)

/**
 * Strictly flat WorkItem cache entity (zero tree/hierarchy or dependency columns).
 */
@Entity(
    tableName = "work_items",
    primaryKeys = ["host_profile_id", "id"],
    indices = [Index(value = ["host_profile_id", "status"])],
)
data class WorkItemEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val id: String,
    @ColumnInfo(name = "owner_bot_id") val ownerBotId: String,
    @ColumnInfo(name = "owner_bot_name") val ownerBotName: String,
    @ColumnInfo(name = "origin_bot_id") val originBotId: String? = null,
    @ColumnInfo(name = "origin_bot_name") val originBotName: String? = null,
    val title: String,
    val description: String = "",
    val status: String,
    val priority: String,
    @ColumnInfo(name = "done_means") val doneMeans: String,
    @ColumnInfo(name = "waiting_note") val waitingNote: String?,
    @ColumnInfo(name = "waiting_since") val waitingSince: String? = null,
    @ColumnInfo(name = "pending_inbox_count") val pendingInboxCount: Int,
    @ColumnInfo(name = "session_id") val sessionId: String? = null,
    @ColumnInfo(name = "source_session_id") val sourceSessionId: String? = null,
    @ColumnInfo(name = "source_node_id") val sourceNodeId: String? = null,
    @ColumnInfo(name = "source_seq") val sourceSeq: Long? = null,
    @ColumnInfo(name = "artifact_count") val artifactCount: Int = 0,
    @ColumnInfo(name = "progress_percent") val progressPercent: Int? = null,
    @ColumnInfo(name = "pr_number") val prNumber: Int?,
    @ColumnInfo(name = "pr_state") val prState: String? = null,
    @ColumnInfo(name = "pr_ci_status") val prCiStatus: String?,
    @ColumnInfo(name = "pr_url") val prUrl: String? = null,
    val revision: Long,
    @ColumnInfo(name = "created_at") val createdAt: String = "",
    @ColumnInfo(name = "updated_at") val updatedAt: String,
)

@Entity(
    tableName = "work_item_details",
    primaryKeys = ["host_profile_id", "item_id"],
)
data class WorkItemDetailCacheEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    @ColumnInfo(name = "item_id") val itemId: String,
    @ColumnInfo(name = "detail_json") val detailJson: String,
    @ColumnInfo(name = "updated_at_ms") val updatedAtMs: Long,
)

@Entity(
    tableName = "work_item_artifacts",
    primaryKeys = ["host_profile_id", "item_id", "rel_path"],
    indices = [Index(value = ["host_profile_id", "item_id"])],
)
data class WorkItemArtifactEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    @ColumnInfo(name = "item_id") val itemId: String,
    @ColumnInfo(name = "rel_path") val relPath: String,
    val filename: String,
    @ColumnInfo(name = "content_type") val contentType: String,
    @ColumnInfo(name = "size_bytes") val sizeBytes: Long,
    val source: String,
    val uri: String,
    @ColumnInfo(name = "cached_text_content") val cachedTextContent: String? = null,
    @ColumnInfo(name = "created_at") val createdAt: String,
)

@Entity(
    tableName = "sync_cursors",
    primaryKeys = ["host_profile_id", "channel"],
)
data class SyncCursorEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val channel: String,
    @ColumnInfo(name = "last_seq") val lastSeq: Long,
    @ColumnInfo(name = "updated_at_ms") val updatedAtMs: Long,
)
