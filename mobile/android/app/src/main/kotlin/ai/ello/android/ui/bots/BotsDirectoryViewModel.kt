package ai.ello.android.ui.bots

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.BotFolderEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.data.HostStateSource
import ai.ello.android.ui.common.ElloUiFormatters
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.util.Locale
import javax.inject.Inject

/** Unread indicator priority tier for `02-bots-directory`. */
sealed class BotUnreadIndicator {
    data class NeedsYou(val count: Int) : BotUnreadIndicator()
    data class PlainUnread(val count: Int, val muted: Boolean) : BotUnreadIndicator()
    data object None : BotUnreadIndicator()
}

/** Display row model for a single Bot inside a collapsible folder group. */
data class BotsDirectoryItem(
    val botId: String,
    val pureName: String,
    val avatarRef: String?,
    val previewText: String,
    val timeLabel: String,
    val isRunning: Boolean,
    val isPaused: Boolean,
    val unreadIndicator: BotUnreadIndicator,
)

/** Collapsible folder group in `02-bots-directory`. */
data class BotsDirectorySection(
    val id: String,
    val title: String,
    val totalCount: Int,
    val items: List<BotsDirectoryItem>,
    val collapsed: Boolean,
)

/** Immutable UI state for `02-bots-directory`. */
data class BotsDirectoryUiState(
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val searchQuery: String = "",
    val searchExpanded: Boolean = false,
    val isRefreshing: Boolean = false,
    val sections: List<BotsDirectorySection> = emptyList(),
)

/**
 * ViewModel for `02-bots-directory`: folder-grouped borderless directory with inline search,
 * collapsible folder headers, quiet `已暂停` status, and 3-tier unread priority.
 */
@HiltViewModel
class BotsDirectoryViewModel @Inject constructor(
    private val hostState: HostStateSource,
) : ViewModel() {

    private val searchQuery = MutableStateFlow("")
    private val searchExpanded = MutableStateFlow(false)
    private val collapsedFolders = MutableStateFlow<Set<String>>(emptySet())
    private val isRefreshing = MutableStateFlow(false)

    val uiState: StateFlow<BotsDirectoryUiState> = combine(
        hostState.calmConnectionState,
        hostState.folders,
        hostState.bots,
        searchQuery,
        searchExpanded,
        collapsedFolders,
        isRefreshing,
    ) { values ->
        val calm = values[0] as CalmConnectionState
        @Suppress("UNCHECKED_CAST")
        val folders = values[1] as List<BotFolderEntity>
        @Suppress("UNCHECKED_CAST")
        val bots = values[2] as List<BotEntity>
        val query = values[3] as String
        val expanded = values[4] as Boolean
        @Suppress("UNCHECKED_CAST")
        val collapsed = values[5] as Set<String>
        val refreshing = values[6] as Boolean

        val normalizedQuery = query.trim().lowercase(Locale.ROOT)
        val filtered = bots.filter { bot ->
            bot.enabled && (
                normalizedQuery.isEmpty() ||
                    bot.name.removePrefix("@").lowercase(Locale.ROOT).contains(normalizedQuery) ||
                    bot.role.lowercase(Locale.ROOT).contains(normalizedQuery) ||
                    bot.lastPreview.lowercase(Locale.ROOT).contains(normalizedQuery)
                )
        }

        BotsDirectoryUiState(
            calmConnectionState = calm,
            searchQuery = query,
            searchExpanded = expanded,
            isRefreshing = refreshing,
            sections = buildSections(folders, filtered, collapsed),
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = BotsDirectoryUiState(),
    )

    fun toggleSearch() {
        searchExpanded.update { wasExpanded ->
            if (wasExpanded) searchQuery.value = ""
            !wasExpanded
        }
    }

    fun updateSearchQuery(query: String) {
        searchQuery.value = query
    }

    fun clearSearch() {
        searchQuery.value = ""
    }

    fun toggleFolder(folderId: String) {
        collapsedFolders.update { current ->
            if (folderId in current) current - folderId else current + folderId
        }
    }

    fun refresh() {
        if (isRefreshing.value) return
        viewModelScope.launch {
            isRefreshing.value = true
            hostState.refreshAll()
            delay(500L)
            isRefreshing.value = false
        }
    }

    fun retrySync() = hostState.retrySync()

    private fun buildSections(
        folders: List<BotFolderEntity>,
        bots: List<BotEntity>,
        collapsed: Set<String>,
    ): List<BotsDirectorySection> {
        val byFolder = bots.groupBy { it.folderId }
        val result = mutableListOf<BotsDirectorySection>()

        for (folder in folders.sortedBy { it.position }) {
            val folderBots = byFolder[folder.id].orEmpty()
            if (folderBots.isNotEmpty()) {
                result += BotsDirectorySection(
                    id = folder.id,
                    title = folder.name,
                    totalCount = folderBots.size,
                    items = folderBots.map(::toDirectoryItem),
                    collapsed = folder.id in collapsed,
                )
            }
        }

        val knownIds = folders.map { it.id }.toSet()
        val ungrouped = bots.filter { it.folderId == null || it.folderId !in knownIds }
        if (ungrouped.isNotEmpty()) {
            result += BotsDirectorySection(
                id = "__ungrouped__",
                title = "团队 Bot",
                totalCount = ungrouped.size,
                items = ungrouped.map(::toDirectoryItem),
                collapsed = "__ungrouped__" in collapsed,
            )
        }
        return result
    }

    private fun toDirectoryItem(bot: BotEntity): BotsDirectoryItem {
        val pureName = bot.name.removePrefix("@")
        val preview = when {
            bot.currentActivity.isNotBlank() -> bot.currentActivity
            bot.lastPreview.isNotBlank() -> bot.lastPreview
            bot.role.isNotBlank() -> bot.role
            else -> bot.defaultHarnessId
        }
        val timeLabel = when {
            bot.paused -> "已暂停"
            else -> ElloUiFormatters.formatRelativeTime(bot.lastActivityAt)
        }
        val unread = when {
            bot.pendingInboxCount > 0 -> BotUnreadIndicator.NeedsYou(bot.pendingInboxCount)
            bot.unreadSessionCount > 0 -> BotUnreadIndicator.PlainUnread(bot.unreadSessionCount, bot.muted)
            else -> BotUnreadIndicator.None
        }
        return BotsDirectoryItem(
            botId = bot.id,
            pureName = pureName,
            avatarRef = bot.avatarRef,
            previewText = preview,
            timeLabel = timeLabel,
            isRunning = !bot.paused && bot.activeRunCount > 0,
            isPaused = bot.paused,
            unreadIndicator = unread,
        )
    }
}
