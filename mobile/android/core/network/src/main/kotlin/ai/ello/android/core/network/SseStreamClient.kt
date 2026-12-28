package ai.ello.android.core.network

import ai.ello.android.core.model.ElloJson
import ai.ello.android.core.model.EndpointSecurityValidator
import ai.ello.android.core.model.GlobalDeltaEvent
import ai.ello.android.core.model.GlobalRunActivityPayload
import ai.ello.android.core.model.HostProfile
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.flow.onEach
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.sse.EventSource
import okhttp3.sse.EventSourceListener
import okhttp3.sse.EventSources
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import javax.inject.Inject
import javax.inject.Singleton

/** Low-level SSE frame delivered from OkHttp `EventSources`. */
sealed class SseStreamMessage {
    data object Opened : SseStreamMessage()

    data class Event(
        val id: String?,
        val type: String?,
        val data: String,
    ) : SseStreamMessage() {
        val isResyncRequired: Boolean
            get() = type == "resync_required"

        val isRunActivity: Boolean
            get() = type == "run.activity"

        /** Decodes a persistent or pure-memory Global SSE [GlobalDeltaEvent] frame safely. */
        fun decodeGlobalDeltaOrNull(): GlobalDeltaEvent? = runCatching {
            ElloJson.decodeFromString(GlobalDeltaEvent.serializer(), data)
        }.getOrNull()

        /**
         * Decodes pure-memory `event: run.activity` frames emitted by
         * `server/biz/handler/realtime/global_bus.go`, handling both envelope-wrapped
         * (`GlobalDeltaEvent.payload`) and direct `GlobalRunActivityPayload` representations.
         */
        fun decodeRunActivityOrNull(): GlobalRunActivityPayload? {
            val delta = decodeGlobalDeltaOrNull()
            if (delta != null && (type == "run.activity" || delta.event == "run.activity" || (delta.entity == "run" && delta.op == "activity"))) {
                if (delta.payload.isNotEmpty()) {
                    val nested = runCatching {
                        ElloJson.decodeFromJsonElement(GlobalRunActivityPayload.serializer(), delta.payload)
                    }.getOrNull()
                    if (nested != null && nested.runId.isNotBlank()) return nested
                }
            }
            if (type == "run.activity") {
                return runCatching {
                    ElloJson.decodeFromString(GlobalRunActivityPayload.serializer(), data)
                }.getOrNull()?.takeIf { it.runId.isNotBlank() }
            }
            return null
        }
    }

    data class Closed(val httpStatusCode: Int?, val cause: Throwable?) : SseStreamMessage()
}

/**
 * Shared OkHttp-SSE streaming client supporting `Last-Event-ID` resume, short-lived
 * `stream-ticket` authentication, pure-memory `run.activity` Global SSE frames, and
 * non-dropping backpressure protection for both Global (`/v1/events/stream`) and Session
 * (`/v1/sessions/{sid}/stream`) channels.
 *
 * Backpressure invariant:
 * - Fuses `Channel.UNLIMITED` into `callbackFlow` so persistent `seq` delta events,
 *   `resync_required` directives, and streaming token chunks are NEVER silently dropped
 *   by Kotlin's default 64-element `callbackFlow` buffer.
 * - Caps queued in-flight non-terminal `run.activity` frames to [MAX_INFLIGHT_RUN_ACTIVITY]
 *   so bursts of pure-memory status heartbeats shed stale intermediate updates cleanly
 *   while always delivering terminal (`completed` / `failed` / `cancelled` / `interrupted`) frames.
 */
@Singleton
class SseStreamClient @Inject constructor(
    baseClient: OkHttpClient,
) {
    companion object {
        internal const val MAX_INFLIGHT_RUN_ACTIVITY = 32

        /**
         * Bounded SSE read timeout exceeding `ello-server`'s 15-second `: ping` heartbeat
         * (`server/biz/handler/realtime/sse_stream.go` and `server/biz/service/session/sse`) so
         * transient packet loss tolerates two missed pings while half-open TCP sockets break
         * deterministically within 45 seconds.
         */
        internal const val SSE_READ_TIMEOUT_SECONDS = 45L
    }

    private val sseClient: OkHttpClient = baseClient.newBuilder()
        .readTimeout(SSE_READ_TIMEOUT_SECONDS, TimeUnit.SECONDS)
        .retryOnConnectionFailure(false)
        .build()

    internal val readTimeoutMillis: Long
        get() = sseClient.readTimeoutMillis.toLong()

    fun openGlobalStream(
        host: HostProfile,
        ticket: String,
        lastEventId: Long,
    ): Flow<SseStreamMessage> {
        val safeEndpoint = EndpointSecurityValidator.validateAndNormalize(host.endpoint)
        val url = "$safeEndpoint/v1/events/stream".toHttpUrl().newBuilder()
            .addQueryParameter("ticket", ticket)
            .apply {
                if (lastEventId > 0L) {
                    addQueryParameter("after", lastEventId.toString())
                }
            }
            .build()
        return openStream(url.toString(), lastEventId)
    }

    fun openSessionStream(
        host: HostProfile,
        sessionId: String,
        ticket: String,
        lastEventId: Long,
    ): Flow<SseStreamMessage> {
        val safeEndpoint = EndpointSecurityValidator.validateAndNormalize(host.endpoint)
        val url = safeEndpoint.toHttpUrl().newBuilder()
            .addPathSegment("v1")
            .addPathSegment("sessions")
            .addPathSegment(sessionId)
            .addPathSegment("stream")
            .addQueryParameter("ticket", ticket)
            .apply {
                if (lastEventId > 0L) {
                    addQueryParameter("last_event_id", lastEventId.toString())
                }
            }
            .build()
        return openStream(url.toString(), lastEventId)
    }

    private fun openStream(url: String, lastEventId: Long): Flow<SseStreamMessage> {
        val queuedNonTerminalRunActivities = AtomicInteger(0)

        return callbackFlow {
            val reqBuilder = Request.Builder()
                .url(url)
                .header("Accept", "text/event-stream")
                .header("Cache-Control", "no-cache")
            if (lastEventId > 0L) {
                reqBuilder.header("Last-Event-ID", lastEventId.toString())
            }

            val listener = object : EventSourceListener() {
                override fun onOpen(eventSource: EventSource, response: Response) {
                    trySend(SseStreamMessage.Opened)
                }

                override fun onEvent(
                    eventSource: EventSource,
                    id: String?,
                    type: String?,
                    data: String,
                ) {
                    val event = SseStreamMessage.Event(id = id, type = type, data = data)
                    if (event.isRunActivity) {
                        val isTerminal = data.contains("\"completed\"") ||
                            data.contains("\"failed\"") ||
                            data.contains("\"cancelled\"") ||
                            data.contains("\"interrupted\"")
                        if (!isTerminal) {
                            val inflight = queuedNonTerminalRunActivities.get()
                            if (inflight >= MAX_INFLIGHT_RUN_ACTIVITY) {
                                // Shed stale pure-memory activity heartbeat under consumer backpressure.
                                return
                            }
                            queuedNonTerminalRunActivities.incrementAndGet()
                        }
                    }
                    val result = trySend(event)
                    if (result.isFailure && event.isRunActivity) {
                        queuedNonTerminalRunActivities.updateAndGet { count -> (count - 1).coerceAtLeast(0) }
                    }
                }

                override fun onClosed(eventSource: EventSource) {
                    trySend(SseStreamMessage.Closed(httpStatusCode = null, cause = null))
                    close()
                }

                override fun onFailure(
                    eventSource: EventSource,
                    t: Throwable?,
                    response: Response?,
                ) {
                    trySend(SseStreamMessage.Closed(httpStatusCode = response?.code, cause = t))
                    close()
                }
            }

            val factory = EventSources.createFactory(sseClient)
            val source = factory.newEventSource(reqBuilder.build(), listener)
            awaitClose {
                source.cancel()
            }
        }
            .buffer(Channel.UNLIMITED)
            .onEach { frame ->
                if (frame is SseStreamMessage.Event && frame.isRunActivity) {
                    val isTerminal = frame.data.contains("\"completed\"") ||
                        frame.data.contains("\"failed\"") ||
                        frame.data.contains("\"cancelled\"") ||
                        frame.data.contains("\"interrupted\"")
                    if (!isTerminal) {
                        queuedNonTerminalRunActivities.updateAndGet { count -> (count - 1).coerceAtLeast(0) }
                    }
                }
            }
    }
}
