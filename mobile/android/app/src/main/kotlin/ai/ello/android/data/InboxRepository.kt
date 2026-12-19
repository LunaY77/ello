package ai.ello.android.data

import ai.ello.android.core.database.InboxDao
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.network.ElloApiClient
import ai.ello.android.core.network.ElloHttpException
import java.util.UUID
import javax.inject.Inject
import javax.inject.Singleton

/** Result of resolving a pending Inbox card from the Android companion app. */
sealed class InboxActionResult {
    data object Resolved : InboxActionResult()
    data object ConflictAlreadyHandled : InboxActionResult()
    data object Unauthorized : InboxActionResult()
    data class Failed(val message: String) : InboxActionResult()
}

/**
 * Resolves Inbox approvals with `Idempotency-Key` and optimistic lock fields
 * (`expected_revision`, `expected_args_hash`), gracefully surfacing HTTP 409 conflicts
 * and propagating HTTP 401 revocation to [ActiveHostCoordinator].
 */
@Singleton
class InboxRepository @Inject constructor(
    private val apiClient: ElloApiClient,
    private val inboxDao: InboxDao,
    private val hostCoordinator: ActiveHostCoordinator,
) {
    suspend fun resolve(
        host: HostProfile,
        itemId: String,
        request: InboxResolveRequest,
    ): InboxActionResult {
        return try {
            apiClient.resolveInbox(
                host = host,
                itemId = itemId,
                request = request,
                idempotencyKey = UUID.randomUUID().toString(),
            )
            inboxDao.deleteItem(host.id, itemId)
            InboxActionResult.Resolved
        } catch (e: ElloHttpException) {
            when {
                e.isUnauthorized -> {
                    hostCoordinator.handleUnauthorized401(host.id)
                    InboxActionResult.Unauthorized
                }
                e.isConflict -> {
                    // Already handled on desktop or another device: remove stale card smoothly.
                    inboxDao.deleteItem(host.id, itemId)
                    InboxActionResult.ConflictAlreadyHandled
                }
                else -> InboxActionResult.Failed("处理失败 (${e.statusCode})")
            }
        } catch (e: Exception) {
            InboxActionResult.Failed(e.message ?: "网络请求失败")
        }
    }
}
