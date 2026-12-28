package ai.ello.android.testing

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.BotFolderEntity
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.SessionDelegationEntity
import ai.ello.android.core.database.SessionEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.database.WorkItemArtifactEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.core.model.HostInfo
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.PairingUriParser
import ai.ello.android.core.model.ParsedPairingUri
import ai.ello.android.core.model.SessionDelegationView
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemAttachmentView
import ai.ello.android.core.model.WorkItemCommentView
import ai.ello.android.core.model.WorkItemDetailView
import ai.ello.android.core.model.WorkItemStatus
import ai.ello.android.core.network.ConnectivityObserver
import ai.ello.android.data.ApprovalDeepLink
import ai.ello.android.data.ApprovalNotifier
import ai.ello.android.data.ChatDataSource
import ai.ello.android.data.HostSettingsSource
import ai.ello.android.data.HostStateSource
import ai.ello.android.data.HostsLoadState
import ai.ello.android.data.InboxActionResult
import ai.ello.android.data.InboxActionSource
import ai.ello.android.data.OutgoingChatImage
import ai.ello.android.data.PairingDataSource
import ai.ello.android.data.RecordSyncResult
import ai.ello.android.data.SessionStreamUpdate
import ai.ello.android.data.WorkItemDataSource
import ai.ello.android.data.WorkItemPageResult
import ai.ello.android.data.WorkItemPaginationCursor
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import org.junit.rules.TestWatcher
import org.junit.runner.Description

/** JUnit rule binding `Dispatchers.Main` to a deterministic [TestDispatcher] for ViewModel tests. */
@OptIn(ExperimentalCoroutinesApi::class)
class MainDispatcherRule(
    val dispatcher: TestDispatcher = StandardTestDispatcher(),
) : TestWatcher() {
    override fun starting(description: Description) {
        Dispatchers.setMain(dispatcher)
    }

    override fun finished(description: Description) {
        Dispatchers.resetMain()
    }
}

/** Deterministic in-memory [HostStateSource] for `:app` ViewModel unit tests. */
class FakeHostStateSource(
    initialHosts: List<HostProfile> = listOf(sampleHostProfile()),
    initialActiveHost: HostProfile? = initialHosts.firstOrNull(),
    initialCalmState: CalmConnectionState = CalmConnectionState.Connected,
) : HostStateSource {
    val hostsLoadStateFlow = MutableStateFlow<HostsLoadState>(HostsLoadState.Ready(initialHosts))
    val hostsFlow = MutableStateFlow(initialHosts)
    val activeHostFlow = MutableStateFlow(initialActiveHost)
    val calmFlow = MutableStateFlow(initialCalmState)
    val liveRunsFlow = MutableStateFlow<Map<String, GlobalRunActivityPayload>>(emptyMap())
    val foldersFlow = MutableStateFlow<List<BotFolderEntity>>(emptyList())
    val botsFlow = MutableStateFlow<List<BotEntity>>(emptyList())
    val pendingInboxFlow = MutableStateFlow<List<InboxItemEntity>>(emptyList())
    val workItemsFlow = MutableStateFlow<List<WorkItemEntity>>(emptyList())
    val workItemsPaginationFlow = MutableStateFlow(WorkItemPaginationCursor())
    val pendingApprovalDeepLinkFlow = MutableStateFlow<ApprovalDeepLink?>(null)

    var refreshAllCalls: Int = 0
    var refreshInboxCalls: Int = 0
    var onRefreshInbox: (suspend () -> Unit)? = null
    val resolvedApprovals = mutableListOf<Pair<String, String>>()

    override val hostsLoadState: StateFlow<HostsLoadState> = hostsLoadStateFlow.asStateFlow()
    override val hosts: StateFlow<List<HostProfile>> = hostsFlow.asStateFlow()
    override val activeHost: StateFlow<HostProfile?> = activeHostFlow.asStateFlow()
    override val calmConnectionState: StateFlow<CalmConnectionState> = calmFlow.asStateFlow()
    override val liveRunActivities: StateFlow<Map<String, GlobalRunActivityPayload>> = liveRunsFlow.asStateFlow()
    override val folders: Flow<List<BotFolderEntity>> = foldersFlow
    override val bots: Flow<List<BotEntity>> = botsFlow
    override val pendingInbox: Flow<List<InboxItemEntity>> = pendingInboxFlow
    override val pendingInboxCount: Flow<Int> = pendingInboxFlow.map { it.size }
    override val workItems: Flow<List<WorkItemEntity>> = workItemsFlow
    override val workItemsPagination: StateFlow<WorkItemPaginationCursor> = workItemsPaginationFlow.asStateFlow()
    override val pendingApprovalDeepLink: StateFlow<ApprovalDeepLink?> = pendingApprovalDeepLinkFlow.asStateFlow()

    override fun switchHost(hostProfileId: String) {
        activeHostFlow.value = hostsFlow.value.firstOrNull { it.id == hostProfileId }
    }

    override fun retrySync() {
        calmFlow.value = CalmConnectionState.Connected
    }

    override fun refreshAll() {
        refreshAllCalls += 1
    }

    override suspend fun refreshInbox(host: HostProfile) {
        refreshInboxCalls += 1
        onRefreshInbox?.invoke()
    }

    override suspend fun handleUnauthorized401(hostProfileId: String) {
        calmFlow.value = CalmConnectionState.Unauthorized401(hostProfileId)
    }

    override fun consumeApprovalDeepLink(nonce: Long) {
        if (pendingApprovalDeepLinkFlow.value?.nonce == nonce) {
            pendingApprovalDeepLinkFlow.value = null
        }
    }

    override fun onApprovalResolved(hostProfileId: String, inboxItemId: String) {
        resolvedApprovals += hostProfileId to inboxItemId
    }
}

/** Deterministic in-memory [ChatDataSource] for `ChatSessionViewModel` unit tests. */
class FakeChatDataSource(
    private val defaultSession: SessionEntity = sampleSession(),
) : ChatDataSource {
    val sessionsFlow = MutableStateFlow(listOf(defaultSession))
    val delegationsFlow = MutableStateFlow<List<SessionDelegationEntity>>(emptyList())
    val recordsFlow = MutableStateFlow<List<SessionRecordEntity>>(emptyList())
    val streamEvents = MutableSharedFlow<SessionStreamUpdate>(extraBufferCapacity = 32)

    val sentMessages = mutableListOf<String>()
    var lastSyncAroundSeq: Long? = null
    var stopCalls: Int = 0
    var shouldFailSend: Boolean = false

    override suspend fun resolveOrCreateBotSession(host: HostProfile, botId: String): SessionEntity =
        sessionsFlow.value.firstOrNull { it.botId == botId && it.sessionKind == "home" }
            ?: defaultSession.copy(botId = botId)

    override suspend fun refreshBotSessions(host: HostProfile, botId: String): List<SessionEntity> =
        sessionsFlow.value.filter { it.botId == botId }

    override suspend fun createNewChatSession(
        host: HostProfile,
        botId: String,
        title: String,
    ): SessionEntity {
        val created = defaultSession.copy(
            id = "ses_new_${sessionsFlow.value.size + 1}",
            botId = botId,
            sessionKind = "btw",
            title = title.ifBlank { "新对话" },
        )
        sessionsFlow.update { listOf(created) + it }
        return created
    }

    override fun observeSessionsForBot(hostProfileId: String, botId: String): Flow<List<SessionEntity>> =
        sessionsFlow.map { list -> list.filter { it.botId == botId } }

    override fun observeDelegations(
        hostProfileId: String,
        parentSessionId: String,
    ): Flow<List<SessionDelegationEntity>> =
        delegationsFlow.map { list -> list.filter { it.parentSessionId == parentSessionId } }

    override suspend fun refreshDelegations(
        host: HostProfile,
        parentSessionId: String,
    ): List<SessionDelegationView> = emptyList()

    override fun observeCachedRecords(hostProfileId: String, sessionId: String): Flow<List<SessionRecordEntity>> =
        recordsFlow.map { list -> list.filter { it.sessionId == sessionId }.sortedBy { it.seq } }

    override suspend fun syncRecords(
        host: HostProfile,
        sessionId: String,
        afterSeq: Long?,
        aroundSeq: Long?,
        limit: Int,
    ): RecordSyncResult {
        lastSyncAroundSeq = aroundSeq
        val latest = recordsFlow.value.filter { it.sessionId == sessionId }.maxOfOrNull { it.seq } ?: 0L
        return RecordSyncResult(latestRecordSeq = latest, fetchedCount = 0)
    }

    override suspend fun sendMessage(
        host: HostProfile,
        sessionId: String,
        rawText: String,
        knownBotsByName: Map<String, String>,
        images: List<OutgoingChatImage>,
    ) {
        if (shouldFailSend) throw IllegalStateException("network failure")
        sentMessages += rawText
    }

    override suspend fun stopGeneration(host: HostProfile, sessionId: String) {
        stopCalls += 1
    }

    override fun streamSession(
        host: HostProfile,
        sessionId: String,
        lastEventId: Long,
    ): Flow<SessionStreamUpdate> = streamEvents
}

/** Deterministic in-memory [InboxActionSource] for Mobile Deck & floating approval card tests. */
class FakeInboxActionSource : InboxActionSource {
    private val _skipped = MutableStateFlow<List<String>>(emptyList())
    private val _deferred = MutableStateFlow<Set<String>>(emptySet())
    private val _needsRefresh = MutableStateFlow<Set<String>>(emptySet())

    override val skippedToTailIds: StateFlow<List<String>> = _skipped.asStateFlow()
    override val deferredChatCardIds: StateFlow<Set<String>> = _deferred.asStateFlow()
    override val needsRefreshCardIds: StateFlow<Set<String>> = _needsRefresh.asStateFlow()

    var nextResolveResult: InboxActionResult = InboxActionResult.AlreadyResolvedElsewhere
    var nextRefreshItem: InboxItemView? = null
    var nextRefreshResult: Result<InboxItemView?>? = null
    val resolvedRequests = mutableListOf<Pair<String, InboxResolveRequest>>()
    val receivedIdempotencyKeys = mutableListOf<String?>()
    var refreshedItemIds = mutableListOf<String>()

    override fun skipCardToTail(itemId: String) {
        _skipped.update { current -> (current - itemId) + itemId }
    }

    override fun applyDeckQueueOrdering(items: List<InboxItemView>): List<InboxItemView> {
        val tailOrder = _skipped.value
        if (tailOrder.isEmpty()) return items
        val tailIndex = tailOrder.withIndex().associate { it.value to it.index }
        val unskipped = items.filterNot { tailIndex.containsKey(it.id) }
        val skipped = items.filter { tailIndex.containsKey(it.id) }
            .sortedBy { tailIndex[it.id] ?: Int.MAX_VALUE }
        return unskipped + skipped
    }

    override fun deferChatApproval(itemId: String) {
        _deferred.update { it + itemId }
    }

    override fun reopenDeferredChatApproval(itemId: String) {
        _deferred.update { it - itemId }
    }

    override suspend fun refreshSingleItem(host: HostProfile, itemId: String): Result<InboxItemView?> {
        refreshedItemIds += itemId
        val override = nextRefreshResult
        if (override != null) {
            if (override.isSuccess) _needsRefresh.update { it - itemId }
            return override
        }
        _needsRefresh.update { it - itemId }
        return Result.success(nextRefreshItem)
    }

    override suspend fun resolve(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String?,
    ): InboxActionResult {
        resolvedRequests += itemId to request
        receivedIdempotencyKeys += idempotencyKey
        val result = nextResolveResult
        if (result is InboxActionResult.ParameterChangedNeedsRefresh) {
            _needsRefresh.update { it + itemId }
        } else if (result is InboxActionResult.Resolved || result is InboxActionResult.AlreadyResolvedElsewhere) {
            _skipped.update { it - itemId }
            _deferred.update { it - itemId }
            _needsRefresh.update { it - itemId }
        }
        return result
    }
}

/** Deterministic in-memory [HostSettingsSource] for `HostsSettingsViewModel` unit tests. */
class FakeHostSettingsSource(
    initialHosts: List<HostProfile> = listOf(sampleHostProfile()),
    initialActiveHost: HostProfile? = initialHosts.firstOrNull(),
    initialCalmState: CalmConnectionState = CalmConnectionState.Connected,
) : HostSettingsSource {
    val hostsFlow = MutableStateFlow(initialHosts)
    val activeHostFlow = MutableStateFlow(initialActiveHost)
    val calmFlow = MutableStateFlow(initialCalmState)
    val onlineNodesFlow = MutableStateFlow<List<HostInfo>>(emptyList())
    val pairedDevicesFlow = MutableStateFlow<List<DeviceView>>(emptyList())
    val agyQuotaFlow = MutableStateFlow<AgyQuotaSnapshotView?>(null)
    val usageReportFlow = MutableStateFlow<UsageReportResponse?>(null)
    val themeModeFlow = MutableStateFlow(ThemeMode.SYSTEM)
    val bgAlertsFlow = MutableStateFlow(false)

    val revokedDeviceIds = mutableListOf<String>()
    val revokedHostDevices = mutableListOf<Pair<String, String>>()
    val removedHostIds = mutableListOf<String>()
    val removedLocallyHostIds = mutableListOf<String>()
    var refreshUsageCalls: Int = 0
    var canPostNotificationsResult: Boolean = true
    var nextRevokeResult: Result<Unit> = Result.success(Unit)
    var nextRevokeForHostResult: Result<Unit> = Result.success(Unit)

    override val hosts: StateFlow<List<HostProfile>> = hostsFlow.asStateFlow()
    override val activeHost: StateFlow<HostProfile?> = activeHostFlow.asStateFlow()
    override val calmConnectionState: StateFlow<CalmConnectionState> = calmFlow.asStateFlow()
    override val onlineNodes: StateFlow<List<HostInfo>> = onlineNodesFlow.asStateFlow()
    override val pairedDevices: StateFlow<List<DeviceView>> = pairedDevicesFlow.asStateFlow()
    override val agyQuota: StateFlow<AgyQuotaSnapshotView?> = agyQuotaFlow.asStateFlow()
    override val usageReport: StateFlow<UsageReportResponse?> = usageReportFlow.asStateFlow()
    override val themeMode: StateFlow<ThemeMode> = themeModeFlow.asStateFlow()
    override val backgroundApprovalAlerts: StateFlow<Boolean> = bgAlertsFlow.asStateFlow()

    override fun switchHost(hostProfileId: String) {
        activeHostFlow.value = hostsFlow.value.firstOrNull { it.id == hostProfileId }
    }

    override fun setThemeMode(mode: ThemeMode) {
        themeModeFlow.value = mode
    }

    override fun setBackgroundApprovalAlerts(enabled: Boolean) {
        bgAlertsFlow.value = enabled
    }

    override fun canPostApprovalNotifications(): Boolean = canPostNotificationsResult

    override fun refreshUsage() {
        refreshUsageCalls += 1
    }

    override suspend fun revokeDevice(deviceId: String): Result<Unit> {
        revokedDeviceIds += deviceId
        if (nextRevokeResult.isSuccess) {
            pairedDevicesFlow.update { list -> list.filterNot { it.id == deviceId } }
        }
        return nextRevokeResult
    }

    override suspend fun revokeDeviceForHost(hostProfileId: String, deviceId: String): Result<Unit> {
        revokedHostDevices += hostProfileId to deviceId
        return nextRevokeForHostResult
    }

    override fun removeHost(hostProfileId: String) {
        removedHostIds += hostProfileId
        hostsFlow.update { list -> list.filterNot { it.id == hostProfileId } }
        if (activeHostFlow.value?.id == hostProfileId) {
            activeHostFlow.value = hostsFlow.value.firstOrNull()
        }
    }

    override suspend fun removeHostLocally(hostProfileId: String) {
        removedLocallyHostIds += hostProfileId
        removeHost(hostProfileId)
    }

    override fun retrySync() {
        calmFlow.value = CalmConnectionState.Connected
    }
}

/** Deterministic in-memory [PairingDataSource] for `QrScannerViewModel` unit tests. */
class FakePairingDataSource(
    private val nowEpochSeconds: Long = 1_700_000_000L,
) : PairingDataSource {
    var parseCalls: Int = 0
    var completePairingCalls: Int = 0
    var lastCompletedUri: ParsedPairingUri? = null
    var nextCompleteResult: Result<HostProfile> = Result.success(sampleHostProfile())

    override fun parseForConfirmation(rawUri: String): Result<ParsedPairingUri> {
        parseCalls += 1
        return PairingUriParser.parse(
            rawUri = rawUri,
            nowEpochSeconds = nowEpochSeconds,
            allowLoopback = false,
        )
    }

    override suspend fun completePairing(parsedUri: ParsedPairingUri): Result<HostProfile> {
        completePairingCalls += 1
        lastCompletedUri = parsedUri
        return nextCompleteResult
    }
}

/** Deterministic in-memory [WorkItemDataSource] for `TaskDetailViewModel` tests. */
class FakeWorkItemDataSource(
    private val detailsById: MutableMap<String, WorkItemDetailView> = mutableMapOf(),
) : WorkItemDataSource {
    val addedComments = mutableListOf<Triple<String, String, Boolean>>()
    val downloadedArtifacts = mutableListOf<Pair<String, WorkItemArtifactView>>()
    val requestedCursors = mutableListOf<String?>()
    var nextPageProvider: (
        (
            status: WorkItemStatus?,
            ownerBotId: String?,
            query: String?,
            cursor: String?,
        ) -> Result<WorkItemPageResult>
    )? = null

    override fun observeWorkItems(hostProfileId: String): Flow<List<WorkItemEntity>> =
        MutableStateFlow(emptyList())

    override fun observeArtifacts(hostProfileId: String, itemId: String): Flow<List<WorkItemArtifactEntity>> =
        MutableStateFlow(emptyList())

    override suspend fun fetchWorkItemsPage(
        host: HostProfile,
        status: WorkItemStatus?,
        ownerBotId: String?,
        query: String?,
        cursor: String?,
        limit: Int,
    ): Result<WorkItemPageResult> {
        requestedCursors += cursor
        return nextPageProvider?.invoke(status, ownerBotId, query, cursor)
            ?: Result.success(WorkItemPageResult(items = emptyList(), hasMore = false, nextCursor = null))
    }

    override suspend fun loadWorkItemDetail(host: HostProfile, itemId: String): Result<WorkItemDetailView> {
        val found = detailsById[itemId]
        return if (found != null) Result.success(found) else Result.failure(IllegalStateException("not found"))
    }

    override suspend fun readArtifactText(host: HostProfile, itemId: String, relPath: String): Result<String> =
        Result.success("# Report\nAll checks passed")

    override suspend fun addComment(
        host: HostProfile,
        itemId: String,
        body: String,
        plain: Boolean,
        attachments: List<String>?,
    ): Result<WorkItemCommentView> {
        addedComments += Triple(itemId, body, plain)
        return Result.success(
            WorkItemCommentView(
                id = "cmt_${addedComments.size}",
                itemId = itemId,
                authorKind = "user",
                body = body,
                createdAt = "2026-12-27T05:00:00Z",
            ),
        )
    }

    override suspend fun uploadAttachment(
        host: HostProfile,
        itemId: String,
        filename: String,
        contentType: String,
        rawBytes: ByteArray,
    ): Result<WorkItemAttachmentView> = Result.success(
        WorkItemAttachmentView(
            itemId = itemId,
            filename = filename,
            contentType = contentType,
            sizeBytes = rawBytes.size.toLong(),
            uri = "ello://items/$itemId/attachments/$filename",
        ),
    )

    override suspend fun downloadAttachmentBytes(
        host: HostProfile,
        itemId: String,
        filename: String,
    ): Result<ByteArray> = Result.success(byteArrayOf(1, 2, 3))

    override suspend fun downloadArtifactBytes(
        host: HostProfile,
        itemId: String,
        artifact: WorkItemArtifactView,
    ): Result<ByteArray> {
        downloadedArtifacts += itemId to artifact
        return Result.success(byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47))
    }
}

/** Deterministic in-memory [ConnectivityObserver] for ViewModel unit tests. */
class FakeConnectivityObserver(initialOnline: Boolean = true) : ConnectivityObserver {
    val onlineFlow = MutableStateFlow(initialOnline)
    override val isOnline: StateFlow<Boolean> = onlineFlow.asStateFlow()
}

/** Deterministic in-memory [ApprovalNotifier] for notification deduplication & cancellation tests. */
class FakeApprovalNotifier(var canPost: Boolean = true) : ApprovalNotifier {
    var ensureChannelCalls: Int = 0
    val notifiedItems = mutableListOf<Triple<String, String, InboxItemView>>()
    val cancelledItems = mutableListOf<Pair<String, String>>()
    val cancelledHosts = mutableListOf<String>()

    override fun ensureChannel() {
        ensureChannelCalls += 1
    }

    override fun canPostNotifications(): Boolean = canPost

    override fun notifyNewApproval(
        hostProfileId: String,
        hostName: String,
        botName: String,
        item: InboxItemView,
    ) {
        notifiedItems += Triple(hostProfileId, botName, item)
    }

    override fun cancelApproval(hostProfileId: String, inboxItemId: String) {
        cancelledItems += hostProfileId to inboxItemId
    }

    override fun cancelAllForHost(hostProfileId: String) {
        cancelledHosts += hostProfileId
    }
}

fun sampleHostProfile(
    id: String = "host_1",
    name: String = "MacBook Pro",
) = HostProfile(
    id = id,
    serverId = "srv_$id",
    serverName = name,
    endpoint = "http://100.80.10.1:8765",
    serverFingerprint = "K7mP9xQ2R4v",
    deviceId = "dev_1",
    tokenPrefix = "01JABC12",
    addedAtEpochMs = 1_700_000_000_000L,
)

fun sampleBot(
    id: String,
    name: String,
    hostId: String = "host_1",
    paused: Boolean = false,
    activeRunCount: Int = 0,
    pendingInboxCount: Int = 0,
    unreadSessionCount: Int = 0,
    currentActivity: String = "",
    lastPreview: String = "",
    lastActivityAt: String = "2026-12-27T05:00:00Z",
) = BotEntity(
    hostProfileId = hostId,
    id = id,
    name = name,
    role = "研发角色",
    icon = "bot",
    color = "#52525B",
    avatarRef = "preset:06",
    enabled = true,
    paused = paused,
    muted = false,
    folderId = null,
    folderPosition = 0,
    defaultHarnessId = "native",
    defaultModel = "auto",
    activeRunCount = activeRunCount,
    pendingInboxCount = pendingInboxCount,
    unreadSessionCount = unreadSessionCount,
    currentActivity = currentActivity,
    lastPreview = lastPreview,
    lastActivityAt = lastActivityAt,
    revision = 1L,
)

fun sampleSession(
    id: String = "ses_home_1",
    botId: String = "bot_backend",
    botName: String = "后端研发",
    kind: String = "home",
    title: String = "",
    activeRunStatus: String? = null,
) = SessionEntity(
    hostProfileId = "host_1",
    id = id,
    botId = botId,
    botName = botName,
    sessionKind = kind,
    harnessId = "native",
    title = title,
    lastMessagePreview = "已完成检查",
    latestSeq = 5L,
    unreadCount = 0,
    activeRunId = if (activeRunStatus != null) "run_1" else null,
    activeRunStatus = activeRunStatus,
    revision = 1L,
    updatedAt = "2026-12-27T05:00:00Z",
)

fun sampleCmdInboxEntity(
    id: String = "inb_cmd_1",
    botId: String = "bot_backend",
    sessionId: String = "ses_home_1",
    command: String = "go test ./internal/pairing/... -race",
) = InboxItemEntity(
    hostProfileId = "host_1",
    id = id,
    kind = "cmd",
    state = "pending",
    botId = botId,
    title = "运行竞态测试",
    summary = command,
    payloadJson = """{"command_or_args":"$command","cwd":"server/biz/service/pairing","tool":"bash"}""",
    revision = 3L,
    argsHash = "sha256:abc123",
    sessionId = sessionId,
    expiresAt = null,
    createdAt = "2026-12-27T05:01:00Z",
)

fun sampleWorkItemEntity(
    id: String,
    title: String,
    status: String,
    ownerBotId: String = "bot_backend",
    ownerBotName: String = "后端研发",
    pendingInboxCount: Int = 0,
    artifactCount: Int = 0,
    progressPercent: Int? = null,
    prNumber: Int? = null,
) = WorkItemEntity(
    hostProfileId = "host_1",
    id = id,
    ownerBotId = ownerBotId,
    ownerBotName = ownerBotName,
    title = title,
    status = status,
    priority = "p1",
    doneMeans = "所有单测通过",
    waitingNote = null,
    pendingInboxCount = pendingInboxCount,
    artifactCount = artifactCount,
    progressPercent = progressPercent,
    prNumber = prNumber,
    prCiStatus = "passed",
    revision = 1L,
    updatedAt = "2026-12-27T05:00:00Z",
)
