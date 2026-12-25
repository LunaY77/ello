package orchestrate

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/orchestratebridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalCreateEventWait handles POST /internal/v1/waits.
func (h *Handler) InternalCreateEventWait(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.eventWaits == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "EVENT_WAIT_PORT_UNAVAILABLE", "Event wait service is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalCreateEventWaitRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var (
		timeout  time.Duration
		deadline *time.Time
	)
	if req.TimeoutSeconds != nil {
		if *req.TimeoutSeconds <= 0 || *req.TimeoutSeconds > 7*86400 {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("timeout_seconds must be > 0 and <= 604800."))
			return
		}
		timeout = time.Duration(*req.TimeoutSeconds * float64(time.Second))
	}
	if req.DeadlineAt != nil && strings.TrimSpace(*req.DeadlineAt) != "" {
		raw := strings.TrimSpace(*req.DeadlineAt)
		parsed, pErr := time.Parse(time.RFC3339Nano, raw)
		if pErr != nil {
			parsed, pErr = time.Parse(time.RFC3339, raw)
		}
		if pErr != nil {
			h.writeInternalDomainError(ctx, c, errno.ValidationError.WithMessage("deadline_at must be a valid ISO-8601 timestamp."))
			return
		}
		utc := parsed.UTC()
		deadline = &utc
	}
	tp, ts := extractTraceHeaders(c, nil, nil)
	view, err := h.eventWaits.Create(ctx, eventwait.CreateInput{
		TargetBotID:     scope.BotID,
		TargetSessionID: scope.SessionID,
		WorkItemID:      req.WorkItemId,
		WaitKind:        eventwait.WaitKind(strings.TrimSpace(req.GetWaitKind())),
		MatchRefID:      strings.TrimSpace(req.GetMatchRefId()),
		Timeout:         timeout,
		DeadlineAt:      deadline,
		PromptNote:      strings.TrimSpace(req.GetPromptNote()),
		Traceparent:     derefTrimmed(tp),
		Tracestate:      derefTrimmed(ts),
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalEventWaitResponse{OK: true, Wait: *view})
}

// InternalListEventWaits handles GET /internal/v1/waits.
func (h *Handler) InternalListEventWaits(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.eventWaits == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "EVENT_WAIT_PORT_UNAVAILABLE", "Event wait service is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalListEventWaitsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit, 50, 200)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	var kindPtr *eventwait.WaitKind
	if req.WaitKind != nil && strings.TrimSpace(*req.WaitKind) != "" {
		k := eventwait.WaitKind(strings.TrimSpace(*req.WaitKind))
		kindPtr = &k
	}
	var statePtr *eventwait.WaitState
	if req.State != nil && strings.TrimSpace(*req.State) != "" {
		st := eventwait.WaitState(strings.TrimSpace(*req.State))
		statePtr = &st
	}
	botID := scope.BotID
	items, err := h.eventWaits.List(ctx, eventwait.ListInput{
		TargetBotID: &botID,
		WorkItemID:  req.WorkItemId,
		WaitKind:    kindPtr,
		MatchRefID:  req.MatchRefId,
		State:       statePtr,
		Limit:       limit,
	})
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalEventWaitListResponse{OK: true, Items: items})
}

// InternalCancelEventWait handles POST /internal/v1/waits/:wait_id/cancel.
func (h *Handler) InternalCancelEventWait(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.eventWaits == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "EVENT_WAIT_PORT_UNAVAILABLE", "Event wait service is not configured.", false, nil)
		return
	}
	var req bridgemodel.InternalCancelEventWaitRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	view, err := h.eventWaits.Cancel(ctx, req.GetWaitId(), scope.BotID)
	if err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return
	}
	pack.OK(c, InternalEventWaitResponse{OK: true, Wait: *view})
}
