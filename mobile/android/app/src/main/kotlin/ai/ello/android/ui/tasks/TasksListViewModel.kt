package ai.ello.android.ui.tasks

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.WorkItemEntity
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
import java.time.Instant
import java.time.ZoneId
import java.util.Locale
import javax.inject.Inject

/** Single-row lightweight status filter options for `03-tasks-flat-list`. */
enum class TaskStatusFilter(val label: String, val wireStatus: String?) {
    ALL("全部", null),
    NEEDS_YOU("待拍板", "needs_you"),
    IN_PROGRESS("进行中", "in_progress"),
    DONE("已完成", "done"),
}

/** Bot picker option inside the `Bot ▾` bottom sheet filter. */
data class TaskBotFilterOption(
    val id: String,
    val name: String,
    val avatarRef: String?,
)

/** Flat left-aligned row model rendered inside `03-tasks-flat-list`. */
data class FlatTaskRowUi(
    val id: String,
    val title: String,
    val status: String,
    val metaLine: String,
    val pendingInboxCount: Int,
    val progressPercent: Int?,
    val ownerBotId: String,
    val ownerBotName: String,
)

/** Immutable UI state for `03-tasks-flat-list`. */
data class TasksListUiState(
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val selectedStatus: TaskStatusFilter = TaskStatusFilter.ALL,
    val selectedBotId: String? = null,
    val selectedBotName: String? = null,
    val botFilterOptions: List<TaskBotFilterOption> = emptyList(),
    val searchExpanded: Boolean = false,
    val searchQuery: String = "",
    val isRefreshing: Boolean = false,
    val items: List<FlatTaskRowUi> = emptyList(),
    val filteredItemIds: List<String> = emptyList(),
)

/** Pure filter and flat row projection for `03-tasks-flat-list`. */
object TasksListProjector {
    fun project(
        calmState: CalmConnectionState,
        workItems: List<WorkItemEntity>,
        bots: List<BotEntity>,
        selectedStatus: TaskStatusFilter,
        selectedBotId: String?,
        searchExpanded: Boolean,
        searchQuery: String,
        isRefreshing: Boolean,
        now: Instant = Instant.now(),
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): TasksListUiState {
        val enabledBots = bots.filter { it.enabled }
        val botOptions = enabledBots.map { bot ->
            TaskBotFilterOption(
                id = bot.id,
                name = bot.name.removePrefix("@"),
                avatarRef = bot.avatarRef,
            )
        }
        val selectedBotName = selectedBotId?.let { id ->
            botOptions.firstOrNull { it.id == id }?.name
                ?: workItems.firstOrNull { it.ownerBotId == id }?.ownerBotName?.removePrefix("@")
        }

        val normalizedQuery = searchQuery.trim().lowercase(Locale.ROOT)
        val filtered = workItems.filter { item ->
            val statusMatches = when (selectedStatus) {
                TaskStatusFilter.ALL -> true
                TaskStatusFilter.NEEDS_YOU -> item.status == "needs_you" || item.pendingInboxCount > 0
                TaskStatusFilter.IN_PROGRESS -> item.status == "in_progress"
                TaskStatusFilter.DONE -> item.status == "done"
            }
            val botMatches = selectedBotId == null || item.ownerBotId == selectedBotId
            val queryMatches = normalizedQuery.isEmpty() ||
                item.title.lowercase(Locale.ROOT).contains(normalizedQuery) ||
                item.ownerBotName.removePrefix("@").lowercase(Locale.ROOT).contains(normalizedQuery)
            statusMatches && botMatches && queryMatches
        }

        val rows = filtered.map { item ->
            val pureOwner = item.ownerBotName.removePrefix("@")
            val timeStr = ElloUiFormatters.formatRelativeTime(item.updatedAt, now, zoneId)
            val metaLine = buildList {
                if (pureOwner.isNotBlank()) add(pureOwner)
                if (timeStr.isNotBlank()) add(timeStr)
                if (item.artifactCount > 0) add("${item.artifactCount} 份产物")
                item.prNumber?.takeIf { it > 0 }?.let { add("PR #$it") }
            }.joinToString(" · ")

            FlatTaskRowUi(
                id = item.id,
                title = item.title,
                status = item.status,
                metaLine = metaLine,
                pendingInboxCount = item.pendingInboxCount,
                progressPercent = item.progressPercent,
                ownerBotId = item.ownerBotId,
                ownerBotName = pureOwner,
            )
        }

        return TasksListUiState(
            calmConnectionState = calmState,
            selectedStatus = selectedStatus,
            selectedBotId = selectedBotId,
            selectedBotName = selectedBotName,
            botFilterOptions = botOptions,
            searchExpanded = searchExpanded,
            searchQuery = searchQuery,
            isRefreshing = isRefreshing,
            items = rows,
            filteredItemIds = rows.map { it.id },
        )
    }
}

/**
 * ViewModel for `03-tasks-flat-list`: strictly flat left-aligned task list with status filter,
 * single-select Bot filter, inline search, and sibling ID tracking for `k / N` detail paging.
 */
@HiltViewModel
class TasksListViewModel @Inject constructor(
    private val hostState: HostStateSource,
) : ViewModel() {

    private val selectedStatus = MutableStateFlow(TaskStatusFilter.ALL)
    private val selectedBotId = MutableStateFlow<String?>(null)
    private val searchExpanded = MutableStateFlow(false)
    private val searchQuery = MutableStateFlow("")
    private val isRefreshing = MutableStateFlow(false)

    val uiState: StateFlow<TasksListUiState> = combine(
        hostState.calmConnectionState,
        hostState.workItems,
        hostState.bots,
        selectedStatus,
        selectedBotId,
        searchExpanded,
        searchQuery,
        isRefreshing,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        TasksListProjector.project(
            calmState = values[0] as CalmConnectionState,
            workItems = values[1] as List<WorkItemEntity>,
            bots = values[2] as List<BotEntity>,
            selectedStatus = values[3] as TaskStatusFilter,
            selectedBotId = values[4] as String?,
            searchExpanded = values[5] as Boolean,
            searchQuery = values[6] as String,
            isRefreshing = values[7] as Boolean,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = TasksListUiState(),
    )

    fun selectStatus(filter: TaskStatusFilter) {
        selectedStatus.value = filter
    }

    fun selectBot(botId: String?) {
        selectedBotId.value = botId
    }

    fun clearAllFilters() {
        selectedStatus.value = TaskStatusFilter.ALL
        selectedBotId.value = null
        searchQuery.value = ""
    }

    fun toggleSearch() {
        searchExpanded.update { wasExpanded ->
            if (wasExpanded) searchQuery.value = ""
            !wasExpanded
        }
    }

    fun updateSearchQuery(query: String) {
        searchQuery.value = query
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
}
