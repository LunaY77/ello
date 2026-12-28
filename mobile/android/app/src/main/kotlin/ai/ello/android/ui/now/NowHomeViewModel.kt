package ai.ello.android.ui.now

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.core.model.HostProfile
import ai.ello.android.data.HostStateSource
import ai.ello.android.ui.common.ElloUiFormatters
import ai.ello.android.ui.common.ElloUiFormatters.toViewOrNull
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

/** Single running item row in the `进行中` group of `01-now-home`. */
data class NowInProgressRow(
    val botId: String,
    val botName: String,
    val avatarRef: String?,
    val activityText: String,
    val timeLabel: String,
    val progressLabel: String?,
    val sessionId: String?,
)

/** Single Bot row in the `团队 Bot` group of `01-now-home`. */
data class NowTeamBotRow(
    val botId: String,
    val botName: String,
    val avatarRef: String?,
    val previewText: String,
    val timeLabel: String,
    val isPaused: Boolean,
    val isRunning: Boolean,
    val pendingNeedsYouCount: Int,
)

/** Immutable UI state for `01-now-home`. */
data class NowHomeUiState(
    val activeHost: HostProfile? = null,
    val hosts: List<HostProfile> = emptyList(),
    val showMultiHostSwitch: Boolean = false,
    val calmConnectionState: CalmConnectionState = CalmConnectionState.Connecting,
    val pendingNeedsYouCount: Int = 0,
    val latestNeedsYouSummary: String? = null,
    val inProgressRows: List<NowInProgressRow> = emptyList(),
    val teamBotRows: List<NowTeamBotRow> = emptyList(),
    val searchExpanded: Boolean = false,
    val searchQuery: String = "",
    val isRefreshing: Boolean = false,
    val showColdStartSkeleton: Boolean = true,
)

/**
 * Pure projection builder for `01-now-home`, keeping all visual invariants deterministic
 * and directly unit-testable.
 */
object NowHomeStateProjector {
    fun project(
        activeHost: HostProfile?,
        hosts: List<HostProfile>,
        calmState: CalmConnectionState,
        bots: List<BotEntity>,
        pendingInbox: List<InboxItemEntity>,
        workItems: List<WorkItemEntity>,
        liveRunActivities: Map<String, GlobalRunActivityPayload>,
        searchExpanded: Boolean,
        searchQuery: String,
        isRefreshing: Boolean,
        now: Instant = Instant.now(),
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): NowHomeUiState {
        val enabledBots = bots.filter { it.enabled }
        val botById = enabledBots.associateBy { it.id }

        val actionableInbox = pendingInbox
            .mapNotNull { it.toViewOrNull() }
            .filter { it.state.isActionablePending }

        val latestPending = actionableInbox.firstOrNull()
        val latestSummary = latestPending?.let { item ->
            val botName = (botById[item.botId]?.name ?: item.botId).removePrefix("@")
            val subject = item.title.ifBlank { item.summary }
            if (subject.isNotBlank()) "$botName · $subject" else botName
        }

        val activeRunsByBot = liveRunActivities.values
            .filter { it.isActiveRun && it.botId.isNotBlank() }
            .groupBy { it.botId }

        val inProgressItemsByBot = workItems
            .filter { it.status == "in_progress" }
            .groupBy { it.ownerBotId }

        val normalizedQuery = searchQuery.trim().lowercase(Locale.ROOT)
        fun matchesQuery(name: String, text: String): Boolean {
            if (normalizedQuery.isEmpty()) return true
            return name.lowercase(Locale.ROOT).contains(normalizedQuery) ||
                text.lowercase(Locale.ROOT).contains(normalizedQuery)
        }

        val inProgressRows = enabledBots
            .filter { bot ->
                !bot.paused && (
                    bot.activeRunCount > 0 ||
                        activeRunsByBot.containsKey(bot.id) ||
                        inProgressItemsByBot.containsKey(bot.id)
                    )
            }
            .mapNotNull { bot ->
                val liveRun = activeRunsByBot[bot.id]?.firstOrNull()
                val activeItem = inProgressItemsByBot[bot.id]?.firstOrNull()
                val pureName = bot.name.removePrefix("@")
                val activity = liveRun?.currentActivity?.takeIf { it.isNotBlank() }
                    ?: bot.currentActivity.takeIf { it.isNotBlank() }
                    ?: activeItem?.title?.takeIf { it.isNotBlank() }
                    ?: bot.lastPreview.ifBlank { bot.role.ifBlank { "正在执行任务" } }
                if (!matchesQuery(pureName, activity)) return@mapNotNull null

                val rawTs = liveRun?.updatedAt?.takeIf { it.isNotBlank() }
                    ?: activeItem?.updatedAt?.takeIf { it.isNotBlank() }
                    ?: bot.lastActivityAt
                val timeLabel = ElloUiFormatters.formatRelativeTime(rawTs, now, zoneId)
                    .ifBlank { if (liveRun != null || bot.activeRunCount > 0) "刚刚" else "" }

                val progressLabel = activeItem?.progressPercent?.let { pct ->
                    "${pct.coerceIn(0, 100)}%"
                } ?: inProgressItemsByBot[bot.id]?.size?.takeIf { it > 1 }?.let { total ->
                    val doneCount = workItems.count { it.ownerBotId == bot.id && it.status == "done" }
                    "$doneCount / ${doneCount + total}"
                }

                NowInProgressRow(
                    botId = bot.id,
                    botName = pureName,
                    avatarRef = bot.avatarRef,
                    activityText = activity,
                    timeLabel = timeLabel,
                    progressLabel = progressLabel,
                    sessionId = liveRun?.sessionId?.takeIf { it.isNotBlank() } ?: activeItem?.sessionId,
                )
            }

        val teamBotRows = enabledBots
            .mapNotNull { bot ->
                val pureName = bot.name.removePrefix("@")
                val liveRun = activeRunsByBot[bot.id]?.firstOrNull()
                val preview = liveRun?.currentActivity?.takeIf { it.isNotBlank() }
                    ?: bot.currentActivity.takeIf { it.isNotBlank() }
                    ?: bot.lastPreview.takeIf { it.isNotBlank() }
                    ?: bot.role.ifBlank { bot.defaultHarnessId }
                if (!matchesQuery(pureName, preview)) return@mapNotNull null

                val timeLabel = when {
                    bot.paused -> "已暂停"
                    else -> ElloUiFormatters.formatRelativeTime(
                        liveRun?.updatedAt?.takeIf { it.isNotBlank() } ?: bot.lastActivityAt,
                        now,
                        zoneId,
                    )
                }

                val botPendingCount = bot.pendingInboxCount.coerceAtLeast(
                    actionableInbox.count { it.botId == bot.id },
                )

                NowTeamBotRow(
                    botId = bot.id,
                    botName = pureName,
                    avatarRef = bot.avatarRef,
                    previewText = preview,
                    timeLabel = timeLabel,
                    isPaused = bot.paused,
                    isRunning = !bot.paused && (bot.activeRunCount > 0 || liveRun != null),
                    pendingNeedsYouCount = botPendingCount,
                )
            }
            .sortedWith(
                compareByDescending<NowTeamBotRow> { it.pendingNeedsYouCount > 0 }
                    .thenByDescending { it.isRunning }
                    .thenBy { it.isPaused },
            )

        val showSkeleton = calmState is CalmConnectionState.Connecting &&
            enabledBots.isEmpty() &&
            actionableInbox.isEmpty() &&
            workItems.isEmpty()

        return NowHomeUiState(
            activeHost = activeHost,
            hosts = hosts,
            showMultiHostSwitch = hosts.size >= 2,
            calmConnectionState = calmState,
            pendingNeedsYouCount = actionableInbox.size,
            latestNeedsYouSummary = latestSummary,
            inProgressRows = inProgressRows,
            teamBotRows = teamBotRows,
            searchExpanded = searchExpanded,
            searchQuery = searchQuery,
            isRefreshing = isRefreshing,
            showColdStartSkeleton = showSkeleton,
        )
    }
}

/**
 * ViewModel for `01-now-home`: combines active host status, actionable Needs You summary,
 * running Bot/WorkItem rows, and the flat Team Bots overview.
 */
@HiltViewModel
class NowHomeViewModel @Inject constructor(
    private val hostState: HostStateSource,
) : ViewModel() {

    private val searchExpanded = MutableStateFlow(false)
    private val searchQuery = MutableStateFlow("")
    private val isRefreshing = MutableStateFlow(false)

    val uiState: StateFlow<NowHomeUiState> = combine(
        hostState.activeHost,
        hostState.hosts,
        hostState.calmConnectionState,
        hostState.bots,
        hostState.pendingInbox,
        hostState.workItems,
        hostState.liveRunActivities,
        searchExpanded,
        searchQuery,
        isRefreshing,
    ) { values ->
        @Suppress("UNCHECKED_CAST")
        NowHomeStateProjector.project(
            activeHost = values[0] as HostProfile?,
            hosts = values[1] as List<HostProfile>,
            calmState = values[2] as CalmConnectionState,
            bots = values[3] as List<BotEntity>,
            pendingInbox = values[4] as List<InboxItemEntity>,
            workItems = values[5] as List<WorkItemEntity>,
            liveRunActivities = values[6] as Map<String, GlobalRunActivityPayload>,
            searchExpanded = values[7] as Boolean,
            searchQuery = values[8] as String,
            isRefreshing = values[9] as Boolean,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = NowHomeUiState(),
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
