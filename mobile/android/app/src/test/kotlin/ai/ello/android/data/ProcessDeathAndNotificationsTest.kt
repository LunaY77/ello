package ai.ello.android.data

import ai.ello.android.core.database.InboxDao
import ai.ello.android.core.database.InboxItemEntity
import ai.ello.android.core.model.ActiveRunSummary
import ai.ello.android.core.model.ClassifiedApiError
import ai.ello.android.core.model.HostProfile
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxResolveResponse
import ai.ello.android.core.model.InboxState
import ai.ello.android.core.model.RunStatus
import ai.ello.android.core.model.SessionKind
import ai.ello.android.core.model.SessionView
import ai.ello.android.core.network.ApiHttpException
import ai.ello.android.navigation.RootNavigationDecision
import ai.ello.android.navigation.Routes
import ai.ello.android.navigation.resolveRootNavigationDecision
import ai.ello.android.testing.FakeApprovalNotifier
import ai.ello.android.testing.FakeHostStateSource
import ai.ello.android.testing.sampleHostProfile
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Regression tests for:
 * - Process Death root navigation guard (`HostsLoadState.Loading` never wipes back stack or flashes Onboarding);
 * - `ApprovalNotificationCoordinator` cold-start baseline, deduplication, auto-cancel, and token redaction;
 * - `InboxRepository` HTTP `409 InboxParameterChanged` non-overwrite timing before explicit refresh;
 * - `ActiveHostCoordinator.aggregateBotActivityFromSessions` real Bot activity derivation.
 */
class ProcessDeathAndNotificationsTest {

    @Test
    fun rootNavigationGuardNeverWipesBackStackWhileLoadingOrWhenHostsExist() {
        val host = sampleHostProfile()

        // 1) Loading state holds splash regardless of restored Process Death route
        assertEquals(
            RootNavigationDecision.HOLD_SPLASH,
            resolveRootNavigationDecision(HostsLoadState.Loading, "chat/bot_1/dev"),
        )
        assertEquals(
            RootNavigationDecision.HOLD_SPLASH,
            resolveRootNavigationDecision(HostsLoadState.Loading, Routes.NOW),
        )

        // 2) Ready with non-empty hosts keeps restored deep destination intact
        assertEquals(
            RootNavigationDecision.STAY,
            resolveRootNavigationDecision(HostsLoadState.Ready(listOf(host)), "chat/bot_1/dev"),
        )
        assertEquals(
            RootNavigationDecision.STAY,
            resolveRootNavigationDecision(HostsLoadState.Ready(listOf(host)), "task/item_1?siblings=item_1"),
        )
        assertEquals(
            RootNavigationDecision.STAY,
            resolveRootNavigationDecision(HostsLoadState.Ready(listOf(host)), Routes.DECK),
        )

        // 3) Ready with non-empty hosts while on Onboarding transitions cleanly to Now
        assertEquals(
            RootNavigationDecision.NAVIGATE_TO_NOW,
            resolveRootNavigationDecision(HostsLoadState.Ready(listOf(host)), Routes.ONBOARDING),
        )

        // 4) Ready with empty hosts transitions to Onboarding (except when already on Onboarding/Scanner)
        assertEquals(
            RootNavigationDecision.NAVIGATE_TO_ONBOARDING,
            resolveRootNavigationDecision(HostsLoadState.Ready(emptyList()), Routes.NOW),
        )
        assertEquals(
            RootNavigationDecision.STAY,
            resolveRootNavigationDecision(HostsLoadState.Ready(emptyList()), Routes.ONBOARDING),
        )
        assertEquals(
            RootNavigationDecision.STAY,
            resolveRootNavigationDecision(HostsLoadState.Ready(emptyList()), Routes.QR_SCANNER),
        )
    }

    @Test
    fun approvalNotificationCoordinatorSeedsBaselineDedupesAutoCancelsAndRedactsTokens() {
        val notifier = FakeApprovalNotifier(canPost = true)
        val coordinator = ApprovalNotificationCoordinator(notifier)
        val botNames = mapOf("bot_dev" to "@developer-mac")

        val existingItem = sampleInboxItem("inb_old", "已有待审批项")
        val newlyArrivedItem = sampleInboxItem("inb_new", "请批准运行部署脚本")

        // 1) Cold-start first snapshot establishes baseline with ZERO notifications
        coordinator.onPendingInboxSnapshot(
            hostProfileId = "host_1",
            hostName = "MacBook Pro",
            botNamesById = botNames,
            pendingItems = listOf(existingItem),
            alertsEnabled = true,
        )
        assertTrue(notifier.notifiedItems.isEmpty())

        // 2) Newly arrived pending item emits exactly 1 notification
        coordinator.onPendingInboxSnapshot(
            hostProfileId = "host_1",
            hostName = "MacBook Pro",
            botNamesById = botNames,
            pendingItems = listOf(existingItem, newlyArrivedItem),
            alertsEnabled = true,
        )
        assertEquals(1, notifier.notifiedItems.size)
        assertEquals("inb_new", notifier.notifiedItems.single().third.id)
        assertEquals("developer-mac", notifier.notifiedItems.single().second)

        // 3) Reconnect / repeated snapshot NEVER emits duplicate notification for the same inboxItemId
        coordinator.onPendingInboxSnapshot(
            hostProfileId = "host_1",
            hostName = "MacBook Pro",
            botNamesById = botNames,
            pendingItems = listOf(existingItem, newlyArrivedItem),
            alertsEnabled = true,
        )
        assertEquals(1, notifier.notifiedItems.size)

        // 4) Remote resolution (item disappears from pending snapshot) auto-cancels system notification
        coordinator.onPendingInboxSnapshot(
            hostProfileId = "host_1",
            hostName = "MacBook Pro",
            botNamesById = botNames,
            pendingItems = listOf(existingItem),
            alertsEnabled = true,
        )
        assertEquals(listOf("host_1" to "inb_new"), notifier.cancelledItems)

        // 5) Direct resolution callback cancels immediately; disabling alerts cancels host notifications
        val secondNew = sampleInboxItem("inb_new_2", "确认修改人设")
        coordinator.onPendingInboxSnapshot(
            hostProfileId = "host_1",
            hostName = "MacBook Pro",
            botNamesById = botNames,
            pendingItems = listOf(existingItem, secondNew),
            alertsEnabled = true,
        )
        assertEquals(2, notifier.notifiedItems.size)
        coordinator.onApprovalResolved("host_1", "inb_new_2")
        assertTrue(notifier.cancelledItems.contains("host_1" to "inb_new_2"))

        // 6) Token redaction strips Ello device tokens & Bearer secrets before showing OS notification text
        val redacted = AndroidApprovalNotifier.sanitizeNotificationSummary(
            "curl -H 'Authorization: Bearer secret_abc123' ello_dev_01JABC.secret_xyz",
        )
        assertFalse(redacted.contains("secret_abc123"))
        assertFalse(redacted.contains("ello_dev_01JABC"))
        assertTrue(redacted.contains("[已脱敏]"))
    }

    @Test
    fun inboxRepository409ParameterChangedNeverOverwritesRoomUntilExplicitRefresh() = runTest {
        val host = sampleHostProfile("host_1", "MacBook Pro")
        val fakeHostState = FakeHostStateSource(initialHosts = listOf(host), initialActiveHost = host)
        val initialEntity = InboxItemEntity(
            hostProfileId = "host_1",
            id = "inb_rev_1",
            kind = "soul_edit",
            state = "pending",
            botId = "bot_dev",
            title = "原提案标题",
            summary = "原提案摘要",
            payloadJson = """{"unified_diff":"-before\n+after_initial"}""",
            revision = 1L,
            argsHash = "sha256:rev1",
            sessionId = "ses_1",
            expiresAt = null,
            createdAt = "2026-12-27T05:00:00Z",
        )
        val fakeDao = RecordingInboxDao(mutableListOf(initialEntity))

        var getInboxCalls = 0
        val updatedRemoteItem = InboxItemView(
            id = "inb_rev_1",
            kind = InboxKind.SOUL_EDIT,
            state = InboxState.PENDING,
            botId = "bot_dev",
            title = "最新修改后的提案标题",
            summary = "最新摘要",
            revision = 2L,
            argsHash = "sha256:rev2",
            sessionId = "ses_1",
            createdAt = "2026-12-27T05:00:00Z",
        )
        val fakeRemote = object : InboxRemoteClient {
            override suspend fun getInboxItem(host: HostProfile, itemId: String): InboxItemView {
                getInboxCalls += 1
                return updatedRemoteItem
            }

            override suspend fun resolveInbox(
                host: HostProfile,
                itemId: String,
                request: InboxResolveRequest,
                idempotencyKey: String,
            ): InboxResolveResponse {
                throw ApiHttpException(
                    statusCode = 409,
                    responseBody = """{"detail":"changed"}""",
                    classified = ClassifiedApiError.InboxParameterChanged("提案内容已更新，请核对最新内容后再确认"),
                )
            }
        }

        val repo = InboxRepository(fakeRemote, fakeDao, fakeHostState)

        // 1) Resolve receives 409 ParameterChanged -> MUST NOT fetch or overwrite Room yet!
        val result = repo.resolve(
            host = host,
            itemId = "inb_rev_1",
            request = InboxResolveRequest.SoulEdit(
                decision = "allow",
                expectedRevision = 1L,
                expectedArgsHash = "sha256:rev1",
            ),
        )
        assertTrue(result is InboxActionResult.ParameterChangedNeedsRefresh)
        assertEquals("409 ParameterChanged must not call getInboxItem prematurely", 0, getInboxCalls)
        assertEquals("409 ParameterChanged must not overwrite Room before user clicks refresh", 0, fakeDao.upsertCount)
        assertEquals("409 ParameterChanged must not delete card from Room", 0, fakeDao.deleteCount)
        assertEquals(1L, fakeDao.items.single().revision)
        assertEquals("原提案标题", fakeDao.items.single().title)
        assertTrue("inb_rev_1" in repo.needsRefreshCardIds.value)

        // 2) Only explicit refreshSingleItem fetches GET /v1/inbox/{id} and writes revision 2 into Room
        val refreshed = repo.refreshSingleItem(host, "inb_rev_1").getOrThrow()
        assertEquals(1, getInboxCalls)
        assertEquals(2L, refreshed?.revision)
        assertEquals(1, fakeDao.upsertCount)
        assertEquals(2L, fakeDao.items.single().revision)
        assertEquals("最新修改后的提案标题", fakeDao.items.single().title)
        assertFalse("inb_rev_1" in repo.needsRefreshCardIds.value)
    }

    @Test
    fun aggregateBotActivityFromSessionsDerivesLatestTimestampAndPreviewAndLeavesEmptyBotsBlank() {
        val sessions = listOf(
            SessionView(
                id = "ses_old",
                botId = "bot_dev",
                botName = "developer-mac",
                sessionKind = SessionKind.BTW,
                title = "旧边聊",
                lastMessagePreview = "旧消息",
                createdAt = "2026-12-27T07:00:00Z",
                updatedAt = "2026-12-27T08:00:00Z",
            ),
            SessionView(
                id = "ses_latest",
                botId = "bot_dev",
                botName = "developer-mac",
                sessionKind = SessionKind.HOME,
                title = "主会话",
                lastMessagePreview = "已完成全部回归单测",
                activeRun = ActiveRunSummary(
                    id = "run_1",
                    status = RunStatus.WAITING_FOR_USER,
                    currentActivity = "等待你确认发布说明",
                ),
                createdAt = "2026-12-27T09:00:00Z",
                updatedAt = "2026-12-27T10:15:00Z",
            ),
        )

        val summary = ActiveHostCoordinator.aggregateBotActivityFromSessions(sessions)
        assertEquals(1, summary.size)
        val devSummary = summary["bot_dev"]!!
        assertEquals("2026-12-27T10:15:00Z", devSummary.lastActivityAt)
        assertEquals("已完成全部回归单测", devSummary.lastPreview)
        assertEquals("等待你确认发布说明", devSummary.currentActivity)
        assertFalse("Bots without sessions must remain absent/blank", summary.containsKey("bot_idle"))
    }

    private fun sampleInboxItem(id: String, title: String) = InboxItemView(
        id = id,
        kind = InboxKind.CMD,
        state = InboxState.PENDING,
        botId = "bot_dev",
        title = title,
        summary = title,
        createdAt = "2026-12-27T10:00:00Z",
    )

    private class RecordingInboxDao(
        val items: MutableList<InboxItemEntity>,
    ) : InboxDao {
        private val flow = MutableStateFlow(items.toList())
        var upsertCount: Int = 0
        var deleteCount: Int = 0

        override fun observePending(hostProfileId: String): Flow<List<InboxItemEntity>> =
            flow.map { list -> list.filter { it.hostProfileId == hostProfileId && it.state == "pending" } }

        override fun observePendingForSession(hostProfileId: String, sessionId: String): Flow<List<InboxItemEntity>> =
            flow.map { list ->
                list.filter { it.hostProfileId == hostProfileId && it.sessionId == sessionId && it.state == "pending" }
            }

        override fun observePendingCount(hostProfileId: String): Flow<Int> =
            observePending(hostProfileId).map { it.size }

        override suspend fun upsertItems(items: List<InboxItemEntity>) {
            upsertCount += 1
            for (incoming in items) {
                this.items.removeAll { it.hostProfileId == incoming.hostProfileId && it.id == incoming.id }
                this.items += incoming
            }
            flow.value = this.items.toList()
        }

        override suspend fun deleteItem(hostProfileId: String, itemId: String) {
            deleteCount += 1
            items.removeAll { it.hostProfileId == hostProfileId && it.id == itemId }
            flow.value = items.toList()
        }

        override suspend fun clearPendingForHost(hostProfileId: String) {
            items.removeAll { it.hostProfileId == hostProfileId && it.state == "pending" }
            flow.value = items.toList()
        }

        override suspend fun clearAllForHost(hostProfileId: String) {
            items.removeAll { it.hostProfileId == hostProfileId }
            flow.value = items.toList()
        }
    }
}
