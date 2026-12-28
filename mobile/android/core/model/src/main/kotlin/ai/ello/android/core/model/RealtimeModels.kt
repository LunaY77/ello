package ai.ello.android.core.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

/** Realtime stream ticket channel (`StreamChannel` in OpenAPI), with unknown fallback. */
@Serializable(with = StreamChannelSerializer::class)
enum class StreamChannel(val wireValue: String) {
    EVENTS("events"),
    SESSION("session"),
    TERMINAL("terminal"),
    HOST_BRIDGE("host_bridge"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<StreamChannel> = entries.filter { it != UNKNOWN }
    }
}

object StreamChannelSerializer : FallbackEnumSerializer<StreamChannel>(
    serialName = "ai.ello.android.core.model.StreamChannel",
    wireValueOf = { it.wireValue },
    entries = StreamChannel.entries,
    fallback = StreamChannel.UNKNOWN,
)

/** `POST /v1/auth/stream-ticket` response envelope. */
@Serializable
data class StreamTicketResponse(
    val ticket: String,
    @SerialName("expires_at") val expiresAt: String,
    @SerialName("ttl_seconds") val ttlSeconds: Double,
)

/** Single-session SSE event types (`server/biz/service/session/sse/events.go`), with unknown fallback. */
@Serializable(with = SessionEventTypeSerializer::class)
enum class SessionEventType(val wireValue: String) {
    RUN_STATE("run.state"),
    TEXT_DELTA("text.delta"),
    THINKING_DELTA("thinking.delta"),
    TOOL_STARTED("tool.started"),
    TOOL_DELTA("tool.delta"),
    TOOL_FINISHED("tool.finished"),
    APPROVAL_REQUESTED("approval.requested"),
    APPROVAL_RESOLVED("approval.resolved"),
    CONTEXT_UPDATED("context.updated"),
    SUBAGENT_STARTED("subagent.started"),
    SUBAGENT_PROGRESS("subagent.progress"),
    SUBAGENT_COMPLETED("subagent.completed"),
    QUEUE_UPDATED("queue.updated"),
    BROWSER_AGENT_CURSOR("browser.agent_cursor"),
    BROWSER_HANDOFF_REQUIRED("browser.handoff_required"),
    WORKBENCH_COMMAND("workbench.command"),
    SUGGESTION_GENERATED("suggestion.generated"),
    SYSTEM_NOTICE("system.notice"),
    ERROR("error"),
    UNKNOWN("unknown"),
    ;

    companion object {
        fun knownEntries(): List<SessionEventType> = entries.filter { it != UNKNOWN }
    }
}

object SessionEventTypeSerializer : FallbackEnumSerializer<SessionEventType>(
    serialName = "ai.ello.android.core.model.SessionEventType",
    wireValueOf = { it.wireValue },
    entries = SessionEventType.entries,
    fallback = SessionEventType.UNKNOWN,
)

/** Single-session SSE event envelope (`SessionStreamEvent`). */
@Serializable
data class SessionStreamEvent(
    val seq: Long,
    val event: SessionEventType,
    @SerialName("session_id") val sessionId: String,
    val harness: HarnessId = HarnessId.NATIVE,
    @SerialName("run_id") val runId: String? = null,
    val payload: JsonObject = JsonObject(emptyMap()),
    val at: String = "",
)

/** Single-session SSE resync directive when cursor exceeds 512-frame replay window. */
@Serializable
data class SessionResyncEvent(
    val event: String = "resync_required",
    @SerialName("session_id") val sessionId: String,
    val reason: String,
    @SerialName("requested_seq") val requestedSeq: Long? = null,
    @SerialName("oldest_available_seq") val oldestAvailableSeq: Long? = null,
    @SerialName("latest_seq") val latestSeq: Long = 0,
    val at: String = "",
)

/**
 * Global control-plane SSE delta envelope (`server/biz/handler/realtime/global_bus.go`).
 *
 * Covers both persistent SQLite `change_events` deltas and pure-memory throttled
 * `event: run.activity` frames (`entity == "run"`, `op == "activity"`).
 */
@Serializable
data class GlobalDeltaEvent(
    val seq: Long = 0L,
    val event: String = "entity.changed",
    val entity: String = "",
    @SerialName("entity_id") val entityId: String = "",
    val op: String = "",
    val revision: Long? = null,
    val payload: JsonObject = JsonObject(emptyMap()),
    val scope: Map<String, String> = emptyMap(),
    val at: String = "",
)

/**
 * Pure-memory throttled `run.activity` payload broadcast over Global SSE
 * (`RunActivityPayload` in `server/biz/handler/realtime/global_bus.go`).
 */
@Serializable
data class GlobalRunActivityPayload(
    @SerialName("run_id") val runId: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("parent_session_id") val parentSessionId: String? = null,
    @SerialName("bot_id") val botId: String = "",
    val status: String = "",
    @SerialName("current_activity") val currentActivity: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
) {
    val isActiveRun: Boolean
        get() = status == "running" || status == "queued" || status == "waiting_for_user" || status == "waiting_for_peer"
}

/** Global SSE resync directive (`ResyncRequiredEvent`). */
@Serializable
data class ResyncRequiredEvent(
    val event: String = "resync_required",
    val reason: String,
    @SerialName("requested_seq") val requestedSeq: Long? = null,
    @SerialName("oldest_available_seq") val oldestAvailableSeq: Long? = null,
    @SerialName("latest_seq") val latestSeq: Long = 0,
    val at: String = "",
)

/** Change feed item returned by `GET /v1/events/changes` (`ChangeEventItem`). */
@Serializable
data class ChangeEventItem(
    val seq: Long,
    val entity: String,
    val action: String,
    @SerialName("entity_id") val entityId: String,
    @SerialName("created_at") val createdAt: String,
    val revision: Long? = null,
    val patch: JsonObject? = null,
    val scope: Map<String, String> = emptyMap(),
)

/** `GET /v1/events/changes` fallback response envelope. */
@Serializable
data class ChangeEventsResponse(
    val items: List<ChangeEventItem> = emptyList(),
    @SerialName("latest_seq") val latestSeq: Long,
    @SerialName("has_more") val hasMore: Boolean,
    @SerialName("resync_required") val resyncRequired: Boolean = false,
)

/** Raw connectivity state exposed by [SyncRecoveryStateMachine] and SSE transport. */
sealed class SyncConnectionState {
    data object Idle : SyncConnectionState()
    data object Connecting : SyncConnectionState()
    data object Connected : SyncConnectionState()
    data class OfflineReconnecting(val attempt: Int, val reason: String? = null) : SyncConnectionState()
    data class Unauthorized401(val hostProfileId: String) : SyncConnectionState()
}

/**
 * Debounced UI connection presentation state (`3000ms` calm threshold per design spec §5.3):
 * transient disconnects `< 3s` remain visually calm without flashing an offline banner, while
 * sustained disconnects `>= 3s` transition cleanly to [CalmConnectionState.OfflineCached].
 */
sealed class CalmConnectionState {
    data object Connected : CalmConnectionState()
    data object Connecting : CalmConnectionState()
    data class OfflineCached(val lastSyncedLabel: String? = null) : CalmConnectionState()
    data class Unauthorized401(val hostProfileId: String) : CalmConnectionState()
}

/** Deterministic action produced by [SyncRecoveryStateMachine] on stream events or errors. */
sealed class SyncRecoveryAction {
    data class AdvanceCursor(val newSeq: Long) : SyncRecoveryAction()
    data class FallbackChanges(val afterSeq: Long) : SyncRecoveryAction()
    data object FallbackBootstrap : SyncRecoveryAction()
    data class ScheduleReconnect(val attempt: Int, val delayMs: Long) : SyncRecoveryAction()
    data object StopAndClearRevokedToken : SyncRecoveryAction()
}

/**
 * Pure state machine governing Global/Session SSE `Last-Event-ID` progression,
 * `resync_required` fallback, bounded exponential backoff, and immediate stop on HTTP 401.
 */
class SyncRecoveryStateMachine(
    private val baseDelayMs: Long = 1_000L,
    private val maxDelayMs: Long = 30_000L,
) {
    var lastEventSeq: Long = 0L
        private set
    var reconnectAttempt: Int = 0
        private set
    var isHaltedFor401: Boolean = false
        private set

    /**
     * Sets [lastEventSeq] from an authoritative snapshot (persisted cursor or `/v1/bootstrap`).
     *
     * Allows downward resets (e.g. `50 -> 5`) when `ello-server` recreates or resets its
     * SQLite database so the client never gets trapped in a permanent `cursor_ahead` loop.
     */
    fun seedCursor(seq: Long) {
        lastEventSeq = seq.coerceAtLeast(0L)
    }

    /** Explicit alias for [seedCursor] used when `/v1/bootstrap` authoritatively resets the cursor. */
    fun resetCursor(seq: Long) {
        lastEventSeq = seq.coerceAtLeast(0L)
    }

    fun onConnected() {
        reconnectAttempt = 0
        isHaltedFor401 = false
    }

    fun onEventReceived(seq: Long): SyncRecoveryAction {
        if (seq > lastEventSeq) {
            lastEventSeq = seq
        }
        return SyncRecoveryAction.AdvanceCursor(lastEventSeq)
    }

    /** Handles `event: resync_required`: tries `/v1/events/changes` when a cursor exists, else full bootstrap. */
    fun onResyncRequired(): SyncRecoveryAction {
        return if (lastEventSeq > 0L) {
            SyncRecoveryAction.FallbackChanges(afterSeq = lastEventSeq)
        } else {
            SyncRecoveryAction.FallbackBootstrap
        }
    }

    /** Handles the result of `/v1/events/changes`: falls back to bootstrap when still evicted. */
    fun onChangesFallbackResponse(response: ChangeEventsResponse): SyncRecoveryAction {
        if (response.resyncRequired) {
            return SyncRecoveryAction.FallbackBootstrap
        }
        if (response.latestSeq > lastEventSeq) {
            lastEventSeq = response.latestSeq
        }
        return SyncRecoveryAction.AdvanceCursor(lastEventSeq)
    }

    /**
     * Handles stream failure.
     *
     * HTTP 401 immediately halts exponential backoff and signals token cleanup so the
     * app never hammers a host after device revocation.
     */
    fun onStreamFailure(httpStatusCode: Int?): SyncRecoveryAction {
        if (httpStatusCode == 401) {
            isHaltedFor401 = true
            reconnectAttempt = 0
            return SyncRecoveryAction.StopAndClearRevokedToken
        }
        if (isHaltedFor401) {
            return SyncRecoveryAction.StopAndClearRevokedToken
        }
        reconnectAttempt += 1
        val shift = (reconnectAttempt - 1).coerceAtMost(5)
        val delay = (baseDelayMs shl shift).coerceAtMost(maxDelayMs)
        return SyncRecoveryAction.ScheduleReconnect(attempt = reconnectAttempt, delayMs = delay)
    }
}
