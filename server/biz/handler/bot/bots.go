package bot

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type botCreateBody struct {
	Name                  string         `json:"name"`
	Role                  string         `json:"role"`
	Icon                  string         `json:"icon"`
	Color                 string         `json:"color"`
	AvatarRef             *string        `json:"avatar_ref"`
	Enabled               *bool          `json:"enabled"`
	Paused                *bool          `json:"paused"`
	Muted                 *bool          `json:"muted"`
	DefaultHarnessID      string         `json:"default_harness_id"`
	DefaultModel          *string        `json:"default_model"`
	FallbackModel         *string        `json:"fallback_model"`
	DefaultEffort         string         `json:"default_effort"`
	DefaultFast           bool           `json:"default_fast"`
	DefaultPermissionMode string         `json:"default_permission_mode"`
	ComputerTarget        string         `json:"computer_target"`
	WhoCanAsk             string         `json:"who_can_ask"`
	ToolsConfig           map[string]any `json:"tools_config"`
	AllowedSkills         []string       `json:"allowed_skills"`
	PatrolConfig          map[string]any `json:"patrol_config"`
	MemTidyConfig         map[string]any `json:"mem_tidy_config"`
	NotifyPrefs           map[string]any `json:"notify_prefs"`
	ProjectIDs            []string       `json:"project_ids"`
	FolderID              *string        `json:"folder_id"`
	FolderPosition        int64          `json:"folder_position"`
	InitialSoul           *string        `json:"initial_soul"`
}

type botUpdateBody struct {
	ExpectedRevision      int64          `json:"expected_revision"`
	Name                  *string        `json:"name"`
	Role                  *string        `json:"role"`
	Icon                  *string        `json:"icon"`
	Color                 *string        `json:"color"`
	AvatarRef             *string        `json:"avatar_ref"`
	Enabled               *bool          `json:"enabled"`
	Paused                *bool          `json:"paused"`
	Muted                 *bool          `json:"muted"`
	DefaultHarnessID      *string        `json:"default_harness_id"`
	DefaultModel          *string        `json:"default_model"`
	FallbackModel         *string        `json:"fallback_model"`
	DefaultEffort         *string        `json:"default_effort"`
	DefaultFast           *bool          `json:"default_fast"`
	DefaultPermissionMode *string        `json:"default_permission_mode"`
	ComputerTarget        *string        `json:"computer_target"`
	WhoCanAsk             *string        `json:"who_can_ask"`
	ToolsConfig           map[string]any `json:"tools_config"`
	AllowedSkills         *[]string      `json:"allowed_skills"`
	PatrolConfig          map[string]any `json:"patrol_config"`
	MemTidyConfig         map[string]any `json:"mem_tidy_config"`
	NotifyPrefs           map[string]any `json:"notify_prefs"`
	ProjectIDs            *[]string      `json:"project_ids"`
	FolderID              *string        `json:"folder_id"`
	FolderPosition        *int64         `json:"folder_position"`
}

// ListBots handles GET /v1/bots (HTTP-009).
func (h *Handler) ListBots(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	includeArchived, err := parseBoolQuery(c, "include_archived", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	includePaused, err := parseBoolQuery(c, "include_paused", true)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.bots.List(ctx, botsvc.ListBotsOptions{
		IncludeArchived: includeArchived,
		IncludePaused:   &includePaused,
		FolderID:        optionalQueryString(c, "folder_id"),
		Cursor:          string(c.QueryArgs().Peek("cursor")),
		Limit:           limit,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateBot handles POST /v1/bots (HTTP-010, HTTP 201 Created).
func (h *Handler) CreateBot(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	var body botCreateBody
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.bots.Create(ctx, botsvc.CreateBotInput{
		Name:                  body.Name,
		Role:                  body.Role,
		Icon:                  body.Icon,
		Color:                 body.Color,
		AvatarRef:             body.AvatarRef,
		Enabled:               body.Enabled,
		Paused:                body.Paused,
		Muted:                 body.Muted,
		DefaultHarnessID:      body.DefaultHarnessID,
		DefaultModel:          body.DefaultModel,
		FallbackModel:         body.FallbackModel,
		DefaultEffort:         body.DefaultEffort,
		DefaultFast:           body.DefaultFast,
		DefaultPermissionMode: body.DefaultPermissionMode,
		ComputerTarget:        body.ComputerTarget,
		WhoCanAsk:             body.WhoCanAsk,
		ToolsConfig:           body.ToolsConfig,
		AllowedSkills:         body.AllowedSkills,
		PatrolConfig:          body.PatrolConfig,
		MemTidyConfig:         body.MemTidyConfig,
		NotifyPrefs:           body.NotifyPrefs,
		ProjectIDs:            body.ProjectIDs,
		FolderID:              body.FolderID,
		FolderPosition:        body.FolderPosition,
		InitialSoul:           body.InitialSoul,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// GetBot handles GET /v1/bots/:bot_id (HTTP-012).
func (h *Handler) GetBot(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	resp, err := h.bots.GetDetail(ctx, c.Param("bot_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// UpdateBot handles PATCH /v1/bots/:bot_id (HTTP-013).
func (h *Handler) UpdateBot(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	var body botUpdateBody
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.bots.Update(ctx, c.Param("bot_id"), botsvc.UpdateBotInput{
		ExpectedRevision:      body.ExpectedRevision,
		Name:                  body.Name,
		Role:                  body.Role,
		Icon:                  body.Icon,
		Color:                 body.Color,
		SetAvatarRef:          hasRawField(raw, "avatar_ref"),
		AvatarRef:             body.AvatarRef,
		Enabled:               body.Enabled,
		Paused:                body.Paused,
		Muted:                 body.Muted,
		DefaultHarnessID:      body.DefaultHarnessID,
		SetDefaultModel:       hasRawField(raw, "default_model"),
		DefaultModel:          body.DefaultModel,
		SetFallbackModel:      hasRawField(raw, "fallback_model"),
		FallbackModel:         body.FallbackModel,
		DefaultEffort:         body.DefaultEffort,
		DefaultFast:           body.DefaultFast,
		DefaultPermissionMode: body.DefaultPermissionMode,
		ComputerTarget:        body.ComputerTarget,
		WhoCanAsk:             body.WhoCanAsk,
		ToolsConfig:           body.ToolsConfig,
		AllowedSkills:         body.AllowedSkills,
		PatrolConfig:          body.PatrolConfig,
		MemTidyConfig:         body.MemTidyConfig,
		NotifyPrefs:           body.NotifyPrefs,
		ProjectIDs:            body.ProjectIDs,
		SetFolderID:           hasRawField(raw, "folder_id"),
		FolderID:              body.FolderID,
		FolderPosition:        body.FolderPosition,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteBot handles DELETE /v1/bots/:bot_id (HTTP-011).
func (h *Handler) DeleteBot(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	allowOrphan, err := parseBoolQuery(c, "allow_orphan_archive", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	expectedRev, err := parseOptionalPositiveInt64Query(c, "expected_revision")
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	mode := botsvc.DeleteMode(strings.TrimSpace(string(c.QueryArgs().Peek("mode"))))
	resp, err := h.bots.Delete(ctx, c.Param("bot_id"), botsvc.DeleteBotOptions{
		Mode:               mode,
		ReassignToBotID:    optionalQueryString(c, "reassign_to_bot_id"),
		AllowOrphanArchive: allowOrphan,
		ExpectedRevision:   expectedRev,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ResetBotHomeSession handles POST /v1/bots/:bot_id/home-session/reset (HTTP-014).
func (h *Handler) ResetBotHomeSession(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	var body struct {
		ExpectedRevision *int64 `json:"expected_revision"`
		ForceStop        bool   `json:"force_stop"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.bots.ResetHomeSession(ctx, c.Param("bot_id"), botsvc.HomeSessionResetInput{
		ExpectedRevision: body.ExpectedRevision,
		ForceStop:        body.ForceStop,
		Waiters:          h.waiters,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

func (h *Handler) handleBotToggleAction(
	ctx context.Context,
	c *app.RequestContext,
	fn func(context.Context, string, *int64) (*botsvc.View, error),
) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	var body struct {
		ExpectedRevision *int64 `json:"expected_revision"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if body.ExpectedRevision != nil && *body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := fn(ctx, c.Param("bot_id"), body.ExpectedRevision)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PauseBot handles POST /v1/bots/:bot_id/pause (HTTP-024).
func (h *Handler) PauseBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, func(c2 context.Context, id string, rev *int64) (*botsvc.View, error) {
		return h.bots.Pause(c2, id, rev)
	})
}

// ResumeBot handles POST /v1/bots/:bot_id/resume (HTTP-028).
func (h *Handler) ResumeBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, func(c2 context.Context, id string, rev *int64) (*botsvc.View, error) {
		return h.bots.Resume(c2, id, rev)
	})
}

// MuteBot handles POST /v1/bots/:bot_id/mute (HTTP-023).
func (h *Handler) MuteBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, func(c2 context.Context, id string, rev *int64) (*botsvc.View, error) {
		return h.bots.Mute(c2, id, rev)
	})
}

// UnmuteBot handles POST /v1/bots/:bot_id/unmute (HTTP-031).
func (h *Handler) UnmuteBot(ctx context.Context, c *app.RequestContext) {
	h.handleBotToggleAction(ctx, c, func(c2 context.Context, id string, rev *int64) (*botsvc.View, error) {
		return h.bots.Unmute(c2, id, rev)
	})
}

// ListBotProjects handles GET /v1/bots/:bot_id/projects (HTTP-025).
func (h *Handler) ListBotProjects(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	items, err := h.bots.ListProjects(ctx, c.Param("bot_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, struct {
		Items []botsvc.ProjectGrant `json:"items"`
	}{Items: items})
}

// GrantBotProject handles PUT /v1/bots/:bot_id/projects/:project_id (HTTP-027).
func (h *Handler) GrantBotProject(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	var body struct {
		AccessRole *string `json:"access_role"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	role := botsvc.ProjectAccessMember
	if body.AccessRole != nil {
		role = botsvc.ProjectAccessRole(*body.AccessRole)
	}
	resp, err := h.bots.GrantProject(ctx, c.Param("bot_id"), c.Param("project_id"), role)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RevokeBotProject handles DELETE /v1/bots/:bot_id/projects/:project_id (HTTP-026, HTTP 204).
func (h *Handler) RevokeBotProject(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.bots != nil, "Bot service") {
		return
	}
	if _, err := h.bots.RevokeProject(ctx, c.Param("bot_id"), c.Param("project_id")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
