package ai.ello.android.core.model

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.BeforeClass
import org.junit.Test
import java.io.File

/**
 * Contract guard verifying that Android mobile DTOs, route templates, required fields,
 * enums, and discriminators stay strictly synchronized with the repository's `docs/openapi.json`.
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
    fun requiredMobilePathsAndHttpMethodsExist() {
        val expectedRoutes = mapOf(
            "/v1/pairing/exchange" to listOf("post"),
            "/v1/bootstrap" to listOf("get"),
            "/v1/auth/stream-ticket" to listOf("post"),
            "/v1/events/stream" to listOf("get"),
            "/v1/events/changes" to listOf("get"),
            "/v1/sessions" to listOf("get", "post"),
            "/v1/sessions/{sid}/records" to listOf("get"),
            "/v1/sessions/{sid}/messages" to listOf("post"),
            "/v1/sessions/{sid}/stream" to listOf("get"),
            "/v1/sessions/{sid}/stop" to listOf("post"),
            "/v1/inbox" to listOf("get"),
            "/v1/inbox/{item_id}/resolve" to listOf("post"),
            "/v1/hosts" to listOf("get"),
            "/v1/devices" to listOf("get"),
            "/v1/devices/{device_id}" to listOf("delete", "patch"),
            "/v1/items" to listOf("get"),
            "/v1/harnesses/agy/quota" to listOf("get"),
        )

        for ((path, methods) in expectedRoutes) {
            val pathObj = paths[path]?.jsonObject
            assertNotNull("Missing OpenAPI route: $path", pathObj)
            for (method in methods) {
                assertTrue("Missing HTTP $method on $path", pathObj!!.containsKey(method))
            }
        }
    }

    @Test
    fun coreSchemaPropertiesAndRequiredFieldsMatchDtos() {
        assertSchemaContainsProperties(
            schemaName = "PairingExchangeRequest",
            expectedProperties = setOf("code", "challenge", "device_name", "platform", "host_id", "public_key"),
            expectedRequired = setOf("code", "challenge", "device_name", "platform"),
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
            schemaName = "RecordItemResponse",
            expectedProperties = setOf("node_id", "seq", "kind", "uri", "created_at", "data", "role", "run_id"),
            expectedRequired = setOf("node_id", "seq", "kind", "uri", "created_at", "data"),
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
            ),
            expectedRequired = setOf("id", "kind", "state", "bot_id", "title", "payload", "revision", "created_at"),
        )
        assertSchemaContainsProperties(
            schemaName = "DesktopHostInfo",
            expectedProperties = setOf(
                "host_id",
                "connection_id",
                "capabilities",
                "healthy",
                "connected_at",
                "last_heartbeat_at",
                "lease",
            ),
            expectedRequired = setOf("host_id", "connection_id", "capabilities", "connected_at", "last_heartbeat_at"),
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
                "depth",
                "owner_bot_id",
                "owner_bot_name",
                "title",
                "status",
                "priority",
                "revision",
                "created_at",
                "updated_at",
                "done_means",
                "progress",
                "github_pr_snapshot",
            ),
            expectedRequired = setOf(
                "id",
                "depth",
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
    }

    @Test
    fun mobileEnumsMatchOpenApiWireValues() {
        assertEnumValues("DeviceRole", DeviceRole.entries.map { serializeEnum(it) })
        assertEnumValues("DevicePlatform", DevicePlatform.entries.map { serializeEnum(it) })
        assertEnumValues("HarnessId", HarnessId.entries.map { serializeEnum(it) })
        assertEnumValues("SessionKind", SessionKind.entries.map { serializeEnum(it) })
        assertEnumValues("RunStatus", RunStatus.entries.map { serializeEnum(it) })
        assertEnumValues("DeliveryMode", DeliveryMode.entries.map { serializeEnum(it) })
        assertEnumValues("SubmissionDisposition", SubmissionDisposition.entries.map { serializeEnum(it) })
        assertEnumValues("StreamChannel", StreamChannel.entries.map { serializeEnum(it) })
        assertEnumValues("InboxKind", InboxKind.entries.map { serializeEnum(it) })
        assertEnumValues("InboxState", InboxState.entries.map { serializeEnum(it) })
        assertEnumValues("InboxDecidedVia", InboxDecidedVia.entries.map { serializeEnum(it) })
        assertEnumValues("InboxResolutionOutcome", InboxResolutionOutcome.entries.map { serializeEnum(it) })
        assertEnumValues("ResumeMode", ResumeMode.entries.map { serializeEnum(it) })
        assertEnumValues("WorkItemStatus", WorkItemStatus.entries.map { serializeEnum(it) })
        assertEnumValues("WorkItemPriority", WorkItemPriority.entries.map { serializeEnum(it) })
    }

    @Test
    fun inboxResolveAndMessageSegmentDiscriminatorsMatchOpenApi() {
        val resolveReqSchema = paths["/v1/inbox/{item_id}/resolve"]!!
            .jsonObject["post"]!!
            .jsonObject["requestBody"]!!
            .jsonObject["content"]!!
            .jsonObject["application/json"]!!
            .jsonObject["schema"]!!
            .jsonObject
        val resolveDisc = resolveReqSchema["discriminator"]!!.jsonObject
        assertEquals("kind", resolveDisc["propertyName"]!!.jsonPrimitive.content)
        val expectedKinds = setOf(
            "cmd",
            "choice",
            "fail",
            "memory_candidate",
            "browser_handoff",
            "browser_write",
            "computer_foreground",
        )
        assertEquals(expectedKinds, resolveDisc["mapping"]!!.jsonObject.keys)

        val segmentDisc = schemas["MessageSegment"]!!.jsonObject["discriminator"]!!.jsonObject
        assertEquals("type", segmentDisc["propertyName"]!!.jsonPrimitive.content)
        val expectedTypes = setOf("text", "bot", "file", "chat", "cmd", "skill", "image_ref")
        assertEquals(expectedTypes, segmentDisc["mapping"]!!.jsonObject.keys)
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
