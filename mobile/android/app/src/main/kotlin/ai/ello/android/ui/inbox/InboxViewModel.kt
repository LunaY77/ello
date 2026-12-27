package ai.ello.android.ui.inbox

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.InboxDecidedVia
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxState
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
    val needsRefreshIds: Set<String> = emptySet(),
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
        hostCoordinator.calmConnectionState,
        resolvingIds,
        inboxRepository.skippedToTailIds,
        inboxRepository.needsRefreshCardIds,
    ) { values ->
        val segment = values[0] as InboxHubSegment
        val workFilter = values[1] as String?
        @Suppress("UNCHECKED_CAST")
        val rawInbox = values[2] as List<InboxItemEntity>
        @Suppress("UNCHECKED_CAST")
        val bots = values[3] as List<BotEntity>
        @Suppress("UNCHECKED_CAST")
        val rawWork = values[4] as List<WorkItemEntity>
        val calm = values[5] as CalmConnectionState
        @Suppress("UNCHECKED_CAST")
        val inFlight = values[6] as Set<String>
        @Suppress("UNCHECKED_CAST")
        val refreshFlags = values[8] as Set<String>

        val parsedInbox = rawInbox
            .mapNotNull { it.toViewOrNull() }
            .filter { it.state.isActionablePending }
        val orderedInbox = inboxRepository.applyDeckQueueOrdering(parsedInbox)

        val filteredWork = if (workFilter == null) {
            rawWork
        } else {
            rawWork.filter { it.status == workFilter }
        }

        InboxUiState(
            selectedSegment = segment,
            selectedWorkItemFilter = workFilter,
            pendingItems = orderedInbox,
            botNameById = bots.associate { it.id to it.name.removePrefix("@") },
            workItems = filteredWork,
            isOffline = calm is CalmConnectionState.OfflineCached || calm is CalmConnectionState.Unauthorized401,
            resolvingIds = inFlight,
            needsRefreshIds = refreshFlags,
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

    fun skipCard(itemId: String) = inboxRepository.skipCardToTail(itemId)

    fun refreshSingleCard(itemId: String) {
        val host = hostCoordinator.activeHost.value ?: return
        viewModelScope.launch {
            inboxRepository.refreshSingleItem(host, itemId)
        }
    }

    fun resolveChoice(
        item: InboxItemView,
        optionIds: List<String>,
        note: String? = null,
        attachments: List<String>? = null,
    ) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.Choice(
                decision = "selected",
                selectedOptionIds = optionIds,
                attachments = attachments?.takeIf { it.isNotEmpty() },
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
                note = note?.trim()?.takeIf { it.isNotEmpty() },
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

    fun resolveBotOffer(item: InboxItemView, approve: Boolean, note: String? = null) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.BotOffer(
                decision = if (approve) "allow" else "deny",
                action = if (approve) "approve" else "reject",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
                note = note?.trim()?.takeIf { it.isNotEmpty() },
            ),
        )
    }

    fun resolveSoulEdit(item: InboxItemView, approve: Boolean, note: String? = null) {
        submitResolve(
            item = item,
            request = InboxResolveRequest.SoulEdit(
                decision = if (approve) "allow" else "deny",
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
                note = note?.trim()?.takeIf { it.isNotEmpty() },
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

    fun resolveMemoryCandidate(item: InboxItemView, accept: Boolean, editedBody: String? = null) {
        val action = when {
            !accept -> "reject"
            !editedBody.isNullOrBlank() -> "edit_accept"
            else -> "accept"
        }
        submitResolve(
            item = item,
            request = InboxResolveRequest.MemoryCandidate(
                action = action,
                editedBody = editedBody?.takeIf { accept && it.isNotBlank() },
                decidedVia = InboxDecidedVia.APP,
                expectedRevision = item.revision,
                expectedArgsHash = item.argsHash,
            ),
        )
    }

    private fun submitResolve(item: InboxItemView, request: InboxResolveRequest) {
        val host = hostCoordinator.activeHost.value ?: return
        if (!item.isActionable || item.id in resolvingIds.value) return
        resolvingIds.value = resolvingIds.value + item.id

        viewModelScope.launch {
            val result = inboxRepository.resolve(host, item.id, request)
            resolvingIds.value = resolvingIds.value - item.id
            when (result) {
                is InboxActionResult.Resolved -> hostCoordinator.refreshAll()
                InboxActionResult.AlreadyResolvedElsewhere -> {
                    _snackbarEvents.tryEmit("已在其他设备处理")
                    hostCoordinator.refreshAll()
                }
                is InboxActionResult.ParameterChangedNeedsRefresh -> {
                    _snackbarEvents.tryEmit(result.userMessage)
                }
                InboxActionResult.Unauthorized -> {
                    // ActiveHostCoordinator has transitioned to Unauthorized401 and opened HostAuthInvalidDialog.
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
