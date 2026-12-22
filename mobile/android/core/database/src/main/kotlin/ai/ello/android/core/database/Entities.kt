package ai.ello.android.core.database

import androidx.room.ColumnInfo
import androidx.room.Entity
import androidx.room.Index

/**
 * Room entities partitioned strictly by `host_profile_id` so multi-host switching
 * guarantees zero cross-host data leakage.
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
    val revision: Int,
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
    @ColumnInfo(name = "last_preview") val lastPreview: String = "",
    @ColumnInfo(name = "last_activity_at") val lastActivityAt: String = "",
    val revision: Int,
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
    @ColumnInfo(name = "latest_seq") val latestSeq: Long,
    @ColumnInfo(name = "unread_count") val unreadCount: Int,
    @ColumnInfo(name = "active_run_id") val activeRunId: String?,
    @ColumnInfo(name = "active_run_status") val activeRunStatus: String?,
    val revision: Int,
    @ColumnInfo(name = "updated_at") val updatedAt: String,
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
    val revision: Int,
    @ColumnInfo(name = "args_hash") val argsHash: String?,
    @ColumnInfo(name = "session_id") val sessionId: String?,
    @ColumnInfo(name = "expires_at") val expiresAt: String?,
    @ColumnInfo(name = "created_at") val createdAt: String,
)

@Entity(
    tableName = "work_items",
    primaryKeys = ["host_profile_id", "id"],
    indices = [Index(value = ["host_profile_id", "status"])],
)
data class WorkItemEntity(
    @ColumnInfo(name = "host_profile_id") val hostProfileId: String,
    val id: String,
    val depth: Int,
    @ColumnInfo(name = "parent_item_id") val parentItemId: String?,
    @ColumnInfo(name = "owner_bot_id") val ownerBotId: String,
    @ColumnInfo(name = "owner_bot_name") val ownerBotName: String,
    val title: String,
    val status: String,
    val priority: String,
    @ColumnInfo(name = "done_means") val doneMeans: String,
    @ColumnInfo(name = "waiting_note") val waitingNote: String?,
    @ColumnInfo(name = "pending_inbox_count") val pendingInboxCount: Int,
    @ColumnInfo(name = "pr_number") val prNumber: Int?,
    @ColumnInfo(name = "pr_ci_status") val prCiStatus: String?,
    val revision: Int,
    @ColumnInfo(name = "updated_at") val updatedAt: String,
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
