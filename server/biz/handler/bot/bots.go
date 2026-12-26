package bot

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListBots handles GET /v1/bots. RoleAgentRun callers receive a read-only
// directory projection with administrative configuration fields stripped.
func (h *Handler) ListBots(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ListBotsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if _, isAgent := resolveAgentRunScope(ctx, c); isAgent {
		includePaused := false
		page, lErr := h.bots.List(ctx, botsvc.ListBotsOptions{
			IncludeArchived: false,
			IncludePaused:   &includePaused,
			FolderID:        nonEmptyPtr(req.GetFolderId()),
			Cursor:          req.GetCursor(),
			Limit:           limit,
		})
		if lErr != nil {
			pack.Error(c, lErr)
			return
		}
		pack.OK(c, redactBotPageForAgent(page))
		return
	}
	includePaused := boolOrDefault(req.IncludePaused, true)
	resp, err := h.bots.List(ctx, botsvc.ListBotsOptions{
		IncludeArchived: req.GetIncludeArchived(),
		IncludePaused:   &includePaused,
		FolderID:        nonEmptyPtr(req.GetFolderId()),
		Cursor:          req.GetCursor(),
		Limit:           limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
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
	var req botmodel.CreateBotRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.bots.Create(ctx, botsvc.CreateBotInput{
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
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// GetBot handles GET /v1/bots/:bot_id.
func (h *Handler) GetBot(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GetBotRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.bots.GetDetail(ctx, req.GetBotId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// UpdateBot handles PATCH /v1/bots/:bot_id.
func (h *Handler) UpdateBot(ctx context.Context, c *app.RequestContext) {
	var req botmodel.UpdateBotRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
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
	resp, err := h.bots.Update(ctx, req.GetBotId(), botsvc.UpdateBotInput{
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
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteBot handles DELETE /v1/bots/:bot_id.
func (h *Handler) DeleteBot(ctx context.Context, c *app.RequestContext) {
	var req botmodel.DeleteBotRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be an integer >= 1."))
		return
	}
	resp, err := h.bots.Delete(ctx, req.GetBotId(), botsvc.DeleteBotOptions{
		Mode:               botsvc.DeleteMode(strings.TrimSpace(req.GetMode())),
		ReassignToBotID:    nonEmptyPtr(req.GetReassignToBotId()),
		AllowOrphanArchive: req.GetAllowOrphanArchive(),
		ExpectedRevision:   req.ExpectedRevision,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ResetBotHomeSession handles POST /v1/bots/:bot_id/home-session/reset.
func (h *Handler) ResetBotHomeSession(ctx context.Context, c *app.RequestContext) {
	var req botmodel.HomeSessionResetRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.bots.ResetHomeSession(ctx, req.GetBotId(), botsvc.HomeSessionResetInput{
		ExpectedRevision: req.ExpectedRevision,
		ForceStop:        req.GetForceStop(),
		Waiters:          h.waiters,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func (h *Handler) handleBotToggleAction(
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, string, *int64) (*botsvc.View, error),
) {
	var req botmodel.BotActionRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := fn(ctx, req.GetBotId(), req.ExpectedRevision)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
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
	var req botmodel.ListBotProjectsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	items, err := h.bots.ListProjects(ctx, req.GetBotId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, botsvc.ProjectGrantListView{Items: items})
}

// GrantBotProject handles PUT /v1/bots/:bot_id/projects/:project_id.
func (h *Handler) GrantBotProject(ctx context.Context, c *app.RequestContext) {
	var req botmodel.GrantBotProjectRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	role := botsvc.ProjectAccessMember
	if req.AccessRole != nil {
		role = botsvc.ProjectAccessRole(*req.AccessRole)
	}
	resp, err := h.bots.GrantProject(ctx, req.GetBotId(), req.GetProjectId(), role)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RevokeBotProject handles DELETE /v1/bots/:bot_id/projects/:project_id (HTTP 204).
func (h *Handler) RevokeBotProject(ctx context.Context, c *app.RequestContext) {
	var req botmodel.RevokeBotProjectRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if _, err := h.bots.RevokeProject(ctx, req.GetBotId(), req.GetProjectId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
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
