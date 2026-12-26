package bot

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	maxMemoryTopicDescriptionRunes     = 120
	maxMemoryTopicBodyRunes            = 8000
	defaultBackgroundMemoryTidyTimeout = 60 * time.Second
)

func buildMemoryTopicPutInput(
	fields pack.FieldSet,
	desc, memType, body string,
	expectedRev, maintenance *string,
) (memory.PutTopicInput, error) {
	if !fields.Has("description") || !fields.Has("type") || !fields.Has("body") {
		return memory.PutTopicInput{}, errno.ValidationError.WithMessage("description, type, and body are required.")
	}
	descRunes := utf8.RuneCountInString(desc)
	if strings.TrimSpace(desc) == "" || descRunes > maxMemoryTopicDescriptionRunes {
		return memory.PutTopicInput{}, errno.ValidationError.WithMessage("description length must be between 1 and 120 characters.")
	}
	bodyRunes := utf8.RuneCountInString(body)
	if strings.TrimSpace(body) == "" || bodyRunes > maxMemoryTopicBodyRunes {
		return memory.PutTopicInput{}, errno.ValidationError.WithMessage("body length must be between 1 and 8000 characters.")
	}
	maint := memory.MaintenanceAuto
	if maintenance != nil && *maintenance != "" {
		maint = memory.Maintenance(*maintenance)
	}
	return memory.PutTopicInput{
		Description:      desc,
		Type:             memory.Type(memType),
		Body:             body,
		ExpectedRevision: expectedRev,
		Maintenance:      maint,
	}, nil
}

// GetBotSoul handles GET /v1/bots/:bot_id/soul.
// RoleAgentRun callers may only read their own Bot's SOUL.md document.
func (h *Handler) GetBotSoul(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetBotSoulRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil || strings.TrimSpace(req.GetBotId()) != scope.BotID {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers may only read their own Bot's SOUL.md."))
			return
		}
	}
	resp, err := h.memory.ReadSoul(ctx, req.GetBotId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PutBotSoul handles PUT /v1/bots/:bot_id/soul.
func (h *Handler) PutBotSoul(ctx context.Context, c *app.RequestContext) {
	var req botmodel.PutBotSoulRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("content") || fields.IsNull("content") || strings.TrimSpace(req.GetExpectedEtag()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("content and non-empty expected_etag are required."))
		return
	}
	resp, err := h.memory.WriteSoul(ctx, req.GetBotId(), req.GetContent(), req.GetExpectedEtag())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetBotMemoryIndex handles GET /v1/bots/:bot_id/memory-index.
func (h *Handler) GetBotMemoryIndex(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetBotMemoryIndexRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.ReadMemoryIndex(ctx, req.GetBotId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PutBotMemoryIndex handles PUT /v1/bots/:bot_id/memory-index.
func (h *Handler) PutBotMemoryIndex(ctx context.Context, c *app.RequestContext) {
	var req botmodel.PutBotMemoryIndexRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("content") || fields.IsNull("content") || strings.TrimSpace(req.GetExpectedEtag()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("content and non-empty expected_etag are required."))
		return
	}
	resp, err := h.memory.WriteMemoryIndex(ctx, req.GetBotId(), req.GetContent(), req.GetExpectedEtag())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListBotMemory handles GET /v1/bots/:bot_id/memory.
func (h *Handler) ListBotMemory(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListBotMemoryRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil || strings.TrimSpace(req.GetBotId()) != scope.BotID {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers may only list their own Bot's memory."))
			return
		}
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.ListBotMemory(ctx, req.GetBotId(), req.GetCursor(), limit, boolOrDefault(req.IncludeManual, true))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// TriggerBotMemoryTidy handles POST /v1/bots/:bot_id/memory/tidy (HTTP 202 Accepted).
func (h *Handler) TriggerBotMemoryTidy(ctx context.Context, c *app.RequestContext) {
	var req botmodel.TriggerBotMemoryTidyRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	prepared, err := h.memory.PrepareTidy(ctx, req.GetBotId(), req.SessionId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	memSvc := h.memory
	runID := prepared.ID
	botID := prepared.BotID
	baseCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(baseCtx, func() {
		bgCtx, cancel := context.WithTimeout(baseCtx, defaultBackgroundMemoryTidyTimeout)
		defer cancel()
		if _, execErr := memSvc.ExecuteAutoTidy(bgCtx, runID); execErr != nil {
			slog.ErrorContext(bgCtx, "bot handler: background memory tidy execution failed",
				"bot_id", botID, "tidy_run_id", runID, "error", execErr)
		}
	})
	pack.JSON(c, http.StatusAccepted, memory.TidyTriggerView{
		TidyRunID: prepared.ID,
		BotID:     prepared.BotID,
		Status:    prepared.Status,
	})
}

// ListBotTidyRuns handles GET /v1/bots/:bot_id/memory/tidy-runs.
func (h *Handler) ListBotTidyRuns(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListBotTidyRunsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 20, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.ListTidyRuns(ctx, req.GetBotId(), req.GetCursor(), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetBotTidyRun handles GET /v1/bots/:bot_id/memory/tidy-runs/:run_id.
func (h *Handler) GetBotTidyRun(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetBotTidyRunRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.GetTidyRun(ctx, req.GetBotId(), req.GetRunId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// UndoBotTidyRun handles POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo.
func (h *Handler) UndoBotTidyRun(ctx context.Context, c *app.RequestContext) {
	var req botmodel.UndoBotTidyRunRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	scope := memory.UndoScopeIndexOnly
	if req.Scope != nil && *req.Scope != "" {
		scope = memory.UndoScope(*req.Scope)
	}
	resp, err := h.memory.UndoTidyRun(ctx, req.GetBotId(), req.GetRunId(), scope)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetBotMemoryTopic handles GET /v1/bots/:bot_id/memory/:topic.
func (h *Handler) GetBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetBotMemoryTopicRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil || strings.TrimSpace(req.GetBotId()) != scope.BotID {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers may only read their own Bot's memory."))
			return
		}
	}
	resp, err := h.memory.GetBotTopic(ctx, req.GetBotId(), req.GetTopic())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PutBotMemoryTopic handles PUT /v1/bots/:bot_id/memory/:topic.
func (h *Handler) PutBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	var req botmodel.PutBotMemoryTopicRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil || strings.TrimSpace(req.GetBotId()) != scope.BotID {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers may only write their own Bot's memory."))
			return
		}
	}
	if fields.Has("content") && !fields.Has("description") {
		if _, wErr := h.memory.InternalWrite(ctx, req.GetBotId(), nil, req.GetTopic(), req.GetContent(), req.ExpectedRevision, "bot"); wErr != nil {
			pack.Error(c, wErr)
			return
		}
		detail, gErr := h.memory.GetBotTopic(ctx, req.GetBotId(), req.GetTopic())
		if gErr != nil {
			pack.Error(c, gErr)
			return
		}
		pack.OK(c, detail)
		return
	}
	in, err := buildMemoryTopicPutInput(fields, req.GetDescription(), req.GetType(), req.GetBody(), req.ExpectedRevision, req.Maintenance)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.PutBotTopic(ctx, req.GetBotId(), req.GetTopic(), in)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteBotMemoryTopic handles DELETE /v1/bots/:bot_id/memory/:topic (HTTP 204).
func (h *Handler) DeleteBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	var req botmodel.DeleteBotMemoryTopicRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	expectedRev := strings.TrimSpace(req.GetExpectedRevision())
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if scope == nil || strings.TrimSpace(req.GetBotId()) != scope.BotID {
			pack.Error(c, errno.Forbidden.WithMessage("Agent run callers may only delete their own Bot's memory."))
			return
		}
		var revPtr *string
		if expectedRev != "" {
			revPtr = &expectedRev
		}
		if _, err := h.memory.InternalDelete(ctx, req.GetBotId(), nil, req.GetTopic(), revPtr, "bot"); err != nil {
			pack.Error(c, err)
			return
		}
		pack.NoContent(c)
		return
	}
	if expectedRev == "" {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision query parameter is required."))
		return
	}
	if err := h.memory.DeleteBotTopic(ctx, req.GetBotId(), req.GetTopic(), expectedRev); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ListProjectMemory handles GET /v1/projects/:project_id/memory.
func (h *Handler) ListProjectMemory(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListProjectMemoryRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if err := h.checkAgentProjectVisible(ctx, scope, req.GetProjectId()); err != nil {
			pack.Error(c, err)
			return
		}
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.ListProjectMemory(ctx, req.GetProjectId(), req.GetCursor(), limit, boolOrDefault(req.IncludeManual, true))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetProjectMemoryTopic handles GET /v1/projects/:project_id/memory/:topic.
func (h *Handler) GetProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetProjectMemoryTopicRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if err := h.checkAgentProjectVisible(ctx, scope, req.GetProjectId()); err != nil {
			pack.Error(c, err)
			return
		}
	}
	resp, err := h.memory.GetProjectTopic(ctx, req.GetProjectId(), req.GetTopic())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PutProjectMemoryTopic handles PUT /v1/projects/:project_id/memory/:topic.
func (h *Handler) PutProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	var req botmodel.PutProjectMemoryTopicRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if err := h.checkAgentProjectVisible(ctx, scope, req.GetProjectId()); err != nil {
			pack.Error(c, err)
			return
		}
	}
	if fields.Has("content") && !fields.Has("description") {
		pid := strings.TrimSpace(req.GetProjectId())
		if _, wErr := h.memory.InternalWrite(ctx, "", &pid, req.GetTopic(), req.GetContent(), req.ExpectedRevision, "project"); wErr != nil {
			pack.Error(c, wErr)
			return
		}
		detail, gErr := h.memory.GetProjectTopic(ctx, pid, req.GetTopic())
		if gErr != nil {
			pack.Error(c, gErr)
			return
		}
		pack.OK(c, detail)
		return
	}
	in, err := buildMemoryTopicPutInput(fields, req.GetDescription(), req.GetType(), req.GetBody(), req.ExpectedRevision, req.Maintenance)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.memory.PutProjectTopic(ctx, req.GetProjectId(), req.GetTopic(), in)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteProjectMemoryTopic handles DELETE /v1/projects/:project_id/memory/:topic (HTTP 204).
func (h *Handler) DeleteProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	var req botmodel.DeleteProjectMemoryTopicRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	expectedRev := strings.TrimSpace(req.GetExpectedRevision())
	if scope, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		if err := h.checkAgentProjectVisible(ctx, scope, req.GetProjectId()); err != nil {
			pack.Error(c, err)
			return
		}
		pid := strings.TrimSpace(req.GetProjectId())
		var revPtr *string
		if expectedRev != "" {
			revPtr = &expectedRev
		}
		if _, err := h.memory.InternalDelete(ctx, scope.BotID, &pid, req.GetTopic(), revPtr, "project"); err != nil {
			pack.Error(c, err)
			return
		}
		pack.NoContent(c)
		return
	}
	if expectedRev == "" {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision query parameter is required."))
		return
	}
	if err := h.memory.DeleteProjectTopic(ctx, req.GetProjectId(), req.GetTopic(), expectedRev); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}
