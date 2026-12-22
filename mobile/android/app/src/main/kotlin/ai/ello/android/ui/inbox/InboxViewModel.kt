package ai.ello.android.ui.inbox

import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.InboxDecidedVia
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxState
import ai.ello.android.core.model.SyncConnectionState
import ai.ello.android.data.ActiveHostCoordinator
import ai.ello.android.data.InboxActionResult
import ai.ello.android.data.InboxRepository
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import dagger.hilt.android.lifecycle.HiltViewModel
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import javax.inject.Inject

enum class InboxHubSegment {
    APPROVALS,
    WORK_ITEMS,
}

data class InboxUiState(
    val selectedSegment: InboxHubSegment = InboxHubSegment.APPROVALS,
    val selectedWorkItemFilter: String? = null,
    val pendingItems: List<InboxItemView> = emptyList(),
    val botNameById: Map<String, String> = emptyMap(),
    val workItems: List<WorkItemEntity> = emptyList(),
    val isOffline: Boolean = false,
    val resolvingIds: Set<String> = emptySet(),
)

@HiltViewModel
class InboxViewModel @Inject constructor(
    private val hostCoordinator: ActiveHostCoordinator,
    private val inboxRepository: InboxRepository,
) : ViewModel() {

    private val selectedSegment = MutableStateFlow(InboxHubSegment.APPROVALS)
    private val selectedWorkItemFilter = MutableStateFlow<String?>(null)
    private val resolvingIds = MutableStateFlow<Set<String>>(emptySet())

    private val _snackbarEvents = MutableSharedFlow<String>(extraBufferCapacity = 4)
    val snackbarEvents: SharedFlow<String> = _snackbarEvents.asSharedFlow()

    val uiState: StateFlow<InboxUiState> = combine(
        selectedSegment,
        selectedWorkItemFilter,
        hostCoordinator.pendingInbox,
        hostCoordinator.bots,
        hostCoordinator.workItems,
        hostCoordinator.connectionState,
        resolvingIds,
    ) { values ->
        val segment = values[0] as InboxHubSegment
        val workFilter = values[1] as String?
        @Suppress("UNCHECKED_CAST")
        val rawInbox = values[2] as List<InboxItemEntity>
        @Suppress("UNCHECKED_CAST")
        val bots = values[3] as List<ai.ello.android.core.database.BotEntity>
        @Suppress("UNCHECKED_CAST")
        val rawWork = values[4] as List<WorkItemEntity>
        val conn = values[5] as SyncConnectionState
        @Suppress("UNCHECKED_CAST")
        val inFlight = values[6] as Set<String>

        val parsedInbox = rawInbox.mapNotNull { it.toViewOrNull() }
        val filteredWork = if (workFilter == null) {
            rawWork
        } else {
            rawWork.filter { it.status == workFilter }
        }

        InboxUiState(
            selectedSegment = segment,
            selectedWorkItemFilter = workFilter,
            pendingItems = parsedInbox,
            botNameById = bots.associate { it.id to it.name.removePrefix("@") },
            workItems = filteredWork,
            isOffline = conn is SyncConnectionState.OfflineReconnecting || conn is SyncConnectionState.Unauthorized401,
            resolvingIds = inFlight,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(5_000),
        initialValue = InboxUiState(),
    )

    fun selectSegment(segment: InboxHubSegment) {
        selectedSegment.value = segment
    }

    fun selectWorkItemFilter(status: String?) {
        selectedWorkItemFilter.value = status
    }

    fun refresh() = hostCoordinator.refreshAll()

    fun retrySync() = hostCoordinator.retrySync()

    fun resolveChoice(item: InboxItemView, optionId: String) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.Choice(
                decision = "selected",
                selectedOptionIds = listOf(optionId),
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveCmd(item: InboxItemView, allow: Boolean, rememberScope: String = "once") {
        submitResolve(
            item = item,
            request = InboxResolveRequest.Cmd(
                decision = if (allow) "allow" else "deny",
                rememberScope = rememberScope,
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveBrowserWrite(item: InboxItemView, allow: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.BrowserWrite(
                decision = if (allow) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveComputerForeground(item: InboxItemView, allow: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.ComputerForeground(
                decision = if (allow) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveBrowserHandoff(item: InboxItemView, completed: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.BrowserHandoff(
                action = if (completed) "completed" else "cancel",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveFail(item: InboxItemView, action: String) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.Fail(
                action = action,
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    fun resolveMemoryCandidate(item: InboxItemView, accept: Boolean) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.MemoryCandidate(
                action = if (accept) "accept" else "reject",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    private fun submitResolve(item: InboxItemView, request: InboxResolveRequest) {
        val host = hostCoordinator.activeHost.value ?: return
        if (item.id in resolvingIds.value) return
        resolvingIds.value = resolvingIds.value + item.id

        viewModelScope.launch {
            val result = inboxRepository.resolve(host, item.id, request)
            resolvingIds.value = resolvingIds.value - item.id
            when (result) {
                InboxActionResult.Resolved -> hostCoordinator.refreshAll()
                InboxActionResult.ConflictAlreadyHandled -> {
                    _snackbarEvents.tryEmit("该审批已在其他终端处理，状态已同步")
                    hostCoordinator.refreshAll()
                }
                InboxActionResult.Unauthorized -> {
                    // ActiveHostCoordinator has transitioned to Unauthorized401 and opened the re-pair prompt.
                }
                is InboxActionResult.Failed -> {
                    _snackbarEvents.tryEmit(result.message)
                }
            }
        }
    }

    private fun InboxItemEntity.toViewOrNull(): InboxItemView? = runCatching {
        val kindEnum = ElloJson.decodeFromString(InboxKind.serializer(), "\"$kind\"")
        val stateEnum = ElloJson.decodeFromString(InboxState.serializer(), "\"$state\"")
        val payloadObj = ElloJson.decodeFromString(JsonObject.serializer(), payloadJson)
        InboxItemView(
            id = id,
            kind = kindEnum,
            state = stateEnum,
            botId = botId,
            title = title,
            summary = summary,
            payload = payloadObj,
            revision = revision,
            createdAt = createdAt,
            argsHash = argsHash,
            sessionId = sessionId,
            expiresAt = expiresAt,
        )
    }.getOrNull()
}
