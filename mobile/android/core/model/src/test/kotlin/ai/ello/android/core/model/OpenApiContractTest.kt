package ai.ello.android.core.model

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.BeforeClass
import org.junit.Test
import java.io.File

/**
 * Contract guard verifying that Android mobile DTOs, route templates, required fields,
 * enums, RFC 9457 error catalog, flat WorkItem schemas, and request serializers stay
 * 100% synchronized with the repository's `docs/openapi.json`.
 */
class OpenApiContractTest {

    companion object {
        private lateinit var spec: JsonObject
        private lateinit var paths: JsonObject
        private lateinit var schemas: JsonObject

        @JvmStatic
        @BeforeClass
        fun loadOpenApiSpec() {
            val file = locateOpenApiFile()
            val raw = file.readText(Charsets.UTF_8)
            spec = Json.parseToJsonElement(raw).jsonObject
            paths = spec["paths"]!!.jsonObject
            schemas = spec["components"]!!.jsonObject["schemas"]!!.jsonObject
        }

        private fun locateOpenApiFile(): File {
            var dir: File? = File(System.getProperty("user.dir")).canonicalFile
            repeat(6) {
                val candidate = File(dir, "docs/openapi.json")
                if (candidate.isFile) return candidate
                dir = dir?.parentFile
            }
            error(
                "Could not locate docs/openapi.json walking upward from ${System.getProperty("user.dir")}",
            )
        }
    }

    @Test
    fun requiredMobilePathsHttpMethodsAndQueryParametersExist() {
        val expectedRoutes = mapOf(
            "/v1/pairing/exchange" to listOf("post"),
            "/v1/bootstrap" to listOf("get"),
            "/v1/bots" to listOf("get"),
            "/v1/auth/stream-ticket" to listOf("post"),
            "/v1/events/stream" to listOf("get"),
            "/v1/events/changes" to listOf("get"),
            "/v1/sessions" to listOf("get", "post"),
            "/v1/sessions/{sid}/records" to listOf("get"),
            "/v1/sessions/{sid}/messages" to listOf("post"),
            "/v1/sessions/{sid}/delegations" to listOf("get"),
            "/v1/sessions/{sid}/stream" to listOf("get"),
            "/v1/sessions/{sid}/stop" to listOf("post"),
            "/v1/inbox" to listOf("get"),
            "/v1/inbox/{item_id}" to listOf("get"),
            "/v1/inbox/{item_id}/resolve" to listOf("post"),
            "/v1/hosts" to listOf("get"),
            "/v1/devices" to listOf("get"),
            "/v1/devices/{device_id}" to listOf("delete", "patch"),
            "/v1/items" to listOf("get"),
            "/v1/items/{item_id}" to listOf("get"),
            "/v1/items/{item_id}/comments" to listOf("get", "post"),
            "/v1/items/{item_id}/artifacts" to listOf("get"),
            "/v1/items/{item_id}/attachments" to listOf("post"),
            "/v1/items/{item_id}/attachments/{filename}" to listOf("get"),
            "/v1/worktrees/{worktree_id}/files/content" to listOf("get"),
            "/v1/usage" to listOf("get"),
            "/v1/harnesses/agy/quota" to listOf("get"),
        )

        for ((path, methods) in expectedRoutes) {
            val pathObj = paths[path]?.jsonObject
            assertNotNull("Missing OpenAPI route: $path", pathObj)
            for (method in methods) {
                assertTrue("Missing HTTP $method on $path", pathObj!!.containsKey(method))
            }
        }

        // Verify `/v1/sessions/{sid}/records` supports `around_seq`, `after_seq`, `before_seq`.
        val recordParams = paths["/v1/sessions/{sid}/records"]!!
            .jsonObject["get"]!!
            .jsonObject["parameters"]!!
            .jsonArray
            .map { it.jsonObject["name"]!!.jsonPrimitive.content }
            .toSet()
        assertTrue("Missing around_seq query parameter on /records", "around_seq" in recordParams)
        assertTrue("Missing after_seq query parameter on /records", "after_seq" in recordParams)
        assertTrue("Missing before_seq query parameter on /records", "before_seq" in recordParams)
    }

    @Test
    fun coreSchemaPropertiesRequiredFieldsAndFlatWorkItemsMatchDtos() {
        assertSchemaContainsProperties(
            schemaName = "ProblemDetail",
            expectedProperties = setOf(
                "type",
                "title",
                "status",
                "detail",
                "instance",
                "code",
                "origin",
                "retryable",
                "retry_after_seconds",
                "hint",
                "request_id",
                "trace_id",
                "fields",
                "details",
            ),
            expectedRequired = setOf("type", "title", "detail", "code", "origin", "retryable"),
        )
        assertSchemaContainsProperties(
            schemaName = "FieldError",
            expectedProperties = setOf("path", "reason", "message"),
            expectedRequired = setOf("path", "reason", "message"),
        )
        assertSchemaContainsProperties(
            schemaName = "PairingExchangeRequest",
            expectedProperties = setOf("code", "challenge", "device_name", "platform", "host_id", "public_key"),
            expectedRequired = emptySet(),
        )
        assertSchemaContainsProperties(
            schemaName = "PairingExchangeResponse",
            expectedProperties = setOf(
                "device_id",
                "device_token",
                "role",
                "scopes",
                "server_id",
                "server_name",
                "server_public_key",
                "server_fingerprint",
                "challenge_signature",
            ),
            expectedRequired = setOf(
                "device_id",
                "device_token",
                "role",
                "server_id",
                "server_name",
                "server_public_key",
                "server_fingerprint",
                "challenge_signature",
            ),
        )
        assertSchemaContainsProperties(
            schemaName = "BootstrapResponse",
            expectedProperties = setOf(
                "api_schema_version",
                "server_time",
                "latest_change_seq",
                "inbox_pending_count",
                "bots",
                "bot_folders",
                "projects",
                "harnesses",
                "settings",
            ),
            expectedRequired = setOf("server_time", "latest_change_seq", "settings"),
        )
        assertSchemaContainsProperties(
            schemaName = "BotView",
            expectedProperties = setOf("id", "name", "role", "avatar_ref", "enabled", "paused", "muted", "revision"),
            expectedRequired = setOf("id", "name", "enabled", "paused", "muted", "revision"),
        )
        assertSchemaContainsProperties(
            schemaName = "BotPage",
            expectedProperties = setOf("items", "has_more", "next_cursor"),
            expectedRequired = setOf("items", "has_more"),
        )
        assertSchemaContainsProperties(
            schemaName = "StreamTicketResponse",
            expectedProperties = setOf("ticket", "expires_at", "ttl_seconds"),
            expectedRequired = setOf("ticket", "expires_at", "ttl_seconds"),
        )
        assertSchemaContainsProperties(
            schemaName = "ChangeEventsResponse",
            expectedProperties = setOf("items", "latest_seq", "has_more", "resync_required"),
            expectedRequired = setOf("items", "latest_seq", "has_more"),
        )
        assertSchemaContainsProperties(
            schemaName = "SessionView",
            expectedProperties = setOf(
                "id",
                "session_kind",
                "bot_id",
                "bot_name",
                "harness_id",
                "title",
                "latest_seq",
                "unread_count",
                "pending_inbox_count",
                "active_run",
                "revision",
                "created_at",
                "updated_at",
            ),
            expectedRequired = setOf("id", "session_kind", "bot_id", "bot_name", "harness_id", "created_at", "updated_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "SessionDelegationView",
            expectedProperties = setOf(
                "id",
                "session_id",
                "bot_id",
                "bot_name",
                "bot_avatar_ref",
                "origin_bot_name",
                "title",
                "status",
                "current_activity",
                "elapsed_seconds",
                "sub_worker_count",
                "pending_decision",
            ),
            expectedRequired = setOf("id", "session_id", "bot_id", "bot_name", "title", "status", "elapsed_seconds"),
        )
        assertSchemaContainsProperties(
            schemaName = "RecordItemView",
            expectedProperties = setOf(
                "node_id",
                "seq",
                "kind",
                "uri",
                "created_at",
                "data",
                "role",
                "run_id",
                "source_kind",
                "has_file_changes",
                "has_images",
            ),
            expectedRequired = setOf("node_id", "seq", "kind", "uri", "created_at", "data", "has_file_changes", "has_images"),
        )
        assertSchemaContainsProperties(
            schemaName = "SessionRecordsResponse",
            expectedProperties = setOf("items", "has_more", "has_more_before", "has_more_after", "next_cursor"),
            expectedRequired = setOf("items", "has_more", "has_more_before", "has_more_after"),
        )
        assertSchemaContainsProperties(
            schemaName = "InboxItemView",
            expectedProperties = setOf(
                "id",
                "kind",
                "state",
                "bot_id",
                "title",
                "summary",
                "payload",
                "revision",
                "created_at",
                "args_hash",
                "expires_at",
                "resolution",
            ),
            expectedRequired = setOf("id", "kind", "state", "bot_id", "title", "payload", "revision", "created_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "HostInfo",
            expectedProperties = setOf(
                "host_id",
                "connection_id",
                "display_name",
                "os",
                "arch",
                "transport",
                "capabilities",
                "healthy",
                "connected_at",
                "last_heartbeat_at",
                "lease",
            ),
            expectedRequired = setOf("host_id", "connection_id", "transport", "capabilities", "connected_at", "last_heartbeat_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "DeviceView",
            expectedProperties = setOf(
                "id",
                "name",
                "role",
                "token_prefix",
                "platform",
                "online",
                "created_at",
                "last_seen_at",
                "revoked_at",
            ),
            expectedRequired = setOf("id", "name", "role", "token_prefix", "platform", "created_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "WorkItemView",
            expectedProperties = setOf(
                "id",
                "owner_bot_id",
                "owner_bot_name",
                "title",
                "status",
                "priority",
                "revision",
                "created_at",
                "updated_at",
                "done_means",
                "pending_inbox_count",
                "pending_inbox_ids",
                "active_ask",
                "source",
                "progress",
                "github_pr_snapshot",
            ),
            expectedRequired = setOf(
                "id",
                "owner_bot_id",
                "owner_bot_name",
                "title",
                "status",
                "priority",
                "revision",
                "created_at",
                "updated_at",
            ),
        )
        assertSchemaContainsProperties(
            schemaName = "WorkItemDetailView",
            expectedProperties = setOf(
                "id",
                "owner_bot_id",
                "owner_bot_name",
                "title",
                "status",
                "done_means",
                "artifacts_dir",
                "artifacts",
                "comments",
                "links",
                "source",
            ),
            expectedRequired = setOf("id", "owner_bot_id", "owner_bot_name", "title", "status", "links"),
        )
        assertSchemaContainsProperties(
            schemaName = "WorkItemArtifactView",
            expectedProperties = setOf("item_id", "filename", "rel_path", "content_type", "size_bytes", "source", "uri", "created_at"),
            expectedRequired = setOf("item_id", "filename", "rel_path", "content_type", "size_bytes", "source", "uri", "created_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "WorkItemCommentView",
            expectedProperties = setOf("id", "item_id", "author_kind", "kind", "body", "attachments", "progress", "created_at"),
            expectedRequired = setOf("id", "item_id", "author_kind", "body", "attachments", "created_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "FileContentResponse",
            expectedProperties = setOf("path", "content", "etag", "language", "size_bytes", "is_binary", "truncated"),
            expectedRequired = setOf("path", "etag", "language", "size_bytes", "is_binary", "truncated"),
        )
        assertSchemaContainsProperties(
            schemaName = "UsageReportResponse",
            expectedProperties = setOf(
                "window",
                "window_start",
                "window_end",
                "total_tokens",
                "cost_usd_est",
                "by_harness",
                "by_model",
                "by_bot",
                "limits",
            ),
            expectedRequired = setOf("window", "total_tokens", "by_harness", "by_bot", "limits"),
        )
        assertSchemaContainsProperties(
            schemaName = "AgyQuotaSnapshotView",
            expectedProperties = setOf("status", "stale", "fetched_at", "most_constrained_percent", "buckets"),
            expectedRequired = setOf("status", "stale", "buckets"),
        )

        // Ensure WorkItem schemas remain strictly flat without hierarchy or dependency properties.
        val disallowedHierarchyFields = setOf("parent_item_id", "depth", "blocked_by_item_ids", "children", "dependencies")
        val workItemProps = schemas["WorkItemView"]!!.jsonObject["properties"]!!.jsonObject.keys
        val workItemDetailProps = schemas["WorkItemDetailView"]!!.jsonObject["properties"]!!.jsonObject.keys
        for (forbidden in disallowedHierarchyFields) {
            assertFalse("WorkItemView in OpenAPI should not have $forbidden", forbidden in workItemProps)
            assertFalse("WorkItemDetailView in OpenAPI should not have $forbidden", forbidden in workItemDetailProps)
        }
    }

    @Test
    fun mobileEnumsAndErrorCodesMatchOpenApiWireValues() {
        assertEnumValues("DeviceRole", DeviceRole.knownEntries().map { serializeEnum(it) })
        assertEnumValues("DevicePlatform", DevicePlatform.knownEntries().map { serializeEnum(it) })
        assertEnumValues("HarnessId", HarnessId.knownEntries().map { it.wireValue })
        assertEnumValues("SessionKind", SessionKind.knownEntries().map { it.wireValue })
        assertEnumValues("DelegationStatus", DelegationStatus.knownEntries().map { it.wireValue })
        assertEnumValues("RunStatus", RunStatus.knownEntries().map { serializeEnum(it) })
        assertEnumValues("DeliveryMode", DeliveryMode.knownEntries().map { serializeEnum(it) })
        assertEnumValues("SubmissionDisposition", SubmissionDisposition.knownEntries().map { serializeEnum(it) })
        assertEnumValues("StreamChannel", StreamChannel.knownEntries().map { serializeEnum(it) })
        assertEnumValues("InboxKind", InboxKind.knownEntries().map { it.wireValue })
        assertEnumValues("InboxState", InboxState.knownEntries().map { it.wireValue })
        assertEnumValues("InboxDecidedVia", InboxDecidedVia.knownEntries().map { serializeEnum(it) })
        assertEnumValues("InboxResolutionOutcome", InboxResolutionOutcome.knownEntries().map { serializeEnum(it) })
        assertEnumValues("ResumeMode", ResumeMode.knownEntries().map { serializeEnum(it) })
        assertEnumValues("WorkItemStatus", WorkItemStatus.knownEntries().map { serializeEnum(it) })
        assertEnumValues("WorkItemPriority", WorkItemPriority.knownEntries().map { serializeEnum(it) })
        assertEnumValues("ErrorCode", ApiProblemDetail.REGISTERED_ERROR_CODES.toList())
    }

    @Test
    fun flatResolveInboxAndSendSessionMessagePayloadsMatchOpenApiAndPerKindAllowlists() {
        val allowedResolveProps = schemas["ResolveInboxItemRequest"]!!.jsonObject["properties"]!!.jsonObject.keys
        val baseResolveFields = setOf("kind", "decided_via", "expected_revision", "expected_args_hash", "note")

        val resolveSamples: Map<String, Pair<InboxResolveRequest, Set<String>>> = mapOf(
            "cmd" to (
                InboxResolveRequest.Cmd(decision = "allow", rememberScope = "once", expectedRevision = 1L) to
                    setOf("decision", "remember_scope")
                ),
            "choice" to (
                InboxResolveRequest.Choice(
                    decision = "selected",
                    selectedOptionIds = listOf("a", "b"),
                    attachments = listOf("shot.png"),
                    expectedRevision = 1L,
                ) to setOf("decision", "selected_option_ids", "attachments")
                ),
            "fail" to (
                InboxResolveRequest.Fail(action = "retry", expectedRevision = 1L) to
                    setOf("action")
                ),
            "memory_candidate" to (
                InboxResolveRequest.MemoryCandidate(action = "edit_accept", editedBody = "fact", expectedRevision = 1L) to
                    setOf("action", "edited_body")
                ),
            "browser_handoff" to (
                InboxResolveRequest.BrowserHandoff(action = "completed", expectedRevision = 1L) to
                    setOf("action")
                ),
            "browser_write" to (
                InboxResolveRequest.BrowserWrite(decision = "allow", expectedRevision = 1L) to
                    setOf("decision")
                ),
            "computer_foreground" to (
                InboxResolveRequest.ComputerForeground(decision = "allow", expectedRevision = 1L) to
                    setOf("decision")
                ),
            "soul_edit" to (
                InboxResolveRequest.SoulEdit(decision = "allow", force = false, expectedRevision = 1L) to
                    setOf("decision", "action", "force")
                ),
            "bot_offer" to (
                InboxResolveRequest.BotOffer(decision = "allow", action = "approve", expectedRevision = 1L) to
                    setOf("decision", "action")
                ),
        )
        assertEquals(InboxKind.knownEntries().map { it.wireValue }.toSet(), resolveSamples.keys)

        for ((kind, pair) in resolveSamples) {
            val (sample, kindSpecificAllowed) = pair
            val encoded = Json.parseToJsonElement(
                ElloJson.encodeToString(InboxResolveRequest.serializer(), sample),
            ).jsonObject
            assertEquals(kind, encoded["kind"]?.jsonPrimitive?.content)
            assertTrue(
                "InboxResolveRequest($kind) keys ${encoded.keys} must be subset of OpenAPI ResolveInboxItemRequest $allowedResolveProps",
                allowedResolveProps.containsAll(encoded.keys),
            )
            assertTrue(
                "InboxResolveRequest($kind) keys ${encoded.keys} exceed handler allowlist ${baseResolveFields + kindSpecificAllowed}",
                (baseResolveFields + kindSpecificAllowed).containsAll(encoded.keys),
            )
        }

        // Verify SendSessionMessageRequest (with segments + inline input_image parts) matches OpenAPI.
        val allowedIngressProps = schemas["SendSessionMessageRequest"]!!.jsonObject["properties"]!!.jsonObject.keys
        val allowedSegmentProps = schemas["MessageSegmentInput"]!!.jsonObject["properties"]!!.jsonObject.keys

        val segments: List<MessageSegment> = listOf(
            MessageSegment.Text("Inspect screenshot "),
            MessageSegment.BotMention(botId = "bot_1", name = "lead"),
            MessageSegment.FileMention(path = "docs/openapi.json", startLine = 1, endLine = 20),
            MessageSegment.ChatMention(sessionId = "ses_123", nodeId = "node_456", title = "Audit"),
            MessageSegment.Command(name = "compact", args = ""),
            MessageSegment.Skill(name = "ello-go-craft"),
            MessageSegment.ImageRef(index = 1, attachmentId = "img_1"),
        )
        for (segment in segments) {
            val segJson = Json.parseToJsonElement(
                ElloJson.encodeToString(MessageSegment.serializer(), segment),
            ).jsonObject
            assertTrue(
                "MessageSegment keys ${segJson.keys} must be subset of MessageSegmentInput $allowedSegmentProps",
                allowedSegmentProps.containsAll(segJson.keys),
            )
            assertFalse("MessageSegment must not emit removed 'uri' key", segJson.containsKey("uri"))
        }

        val ingressReq = MessageIngressRequest(
            segments = listOf(
                MessageSegment.Text("Check UI"),
                MessageSegment.ImageRef(index = 1, attachmentId = "att_1"),
            ),
            parts = listOf(
                MessageInputPart.inputImage(base64Data = "iVBORw0KGgo=", mimeType = "image/png", filename = "ui.png"),
            ),
        )
        val ingressJson = Json.parseToJsonElement(
            ElloJson.encodeToString(MessageIngressRequest.serializer(), ingressReq),
        ).jsonObject
        assertTrue(
            "MessageIngressRequest keys ${ingressJson.keys} must be subset of SendSessionMessageRequest $allowedIngressProps",
            allowedIngressProps.containsAll(ingressJson.keys),
        )
        assertEquals(
            "input_image",
            ingressJson["parts"]!!.jsonArray[0].jsonObject["type"]!!.jsonPrimitive.content,
        )
    }

    @Test
    fun cmdInboxPayloadContractExtractsRealBackendCommandOrArgs() {
        val rawPayload = Json.parseToJsonElement(
            """
            {
              "tool": "bash",
              "command_or_args": "git status --short",
              "cwd": "/repo/ello",
              "risk_level": "L2"
            }
            """.trimIndent(),
        ).jsonObject
        val item = InboxItemView(
            id = "inb_contract_1",
            kind = InboxKind.CMD,
            state = InboxState.PENDING,
            botId = "bot_dev",
            title = "Approve bash",
            summary = "",
            payload = rawPayload,
            revision = 1L,
            createdAt = "2026-12-15T00:00:00Z",
        )
        assertEquals("git status --short", InboxPayloadExtractor.extractCommandText(item))
    }

    @Test
    fun workItemDetailAndArtifactListDecodeRealGoArtifactViewPathAndUpdatedAt() {
        val goDetailJson = """
            {
              "id": "item_01JREAL99",
              "owner_bot_id": "bot_dev",
              "owner_bot_name": "后端研发",
              "title": "核验共享产物契约",
              "status": "in_progress",
              "priority": "p1",
              "revision": 3,
              "created_at": "2026-12-27T01:00:00Z",
              "updated_at": "2026-12-27T02:00:00Z",
              "artifacts": [
                {
                  "item_id": "item_01JREAL99",
                  "path": "reports/verification.md",
                  "filename": "verification.md",
                  "uri": "/v1/worktrees/item_item_01JREAL99/files/content?path=reports/verification.md",
                  "content_type": "text/markdown",
                  "size_bytes": 2048,
                  "sha256": "deadbeef",
                  "label": "验证报告",
                  "kind": "report",
                  "producer_bot_id": "bot_dev",
                  "source": "artifacts",
                  "updated_at": "2026-12-27T02:05:00Z"
                }
              ],
              "comments": [],
              "links": []
            }
        """.trimIndent()

        val detail = ElloJson.decodeFromString(WorkItemDetailView.serializer(), goDetailJson)
        assertEquals("item_01JREAL99", detail.id)
        assertEquals(1, detail.artifacts.size)
        val art = detail.artifacts.single()
        assertEquals("reports/verification.md", art.relPath)
        assertEquals("verification.md", art.filename)
        assertEquals("2026-12-27T02:05:00Z", art.createdAt)
        assertEquals("验证报告", art.label)
        assertEquals("report", art.kind)
        assertEquals("bot_dev", art.producerBotId)

        val goArtifactListJson = """
            {
              "item_id": "item_01JREAL99",
              "artifacts_dir": "items/item_01JREAL99/artifacts",
              "artifacts": [
                {
                  "item_id": "item_01JREAL99",
                  "path": "screens/home.png",
                  "filename": "home.png",
                  "uri": "/v1/items/item_01JREAL99/attachments/home.png",
                  "content_type": "image/png",
                  "size_bytes": 4096,
                  "source": "attachments",
                  "updated_at": "2026-12-27T02:06:00Z"
                }
              ]
            }
        """.trimIndent()
        val listResp = ElloJson.decodeFromString(WorkItemArtifactListResponse.serializer(), goArtifactListJson)
        assertEquals(1, listResp.items.size)
        assertEquals("screens/home.png", listResp.items.single().relPath)
        assertEquals("2026-12-27T02:06:00Z", listResp.items.single().createdAt)

        // OpenAPI canonical `rel_path` / `created_at` / `items` also remain supported
        val openApiArtifactListJson = """
            {
              "item_id": "item_01JREAL99",
              "items": [
                {
                  "item_id": "item_01JREAL99",
                  "rel_path": "docs/spec.md",
                  "filename": "spec.md",
                  "created_at": "2026-12-27T03:00:00Z"
                }
              ]
            }
        """.trimIndent()
        val openApiResp = ElloJson.decodeFromString(WorkItemArtifactListResponse.serializer(), openApiArtifactListJson)
        assertEquals("docs/spec.md", openApiResp.items.single().relPath)
        assertEquals("2026-12-27T03:00:00Z", openApiResp.items.single().createdAt)
    }

    private fun assertSchemaContainsProperties(
        schemaName: String,
        expectedProperties: Set<String>,
        expectedRequired: Set<String>,
    ) {
        val schema = schemas[schemaName]?.jsonObject
        assertNotNull("Missing OpenAPI schema: $schemaName", schema)
        val props = schema!!["properties"]!!.jsonObject.keys
        for (prop in expectedProperties) {
            assertTrue("Schema $schemaName missing property '$prop'", prop in props)
        }
        val required = (schema["required"] as? JsonArray)
            ?.map { it.jsonPrimitive.content }
            ?.toSet()
            ?: emptySet()
        for (req in expectedRequired) {
            assertTrue("Schema $schemaName expected required field '$req' not in $required", req in required)
        }
    }

    private fun assertEnumValues(schemaName: String, kotlinWireValues: List<String>) {
        val schema = schemas[schemaName]?.jsonObject
        assertNotNull("Missing OpenAPI enum schema: $schemaName", schema)
        val openApiValues = schema!!["enum"]!!.jsonArray.map { it.jsonPrimitive.content }.toSet()
        assertEquals("Enum mismatch for $schemaName", openApiValues, kotlinWireValues.toSet())
    }

    private inline fun <reified T> serializeEnum(value: T): String =
        ElloJson.encodeToString(kotlinx.serialization.serializer<T>(), value).trim('"')
}
