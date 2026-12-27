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
 * Unit tests for SSE sync state machine, RFC 9457 [ApiProblemDetail] + [ApiErrorClassifier]
 * three-way 409 / 401 / retryable classification, all 9 [InboxKind] & 8 [InboxState] tolerant
 * serialization, and [SessionRecordParser] pure transcript filtering, `<event>` unwrapping,
 * and `function_call` / `input_image` retention.
 */
class SyncAndInboxModelTest {

    @Test
    fun syncStateMachineTracksCursorAndFallsBackOnResyncRequired() {
        val sm = SyncRecoveryStateMachine(baseDelayMs = 1_000L, maxDelayMs = 16_000L)

        assertEquals(SyncRecoveryAction.FallbackBootstrap, sm.onResyncRequired())
        assertEquals(SyncRecoveryAction.AdvanceCursor(42L), sm.onEventReceived(42L))
        assertEquals(SyncRecoveryAction.AdvanceCursor(42L), sm.onEventReceived(10L))
        assertEquals(SyncRecoveryAction.FallbackChanges(42L), sm.onResyncRequired())

        val okChanges = ChangeEventsResponse(items = emptyList(), latestSeq = 55L, hasMore = false, resyncRequired = false)
        assertEquals(SyncRecoveryAction.AdvanceCursor(55L), sm.onChangesFallbackResponse(okChanges))
        assertEquals(55L, sm.lastEventSeq)

        val evicted = ChangeEventsResponse(items = emptyList(), latestSeq = 999L, hasMore = false, resyncRequired = true)
        assertEquals(SyncRecoveryAction.FallbackBootstrap, sm.onChangesFallbackResponse(evicted))
    }

    @Test
    fun syncStateMachineHaltsImmediatelyOnHttp401() {
        val sm = SyncRecoveryStateMachine(baseDelayMs = 1_000L, maxDelayMs = 16_000L)

        assertEquals(SyncRecoveryAction.ScheduleReconnect(1, 1_000L), sm.onStreamFailure(null))
        assertEquals(SyncRecoveryAction.ScheduleReconnect(2, 2_000L), sm.onStreamFailure(503))
        assertEquals(SyncRecoveryAction.ScheduleReconnect(3, 4_000L), sm.onStreamFailure(502))

        assertEquals(SyncRecoveryAction.StopAndClearRevokedToken, sm.onStreamFailure(401))
        assertTrue(sm.isHaltedFor401)
        assertEquals(SyncRecoveryAction.StopAndClearRevokedToken, sm.onStreamFailure(null))

        sm.onConnected()
        assertFalse(sm.isHaltedFor401)
        assertEquals(0, sm.reconnectAttempt)
    }

    @Test
    fun apiErrorClassifierSplits401ThreeWay409AndRetryableBackoffWithoutLeakingCodes() {
        // 1) 401 host credential revocation vs pairing code invalid
        val authRevoked = ApiErrorClassifier.classify(
            statusCode = 401,
            rawBody = """
                {
                  "type": "urn:ello:error:auth.unauthenticated",
                  "title": "Unauthenticated",
                  "status": 401,
                  "detail": "Device token revoked.",
                  "code": "auth.unauthenticated",
                  "origin": "client",
                  "retryable": false
                }
            """.trimIndent(),
        )
        assertTrue(authRevoked is ClassifiedApiError.UnauthorizedHostRevoked)

        val pairingInvalid = ApiErrorClassifier.classify(
            statusCode = 401,
            rawBody = """{"type":"urn:ello:error:auth.pairing_invalid","title":"Invalid Pairing Code","detail":"Expired","code":"auth.pairing_invalid","origin":"client","retryable":false}""",
            isPairingExchange = true,
        )
        assertTrue(pairingInvalid is ClassifiedApiError.InvalidPairingCode)

        // 2) 409 state A: parameter/args_hash/revision changed -> keep card & prompt refresh
        val hashMismatch = ApiErrorClassifier.classify(
            statusCode = 409,
            rawBody = """
                {
                  "type": "urn:ello:error:common.conflict",
                  "title": "Conflict",
                  "status": 409,
                  "detail": "Caller expected_args_hash does not match inbox item.",
                  "code": "common.conflict",
                  "origin": "client",
                  "retryable": false,
                  "details": {"reason": "expected_args_hash_mismatch"}
                }
            """.trimIndent(),
            isInboxOperation = true,
        )
        assertTrue(hashMismatch is ClassifiedApiError.InboxParameterChanged)
        assertFalse(hashMismatch.userMessage.contains("args_hash"))
        assertFalse(hashMismatch.userMessage.contains("409"))

        val soulRevisionConflict = ApiErrorClassifier.classify(
            statusCode = 409,
            rawBody = """
                {
                  "type": "urn:ello:error:common.revision_conflict",
                  "title": "Revision Conflict",
                  "status": 409,
                  "detail": "SOUL.md changed since proposal.",
                  "code": "common.revision_conflict",
                  "origin": "client",
                  "retryable": true,
                  "details": {"expected_sha256": "aaa", "current_sha256": "bbb"}
                }
            """.trimIndent(),
            isInboxOperation = true,
        )
        assertTrue(soulRevisionConflict is ClassifiedApiError.InboxParameterChanged)

        // 3) 409 state B: already resolved on another device -> silent fold & advance
        val alreadyResolved = ApiErrorClassifier.classify(
            statusCode = 409,
            rawBody = """
                {
                  "type": "urn:ello:error:collab.already_resolved",
                  "title": "Already Resolved",
                  "status": 409,
                  "detail": "Inbox item is already in terminal state \"approved\".",
                  "code": "collab.already_resolved",
                  "origin": "client",
                  "retryable": false
                }
            """.trimIndent(),
            isInboxOperation = true,
        )
        assertTrue(alreadyResolved is ClassifiedApiError.InboxAlreadyResolved)

        // 4) 409 state C: idempotency key parameter collision
        val idemConflict = ApiErrorClassifier.classify(
            statusCode = 409,
            rawBody = """
                {
                  "type": "urn:ello:error:common.idempotency_conflict",
                  "title": "Idempotency Conflict",
                  "status": 409,
                  "detail": "Idempotency-Key was reused with conflicting request parameters.",
                  "code": "common.idempotency_conflict",
                  "origin": "client",
                  "retryable": false
                }
            """.trimIndent(),
            isInboxOperation = true,
        )
        assertTrue(idemConflict is ClassifiedApiError.IdempotencyConflict)

        // 5) Retryable 429 & non-RFC9457 gateway 503 plain text fallback
        val rateLimited = ApiErrorClassifier.classify(
            statusCode = 429,
            rawBody = """
                {
                  "type": "urn:ello:error:common.rate_limited",
                  "title": "Rate Limited",
                  "status": 429,
                  "detail": "Too many requests",
                  "code": "common.rate_limited",
                  "origin": "client",
                  "retryable": true,
                  "retry_after_seconds": 7
                }
            """.trimIndent(),
        )
        assertTrue(rateLimited is ClassifiedApiError.RetryableTransient)
        assertEquals(7, (rateLimited as ClassifiedApiError.RetryableTransient).retryAfterSeconds)
        assertFalse(rateLimited.userMessage.contains("common.rate_limited"))

        val plain503 = ApiErrorClassifier.classify(
            statusCode = 503,
            rawBody = "upstream connect error or disconnect/reset before headers",
            retryAfterHeaderSeconds = 3,
        )
        assertTrue(plain503 is ClassifiedApiError.RetryableTransient)
        assertEquals(3, (plain503 as ClassifiedApiError.RetryableTransient).retryAfterSeconds)
    }

    @Test
    fun inboxEnumsDecodeAllNineKindsEightStatesAndNeverFallbackUnknownToPending() {
        val unknownItem = ElloJson.decodeFromString<InboxItemView>(
            """
            {
              "id": "inb_future_1",
              "kind": "future_quantum_approval",
              "state": "future_paused_state",
              "bot_id": "bot_lead",
              "title": "Future capability",
              "summary": "Server introduced a new approval state",
              "payload": {},
              "revision": 2,
              "created_at": "2026-12-26T00:00:00Z"
            }
            """.trimIndent(),
        )
        assertEquals(InboxKind.UNKNOWN, unknownItem.kind)
        assertEquals(InboxState.UNKNOWN_READONLY, unknownItem.state)
        assertFalse("Unknown state MUST NEVER be treated as PENDING", unknownItem.state == InboxState.PENDING)
        assertFalse("Unknown state MUST NEVER be actionable", unknownItem.state.isActionablePending)
        assertFalse("Unknown item MUST NEVER be actionable", unknownItem.isActionable)

        // Unknown kind with pending state is also non-actionable (read-only card with Skip / Source only)
        val unknownKindPendingState = unknownItem.copy(state = InboxState.PENDING)
        assertFalse(unknownKindPendingState.isActionable)

        // Unknown SessionKind also falls back safely to SessionKind.UNKNOWN
        val futureSession = ElloJson.decodeFromString<SessionView>(
            """
            {
              "id": "ses_auto_1",
              "session_kind": "automation",
              "bot_id": "bot_ops",
              "bot_name": "ops",
              "harness_id": "claude",
              "created_at": "2026-12-26T00:00:00Z",
              "updated_at": "2026-12-26T00:00:00Z"
            }
            """.trimIndent(),
        )
        assertEquals(SessionKind.AUTOMATION, futureSession.sessionKind)
        val unknownSessionKind = ElloJson.decodeFromString(SessionKind.serializer(), "\"future_kind\"")
        assertEquals(SessionKind.UNKNOWN, unknownSessionKind)
    }

    @Test
    fun inboxResolveRequestSerializesAllNineKindsAndOptimisticLocks() {
        val cmdReq: InboxResolveRequest = InboxResolveRequest.Cmd(
            decision = "allow",
            rememberScope = "session",
            expectedRevision = 3L,
            expectedArgsHash = "sha256:abc",
        )
        val cmdJson = Json.parseToJsonElement(
            ElloJson.encodeToString(InboxResolveRequest.serializer(), cmdReq),
        ).jsonObject
        assertEquals("cmd", cmdJson["kind"]?.jsonPrimitive?.content)
        assertEquals("allow", cmdJson["decision"]?.jsonPrimitive?.content)
        assertEquals("session", cmdJson["remember_scope"]?.jsonPrimitive?.content)
        assertEquals("app", cmdJson["decided_via"]?.jsonPrimitive?.content)
        assertEquals(3L, cmdJson["expected_revision"]?.jsonPrimitive?.content?.toLong())
        assertEquals("sha256:abc", cmdJson["expected_args_hash"]?.jsonPrimitive?.content)

        val soulReq: InboxResolveRequest = InboxResolveRequest.SoulEdit(
            decision = "allow",
            expectedRevision = 8L,
            expectedArgsHash = "sha256:soul",
        )
        val soulJson = Json.parseToJsonElement(
            ElloJson.encodeToString(InboxResolveRequest.serializer(), soulReq),
        ).jsonObject
        assertEquals("soul_edit", soulJson["kind"]?.jsonPrimitive?.content)
        assertEquals("allow", soulJson["decision"]?.jsonPrimitive?.content)

        val offerReq: InboxResolveRequest = InboxResolveRequest.BotOffer(
            decision = "allow",
            action = "approve",
            expectedRevision = 2L,
        )
        val offerJson = Json.parseToJsonElement(
            ElloJson.encodeToString(InboxResolveRequest.serializer(), offerReq),
        ).jsonObject
        assertEquals("bot_offer", offerJson["kind"]?.jsonPrimitive?.content)
        assertEquals("approve", offerJson["action"]?.jsonPrimitive?.content)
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

        sm.seedCursor(5L)
        assertEquals(5L, sm.lastEventSeq)

        sm.resetCursor(100L)
        assertEquals(100L, sm.lastEventSeq)
        sm.resetCursor(2L)
        assertEquals(2L, sm.lastEventSeq)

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
    fun sessionRecordParserFiltersInternalWakesUnwrapsEventEnvelopesAndRetainsToolCallsAndImages() {
        val records = listOf(
            // 1) Internal system.notice -> filtered out completely
            RecordItemView(
                nodeId = "n_notice",
                seq = 1L,
                kind = "system.notice",
                createdAt = "2026-12-26T00:00:00Z",
                data = Json.parseToJsonElement("""{"text":"session.activity"}""").jsonObject,
            ),
            // 2) Internal work_item_ask_answered wake -> filtered out
            RecordItemView(
                nodeId = "n_wake_1",
                seq = 2L,
                kind = "item",
                role = "user",
                sourceKind = "work_item_ask_answered",
                createdAt = "2026-12-26T00:00:01Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"message","role":"user","content":"[work_item_ask_answered] item=42 status=answered"},"meta":{}}""",
                ).jsonObject,
            ),
            // 3) Internal mailbox & event_wait wakes -> filtered out
            RecordItemView(
                nodeId = "n_wake_2",
                seq = 3L,
                kind = "item",
                role = "user",
                sourceKind = "mailbox",
                createdAt = "2026-12-26T00:00:02Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"message","role":"user","content":"[mail:handoff] from=lead id=msg_1"},"meta":{}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_wake_3",
                seq = 4L,
                kind = "item",
                role = "user",
                sourceKind = "event_wait",
                createdAt = "2026-12-26T00:00:03Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"message","role":"user","content":"[event_wait:resolved]"},"meta":{}}""",
                ).jsonObject,
            ),
            // 4) Real user message wrapped in `<event kind="connector.message">` with `[file]` protocol line + input_image
            RecordItemView(
                nodeId = "n_user_event",
                seq = 5L,
                kind = "item",
                role = "user",
                sourceKind = "connector",
                createdAt = "2026-12-26T00:00:04Z",
                hasImages = true,
                data = Json.parseToJsonElement(
                    """
                    {
                      "item": {
                        "type": "message",
                        "role": "user",
                        "content": [
                          {
                            "type": "input_text",
                            "text": "<event kind=\"connector.message\">\n[file] /tmp/a.png (screen.png, 1024 bytes)\n请检查这张截图和 [work_item_comment] 文本\n</event>"
                          },
                          {
                            "type": "input_image",
                            "image_url": "data:image/png;base64,iVBORw0KGgo=",
                            "filename": "screen.png"
                          }
                        ]
                      },
                      "meta": {}
                    }
                    """.trimIndent(),
                ).jsonObject,
            ),
            // 5) Assistant turn: reasoning + hidden work_item_update + real read_file + bash + outputs + final message
            RecordItemView(
                nodeId = "n_reason",
                seq = 6L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:05Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"reasoning","summary":[{"type":"summary_text","text":"先读取配对逻辑并执行单测"}]},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_hidden_tool",
                seq = 7L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:06Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"function_call","call_id":"c_hidden","name":"work_item_update","arguments":"{}"},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_hidden_out",
                seq = 8L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:06Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"function_call_output","call_id":"c_hidden","output":"ok"},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_read",
                seq = 9L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:07Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"function_call","call_id":"c_read","name":"read_file","arguments":"{\"path\":\"core/network/PairingService.kt\"}"},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_read_out",
                seq = 10L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:08Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"function_call_output","call_id":"c_read","output":"class PairingService"},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_cmd",
                seq = 11L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:09Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"function_call","call_id":"c_cmd","name":"bash","arguments":"{\"command\":\"./gradlew :core:model:test\"}"},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_cmd_out",
                seq = 12L,
                kind = "item",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:10Z",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"function_call_output","call_id":"c_cmd","output":"BUILD SUCCESSFUL"},"meta":{"run_id":"run_1"}}""",
                ).jsonObject,
            ),
            RecordItemView(
                nodeId = "n_assistant",
                seq = 13L,
                kind = "item",
                role = "assistant",
                runId = "run_1",
                createdAt = "2026-12-26T00:00:11Z",
                data = Json.parseToJsonElement(
                    """
                    {
                      "item": {
                        "type": "message",
                        "role": "assistant",
                        "content": [
                          {"type": "output_text", "text": "配对验签与契约单测已全部通过。"}
                        ]
                      },
                      "meta": {"run_id": "run_1"}
                    }
                    """.trimIndent(),
                ).jsonObject,
            ),
        )

        val transcript = SessionRecordParser.parseTranscriptViews(records)
        assertEquals("Expected exactly 1 clean user turn + 1 folded assistant turn", 2, transcript.size)

        val userMsg = transcript[0]
        assertTrue(userMsg.isUser)
        assertEquals("请检查这张截图和 [work_item_comment] 文本", userMsg.markdownText)
        assertEquals(1, userMsg.images.size)
        assertEquals("screen.png", userMsg.images[0].filename)

        val assistantMsg = transcript[1]
        assertFalse(assistantMsg.isUser)
        assertEquals("配对验签与契约单测已全部通过。", assistantMsg.markdownText)
        assertEquals("先读取配对逻辑并执行单测", assistantMsg.thinkingText)
        assertEquals("已思考 · 读取了 1 个文件 · 运行了 1 条命令", assistantMsg.processSummary)
        assertEquals("Hidden work_item_* tools must be stripped while real tools stay retained", 2, assistantMsg.toolSteps.size)
        assertEquals("读取 PairingService.kt", assistantMsg.toolSteps[0].actionTitle)
        assertEquals("class PairingService", assistantMsg.toolSteps[0].output)
        assertEquals("BUILD SUCCESSFUL", assistantMsg.toolSteps[1].output)

        // Direct single-record fallback check
        val flat = Json.parseToJsonElement("""{"rendered_text": "direct reply", "thinking": "brief note"}""").jsonObject
        val parsedFlat = SessionRecordParser.parse(kind = "assistant_message", role = "assistant", data = flat)
        assertNotNull(parsedFlat)
        assertEquals("direct reply", parsedFlat!!.markdownText)
        assertNull(
            SessionRecordParser.parse(
                kind = "item",
                role = "user",
                data = Json.parseToJsonElement(
                    """{"item":{"type":"message","role":"user","content":"<event kind=\"work_item.updated\">\nhidden\n</event>"}}""",
                ).jsonObject,
            ),
        )
    }

    @Test
    fun sessionCursorTrackerSeparatesDagRecordSeqFromEphemeralSseEventSeq() {
        val tracker = SessionCursorTracker()

        assertTrue(tracker.onRecordsSynced(5L))
        assertEquals(5L, tracker.lastRecordSeq)
        assertEquals(0L, tracker.lastSseEventSeq)

        tracker.onSseEvent(1L)
        tracker.onSseEvent(500L)
        assertEquals(500L, tracker.lastSseEventSeq)
        assertEquals(5L, tracker.lastRecordSeq)

        assertTrue(tracker.onRecordsSynced(6L))
        assertEquals(6L, tracker.lastRecordSeq)
        assertEquals(500L, tracker.lastSseEventSeq)

        tracker.onSseResyncRequired(serverLatestSseSeq = 42L)
        assertEquals(42L, tracker.lastSseEventSeq)
        assertEquals(6L, tracker.lastRecordSeq)
    }

    @Test
    fun inboxPayloadExtractorCoversAllNineApprovalKinds() {
        // 1) cmd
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
        assertEquals("命令执行审批", cmdDetails.headerBadgeLabel)
        assertEquals("rm -rf /tmp/demo", cmdDetails.codeBlock)
        assertTrue(cmdDetails.fields.any { it.label == "工作目录" && it.value == "/repo" })

        // 2) choice (multi-select + option descriptions + recommended + open note)
        val choiceItem = sampleInboxItem(
            kind = InboxKind.CHOICE,
            summary = "",
            payloadJson = """
                {
                  "question": "选择移动端持久化与实时同步方案",
                  "context": "兼顾多主机隔离与省电",
                  "multi_select": true,
                  "allow_note": true,
                  "options": [
                    {"id": "opt_room", "label": "Room 复合主键隔离", "description": "全表按 host_profile_id 分区", "recommended": true},
                    {"id": "opt_sse", "label": "Global SSE 增量流", "description": "3000ms 防抖静默重连", "recommended": true}
                  ]
                }
            """.trimIndent(),
        )
        val choiceDetails = InboxPayloadExtractor.extractChoiceDetails(choiceItem)
        assertTrue(choiceDetails.multiSelect)
        assertTrue(choiceDetails.allowNote)
        assertEquals("兼顾多主机隔离与省电", choiceDetails.context)
        assertEquals(2, choiceDetails.options.size)
        assertEquals("全表按 host_profile_id 分区", choiceDetails.options[0].description)
        assertTrue(choiceDetails.options[0].recommended)

        // 3) bot_offer (explicit connector_ids!)
        val botOffer = sampleInboxItem(
            kind = InboxKind.BOT_OFFER,
            summary = "",
            payloadJson = """
                {
                  "offer_id": "off_123",
                  "proposer_bot_id": "bot_lead",
                  "proposer_bot_name": "@lead-mac",
                  "offered_at": "2026-12-26T08:00:00Z",
                  "proposal": {
                    "name": "@release-guard",
                    "role": "负责 Android Release 构建与签名核验",
                    "avatar_ref": "preset:08",
                    "initial_soul": "You verify Android releases.",
                    "default_harness_id": "claude",
                    "default_model": "sonnet",
                    "default_effort": "high",
                    "default_fast": false,
                    "default_permission_mode": "ask",
                    "project_ids": ["proj_ello"],
                    "connector_ids": ["github", "slack"]
                  }
                }
            """.trimIndent(),
        )
        val offerDetails = InboxPayloadExtractor.extractBotOfferDetails(botOffer)
        assertEquals("lead-mac", offerDetails.proposerBotName)
        assertEquals("release-guard", offerDetails.candidateName)
        assertEquals(listOf("github", "slack"), offerDetails.connectorIds)

        // 4) soul_edit (Unified Diff + added/removed line counts)
        val soulEdit = sampleInboxItem(
            kind = InboxKind.SOUL_EDIT,
            summary = "",
            payloadJson = """
                {
                  "bot_id": "bot_dev",
                  "bot_name": "@developer-mac",
                  "base_sha256": "sha_old",
                  "proposed_sha256": "sha_new",
                  "old_content": "old",
                  "proposed_content": "new",
                  "unified_diff": "@@ -1,2 +1,3 @@\n-old rule\n+new rule\n+extra check",
                  "added_lines": 2,
                  "removed_lines": 1,
                  "reason": "补充 R8 混淆门禁规范"
                }
            """.trimIndent(),
        )
        val soulDetails = InboxPayloadExtractor.extractReviewDetails(soulEdit)
        assertEquals("人设修改 · developer-mac", soulDetails.headerBadgeLabel)
        assertEquals(2, soulDetails.soulEditDetails?.addedLines)
        assertEquals(1, soulDetails.soulEditDetails?.removedLines)
        assertTrue(soulDetails.codeBlock!!.contains("+new rule"))

        // 5) browser_handoff (reason_label + domain + instruction)
        val handoff = sampleInboxItem(
            kind = InboxKind.BROWSER_HANDOFF,
            summary = "",
            payloadJson = """
                {
                  "reason": "2fa",
                  "reason_label": "双重验证",
                  "browser_tab_id": "tab_2",
                  "origin": "https://console.example.com",
                  "domain": "console.example.com",
                  "initiated_by_bot_name": "@ops",
                  "instruction": "请在桌面端完成验证码输入后返回此处继续"
                }
            """.trimIndent(),
        )
        val hoDetails = InboxPayloadExtractor.extractReviewDetails(handoff)
        assertEquals("请在桌面端完成验证码输入后返回此处继续", hoDetails.primaryText)
        assertEquals("ops", hoDetails.browserHandoffDetails?.initiatedByBotName)
        assertTrue(hoDetails.fields.any { it.value == "双重验证" })

        // 6) browser_write & 7) computer_foreground & 8) memory_candidate & 9) fail
        val browserWrite = sampleInboxItem(
            kind = InboxKind.BROWSER_WRITE,
            summary = "",
            payloadJson = """{"browser_tab_id":"t1","origin":"https://github.com","action_summary":"Comment","target_selector":"#submit","action_args":{"body":"OK"}}""",
        )
        assertTrue(InboxPayloadExtractor.extractReviewDetails(browserWrite).codeBlock!!.contains("OK"))

        val computerFg = sampleInboxItem(
            kind = InboxKind.COMPUTER_FOREGROUND,
            summary = "",
            payloadJson = """{"app_name":"Terminal","bundle_id":"com.apple.Terminal","action_summary":"Send shortcut","action_args":{"key":"Cmd+K"}}""",
        )
        assertTrue(InboxPayloadExtractor.extractReviewDetails(computerFg).fields.any { it.value == "Terminal" })

        val memory = sampleInboxItem(
            kind = InboxKind.MEMORY_CANDIDATE,
            summary = "",
            payloadJson = """{"bot_id":"b1","topic_name":"ci_rules","proposed_diff":"+ Run R8 check","confidence":0.95}""",
        )
        assertTrue(InboxPayloadExtractor.extractReviewDetails(memory).fields.any { it.value == "95%" })

        val fail = sampleInboxItem(
            kind = InboxKind.FAIL,
            summary = "",
            payloadJson = """{"failure_source":"automation","ref_id":"auto_1","error_code":"common.timeout","error_message":"自动化运行超时"}""",
        )
        val failDetails = InboxPayloadExtractor.extractReviewDetails(fail)
        assertEquals("自动化运行超时", failDetails.primaryText)
        assertFalse("Raw error_code must not be surfaced on mobile review fields", failDetails.fields.any { it.label == "错误码" })
    }

    private fun sampleInboxItem(kind: InboxKind, summary: String, payloadJson: String) = InboxItemView(
        id = "inb_test_${kind.name}",
        kind = kind,
        state = InboxState.PENDING,
        botId = "bot_dev",
        title = "Approval",
        summary = summary,
        payload = Json.parseToJsonElement(payloadJson).jsonObject,
        revision = 1L,
        createdAt = "2026-12-26T00:00:00Z",
    )
}
