package realtime

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/sse"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SSECommentWriter is the minimal SSE writer interface required by the
// heartbeat loop; Hertz's *sse.Writer satisfies it directly.
type SSECommentWriter interface {
	WriteComment(comment string) error
}

// ServeGlobalSSE streams GlobalEventBus delta events, resync_required frames,
// and 15s ": ping\n\n" heartbeats over Hertz pkg/protocol/sse.
func (h *Hub) ServeGlobalSSE(ctx context.Context, c *app.RequestContext, lastEventID string, deviceID string, onClose func()) {
	clientKind := string(c.QueryArgs().Peek("client"))
	h.ServeGlobalSSEWithClient(ctx, c, lastEventID, deviceID, clientKind, onClose)
}

// ServeGlobalSSEWithClient streams GlobalEventBus events while tagging the
// subscription with clientKind (e.g. "gui" for desktop/UI clients so
// ActiveGUISubscriberCount distinguishes GUI windows from headless CLI watchers).
func (h *Hub) ServeGlobalSSEWithClient(ctx context.Context, c *app.RequestContext, lastEventID, deviceID, clientKind string, onClose func()) {
	streamID := string(c.QueryArgs().Peek("stream_id"))
	if streamID == "" {
		streamID = "gsse_" + strconv.FormatUint(h.streamSeq.Add(1), 10)
	}

	c.Response.Header.Set("Content-Type", "text/event-stream; charset=utf-8")
	c.Response.Header.Set("Cache-Control", "no-cache")
	c.Response.Header.Set("X-Accel-Buffering", "no")
	c.Response.Header.Set("Connection", "keep-alive")
	c.SetStatusCode(http.StatusOK)

	streamCtx, cancel := context.WithCancel(ctx)
	entry := h.registerStream(streamID, deviceID, cancel)
	sub := h.bus.SubscribeWithClient(lastEventID, deviceID, clientKind)
	writer := sse.NewWriter(c)

	// Flush HTTP 200 OK headers and an initial ":connected\n" comment frame
	// immediately after subscribing so idle streams never block until the first
	// 15s heartbeat while guaranteeing subscription happens-before client onOpen.
	if err := writer.WriteComment("connected"); err != nil {
		sub.Close("write_error")
		h.finishStream(entry)
		if onClose != nil {
			onClose()
		}
		c.SetConnectionClose()
		return
	}

	workerDone := make(chan struct{})
	gopool.CtxGo(streamCtx, func() {
		defer close(workerDone)
		defer sub.Close("stream_closed")
		defer h.finishStream(entry)
		if onClose != nil {
			defer onClose()
		}
		h.RunGlobalSSELoop(streamCtx, writer, sub)
	})
	<-workerDone
	c.SetConnectionClose()
}

// RunGlobalSSELoop drains backlog frames, delivers live bus events, and emits
// periodic ": ping\n\n" comments at the Hub's heartbeat interval until ctx or
// sub closes or writer returns an error.
func (h *Hub) RunGlobalSSELoop(ctx context.Context, writer SSEEventWriter, sub *GlobalSubscription) {
	if !drainSubscriptionBacklog(writer, sub) {
		return
	}

	ticker := time.NewTicker(h.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			h.drainRemainingFrames(writer, sub)
			return
		case frame := <-sub.Events():
			if !deliverLiveFrame(writer, sub, frame) {
				return
			}
		case <-ticker.C:
			if err := writer.WriteComment("ping"); err != nil {
				return
			}
		}
	}
}

func drainSubscriptionBacklog(writer SSEEventWriter, sub *GlobalSubscription) bool {
	for {
		frame, ok := sub.NextBacklog()
		if !ok {
			return true
		}
		if err := writeGlobalStreamFrame(writer, frame); err != nil {
			return false
		}
	}
}

func deliverLiveFrame(writer SSEEventWriter, sub *GlobalSubscription, frame GlobalStreamFrame) bool {
	if frame.Delta != nil {
		if frame.Delta.Seq <= sub.lastSeq {
			return true
		}
		sub.lastSeq = frame.Delta.Seq
	}
	return writeGlobalStreamFrame(writer, frame) == nil
}

func (h *Hub) drainRemainingFrames(writer SSEEventWriter, sub *GlobalSubscription) {
	for {
		select {
		case frame := <-sub.Events():
			if frame.Resync != nil {
				_ = writeGlobalStreamFrame(writer, frame)
				return
			}
		default:
			return
		}
	}
}

// RunSSEHeartbeatLoop emits periodic ": ping" comments at the Hub's configured
// heartbeat interval until ctx is cancelled or writer returns an error.
func (h *Hub) RunSSEHeartbeatLoop(ctx context.Context, writer SSECommentWriter) {
	ticker := time.NewTicker(h.heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := writer.WriteComment("ping"); err != nil {
				return
			}
		}
	}
}

// registerStream indexes an active Global SSE stream by (deviceID, streamID).
// Scoping the key by deviceID prevents one paired device from hijacking or
// displacing another device's stream that chooses the same ?stream_id= value,
// while still allowing the same device to supersede its own previous stream.
func (h *Hub) registerStream(streamID, deviceID string, cancel context.CancelFunc) *streamEntry {
	key := streamKey{deviceID: deviceID, streamID: streamID}
	entry := &streamEntry{
		key:      key,
		deviceID: deviceID,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	h.mu.Lock()
	prev := h.streams[key]
	h.streams[key] = entry
	h.mu.Unlock()
	if prev != nil {
		prev.cancel()
	}
	return entry
}

func (h *Hub) finishStream(entry *streamEntry) {
	entry.cancel()
	h.mu.Lock()
	if h.streams[entry.key] == entry {
		delete(h.streams, entry.key)
	}
	h.mu.Unlock()
	close(entry.done)
}

// CancelHandler exposes an explicit POST /cancel endpoint so clients (or
// Windows reconnect flows) can immediately cancel their own in-flight stream
// context. Paired devices may cancel only streams registered under their own
// authenticated deviceID.
func (h *Hub) CancelHandler() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		streamID := string(c.QueryArgs().Peek("stream_id"))
		if streamID == "" {
			streamID = "default"
		}
		deviceID := ""
		if p, ok := middleware.PrincipalFromContext(ctx); ok && p != nil {
			deviceID = p.DeviceID
		}
		if err := h.CancelDeviceStream(deviceID, streamID); err != nil {
			pack.ErrorContext(ctx, c, errno.NotFound.
				WithMessage(err.Error()).
				WithDetails(map[string]string{"entity": "stream", "stream_id": streamID}).
				WithDiagnosis(errno.CategoryValidation, errno.StageStreamBus, "stream_not_found"))
			return
		}
		pack.OK(c, cancelStreamResponse{Cancelled: true, StreamID: streamID})
	}
}

// CancelStream cancels the active local-admin SSE stream (deviceID == "")
// identified by streamID.
func (h *Hub) CancelStream(streamID string) error {
	return h.CancelDeviceStream("", streamID)
}

// CancelDeviceStream cancels the active SSE stream scoped to (deviceID, streamID).
func (h *Hub) CancelDeviceStream(deviceID, streamID string) error {
	key := streamKey{deviceID: deviceID, streamID: streamID}
	h.mu.Lock()
	entry, ok := h.streams[key]
	h.mu.Unlock()
	if !ok || entry == nil {
		return errors.New("active stream not found")
	}
	entry.cancel()
	return nil
}

// CancelAllStreams cancels every currently tracked active SSE stream so
// graceful server shutdown completes without waiting on open streams.
func (h *Hub) CancelAllStreams() {
	h.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(h.streams))
	for _, entry := range h.streams {
		cancels = append(cancels, entry.cancel)
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	h.bus.Close()
}

// ActiveStreamCount returns the number of currently tracked active SSE streams.
func (h *Hub) ActiveStreamCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams)
}

// WaitStreamExited blocks until the active local-admin stream for streamID
// exits or ctx expires.
func (h *Hub) WaitStreamExited(ctx context.Context, streamID string) error {
	return h.WaitDeviceStreamExited(ctx, "", streamID)
}

// WaitDeviceStreamExited blocks until the active stream for (deviceID, streamID)
// exits or ctx expires. If no matching stream is active, it returns nil.
func (h *Hub) WaitDeviceStreamExited(ctx context.Context, deviceID, streamID string) error {
	key := streamKey{deviceID: deviceID, streamID: streamID}
	h.mu.Lock()
	entry, ok := h.streams[key]
	h.mu.Unlock()
	if !ok || entry == nil {
		return nil
	}
	select {
	case <-entry.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
