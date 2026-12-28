package ai.ello.android.ui.now

import ai.ello.android.core.model.CalmConnectionState
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.testing.FakeHostStateSource
import ai.ello.android.testing.MainDispatcherRule
import ai.ello.android.testing.sampleBot
import ai.ello.android.testing.sampleCmdInboxEntity
import ai.ello.android.testing.sampleHostProfile
import ai.ello.android.testing.sampleWorkItemEntity
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

/** Unit tests for `NowHomeViewModel` (`01-now-home` invariants & reactive state projection). */
@OptIn(ExperimentalCoroutinesApi::class)
class NowHomeViewModelTest {

    @get:Rule
    val mainDispatcherRule = MainDispatcherRule()

    @Test
    fun singleHostHidesMultiHostChevronAndZeroPendingHidesNeedsYouCard() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource(
            initialHosts = listOf(sampleHostProfile("host_1", "MacBook Pro")),
            initialCalmState = CalmConnectionState.Connected,
        )
        fakeHost.botsFlow.value = listOf(
            sampleBot(id = "bot_lead", name = "@研发总控", lastPreview = "已汇总通知策略"),
            sampleBot(id = "bot_ops", name = "系统运维", paused = true, lastPreview = "巡检已完成"),
        )

        val viewModel = NowHomeViewModel(fakeHost)
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { viewModel.uiState.collect {} }
        runCurrent()

        val state = viewModel.uiState.value
        assertFalse("Single host must hide multi-host switch chevron", state.showMultiHostSwitch)
        assertEquals(0, state.pendingNeedsYouCount)
        assertNull(state.latestNeedsYouSummary)
        assertTrue("No active runs must collapse In Progress section", state.inProgressRows.isEmpty())
        assertEquals(listOf("研发总控", "系统运维"), state.teamBotRows.map { it.botName })
        assertEquals("已暂停", state.teamBotRows.last().timeLabel)
        assertFalse(state.showColdStartSkeleton)
    }

    @Test
    fun multiHostShowsChevronAndLiveRunsPopulateInProgressWithPendingSummary() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource(
            initialHosts = listOf(
                sampleHostProfile("host_1", "MacBook Pro"),
                sampleHostProfile("host_2", "Mac Studio"),
            ),
            initialCalmState = CalmConnectionState.Connected,
        )
        fakeHost.botsFlow.value = listOf(
            sampleBot(id = "bot_backend", name = "后端研发", activeRunCount = 1),
            sampleBot(id = "bot_lead", name = "研发总控", pendingInboxCount = 2),
        )
        fakeHost.pendingInboxFlow.value = listOf(
            sampleCmdInboxEntity(id = "inb_1", botId = "bot_lead"),
        )
        fakeHost.workItemsFlow.value = listOf(
            sampleWorkItemEntity(
                id = "item_1",
                title = "补全配对冲突测试",
                status = "in_progress",
                ownerBotId = "bot_backend",
                progressPercent = 60,
            ),
        )
        fakeHost.liveRunsFlow.value = mapOf(
            "run_1" to GlobalRunActivityPayload(
                runId = "run_1",
                sessionId = "ses_live_1",
                botId = "bot_backend",
                status = "running",
                currentActivity = "正在运行令牌刷新与参数冲突测试",
            ),
        )

        val viewModel = NowHomeViewModel(fakeHost)
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { viewModel.uiState.collect {} }
        runCurrent()

        val state = viewModel.uiState.value
        assertTrue(state.showMultiHostSwitch)
        assertEquals(1, state.pendingNeedsYouCount)
        assertEquals("研发总控 · 运行竞态测试", state.latestNeedsYouSummary)
        assertEquals(1, state.inProgressRows.size)
        assertEquals("正在运行令牌刷新与参数冲突测试", state.inProgressRows.first().activityText)
        assertEquals("60%", state.inProgressRows.first().progressLabel)
        assertEquals("ses_live_1", state.inProgressRows.first().sessionId)

        // Search narrows team bots cleanly
        viewModel.toggleSearch()
        viewModel.updateSearchQuery("总控")
        runCurrent()
        assertEquals(listOf("研发总控"), viewModel.uiState.value.teamBotRows.map { it.botName })
    }

    @Test
    fun connectingWithEmptyCacheShowsBorderlessColdStartSkeleton() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource(
            initialCalmState = CalmConnectionState.Connecting,
        )
        val viewModel = NowHomeViewModel(fakeHost)
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { viewModel.uiState.collect {} }
        runCurrent()

        assertTrue(viewModel.uiState.value.showColdStartSkeleton)
    }
}
