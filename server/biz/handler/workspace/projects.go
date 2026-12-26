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
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.GetCloneJobRequest) (*wsmodel.CloneJob, error) {
		return h.svc.GetCloneJob(ctx, req.GetJobId())
	})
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
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *wsmodel.ListProjectsRequest) (*wsmodel.ProjectListResponse, error) {
		limit := intOrDefault(req.Limit, defaultListLimit)
		cursor := strings.TrimSpace(req.GetCursor())
		wtScope, _, err := callerAgentWorktreeScope(ctx, c, "Authenticated agent run project scope is unavailable.")
		if err != nil {
			return nil, err
		}
		if wtScope != nil {
			if h.internalWorktrees == nil {
				return nil, errno.AuthForbidden.WithMessage("Authenticated agent run project scope is unavailable.")
			}
			vis, vErr := h.internalWorktrees.ListVisibleProjects(ctx, *wtScope, cursor, limit)
			if vErr != nil {
				return nil, vErr
			}
			items := make([]*wsmodel.ProjectInfo, 0, len(vis.Items))
			for _, summary := range vis.Items {
				info, gErr := h.svc.GetProject(ctx, summary.ID)
				if gErr != nil {
					items = append(items, &wsmodel.ProjectInfo{Id: summary.ID, Name: summary.Name, RootPath: summary.RootPath})
					continue
				}
				items = append(items, info)
			}
			return &wsmodel.ProjectListResponse{Items: items, NextCursor: vis.NextCursor, HasMore: vis.HasMore}, nil
		}
		return h.svc.ListProjects(ctx, req.GetIncludeArchived(), cursor, limit)
	})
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
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.GetProjectRequest) (*wsmodel.ProjectInfo, error) {
		return h.svc.GetProject(ctx, req.GetPid())
	})
}

// PatchProject handles PATCH /v1/projects/:pid.
func (h *Handler) PatchProject(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.ProjectPatchRequest, fields pack.FieldSet) (*wsmodel.ProjectInfo, error) {
		return h.svc.UpdateProject(ctx, req.GetPid(), wssvc.ProjectPatchInput{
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
	})
}

// DeleteProject handles DELETE /v1/projects/:pid (HTTP 204 No Content).
func (h *Handler) DeleteProject(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.DeleteProjectRequest) error {
		return h.svc.DeleteProject(ctx, req.GetPid())
	})
}

// ListProjectRepos handles GET /v1/projects/:pid/repos.
func (h *Handler) ListProjectRepos(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.ListProjectReposRequest) (*wsmodel.ProjectReposResponse, error) {
		return h.svc.ListProjectRepos(ctx, req.GetPid())
	})
}

// RescanProjectRepos handles POST /v1/projects/:pid/repos/rescan.
func (h *Handler) RescanProjectRepos(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.RescanProjectReposRequest) (*wsmodel.ProjectReposResponse, error) {
		return h.svc.RescanProjectRepos(ctx, req.GetPid())
	})
}

// ListProjectWorktrees handles GET /v1/projects/:pid/worktrees.
func (h *Handler) ListProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *wsmodel.ListProjectWorktreesRequest) (*wsmodel.WorktreeListResponse, error) {
		if _, _, err := h.requireAgentProjectVisible(ctx, c, req.GetPid()); err != nil {
			return nil, err
		}
		return h.svc.ListWorktrees(ctx, req.GetPid(), req.GetHideBotWorkspaces(), strings.TrimSpace(req.GetCursor()), intOrDefault(req.Limit, defaultListLimit))
	})
}

// CreateProjectWorktree handles POST /v1/projects/:pid/worktrees (HTTP 201 Created).
func (h *Handler) CreateProjectWorktree(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, c *app.RequestContext, req *wsmodel.WorktreeCreateRequest) (*wsmodel.WorktreeCreateResponse, error) {
		branch := strings.TrimSpace(req.GetBranch())
		wtScope, _, err := h.requireAgentProjectVisible(ctx, c, req.GetPid())
		if err != nil {
			return nil, err
		}
		if wtScope != nil {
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
				return nil, cErr
			}
			return &wsmodel.WorktreeCreateResponse{Items: created.Worktrees}, nil
		}
		return h.svc.CreateWorktree(ctx, req.GetPid(), wssvc.WorktreeCreateInput{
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
	})
}

// ListGitWorktrees handles GET /v1/projects/:pid/worktrees/git.
func (h *Handler) ListGitWorktrees(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.ListGitWorktreesRequest) (*wsmodel.GitWorktreeListResponse, error) {
		return h.svc.ListGitWorktrees(ctx, req.GetPid(), req.GetRepoRelPath())
	})
}

// PruneProjectWorktrees handles POST /v1/projects/:pid/worktrees/prune.
func (h *Handler) PruneProjectWorktrees(ctx context.Context, c *app.RequestContext) {
	pack.RunOptional(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *wsmodel.WorktreePruneRequest, _ pack.FieldSet) (*wsmodel.WorktreePruneResponse, error) {
		return h.svc.PruneWorktrees(ctx, req.GetPid(), req.RepoRelPath)
	})
}
