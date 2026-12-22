package agentbridge

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func toInternalWorktreeScope(scope *workitem.InternalCallerScope) wsrt.InternalWorktreeScope {
	return wsrt.InternalWorktreeScope{
		RunID:      scope.RunID,
		SessionID:  scope.SessionID,
		BotID:      scope.BotID,
		ProjectID:  derefScopeStr(scope.ProjectID),
		DispatchID: scope.DispatchID,
	}
}

func (h *Handler) requireWorktreeService(c *app.RequestContext) (*wsrt.InternalWorktreeService, bool) {
	if h == nil || h.worktrees == nil {
		WriteInternalError(
			c,
			http.StatusServiceUnavailable,
			"WORKTREE_SERVICE_UNAVAILABLE",
			"InternalWorktreeService is not configured on this internal bridge.",
			true,
			nil,
		)
		return nil, false
	}
	return h.worktrees, true
}

// InternalListWorktrees handles GET /internal/v1/worktree.
func (h *Handler) InternalListWorktrees(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalListWorktreesRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.ListWorktrees(ctx, toInternalWorktreeScope(scope), wsrt.InternalWorktreeListInput{
		ProjectID:         req.GetProjectId(),
		HideBotWorkspaces: req.GetHideBotWorkspaces(),
		Cursor:            req.GetCursor(),
		Limit:             limit,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, WorktreeEnvelope{OK: true, Data: resp})
}

// InternalCreateWorktree handles POST /internal/v1/worktree/create (HTTP 201 Created).
func (h *Handler) InternalCreateWorktree(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalCreateWorktreeRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("branch") || strings.TrimSpace(req.GetBranch()) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("branch is required."))
		return
	}
	// Validate Git branch argument syntax BEFORE looking up project/worktree so
	// malformed or flag-like branch names fail deterministically with 422.
	if _, bErr := wsgit.ValidateGitBranchArg(req.GetBranch(), "branch"); bErr != nil {
		WriteDomainError(c, bErr)
		return
	}
	if req.BaseBranch != nil && strings.TrimSpace(*req.BaseBranch) != "" {
		if _, bErr := wsgit.ValidateGitBranchArg(*req.BaseBranch, "base_branch"); bErr != nil {
			WriteDomainError(c, bErr)
			return
		}
	}
	resp, err := svc.CreateWorktree(ctx, toInternalWorktreeScope(scope), wsrt.InternalCreateWorktreeInput{
		ProjectID:        req.GetProjectId(),
		Branch:           req.GetBranch(),
		BaseBranch:       req.BaseBranch,
		CreateBranch:     boolWithDefault(req.CreateBranch, true),
		StartFromRemote:  req.GetStartFromRemote(),
		RepoRelPaths:     req.GetRepoRelPaths(),
		DisplayName:      req.DisplayName,
		ParentWorktreeID: req.ParentWorktreeId,
		AcquireLease:     boolWithDefault(req.AcquireLease, true),
		LeaseMode:        req.GetLeaseMode(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.Created(c, WorktreeEnvelope{OK: true, Data: resp})
}

// InternalHandoverWorktree handles POST /internal/v1/worktree/handover.
func (h *Handler) InternalHandoverWorktree(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalHandoverWorktreeRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("worktree_id") || strings.TrimSpace(req.GetWorktreeId()) == "" ||
		!fields.Has("target_bot_id") || strings.TrimSpace(req.GetTargetBotId()) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("worktree_id and target_bot_id are required."))
		return
	}
	policy := req.GetHarnessPolicy()
	if strings.TrimSpace(policy) == "" {
		policy = "keep_current"
	}
	resp, err := svc.HandoverWorktree(ctx, toInternalWorktreeScope(scope), wsrt.InternalHandoverWorktreeInput{
		WorktreeID:       req.GetWorktreeId(),
		TargetBotID:      req.GetTargetBotId(),
		Instruction:      req.Instruction,
		HarnessPolicy:    policy,
		ExpectedRevision: req.ExpectedRevision,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, WorktreeEnvelope{OK: true, Data: resp})
}

// InternalReleaseWorktree handles POST /internal/v1/worktree/release.
func (h *Handler) InternalReleaseWorktree(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalReleaseWorktreeRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("worktree_id") || strings.TrimSpace(req.GetWorktreeId()) == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("worktree_id is required."))
		return
	}
	resp, err := svc.ReleaseWorktree(ctx, toInternalWorktreeScope(scope), wsrt.InternalReleaseWorktreeInput{
		WorktreeID:     req.GetWorktreeId(),
		DeleteWorktree: req.GetDeleteWorktree(),
		DeleteBranch:   req.GetDeleteBranch(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, WorktreeEnvelope{OK: true, Data: resp})
}

// InternalListProjects handles GET /internal/v1/projects, returning read-only
// projects visible to the calling Bot so unbound sessions can list worktrees
// over the Internal Agent Bridge without public admin authentication.
func (h *Handler) InternalListProjects(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalListProjectsRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.ListVisibleProjects(ctx, toInternalWorktreeScope(scope), req.GetCursor(), limit)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	items := make([]*bridgemodel.InternalProjectSummary, 0, len(resp.Items))
	for _, it := range resp.Items {
		items = append(items, &bridgemodel.InternalProjectSummary{
			Id:         it.ID,
			Name:       it.Name,
			RootPath:   it.RootPath,
			AccessRole: it.AccessRole,
		})
	}
	pack.OK(c, &bridgemodel.InternalListProjectsResponse{
		Ok:         true,
		Items:      items,
		NextCursor: resp.NextCursor,
		HasMore:    resp.HasMore,
	})
}
