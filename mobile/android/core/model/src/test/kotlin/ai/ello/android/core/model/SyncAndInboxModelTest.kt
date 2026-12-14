package ai.ello.android.core.model

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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
}
