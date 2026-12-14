package ai.ello.android.core.model

import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Unit tests for SSE sync state machine (`Last-Event-ID`, `resync_required`, HTTP 401 stop),
 * Inbox resolve discriminated serialization, and forward-compatible JSON decoding.
 */
class SyncAndInboxModelTest {

    @Test
    fun syncStateMachineTracksCursorAndFallsBackOnResyncRequired() {
        val sm = SyncRecoveryStateMachine(baseDelayMs = 1_000L, maxDelayMs = 16_000L)

        // Initial resync without cursor triggers full bootstrap
        assertEquals(SyncRecoveryAction.FallbackBootstrap, sm.onResyncRequired())

        // Events advance monotonic Last-Event-ID cursor
        assertEquals(SyncRecoveryAction.AdvanceCursor(42L), sm.onEventReceived(42L))
        assertEquals(SyncRecoveryAction.AdvanceCursor(42L), sm.onEventReceived(10L))

        // Resync with known cursor tries /v1/events/changes first
        assertEquals(SyncRecoveryAction.FallbackChanges(42L), sm.onResyncRequired())

        // When /v1/events/changes succeeds cleanly, cursor advances
        val okChanges = ChangeEventsResponse(items = emptyList(), latestSeq = 55L, hasMore = false, resyncRequired = false)
        assertEquals(SyncRecoveryAction.AdvanceCursor(55L), sm.onChangesFallbackResponse(okChanges))
        assertEquals(55L, sm.lastEventSeq)

        // When /v1/events/changes reports evicted cursor, falls back to /v1/bootstrap
        val evicted = ChangeEventsResponse(items = emptyList(), latestSeq = 999L, hasMore = false, resyncRequired = true)
        assertEquals(SyncRecoveryAction.FallbackBootstrap, sm.onChangesFallbackResponse(evicted))
    }

    @Test
    fun syncStateMachineHaltsImmediatelyOnHttp401() {
        val sm = SyncRecoveryStateMachine(baseDelayMs = 1_000L, maxDelayMs = 16_000L)

        // Transient network errors use capped exponential backoff
        assertEquals(SyncRecoveryAction.ScheduleReconnect(1, 1_000L), sm.onStreamFailure(null))
        assertEquals(SyncRecoveryAction.ScheduleReconnect(2, 2_000L), sm.onStreamFailure(503))
        assertEquals(SyncRecoveryAction.ScheduleReconnect(3, 4_000L), sm.onStreamFailure(502))

        // HTTP 401 immediately stops reconnection and triggers revoked-token cleanup
        assertEquals(SyncRecoveryAction.StopAndClearRevokedToken, sm.onStreamFailure(401))
        assertTrue(sm.isHaltedFor401)
        assertEquals(SyncRecoveryAction.StopAndClearRevokedToken, sm.onStreamFailure(null))

        // Successful reconnect after re-pairing resets 401 halt state
        sm.onConnected()
        assertFalse(sm.isHaltedFor401)
        assertEquals(0, sm.reconnectAttempt)
    }

    @Test
    fun inboxResolveRequestSerializesDiscriminatorsAndOptimisticLocks() {
        val cmdReq: InboxResolveRequest = InboxResolveRequest.Cmd(
            decision = "allow",
            rememberScope = "session",
            expectedRevision = 3,
            expectedArgsHash = "sha256:abc",
        )
        val cmdJson = Json.parseToJsonElement(
            ElloJson.encodeToString(InboxResolveRequest.serializer(), cmdReq),
        ).jsonObject
        assertEquals("cmd", cmdJson["kind"]?.jsonPrimitive?.content)
        assertEquals("allow", cmdJson["decision"]?.jsonPrimitive?.content)
        assertEquals("session", cmdJson["remember_scope"]?.jsonPrimitive?.content)
        assertEquals("app", cmdJson["decided_via"]?.jsonPrimitive?.content)
        assertEquals(3, cmdJson["expected_revision"]?.jsonPrimitive?.content?.toInt())
        assertEquals("sha256:abc", cmdJson["expected_args_hash"]?.jsonPrimitive?.content)

        val choiceReq: InboxResolveRequest = InboxResolveRequest.Choice(
            decision = "selected",
            selectedOptionIds = listOf("opt_1"),
            expectedRevision = 5,
        )
        val choiceJson = Json.parseToJsonElement(
            ElloJson.encodeToString(InboxResolveRequest.serializer(), choiceReq),
        ).jsonObject
        assertEquals("choice", choiceJson["kind"]?.jsonPrimitive?.content)
        assertEquals("selected", choiceJson["decision"]?.jsonPrimitive?.content)
        assertEquals("opt_1", choiceJson["selected_option_ids"]!!.jsonArray[0].jsonPrimitive.content)
        assertEquals("app", choiceJson["decided_via"]?.jsonPrimitive?.content)

        val handoffReq: InboxResolveRequest = InboxResolveRequest.BrowserHandoff(
            action = "completed",
            expectedRevision = 2,
        )
        val handoffJson = Json.parseToJsonElement(
            ElloJson.encodeToString(InboxResolveRequest.serializer(), handoffReq),
        ).jsonObject
        assertEquals("browser_handoff", handoffJson["kind"]?.jsonPrimitive?.content)
        assertEquals("completed", handoffJson["action"]?.jsonPrimitive?.content)
    }

    @Test
    fun elloJsonIgnoresUnknownAdditiveFieldsForForwardCompatibility() {
        val payload = """
            {
              "ticket": "tk_live_123",
              "expires_at": "2026-12-15T00:00:00Z",
              "ttl_seconds": 30.0,
              "future_server_field": {"nested": true}
            }
        """.trimIndent()
        val parsed = ElloJson.decodeFromString<StreamTicketResponse>(payload)
        assertEquals("tk_live_123", parsed.ticket)
        assertEquals(30.0, parsed.ttlSeconds, 0.001)
    }

    @Test
    fun syncStateMachineAllowsDownwardCursorResetAndImmediateResyncStreamAbort() = runTest {
        val sm = SyncRecoveryStateMachine()
        sm.seedCursor(50L)
        assertEquals(50L, sm.lastEventSeq)

        // Brain DB reset causes latest_change_seq to drop from 50 -> 5: must allow downward reset.
        sm.seedCursor(5L)
        assertEquals(5L, sm.lastEventSeq)

        sm.resetCursor(100L)
        assertEquals(100L, sm.lastEventSeq)
        sm.resetCursor(2L)
        assertEquals(2L, sm.lastEventSeq)

        // Verify a persistent SSE callbackFlow (which stays open after emitting resync_required)
        // is immediately cancelled when the collector aborts on resync_required.
        var eventSourceCancelled = false
        var resyncExecuted = false
        class ResyncSignal : Exception("resync")

        val openEndedSse = callbackFlow {
            trySend("resync_required")
            awaitClose {
                eventSourceCancelled = true
            }
        }

        try {
            openEndedSse.collect { eventType ->
                if (eventType == "resync_required") {
                    throw ResyncSignal()
                }
            }
        } catch (_: ResyncSignal) {
            resyncExecuted = true
        }

        assertTrue("Collector must exit immediately on resync_required", resyncExecuted)
        assertTrue("Underlying SSE EventSource must be cancelled via awaitClose", eventSourceCancelled)
    }

    @Test
    fun sessionRecordParserUnpacksRealBackendItemDataV4AndReasoningAndLegacyFlatRecords() {
        // 1) Real ItemDataV4 user message with string content
        val userV4 = Json.parseToJsonElement(
            """
            {
              "item": {
                "type": "message",
                "role": "user",
                "content": "请帮我检查 PR #164"
              },
              "meta": {"id": "msg_1"}
            }
            """.trimIndent(),
        ).jsonObject
        val parsedUser = SessionRecordParser.parse(kind = "item", role = "user", data = userV4)
        assertNotNull(parsedUser)
        assertTrue(parsedUser!!.isUser)
        assertEquals("请帮我检查 PR #164", parsedUser.markdownText)

        // 2) Real ItemDataV4 assistant message with output_text parts array
        val assistantPartsV4 = Json.parseToJsonElement(
            """
            {
              "item": {
                "type": "message",
                "role": "assistant",
                "content": [
                  {"type": "output_text", "text": "已完成根因定位。"},
                  {"type": "output_text", "text": "正在推送修复补丁。"}
                ]
              },
              "meta": {"id": "msg_2"}
            }
            """.trimIndent(),
        ).jsonObject
        val parsedAssistant = SessionRecordParser.parse(kind = "item", role = "assistant", data = assistantPartsV4)
        assertNotNull(parsedAssistant)
        assertFalse(parsedAssistant!!.isUser)
        assertEquals("已完成根因定位。\n\n正在推送修复补丁。", parsedAssistant.markdownText)

        // 3) Real ItemDataV4 reasoning record with summary_text array
        val reasoningV4 = Json.parseToJsonElement(
            """
            {
              "item": {
                "type": "reasoning",
                "summary": [
                  {"type": "summary_text", "text": "先核对 records_v4.py 载荷结构"}
                ]
              },
              "meta": {"id": "msg_3"}
            }
            """.trimIndent(),
        ).jsonObject
        val parsedReasoning = SessionRecordParser.parse(kind = "item", role = null, data = reasoningV4)
        assertNotNull(parsedReasoning)
        assertFalse(parsedReasoning!!.isUser)
        assertEquals("", parsedReasoning.markdownText)
        assertEquals("先核对 records_v4.py 载荷结构", parsedReasoning.thinkingText)

        // 4) Non-display items (system / function_call) are skipped
        val systemV4 = Json.parseToJsonElement(
            """{"item": {"type": "message", "role": "system", "content": "hidden"}, "meta": {}}""",
        ).jsonObject
        assertNull(SessionRecordParser.parse(kind = "item", role = "system", data = systemV4))

        val toolCallV4 = Json.parseToJsonElement(
            """{"item": {"type": "function_call", "call_id": "c1", "name": "bash", "arguments": "{}"}, "meta": {}}""",
        ).jsonObject
        assertNull(SessionRecordParser.parse(kind = "item", role = "assistant", data = toolCallV4))

        // 5) Legacy flat fallback still works
        val legacyFlat = Json.parseToJsonElement(
            """{"rendered_text": "legacy reply", "thinking": "brief note"}""",
        ).jsonObject
        val parsedLegacy = SessionRecordParser.parse(kind = "assistant_message", role = "assistant", data = legacyFlat)
        assertNotNull(parsedLegacy)
        assertEquals("legacy reply", parsedLegacy!!.markdownText)
        assertEquals("brief note", parsedLegacy.thinkingText)
    }

    @Test
    fun sessionCursorTrackerSeparatesDagRecordSeqFromEphemeralSseEventSeq() {
        val tracker = SessionCursorTracker()

        // Initial history loads DAG record seq 5; Session SSE starts cleanly at Last-Event-ID = 0.
        assertTrue(tracker.onRecordsSynced(5L))
        assertEquals(5L, tracker.lastRecordSeq)
        assertEquals(0L, tracker.lastSseEventSeq)

        // Streaming turn emits 500 ephemeral SSE frames on SessionEventBus.
        tracker.onSseEvent(1L)
        tracker.onSseEvent(500L)
        assertEquals(500L, tracker.lastSseEventSeq)
        // DAG record cursor MUST remain 5 so post-run `/records?after_seq=5` recovers new record 6.
        assertEquals(5L, tracker.lastRecordSeq)

        // Post-run `/records?after_seq=5` returns newly persisted assistant record at seq 6.
        assertTrue(tracker.onRecordsSynced(6L))
        assertEquals(6L, tracker.lastRecordSeq)
        assertEquals(500L, tracker.lastSseEventSeq)

        // `resync_required` resets ONLY lastSseEventSeq to server's latest_seq, preserving lastRecordSeq.
        tracker.onSseResyncRequired(serverLatestSseSeq = 42L)
        assertEquals(42L, tracker.lastSseEventSeq)
        assertEquals(6L, tracker.lastRecordSeq)
    }

    @Test
    fun inboxPayloadExtractorSurfacesRealCommandOrArgsAndSecurityReviewFieldsForAllKinds() {
        // 1) Real CmdInboxPayload (string command_or_args, empty summary)
        val cmdItem = sampleInboxItem(
            kind = InboxKind.CMD,
            summary = "",
            payloadJson = """
                {
                  "tool": "bash",
                  "command_or_args": "rm -rf /tmp/demo",
                  "cwd": "/repo",
                  "risk_level": "L2",
                  "target_paths": ["/tmp/demo"],
                  "reason": "清理临时构建缓存"
                }
            """.trimIndent(),
        )
        assertEquals("rm -rf /tmp/demo", InboxPayloadExtractor.extractCommandText(cmdItem))
        val cmdDetails = InboxPayloadExtractor.extractReviewDetails(cmdItem)
        assertEquals("rm -rf /tmp/demo", cmdDetails.codeBlock)
        assertTrue(cmdDetails.fields.any { it.label == "工具" && it.value == "bash" })
        assertTrue(cmdDetails.fields.any { it.label == "风险等级" && it.value == "L2" })
        assertTrue(cmdDetails.fields.any { it.label == "工作目录" && it.value == "/repo" })

        // 2) Real CmdInboxPayload with JSON object command_or_args
        val cmdObjItem = sampleInboxItem(
            kind = InboxKind.CMD,
            summary = "",
            payloadJson = """{"tool":"write_file","command_or_args":{"path":"README.md","mode":"overwrite"},"risk_level":"L2"}""",
        )
        val objCmdText = InboxPayloadExtractor.extractCommandText(cmdObjItem)
        assertTrue(objCmdText.contains("README.md"))
        assertTrue(objCmdText.contains("overwrite"))

        // 3) BrowserWriteInboxPayload
        val browserWrite = sampleInboxItem(
            kind = InboxKind.BROWSER_WRITE,
            summary = "",
            payloadJson = """
                {
                  "browser_tab_id": "tab_1",
                  "origin": "https://github.com",
                  "action_summary": "Submit PR review comment",
                  "target_selector": "button[type=submit]",
                  "action_args": {"body": "LGTM"}
                }
            """.trimIndent(),
        )
        val bwDetails = InboxPayloadExtractor.extractReviewDetails(browserWrite)
        assertEquals("Submit PR review comment", bwDetails.primaryText)
        assertTrue(bwDetails.fields.any { it.value == "https://github.com" })
        assertTrue(bwDetails.codeBlock!!.contains("LGTM"))

        // 4) ComputerForegroundInboxPayload
        val computerFg = sampleInboxItem(
            kind = InboxKind.COMPUTER_FOREGROUND,
            summary = "",
            payloadJson = """
                {
                  "app_name": "Terminal",
                  "bundle_id": "com.apple.Terminal",
                  "action_summary": "Bring window to front and send Cmd+K",
                  "requires_foreground": true,
                  "action_args": {"shortcut": "Cmd+K"}
                }
            """.trimIndent(),
        )
        val fgDetails = InboxPayloadExtractor.extractReviewDetails(computerFg)
        assertEquals("Bring window to front and send Cmd+K", fgDetails.primaryText)
        assertTrue(fgDetails.fields.any { it.value == "Terminal" })
        assertTrue(fgDetails.fields.any { it.value == "com.apple.Terminal" })

        // 5) BrowserHandoffInboxPayload
        val handoff = sampleInboxItem(
            kind = InboxKind.BROWSER_HANDOFF,
            summary = "",
            payloadJson = """
                {
                  "reason": "2fa",
                  "browser_tab_id": "tab_2",
                  "origin": "https://console.example.com",
                  "instruction": "请完成短信验证码校验后点击完成"
                }
            """.trimIndent(),
        )
        val hoDetails = InboxPayloadExtractor.extractReviewDetails(handoff)
        assertEquals("请完成短信验证码校验后点击完成", hoDetails.primaryText)
        assertTrue(hoDetails.fields.any { it.value == "https://console.example.com" })
        assertTrue(hoDetails.fields.any { it.value.contains("2FA") })

        // 6) MemoryCandidateInboxPayload
        val memory = sampleInboxItem(
            kind = InboxKind.MEMORY_CANDIDATE,
            summary = "",
            payloadJson = """
                {
                  "bot_id": "bot_1",
                  "topic_name": "deploy_rules",
                  "proposed_diff": "+ Always run unit tests before deploy",
                  "confidence": 0.92
                }
            """.trimIndent(),
        )
        val memDetails = InboxPayloadExtractor.extractReviewDetails(memory)
        assertEquals("+ Always run unit tests before deploy", memDetails.codeBlock)
        assertTrue(memDetails.fields.any { it.value == "deploy_rules" })
        assertTrue(memDetails.fields.any { it.value == "92%" })
    }

    private fun sampleInboxItem(kind: InboxKind, summary: String, payloadJson: String) = InboxItemView(
        id = "inb_test_${kind.name}",
        kind = kind,
        state = InboxState.PENDING,
        botId = "bot_dev",
        title = "Approval",
        summary = summary,
        payload = Json.parseToJsonElement(payloadJson).jsonObject,
        revision = 1,
        createdAt = "2026-12-15T00:00:00Z",
    )
}
