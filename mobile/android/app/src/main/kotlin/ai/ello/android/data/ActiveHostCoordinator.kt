package ai.ello.android.data

import ai.ello.android.core.database.BotDao
import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.BotFolderEntity
import ai.ello.android.core.database.HostCacheCleaner
import ai.ello.android.core.database.InboxDao
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.SyncCursorDao
import ai.ello.android.core.database.SyncCursorEntity
import ai.ello.android.core.database.WorkItemDao
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.AgyQuotaSnapshotView
import ai.ello.android.core.model.BootstrapResponse
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.core.model.HostInfo
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxState
import ai.ello.android.core.model.SessionView
import ai.ello.android.core.model.StreamChannel
import ai.ello.android.core.model.SyncConnectionState
import ai.ello.android.core.model.SyncRecoveryAction
import ai.ello.android.core.model.SyncRecoveryStateMachine
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.core.model.WorkItemPriority
import ai.ello.android.core.model.WorkItemStatus
import ai.ello.android.core.model.WorkItemView
import ai.ello.android.core.network.ApiHttpException
import ai.ello.android.core.network.ConnectivityObserver
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.core.network.EncryptedHostStore
import ai.ello.android.core.network.SseStreamClient
import ai.ello.android.core.network.SseStreamMessage
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.flatMapLatest
import kotlinx.coroutines.flow.flowOf
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import java.time.Instant
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import javax.inject.Inject
import javax.inject.Singleton
import kotlin.coroutines.coroutineContext

/** Aggregated latest session preview and activity timestamp for one Bot derived from real `/v1/sessions`. */
data class BotSessionActivitySummary(
    val lastPreview: String = "",
    val lastActivityAt: String = "",
    val currentActivity: String = "",
)

/**
 * Coordinates the active Ello host scope, multi-host switching, Room cache persistence,
 * `3000ms` calm disconnect debouncing, pure-memory `run.activity` tracking, multi-engine
 * `/v1/usage` reporting, and Global SSE (`/v1/events/stream`) incremental sync.
 *
 * Switching hosts immediately cancels the previous host's SSE job and switches all Room
 * queries to the new `host_profile_id` partition for zero cross-host data leakage.
 */
@Singleton
@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class ActiveHostCoordinator @Inject constructor(
    private val hostStore: EncryptedHostStore,
    private val apiClient: ElloApiClient,
    private val sseClient: SseStreamClient,
    private val botDao: BotDao,
    private val inboxDao: InboxDao,
    private val workItemDao: WorkItemDao,
    private val syncCursorDao: SyncCursorDao,
    private val cacheCleaner: HostCacheCleaner,
    private val connectivityObserver: ConnectivityObserver,
    private val foregroundObserver: ForegroundObserver,
    private val approvalNotifications: ApprovalNotificationCoordinator,
    private val approvalNotifier: ApprovalNotifier,
) : HostStateSource, HostSettingsSource {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private var activeSyncJob: Job? = null
    private var calmDebounceJob: Job? = null
    private var coalescedBootstrapJob: Job? = null

    @Volatile
    private var lastSyncedEpochMs: Long = 0L

    override val hostsLoadState: StateFlow<HostsLoadState> = hostStore.hostProfiles
        .map<List<HostProfile>, HostsLoadState> { HostsLoadState.Ready(it) }
        .stateIn(
            scope = scope,
            started = SharingStarted.Eagerly,
            initialValue = HostsLoadState.Loading,
        )

    override val hosts: StateFlow<List<HostProfile>> = hostStore.hostProfiles.stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = emptyList(),
    )

    override val activeHost: StateFlow<HostProfile?> = combine(
        hostStore.hostProfiles,
        hostStore.activeHostId,
    ) { profiles, activeId ->
        profiles.firstOrNull { it.id == activeId } ?: profiles.firstOrNull()
    }.distinctUntilChanged().stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = null,
    )

    override val themeMode: StateFlow<ThemeMode> = hostStore.themeMode.stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = ThemeMode.SYSTEM,
    )

    override val backgroundApprovalAlerts: StateFlow<Boolean> = hostStore.backgroundApprovalAlerts.stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = false,
    )

    val keystoreResetNotice: StateFlow<Boolean> = hostStore.keystoreResetNotice

    private val _connectionState = MutableStateFlow<SyncConnectionState>(SyncConnectionState.Idle)
    val connectionState: StateFlow<SyncConnectionState> = _connectionState.asStateFlow()

    private val _calmConnectionState = MutableStateFlow<CalmConnectionState>(CalmConnectionState.Connecting)
    override val calmConnectionState: StateFlow<CalmConnectionState> = _calmConnectionState.asStateFlow()

    private val _liveRunActivities = MutableStateFlow<Map<String, GlobalRunActivityPayload>>(emptyMap())
    override val liveRunActivities: StateFlow<Map<String, GlobalRunActivityPayload>> = _liveRunActivities.asStateFlow()

    private val _onlineNodes = MutableStateFlow<List<HostInfo>>(emptyList())
    override val onlineNodes: StateFlow<List<HostInfo>> = _onlineNodes.asStateFlow()

    private val _pairedDevices = MutableStateFlow<List<DeviceView>>(emptyList())
    override val pairedDevices: StateFlow<List<DeviceView>> = _pairedDevices.asStateFlow()

    private val _agyQuota = MutableStateFlow<AgyQuotaSnapshotView?>(null)
    override val agyQuota: StateFlow<AgyQuotaSnapshotView?> = _agyQuota.asStateFlow()

    private val _usageReport = MutableStateFlow<UsageReportResponse?>(null)
    override val usageReport: StateFlow<UsageReportResponse?> = _usageReport.asStateFlow()

    private val _workItemsPagination = MutableStateFlow(WorkItemPaginationCursor())
    override val workItemsPagination: StateFlow<WorkItemPaginationCursor> = _workItemsPagination.asStateFlow()

    private val _pendingApprovalDeepLink = MutableStateFlow<ApprovalDeepLink?>(null)
    override val pendingApprovalDeepLink: StateFlow<ApprovalDeepLink?> = _pendingApprovalDeepLink.asStateFlow()

    override val folders: Flow<List<BotFolderEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else botDao.observeFolders(host.id)
    }

    override val bots: Flow<List<BotEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else botDao.observeBots(host.id)
    }

    override val pendingInbox: Flow<List<InboxItemEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else inboxDao.observePending(host.id)
    }

    override val pendingInboxCount: Flow<Int> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(0) else inboxDao.observePendingCount(host.id)
    }

    override val workItems: Flow<List<WorkItemEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else workItemDao.observeWorkItems(host.id)
    }

    /** Internal signal used to immediately cancel an active Global SSE collect on `resync_required`. */
    private class ResyncRequiredSignal : Exception("Global SSE requested immediate resync")

    init {
        hostStore.setReplacedHostCleanupHook { replacedIds ->
            for (oldHostProfileId in replacedIds) {
                approvalNotifications.onHostRemoved(oldHostProfileId)
                cacheCleaner.clearHost(oldHostProfileId)
            }
        }
        apiClient.setUnauthorizedListener { hostProfileId ->
            handleUnauthorized401(hostProfileId)
        }
        scope.launch {
            _connectionState.collect { raw ->
                updateCalmConnectionState(raw)
            }
        }
        scope.launch {
            activeHost.collect { host ->
                restartHostScope(host)
            }
        }
        scope.launch {
            var wasOnline = connectivityObserver.isOnline.value
            connectivityObserver.isOnline.collect { online ->
                if (!wasOnline && online) {
                    handleConnectivityOrForegroundRecovery()
                }
                wasOnline = online
            }
        }
        scope.launch {
            foregroundObserver.foregroundEvents.collect {
                handleConnectivityOrForegroundRecovery()
            }
        }
    }

    fun dismissKeystoreResetNotice() = hostStore.dismissKeystoreResetNotice()

    fun submitApprovalDeepLink(hostProfileId: String, inboxItemId: String) {
        _pendingApprovalDeepLink.value = ApprovalDeepLink(
            hostProfileId = hostProfileId,
            inboxItemId = inboxItemId,
        )
    }

    override fun consumeApprovalDeepLink(nonce: Long) {
        _pendingApprovalDeepLink.update { current ->
            if (current?.nonce == nonce) null else current
        }
    }

    override fun onApprovalResolved(hostProfileId: String, inboxItemId: String) {
        approvalNotifications.onApprovalResolved(hostProfileId, inboxItemId)
    }

    override fun setThemeMode(mode: ThemeMode) {
        scope.launch { hostStore.setThemeMode(mode) }
    }

    override fun setBackgroundApprovalAlerts(enabled: Boolean) {
        scope.launch {
            hostStore.setBackgroundApprovalAlerts(enabled)
            if (enabled) {
                approvalNotifier.ensureChannel()
            } else {
                approvalNotifications.onAlertsDisabled()
            }
        }
    }

    override fun canPostApprovalNotifications(): Boolean =
        approvalNotifier.canPostNotifications()

    override fun switchHost(hostProfileId: String) {
        scope.launch {
            hostStore.setActiveHost(hostProfileId)
        }
    }

    override fun retrySync() {
        val current = activeHost.value ?: return
        restartHostScope(current)
    }

    private fun handleConnectivityOrForegroundRecovery() {
        val current = activeHost.value ?: return
        val connState = _connectionState.value
        if (connState is SyncConnectionState.Unauthorized401) return
        val staleMs = System.currentTimeMillis() - lastSyncedEpochMs
        if (connState !is SyncConnectionState.Connected || staleMs >= FOREGROUND_SSE_STALE_MS) {
            restartHostScope(current)
            return
        }
        scope.launch {
            runCatching {
                val snap = apiClient.bootstrap(current)
                val avatarMap = fetchAvatarMapSafely(current)
                val sessionActivityMap = fetchSessionActivityMapSafely(current)
                persistBootstrap(current.id, snap, avatarMap, sessionActivityMap)
                lastSyncedEpochMs = System.currentTimeMillis()
                refreshAuxiliaryLists(current)
            }.onFailure { err ->
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    handleUnauthorized401(current.id)
                } else if (activeHost.value?.id == current.id) {
                    restartHostScope(current)
                }
            }
        }
    }

    override fun refreshUsage() {
        val current = activeHost.value ?: return
        scope.launch {
            runAuxiliaryCall(current) {
                val report = apiClient.getUsageReport(current, window = "24h")
                if (activeHost.value?.id == current.id) _usageReport.value = report
            }
            runAuxiliaryCall(current) {
                val quota = apiClient.getAgyQuota(current)
                if (activeHost.value?.id == current.id) _agyQuota.value = quota
            }
        }
    }

    override fun refreshAll() {
        val current = activeHost.value ?: return
        scope.launch {
            runCatching {
                val snap = apiClient.bootstrap(current)
                val avatarMap = fetchAvatarMapSafely(current)
                val sessionActivityMap = fetchSessionActivityMapSafely(current)
                persistBootstrap(current.id, snap, avatarMap, sessionActivityMap)
                refreshAuxiliaryLists(current)
            }.onFailure { err ->
                if (err is ApiHttpException && err.isUnauthorized) {
                    handleUnauthorized401(current.id)
                }
            }
        }
    }

    override suspend fun revokeDevice(deviceId: String): Result<Unit> {
        val current = activeHost.value ?: return Result.failure(IllegalStateException("No active host"))
        return runCatching {
            apiClient.revokeDevice(current, deviceId)
            _pairedDevices.value = apiClient.listDevices(current).items
        }.onFailure { err ->
            if (err is ApiHttpException && err.isUnauthorized) {
                handleUnauthorized401(current.id)
            }
        }
    }

    override suspend fun revokeDeviceForHost(hostProfileId: String, deviceId: String): Result<Unit> {
        val targetHost = hosts.value.firstOrNull { it.id == hostProfileId }
            ?: return Result.failure(IllegalStateException("未找到对应主机"))
        return runCatching {
            apiClient.revokeDevice(targetHost, deviceId)
            if (activeHost.value?.id == hostProfileId) {
                runCatching { _pairedDevices.value = apiClient.listDevices(targetHost).items }
            }
        }.onFailure { err ->
            if (err is ApiHttpException && err.isUnauthorized) {
                handleUnauthorized401(hostProfileId)
            }
        }
    }

    override fun removeHost(hostProfileId: String) {
        scope.launch {
            removeHostLocally(hostProfileId)
        }
    }

    override suspend fun removeHostLocally(hostProfileId: String) {
        if (activeHost.value?.id == hostProfileId) {
            activeSyncJob?.cancel()
            coalescedBootstrapJob?.cancel()
        }
        approvalNotifications.onHostRemoved(hostProfileId)
        cacheCleaner.clearHost(hostProfileId)
        hostStore.removeHost(hostProfileId)
    }

    private fun updateCalmConnectionState(raw: SyncConnectionState) {
        calmDebounceJob?.cancel()
        when (raw) {
            SyncConnectionState.Connected -> {
                lastSyncedEpochMs = System.currentTimeMillis()
                _calmConnectionState.value = CalmConnectionState.Connected
            }
            is SyncConnectionState.Unauthorized401 -> {
                _calmConnectionState.value = CalmConnectionState.Unauthorized401(raw.hostProfileId)
            }
            SyncConnectionState.Idle,
            SyncConnectionState.Connecting,
            -> {
                if (_calmConnectionState.value !is CalmConnectionState.Connected) {
                    _calmConnectionState.value = CalmConnectionState.Connecting
                }
            }
            is SyncConnectionState.OfflineReconnecting -> {
                calmDebounceJob = scope.launch {
                    delay(OFFLINE_DEBOUNCE_MS)
                    val label = formatLastSyncedTimeLabel(lastSyncedEpochMs)
                    _calmConnectionState.value = CalmConnectionState.OfflineCached(lastSyncedLabel = label)
                }
            }
        }
    }

    private fun formatLastSyncedTimeLabel(epochMs: Long): String? {
        if (epochMs <= 0L) return null
        return runCatching {
            HH_MM_FORMATTER.format(Instant.ofEpochMilli(epochMs).atZone(ZoneId.systemDefault()))
        }.getOrNull()
    }

    private fun restartHostScope(host: HostProfile?) {
        activeSyncJob?.cancel()
        coalescedBootstrapJob?.cancel()
        _liveRunActivities.value = emptyMap()
        _onlineNodes.value = emptyList()
        _pairedDevices.value = emptyList()
        _agyQuota.value = null
        _usageReport.value = null
        _workItemsPagination.value = WorkItemPaginationCursor(hostProfileId = host?.id.orEmpty())
        lastSyncedEpochMs = 0L

        if (host == null) {
            _connectionState.value = SyncConnectionState.Idle
            return
        }

        activeSyncJob = scope.launch {
            runHostSyncLoop(host)
        }
    }

    private suspend fun runHostSyncLoop(host: HostProfile) {
        val stateMachine = SyncRecoveryStateMachine()
        val persistedCursor = syncCursorDao.getCursor(host.id, "global") ?: 0L
        stateMachine.seedCursor(persistedCursor)
        var skipNextBootstrap = false

        while (true) {
            _connectionState.value = if (stateMachine.reconnectAttempt == 0) {
                SyncConnectionState.Connecting
            } else {
                SyncConnectionState.OfflineReconnecting(stateMachine.reconnectAttempt)
            }

            // 1) Initial bootstrap, Bot avatar hydration, & auxiliary lists
            //    (skipped right after `performResyncFallback` already synced fresh state)
            if (!skipNextBootstrap) {
                val bootstrapResult = runCatching {
                    val bootstrap = apiClient.bootstrap(host)
                    val avatarMap = fetchAvatarMapSafely(host)
                    val sessionActivityMap = fetchSessionActivityMapSafely(host)
                    persistBootstrap(host.id, bootstrap, avatarMap, sessionActivityMap)
                    stateMachine.resetCursor(bootstrap.latestChangeSeq)
                    persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                    lastSyncedEpochMs = System.currentTimeMillis()
                    refreshAuxiliaryLists(host)
                }
                if (bootstrapResult.isFailure) {
                    val err = bootstrapResult.exceptionOrNull()
                    if (err is CancellationException) throw err
                    val statusCode = (err as? ApiHttpException)?.statusCode
                    when (val action = stateMachine.onStreamFailure(statusCode)) {
                        SyncRecoveryAction.StopAndClearRevokedToken -> {
                            handleUnauthorized401(host.id)
                            return
                        }
                        is SyncRecoveryAction.ScheduleReconnect -> {
                            _connectionState.value = SyncConnectionState.OfflineReconnecting(
                                attempt = action.attempt,
                                reason = err?.message,
                            )
                            delay(action.delayMs)
                            continue
                        }
                        else -> Unit
                    }
                }
            }
            skipNextBootstrap = false

            // 2) Exchange short-lived 30s stream-ticket & connect Global SSE
            val ticketResult = runCatching {
                apiClient.issueStreamTicket(host, StreamChannel.EVENTS)
            }
            if (ticketResult.isFailure) {
                val err = ticketResult.exceptionOrNull()
                if (err is CancellationException) throw err
                val statusCode = (err as? ApiHttpException)?.statusCode
                when (val action = stateMachine.onStreamFailure(statusCode)) {
                    SyncRecoveryAction.StopAndClearRevokedToken -> {
                        handleUnauthorized401(host.id)
                        return
                    }
                    is SyncRecoveryAction.ScheduleReconnect -> {
                        _connectionState.value = SyncConnectionState.OfflineReconnecting(action.attempt, err?.message)
                        delay(action.delayMs)
                        continue
                    }
                    else -> Unit
                }
            }

            val ticket = ticketResult.getOrThrow().ticket
            var closedStatusCode: Int? = null
            var shouldResync = false

            try {
                sseClient.openGlobalStream(
                    host = host,
                    ticket = ticket,
                    lastEventId = stateMachine.lastEventSeq,
                ).collect { frame ->
                    when (frame) {
                        SseStreamMessage.Opened -> {
                            stateMachine.onConnected()
                            _connectionState.value = SyncConnectionState.Connected
                        }
                        is SseStreamMessage.Event -> {
                            if (frame.isResyncRequired) {
                                shouldResync = true
                                throw ResyncRequiredSignal()
                            } else {
                                handleGlobalSseEvent(host, frame, stateMachine)
                            }
                        }
                        is SseStreamMessage.Closed -> {
                            closedStatusCode = frame.httpStatusCode
                        }
                    }
                }
            } catch (_: ResyncRequiredSignal) {
                shouldResync = true
            } catch (e: ApiHttpException) {
                if (e.isUnauthorized) {
                    handleUnauthorized401(host.id)
                    return
                }
                closedStatusCode = e.statusCode
            }

            if (shouldResync) {
                val shouldContinue = performResyncFallback(host, stateMachine)
                if (!shouldContinue) return
                skipNextBootstrap = true
                continue
            }

            when (val action = stateMachine.onStreamFailure(closedStatusCode)) {
                SyncRecoveryAction.StopAndClearRevokedToken -> {
                    handleUnauthorized401(host.id)
                    return
                }
                is SyncRecoveryAction.ScheduleReconnect -> {
                    _connectionState.value = SyncConnectionState.OfflineReconnecting(action.attempt)
                    delay(action.delayMs)
                }
                else -> Unit
            }
        }
    }

    private suspend fun handleGlobalSseEvent(
        host: HostProfile,
        frame: SseStreamMessage.Event,
        stateMachine: SyncRecoveryStateMachine,
    ) {
        // 1) Pure-memory throttled `run.activity` updates live Bot activity without full `/v1/bootstrap`!
        val runActivity = frame.decodeRunActivityOrNull()
        if (runActivity != null) {
            _liveRunActivities.update { prev ->
                if (runActivity.isActiveRun) {
                    prev + (runActivity.runId to runActivity)
                } else {
                    prev - runActivity.runId
                }
            }
            if (runActivity.botId.isNotBlank()) {
                val activeForBot = _liveRunActivities.value.values.count {
                    it.botId == runActivity.botId && it.isActiveRun
                }
                botDao.updateBotRunActivity(
                    hostProfileId = host.id,
                    botId = runActivity.botId,
                    activeRunCount = activeForBot,
                    currentActivity = if (runActivity.isActiveRun) runActivity.currentActivity else "",
                    lastActivityAt = runActivity.updatedAt,
                )
            }
            return
        }

        val parsedId = frame.id?.toLongOrNull()
        val delta = frame.decodeGlobalDeltaOrNull()
        val seq = delta?.seq?.takeIf { it > 0L } ?: parsedId
        if (seq != null && seq > 0L) {
            stateMachine.onEventReceived(seq)
            persistGlobalCursor(host.id, stateMachine.lastEventSeq)
            lastSyncedEpochMs = System.currentTimeMillis()
        }

        val entity = delta?.entity.orEmpty()
        if (entity.isBlank()) return

        val refreshResult = runCatching {
            when (entity) {
                "inbox" -> refreshInbox(host)
                "work_item" -> refreshWorkItems(host)
                "bot" -> scheduleCoalescedBootstrap(host, refreshAvatars = true)
                "bot_folder", "session", "run" -> scheduleCoalescedBootstrap(host, refreshAvatars = false)
                "host_bridge", "device" -> refreshHostsAndDevices(host)
            }
        }
        val err = refreshResult.exceptionOrNull()
        if (err is CancellationException) throw err
        if (err is ApiHttpException && err.isUnauthorized) throw err
    }

    /**
     * Coalesces bursts of `bot` / `session` / `run` Global SSE deltas into at most one
     * `/v1/bootstrap` request per [BOOTSTRAP_COALESCE_MS], keeping the SSE reader non-blocking.
     */
    private fun scheduleCoalescedBootstrap(host: HostProfile, refreshAvatars: Boolean) {
        if (coalescedBootstrapJob?.isActive == true && !refreshAvatars) return
        coalescedBootstrapJob?.cancel()
        coalescedBootstrapJob = scope.launch {
            delay(BOOTSTRAP_COALESCE_MS)
            if (activeHost.value?.id != host.id) return@launch
            runCatching {
                val snap = apiClient.bootstrap(host)
                val avatars = if (refreshAvatars) fetchAvatarMapSafely(host) else emptyMap()
                val sessionActivities = fetchSessionActivityMapSafely(host)
                persistBootstrap(host.id, snap, avatars, sessionActivities)
            }.onFailure { err ->
                if (err is ApiHttpException && err.isUnauthorized) {
                    handleUnauthorized401(host.id)
                }
            }
        }
    }

    private suspend fun performResyncFallback(
        host: HostProfile,
        stateMachine: SyncRecoveryStateMachine,
    ): Boolean {
        suspend fun runFullBootstrap(): Boolean {
            val result = runCatching {
                val snap = apiClient.bootstrap(host)
                val avatars = fetchAvatarMapSafely(host)
                val sessionActivities = fetchSessionActivityMapSafely(host)
                persistBootstrap(host.id, snap, avatars, sessionActivities)
                stateMachine.resetCursor(snap.latestChangeSeq)
                persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                lastSyncedEpochMs = System.currentTimeMillis()
                refreshAuxiliaryLists(host)
            }
            val err = result.exceptionOrNull()
            if (err is CancellationException) throw err
            if (err is ApiHttpException && err.isUnauthorized) {
                handleUnauthorized401(host.id)
                return false
            }
            return true
        }

        return when (val action = stateMachine.onResyncRequired()) {
            is SyncRecoveryAction.FallbackChanges -> {
                val changesResult = runCatching { apiClient.getChanges(host, action.afterSeq) }
                val err = changesResult.exceptionOrNull()
                if (err is CancellationException) throw err
                if (err is ApiHttpException && err.isUnauthorized) {
                    handleUnauthorized401(host.id)
                    return false
                }
                val changes = changesResult.getOrNull()
                if (changes == null || stateMachine.onChangesFallbackResponse(changes) == SyncRecoveryAction.FallbackBootstrap) {
                    runFullBootstrap()
                } else {
                    persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                    lastSyncedEpochMs = System.currentTimeMillis()
                    val auxResult = runCatching {
                        val touchedEntities = changes.items.map { it.entity }.toSet()
                        if (touchedEntities.any { it in setOf("bot", "bot_folder", "session", "run") }) {
                            val snap = apiClient.bootstrap(host)
                            val avatars = if ("bot" in touchedEntities) fetchAvatarMapSafely(host) else emptyMap()
                            val sessionActivities = fetchSessionActivityMapSafely(host)
                            persistBootstrap(host.id, snap, avatars, sessionActivities)
                        }
                        if ("inbox" in touchedEntities) refreshInbox(host)
                        if ("work_item" in touchedEntities) refreshWorkItems(host)
                        if ("host_bridge" in touchedEntities || "device" in touchedEntities) {
                            refreshHostsAndDevices(host)
                        }
                    }
                    val auxErr = auxResult.exceptionOrNull()
                    if (auxErr is CancellationException) throw auxErr
                    if (auxErr is ApiHttpException && auxErr.isUnauthorized) {
                        handleUnauthorized401(host.id)
                        return false
                    }
                    true
                }
            }
            SyncRecoveryAction.FallbackBootstrap -> runFullBootstrap()
            else -> true
        }
    }

    /**
     * Handles HTTP 401 from ANY channel: clears ONLY [hostProfileId]'s credentials, transitions to
     * [SyncConnectionState.Unauthorized401], and stops ONLY that host's Global SSE sync job.
     */
    override suspend fun handleUnauthorized401(hostProfileId: String) {
        hostStore.clearCredentialsForHost(hostProfileId)
        if (activeHost.value?.id == hostProfileId) {
            coalescedBootstrapJob?.cancel()
            _connectionState.value = SyncConnectionState.Unauthorized401(hostProfileId)
            val syncJob = activeSyncJob
            val currentJob = coroutineContext[Job]
            if (syncJob != null && syncJob !== currentJob) {
                syncJob.cancel()
            }
        }
    }

    private suspend fun fetchAvatarMapSafely(host: HostProfile): Map<String, String?> {
        val result = runCatching {
            apiClient.listBots(host, includePaused = true, includeArchived = false).items
                .associate { it.id to it.avatarRef }
        }
        val err = result.exceptionOrNull()
        if (err is CancellationException) throw err
        if (err is ApiHttpException && err.isUnauthorized) {
            handleUnauthorized401(host.id)
            throw err
        }
        return result.getOrDefault(emptyMap())
    }

    private suspend fun fetchSessionActivityMapSafely(host: HostProfile): Map<String, BotSessionActivitySummary> {
        val result = runCatching {
            val sessions = apiClient.listSessions(
                host = host,
                botId = null,
                includeHome = true,
                limit = 200,
            ).items
            aggregateBotActivityFromSessions(sessions)
        }
        val err = result.exceptionOrNull()
        if (err is CancellationException) throw err
        if (err is ApiHttpException && err.isUnauthorized) {
            handleUnauthorized401(host.id)
            throw err
        }
        return result.getOrDefault(emptyMap())
    }

    private suspend fun persistBootstrap(
        hostProfileId: String,
        snap: BootstrapResponse,
        avatarByBotId: Map<String, String?> = emptyMap(),
        sessionActivityByBotId: Map<String, BotSessionActivitySummary> = emptyMap(),
    ) {
        val folderEntities = snap.botFolders.map { folder ->
            BotFolderEntity(
                hostProfileId = hostProfileId,
                id = folder.id,
                name = folder.name,
                position = folder.position,
                revision = folder.revision,
                updatedAt = folder.updatedAt,
            )
        }
        val botEntities = snap.bots.map { bot ->
            val sessionActivity = sessionActivityByBotId[bot.id]
            BotEntity(
                hostProfileId = hostProfileId,
                id = bot.id,
                name = bot.name.removePrefix("@"),
                role = bot.role,
                icon = bot.icon,
                color = bot.color,
                avatarRef = bot.avatarRef ?: avatarByBotId[bot.id],
                enabled = bot.enabled,
                paused = bot.paused,
                muted = bot.muted,
                folderId = bot.folderId,
                folderPosition = bot.folderPosition,
                defaultHarnessId = bot.defaultHarnessId,
                defaultModel = bot.defaultModel,
                activeRunCount = bot.activeRunCount,
                pendingInboxCount = bot.pendingInboxCount,
                unreadSessionCount = bot.unreadSessionCount,
                currentActivity = sessionActivity?.currentActivity.orEmpty(),
                lastPreview = sessionActivity?.lastPreview.orEmpty(),
                lastActivityAt = sessionActivity?.lastActivityAt.orEmpty(),
                revision = bot.revision,
            )
        }
        botDao.replaceFoldersAndBotsForHost(hostProfileId, folderEntities, botEntities)
    }

    private suspend fun refreshAuxiliaryLists(host: HostProfile) {
        refreshInbox(host)
        refreshWorkItems(host)
        refreshHostsAndDevices(host)
        runAuxiliaryCall(host) {
            val usage = apiClient.getUsageReport(host, window = "24h")
            if (activeHost.value?.id == host.id) _usageReport.value = usage
        }
        runAuxiliaryCall(host) {
            val quota = apiClient.getAgyQuota(host)
            if (activeHost.value?.id == host.id) _agyQuota.value = quota
        }
    }

    private suspend fun refreshHostsAndDevices(host: HostProfile) {
        runAuxiliaryCall(host) {
            val nodes = apiClient.listHosts(host).items
            if (activeHost.value?.id == host.id) _onlineNodes.value = nodes
        }
        runAuxiliaryCall(host) {
            val devices = apiClient.listDevices(host).items
            if (activeHost.value?.id == host.id) _pairedDevices.value = devices
        }
    }

    private suspend fun runAuxiliaryCall(host: HostProfile, block: suspend () -> Unit) {
        val result = runCatching { block() }
        val err = result.exceptionOrNull()
        if (err is CancellationException) throw err
        if (err is ApiHttpException && err.isUnauthorized) {
            handleUnauthorized401(host.id)
            throw err
        }
    }

    override suspend fun refreshInbox(host: HostProfile) {
        val resp = apiClient.listPendingInbox(host)
        val actionableOnly = resp.items.filter { it.state.isActionablePending }
        inboxDao.replacePendingForHost(host.id, actionableOnly.map { it.toEntity(host.id) })
        val botNamesById = botDao.listBotsForHost(host.id).associate { it.id to it.name }
        approvalNotifications.onPendingInboxSnapshot(
            hostProfileId = host.id,
            hostName = host.serverName,
            botNamesById = botNamesById,
            pendingItems = actionableOnly,
            alertsEnabled = backgroundApprovalAlerts.value,
        )
    }

    suspend fun refreshWorkItems(host: HostProfile) {
        val resp = apiClient.listWorkItems(host, limit = WORK_ITEMS_PAGE_SIZE)
        if (activeHost.value?.id == host.id) {
            _workItemsPagination.value = WorkItemPaginationCursor(
                hostProfileId = host.id,
                hasMore = resp.hasMore,
                nextCursor = resp.nextCursor,
            )
        }
        workItemDao.replaceWorkItemsForHost(host.id, resp.items.map { it.toEntity(host.id) })
    }

    private suspend fun persistGlobalCursor(hostProfileId: String, seq: Long) {
        syncCursorDao.upsertCursor(
            SyncCursorEntity(
                hostProfileId = hostProfileId,
                channel = "global",
                lastSeq = seq,
                updatedAtMs = System.currentTimeMillis(),
            ),
        )
    }

    companion object EntityMappers {
        /** Transient disconnects shorter than 3000ms never flash an offline banner. */
        const val OFFLINE_DEBOUNCE_MS = 3_000L

        /** Minimum interval between coalesced incremental `/v1/bootstrap` refreshes. */
        private const val BOOTSTRAP_COALESCE_MS = 1_500L

        /** Threshold beyond which a foreground or network recovery proactively rebuilds SSE. */
        private const val FOREGROUND_SSE_STALE_MS = 45_000L

        const val WORK_ITEMS_PAGE_SIZE = 50

        private val HH_MM_FORMATTER: DateTimeFormatter = DateTimeFormatter.ofPattern("HH:mm")

        /**
         * Aggregates real per-Bot `lastPreview`, `lastActivityAt`, and active-run `currentActivity`
         * from `GET /v1/sessions` records. Leaves Bots without sessions cleanly blank (never fabricates).
         */
        fun aggregateBotActivityFromSessions(
            sessions: List<SessionView>,
        ): Map<String, BotSessionActivitySummary> {
            if (sessions.isEmpty()) return emptyMap()
            return sessions
                .filter { it.botId.isNotBlank() }
                .groupBy { it.botId }
                .mapValues { (_, botSessions) ->
                    val sorted = botSessions.sortedByDescending { parseSessionTimestampOrMin(it.updatedAt) }
                    val latest = sorted.first()
                    val preview = sorted.firstNotNullOfOrNull { s ->
                        s.lastMessagePreview.trim().takeIf { it.isNotEmpty() }
                            ?: s.title.trim().takeIf { it.isNotEmpty() }
                    }.orEmpty()
                    val activeActivity = sorted.firstNotNullOfOrNull { s ->
                        s.activeRun
                            ?.takeIf { it.status.isActive }
                            ?.currentActivity
                            ?.trim()
                            ?.takeIf { it.isNotEmpty() }
                    }.orEmpty()
                    BotSessionActivitySummary(
                        lastPreview = preview,
                        lastActivityAt = latest.updatedAt.trim(),
                        currentActivity = activeActivity,
                    )
                }
        }

        private fun parseSessionTimestampOrMin(raw: String): Instant =
            runCatching { Instant.parse(raw.trim()) }.getOrNull()
                ?: runCatching { OffsetDateTime.parse(raw.trim()).toInstant() }.getOrNull()
                ?: Instant.EPOCH

        fun InboxItemView.toEntity(hostProfileId: String) = InboxItemEntity(
            hostProfileId = hostProfileId,
            id = id,
            kind = ElloJson.encodeToString(InboxKind.serializer(), kind).trim('"'),
            state = ElloJson.encodeToString(InboxState.serializer(), state).trim('"'),
            botId = botId,
            title = title,
            summary = summary,
            payloadJson = ElloJson.encodeToString(JsonObject.serializer(), payload),
            revision = revision,
            argsHash = argsHash,
            sessionId = sessionId,
            expiresAt = expiresAt,
            createdAt = createdAt,
        )

        fun WorkItemView.toEntity(hostProfileId: String) = WorkItemEntity(
            hostProfileId = hostProfileId,
            id = id,
            ownerBotId = ownerBotId,
            ownerBotName = ownerBotName.removePrefix("@"),
            originBotId = originBotId,
            originBotName = originBotName?.removePrefix("@"),
            title = title,
            description = description,
            status = ElloJson.encodeToString(WorkItemStatus.serializer(), status).trim('"'),
            priority = ElloJson.encodeToString(WorkItemPriority.serializer(), priority).trim('"'),
            doneMeans = doneMeans,
            waitingNote = waitingNote,
            waitingSince = waitingSince,
            pendingInboxCount = pendingInboxCount,
            sessionId = sessionId,
            sourceSessionId = source?.sessionId,
            sourceNodeId = source?.nodeId,
            sourceSeq = source?.seq,
            prNumber = githubPrSnapshot?.number?.takeIf { it > 0 },
            prState = githubPrSnapshot?.state,
            prCiStatus = githubPrSnapshot?.ciStatus,
            prUrl = githubPrSnapshot?.url,
            revision = revision,
            createdAt = createdAt,
            updatedAt = updatedAt,
        )
    }
}
