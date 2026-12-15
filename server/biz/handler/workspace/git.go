package workspace

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// GetGitStatus handles GET /v1/worktrees/:wid/git/status.
func (h *Handler) GetGitStatus(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GetGitStatusRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetStatus(ctx, req.GetWid(), nonEmptyPtr(req.GetRepoPath()))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetGitDiff handles GET /v1/worktrees/:wid/git/diff.
func (h *Handler) GetGitDiff(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GetGitDiffRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	scope := req.GetScope()
	if strings.TrimSpace(scope) == "" {
		scope = "uncommitted"
	}
	resp, err := h.svc.GetDiff(ctx, req.GetWid(), wssvc.DiffQueryInput{
		Scope:        scope,
		RepoPath:     nonEmptyPtr(req.GetRepoPath()),
		BaseRef:      nonEmptyPtr(req.GetBaseRef()),
		ExcludeTests: req.GetExcludeTests(),
		Path:         nonEmptyPtr(req.GetPath()),
		IncludeHunks: req.GetIncludeHunks(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitStage handles POST /v1/worktrees/:wid/git/stage.
func (h *Handler) GitStage(ctx context.Context, c *app.RequestContext) {
	h.handleStageOrUnstage(ctx, c, true)
}

// GitUnstage handles POST /v1/worktrees/:wid/git/unstage.
func (h *Handler) GitUnstage(ctx context.Context, c *app.RequestContext) {
	h.handleStageOrUnstage(ctx, c, false)
}

func (h *Handler) handleStageOrUnstage(ctx context.Context, c *app.RequestContext, stage bool) {
	var req wsmodel.GitStageRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if !req.GetAllFiles() && len(req.GetPaths()) == 0 {
		pack.Error(c, errno.ValidationError.WithMessage("Either 'all_files=true' or non-empty 'paths' is required."))
		return
	}
	var (
		resp *wsmodel.GitStatusResult
		err  error
	)
	if stage {
		resp, err = h.svc.StageFiles(ctx, req.GetWid(), req.GetPaths(), req.GetAllFiles(), req.RepoPath)
	} else {
		resp, err = h.svc.UnstageFiles(ctx, req.GetWid(), req.GetPaths(), req.GetAllFiles(), req.RepoPath)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitCommit handles POST /v1/worktrees/:wid/git/commit.
func (h *Handler) GitCommit(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitCommitRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if strings.TrimSpace(req.GetMessage()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("Commit message must not be blank."))
		return
	}
	resp, err := h.svc.Commit(ctx, req.GetWid(), wssvc.GitCommitInput{
		Message:             req.GetMessage(),
		StripAgentCoauthors: boolOrDefault(req.StripAgentCoauthors, true),
		Amend:               req.GetAmend(),
		AllowEmpty:          req.GetAllowEmpty(),
		RepoPath:            req.RepoPath,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitMerge handles POST /v1/worktrees/:wid/git/merge.
func (h *Handler) GitMerge(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitMergeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	sourceBranch := strings.TrimSpace(req.GetSourceBranch())
	if sourceBranch == "" {
		pack.Error(c, errno.ValidationError.WithMessage("source_branch must not be blank."))
		return
	}
	strategy := "merge"
	if req.Strategy != nil {
		strategy = *req.Strategy
	}
	resp, err := h.svc.Merge(ctx, req.GetWid(), wssvc.GitMergeInput{
		SourceBranch:        sourceBranch,
		Strategy:            strategy,
		Message:             req.Message,
		StripAgentCoauthors: boolOrDefault(req.StripAgentCoauthors, true),
		NoFF:                req.GetNoFf(),
		RepoPath:            req.RepoPath,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitPush handles POST /v1/worktrees/:wid/git/push.
func (h *Handler) GitPush(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitPushRequest
	fields, err := pack.BindOptional(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	remote := "origin"
	if fields.Has("remote") {
		remote = strings.TrimSpace(req.GetRemote())
		if remote == "" {
			pack.Error(c, errno.ValidationError.WithMessage("remote must not be blank."))
			return
		}
	}
	resp, err := h.svc.Push(ctx, req.GetWid(), wssvc.GitPushInput{
		Remote:         remote,
		Branch:         req.Branch,
		SetUpstream:    req.GetSetUpstream(),
		ForceWithLease: req.GetForceWithLease(),
		RepoPath:       req.RepoPath,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitCreateCheckpoint handles POST /v1/worktrees/:wid/git/checkpoints (HTTP 201 Created).
func (h *Handler) GitCreateCheckpoint(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitCheckpointCreateRequest
	fields, err := pack.BindOptional(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	message := "ello-checkpoint"
	if fields.Has("message") {
		if strings.TrimSpace(req.GetMessage()) == "" {
			pack.Error(c, errno.ValidationError.WithMessage("message must not be blank."))
			return
		}
		message = req.GetMessage()
	}
	resp, err := h.svc.CreateCheckpoint(ctx, req.GetWid(), message, req.RepoPath)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// GitRestoreCheckpoint handles POST /v1/worktrees/:wid/git/restore.
func (h *Handler) GitRestoreCheckpoint(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitCheckpointRestoreRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	checkpointRef := strings.TrimSpace(req.GetCheckpointRef())
	if checkpointRef == "" {
		pack.Error(c, errno.ValidationError.WithMessage("checkpoint_ref must not be blank."))
		return
	}
	resp, err := h.svc.RestoreCheckpoint(
		ctx,
		req.GetWid(),
		checkpointRef,
		boolOrDefault(req.CreateBackup, true),
		req.GetCleanUntracked(),
		req.RepoPath,
	)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitStageHunk handles POST /v1/worktrees/:wid/git/hunks/stage.
func (h *Handler) GitStageHunk(ctx context.Context, c *app.RequestContext) {
	h.handleHunkPatch(ctx, c, "stage")
}

// GitUnstageHunk handles POST /v1/worktrees/:wid/git/hunks/unstage.
func (h *Handler) GitUnstageHunk(ctx context.Context, c *app.RequestContext) {
	h.handleHunkPatch(ctx, c, "unstage")
}

// GitDiscardHunk handles POST /v1/worktrees/:wid/git/hunks/discard.
func (h *Handler) GitDiscardHunk(ctx context.Context, c *app.RequestContext) {
	h.handleHunkPatch(ctx, c, "discard")
}

func (h *Handler) handleHunkPatch(ctx context.Context, c *app.RequestContext, op string) {
	var req wsmodel.GitHunkPatchRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.GetPatch() == "" {
		pack.Error(c, errno.ValidationError.WithMessage("patch must not be empty."))
		return
	}
	var (
		resp any
		err  error
	)
	switch op {
	case "stage":
		resp, err = h.svc.StageHunk(ctx, req.GetWid(), req.GetPatch(), req.RepoPath)
	case "unstage":
		resp, err = h.svc.UnstageHunk(ctx, req.GetWid(), req.GetPatch(), req.RepoPath)
	default:
		resp, err = h.svc.DiscardHunk(ctx, req.GetWid(), req.GetPatch(), req.RepoPath)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitDiscardFiles handles POST /v1/worktrees/:wid/git/discard.
func (h *Handler) GitDiscardFiles(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitDiscardRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if !req.GetAllFiles() && len(req.GetPaths()) == 0 {
		pack.Error(c, errno.ValidationError.WithMessage("Either 'all_files=true' or non-empty 'paths' is required."))
		return
	}
	resp, err := h.svc.DiscardFiles(ctx, req.GetWid(), req.GetPaths(), req.GetAllFiles(), req.GetIncludeUntracked(), req.RepoPath)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GitDraftCommitMessage handles POST /v1/worktrees/:wid/git/commit-message.
func (h *Handler) GitDraftCommitMessage(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.GitCommitMessageDraftRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.DraftCommitMessage(ctx, req.GetWid(), req.Hint, req.RepoPath)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}
