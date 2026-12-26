package workspace

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// CloneProject handles POST /v1/projects/clone (HTTP 202 Accepted).
func (h *Handler) CloneProject(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ProjectCloneRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	req.GitUrl = strings.TrimSpace(req.GetGitUrl())
	req.ParentDir = strings.TrimSpace(req.GetParentDir())
	if req.GitUrl == "" || req.ParentDir == "" {
		pack.Error(c, errno.ValidationError.WithMessage("git_url and parent_dir must not be blank."))
		return
	}
	resp, err := h.svc.CloneProject(ctx, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.JSON(c, consts.StatusAccepted, resp)
}

// GetCloneJob handles GET /v1/projects/clone/:job_id.
func (h *Handler) GetCloneJob(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GetCloneJobRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetCloneJob(ctx, req.GetJobId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// InitProject handles POST /v1/projects/init (HTTP 201 Created).
func (h *Handler) InitProject(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ProjectInitRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	req.ParentDir = strings.TrimSpace(req.GetParentDir())
	req.Name = strings.TrimSpace(req.GetName())
	if req.ParentDir == "" || req.Name == "" {
		pack.Error(c, errno.ValidationError.WithMessage("parent_dir and name must not be blank."))
		return
	}
	if fields.Has("default_branch") {
		req.DefaultBranch = strings.TrimSpace(req.GetDefaultBranch())
		if req.DefaultBranch == "" {
			pack.Error(c, errno.ValidationError.WithMessage("default_branch must not be blank."))
			return
		}
	} else {
		req.DefaultBranch = "main"
	}
	resp, err := h.svc.InitProject(ctx, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// ListProjects handles GET /v1/projects.
// RoleAgentRun callers receive only projects visible under Ello's 3-tier
// visibility policy.
func (h *Handler) ListProjects(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListProjectsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedLimit("limit", req.Limit, defaultListLimit, 1, maxListLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if wtScope, isAgent := resolveAgentWorktreeScope(ctx, c); isAgent {
		if wtScope == nil || h.internalWorktrees == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run project scope is unavailable."))
			return
		}
		vis, vErr := h.internalWorktrees.ListVisibleProjects(ctx, *wtScope, strings.TrimSpace(req.GetCursor()), limit)
		if vErr != nil {
			pack.Error(c, vErr)
			return
		}
		items := make([]*wsmodel.ProjectInfo, 0, len(vis.Items))
		for _, summary := range vis.Items {
			info, gErr := h.svc.GetProject(ctx, summary.ID)
			if gErr != nil {
				items = append(items, &wsmodel.ProjectInfo{
					Id:       summary.ID,
					Name:     summary.Name,
					RootPath: summary.RootPath,
				})
				continue
			}
			items = append(items, info)
		}
		pack.OK(c, &wsmodel.ProjectListResponse{
			Items:      items,
			NextCursor: vis.NextCursor,
			HasMore:    vis.HasMore,
		})
		return
	}
	resp, err := h.svc.ListProjects(ctx, req.GetIncludeArchived(), strings.TrimSpace(req.GetCursor()), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateProject handles POST /v1/projects (HTTP 201 Created).
func (h *Handler) CreateProject(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ProjectCreateRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if err := wsgit.RejectNullBytes(req.GetRootPath(), "root_path"); err != nil {
		pack.Error(c, err)
		return
	}
	cleanedRoot := strings.TrimSpace(req.GetRootPath())
	if cleanedRoot == "" {
		pack.Error(c, errno.ValidationError.WithMessage("root_path must not be blank."))
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("name must not be blank when provided."))
		return
	}
	hostID := "local"
	if fields.Has("host_id") {
		hostID = strings.TrimSpace(req.GetHostId())
		if hostID == "" {
			pack.Error(c, errno.ValidationError.WithMessage("host_id must not be blank."))
			return
		}
	}
	resp, err := h.svc.RegisterProject(ctx, cleanedRoot, req.Name, req.DefaultBotId, hostID)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// GetProject handles GET /v1/projects/:pid.
func (h *Handler) GetProject(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GetProjectRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetProject(ctx, req.GetPid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PatchProject handles PATCH /v1/projects/:pid.
func (h *Handler) PatchProject(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ProjectPatchRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("expected_revision") || req.GetExpectedRevision() < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := h.svc.UpdateProject(ctx, req.GetPid(), wssvc.ProjectPatchInput{
		ExpectedRevision: req.GetExpectedRevision(),
		HasName:          fields.Has("name") && req.Name != nil,
		Name:             req.Name,
		HasDefaultBotID:  fields.Has("default_bot_id"),
		DefaultBotID:     req.DefaultBotId,
		HasDefaultBranch: fields.Has("default_branch"),
		DefaultBranch:    req.DefaultBranch,
		HasGHAccount:     fields.Has("gh_account"),
		GHAccount:        req.GhAccount,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteProject handles DELETE /v1/projects/:pid (HTTP 204 No Content).
func (h *Handler) DeleteProject(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.DeleteProjectRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.svc.DeleteProject(ctx, req.GetPid()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ListProjectRepos handles GET /v1/projects/:pid/repos.
func (h *Handler) ListProjectRepos(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListProjectReposRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ListProjectRepos(ctx, req.GetPid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RescanProjectRepos handles POST /v1/projects/:pid/repos/rescan.
func (h *Handler) RescanProjectRepos(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.RescanProjectReposRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.RescanProjectRepos(ctx, req.GetPid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListProjectWorktrees handles GET /v1/projects/:pid/worktrees.
func (h *Handler) ListProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListProjectWorktreesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if wtScope, isAgent := resolveAgentWorktreeScope(ctx, c); isAgent {
		if wtScope == nil || h.internalWorktrees == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run project scope is unavailable."))
			return
		}
		visible, vErr := h.internalWorktrees.IsProjectVisible(ctx, *wtScope, req.GetPid())
		if vErr != nil {
			pack.Error(c, vErr)
			return
		}
		if !visible {
			pack.Error(c, errno.Forbidden.WithMessage("Project is outside the calling Bot's authorized project scope."))
			return
		}
	}
	limit, err := boundedLimit("limit", req.Limit, defaultListLimit, 1, maxListLimit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ListWorktrees(ctx, req.GetPid(), req.GetHideBotWorkspaces(), strings.TrimSpace(req.GetCursor()), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CreateProjectWorktree handles POST /v1/projects/:pid/worktrees (HTTP 201 Created).
func (h *Handler) CreateProjectWorktree(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.WorktreeCreateRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	branch := strings.TrimSpace(req.GetBranch())
	if branch == "" {
		pack.Error(c, errno.ValidationError.WithMessage("branch must not be blank."))
		return
	}
	if wtScope, isAgent := resolveAgentWorktreeScope(ctx, c); isAgent {
		if wtScope == nil || h.internalWorktrees == nil {
			pack.Error(c, errno.Forbidden.WithMessage("Authenticated agent run project scope is unavailable."))
			return
		}
		visible, vErr := h.internalWorktrees.IsProjectVisible(ctx, *wtScope, req.GetPid())
		if vErr != nil {
			pack.Error(c, vErr)
			return
		}
		if !visible {
			pack.Error(c, errno.Forbidden.WithMessage("Project is outside the calling Bot's authorized project scope."))
			return
		}
		created, cErr := h.internalWorktrees.CreateWorktree(ctx, *wtScope, workspacert.InternalCreateWorktreeInput{
			ProjectID:        req.GetPid(),
			Branch:           branch,
			BaseBranch:       req.BaseBranch,
			CreateBranch:     boolOrDefault(req.CreateBranch, true),
			StartFromRemote:  req.GetStartFromRemote(),
			RepoRelPaths:     req.GetRepoRelPaths(),
			DisplayName:      req.DisplayName,
			ParentWorktreeID: req.ParentWorktreeId,
			AcquireLease:     boolOrDefault(req.AcquireLease, false),
			LeaseMode:        req.GetLeaseMode(),
		})
		if cErr != nil {
			pack.Error(c, cErr)
			return
		}
		pack.Created(c, &wsmodel.WorktreeCreateResponse{Items: created.Worktrees})
		return
	}
	resp, err := h.svc.CreateWorktree(ctx, req.GetPid(), wssvc.WorktreeCreateInput{
		Branch:           branch,
		BaseBranch:       req.BaseBranch,
		CreateBranch:     boolOrDefault(req.CreateBranch, true),
		StartFromRemote:  req.GetStartFromRemote(),
		RepoRelPaths:     req.GetRepoRelPaths(),
		DisplayName:      req.DisplayName,
		Emoji:            req.Emoji,
		OwnerBotID:       req.OwnerBotId,
		ParentWorktreeID: req.ParentWorktreeId,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// ListGitWorktrees handles GET /v1/projects/:pid/worktrees/git.
func (h *Handler) ListGitWorktrees(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListGitWorktreesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.ListGitWorktrees(ctx, req.GetPid(), req.GetRepoRelPath())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PruneProjectWorktrees handles POST /v1/projects/:pid/worktrees/prune.
func (h *Handler) PruneProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.WorktreePruneRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.PruneWorktrees(ctx, req.GetPid(), req.RepoRelPath)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}
