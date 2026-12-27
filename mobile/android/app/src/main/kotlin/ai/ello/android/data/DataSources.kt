package ai.ello.android.data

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
import ai.ello.android.core.model.ParsedPairingUri
import ai.ello.android.core.model.SessionDelegationView
import ai.ello.android.core.model.ThemeMode
import ai.ello.android.core.model.UsageReportResponse
import ai.ello.android.core.model.WorkItemArtifactView
import ai.ello.android.core.model.WorkItemAttachmentView
import ai.ello.android.core.model.WorkItemCommentView
import ai.ello.android.core.model.WorkItemDetailView
import ai.ello.android.core.model.WorkItemStatus
import ai.ello.android.core.network.PairingService
import dagger.Binds
import dagger.Module
import dagger.hilt.InstallIn
import dagger.hilt.components.SingletonComponent
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.StateFlow
import javax.inject.Inject
import javax.inject.Singleton

/** Explicit readiness state for paired hosts so Process Death never flashes Onboarding or wipes back stacks. */
sealed interface HostsLoadState {
    data object Loading : HostsLoadState
    data class Ready(val hosts: List<HostProfile>) : HostsLoadState
}

/** Authoritative cursor state for the initial unfiltered WorkItem list. */
data class WorkItemPaginationCursor(
    val hostProfileId: String = "",
    val hasMore: Boolean = false,
    val nextCursor: String? = null,
)

/** Page result returned by [WorkItemDataSource.fetchWorkItemsPage]. */
data class WorkItemPageResult(
    val items: List<WorkItemEntity>,
    val hasMore: Boolean,
    val nextCursor: String?,
)

/** Observable active-host state and sync triggers consumed by top-level and detail ViewModels. */
interface HostStateSource {
    val hostsLoadState: StateFlow<HostsLoadState>
    val hosts: StateFlow<List<HostProfile>>
    val activeHost: StateFlow<HostProfile?>
    val calmConnectionState: StateFlow<CalmConnectionState>
    val liveRunActivities: StateFlow<Map<String, GlobalRunActivityPayload>>
    val folders: Flow<List<BotFolderEntity>>
    val bots: Flow<List<BotEntity>>
    val pendingInbox: Flow<List<InboxItemEntity>>
    val pendingInboxCount: Flow<Int>
    val workItems: Flow<List<WorkItemEntity>>
    val workItemsPagination: StateFlow<WorkItemPaginationCursor>
    val pendingApprovalDeepLink: StateFlow<ApprovalDeepLink?>

    fun switchHost(hostProfileId: String)
    fun retrySync()
    fun refreshAll()
    suspend fun refreshInbox(host: HostProfile)
    suspend fun handleUnauthorized401(hostProfileId: String)
    fun consumeApprovalDeepLink(nonce: Long)
    fun onApprovalResolved(hostProfileId: String, inboxItemId: String)
}

/**
 * Host settings, dynamic 24h multi-engine usage, paired device revocation, and local preference
 * persistence contract consumed by `HostsSettingsViewModel`.
 */
interface HostSettingsSource {
    val hosts: StateFlow<List<HostProfile>>
    val activeHost: StateFlow<HostProfile?>
    val calmConnectionState: StateFlow<CalmConnectionState>
    val onlineNodes: StateFlow<List<HostInfo>>
    val pairedDevices: StateFlow<List<DeviceView>>
    val agyQuota: StateFlow<AgyQuotaSnapshotView?>
    val usageReport: StateFlow<UsageReportResponse?>
    val themeMode: StateFlow<ThemeMode>
    val backgroundApprovalAlerts: StateFlow<Boolean>

    fun switchHost(hostProfileId: String)
    fun setThemeMode(mode: ThemeMode)
    fun setBackgroundApprovalAlerts(enabled: Boolean)
    fun canPostApprovalNotifications(): Boolean
    fun refreshUsage()
    suspend fun revokeDevice(deviceId: String): Result<Unit>
    suspend fun revokeDeviceForHost(hostProfileId: String, deviceId: String): Result<Unit>
    fun removeHost(hostProfileId: String)
    suspend fun removeHostLocally(hostProfileId: String)
    fun retrySync()
}

/**
 * Offline QR pairing parser and Ed25519 challenge-response handshake contract consumed by
 * `QrScannerViewModel`.
 */
interface PairingDataSource {
    fun parseForConfirmation(rawUri: String): Result<ParsedPairingUri>
    suspend fun completePairing(parsedUri: ParsedPairingUri): Result<HostProfile>
}

@Singleton
class DefaultPairingDataSource @Inject constructor(
    private val pairingService: PairingService,
) : PairingDataSource {
    override fun parseForConfirmation(rawUri: String): Result<ParsedPairingUri> =
        pairingService.parseForConfirmation(rawUri)

    override suspend fun completePairing(parsedUri: ParsedPairingUri): Result<HostProfile> =
        pairingService.completePairing(parsedUri)
}

/** Session, delegation, record sync, message ingress, and live SSE streaming contract. */
interface ChatDataSource {
    suspend fun resolveOrCreateBotSession(host: HostProfile, botId: String): SessionEntity
    suspend fun refreshBotSessions(host: HostProfile, botId: String): List<SessionEntity>
    suspend fun createNewChatSession(
        host: HostProfile,
        botId: String,
        title: String = "",
    ): SessionEntity

    fun observeSessionsForBot(hostProfileId: String, botId: String): Flow<List<SessionEntity>>
    fun observeDelegations(hostProfileId: String, parentSessionId: String): Flow<List<SessionDelegationEntity>>
    suspend fun refreshDelegations(host: HostProfile, parentSessionId: String): List<SessionDelegationView>
    fun observeCachedRecords(hostProfileId: String, sessionId: String): Flow<List<SessionRecordEntity>>

    suspend fun syncRecords(
        host: HostProfile,
        sessionId: String,
        afterSeq: Long? = null,
        aroundSeq: Long? = null,
        limit: Int = 100,
    ): RecordSyncResult

    suspend fun sendMessage(
        host: HostProfile,
        sessionId: String,
        rawText: String,
        knownBotsByName: Map<String, String>,
        images: List<OutgoingChatImage> = emptyList(),
    )

    suspend fun stopGeneration(host: HostProfile, sessionId: String)
    fun streamSession(host: HostProfile, sessionId: String, lastEventId: Long): Flow<SessionStreamUpdate>
}

/** Mobile Deck skip queue, in-chat approval defer, single-card refresh, and idempotent resolution contract. */
interface InboxActionSource {
    val skippedToTailIds: StateFlow<List<String>>
    val deferredChatCardIds: StateFlow<Set<String>>
    val needsRefreshCardIds: StateFlow<Set<String>>

    fun skipCardToTail(itemId: String)
    fun applyDeckQueueOrdering(items: List<InboxItemView>): List<InboxItemView>
    fun deferChatApproval(itemId: String)
    fun reopenDeferredChatApproval(itemId: String)
    suspend fun refreshSingleItem(host: HostProfile, itemId: String): Result<InboxItemView?>
    suspend fun resolve(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String? = null,
    ): InboxActionResult
}

/** Flat WorkItem detail, pagination, shared artifact text/binary loading, and comment submission contract. */
interface WorkItemDataSource {
    fun observeWorkItems(hostProfileId: String): Flow<List<WorkItemEntity>>
    fun observeArtifacts(hostProfileId: String, itemId: String): Flow<List<WorkItemArtifactEntity>>
    suspend fun fetchWorkItemsPage(
        host: HostProfile,
        status: WorkItemStatus? = null,
        ownerBotId: String? = null,
        query: String? = null,
        cursor: String? = null,
        limit: Int = 50,
    ): Result<WorkItemPageResult>

    suspend fun loadWorkItemDetail(host: HostProfile, itemId: String): Result<WorkItemDetailView>
    suspend fun readArtifactText(host: HostProfile, itemId: String, relPath: String): Result<String>
    suspend fun addComment(
        host: HostProfile,
        itemId: String,
        body: String,
        plain: Boolean = false,
        attachments: List<String>? = null,
    ): Result<WorkItemCommentView>

    suspend fun uploadAttachment(
        host: HostProfile,
        itemId: String,
        filename: String,
        contentType: String,
        rawBytes: ByteArray,
    ): Result<WorkItemAttachmentView>

    suspend fun downloadAttachmentBytes(
        host: HostProfile,
        itemId: String,
        filename: String,
    ): Result<ByteArray>

    suspend fun downloadArtifactBytes(
        host: HostProfile,
        itemId: String,
        artifact: WorkItemArtifactView,
    ): Result<ByteArray>
}

@Module
@InstallIn(SingletonComponent::class)
abstract class DataSourceModule {
    @Binds
    abstract fun bindHostStateSource(impl: ActiveHostCoordinator): HostStateSource

    @Binds
    abstract fun bindHostSettingsSource(impl: ActiveHostCoordinator): HostSettingsSource

    @Binds
    abstract fun bindForegroundObserver(impl: AppForegroundMonitor): ForegroundObserver

    @Binds
    abstract fun bindApprovalNotifier(impl: AndroidApprovalNotifier): ApprovalNotifier

    @Binds
    abstract fun bindPairingDataSource(impl: DefaultPairingDataSource): PairingDataSource

    @Binds
    abstract fun bindChatDataSource(impl: ChatRepository): ChatDataSource

    @Binds
    abstract fun bindInboxRemoteClient(impl: DefaultInboxRemoteClient): InboxRemoteClient

    @Binds
    abstract fun bindInboxActionSource(impl: InboxRepository): InboxActionSource

    @Binds
    abstract fun bindWorkItemDataSource(impl: WorkItemRepository): WorkItemDataSource
}
