package ai.ello.android.ui.chats

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.BotFolderEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.HostProfile
import ai.ello.android.data.ActiveHostCoordinator
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import javax.inject.Inject

/** Grouped single-level Bot folder section for `BotListScreen`. */
data class BotFolderSection(
    val id: String,
    val title: String,
    val bots: List<BotEntity>,
    val collapsed: Boolean,
)

data class BotListUiState(
    val activeHost: HostProfile? = null,
    val hosts: List<HostProfile> = emptyList(),
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val searchQuery: String = "",
    val searchExpanded: Boolean = false,
    val sections: List<BotFolderSection> = emptyList(),
)

@HiltViewModel
class BotListViewModel @Inject constructor(
    private val hostCoordinator: ActiveHostCoordinator,
) : ViewModel() {

    private val searchQuery = MutableStateFlow("")
    private val searchExpanded = MutableStateFlow(false)
    private val collapsedFolders = MutableStateFlow<Set<String>>(emptySet())

    val uiState: StateFlow<BotListUiState> = combine(
        hostCoordinator.activeHost,
        hostCoordinator.hosts,
        hostCoordinator.calmConnectionState,
        hostCoordinator.folders,
        hostCoordinator.bots,
        searchQuery,
        searchExpanded,
        collapsedFolders,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        val activeHost = values[0] as HostProfile?
        @Suppress("UNCHECKED_CAST")
        val hosts = values[1] as List<HostProfile>
        val calmState = values[2] as CalmConnectionState
        @Suppress("UNCHECKED_CAST")
        val folders = values[3] as List<BotFolderEntity>
        @Suppress("UNCHECKED_CAST")
        val bots = values[4] as List<BotEntity>
        val query = values[5] as String
        val expanded = values[6] as Boolean
        @Suppress("UNCHECKED_CAST")
        val collapsed = values[7] as Set<String>

        val normalizedQuery = query.trim().lowercase()
        val filteredBots = if (normalizedQuery.isEmpty()) {
            bots.filter { it.enabled }
        } else {
            bots.filter { bot ->
                bot.enabled && (
                    bot.name.lowercase().contains(normalizedQuery) ||
                        bot.role.lowercase().contains(normalizedQuery) ||
                        bot.lastPreview.lowercase().contains(normalizedQuery)
                    )
            }
        }

        val sections = buildFolderSections(folders, filteredBots, collapsed)
        BotListUiState(
            activeHost = activeHost,
            hosts = hosts,
            calmConnectionState = calmState,
            searchQuery = query,
            searchExpanded = expanded,
            sections = sections,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = BotListUiState(),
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

    fun toggleFolder(folderId: String) {
        collapsedFolders.update { current ->
            if (folderId in current) current - folderId else current + folderId
        }
    }

    fun switchHost(hostId: String) = hostCoordinator.switchHost(hostId)

    fun retrySync() = hostCoordinator.retrySync()

    private fun buildFolderSections(
        folders: List<BotFolderEntity>,
        bots: List<BotEntity>,
        collapsed: Set<String>,
    ): List<BotFolderSection> {
        val botsByFolder = bots.groupBy { it.folderId }
        val result = mutableListOf<BotFolderSection>()

        for (folder in folders.sortedBy { it.position }) {
            val items = botsByFolder[folder.id].orEmpty()
            if (items.isNotEmpty()) {
                result += BotFolderSection(
                    id = folder.id,
                    title = folder.name,
                    bots = items,
                    collapsed = folder.id in collapsed,
                )
            }
        }

        val knownFolderIds = folders.map { it.id }.toSet()
        val ungrouped = bots.filter { it.folderId == null || it.folderId !in knownFolderIds }
        if (ungrouped.isNotEmpty()) {
            result += BotFolderSection(
                id = "__ungrouped__",
                title = "团队 Bot",
                bots = ungrouped,
                collapsed = "__ungrouped__" in collapsed,
            )
        }
        return result
    }
}
