package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
)

// ListBots handles GET /v1/bots. RoleAgentRun callers receive a read-only
// directory projection with administrative configuration fields stripped.
func (h *Handler) ListBots(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *botmodel.ListBotsRequest) (*botsvc.Page, error) {
		limit := intOrDefault(req.Limit, 50)
		_, isAgent, _ := callerAgentScope(ctx, c)
		if isAgent {
			includePaused := false
			page, lErr := h.bots.List(ctx, botsvc.ListBotsOptions{
				IncludeArchived: false,
				IncludePaused:   &includePaused,
				FolderID:        nonEmptyPtr(req.GetFolderId()),
				Cursor:          req.GetCursor(),
				Limit:           limit,
			})
			if lErr != nil {
				return nil, lErr
			}
			return redactBotPageForAgent(page), nil
		}
		includePaused := boolOrDefault(req.IncludePaused, true)
		return h.bots.List(ctx, botsvc.ListBotsOptions{
			IncludeArchived: req.GetIncludeArchived(),
			IncludePaused:   &includePaused,
			FolderID:        nonEmptyPtr(req.GetFolderId()),
			Cursor:          req.GetCursor(),
			Limit:           limit,
		})
	})
}

func redactBotPageForAgent(page *botsvc.Page) *botsvc.Page {
	if page == nil {
		return &botsvc.Page{Items: []botsvc.View{}}
	}
	items := make([]botsvc.View, 0, len(page.Items))
	for _, b := range page.Items {
		items = append(items, botsvc.View{
			ID:               b.ID,
			Name:             b.Name,
			Role:             b.Role,
			Icon:             b.Icon,
			Color:            b.Color,
			AvatarRef:        b.AvatarRef,
			Enabled:          b.Enabled,
			Paused:           b.Paused,
			Muted:            b.Muted,
			DefaultHarnessID: b.DefaultHarnessID,
			DefaultModel:     b.DefaultModel,
			AllowedSkills:    []string{},
			ProjectIDs:       []string{},
			Projects:         []botsvc.ProjectGrant{},
			FolderID:         b.FolderID,
			FolderPosition:   b.FolderPosition,
		})
	}
	return &botsvc.Page{
		Items:      items,
		NextCursor: page.NextCursor,
		HasMore:    page.HasMore,
	}
}

// CreateBot handles POST /v1/bots (HTTP 201 Created).
func (h *Handler) CreateBot(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.CreateBotRequest) (*botsvc.View, error) {
		return h.bots.Create(ctx, botsvc.CreateBotInput{
			Name:                  req.GetName(),
			Role:                  req.GetRole(),
			Icon:                  req.GetIcon(),
			Color:                 req.GetColor(),
			AvatarRef:             req.AvatarRef,
			Enabled:               req.Enabled,
			Paused:                req.Paused,
			Muted:                 req.Muted,
			DefaultHarnessID:      req.GetDefaultHarnessId(),
			DefaultModel:          req.DefaultModel,
			FallbackModel:         req.FallbackModel,
			DefaultEffort:         req.GetDefaultEffort(),
			DefaultFast:           req.GetDefaultFast(),
			DefaultPermissionMode: req.GetDefaultPermissionMode(),
			ComputerTarget:        req.GetComputerTarget(),
			WhoCanAsk:             req.GetWhoCanAsk(),
			AllowedSkills:         req.GetAllowedSkills(),
			PatrolConfig:          toBotPatrolConfig(req.PatrolConfig),
			MemTidyConfig:         toBotMemTidyConfig(req.MemTidyConfig),
			NotifyPrefs:           toBotNotifyPrefs(req.NotifyPrefs),
			ProjectIDs:            req.GetProjectIds(),
			FolderID:              req.FolderId,
			FolderPosition:        req.GetFolderPosition(),
			InitialSoul:           req.InitialSoul,
		})
	})
}

// GetBot handles GET /v1/bots/:bot_id.
func (h *Handler) GetBot(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.GetBotRequest) (*botsvc.DetailView, error) {
		return h.bots.GetDetail(ctx, req.GetBotId())
	})
}

// UpdateBot handles PATCH /v1/bots/:bot_id.
func (h *Handler) UpdateBot(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.UpdateBotRequest, fields pack.FieldSet) (*botsvc.View, error) {
		var allowedSkillsPtr *[]string
		if fields.Has("allowed_skills") && !fields.IsNull("allowed_skills") {
			skills := req.GetAllowedSkills()
			if skills == nil {
				skills = []string{}
			}
			allowedSkillsPtr = &skills
		}
		var projectIDsPtr *[]string
		if fields.Has("project_ids") && !fields.IsNull("project_ids") {
			pids := req.GetProjectIds()
			if pids == nil {
				pids = []string{}
			}
			projectIDsPtr = &pids
		}
		return h.bots.Update(ctx, req.GetBotId(), botsvc.UpdateBotInput{
			ExpectedRevision:      req.GetExpectedRevision(),
			Name:                  req.Name,
			Role:                  req.Role,
			Icon:                  req.Icon,
			Color:                 req.Color,
			SetAvatarRef:          fields.Has("avatar_ref"),
			AvatarRef:             req.AvatarRef,
			Enabled:               req.Enabled,
			Paused:                req.Paused,
			Muted:                 req.Muted,
			DefaultHarnessID:      req.DefaultHarnessId,
			SetDefaultModel:       fields.Has("default_model"),
			DefaultModel:          req.DefaultModel,
			SetFallbackModel:      fields.Has("fallback_model"),
			FallbackModel:         req.FallbackModel,
			DefaultEffort:         req.DefaultEffort,
			DefaultFast:           req.DefaultFast,
			DefaultPermissionMode: req.DefaultPermissionMode,
			ComputerTarget:        req.ComputerTarget,
			WhoCanAsk:             req.WhoCanAsk,
			AllowedSkills:         allowedSkillsPtr,
			PatrolConfig:          toBotPatrolConfig(req.PatrolConfig),
			MemTidyConfig:         toBotMemTidyConfig(req.MemTidyConfig),
			NotifyPrefs:           toBotNotifyPrefs(req.NotifyPrefs),
			ProjectIDs:            projectIDsPtr,
			SetFolderID:           fields.Has("folder_id"),
			FolderID:              req.FolderId,
			FolderPosition:        req.FolderPosition,
		})
	})
}

// DeleteBot handles DELETE /v1/bots/:bot_id.
func (h *Handler) DeleteBot(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.DeleteBotRequest) (*botsvc.DeleteBotResult, error) {
		return h.bots.Delete(ctx, req.GetBotId(), botsvc.DeleteBotOptions{
			Mode:               botsvc.DeleteMode(trimmed(req.GetMode())),
			ReassignToBotID:    nonEmptyPtr(req.GetReassignToBotId()),
			AllowOrphanArchive: req.GetAllowOrphanArchive(),
			ExpectedRevision:   req.ExpectedRevision,
		})
	})
}

// ResetBotHomeSession handles POST /v1/bots/:bot_id/home-session/reset.
func (h *Handler) ResetBotHomeSession(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.HomeSessionResetRequest, _ pack.FieldSet) (*botsvc.HomeSessionResetResult, error) {
		return h.bots.ResetHomeSession(ctx, req.GetBotId(), botsvc.HomeSessionResetInput{
			ExpectedRevision: req.ExpectedRevision,
			ForceStop:        req.GetForceStop(),
			Waiters:          h.waiters,
		})
	})
}

func (h *Handler) handleBotToggleAction(
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, string, *int64) (*botsvc.View, error),
) {
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.BotActionRequest, _ pack.FieldSet) (*botsvc.View, error) {
		return fn(ctx, req.GetBotId(), req.ExpectedRevision)
	})
}

// PauseBot handles POST /v1/bots/:bot_id/pause.
func (h *Handler) PauseBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, h.bots.Pause)
}

// ResumeBot handles POST /v1/bots/:bot_id/resume.
func (h *Handler) ResumeBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, h.bots.Resume)
}

// MuteBot handles POST /v1/bots/:bot_id/mute.
func (h *Handler) MuteBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, h.bots.Mute)
}

// UnmuteBot handles POST /v1/bots/:bot_id/unmute.
func (h *Handler) UnmuteBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, h.bots.Unmute)
}

// ListBotProjects handles GET /v1/bots/:bot_id/projects.
func (h *Handler) ListBotProjects(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.ListBotProjectsRequest) (botsvc.ProjectGrantListView, error) {
		items, err := h.bots.ListProjects(ctx, req.GetBotId())
		if err != nil {
			return botsvc.ProjectGrantListView{}, err
		}
		return botsvc.ProjectGrantListView{Items: items}, nil
	})
}

// GrantBotProject handles PUT /v1/bots/:bot_id/projects/:project_id.
func (h *Handler) GrantBotProject(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.GrantBotProjectRequest, _ pack.FieldSet) (*botsvc.ProjectGrant, error) {
		role := botsvc.ProjectAccessMember
		if req.AccessRole != nil {
			role = botsvc.ProjectAccessRole(*req.AccessRole)
		}
		return h.bots.GrantProject(ctx, req.GetBotId(), req.GetProjectId(), role)
	})
}

// RevokeBotProject handles DELETE /v1/bots/:bot_id/projects/:project_id (HTTP 204).
func (h *Handler) RevokeBotProject(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.RevokeBotProjectRequest) error {
		_, err := h.bots.RevokeProject(ctx, req.GetBotId(), req.GetProjectId())
		return err
	})
}

func toBotPatrolConfig(cfg *botmodel.BotPatrolConfig) *botsvc.PatrolConfig {
	if cfg == nil {
		return nil
	}
	return &botsvc.PatrolConfig{
		Enabled:     cfg.GetEnabled(),
		EverySec:    cfg.GetEverySec(),
		PrecheckCmd: cfg.PrecheckCmd,
	}
}

func toBotMemTidyConfig(cfg *botmodel.BotMemoryTidyConfig) *botsvc.MemoryTidyConfig {
	if cfg == nil {
		return nil
	}
	return &botsvc.MemoryTidyConfig{
		Enabled:   cfg.GetEnabled(),
		Cron:      cfg.GetCron(),
		StaleDays: cfg.GetStaleDays(),
	}
}

func toBotNotifyPrefs(cfg *botmodel.BotNotifyPrefs) *botsvc.NotifyPrefs {
	if cfg == nil {
		return nil
	}
	return &botsvc.NotifyPrefs{
		Ask:  cfg.GetAsk(),
		Done: cfg.GetDone(),
		Fail: cfg.GetFail(),
	}
}
