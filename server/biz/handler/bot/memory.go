package bot

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type memoryTopicPutBody struct {
	Description      string  `json:"description"`
	Type             string  `json:"type"`
	Body             string  `json:"body"`
	ExpectedRevision *string `json:"expected_revision"`
	Maintenance      *string `json:"maintenance"`
}

const (
	maxMemoryTopicDescriptionRunes = 120
	maxMemoryTopicBodyRunes        = 8000
)

func decodeMemoryTopicPut(body []byte) (botsvc.PutTopicInput, error) {
	var parsed memoryTopicPutBody
	raw, err := decodeStrictJSON(body, &parsed)
	if err != nil {
		return botsvc.PutTopicInput{}, err
	}
	if !hasRawField(raw, "description") || !hasRawField(raw, "type") || !hasRawField(raw, "body") {
		return botsvc.PutTopicInput{}, errno.ValidationError.WithMessage("description, type, and body are required.")
	}
	descRunes := utf8.RuneCountInString(parsed.Description)
	if strings.TrimSpace(parsed.Description) == "" || descRunes > maxMemoryTopicDescriptionRunes {
		return botsvc.PutTopicInput{}, errno.ValidationError.WithMessage("description length must be between 1 and 120 characters.")
	}
	bodyRunes := utf8.RuneCountInString(parsed.Body)
	if strings.TrimSpace(parsed.Body) == "" || bodyRunes > maxMemoryTopicBodyRunes {
		return botsvc.PutTopicInput{}, errno.ValidationError.WithMessage("body length must be between 1 and 8000 characters.")
	}
	maint := botsvc.MemoryMaintenanceAuto
	if parsed.Maintenance != nil && *parsed.Maintenance != "" {
		maint = botsvc.MemoryMaintenance(*parsed.Maintenance)
	}
	return botsvc.PutTopicInput{
		Description:      parsed.Description,
		Type:             botsvc.MemoryType(parsed.Type),
		Body:             parsed.Body,
		ExpectedRevision: parsed.ExpectedRevision,
		Maintenance:      maint,
	}, nil
}

// GetBotSoul handles GET /v1/bots/:bot_id/soul (HTTP-029).
func (h *Handler) GetBotSoul(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	resp, err := h.memory.ReadSoul(ctx, c.Param("bot_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PutBotSoul handles PUT /v1/bots/:bot_id/soul (HTTP-030).
func (h *Handler) PutBotSoul(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	var body struct {
		Content      string `json:"content"`
		ExpectedETag string `json:"expected_etag"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if !hasRawField(raw, "content") || strings.TrimSpace(body.ExpectedETag) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("content and non-empty expected_etag are required."))
		return
	}
	resp, err := h.memory.WriteSoul(ctx, c.Param("bot_id"), body.Content, body.ExpectedETag)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ListBotMemory handles GET /v1/bots/:bot_id/memory (HTTP-015).
func (h *Handler) ListBotMemory(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	includeManual, err := parseBoolQuery(c, "include_manual", true)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.memory.ListBotMemory(ctx, c.Param("bot_id"), string(c.QueryArgs().Peek("cursor")), limit, includeManual)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// TriggerBotMemoryTidy handles POST /v1/bots/:bot_id/memory/tidy (HTTP-019, HTTP 202 Accepted).
func (h *Handler) TriggerBotMemoryTidy(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	var body struct {
		SessionID *string `json:"session_id"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	prepared, err := h.memory.PrepareTidy(ctx, c.Param("bot_id"), body.SessionID)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	memSvc := h.memory
	runID := prepared.ID
	bgCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(bgCtx, func() {
		_, _ = memSvc.ExecutePreparedTidy(bgCtx, runID, botsvc.TidyPlan{})
	})
	writeJSON(c, http.StatusAccepted, struct {
		TidyRunID string                  `json:"tidy_run_id"`
		BotID     string                  `json:"bot_id"`
		Status    botsvc.MemoryTidyStatus `json:"status"`
	}{
		TidyRunID: prepared.ID,
		BotID:     prepared.BotID,
		Status:    prepared.Status,
	})
}

// ListBotTidyRuns handles GET /v1/bots/:bot_id/memory/tidy-runs (HTTP-020).
func (h *Handler) ListBotTidyRuns(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	limit, err := parseIntQuery(c, "limit", 20, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.memory.ListTidyRuns(ctx, c.Param("bot_id"), string(c.QueryArgs().Peek("cursor")), limit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetBotTidyRun handles GET /v1/bots/:bot_id/memory/tidy-runs/:run_id (HTTP-021).
func (h *Handler) GetBotTidyRun(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	resp, err := h.memory.GetTidyRun(ctx, c.Param("bot_id"), c.Param("run_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// UndoBotTidyRun handles POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo (HTTP-022).
func (h *Handler) UndoBotTidyRun(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	var body struct {
		Scope *string `json:"scope"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	scope := botsvc.UndoScopeIndexOnly
	if body.Scope != nil && *body.Scope != "" {
		scope = botsvc.UndoScope(*body.Scope)
	}
	resp, err := h.memory.UndoTidyRun(ctx, c.Param("bot_id"), c.Param("run_id"), scope)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetBotMemoryTopic handles GET /v1/bots/:bot_id/memory/:topic (HTTP-017).
func (h *Handler) GetBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	resp, err := h.memory.GetBotTopic(ctx, c.Param("bot_id"), c.Param("topic"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PutBotMemoryTopic handles PUT /v1/bots/:bot_id/memory/:topic (HTTP-018).
func (h *Handler) PutBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	in, err := decodeMemoryTopicPut(c.Request.Body())
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.memory.PutBotTopic(ctx, c.Param("bot_id"), c.Param("topic"), in)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteBotMemoryTopic handles DELETE /v1/bots/:bot_id/memory/:topic (HTTP-016, HTTP 204).
func (h *Handler) DeleteBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	expectedRev := strings.TrimSpace(string(c.QueryArgs().Peek("expected_revision")))
	if expectedRev == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision query parameter is required."))
		return
	}
	if err := h.memory.DeleteBotTopic(ctx, c.Param("bot_id"), c.Param("topic"), expectedRev); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListProjectMemory handles GET /v1/projects/:project_id/memory (HTTP-116).
func (h *Handler) ListProjectMemory(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	includeManual, err := parseBoolQuery(c, "include_manual", true)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.memory.ListProjectMemory(ctx, c.Param("project_id"), string(c.QueryArgs().Peek("cursor")), limit, includeManual)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetProjectMemoryTopic handles GET /v1/projects/:project_id/memory/:topic (HTTP-118).
func (h *Handler) GetProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	resp, err := h.memory.GetProjectTopic(ctx, c.Param("project_id"), c.Param("topic"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PutProjectMemoryTopic handles PUT /v1/projects/:project_id/memory/:topic (HTTP-119).
func (h *Handler) PutProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	in, err := decodeMemoryTopicPut(c.Request.Body())
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.memory.PutProjectTopic(ctx, c.Param("project_id"), c.Param("topic"), in)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteProjectMemoryTopic handles DELETE /v1/projects/:project_id/memory/:topic (HTTP-117, HTTP 204).
func (h *Handler) DeleteProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.memory != nil, "Memory service") {
		return
	}
	expectedRev := strings.TrimSpace(string(c.QueryArgs().Peek("expected_revision")))
	if expectedRev == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision query parameter is required."))
		return
	}
	if err := h.memory.DeleteProjectTopic(ctx, c.Param("project_id"), c.Param("topic"), expectedRev); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
