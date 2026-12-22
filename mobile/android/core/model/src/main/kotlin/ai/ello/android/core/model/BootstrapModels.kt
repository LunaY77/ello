package ai.ello.android.core.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/** Supported agent execution engines (`HarnessId` in OpenAPI). */
@Serializable
enum class HarnessId {
    @SerialName("native")
    NATIVE,

    @SerialName("claude")
    CLAUDE,

    @SerialName("codex")
    CODEX,

    @SerialName("agy")
    AGY,
}

/** Bot folder grouping metadata (`BotFolderView` in OpenAPI). */
@Serializable
data class BotFolderView(
    val id: String,
    val name: String,
    val position: Int,
    val revision: Int,
    @SerialName("created_at") val createdAt: String,
    @SerialName("updated_at") val updatedAt: String,
)

/** Bot summary row returned by `GET /v1/bootstrap` (`BootstrapBotSummary`). */
@Serializable
data class BootstrapBotSummary(
    val id: String,
    val name: String,
    val role: String,
    val icon: String,
    val color: String,
    val enabled: Boolean,
    val paused: Boolean,
    val muted: Boolean,
    @SerialName("folder_id") val folderId: String? = null,
    @SerialName("folder_position") val folderPosition: Int = 0,
    @SerialName("default_harness_id") val defaultHarnessId: String,
    @SerialName("default_model") val defaultModel: String,
    @SerialName("active_run_count") val activeRunCount: Int,
    @SerialName("pending_inbox_count") val pendingInboxCount: Int,
    @SerialName("unread_session_count") val unreadSessionCount: Int,
    val revision: Int,
)

/** Harness health summary returned by `GET /v1/bootstrap`. */
@Serializable
data class BootstrapHarnessSummary(
    @SerialName("harness_id") val harnessId: HarnessId,
    val installed: Boolean,
    val healthy: Boolean,
    @SerialName("cli_version") val cliVersion: String? = null,
    @SerialName("model_count") val modelCount: Int = 0,
    @SerialName("upgrade_available") val upgradeAvailable: Boolean = false,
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
    val revision: Int,
)

/** Minimal application settings subset from `GET /v1/bootstrap`. */
@Serializable
data class AppSettingsView(
    val revision: Int = 0,
    @SerialName("updated_at") val updatedAt: String? = null,
)

/** `GET /v1/bootstrap` full initial sync payload. */
@Serializable
data class BootstrapResponse(
    @SerialName("api_schema_version") val apiSchemaVersion: Int = 2,
    @SerialName("server_time") val serverTime: String,
    @SerialName("latest_change_seq") val latestChangeSeq: Long,
    @SerialName("inbox_pending_count") val inboxPendingCount: Int = 0,
    val bots: List<BootstrapBotSummary> = emptyList(),
    @SerialName("bot_folders") val botFolders: List<BotFolderView> = emptyList(),
    val projects: List<BootstrapProjectSummary> = emptyList(),
    val harnesses: List<BootstrapHarnessSummary> = emptyList(),
    val settings: AppSettingsView = AppSettingsView(),
)

/** Local mobile appearance preference. */
@Serializable
enum class ThemeMode {
    SYSTEM,
    LIGHT,
    DARK,
}
