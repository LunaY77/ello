package ai.ello.android.core.model

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Contract regression tests pinned directly against real `server/` Go JSON serialization shapes:
 * - Session SSE events (`core.go`, `native/run.go`, `hostbridge/hub/registry.go`, `sse/events.go`);
 * - WorkItem detail payloads (`workitem/types.go` nullable `ProgressPayload.Percent`, `DetailView.Links`
 *   with `link_kind == "github_pr"`, and `WorkItemArtifactPathResolver` subdirectory routing);
 * - Forward-compatible `UNKNOWN` enum fallback across every network `@Serializable enum class`.
 */
class RealGoPayloadContractTest {

    @Test
    fun sessionSseParserHandlesRealGoToolStartedDeltaFinishedAndApprovalResolved() {
        // 1) core.ToolStartedEventPayload with JSON Object arguments + display_title/display_subtitle
        val startedJson = """
            {
              "seq": 10,
              "event": "tool.started",
              "session_id": "ses_real_1",
              "harness": "native",
              "run_id": "run_1",
              "payload": {
                "call_id": "call_read_1",
                "name": "read_file",
                "display_title": "读取文件",
                "display_subtitle": "server/biz/service/harness/core/core.go",
                "arguments": {"path": "server/biz/service/harness/core/core.go", "start_line": 1}
              },
              "at": "2026-12-27T10:00:00Z"
            }
        """.trimIndent()
        val startedEvent = ElloJson.decodeFromString(SessionStreamEvent.serializer(), startedJson)
        val parsedStart = SessionSseEventParser.parseToolStarted(startedEvent)
        assertEquals("call_read_1", parsedStart.callId)
        assertEquals("read_file", parsedStart.toolName)
        assertEquals("读取文件 · server/biz/service/harness/core/core.go", parsedStart.summary)
        assertTrue(parsedStart.argumentsJson.contains("core.go"))

        // 2) HostBridge hub.ToolDeltaEvent uses `data` field
        val deltaJson = """
            {
              "seq": 11,
              "event": "tool.delta",
              "session_id": "ses_real_1",
              "payload": {
                "call_id": "call_read_1",
                "stream": "stdout",
                "data": "package core\n"
              }
            }
        """.trimIndent()
        val deltaEvent = ElloJson.decodeFromString(SessionStreamEvent.serializer(), deltaJson)
        val parsedDelta = SessionSseEventParser.parseToolDelta(deltaEvent.payload)
        assertNotNull(parsedDelta)
        assertEquals("call_read_1", parsedDelta!!.callId)
        assertEquals("package core\n", parsedDelta.chunk)

        // 3) core.ToolFinishedEventPayload with all 4 Go json.RawMessage output shapes (zero crash)
        val outputShapes = listOf(
            """{"exit_code":0,"stdout":"ok","files":["a.go"]}""",
            """[{"file":"a.go","line":42},{"file":"b.go","line":10}]""",
            """"plain stdout text"""",
            """null""",
        )
        outputShapes.forEachIndexed { idx, rawOutput ->
            val finishedJson = """
                {
                  "seq": ${12 + idx},
                  "event": "tool.finished",
                  "session_id": "ses_real_1",
                  "payload": {
                    "call_id": "call_$idx",
                    "name": "bash",
                    "outcome": "succeeded",
                    "output": $rawOutput
                  }
                }
            """.trimIndent()
            val finEvent = ElloJson.decodeFromString(SessionStreamEvent.serializer(), finishedJson)
            val parsedFin = SessionSseEventParser.parseToolFinished(finEvent.payload)
            assertNotNull("Shape $idx must parse without throwing", parsedFin)
            assertEquals("call_$idx", parsedFin!!.callId)
            assertFalse(parsedFin.isError)
            if (rawOutput == "null") {
                assertNull(parsedFin.outputText)
            } else {
                assertNotNull(parsedFin.outputText)
                assertTrue(parsedFin.outputText!!.isNotBlank())
            }
        }

        // Failed tool outcome + error string -> marks isError = true
        val failedToolJson = """
            {
              "seq": 20,
              "event": "tool.finished",
              "session_id": "ses_real_1",
              "payload": {
                "call_id": "call_err",
                "name": "bash",
                "outcome": "failed",
                "error": "exit status 1",
                "output": {"stderr": "permission denied"}
              }
            }
        """.trimIndent()
        val failedParsed = SessionSseEventParser.parseToolFinished(
            ElloJson.decodeFromString(SessionStreamEvent.serializer(), failedToolJson).payload,
        )!!
        assertTrue(failedParsed.isError)
        assertTrue(failedParsed.outputText!!.contains("permission denied"))
        assertTrue(failedParsed.outputText!!.contains("exit status 1"))

        // 4) core.ApprovalResolvedEventPayload (request_id, inbox_item_id, approved: false, reason)
        val deniedJson = """
            {
              "seq": 25,
              "event": "approval.resolved",
              "session_id": "ses_real_1",
              "payload": {
                "request_id": "req_01JAAA",
                "inbox_item_id": "inb_cmd_77",
                "approved": false,
                "reason": "禁止清理生产目录"
              }
            }
        """.trimIndent()
        val deniedEvent = ElloJson.decodeFromString(SessionStreamEvent.serializer(), deniedJson)
        val parsedDenied = SessionSseEventParser.parseApprovalResolved(deniedEvent)
        assertEquals("req_01JAAA", parsedDenied.requestId)
        assertEquals("inb_cmd_77", parsedDenied.inboxItemId)
        assertEquals("rcpt_inb_cmd_77", parsedDenied.receiptId)
        assertFalse("approved=false must NEVER be rendered positive", parsedDenied.approved)
        assertEquals("禁止清理生产目录", parsedDenied.reason)
        assertEquals("已拒绝 · 禁止清理生产目录", parsedDenied.receiptText)

        // 5) run.state supports waiting_for_user, waiting_for_peer, and native `state` field
        val waitingUser = ElloJson.decodeFromString(
            SessionStreamEvent.serializer(),
            """{"seq":30,"event":"run.state","session_id":"ses_real_1","payload":{"status":"waiting_for_user"}}""",
        )
        assertTrue(SessionSseEventParser.parseRunState(waitingUser.payload).isActive)
        assertFalse(SessionSseEventParser.parseRunState(waitingUser.payload).isTerminal)

        val waitingPeer = ElloJson.decodeFromString(
            SessionStreamEvent.serializer(),
            """{"seq":31,"event":"run.state","session_id":"ses_real_1","payload":{"status":"waiting_for_peer"}}""",
        )
        assertTrue(SessionSseEventParser.parseRunState(waitingPeer.payload).isActive)

        val nativeStreaming = ElloJson.decodeFromString(
            SessionStreamEvent.serializer(),
            """{"seq":32,"event":"run.state","session_id":"ses_real_1","payload":{"state":"streaming"}}""",
        )
        assertTrue(SessionSseEventParser.parseRunState(nativeStreaming.payload).isActive)
        assertFalse(SessionSseEventParser.parseRunState(nativeStreaming.payload).isTerminal)

        val completed = ElloJson.decodeFromString(
            SessionStreamEvent.serializer(),
            """{"seq":33,"event":"run.state","session_id":"ses_real_1","payload":{"status":"completed"}}""",
        )
        assertFalse(SessionSseEventParser.parseRunState(completed.payload).isActive)
        assertTrue(SessionSseEventParser.parseRunState(completed.payload).isTerminal)
    }

    @Test
    fun workItemDetailDecodesOmittedProgressPercentResolvesGithubPrLinkAndSubdirArtifacts() {
        // Real Go workitem.DetailView JSON: ProgressPayload.Percent is *int omitempty,
        // PR link lives in detail.links with link_kind = "github_pr" (no github_pr_snapshot).
        val detailJson = """
            {
              "id": "item_01JWORK",
              "owner_bot_id": "bot_dev",
              "owner_bot_name": "developer-mac",
              "title": "移动端 PR 深度修复",
              "status": "in_progress",
              "priority": "p1",
              "done_means": "所有单测绿灯",
              "revision": 4,
              "created_at": "2026-12-27T04:00:00Z",
              "updated_at": "2026-12-27T05:00:00Z",
              "comments": [
                {
                  "id": "cmt_text_only_progress",
                  "item_id": "item_01JWORK",
                  "author_kind": "bot",
                  "author_bot_id": "bot_dev",
                  "kind": "progress",
                  "body": "正在运行回归测试",
                  "progress": {"note": "正在运行回归测试"},
                  "created_at": "2026-12-27T04:30:00Z"
                },
                {
                  "id": "cmt_pct_progress",
                  "item_id": "item_01JWORK",
                  "author_kind": "bot",
                  "author_bot_id": "bot_dev",
                  "kind": "progress",
                  "body": "完成 75%",
                  "progress": {"percent": 75, "note": "完成 75%"},
                  "created_at": "2026-12-27T04:45:00Z"
                }
              ],
              "artifacts": [
                {
                  "item_id": "item_01JWORK",
                  "path": "screenshots/01.png",
                  "filename": "01.png",
                  "content_type": "image/png",
                  "size_bytes": 4096,
                  "source": "artifacts",
                  "uri": "/v1/items/item_01JWORK/artifacts/screenshots/01.png",
                  "updated_at": "2026-12-27T04:50:00Z"
                },
                {
                  "item_id": "item_01JWORK",
                  "path": "proof.png",
                  "filename": "proof.png",
                  "content_type": "image/png",
                  "size_bytes": 2048,
                  "source": "attachments",
                  "uri": "/v1/items/item_01JWORK/attachments/proof.png",
                  "updated_at": "2026-12-27T04:52:00Z"
                }
              ],
              "links": [
                {
                  "id": "lnk_pr_474",
                  "item_id": "item_01JWORK",
                  "link_kind": "github_pr",
                  "target_ref": "https://github.com/LunaY77/ello/pull/474",
                  "label": "Android Companion",
                  "created_at": "2026-12-27T04:55:00Z"
                }
              ]
            }
        """.trimIndent()

        val detail = ElloJson.decodeFromString(WorkItemDetailView.serializer(), detailJson)
        assertNull(detail.comments[0].progress?.percent)
        assertEquals("正在运行回归测试", detail.comments[0].progress?.note)
        assertEquals(75, detail.comments[1].progress?.percent)

        val pr = detail.resolveGitHubPrDisplay()
        assertNotNull(pr)
        assertEquals(474, pr!!.number)
        assertEquals("LunaY77", pr.owner)
        assertEquals("ello", pr.repo)
        assertEquals("Android Companion", pr.title)
        assertEquals("https://github.com/LunaY77/ello/pull/474", pr.url)

        // Short owner/repo#N and #N PR link formats also parse cleanly
        val shortPr = WorkItemLinkParsers.parseGitHubPrLink(
            WorkItemLinkView(
                id = "l2",
                itemId = "item_01JWORK",
                linkKind = "github_pr",
                targetRef = "LunaY77/ello#512",
                label = "Fix",
            ),
        )
        assertNotNull(shortPr)
        assertEquals(512, shortPr!!.number)
        assertEquals("https://github.com/LunaY77/ello/pull/512", shortPr.url)

        // Subdirectory artifact preserves full path (NEVER truncated to attachments/01.png)
        val subdirTarget = WorkItemArtifactPathResolver.resolve("item_01JWORK", detail.artifacts[0])
        assertEquals(
            listOf("v1", "items", "item_01JWORK", "artifacts", "screenshots", "01.png"),
            subdirTarget.primarySegments,
        )
        assertEquals("screenshots/01.png", subdirTarget.worktreeFallbackRelPath)

        // Root attachment uses /v1/items/:id/attachments/:filename
        val rootTarget = WorkItemArtifactPathResolver.resolve("item_01JWORK", detail.artifacts[1])
        assertEquals(
            listOf("v1", "items", "item_01JWORK", "attachments", "proof.png"),
            rootTarget.primarySegments,
        )

        // Untrusted external URI or traversal in rel_path is rejected safely
        val maliciousArtifact = WorkItemArtifactView(
            itemId = "item_01JWORK",
            relPath = "sub/pic.png",
            filename = "pic.png",
            contentType = "image/png",
            sizeBytes = 100,
            source = "artifacts",
            uri = "https://evil.example/steal?token=1",
        )
        val safeTarget = WorkItemArtifactPathResolver.resolve("item_01JWORK", maliciousArtifact)
        assertEquals(
            listOf("v1", "items", "item_01JWORK", "artifacts", "sub", "pic.png"),
            safeTarget.primarySegments,
        )
    }

    @Test
    fun allNetworkEnumsFallbackSafelyToUnknownOnUnrecognizedFutureValues() {
        val futureJson = "\"future_status_x\""

        assertEquals(WorkItemStatus.UNKNOWN, ElloJson.decodeFromString(WorkItemStatus.serializer(), futureJson))
        assertEquals(WorkItemPriority.UNKNOWN, ElloJson.decodeFromString(WorkItemPriority.serializer(), futureJson))
        assertEquals(RunStatus.UNKNOWN, ElloJson.decodeFromString(RunStatus.serializer(), futureJson))
        assertEquals(DeliveryMode.UNKNOWN, ElloJson.decodeFromString(DeliveryMode.serializer(), futureJson))
        assertEquals(
            SubmissionDisposition.UNKNOWN,
            ElloJson.decodeFromString(SubmissionDisposition.serializer(), futureJson),
        )
        assertEquals(StreamChannel.UNKNOWN, ElloJson.decodeFromString(StreamChannel.serializer(), futureJson))
        assertEquals(SessionEventType.UNKNOWN, ElloJson.decodeFromString(SessionEventType.serializer(), futureJson))
        assertEquals(InboxDecidedVia.UNKNOWN, ElloJson.decodeFromString(InboxDecidedVia.serializer(), futureJson))
        assertEquals(
            InboxResolutionOutcome.UNKNOWN,
            ElloJson.decodeFromString(InboxResolutionOutcome.serializer(), futureJson),
        )
        assertEquals(ResumeMode.UNKNOWN, ElloJson.decodeFromString(ResumeMode.serializer(), futureJson))
        assertEquals(DeviceRole.UNKNOWN, ElloJson.decodeFromString(DeviceRole.serializer(), futureJson))
        assertEquals(DevicePlatform.UNKNOWN, ElloJson.decodeFromString(DevicePlatform.serializer(), futureJson))
        assertEquals(
            PairingTransportHint.UNKNOWN,
            ElloJson.decodeFromString(PairingTransportHint.serializer(), futureJson),
        )
        assertEquals(HarnessId.UNKNOWN, ElloJson.decodeFromString(HarnessId.serializer(), futureJson))
        assertEquals(SessionKind.UNKNOWN, ElloJson.decodeFromString(SessionKind.serializer(), futureJson))
        assertEquals(DelegationStatus.UNKNOWN, ElloJson.decodeFromString(DelegationStatus.serializer(), futureJson))
        assertEquals(InboxKind.UNKNOWN, ElloJson.decodeFromString(InboxKind.serializer(), futureJson))
        assertEquals(InboxState.UNKNOWN_READONLY, ElloJson.decodeFromString(InboxState.serializer(), futureJson))
    }
}
