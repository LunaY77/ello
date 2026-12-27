package ai.ello.android.ui.chats

import ai.ello.android.core.database.SessionDelegationEntity
import ai.ello.android.core.database.SessionRecordEntity
import ai.ello.android.core.model.InboxItemView
import ai.ello.android.core.model.InboxKind
import ai.ello.android.core.model.InboxResolutionOutcome
import ai.ello.android.core.model.InboxResolveRequest
import ai.ello.android.core.model.InboxResolveResponse
import ai.ello.android.core.model.InboxState
import ai.ello.android.core.model.SessionEventType
import ai.ello.android.core.model.SessionStreamEvent
import ai.ello.android.data.InboxActionResult
import ai.ello.android.data.SessionStreamUpdate
import ai.ello.android.testing.FakeChatDataSource
import ai.ello.android.testing.FakeHostStateSource
import ai.ello.android.testing.FakeInboxActionSource
import ai.ello.android.testing.MainDispatcherRule
import ai.ello.android.testing.sampleCmdInboxEntity
import ai.ello.android.testing.sampleSession
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

/**
 * Unit tests for `ChatSessionViewModel`:
 * - Live SSE `approval.requested` -> floating approval card visibility + `稍后` draft preservation;
 * - Three-way `409` handling (`AlreadyResolvedElsewhere` silent receipt vs `ParameterChangedNeedsRefresh` refresh);
 * - Pure `SessionRecordParser` transcript filtering + paired tool call extraction for `ToolCallDetailSheet`;
 * - Live `TOOL_STARTED`/`TOOL_DELTA`/`TOOL_FINISHED` (filtering internal `work_item_*` tools);
 * - Monochrome `07-session-switcher-sheet` projection & `around_seq` deep-link binding.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class ChatSessionViewModelTest {

    @get:Rule
    val mainDispatcherRule = MainDispatcherRule()

    @Test
    fun approvalRequestedShowsFloatingCardAndDeferLaterPreservesUnsentDraft() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource()
        val fakeChat = FakeChatDataSource()
        val fakeInbox = FakeInboxActionSource()

        val cmdEntity = sampleCmdInboxEntity(id = "inb_cmd_9", botId = "bot_backend", sessionId = "ses_home_1")
        fakeHost.onRefreshInbox = {
            fakeHost.pendingInboxFlow.value = listOf(cmdEntity)
        }

        val viewModel = ChatSessionViewModel(fakeHost, fakeChat, fakeInbox)
        viewModel.bind(botId = "bot_backend", botName = "后端研发")
        runCurrent()

        // User starts typing a draft before approval arrives
        viewModel.updateComposerText("顺便把并发竞争检测结果写进产物")
        assertNull(viewModel.uiState.value.activeFloatingApproval)

        // Session SSE emits approval.requested -> triggers inbox refresh -> floating card appears
        fakeChat.streamEvents.emit(
            SessionStreamUpdate.Event(
                SessionStreamEvent(
                    seq = 12L,
                    event = SessionEventType.APPROVAL_REQUESTED,
                    sessionId = "ses_home_1",
                    payload = JsonObject(mapOf("item_id" to JsonPrimitive("inb_cmd_9"))),
                ),
            ),
        )
        runCurrent()

        assertEquals(1, fakeHost.refreshInboxCalls)
        assertEquals("inb_cmd_9", viewModel.uiState.value.activeFloatingApproval?.id)
        assertNull(viewModel.uiState.value.deferredApproval)

        // Tap `稍后`: floating card folds into bottom bar while unsent draft stays intact!
        viewModel.deferFloatingApproval()
        runCurrent()

        assertNull(viewModel.uiState.value.activeFloatingApproval)
        assertEquals("inb_cmd_9", viewModel.uiState.value.deferredApproval?.id)
        assertEquals("顺便把并发竞争检测结果写进产物", viewModel.uiState.value.composerText)

        // Reopen deferred approval card
        viewModel.reopenDeferredApproval()
        runCurrent()
        assertEquals("inb_cmd_9", viewModel.uiState.value.activeFloatingApproval?.id)

        // Resolve via `本会话允许同类命令` -> sends expected_revision + expected_args_hash + session scope
        fakeInbox.nextResolveResult = InboxActionResult.Resolved(
            InboxResolveResponse(
                item = InboxItemView(
                    id = "inb_cmd_9",
                    kind = InboxKind.CMD,
                    state = InboxState.APPROVED,
                    botId = "bot_backend",
                    title = "运行竞态测试",
                    createdAt = "2026-12-27T05:01:00Z",
                ),
                outcome = InboxResolutionOutcome.APPROVED,
            ),
        )
        viewModel.resolveFloatingApproval(allow = true, rememberScope = "session")
        runCurrent()

        val (_, sentReq) = fakeInbox.resolvedRequests.single()
        assertTrue(sentReq is InboxResolveRequest.Cmd)
        val cmdReq = sentReq as InboxResolveRequest.Cmd
        assertEquals("allow", cmdReq.decision)
        assertEquals("session", cmdReq.rememberScope)
        assertEquals(3L, cmdReq.expectedRevision)
        assertEquals("sha256:abc123", cmdReq.expectedArgsHash)
        assertTrue(viewModel.uiState.value.sessionReceipts.any { it.text.contains("已本会话放行") })
    }

    @Test
    fun conflict409SplitsParameterChangedRefreshFromAlreadyResolvedSilentFold() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource()
        val fakeChat = FakeChatDataSource()
        val fakeInbox = FakeInboxActionSource()
        fakeHost.pendingInboxFlow.value = listOf(sampleCmdInboxEntity(id = "inb_409"))

        val viewModel = ChatSessionViewModel(fakeHost, fakeChat, fakeInbox)
        viewModel.bind(botId = "bot_backend", botName = "后端研发")
        runCurrent()

        // 1) 409 ParameterChangedNeedsRefresh keeps card open and sets needsRefresh = true
        fakeInbox.nextResolveResult = InboxActionResult.ParameterChangedNeedsRefresh(
            refreshedItem = null,
            userMessage = "提案内容已更新，请核对最新内容后再确认",
        )
        viewModel.resolveFloatingApproval(allow = true, rememberScope = "once")
        runCurrent()

        assertNotNull(viewModel.uiState.value.activeFloatingApproval)
        assertTrue(viewModel.uiState.value.floatingApprovalNeedsRefresh)

        // Explicit refresh clears the needsRefresh flag
        viewModel.refreshFloatingApproval()
        runCurrent()
        assertFalse(viewModel.uiState.value.floatingApprovalNeedsRefresh)
        assertEquals(listOf("inb_409"), fakeInbox.refreshedItemIds)

        // 2) 409 AlreadyResolvedElsewhere folds silently into green receipt with zero error banner
        fakeInbox.nextResolveResult = InboxActionResult.AlreadyResolvedElsewhere
        viewModel.resolveFloatingApproval(allow = true, rememberScope = "once")
        fakeHost.pendingInboxFlow.value = emptyList()
        runCurrent()

        assertNull(viewModel.uiState.value.activeFloatingApproval)
        assertNull(viewModel.uiState.value.errorBanner)
        assertTrue(viewModel.uiState.value.sessionReceipts.any { it.text == "已在其他设备处理" && it.isPositive })
    }

    @Test
    fun pureTranscriptFiltersInternalNoiseAndExtractsPairedToolStepsAndStreamsTools() = runTest(mainDispatcherRule.dispatcher) {
        val fakeHost = FakeHostStateSource()
        val fakeChat = FakeChatDataSource()
        val fakeInbox = FakeInboxActionSource()

        fakeChat.recordsFlow.value = listOf(
            SessionRecordEntity(
                hostProfileId = "host_1",
                sessionId = "ses_home_1",
                nodeId = "n_sys",
                seq = 1L,
                kind = "system.notice",
                role = "system",
                runId = null,
                dataJson = """{"text":"internal heartbeat"}""",
                createdAt = "2026-12-27T05:00:00Z",
            ),
            SessionRecordEntity(
                hostProfileId = "host_1",
                sessionId = "ses_home_1",
                nodeId = "n_user",
                seq = 2L,
                kind = "item",
                role = "user",
                runId = "run_1",
                sourceKind = "app",
                dataJson = """{"item":{"type":"message","role":"user","content":[{"type":"input_text","text":"跑一下配对测试"}]}}""",
                createdAt = "2026-12-27T05:00:01Z",
            ),
            SessionRecordEntity(
                hostProfileId = "host_1",
                sessionId = "ses_home_1",
                nodeId = "n_internal_tool",
                seq = 3L,
                kind = "item",
                role = "assistant",
                runId = "run_1",
                dataJson = """{"item":{"type":"function_call","call_id":"c_hidden","name":"work_item_update","arguments":"{}"}}""",
                createdAt = "2026-12-27T05:00:02Z",
            ),
            SessionRecordEntity(
                hostProfileId = "host_1",
                sessionId = "ses_home_1",
                nodeId = "n_read_call",
                seq = 4L,
                kind = "item",
                role = "assistant",
                runId = "run_1",
                dataJson = """{"item":{"type":"function_call","call_id":"c_read","name":"read_file","arguments":"{\"path\":\"PairingService.kt\"}"}}""",
                createdAt = "2026-12-27T05:00:03Z",
            ),
            SessionRecordEntity(
                hostProfileId = "host_1",
                sessionId = "ses_home_1",
                nodeId = "n_read_out",
                seq = 5L,
                kind = "item",
                role = "assistant",
                runId = "run_1",
                dataJson = """{"item":{"type":"function_call_output","call_id":"c_read","output":"class PairingService"}}""",
                createdAt = "2026-12-27T05:00:04Z",
            ),
            SessionRecordEntity(
                hostProfileId = "host_1",
                sessionId = "ses_home_1",
                nodeId = "n_assistant",
                seq = 6L,
                kind = "item",
                role = "assistant",
                runId = "run_1",
                dataJson = """{"item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"全部 18 项测试通过"}]}}""",
                createdAt = "2026-12-27T05:00:05Z",
            ),
        )

        val viewModel = ChatSessionViewModel(fakeHost, fakeChat, fakeInbox)
        viewModel.bind(
            botId = "bot_backend",
            botName = "后端研发",
            initialSessionId = "ses_home_1",
            aroundSeq = 6L,
            initialDraft = "继续检查 R8",
        )
        runCurrent()

        assertEquals(6L, fakeChat.lastSyncAroundSeq)
        assertEquals(6L, viewModel.uiState.value.anchorSeq)
        assertEquals("继续检查 R8", viewModel.uiState.value.composerText)

        val msgs = viewModel.uiState.value.messages
        assertEquals(2, msgs.size)
        assertTrue(msgs[0].isUser)
        assertEquals("跑一下配对测试", msgs[0].markdownText)

        val assistant = msgs[1]
        assertFalse(assistant.isUser)
        assertEquals("全部 18 项测试通过", assistant.markdownText)
        assertEquals("读取了 1 个文件", assistant.processSummary)
        assertEquals(1, assistant.toolTraces.size)
        assertEquals("读取 PairingService.kt", assistant.toolTraces.first().actionTitle)
        assertEquals("class PairingService", assistant.toolTraces.first().output)

        // Live streaming ignores internal work_item_* tools while accumulating real shell tools
        fakeChat.streamEvents.emit(
            SessionStreamUpdate.Event(
                SessionStreamEvent(
                    seq = 20L,
                    event = SessionEventType.TOOL_STARTED,
                    sessionId = "ses_home_1",
                    payload = JsonObject(
                        mapOf(
                            "call_id" to JsonPrimitive("c_wi"),
                            "tool_name" to JsonPrimitive("work_item_comment"),
                        ),
                    ),
                ),
            ),
        )
        fakeChat.streamEvents.emit(
            SessionStreamUpdate.Event(
                SessionStreamEvent(
                    seq = 21L,
                    event = SessionEventType.TOOL_STARTED,
                    sessionId = "ses_home_1",
                    payload = JsonObject(
                        mapOf(
                            "call_id" to JsonPrimitive("c_bash"),
                            "tool_name" to JsonPrimitive("bash"),
                            "command" to JsonPrimitive("./gradlew test"),
                        ),
                    ),
                ),
            ),
        )
        fakeChat.streamEvents.emit(
            SessionStreamUpdate.Event(
                SessionStreamEvent(
                    seq = 22L,
                    event = SessionEventType.TOOL_FINISHED,
                    sessionId = "ses_home_1",
                    payload = JsonObject(
                        mapOf(
                            "call_id" to JsonPrimitive("c_bash"),
                            "output" to JsonPrimitive("BUILD SUCCESSFUL"),
                        ),
                    ),
                ),
            ),
        )
        runCurrent()

        assertEquals(1, viewModel.uiState.value.streamingTools.size)
        val liveTool = viewModel.uiState.value.streamingTools.single()
        assertEquals("bash", liveTool.toolName)
        assertTrue(liveTool.finished)
        assertEquals("BUILD SUCCESSFUL", liveTool.output)
    }

    @Test
    fun sessionSwitcherGroupsHomeDelegatedAndRecentWithMonochromeAttribution() {
        val sessions = listOf(
            sampleSession(id = "ses_home", kind = "home", activeRunStatus = "running"),
            sampleSession(id = "ses_btw", kind = "btw", title = "确认设备令牌策略"),
        )
        val delegations = listOf(
            SessionDelegationEntity(
                hostProfileId = "host_1",
                parentSessionId = "ses_home",
                id = "del_1",
                sessionId = "ses_del_1",
                botId = "bot_backend",
                botName = "后端研发",
                originBotName = "@研发总控",
                title = "核验冲突状态回执与重试边界",
                status = "needs_you",
                startedAt = "2026-12-27T05:00:00Z",
                elapsedSeconds = 60L,
                subWorkerCount = 0,
                pendingInboxItemId = "inb_del_1",
            ),
            SessionDelegationEntity(
                hostProfileId = "host_1",
                parentSessionId = "ses_home",
                id = "del_2",
                sessionId = "ses_del_2",
                botId = "bot_backend",
                botName = "后端研发",
                originBotName = "质量验收",
                title = "准备移动端多主机验证数据",
                status = "completed",
                startedAt = "2026-12-27T04:00:00Z",
                elapsedSeconds = 120L,
                subWorkerCount = 0,
            ),
        )

        val (switcher, label) = ChatSessionViewModel.buildSessionSwitcherState(
            sessions = sessions,
            delegations = delegations,
            currentSessionId = "ses_home",
        )

        assertEquals("主会话", label)
        assertEquals(1, switcher.homeSessions.size)
        assertTrue(switcher.homeSessions.first().isCurrent)
        assertTrue(switcher.homeSessions.first().isRunning)

        assertEquals(2, switcher.delegatedSessions.size)
        assertTrue(switcher.delegatedSessions[0].subtitle.startsWith("来自 研发总控"))
        assertEquals(1, switcher.delegatedSessions[0].needsYouCount)
        assertEquals("已完成", switcher.delegatedSessions[1].trailingStatusText)

        assertEquals(1, switcher.recentSessions.size)
        assertEquals("确认设备令牌策略", switcher.recentSessions.first().title)
    }
}
