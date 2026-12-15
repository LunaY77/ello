package session

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListSessions handles GET /v1/sessions (HTTP-124).
func (h *Handler) ListSessions(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	incEphemeral, err := parseBoolQuery(c, "include_ephemeral", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	incArchived, err := parseBoolQuery(c, "include_archived", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	incHome, err := parseOptionalBoolQuery(c, "include_home")
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	unreadOnly, err := parseBoolQuery(c, "unread_only", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.ListSessions(ctx, sessionsvc.ListRequest{
		BotID:            string(c.QueryArgs().Peek("bot_id")),
		ProjectID:        string(c.QueryArgs().Peek("project_id")),
		WorktreeID:       string(c.QueryArgs().Peek("worktree_id")),
		SessionKind:      sessionsvc.Kind(strings.TrimSpace(string(c.QueryArgs().Peek("session_kind")))),
		IncludeEphemeral: incEphemeral,
		IncludeArchived:  incArchived,
		IncludeHome:      incHome,
		UnreadOnly:       unreadOnly,
		Query:            string(c.QueryArgs().Peek("q")),
		Cursor:           string(c.QueryArgs().Peek("cursor")),
		Limit:            limit,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateSession handles POST /v1/sessions (HTTP-125).
func (h *Handler) CreateSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.CreateRequest
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "bot_id") || strings.TrimSpace(body.BotID) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("bot_id is required."))
		return
	}
	idemKey := strings.TrimSpace(string(c.Request.Header.Peek("Idempotency-Key")))
	resp, err := svc.CreateSession(ctx, body, idemKey)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusCreated, resp)
}

// GetSession handles GET /v1/sessions/:sid (HTTP-127).
func (h *Handler) GetSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.GetSession(ctx, c.Param("sid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PatchSession handles PATCH /v1/sessions/:sid (HTTP-128).
func (h *Handler) PatchSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body struct {
		ExpectedRevision       int64   `json:"expected_revision"`
		Title                  *string `json:"title"`
		ProjectID              *string `json:"project_id"`
		WorktreeID             *string `json:"worktree_id"`
		Pinned                 *bool   `json:"pinned"`
		Muted                  *bool   `json:"muted"`
		Archived               *bool   `json:"archived"`
		MarkReadSeq            *int64  `json:"mark_read_seq"`
		ModelOverride          *string `json:"model_override"`
		EffortOverride         *string `json:"effort_override"`
		FastOverride           *bool   `json:"fast_override"`
		PermissionModeOverride *string `json:"permission_mode_override"`
		ComputerTargetOverride *string `json:"computer_target_override"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "expected_revision") || body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision >= 1 is required."))
		return
	}
	req := sessionsvc.PatchRequest{
		ExpectedRevision:       body.ExpectedRevision,
		Title:                  optField(raw, "title", body.Title),
		ProjectID:              optField(raw, "project_id", body.ProjectID),
		WorktreeID:             optField(raw, "worktree_id", body.WorktreeID),
		Pinned:                 optField(raw, "pinned", body.Pinned),
		Muted:                  optField(raw, "muted", body.Muted),
		Archived:               optField(raw, "archived", body.Archived),
		MarkReadSeq:            optField(raw, "mark_read_seq", body.MarkReadSeq),
		ModelOverride:          optField(raw, "model_override", body.ModelOverride),
		EffortOverride:         optField(raw, "effort_override", body.EffortOverride),
		FastOverride:           optField(raw, "fast_override", body.FastOverride),
		PermissionModeOverride: optField(raw, "permission_mode_override", body.PermissionModeOverride),
		ComputerTargetOverride: optField(raw, "computer_target_override", body.ComputerTargetOverride),
	}
	resp, err := svc.PatchSession(ctx, c.Param("sid"), req)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteSession handles DELETE /v1/sessions/:sid (HTTP-126).
func (h *Handler) DeleteSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	if err := svc.DeleteSession(ctx, c.Param("sid")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(consts.StatusNoContent)
}

// ListSessionRecords handles GET /v1/sessions/:sid/records (HTTP-141).
func (h *Handler) ListSessionRecords(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	afterSeq, err := parseOptionalInt64Query(c, "after_seq", 0)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	beforeSeq, err := parseOptionalInt64Query(c, "before_seq", 0)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	branch := sessionsvc.RecordBranchMode(strings.TrimSpace(string(c.QueryArgs().Peek("branch"))))
	if branch == "" {
		branch = sessionsvc.RecordBranchActive
	}
	if branch != sessionsvc.RecordBranchActive && branch != sessionsvc.RecordBranchAll {
		mw.WriteError(c, errno.ValidationError.WithMessage("branch must be 'active' or 'all'."))
		return
	}
	resp, err := svc.ListRecords(ctx, c.Param("sid"), sessionsvc.RecordsRequest{
		AfterSeq:  afterSeq,
		BeforeSeq: beforeSeq,
		Cursor:    string(c.QueryArgs().Peek("cursor")),
		Limit:     limit,
		Branch:    branch,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// SendSessionMessage handles POST /v1/sessions/:sid/messages (HTTP-135).
func (h *Handler) SendSessionMessage(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.MessageIngressRequest
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	idemKey := strings.TrimSpace(string(c.Request.Header.Peek("Idempotency-Key")))
	resp, err := svc.SendMessage(ctx, c.Param("sid"), body, idemKey)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusAccepted, resp)
}

// ListSessionQueue handles GET /v1/sessions/:sid/queue (HTTP-137).
func (h *Handler) ListSessionQueue(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.ListQueue(ctx, c.Param("sid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PatchSessionQueueItem handles PATCH /v1/sessions/:sid/queue/:qid (HTTP-139).
func (h *Handler) PatchSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.QueueItemPatchRequest
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.PatchQueueItem(ctx, c.Param("sid"), c.Param("qid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteSessionQueueItem handles DELETE /v1/sessions/:sid/queue/:qid (HTTP-138).
func (h *Handler) DeleteSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	if err := svc.DeleteQueueItem(ctx, c.Param("sid"), c.Param("qid")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(consts.StatusNoContent)
}

// PromoteSessionQueueItem handles POST /v1/sessions/:sid/queue/:qid/promote (HTTP-140).
func (h *Handler) PromoteSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.PromoteQueueItem(ctx, c.Param("sid"), c.Param("qid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// StopSession handles POST /v1/sessions/:sid/stop (HTTP-146).
func (h *Handler) StopSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.StopSession(ctx, c.Param("sid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CancelSession handles POST /v1/sessions/:sid/cancel (HTTP-131).
func (h *Handler) CancelSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.CancelSession(ctx, c.Param("sid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ResumeSession handles POST /v1/sessions/:sid/resume (HTTP-143).
func (h *Handler) ResumeSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.ResumeSessionRequest
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.ResumeSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusAccepted, resp)
}

// CompactSession handles POST /v1/sessions/:sid/compact (HTTP-132).
func (h *Handler) CompactSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.CompactSessionRequest
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.CompactSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RewindSession handles POST /v1/sessions/:sid/rewind (HTTP-144).
func (h *Handler) RewindSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.RewindRequest
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "before_node_id") || strings.TrimSpace(body.BeforeNodeID) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("before_node_id is required."))
		return
	}
	resp, err := svc.RewindSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RestoreSession handles POST /v1/sessions/:sid/restore (HTTP-142).
func (h *Handler) RestoreSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.RestoreRequest
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "rewind_id") || strings.TrimSpace(body.RewindID) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("rewind_id is required."))
		return
	}
	resp, err := svc.RestoreSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ForkSession handles POST /v1/sessions/:sid/fork (HTTP-133).
func (h *Handler) ForkSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.ForkRequest
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.ForkSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusCreated, resp)
}

// ListSessionBranches handles GET /v1/sessions/:sid/branches (HTTP-130).
func (h *Handler) ListSessionBranches(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	resp, err := svc.ListBranches(ctx, c.Param("sid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PromoteSession handles POST /v1/sessions/:sid/promote (HTTP-136).
func (h *Handler) PromoteSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.PromoteSessionRequest
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.PromoteSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// MergeSideChat handles POST /v1/sessions/:sid/side-chats/:side_id/merge (HTTP-145).
func (h *Handler) MergeSideChat(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.MergeSideChatRequest
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := svc.MergeSideChat(ctx, c.Param("sid"), c.Param("side_id"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// HandoverSession handles POST /v1/sessions/:sid/handover (HTTP-134).
func (h *Handler) HandoverSession(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.HandoverRequest
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "target_bot_id") || strings.TrimSpace(body.TargetBotID) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("target_bot_id is required."))
		return
	}
	resp, err := svc.HandoverSession(ctx, c.Param("sid"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ResolveBotOffer handles POST /v1/sessions/:sid/bot-offers/:offer_id (HTTP-129).
func (h *Handler) ResolveBotOffer(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	var body sessionsvc.ResolveBotOfferRequest
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "status") || strings.TrimSpace(string(body.Status)) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("status is required."))
		return
	}
	resp, err := svc.ResolveBotOffer(ctx, c.Param("sid"), c.Param("offer_id"), body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetUsage handles GET /v1/usage (HTTP-158).
func (h *Handler) GetUsage(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireService(c)
	if !ok {
		return
	}
	rawWindow := strings.TrimSpace(string(c.QueryArgs().Peek("window")))
	window := sessionsvc.UsageWindow30d
	if rawWindow != "" {
		window = sessionsvc.UsageWindow(rawWindow)
		switch window {
		case sessionsvc.UsageWindow24h, sessionsvc.UsageWindow7d, sessionsvc.UsageWindow30d, sessionsvc.UsageWindow90d:
		default:
			mw.WriteError(c, errno.ValidationError.WithMessage("window must be one of 24h, 7d, 30d, 90d."))
			return
		}
	}
	rawHarness := strings.TrimSpace(string(c.QueryArgs().Peek("harness")))
	var harnessID sessionsvc.HarnessID
	if rawHarness != "" {
		if !sessionsvc.IsValidHarnessID(rawHarness) {
			mw.WriteError(c, errno.ValidationError.WithMessage("harness must be one of native, claude, codex, agy."))
			return
		}
		harnessID = sessionsvc.HarnessID(rawHarness)
	}
	resp, err := svc.GetUsage(ctx, sessionsvc.UsageQuery{
		Window:  window,
		BotID:   strings.TrimSpace(string(c.QueryArgs().Peek("bot_id"))),
		Harness: harnessID,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
