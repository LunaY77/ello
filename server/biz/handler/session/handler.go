// Package session implements thin Hertz HTTP handlers for the 26 public
// Session control-plane routes (HTTP-124..149) and GET /v1/usage (HTTP-158),
// including the native Hertz pkg/protocol/sse Session SSE gateway (512-frame
// replay, Last-Event-ID/resync_required, 15s ": ping\n\n" heartbeats) and
// defense-in-depth Session Visuals headers.
package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/mw"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const utf8JSONContentType = "application/json; charset=utf-8"

type activeStream struct {
	id     uint64
	cancel context.CancelFunc
}

// Handler wires the 26 Session routes + GET /v1/usage to biz/service/session.
type Handler struct {
	svc *sessionsvc.Service

	streamSeq atomic.Uint64
	streamMu  sync.Mutex
	streams   map[uint64]*activeStream
	streamWG  sync.WaitGroup
}

// NewHandler constructs a thin Session HTTP handler.
func NewHandler(svc *sessionsvc.Service) *Handler {
	return &Handler{
		svc:     svc,
		streams: make(map[uint64]*activeStream),
	}
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated package
// route functions in session_service.go.
func ConfigureDefault(h *Handler) {
	defaultHandlerMu.Lock()
	defaultHandler = h
	defaultHandlerMu.Unlock()
}

func currentHandler() *Handler {
	defaultHandlerMu.RLock()
	h := defaultHandler
	defaultHandlerMu.RUnlock()
	return h
}

// CancelAllStreams cancels all live Session SSE streams and waits for their
// writer goroutines to exit cleanly (or until ctx expires).
func (h *Handler) CancelAllStreams(ctx context.Context) {
	if h == nil {
		return
	}
	h.streamMu.Lock()
	active := make([]*activeStream, 0, len(h.streams))
	for _, s := range h.streams {
		active = append(active, s)
	}
	h.streamMu.Unlock()

	for _, s := range active {
		s.cancel()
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
	h.streams[id] = &activeStream{id: id, cancel: cancel}
	h.streamMu.Unlock()
	return id
}

func (h *Handler) unregisterStream(id uint64) {
	h.streamMu.Lock()
	delete(h.streams, id)
	h.streamMu.Unlock()
}

func (h *Handler) requireService(c *app.RequestContext) (*sessionsvc.Service, bool) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("SessionService is not configured."))
		return nil, false
	}
	return h.svc, true
}

func writeJSON(c *app.RequestContext, status int, payload any) {
	c.Response.Header.Set("Content-Type", utf8JSONContentType)
	c.JSON(status, payload)
}

func decodeStrictJSON(body []byte, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errno.ValidationError.WithMessage("Request JSON body is required.")
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return nil, errno.ValidationError.WithMessage("Invalid JSON request body.")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, errno.ValidationError.WithMessage(err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errno.ValidationError.WithMessage("Unexpected trailing tokens in JSON body.")
	}
	return rawMap, nil
}

func decodeOptionalStrictJSON(body []byte, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	return decodeStrictJSON(trimmed, dst)
}

func hasRawField(raw map[string]json.RawMessage, key string) bool {
	_, ok := raw[key]
	return ok
}

func parseBoolQuery(c *app.RequestContext, name string, defaultVal bool) (bool, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	return v, nil
}

func parseOptionalBoolQuery(c *app.RequestContext, name string) (*bool, error) {
	if !c.QueryArgs().Has(name) {
		return nil, nil
	}
	v, err := parseBoolQuery(c, name, false)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func parseIntQuery(c *app.RequestContext, name string, defaultVal, minVal, maxVal int) (int, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func parseOptionalInt64Query(c *app.RequestContext, name string, minVal int64) (*int64, error) {
	if !c.QueryArgs().Has(name) {
		return nil, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < minVal {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer >= %d.", name, minVal),
		)
	}
	return &v, nil
}

func optField[T any](raw map[string]json.RawMessage, key string, val *T) sessionsvc.OptionalField[T] {
	if !hasRawField(raw, key) {
		return sessionsvc.OptionalField[T]{}
	}
	return sessionsvc.OptionalField[T]{Set: true, Value: val}
}
