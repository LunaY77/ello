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
import ai.ello.android.core.model.AgyQuotaSnapshot
import ai.ello.android.core.model.BootstrapResponse
import ai.ello.android.core.model.DesktopHostInfo
import ai.ello.android.core.model.DeviceView
import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.GlobalDeltaEvent
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.StreamChannel
import ai.ello.android.core.model.SyncConnectionState
import ai.ello.android.core.model.SyncRecoveryAction
import ai.ello.android.core.model.SyncRecoveryStateMachine
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.WorkItemView
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.core.network.ElloHttpException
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
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Coordinates the active Ello host scope (`ActiveHostScope`), multi-host switching,
 * Room cache persistence, and Global SSE (`/v1/events/stream`) incremental sync.
 *
 * Switching hosts immediately cancels the previous host's SSE job and switches all
 * Room queries to the new `host_profile_id` partition for zero cross-host data leakage.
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
) {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private var activeSyncJob: Job? = null

    val hosts: StateFlow<List<HostProfile>> = hostStore.hostProfiles.stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = emptyList(),
    )

    val activeHost: StateFlow<HostProfile?> = combine(
        hostStore.hostProfiles,
        hostStore.activeHostId,
    ) { profiles, activeId ->
        profiles.firstOrNull { it.id == activeId } ?: profiles.firstOrNull()
    }.distinctUntilChanged().stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = null,
    )

    val themeMode: StateFlow<ThemeMode> = hostStore.themeMode.stateIn(
        scope = scope,
        started = SharingStarted.Eagerly,
        initialValue = ThemeMode.SYSTEM,
    )

    val keystoreResetNotice: StateFlow<Boolean> = hostStore.keystoreResetNotice

    private val _connectionState = MutableStateFlow<SyncConnectionState>(SyncConnectionState.Idle)
    val connectionState: StateFlow<SyncConnectionState> = _connectionState.asStateFlow()

    private val _onlineNodes = MutableStateFlow<List<DesktopHostInfo>>(emptyList())
    val onlineNodes: StateFlow<List<DesktopHostInfo>> = _onlineNodes.asStateFlow()

    private val _pairedDevices = MutableStateFlow<List<DeviceView>>(emptyList())
    val pairedDevices: StateFlow<List<DeviceView>> = _pairedDevices.asStateFlow()

    private val _agyQuota = MutableStateFlow<AgyQuotaSnapshot?>(null)
    val agyQuota: StateFlow<AgyQuotaSnapshot?> = _agyQuota.asStateFlow()

    val folders: Flow<List<BotFolderEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else botDao.observeFolders(host.id)
    }

    val bots: Flow<List<BotEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else botDao.observeBots(host.id)
    }

    val pendingInbox: Flow<List<InboxItemEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else inboxDao.observePending(host.id)
    }

    val pendingInboxCount: Flow<Int> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(0) else inboxDao.observePendingCount(host.id)
    }

    val workItems: Flow<List<WorkItemEntity>> = activeHost.flatMapLatest { host ->
        if (host == null) flowOf(emptyList()) else workItemDao.observeWorkItems(host.id)
    }

    init {
        scope.launch {
            activeHost.collect { host ->
                restartHostScope(host)
            }
        }
    }

    fun dismissKeystoreResetNotice() = hostStore.dismissKeystoreResetNotice()

    fun setThemeMode(mode: ThemeMode) {
        scope.launch { hostStore.setThemeMode(mode) }
    }

    fun switchHost(hostProfileId: String) {
        scope.launch {
            hostStore.setActiveHost(hostProfileId)
        }
    }

    fun retrySync() {
        val current = activeHost.value ?: return
        restartHostScope(current)
    }

    fun refreshAll() {
        val current = activeHost.value ?: return
        scope.launch {
            runCatching {
                val snap = apiClient.bootstrap(current)
                persistBootstrap(current.id, snap)
                refreshAuxiliaryLists(current)
            }.onFailure { err ->
                if (err is ElloHttpException && err.isUnauthorized) {
                    handleUnauthorized401(current.id)
                }
            }
        }
    }

    suspend fun revokeDevice(deviceId: String): Result<Unit> {
        val current = activeHost.value ?: return Result.failure(IllegalStateException("No active host"))
        return runCatching {
            apiClient.revokeDevice(current, deviceId)
            _pairedDevices.value = apiClient.listDevices(current).items
        }.onFailure { err ->
            if (err is ElloHttpException && err.isUnauthorized) {
                handleUnauthorized401(current.id)
            }
        }
    }

    fun removeHost(hostProfileId: String) {
        scope.launch {
            cacheCleaner.clearHost(hostProfileId)
            hostStore.removeHost(hostProfileId)
        }
    }

    private fun restartHostScope(host: HostProfile?) {
        activeSyncJob?.cancel()
        _onlineNodes.value = emptyList()
        _pairedDevices.value = emptyList()
        _agyQuota.value = null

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

        while (true) {
            _connectionState.value = if (stateMachine.reconnectAttempt == 0) {
                SyncConnectionState.Connecting
            } else {
                SyncConnectionState.OfflineReconnecting(stateMachine.reconnectAttempt)
            }

            // 1) Initial bootstrap & auxiliary lists
            val bootstrapResult = runCatching {
                val bootstrap = apiClient.bootstrap(host)
                persistBootstrap(host.id, bootstrap)
                stateMachine.seedCursor(bootstrap.latestChangeSeq)
                persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                refreshAuxiliaryLists(host)
            }
            if (bootstrapResult.isFailure) {
                val err = bootstrapResult.exceptionOrNull()
                if (err is CancellationException) throw err
                val statusCode = (err as? ElloHttpException)?.statusCode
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

            // 2) Exchange short-lived 30s stream-ticket & connect Global SSE
            val ticketResult = runCatching {
                apiClient.issueStreamTicket(host, StreamChannel.EVENTS)
            }
            if (ticketResult.isFailure) {
                val err = ticketResult.exceptionOrNull()
                if (err is CancellationException) throw err
                val statusCode = (err as? ElloHttpException)?.statusCode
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
                        if (frame.type == "resync_required") {
                            shouldResync = true
                        } else {
                            handleGlobalSseEvent(host, frame, stateMachine)
                        }
                    }
                    is SseStreamMessage.Closed -> {
                        closedStatusCode = frame.httpStatusCode
                    }
                }
            }

            if (shouldResync) {
                performResyncFallback(host, stateMachine)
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
        val parsedId = frame.id?.toLongOrNull()
        val delta = runCatching {
            ElloJson.decodeFromString(GlobalDeltaEvent.serializer(), frame.data)
        }.getOrNull()

        val seq = delta?.seq ?: parsedId
        if (seq != null && seq > 0L) {
            stateMachine.onEventReceived(seq)
            persistGlobalCursor(host.id, stateMachine.lastEventSeq)
        }

        val entity = delta?.entity ?: return
        when (entity) {
            "inbox" -> runCatching { refreshInbox(host) }
            "bot", "bot_folder", "session", "run" -> runCatching {
                val snap = apiClient.bootstrap(host)
                persistBootstrap(host.id, snap)
            }
            "work_item" -> runCatching { refreshWorkItems(host) }
            "host_bridge", "device" -> runCatching { refreshAuxiliaryLists(host) }
        }
    }

    private suspend fun performResyncFallback(
        host: HostProfile,
        stateMachine: SyncRecoveryStateMachine,
    ) {
        when (val action = stateMachine.onResyncRequired()) {
            is SyncRecoveryAction.FallbackChanges -> {
                val changes = runCatching { apiClient.getChanges(host, action.afterSeq) }.getOrNull()
                if (changes == null || stateMachine.onChangesFallbackResponse(changes) == SyncRecoveryAction.FallbackBootstrap) {
                    runCatching {
                        val snap = apiClient.bootstrap(host)
                        persistBootstrap(host.id, snap)
                        stateMachine.seedCursor(snap.latestChangeSeq)
                        persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                    }
                } else {
                    persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                    runCatching { refreshAuxiliaryLists(host) }
                }
            }
            SyncRecoveryAction.FallbackBootstrap -> {
                runCatching {
                    val snap = apiClient.bootstrap(host)
                    persistBootstrap(host.id, snap)
                    stateMachine.seedCursor(snap.latestChangeSeq)
                    persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                }
            }
            else -> Unit
        }
    }

    private suspend fun handleUnauthorized401(hostProfileId: String) {
        hostStore.clearCredentialsForHost(hostProfileId)
        _connectionState.value = SyncConnectionState.Unauthorized401(hostProfileId)
    }

    private suspend fun persistBootstrap(hostProfileId: String, snap: BootstrapResponse) {
        botDao.clearFoldersForHost(hostProfileId)
        botDao.upsertFolders(
            snap.botFolders.map { folder ->
                BotFolderEntity(
                    hostProfileId = hostProfileId,
                    id = folder.id,
                    name = folder.name,
                    position = folder.position,
                    revision = folder.revision,
                    updatedAt = folder.updatedAt,
                )
            },
        )
        botDao.clearBotsForHost(hostProfileId)
        botDao.upsertBots(
            snap.bots.map { bot ->
                BotEntity(
                    hostProfileId = hostProfileId,
                    id = bot.id,
                    name = bot.name,
                    role = bot.role,
                    icon = bot.icon,
                    color = bot.color,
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
                    revision = bot.revision,
                )
            },
        )
    }

    private suspend fun refreshAuxiliaryLists(host: HostProfile) {
        refreshInbox(host)
        refreshWorkItems(host)
        runCatching { _onlineNodes.value = apiClient.listHosts(host).items }
        runCatching { _pairedDevices.value = apiClient.listDevices(host).items }
        runCatching { _agyQuota.value = apiClient.getAgyQuota(host) }
    }

    private suspend fun refreshInbox(host: HostProfile) {
        val resp = apiClient.listPendingInbox(host)
        inboxDao.clearPendingForHost(host.id)
        inboxDao.upsertItems(resp.items.map { it.toEntity(host.id) })
    }

    private suspend fun refreshWorkItems(host: HostProfile) {
        val resp = apiClient.listWorkItems(host)
        workItemDao.clearWorkItemsForHost(host.id)
        workItemDao.upsertWorkItems(resp.items.map { it.toEntity(host.id) })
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

    private fun InboxItemView.toEntity(hostProfileId: String) = InboxItemEntity(
        hostProfileId = hostProfileId,
        id = id,
        kind = ElloJson.encodeToString(ai.ello.android.core.model.InboxKind.serializer(), kind).trim('"'),
        state = ElloJson.encodeToString(ai.ello.android.core.model.InboxState.serializer(), state).trim('"'),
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

    private fun WorkItemView.toEntity(hostProfileId: String) = WorkItemEntity(
        hostProfileId = hostProfileId,
        id = id,
        depth = depth,
        parentItemId = parentItemId,
        ownerBotId = ownerBotId,
        ownerBotName = ownerBotName,
        title = title,
        status = ElloJson.encodeToString(ai.ello.android.core.model.WorkItemStatus.serializer(), status).trim('"'),
        priority = ElloJson.encodeToString(ai.ello.android.core.model.WorkItemPriority.serializer(), priority).trim('"'),
        doneMeans = doneMeans,
        waitingNote = waitingNote,
        pendingInboxCount = pendingInboxCount,
        prNumber = githubPrSnapshot?.number,
        prCiStatus = githubPrSnapshot?.ciStatus,
        revision = revision,
        updatedAt = updatedAt,
    )
}
