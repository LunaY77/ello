package ai.ello.android.core.model

import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder

/** Supported agent execution engines (`HarnessId` in OpenAPI), with unknown tolerance. */
@Serializable(with = HarnessIdSerializer::class)
enum class HarnessId(val wireValue: String) {
    NATIVE("native"),
    CLAUDE("claude"),
    CODEX("codex"),
    AGY("agy"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<HarnessId> = entries.filter { it != UNKNOWN }

        fun fromWire(raw: String): HarnessId =
            knownEntries().firstOrNull { it.wireValue == raw } ?: UNKNOWN
    }
}

object HarnessIdSerializer : KSerializer<HarnessId> {
    override val descriptor: SerialDescriptor =
        PrimitiveSerialDescriptor("ai.ello.android.core.model.HarnessId", PrimitiveKind.STRING)

    override fun serialize(encoder: Encoder, value: HarnessId) {
        encoder.encodeString(value.wireValue)
    }

    override fun deserialize(decoder: Decoder): HarnessId =
        HarnessId.fromWire(decoder.decodeString())
}

/** Bot folder grouping metadata (`BotFolderView` in OpenAPI). */
@Serializable
data class BotFolderView(
    val id: String,
    val name: String,
    val position: Int = 0,
    val revision: Long = 1L,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
)

/** Bot summary row returned by `GET /v1/bootstrap` (`BootstrapBotSummary` in OpenAPI). */
@Serializable
data class BootstrapBotSummary(
    val id: String,
    val name: String,
    val role: String = "",
    val icon: String = "",
    val color: String = "",
    @SerialName("avatar_ref") val avatarRef: String? = null,
    val enabled: Boolean = true,
    val paused: Boolean = false,
    val muted: Boolean = false,
    @SerialName("folder_id") val folderId: String? = null,
    @SerialName("folder_position") val folderPosition: Int = 0,
    @SerialName("default_harness_id") val defaultHarnessId: String = "native",
    @SerialName("default_model") val defaultModel: String = "",
    @SerialName("active_run_count") val activeRunCount: Int = 0,
    @SerialName("pending_inbox_count") val pendingInboxCount: Int = 0,
    @SerialName("unread_session_count") val unreadSessionCount: Int = 0,
    val revision: Long = 1L,
)

/** Full Bot configuration view returned by `GET /v1/bots` (`BotView` in OpenAPI). */
@Serializable
data class BotView(
    val id: String,
    val name: String,
    val role: String = "",
    val icon: String = "",
    val color: String = "",
    @SerialName("avatar_ref") val avatarRef: String? = null,
    val enabled: Boolean = true,
    val paused: Boolean = false,
    val muted: Boolean = false,
    @SerialName("folder_id") val folderId: String? = null,
    @SerialName("folder_position") val folderPosition: Int = 0,
    @SerialName("home_session_id") val homeSessionId: String? = null,
    @SerialName("default_harness_id") val defaultHarnessId: String = "native",
    @SerialName("default_model") val defaultModel: String? = null,
    @SerialName("default_effort") val defaultEffort: String = "medium",
    @SerialName("default_fast") val defaultFast: Boolean = false,
    @SerialName("default_permission_mode") val defaultPermissionMode: String = "smart_auto",
    val revision: Long = 1L,
    @SerialName("soul_revision") val soulRevision: String = "",
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
    @SerialName("archived_at") val archivedAt: String? = null,
)

/** Cursor-paginated Bot list returned by `GET /v1/bots` (`BotPage` in OpenAPI). */
@Serializable
data class BotPage(
    val items: List<BotView> = emptyList(),
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("next_cursor") val nextCursor: String? = null,
)

/** Harness health summary returned by `GET /v1/bootstrap`. */
@Serializable
data class BootstrapHarnessSummary(
    @SerialName("harness_id") val harnessId: HarnessId,
    val installed: Boolean = false,
    val healthy: Boolean = false,
    @SerialName("cli_version") val cliVersion: String? = null,
    @SerialName("model_count") val modelCount: Int = 0,
    @SerialName("upgrade_available") val upgradeAvailable: Boolean = false,
)

/** Worktree summary nested under [BootstrapProjectSummary]. */
@Serializable
data class BootstrapWorktreeSummary(
    val id: String,
    @SerialName("project_id") val projectId: String,
    val name: String,
    @SerialName("display_name") val displayName: String? = null,
    val branch: String = "",
    val path: String = "",
    @SerialName("is_primary") val isPrimary: Boolean = false,
    @SerialName("owner_bot_id") val ownerBotId: String? = null,
    @SerialName("sleep_state") val sleepState: String = "active",
    val revision: Long = 1L,
)

/** Project summary returned by `GET /v1/bootstrap`. */
@Serializable
data class BootstrapProjectSummary(
    val id: String,
    val name: String,
    @SerialName("root_path") val rootPath: String,
    @SerialName("is_git_repo") val isGitRepo: Boolean,
    @SerialName("default_branch") val defaultBranch: String,
    @SerialName("default_bot_id") val defaultBotId: String? = null,
    val worktrees: List<BootstrapWorktreeSummary> = emptyList(),
    val revision: Long = 1L,
)

/** Minimal application settings subset from `GET /v1/bootstrap`. */
@Serializable
data class AppSettingsView(
    val revision: Long = 0L,
    @SerialName("updated_at") val updatedAt: String? = null,
)

/** `GET /v1/bootstrap` full initial sync payload. */
@Serializable
data class BootstrapResponse(
    @SerialName("api_schema_version") val apiSchemaVersion: Int = 1,
    @SerialName("server_time") val serverTime: String,
    @SerialName("latest_change_seq") val latestChangeSeq: Long,
    @SerialName("inbox_pending_count") val inboxPendingCount: Int = 0,
    val bots: List<BootstrapBotSummary> = emptyList(),
    @SerialName("bot_folders") val botFolders: List<BotFolderView> = emptyList(),
    val projects: List<BootstrapProjectSummary> = emptyList(),
    val harnesses: List<BootstrapHarnessSummary> = emptyList(),
    val settings: AppSettingsView = AppSettingsView(),
)

/** Local mobile appearance preference (`跟随` / `浅色` / `深色`). */
@Serializable
enum class ThemeMode {
    SYSTEM,
    LIGHT,
    DARK,
}
