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
import kotlin.coroutines.coroutineContext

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

    /** Internal signal used to immediately cancel an active Global SSE collect on `resync_required`. */
    private class ResyncRequiredSignal : Exception("Global SSE requested immediate resync")

    init {
        hostStore.setReplacedHostCleanupHook { replacedIds ->
            for (oldHostProfileId in replacedIds) {
                cacheCleaner.clearHost(oldHostProfileId)
            }
        }
        apiClient.setUnauthorizedListener { hostProfileId ->
            handleUnauthorized401(hostProfileId)
        }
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
                stateMachine.resetCursor(bootstrap.latestChangeSeq)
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
                            if (frame.type == "resync_required") {
                                shouldResync = true
                                // Backend keeps Global SSE open after resync_required; immediately
                                // abort collect so EventSource closes and resync runs right away.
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
            } catch (e: ElloHttpException) {
                if (e.isUnauthorized) {
                    handleUnauthorized401(host.id)
                    return
                }
                closedStatusCode = e.statusCode
            }

            if (shouldResync) {
                val shouldContinue = performResyncFallback(host, stateMachine)
                if (!shouldContinue) return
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
        val refreshResult = runCatching {
            when (entity) {
                "inbox" -> refreshInbox(host)
                "bot", "bot_folder", "session", "run" -> {
                    val snap = apiClient.bootstrap(host)
                    persistBootstrap(host.id, snap)
                }
                "work_item" -> refreshWorkItems(host)
                "host_bridge", "device" -> refreshAuxiliaryLists(host)
            }
        }
        val err = refreshResult.exceptionOrNull()
        if (err is CancellationException) throw err
        if (err is ElloHttpException && err.isUnauthorized) throw err
    }

    /**
     * Executes `/v1/events/changes` -> `/v1/bootstrap` fallback recovery after `resync_required`.
     *
     * @return `false` if recovery encountered HTTP 401 and halted the sync loop, `true` otherwise.
     */
    private suspend fun performResyncFallback(
        host: HostProfile,
        stateMachine: SyncRecoveryStateMachine,
    ): Boolean {
        suspend fun runFullBootstrap(): Boolean {
            val result = runCatching {
                val snap = apiClient.bootstrap(host)
                persistBootstrap(host.id, snap)
                // Authoritative reset allows downward cursor rewind (e.g. 50 -> 5) after brain DB reset.
                stateMachine.resetCursor(snap.latestChangeSeq)
                persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                refreshAuxiliaryLists(host)
            }
            val err = result.exceptionOrNull()
            if (err is CancellationException) throw err
            if (err is ElloHttpException && err.isUnauthorized) {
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
                if (err is ElloHttpException && err.isUnauthorized) {
                    handleUnauthorized401(host.id)
                    return false
                }
                val changes = changesResult.getOrNull()
                if (changes == null || stateMachine.onChangesFallbackResponse(changes) == SyncRecoveryAction.FallbackBootstrap) {
                    runFullBootstrap()
                } else {
                    persistGlobalCursor(host.id, stateMachine.lastEventSeq)
                    val auxResult = runCatching {
                        if (changes.items.any { it.entity in setOf("bot", "bot_folder", "session", "run") }) {
                            val snap = apiClient.bootstrap(host)
                            persistBootstrap(host.id, snap)
                        }
                        refreshAuxiliaryLists(host)
                    }
                    val auxErr = auxResult.exceptionOrNull()
                    if (auxErr is CancellationException) throw auxErr
                    if (auxErr is ElloHttpException && auxErr.isUnauthorized) {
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
     * Handles HTTP 401 from ANY channel (Global SSE, Session SSE, Inbox resolve, Chat REST):
     * clears ONLY [hostProfileId]'s credentials, transitions to [SyncConnectionState.Unauthorized401],
     * and cancels the active Global SSE sync job immediately when [hostProfileId] is active.
     */
    suspend fun handleUnauthorized401(hostProfileId: String) {
        hostStore.clearCredentialsForHost(hostProfileId)
        if (activeHost.value?.id == hostProfileId) {
            _connectionState.value = SyncConnectionState.Unauthorized401(hostProfileId)
            val syncJob = activeSyncJob
            val currentJob = coroutineContext[Job]
            if (syncJob != null && syncJob !== currentJob) {
                syncJob.cancel()
            }
        }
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
        runAuxiliaryCall(host) {
            val hosts = apiClient.listHosts(host).items
            if (activeHost.value?.id == host.id) _onlineNodes.value = hosts
        }
        runAuxiliaryCall(host) {
            val devices = apiClient.listDevices(host).items
            if (activeHost.value?.id == host.id) _pairedDevices.value = devices
        }
        runAuxiliaryCall(host) {
            val quota = apiClient.getAgyQuota(host)
            if (activeHost.value?.id == host.id) _agyQuota.value = quota
        }
    }

    private suspend fun runAuxiliaryCall(host: HostProfile, block: suspend () -> Unit) {
        val result = runCatching { block() }
        val err = result.exceptionOrNull()
        if (err is CancellationException) throw err
        if (err is ElloHttpException && err.isUnauthorized) {
            handleUnauthorized401(host.id)
            throw err
        }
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
