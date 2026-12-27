package ai.ello.android.data

import ai.ello.android.core.database.BotEntity
import ai.ello.android.core.database.BotFolderEntity
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.database.SessionDelegationEntity
import ai.ello.android.core.database.SessionEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.database.WorkItemArtifactEntity
import ai.ello.android.core.database.WorkItemEntity
import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.SessionDelegationView
import ai.ello.android.core.model.WorkItemAttachmentView
import ai.ello.android.core.model.WorkItemCommentView
import ai.ello.android.core.model.WorkItemDetailView
import dagger.Binds
import dagger.Module
import dagger.hilt.InstallIn
import dagger.hilt.components.SingletonComponent
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.StateFlow

/** Observable active-host state and sync triggers consumed by top-level and detail ViewModels. */
interface HostStateSource {
    val hosts: StateFlow<List<HostProfile>>
    val activeHost: StateFlow<HostProfile?>
    val calmConnectionState: StateFlow<CalmConnectionState>
    val liveRunActivities: StateFlow<Map<String, GlobalRunActivityPayload>>
    val folders: Flow<List<BotFolderEntity>>
    val bots: Flow<List<BotEntity>>
    val pendingInbox: Flow<List<InboxItemEntity>>
    val pendingInboxCount: Flow<Int>
    val workItems: Flow<List<WorkItemEntity>>

    fun switchHost(hostProfileId: String)
    fun retrySync()
    fun refreshAll()
    suspend fun refreshInbox(host: HostProfile)
    suspend fun handleUnauthorized401(hostProfileId: String)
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

/** In-chat approval defer, single-card refresh, and idempotent resolution contract. */
interface InboxActionSource {
    val deferredChatCardIds: StateFlow<Set<String>>
    val needsRefreshCardIds: StateFlow<Set<String>>

    fun deferChatApproval(itemId: String)
    fun reopenDeferredChatApproval(itemId: String)
    suspend fun refreshSingleItem(host: HostProfile, itemId: String): Result<InboxItemView?>
    suspend fun resolve(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
    ): InboxActionResult
}

/** Flat WorkItem detail, shared artifact text/binary loading, and comment submission contract. */
interface WorkItemDataSource {
    fun observeWorkItems(hostProfileId: String): Flow<List<WorkItemEntity>>
    fun observeArtifacts(hostProfileId: String, itemId: String): Flow<List<WorkItemArtifactEntity>>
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
}

@Module
@InstallIn(SingletonComponent::class)
abstract class DataSourceModule {
    @Binds
    abstract fun bindHostStateSource(impl: ActiveHostCoordinator): HostStateSource

    @Binds
    abstract fun bindChatDataSource(impl: ChatRepository): ChatDataSource

    @Binds
    abstract fun bindInboxActionSource(impl: InboxRepository): InboxActionSource

    @Binds
    abstract fun bindWorkItemDataSource(impl: WorkItemRepository): WorkItemDataSource
}
