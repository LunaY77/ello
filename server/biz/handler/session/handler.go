// Package session implements thin Hertz HTTP handlers for the 26 public
// Session control-plane routes and GET /v1/usage, including the native Hertz
// pkg/protocol/sse Session SSE gateway (512-frame replay, Last-Event-ID /
// resync_required, 15s ": ping\n\n" heartbeats) and defense-in-depth Session
// Visuals headers.
package session

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"

	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Handler wires the 26 Session routes and GET /v1/usage to biz/service/session
// via explicit constructor injection.
type Handler struct {
	svc *sessionsvc.Service

	streamSeq atomic.Uint64
	streamMu  sync.Mutex
	streams   map[uint64]context.CancelFunc
	streamWG  sync.WaitGroup
}

// NewHandler constructs a thin Session HTTP handler.
func NewHandler(svc *sessionsvc.Service) *Handler {
	return &Handler{
		svc:     svc,
		streams: make(map[uint64]context.CancelFunc),
	}
}

// CancelAllStreams cancels all live Session SSE streams and waits for their
// writer goroutines to exit cleanly (or until ctx expires).
func (h *Handler) CancelAllStreams(ctx context.Context) {
	if h == nil {
		return
	}
	h.streamMu.Lock()
	active := make([]context.CancelFunc, 0, len(h.streams))
	for _, cancel := range h.streams {
		active = append(active, cancel)
	}
	h.streamMu.Unlock()

	for _, cancel := range active {
		cancel()
	}

	done := make(chan struct{})
	gopool.CtxGo(context.WithoutCancel(ctx), func() {
		h.streamWG.Wait()
		close(done)
	})
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (h *Handler) registerStream(cancel context.CancelFunc) uint64 {
	id := h.streamSeq.Add(1)
	h.streamMu.Lock()
	h.streams[id] = cancel
	h.streamMu.Unlock()
	return id
}

func (h *Handler) unregisterStream(id uint64) {
	h.streamMu.Lock()
	delete(h.streams, id)
	h.streamMu.Unlock()
}

func boundedInt(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	v := int(*raw)
	if v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func optField[T any](fields pack.FieldSet, key string, val *T) sessionsvc.OptionalField[T] {
	if !fields.Has(key) {
		return sessionsvc.OptionalField[T]{}
	}
	return sessionsvc.OptionalField[T]{Set: true, Value: val}
}

func intPtrFromInt32(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func toServiceSegments(in []*sessionmodel.MessageSegmentInput) []sessionsvc.MessageSegment {
	if len(in) == 0 {
		return nil
	}
	out := make([]sessionsvc.MessageSegment, 0, len(in))
	for _, seg := range in {
		if seg == nil {
			out = append(out, sessionsvc.MessageSegment{})
			continue
		}
		out = append(out, sessionsvc.MessageSegment{
			Type:         seg.GetType(),
			Text:         seg.GetText(),
			BotID:        seg.BotId,
			Name:         seg.Name,
			Path:         seg.GetPath(),
			ProjectID:    seg.ProjectId,
			StartLine:    intPtrFromInt32(seg.StartLine),
			EndLine:      intPtrFromInt32(seg.EndLine),
			SessionID:    seg.GetSessionId(),
			NodeID:       seg.NodeId,
			Title:        seg.Title,
			Args:         seg.GetArgs(),
			Source:       seg.Source,
			Index:        int(seg.GetIndex()),
			AttachmentID: seg.GetAttachmentId(),
		})
	}
	return out
}
