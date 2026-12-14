package ai.ello.android.core.network

import ai.ello.android.core.model.EndpointSecurityValidator
import ai.ello.android.core.model.HostProfile
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.callbackFlow
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.sse.EventSource
import okhttp3.sse.EventSourceListener
import okhttp3.sse.EventSources
import java.util.concurrent.TimeUnit
import javax.inject.Inject
import javax.inject.Singleton

/** Low-level SSE frame delivered from OkHttp `EventSources`. */
sealed class SseStreamMessage {
    data object Opened : SseStreamMessage()
    data class Event(
        val id: String?,
        val type: String?,
        val data: String,
    ) : SseStreamMessage()

    data class Closed(val httpStatusCode: Int?, val cause: Throwable?) : SseStreamMessage()
}

/**
 * Shared OkHttp-SSE streaming client supporting `Last-Event-ID` resume and short-lived
 * `stream-ticket` authentication for both Global (`/v1/events/stream`) and Session
 * (`/v1/sessions/{sid}/stream`) channels.
 */
@Singleton
class SseStreamClient @Inject constructor(
    baseClient: OkHttpClient,
) {
    private val sseClient: OkHttpClient = baseClient.newBuilder()
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .retryOnConnectionFailure(false)
        .build()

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
        val url = "$safeEndpoint/v1/sessions/$sessionId/stream".toHttpUrl().newBuilder()
            .addQueryParameter("ticket", ticket)
            .apply {
                if (lastEventId > 0L) {
                    addQueryParameter("last_event_id", lastEventId.toString())
                }
            }
            .build()
        return openStream(url.toString(), lastEventId)
    }

    private fun openStream(url: String, lastEventId: Long): Flow<SseStreamMessage> = callbackFlow {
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
                trySend(SseStreamMessage.Event(id = id, type = type, data = data))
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
    }.buffer(Channel.UNLIMITED)
}
