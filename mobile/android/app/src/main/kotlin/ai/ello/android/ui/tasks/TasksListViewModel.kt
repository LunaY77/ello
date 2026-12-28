package ai.ello.android.ui.tasks

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.WorkItemStatus
import ai.ello.android.data.HostStateSource
import ai.ello.android.data.WorkItemDataSource
import ai.ello.android.data.WorkItemPaginationCursor
import ai.ello.android.ui.common.ElloUiFormatters
import androidx.lifecycle.SavedStateHandle
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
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
    ;

    fun toWorkItemStatusOrNull(): WorkItemStatus? = when (this) {
        ALL -> null
        NEEDS_YOU -> WorkItemStatus.NEEDS_YOU
        IN_PROGRESS -> WorkItemStatus.IN_PROGRESS
        DONE -> WorkItemStatus.DONE
    }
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
    val hasMore: Boolean = false,
    val isLoadingMore: Boolean = false,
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
        hasMore: Boolean = false,
        isLoadingMore: Boolean = false,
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
            hasMore = hasMore,
            isLoadingMore = isLoadingMore,
            items = rows,
            filteredItemIds = rows.map { it.id },
        )
    }
}

/**
 * ViewModel for `03-tasks-flat-list`: strictly flat left-aligned task list with persisted status
 * filter, single-select Bot filter, inline search, cursor-based bottom pagination, and sibling ID
 * tracking for `k / N` detail paging.
 */
@HiltViewModel
class TasksListViewModel @Inject constructor(
    private val hostState: HostStateSource,
    private val workItemData: WorkItemDataSource,
    private val savedStateHandle: SavedStateHandle,
) : ViewModel() {

    private data class PaginationState(
        val filterKey: String = "",
        val hasMore: Boolean = false,
        val nextCursor: String? = null,
        val isLoadingMore: Boolean = false,
        val extraItems: List<WorkItemEntity> = emptyList(),
    )

    private val selectedStatus = MutableStateFlow(
        savedStateHandle.get<String>(KEY_SELECTED_STATUS)
            ?.let { raw -> runCatching { TaskStatusFilter.valueOf(raw) }.getOrNull() }
            ?: TaskStatusFilter.ALL,
    )
    private val selectedBotId = MutableStateFlow<String?>(
        savedStateHandle.get<String>(KEY_SELECTED_BOT_ID)?.takeIf { it.isNotBlank() },
    )
    private val searchExpanded = MutableStateFlow(
        savedStateHandle.get<Boolean>(KEY_SEARCH_EXPANDED) ?: false,
    )
    private val searchQuery = MutableStateFlow(
        savedStateHandle.get<String>(KEY_SEARCH_QUERY).orEmpty(),
    )
    private val isRefreshing = MutableStateFlow(false)
    private val paginationState = MutableStateFlow(PaginationState())
    private var paginationJob: Job? = null

    val uiState: StateFlow<TasksListUiState> = combine(
        hostState.calmConnectionState,
        hostState.workItems,
        hostState.bots,
        selectedStatus,
        selectedBotId,
        searchExpanded,
        searchQuery,
        isRefreshing,
        hostState.workItemsPagination,
        paginationState,
    ) { values ->
        val calm = values[0] as CalmConnectionState
        @Suppress("UNCHECKED_CAST")
        val workItems = values[1] as List<WorkItemEntity>
        @Suppress("UNCHECKED_CAST")
        val bots = values[2] as List<BotEntity>
        val statusFilter = values[3] as TaskStatusFilter
        val botFilter = values[4] as String?
        val expanded = values[5] as Boolean
        val query = values[6] as String
        val refreshing = values[7] as Boolean
        val hostPagination = values[8] as WorkItemPaginationCursor
        val localPagination = values[9] as PaginationState

        val activeHostId = hostState.activeHost.value?.id.orEmpty()
        val filterKey = buildFilterKey(activeHostId, statusFilter, botFilter, query)
        val isDefaultUnfiltered = statusFilter == TaskStatusFilter.ALL &&
            botFilter == null &&
            query.isBlank()

        val effectiveHasMore = when {
            localPagination.filterKey == filterKey -> localPagination.hasMore
            isDefaultUnfiltered && hostPagination.hostProfileId == activeHostId -> hostPagination.hasMore
            else -> false
        }
        val effectiveLoadingMore = localPagination.filterKey == filterKey && localPagination.isLoadingMore
        val mergedItems = if (localPagination.filterKey == filterKey && localPagination.extraItems.isNotEmpty()) {
            (workItems + localPagination.extraItems).distinctBy { it.id }
        } else {
            workItems
        }

        TasksListProjector.project(
            calmState = calm,
            workItems = mergedItems,
            bots = bots,
            selectedStatus = statusFilter,
            selectedBotId = botFilter,
            searchExpanded = expanded,
            searchQuery = query,
            isRefreshing = refreshing,
            hasMore = effectiveHasMore,
            isLoadingMore = effectiveLoadingMore,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = TasksListUiState(),
    )

    fun selectStatus(filter: TaskStatusFilter) {
        if (selectedStatus.value == filter) return
        selectedStatus.value = filter
        savedStateHandle[KEY_SELECTED_STATUS] = filter.name
        resetPaginationForFilterChange()
    }

    fun selectBot(botId: String?) {
        val clean = botId?.takeIf { it.isNotBlank() }
        if (selectedBotId.value == clean) return
        selectedBotId.value = clean
        savedStateHandle[KEY_SELECTED_BOT_ID] = clean
        resetPaginationForFilterChange()
    }

    fun clearAllFilters() {
        selectedStatus.value = TaskStatusFilter.ALL
        selectedBotId.value = null
        searchQuery.value = ""
        savedStateHandle[KEY_SELECTED_STATUS] = TaskStatusFilter.ALL.name
        savedStateHandle[KEY_SELECTED_BOT_ID] = null
        savedStateHandle[KEY_SEARCH_QUERY] = ""
        resetPaginationForFilterChange()
    }

    fun toggleSearch() {
        searchExpanded.update { wasExpanded ->
            val next = !wasExpanded
            savedStateHandle[KEY_SEARCH_EXPANDED] = next
            if (wasExpanded) {
                searchQuery.value = ""
                savedStateHandle[KEY_SEARCH_QUERY] = ""
                resetPaginationForFilterChange()
            }
            next
        }
    }

    fun updateSearchQuery(query: String) {
        if (searchQuery.value == query) return
        searchQuery.value = query
        savedStateHandle[KEY_SEARCH_QUERY] = query
        resetPaginationForFilterChange()
    }

    fun loadNextPage() {
        val host = hostState.activeHost.value ?: return
        val calm = hostState.calmConnectionState.value
        if (calm is CalmConnectionState.OfflineCached || calm is CalmConnectionState.Unauthorized401) return

        val statusFilter = selectedStatus.value
        val botFilter = selectedBotId.value
        val query = searchQuery.value
        val filterKey = buildFilterKey(host.id, statusFilter, botFilter, query)
        val isDefaultUnfiltered = statusFilter == TaskStatusFilter.ALL &&
            botFilter == null &&
            query.isBlank()

        val current = paginationState.value
        val hasMore: Boolean
        val nextCursor: String?
        val alreadyLoading: Boolean
        val extrasBefore: List<WorkItemEntity>
        if (current.filterKey == filterKey) {
            hasMore = current.hasMore
            nextCursor = current.nextCursor
            alreadyLoading = current.isLoadingMore
            extrasBefore = current.extraItems
        } else if (isDefaultUnfiltered && hostState.workItemsPagination.value.hostProfileId == host.id) {
            val hostCursor = hostState.workItemsPagination.value
            hasMore = hostCursor.hasMore
            nextCursor = hostCursor.nextCursor
            alreadyLoading = false
            extrasBefore = emptyList()
        } else {
            return
        }

        if (!hasMore || alreadyLoading || nextCursor.isNullOrBlank()) return
        val cursorToFetch = nextCursor

        paginationState.value = PaginationState(
            filterKey = filterKey,
            hasMore = true,
            nextCursor = cursorToFetch,
            isLoadingMore = true,
            extraItems = extrasBefore,
        )

        paginationJob?.cancel()
        paginationJob = viewModelScope.launch {
            val result = workItemData.fetchWorkItemsPage(
                host = host,
                status = statusFilter.toWorkItemStatusOrNull(),
                ownerBotId = botFilter,
                query = query.trim().takeIf { it.isNotEmpty() },
                cursor = cursorToFetch,
                limit = DEFAULT_PAGE_SIZE,
            )
            result.onSuccess { page ->
                paginationState.update { state ->
                    if (state.filterKey != filterKey) {
                        state
                    } else {
                        state.copy(
                            hasMore = page.hasMore,
                            nextCursor = page.nextCursor,
                            isLoadingMore = false,
                            extraItems = (state.extraItems + page.items).distinctBy { it.id },
                        )
                    }
                }
            }.onFailure { err ->
                if (err is CancellationException) throw err
                paginationState.update { state ->
                    if (state.filterKey == filterKey) state.copy(isLoadingMore = false) else state
                }
            }
        }
    }

    fun refresh() {
        if (isRefreshing.value) return
        paginationJob?.cancel()
        paginationState.value = PaginationState()
        viewModelScope.launch {
            isRefreshing.value = true
            hostState.refreshAll()
            delay(500L)
            isRefreshing.value = false
        }
    }

    fun retrySync() = hostState.retrySync()

    private fun resetPaginationForFilterChange() {
        paginationJob?.cancel()
        val host = hostState.activeHost.value
        val statusFilter = selectedStatus.value
        val botFilter = selectedBotId.value
        val query = searchQuery.value
        val isDefaultUnfiltered = statusFilter == TaskStatusFilter.ALL &&
            botFilter == null &&
            query.isBlank()

        if (isDefaultUnfiltered || host == null) {
            paginationState.value = PaginationState()
            return
        }

        val calm = hostState.calmConnectionState.value
        val filterKey = buildFilterKey(host.id, statusFilter, botFilter, query)
        paginationState.value = PaginationState(filterKey = filterKey)
        if (calm is CalmConnectionState.OfflineCached || calm is CalmConnectionState.Unauthorized401) {
            return
        }

        paginationJob = viewModelScope.launch {
            val result = workItemData.fetchWorkItemsPage(
                host = host,
                status = statusFilter.toWorkItemStatusOrNull(),
                ownerBotId = botFilter,
                query = query.trim().takeIf { it.isNotEmpty() },
                cursor = null,
                limit = DEFAULT_PAGE_SIZE,
            )
            result.onSuccess { page ->
                paginationState.update { state ->
                    if (state.filterKey != filterKey) {
                        state
                    } else {
                        state.copy(
                            hasMore = page.hasMore,
                            nextCursor = page.nextCursor,
                            isLoadingMore = false,
                            extraItems = page.items,
                        )
                    }
                }
            }.onFailure { err ->
                if (err is CancellationException) throw err
            }
        }
    }

    private fun buildFilterKey(
        hostId: String,
        status: TaskStatusFilter,
        botId: String?,
        query: String,
    ): String = "$hostId|${status.name}|${botId.orEmpty()}|${query.trim().lowercase(Locale.ROOT)}"

    companion object {
        private const val DEFAULT_PAGE_SIZE = 50
        private const val KEY_SELECTED_STATUS = "tasks_selected_status"
        private const val KEY_SELECTED_BOT_ID = "tasks_selected_bot_id"
        private const val KEY_SEARCH_EXPANDED = "tasks_search_expanded"
        private const val KEY_SEARCH_QUERY = "tasks_search_query"
    }
}
