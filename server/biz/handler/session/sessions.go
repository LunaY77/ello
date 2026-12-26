package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/LunaY77/ello/server/biz/middleware"
	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
	"github.com/LunaY77/ello/server/biz/pack"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListSessions handles GET /v1/sessions.
func (h *Handler) ListSessions(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ListSessionsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ListSessions(ctx, sessionsvc.ListRequest{
		BotID:              req.GetBotId(),
		OriginBotID:        req.GetOriginBotId(),
		ParentSessionID:    strings.TrimSpace(req.GetParentSessionId()),
		OriginAutomationID: strings.TrimSpace(req.GetOriginAutomationId()),
		ProjectID:          req.GetProjectId(),
		WorktreeID:         req.GetWorktreeId(),
		SessionKind:        sessionsvc.Kind(strings.TrimSpace(req.GetSessionKind())),
		IncludeEphemeral:   req.GetIncludeEphemeral(),
		IncludeArchived:    req.GetIncludeArchived(),
		IncludeHome:        req.IncludeHome,
		UnreadOnly:         req.GetUnreadOnly(),
		Live:               req.Live,
		Query:              req.GetQ(),
		Cursor:             req.GetCursor(),
		Limit:              limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateSession handles POST /v1/sessions (HTTP 201 Created).
func (h *Handler) CreateSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.CreateSessionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("bot_id") || strings.TrimSpace(req.GetBotId()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("bot_id is required."))
		return
	}
	rawKind := strings.TrimSpace(req.GetSessionKind())
	if rawKind != "" && !isValidSessionKind(sessionsvc.Kind(rawKind)) {
		pack.Error(c, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid session_kind %q (allowed: home, project, btw, delegation, automation).", rawKind),
		).WithDetails(map[string]string{
			"field":        "session_kind",
			"session_kind": rawKind,
			"allowed":      "home,project,btw,delegation,automation",
		}))
		return
	}
	var harnessPtr *sse.HarnessID
	if req.HarnessId != nil {
		hid := sse.HarnessID(*req.HarnessId)
		harnessPtr = &hid
	}
	svcReq := sessionsvc.CreateRequest{
		BotID:                  req.GetBotId(),
		SessionKind:            sessionsvc.Kind(rawKind),
		ProjectID:              req.ProjectId,
		WorktreeID:             req.WorktreeId,
		HarnessID:              harnessPtr,
		Title:                  req.GetTitle(),
		Ephemeral:              req.Ephemeral,
		ModelOverride:          req.ModelOverride,
		EffortOverride:         req.EffortOverride,
		FastOverride:           req.FastOverride,
		PermissionModeOverride: req.PermissionModeOverride,
		ComputerTargetOverride: req.ComputerTargetOverride,
	}
	resp, err := h.svc.CreateSession(ctx, svcReq, strings.TrimSpace(req.GetIdempotencyKey()))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// GetSession handles GET /v1/sessions/:sid.
func (h *Handler) GetSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.GetSessionRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	sid := strings.TrimSpace(req.GetSid())
	if principal, ok := middleware.PrincipalFromRequest(c); ok && principal != nil && principal.IsAgentRun() {
		scope := principal.AgentScope
		if scope == nil {
			scope, _ = middleware.AgentScopeFromRequest(ctx, c)
		}
		if scope == nil || strings.TrimSpace(scope.SessionID) == "" || sid != strings.TrimSpace(scope.SessionID) {
			pack.Error(c, errno.AuthForbidden.WithMessage("Agent run callers may only read their own session."))
			return
		}
	}
	resp, err := h.svc.GetSession(ctx, sid)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListSessionDelegations handles GET /v1/sessions/:sid/delegations.
func (h *Handler) ListSessionDelegations(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ListSessionDelegationsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	sid := strings.TrimSpace(req.GetSid())
	if principal, ok := middleware.PrincipalFromRequest(c); ok && principal != nil && principal.IsAgentRun() {
		scope := principal.AgentScope
		if scope == nil {
			scope, _ = middleware.AgentScopeFromRequest(ctx, c)
		}
		if scope == nil || strings.TrimSpace(scope.SessionID) == "" {
			pack.Error(c, errno.AuthForbidden.WithMessage("Agent run scope is required to list delegations."))
			return
		}
		allowed, err := h.svc.IsSessionOrDescendant(ctx, scope.SessionID, sid)
		if err != nil {
			pack.Error(c, err)
			return
		}
		if !allowed {
			pack.Error(c, errno.AuthForbidden.WithMessage("Agent run callers may only list delegations for their own session or descendant sessions."))
			return
		}
	}
	resp, err := h.svc.ListSessionDelegations(ctx, sid)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PatchSession handles PATCH /v1/sessions/:sid.
func (h *Handler) PatchSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.PatchSessionRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("expected_revision") || req.GetExpectedRevision() < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision >= 1 is required."))
		return
	}
	svcReq := sessionsvc.PatchRequest{
		ExpectedRevision:       req.GetExpectedRevision(),
		Title:                  optField(fields, "title", req.Title),
		ProjectID:              optField(fields, "project_id", req.ProjectId),
		WorktreeID:             optField(fields, "worktree_id", req.WorktreeId),
		Pinned:                 optField(fields, "pinned", req.Pinned),
		Muted:                  optField(fields, "muted", req.Muted),
		Archived:               optField(fields, "archived", req.Archived),
		MarkReadSeq:            optField(fields, "mark_read_seq", req.MarkReadSeq),
		ModelOverride:          optField(fields, "model_override", req.ModelOverride),
		EffortOverride:         optField(fields, "effort_override", req.EffortOverride),
		FastOverride:           optField(fields, "fast_override", req.FastOverride),
		PermissionModeOverride: optField(fields, "permission_mode_override", req.PermissionModeOverride),
		ComputerTargetOverride: optField(fields, "computer_target_override", req.ComputerTargetOverride),
	}
	resp, err := h.svc.PatchSession(ctx, req.GetSid(), svcReq)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteSession handles DELETE /v1/sessions/:sid (HTTP 204).
func (h *Handler) DeleteSession(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.DeleteSessionRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.svc.DeleteSession(ctx, req.GetSid()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ListSessionRecords handles GET /v1/sessions/:sid/records.
func (h *Handler) ListSessionRecords(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ListSessionRecordsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.AfterSeq != nil && *req.AfterSeq < 0 {
		pack.Error(c, errno.ValidationError.WithMessage("after_seq must be an integer >= 0."))
		return
	}
	if req.BeforeSeq != nil && *req.BeforeSeq < 0 {
		pack.Error(c, errno.ValidationError.WithMessage("before_seq must be an integer >= 0."))
		return
	}
	if req.AroundSeq != nil {
		if *req.AroundSeq < 0 {
			pack.Error(c, errno.ValidationError.WithMessage("around_seq must be an integer >= 0."))
			return
		}
		if req.AfterSeq != nil || req.BeforeSeq != nil || strings.TrimSpace(req.GetCursor()) != "" {
			pack.Error(c, errno.ValidationError.WithMessage("around_seq cannot be combined with after_seq, before_seq, or cursor."))
			return
		}
	}
	var beforeLimitPtr *int
	if req.BeforeLimit != nil {
		v := int(*req.BeforeLimit)
		if v < 0 || v > 200 {
			pack.Error(c, errno.ValidationError.WithMessage("before_limit must be between 0 and 200."))
			return
		}
		beforeLimitPtr = &v
	}
	var afterLimitPtr *int
	if req.AfterLimit != nil {
		v := int(*req.AfterLimit)
		if v < 0 || v > 200 {
			pack.Error(c, errno.ValidationError.WithMessage("after_limit must be between 0 and 200."))
			return
		}
		afterLimitPtr = &v
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	branch := sessionsvc.RecordBranchMode(strings.TrimSpace(req.GetBranch()))
	if branch == "" {
		branch = sessionsvc.RecordBranchActive
	}
	if branch != sessionsvc.RecordBranchActive && branch != sessionsvc.RecordBranchAll {
		pack.Error(c, errno.ValidationError.WithMessage("branch must be 'active' or 'all'."))
		return
	}
	resp, err := h.svc.ListRecords(ctx, req.GetSid(), sessionsvc.RecordsRequest{
		AfterSeq:    req.AfterSeq,
		BeforeSeq:   req.BeforeSeq,
		AroundSeq:   req.AroundSeq,
		BeforeLimit: beforeLimitPtr,
		AfterLimit:  afterLimitPtr,
		Cursor:      req.GetCursor(),
		Limit:       limit,
		Branch:      branch,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// SendSessionMessage handles POST /v1/sessions/:sid/messages (HTTP 202 Accepted).
func (h *Handler) SendSessionMessage(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.SendSessionMessageRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	parts, err := toServiceParts(req.GetParts())
	if err != nil {
		pack.Error(c, err)
		return
	}
	svcReq := sessionsvc.MessageIngressRequest{
		Parts:         parts,
		Segments:      toServiceSegments(req.GetSegments()),
		DeliveryMode:  scheduler.DeliveryMode(req.GetDeliveryMode()),
		ReplyToNodeID: req.ReplyToNodeId,
	}
	resp, err := h.svc.SendMessage(ctx, req.GetSid(), svcReq, strings.TrimSpace(req.GetIdempotencyKey()))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.JSON(c, consts.StatusAccepted, resp)
}

// ListSessionQueue handles GET /v1/sessions/:sid/queue.
func (h *Handler) ListSessionQueue(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.ListSessionQueueRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ListQueue(ctx, req.GetSid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PatchSessionQueueItem handles PATCH /v1/sessions/:sid/queue/:qid.
func (h *Handler) PatchSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.PatchSessionQueueItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	parts, err := toServiceParts(req.GetParts())
	if err != nil {
		pack.Error(c, err)
		return
	}
	svcReq := sessionsvc.QueueItemPatchRequest{
		Parts:    parts,
		Segments: toServiceSegments(req.GetSegments()),
	}
	if req.DeliveryMode != nil {
		dm := scheduler.DeliveryMode(*req.DeliveryMode)
		svcReq.DeliveryMode = &dm
	}
	resp, err := h.svc.PatchQueueItem(ctx, req.GetSid(), req.GetQid(), svcReq)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteSessionQueueItem handles DELETE /v1/sessions/:sid/queue/:qid (HTTP 204).
func (h *Handler) DeleteSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.DeleteSessionQueueItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.svc.DeleteQueueItem(ctx, req.GetSid(), req.GetQid()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// PromoteSessionQueueItem handles POST /v1/sessions/:sid/queue/:qid/promote.
// It accepts optional `?interrupt=true|false` query parameter with or without a
// request body, returning honest promote outcome metadata alongside the queue item view.
func (h *Handler) PromoteSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.PromoteSessionQueueItemRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	interrupt, err := parseOptionalInterruptQuery(c)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.PromoteQueueItemWithOptions(ctx, req.GetSid(), req.GetQid(), scheduler.PromoteQueueOptions{
		Interrupt: interrupt,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func isValidSessionKind(kind sessionsvc.Kind) bool {
	switch kind {
	case sessionsvc.KindHome,
		sessionsvc.KindProject,
		sessionsvc.KindBtw,
		sessionsvc.KindDelegation,
		sessionsvc.KindAutomation:
		return true
	default:
		return false
	}
}

func parseOptionalInterruptQuery(c *app.RequestContext) (bool, error) {
	raw := strings.TrimSpace(c.Query("interrupt"))
	if raw == "" {
		return false, nil
	}
	switch strings.ToLower(raw) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, errno.ValidationError.WithMessage("interrupt query parameter must be true or false.")
	}
}

func toServiceParts(parts []*structpb.Struct) ([]json.RawMessage, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]json.RawMessage, 0, len(parts))
	for _, p := range parts {
		if p == nil {
			out = append(out, json.RawMessage("null"))
			continue
		}
		raw, err := p.MarshalJSON()
		if err != nil {
			return nil, errno.InvalidRequest.WithMessage("invalid structured part payload")
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, nil
}
