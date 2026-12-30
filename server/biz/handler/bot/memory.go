package bot

import (
	"context"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/logger"
)

const (
	maxMemoryTopicDescriptionRunes     = 120
	maxMemoryTopicBodyRunes            = 8000
	defaultBackgroundMemoryTidyTimeout = 60 * time.Second
)

func buildInternalMemoryWriteOptions(
	fields pack.FieldSet,
	maintenance *string,
	memType string,
	codeRefs []string,
) memory.InternalWriteOptions {
	var opts memory.InternalWriteOptions
	if maintenance != nil && trimmed(*maintenance) != "" {
		m := memory.Maintenance(trimmed(*maintenance))
		opts.Maintenance = &m
	}
	if fields.Has("type") && trimmed(memType) != "" {
		t := memory.Type(trimmed(memType))
		opts.Type = &t
	}
	if fields.Has("code_refs") {
		opts.CodeRefs = codeRefs
	}
	return opts
}

func buildMemoryTopicPutInput(
	fields pack.FieldSet,
	desc, memType, body string,
	expectedRev, maintenance *string,
	codeRefs []string,
	caller memory.WriteCaller,
) (memory.PutTopicInput, error) {
	if !fields.Has("description") || !fields.Has("type") || !fields.Has("body") {
		return memory.PutTopicInput{}, errno.ValidationError.WithMessage("description, type, and body are required.")
	}
	if trimmed(desc) == "" || utf8.RuneCountInString(desc) > maxMemoryTopicDescriptionRunes {
		return memory.PutTopicInput{}, errno.ValidationError.WithMessage("description length must be between 1 and 120 characters.")
	}
	if trimmed(body) == "" || utf8.RuneCountInString(body) > maxMemoryTopicBodyRunes {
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
		CodeRefs:         codeRefs,
		Caller:           caller,
	}, nil
}

// GetBotSoul handles GET /v1/bots/:bot_id/soul.
// RoleAgentRun callers may only read their own Bot's SOUL.md document.
func (h *Handler) GetBotSoul(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.GetBotSoulRequest) (*memory.SoulDocument, error) {
		if _, _, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only read their own Bot's SOUL.md."); err != nil {
			return nil, err
		}
		return h.memory.ReadSoul(ctx, req.GetBotId())
	})
}

// PutBotSoul handles PUT /v1/bots/:bot_id/soul.
func (h *Handler) PutBotSoul(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.PutBotSoulRequest, fields pack.FieldSet) (*memory.SoulDocument, error) {
		if !fields.Has("content") || fields.IsNull("content") || trimmed(req.GetExpectedEtag()) == "" {
			return nil, errno.ValidationError.WithMessage("content and non-empty expected_etag are required.")
		}
		return h.memory.WriteSoul(ctx, req.GetBotId(), req.GetContent(), req.GetExpectedEtag())
	})
}

// GetBotMemoryIndex handles GET /v1/bots/:bot_id/memory-index.
func (h *Handler) GetBotMemoryIndex(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.GetBotMemoryIndexRequest) (*memory.IndexDocument, error) {
		return h.memory.ReadMemoryIndex(ctx, req.GetBotId())
	})
}

// ListBotMemory handles GET /v1/bots/:bot_id/memory.
func (h *Handler) ListBotMemory(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ListBotMemoryRequest) (*memory.ListView, error) {
		if _, _, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only list their own Bot's memory."); err != nil {
			return nil, err
		}
		return h.memory.ListBotMemoryTopics(
			ctx,
			req.GetBotId(),
			req.GetCursor(),
			intOrDefault(req.Limit, 50),
			boolOrDefault(req.IncludeManual, true),
			boolOrDefault(req.IncludeArchived, false),
		)
	})
}

// TriggerBotMemoryTidy handles POST /v1/bots/:bot_id/memory/tidy (HTTP 202 Accepted).
func (h *Handler) TriggerBotMemoryTidy(ctx context.Context, c *app.RequestContext) {
	var req botmodel.TriggerBotMemoryTidyRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if _, _, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only tidy their own Bot's memory."); err != nil {
		pack.Error(c, err)
		return
	}
	prepared, err := h.memory.PrepareTidy(ctx, req.GetBotId(), req.SessionId)
	if err != nil {
		pack.Error(c, err)
		return
	}
	memSvc, runID, botID := h.memory, prepared.ID, prepared.BotID
	baseCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(baseCtx, func() {
		bgCtx, cancel := context.WithTimeout(baseCtx, defaultBackgroundMemoryTidyTimeout)
		defer cancel()
		if _, execErr := memSvc.ExecuteAutoTidy(bgCtx, runID); execErr != nil {
			logger.ErrorErr(bgCtx, "bot handler: background memory tidy execution failed", execErr,
				"bot_id", botID, "tidy_run_id", runID)
		}
	})
	pack.JSON(c, http.StatusAccepted, memory.TidyTriggerView{
		TidyRunID: prepared.ID,
		BotID:     prepared.BotID,
		Status:    prepared.Status,
	})
}

// RebuildBotMemory handles POST /v1/bots/:bot_id/memory/rebuild.
func (h *Handler) RebuildBotMemory(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.RebuildBotMemoryRequest, _ pack.FieldSet) (*memory.RebuildResult, error) {
		if _, _, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only rebuild their own Bot's memory index."); err != nil {
			return nil, err
		}
		return h.memory.RebuildBotMemoryIndex(ctx, req.GetBotId())
	})
}

// ListBotTidyRuns handles GET /v1/bots/:bot_id/memory/tidy-runs.
func (h *Handler) ListBotTidyRuns(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.ListBotTidyRunsRequest) (*memory.TidyRunPage, error) {
		return h.memory.ListTidyRuns(ctx, req.GetBotId(), req.GetCursor(), intOrDefault(req.Limit, 20))
	})
}

// GetBotTidyRun handles GET /v1/bots/:bot_id/memory/tidy-runs/:run_id.
func (h *Handler) GetBotTidyRun(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.GetBotTidyRunRequest) (*memory.TidyRunView, error) {
		return h.memory.GetTidyRun(ctx, req.GetBotId(), req.GetRunId())
	})
}

// UndoBotTidyRun handles POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo.
func (h *Handler) UndoBotTidyRun(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.UndoBotTidyRunRequest, _ pack.FieldSet) (*memory.UndoTidyResult, error) {
		scope := memory.UndoScopeIndexOnly
		if s := req.GetScope(); s != "" {
			scope = memory.UndoScope(s)
		}
		return h.memory.UndoTidyRun(ctx, req.GetBotId(), req.GetRunId(), scope)
	})
}

// GetBotMemoryTopic handles GET /v1/bots/:bot_id/memory/:topic.
func (h *Handler) GetBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.GetBotMemoryTopicRequest) (*memory.TopicDetail, error) {
		if _, _, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only read their own Bot's memory."); err != nil {
			return nil, err
		}
		return h.memory.GetBotTopic(ctx, req.GetBotId(), req.GetTopic())
	})
}

// PutBotMemoryTopic handles PUT /v1/bots/:bot_id/memory/:topic.
func (h *Handler) PutBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.PutBotMemoryTopicRequest, fields pack.FieldSet) (*memory.TopicDetail, error) {
		scope, isAgent, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only write their own Bot's memory.")
		if err != nil {
			return nil, err
		}
		caller := toMemoryWriteCaller(scope, isAgent)
		if fields.Has("content") && !fields.Has("description") {
			wOpts := buildInternalMemoryWriteOptions(fields, req.Maintenance, req.GetType(), req.GetCodeRefs())
			wRes, wErr := h.memory.InternalWriteWithOptions(ctx, req.GetBotId(), nil, req.GetTopic(), req.GetContent(), req.ExpectedRevision, "bot", caller, wOpts)
			if wErr != nil {
				return nil, wErr
			}
			if wRes.Data.Status == string(memory.TopicStatusPendingApproval) {
				return &memory.TopicDetail{
					TopicItem: memory.TopicItem{
						URI:         wRes.Data.URI,
						Name:        wRes.Data.Topic,
						Type:        memory.TypeReference,
						Maintenance: memory.MaintenanceAuto,
						Revision:    wRes.Data.Revision,
						Status:      memory.TopicStatusPendingApproval,
						Source:      wRes.Data.Source,
						CodeRefs:    []string{},
					},
					Body: req.GetContent(),
				}, nil
			}
			return h.memory.GetBotTopic(ctx, req.GetBotId(), req.GetTopic())
		}
		in, err := buildMemoryTopicPutInput(fields, req.GetDescription(), req.GetType(), req.GetBody(), req.ExpectedRevision, req.Maintenance, req.GetCodeRefs(), caller)
		if err != nil {
			return nil, err
		}
		return h.memory.PutBotTopic(ctx, req.GetBotId(), req.GetTopic(), in)
	})
}

// PatchBotMemoryTopic handles POST /v1/bots/:bot_id/memory/:topic/patch.
func (h *Handler) PatchBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.PatchBotMemoryTopicRequest, fields pack.FieldSet) (*memory.TopicDetail, error) {
		scope, isAgent, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only patch their own Bot's memory.")
		if err != nil {
			return nil, err
		}
		if !fields.Has("old_text") || !fields.Has("new_text") || fields.IsNull("old_text") || fields.IsNull("new_text") {
			return nil, errno.ValidationError.WithMessage("old_text and new_text are required.")
		}
		return h.memory.PatchBotTopic(ctx, req.GetBotId(), req.GetTopic(), memory.PatchTopicInput{
			OldText:          req.GetOldText(),
			NewText:          req.GetNewText(),
			ExpectedRevision: req.ExpectedRevision,
			Caller:           toMemoryWriteCaller(scope, isAgent),
		})
	})
}

// ArchiveBotMemoryTopic handles POST /v1/bots/:bot_id/memory/:topic/archive.
func (h *Handler) ArchiveBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ArchiveBotMemoryTopicRequest, _ pack.FieldSet) (*memory.TopicDetail, error) {
		scope, isAgent, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only archive their own Bot's memory.")
		if err != nil {
			return nil, err
		}
		return h.memory.ArchiveBotTopic(ctx, req.GetBotId(), req.GetTopic(), memory.ArchiveTopicInput{
			ExpectedRevision: req.ExpectedRevision,
			SupersededBy:     req.GetSupersededBy(),
			Reason:           req.GetReason(),
			Caller:           toMemoryWriteCaller(scope, isAgent),
		})
	})
}

// RestoreBotMemoryTopic handles POST /v1/bots/:bot_id/memory/:topic/restore.
func (h *Handler) RestoreBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.RestoreBotMemoryTopicRequest, _ pack.FieldSet) (*memory.TopicDetail, error) {
		return h.memory.RestoreArchivedTopic(ctx, req.GetBotId(), req.GetTopic(), req.ExpectedRevision)
	})
}

// DeleteBotMemoryTopic handles DELETE /v1/bots/:bot_id/memory/:topic (HTTP 204).
func (h *Handler) DeleteBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.DeleteBotMemoryTopicRequest) error {
		scope, isAgent, err := requireOwnBot(ctx, c, req.GetBotId(), "Agent run callers may only delete their own Bot's memory.")
		if err != nil {
			return err
		}
		caller := toMemoryWriteCaller(scope, isAgent)
		expectedRev := trimmed(req.GetExpectedRevision())
		if isAgent {
			_, err := h.memory.InternalDeleteWithCaller(ctx, req.GetBotId(), nil, req.GetTopic(), nonEmptyPtr(expectedRev), "bot", caller)
			return err
		}
		if expectedRev == "" {
			return errno.ValidationError.WithMessage("expected_revision query parameter is required.")
		}
		return h.memory.DeleteBotTopicWithCaller(ctx, req.GetBotId(), req.GetTopic(), expectedRev, caller)
	})
}

// ListProjectMemory handles GET /v1/projects/:project_id/memory.
func (h *Handler) ListProjectMemory(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ListProjectMemoryRequest) (*memory.ProjectListView, error) {
		if _, _, err := h.requireProjectScope(ctx, c, req.GetProjectId()); err != nil {
			return nil, err
		}
		return h.memory.ListProjectMemoryTopics(
			ctx,
			req.GetProjectId(),
			req.GetCursor(),
			intOrDefault(req.Limit, 50),
			boolOrDefault(req.IncludeManual, true),
			boolOrDefault(req.IncludeArchived, false),
		)
	})
}

// GetProjectMemoryTopic handles GET /v1/projects/:project_id/memory/:topic.
func (h *Handler) GetProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.GetProjectMemoryTopicRequest) (*memory.TopicDetail, error) {
		if _, _, err := h.requireProjectScope(ctx, c, req.GetProjectId()); err != nil {
			return nil, err
		}
		return h.memory.GetProjectTopic(ctx, req.GetProjectId(), req.GetTopic())
	})
}

// PutProjectMemoryTopic handles PUT /v1/projects/:project_id/memory/:topic.
func (h *Handler) PutProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.PutProjectMemoryTopicRequest, fields pack.FieldSet) (*memory.TopicDetail, error) {
		scope, isAgent, err := h.requireProjectWriteScope(ctx, c, req.GetProjectId())
		if err != nil {
			return nil, err
		}
		caller := toMemoryWriteCaller(scope, isAgent)
		if fields.Has("content") && !fields.Has("description") {
			pid := trimmed(req.GetProjectId())
			botID := ""
			if scope != nil {
				botID = scope.BotID
			}
			wOpts := buildInternalMemoryWriteOptions(fields, req.Maintenance, req.GetType(), req.GetCodeRefs())
			wRes, wErr := h.memory.InternalWriteWithOptions(ctx, botID, &pid, req.GetTopic(), req.GetContent(), req.ExpectedRevision, "project", caller, wOpts)
			if wErr != nil {
				return nil, wErr
			}
			if wRes.Data.Status == string(memory.TopicStatusPendingApproval) {
				return &memory.TopicDetail{
					TopicItem: memory.TopicItem{
						URI:         wRes.Data.URI,
						Name:        wRes.Data.Topic,
						Type:        memory.TypeProject,
						Maintenance: memory.MaintenanceAuto,
						Revision:    wRes.Data.Revision,
						Status:      memory.TopicStatusPendingApproval,
						Source:      wRes.Data.Source,
						CodeRefs:    []string{},
					},
					Body: req.GetContent(),
				}, nil
			}
			return h.memory.GetProjectTopic(ctx, pid, req.GetTopic())
		}
		in, err := buildMemoryTopicPutInput(fields, req.GetDescription(), req.GetType(), req.GetBody(), req.ExpectedRevision, req.Maintenance, req.GetCodeRefs(), caller)
		if err != nil {
			return nil, err
		}
		return h.memory.PutProjectTopic(ctx, req.GetProjectId(), req.GetTopic(), in)
	})
}

// PatchProjectMemoryTopic handles POST /v1/projects/:project_id/memory/:topic/patch.
func (h *Handler) PatchProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.PatchProjectMemoryTopicRequest, fields pack.FieldSet) (*memory.TopicDetail, error) {
		scope, isAgent, err := h.requireProjectWriteScope(ctx, c, req.GetProjectId())
		if err != nil {
			return nil, err
		}
		if !fields.Has("old_text") || !fields.Has("new_text") || fields.IsNull("old_text") || fields.IsNull("new_text") {
			return nil, errno.ValidationError.WithMessage("old_text and new_text are required.")
		}
		return h.memory.PatchProjectTopic(ctx, req.GetProjectId(), req.GetTopic(), memory.PatchTopicInput{
			OldText:          req.GetOldText(),
			NewText:          req.GetNewText(),
			ExpectedRevision: req.ExpectedRevision,
			Caller:           toMemoryWriteCaller(scope, isAgent),
		})
	})
}

// ArchiveProjectMemoryTopic handles POST /v1/projects/:project_id/memory/:topic/archive.
func (h *Handler) ArchiveProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ArchiveProjectMemoryTopicRequest, _ pack.FieldSet) (*memory.TopicDetail, error) {
		scope, isAgent, err := h.requireProjectWriteScope(ctx, c, req.GetProjectId())
		if err != nil {
			return nil, err
		}
		return h.memory.ArchiveProjectTopic(ctx, req.GetProjectId(), req.GetTopic(), memory.ArchiveTopicInput{
			ExpectedRevision: req.ExpectedRevision,
			SupersededBy:     req.GetSupersededBy(),
			Reason:           req.GetReason(),
			Caller:           toMemoryWriteCaller(scope, isAgent),
		})
	})
}

// RebuildProjectMemory handles POST /v1/projects/:project_id/memory/rebuild.
func (h *Handler) RebuildProjectMemory(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.RebuildProjectMemoryRequest, _ pack.FieldSet) (*memory.RebuildResult, error) {
		if _, _, err := h.requireProjectWriteScope(ctx, c, req.GetProjectId()); err != nil {
			return nil, err
		}
		return h.memory.RebuildProjectMemoryIndex(ctx, req.GetProjectId())
	})
}

// DeleteProjectMemoryTopic handles DELETE /v1/projects/:project_id/memory/:topic (HTTP 204).
func (h *Handler) DeleteProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.DeleteProjectMemoryTopicRequest) error {
		scope, isAgent, err := h.requireProjectWriteScope(ctx, c, req.GetProjectId())
		if err != nil {
			return err
		}
		caller := toMemoryWriteCaller(scope, isAgent)
		expectedRev := trimmed(req.GetExpectedRevision())
		if isAgent {
			pid := trimmed(req.GetProjectId())
			_, err := h.memory.InternalDeleteWithCaller(ctx, scope.BotID, &pid, req.GetTopic(), nonEmptyPtr(expectedRev), "project", caller)
			return err
		}
		if expectedRev == "" {
			return errno.ValidationError.WithMessage("expected_revision query parameter is required.")
		}
		return h.memory.DeleteProjectTopicWithCaller(ctx, req.GetProjectId(), req.GetTopic(), expectedRev, caller)
	})
}
