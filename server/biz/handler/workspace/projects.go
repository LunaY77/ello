package workspace

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/mw"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// CloneProject handles POST /v1/projects/clone (HTTP-120, 202 Accepted).
func (h *Handler) CloneProject(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		GitURL       string  `json:"git_url"`
		ParentDir    string  `json:"parent_dir"`
		Name         *string `json:"name"`
		DefaultBotID *string `json:"default_bot_id"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.GitURL) == "" || strings.TrimSpace(body.ParentDir) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("git_url and parent_dir must not be blank."))
		return
	}
	resp, err := h.svc.CloneProject(ctx, &wsmodel.ProjectCloneRequest{
		GitUrl:       strings.TrimSpace(body.GitURL),
		ParentDir:    strings.TrimSpace(body.ParentDir),
		Name:         body.Name,
		DefaultBotId: body.DefaultBotID,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusAccepted, resp)
}

// GetCloneJob handles GET /v1/projects/clone/:job_id (HTTP-121).
func (h *Handler) GetCloneJob(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	resp, err := h.svc.GetCloneJob(ctx, c.Param("job_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InitProject handles POST /v1/projects/init (HTTP-122, 201 Created).
func (h *Handler) InitProject(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		ParentDir        string  `json:"parent_dir"`
		Name             string  `json:"name"`
		DefaultBranch    *string `json:"default_branch"`
		CreateGitignore  bool    `json:"create_gitignore"`
		GitignoreContent *string `json:"gitignore_content"`
		CreateReadme     bool    `json:"create_readme"`
		ReadmeContent    *string `json:"readme_content"`
		DefaultBotID     *string `json:"default_bot_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.ParentDir) == "" || strings.TrimSpace(body.Name) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("parent_dir and name must not be blank."))
		return
	}
	branch := "main"
	if _, hasBranch := raw["default_branch"]; hasBranch {
		if body.DefaultBranch == nil || strings.TrimSpace(*body.DefaultBranch) == "" {
			mw.WriteError(c, errno.ValidationError.WithMessage("default_branch must not be blank."))
			return
		}
		branch = strings.TrimSpace(*body.DefaultBranch)
	}
	resp, err := h.svc.InitProject(ctx, &wsmodel.ProjectInitRequest{
		ParentDir:        strings.TrimSpace(body.ParentDir),
		Name:             strings.TrimSpace(body.Name),
		DefaultBranch:    branch,
		CreateGitignore:  body.CreateGitignore,
		GitignoreContent: body.GitignoreContent,
		CreateReadme:     body.CreateReadme,
		ReadmeContent:    body.ReadmeContent,
		DefaultBotId:     body.DefaultBotID,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// ListProjects handles GET /v1/projects (HTTP-105).
func (h *Handler) ListProjects(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	includeArchived, err := parseBoolQuery(c, "include_archived", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	cursor := strings.TrimSpace(string(c.QueryArgs().Peek("cursor")))
	resp, err := h.svc.ListProjects(ctx, includeArchived, cursor, limit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateProject handles POST /v1/projects (HTTP-106, 201 Created).
func (h *Handler) CreateProject(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		RootPath     string  `json:"root_path"`
		Name         *string `json:"name"`
		DefaultBotID *string `json:"default_bot_id"`
		HostID       *string `json:"host_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if err := wssvc.RejectNullBytes(body.RootPath, "root_path"); err != nil {
		mw.WriteError(c, err)
		return
	}
	cleanedRoot := strings.TrimSpace(body.RootPath)
	if cleanedRoot == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("root_path must not be blank."))
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("name must not be blank when provided."))
		return
	}
	hostID := "local"
	if _, hasHost := raw["host_id"]; hasHost {
		if body.HostID == nil || strings.TrimSpace(*body.HostID) == "" {
			mw.WriteError(c, errno.ValidationError.WithMessage("host_id must not be blank."))
			return
		}
		hostID = strings.TrimSpace(*body.HostID)
	}
	resp, err := h.svc.RegisterProject(ctx, cleanedRoot, body.Name, body.DefaultBotID, hostID)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// GetProject handles GET /v1/projects/:pid (HTTP-108).
func (h *Handler) GetProject(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	resp, err := h.svc.GetProject(ctx, c.Param("pid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PatchProject handles PATCH /v1/projects/:pid (HTTP-109).
func (h *Handler) PatchProject(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		ExpectedRevision int32                         `json:"expected_revision"`
		Name             *string                       `json:"name"`
		DefaultBotID     *string                       `json:"default_bot_id"`
		DefaultBranch    *string                       `json:"default_branch"`
		GHAccount        *wsmodel.GitHubAccountBinding `json:"gh_account"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if _, hasRev := raw["expected_revision"]; !hasRev || body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	_, hasName := raw["name"]
	_, hasBot := raw["default_bot_id"]
	_, hasBranch := raw["default_branch"]
	_, hasGH := raw["gh_account"]

	resp, err := h.svc.UpdateProject(ctx, c.Param("pid"), wssvc.ProjectPatchInput{
		ExpectedRevision: body.ExpectedRevision,
		HasName:          hasName && body.Name != nil,
		Name:             body.Name,
		HasDefaultBotID:  hasBot,
		DefaultBotID:     body.DefaultBotID,
		HasDefaultBranch: hasBranch,
		DefaultBranch:    body.DefaultBranch,
		HasGHAccount:     hasGH,
		GHAccount:        body.GHAccount,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteProject handles DELETE /v1/projects/:pid (HTTP-107, 204 No Content).
func (h *Handler) DeleteProject(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	if err := h.svc.DeleteProject(ctx, c.Param("pid")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListProjectRepos handles GET /v1/projects/:pid/repos (HTTP-110).
func (h *Handler) ListProjectRepos(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	resp, err := h.svc.ListProjectRepos(ctx, c.Param("pid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RescanProjectRepos handles POST /v1/projects/:pid/repos/rescan (HTTP-111).
func (h *Handler) RescanProjectRepos(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	resp, err := h.svc.RescanProjectRepos(ctx, c.Param("pid"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ListProjectWorktrees handles GET /v1/projects/:pid/worktrees (HTTP-112).
func (h *Handler) ListProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	hideBots, err := parseBoolQuery(c, "hide_bot_workspaces", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	cursor := strings.TrimSpace(string(c.QueryArgs().Peek("cursor")))
	resp, err := h.svc.ListWorktrees(ctx, c.Param("pid"), hideBots, cursor, limit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CreateProjectWorktree handles POST /v1/projects/:pid/worktrees (HTTP-113, 201 Created).
func (h *Handler) CreateProjectWorktree(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		Branch           string   `json:"branch"`
		BaseBranch       *string  `json:"base_branch"`
		CreateBranch     *bool    `json:"create_branch"`
		StartFromRemote  bool     `json:"start_from_remote"`
		RepoRelPaths     []string `json:"repo_rel_paths"`
		DisplayName      *string  `json:"display_name"`
		Emoji            *string  `json:"emoji"`
		OwnerBotID       *string  `json:"owner_bot_id"`
		ParentWorktreeID *string  `json:"parent_worktree_id"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if strings.TrimSpace(body.Branch) == "" {
		mw.WriteError(c, errno.ValidationError.WithMessage("branch must not be blank."))
		return
	}
	createBranch := true
	if body.CreateBranch != nil {
		createBranch = *body.CreateBranch
	}
	resp, err := h.svc.CreateWorktree(ctx, c.Param("pid"), wssvc.WorktreeCreateInput{
		Branch:           strings.TrimSpace(body.Branch),
		BaseBranch:       body.BaseBranch,
		CreateBranch:     createBranch,
		StartFromRemote:  body.StartFromRemote,
		RepoRelPaths:     body.RepoRelPaths,
		DisplayName:      body.DisplayName,
		Emoji:            body.Emoji,
		OwnerBotID:       body.OwnerBotID,
		ParentWorktreeID: body.ParentWorktreeID,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// ListGitWorktrees handles GET /v1/projects/:pid/worktrees/git (HTTP-114).
func (h *Handler) ListGitWorktrees(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	repoRelPath := string(c.QueryArgs().Peek("repo_rel_path"))
	resp, err := h.svc.ListGitWorktrees(ctx, c.Param("pid"), repoRelPath)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PruneProjectWorktrees handles POST /v1/projects/:pid/worktrees/prune (HTTP-115).
func (h *Handler) PruneProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.svc == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Workspace service is not configured."))
		return
	}
	var body struct {
		RepoRelPath *string `json:"repo_rel_path"`
	}
	if _, _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.svc.PruneWorktrees(ctx, c.Param("pid"), body.RepoRelPath)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
