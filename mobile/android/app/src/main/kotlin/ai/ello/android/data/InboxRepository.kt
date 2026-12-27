package ai.ello.android.data

import ai.ello.android.core.database.InboxDao
import ai.ello.android.core.model.ClassifiedApiError
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxResolveResponse
import ai.ello.android.core.network.ApiHttpException
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.data.ActiveHostCoordinator.EntityMappers.toEntity
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Exact state-machine outcome of resolving a pending Inbox card across all 9 [ai.ello.android.core.model.InboxKind]s.
 */
sealed class InboxActionResult {
    /** Committed cleanly on `ello-server`. */
    data class Resolved(val response: InboxResolveResponse) : InboxActionResult()

    /**
     * HTTP `409 collab.already_resolved`: another surface already resolved or cancelled this card.
     * Local pending cache entry has been removed; UI should fold into a quiet `✓` receipt and advance.
     */
    data object AlreadyResolvedElsewhere : InboxActionResult()

    /**
     * HTTP `409 common.revision_conflict` / `expected_args_hash_mismatch`: proposal parameters or
     * base file changed concurrently.
     *
     * Invariant: card is NEVER deleted while still pending; [refreshedItem] contains the latest
     * server snapshot so the user reviews the updated proposal/Diff before confirming again.
     */
    data class ParameterChangedNeedsRefresh(
        val refreshedItem: InboxItemView?,
        val userMessage: String,
    ) : InboxActionResult()

    /** HTTP `409 common.idempotency_conflict`: caller should regenerate idempotency key and retry while preserving drafts. */
    data class IdempotencyConflictRetryable(
        val userMessage: String = "请求校验冲突，请重新确认提交",
    ) : InboxActionResult()

    /** HTTP `401`: active host credentials revoked; single-host isolation modal triggered. */
    data object Unauthorized : InboxActionResult()

    /** Retryable or validation failure with clean human-readable copy (zero raw error codes). */
    data class Failed(
        val message: String,
        val retryAfterSeconds: Int? = null,
    ) : InboxActionResult()
}

/** Narrow network boundary for Inbox fetch/resolve calls so `InboxRepository` is directly unit-testable. */
interface InboxRemoteClient {
    suspend fun getInboxItem(host: HostProfile, itemId: String): InboxItemView
    suspend fun resolveInbox(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String,
    ): InboxResolveResponse
}

@Singleton
class DefaultInboxRemoteClient @Inject constructor(
    private val apiClient: ElloApiClient,
) : InboxRemoteClient {
    override suspend fun getInboxItem(host: HostProfile, itemId: String): InboxItemView =
        apiClient.getInboxItem(host, itemId)

    override suspend fun resolveInbox(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String,
    ): InboxResolveResponse = apiClient.resolveInbox(
        host = host,
        itemId = itemId,
        request = request,
        idempotencyKey = idempotencyKey,
    )
}

/**
 * Resolves all 9 Inbox approval kinds with `Idempotency-Key` and optimistic CAS guards
 * (`expected_revision`, `expected_args_hash`), executing RFC 9457 three-way `409` routing
 * and managing Mobile Deck skip-to-tail / in-chat defer queues.
 */
@Singleton
class InboxRepository @Inject constructor(
    private val remoteClient: InboxRemoteClient,
    private val inboxDao: InboxDao,
    private val hostState: HostStateSource,
) : InboxActionSource {
    /** Per-host ordered list of skipped card IDs moved to the tail of the Mobile Deck. */
    private val _skippedToTailIds = MutableStateFlow<List<String>>(emptyList())
    override val skippedToTailIds: StateFlow<List<String>> = _skippedToTailIds.asStateFlow()

    /** Card IDs folded via `稍后` inside `ChatSessionScreen` while preserving unsent drafts. */
    private val _deferredChatCardIds = MutableStateFlow<Set<String>>(emptySet())
    override val deferredChatCardIds: StateFlow<Set<String>> = _deferredChatCardIds.asStateFlow()

    /** Card IDs currently flagged as `needsRefresh = true` after a `409` parameter change. */
    private val _needsRefreshCardIds = MutableStateFlow<Set<String>>(emptySet())
    override val needsRefreshCardIds: StateFlow<Set<String>> = _needsRefreshCardIds.asStateFlow()

    /** Moves [itemId] to the tail of the Mobile Deck queue (`跳过`). */
    override fun skipCardToTail(itemId: String) {
        _skippedToTailIds.update { current ->
            (current - itemId) + itemId
        }
    }

    /** Collapses [itemId] in the chat stream (`稍后`) so the floating pill composer reappears. */
    override fun deferChatApproval(itemId: String) {
        _deferredChatCardIds.update { it + itemId }
    }

    /** Re-expands a previously folded chat approval card (`● 需要你`). */
    override fun reopenDeferredChatApproval(itemId: String) {
        _deferredChatCardIds.update { it - itemId }
    }

    fun clearNeedsRefreshFlag(itemId: String) {
        _needsRefreshCardIds.update { it - itemId }
    }

    /** Orders [items] placing any user-skipped cards at the tail in skip order. */
    override fun applyDeckQueueOrdering(items: List<InboxItemView>): List<InboxItemView> {
        val tailOrder = _skippedToTailIds.value
        if (tailOrder.isEmpty()) return items
        val tailIndex = tailOrder.withIndex().associate { it.value to it.index }
        val unskipped = items.filterNot { tailIndex.containsKey(it.id) }
        val skipped = items.filter { tailIndex.containsKey(it.id) }
            .sortedBy { tailIndex[it.id] ?: Int.MAX_VALUE }
        return unskipped + skipped
    }

    /** Explicitly refreshes a single Inbox card from `GET /v1/inbox/{id}` after a `409` parameter change. */
    override suspend fun refreshSingleItem(
        host: HostProfile,
        itemId: String,
    ): Result<InboxItemView?> = runCatching {
        val latest = remoteClient.getInboxItem(host, itemId)
        if (latest.state.isActionablePending) {
            inboxDao.upsertItems(listOf(latest.toEntity(host.id)))
            _needsRefreshCardIds.update { it - itemId }
            latest
        } else {
            inboxDao.deleteItem(host.id, itemId)
            _needsRefreshCardIds.update { it - itemId }
            hostState.onApprovalResolved(host.id, itemId)
            null
        }
    }.onFailure { err ->
        if (err is CancellationException) throw err
        if (err is ApiHttpException && err.isUnauthorized) {
            hostState.handleUnauthorized401(host.id)
        }
    }

    override suspend fun resolve(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String?,
    ): InboxActionResult {
        return executeResolve(
            host = host,
            itemId = itemId,
            request = request,
            idempotencyKey = idempotencyKey?.takeIf { it.isNotBlank() } ?: UUID.randomUUID().toString(),
            allowIdempotencyRetry = true,
        )
    }

    private suspend fun executeResolve(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
        idempotencyKey: String,
        allowIdempotencyRetry: Boolean,
    ): InboxActionResult {
        return try {
            val response = remoteClient.resolveInbox(
                host = host,
                itemId = itemId,
                request = request,
                idempotencyKey = idempotencyKey,
            )
            inboxDao.deleteItem(host.id, itemId)
            _skippedToTailIds.update { it - itemId }
            _deferredChatCardIds.update { it - itemId }
            _needsRefreshCardIds.update { it - itemId }
            hostState.onApprovalResolved(host.id, itemId)
            InboxActionResult.Resolved(response)
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiHttpException) {
            when (val classified = e.classified) {
                is ClassifiedApiError.UnauthorizedHostRevoked -> {
                    hostState.handleUnauthorized401(host.id)
                    InboxActionResult.Unauthorized
                }

                is ClassifiedApiError.InboxAlreadyResolved -> {
                    inboxDao.deleteItem(host.id, itemId)
                    _skippedToTailIds.update { it - itemId }
                    _deferredChatCardIds.update { it - itemId }
                    _needsRefreshCardIds.update { it - itemId }
                    hostState.onApprovalResolved(host.id, itemId)
                    InboxActionResult.AlreadyResolvedElsewhere
                }

                is ClassifiedApiError.IdempotencyConflict -> {
                    if (allowIdempotencyRetry) {
                        executeResolve(
                            host = host,
                            itemId = itemId,
                            request = request,
                            idempotencyKey = UUID.randomUUID().toString(),
                            allowIdempotencyRetry = false,
                        )
                    } else {
                        InboxActionResult.IdempotencyConflictRetryable(classified.userMessage)
                    }
                }

                is ClassifiedApiError.InboxParameterChanged -> {
                    // Never delete OR prematurely overwrite Room before the user explicitly taps
                    // "刷新最新内容" — keep the previous card locked in place with needsRefresh = true.
                    _needsRefreshCardIds.update { it + itemId }
                    InboxActionResult.ParameterChangedNeedsRefresh(
                        refreshedItem = null,
                        userMessage = classified.userMessage,
                    )
                }

                is ClassifiedApiError.RetryableTransient -> InboxActionResult.Failed(
                    message = classified.userMessage,
                    retryAfterSeconds = classified.retryAfterSeconds,
                )

                else -> InboxActionResult.Failed(message = classified.userMessage)
            }
        } catch (_: Exception) {
            InboxActionResult.Failed("网络连接异常，请稍后重试")
        }
    }
}
