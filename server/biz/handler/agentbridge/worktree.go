package agentbridge

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func toInternalWorktreeScope(scope *botsvc.InternalCallerScope) wsrt.InternalWorktreeScope {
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

// InternalListWorktrees handles GET /internal/v1/worktree (INTERNAL-033).
func (h *Handler) InternalListWorktrees(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	hideBot, err := parseBoolQuery(c, "hide_bot_workspaces", false)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", 50, 1, 200)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	resp, err := svc.ListWorktrees(ctx, toInternalWorktreeScope(scope), wsrt.InternalWorktreeListInput{
		ProjectID:         string(c.QueryArgs().Peek("project_id")),
		HideBotWorkspaces: hideBot,
		Cursor:            string(c.QueryArgs().Peek("cursor")),
		Limit:             limit,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, map[string]any{
		"ok":   true,
		"data": resp,
	})
}

// InternalCreateWorktree handles POST /internal/v1/worktree/create (INTERNAL-034).
func (h *Handler) InternalCreateWorktree(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var body struct {
		ProjectID        string   `json:"project_id"`
		Branch           string   `json:"branch"`
		BaseBranch       *string  `json:"base_branch"`
		CreateBranch     *bool    `json:"create_branch"`
		StartFromRemote  bool     `json:"start_from_remote"`
		RepoRelPaths     []string `json:"repo_rel_paths"`
		DisplayName      *string  `json:"display_name"`
		ParentWorktreeID *string  `json:"parent_worktree_id"`
		AcquireLease     *bool    `json:"acquire_lease"`
		LeaseMode        string   `json:"lease_mode"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "branch") || strings.TrimSpace(body.Branch) == "" {
		writeDomainError(c, errno.ValidationError.WithMessage("branch is required."))
		return
	}
	resp, err := svc.CreateWorktree(ctx, toInternalWorktreeScope(scope), wsrt.InternalCreateWorktreeInput{
		ProjectID:        body.ProjectID,
		Branch:           body.Branch,
		BaseBranch:       body.BaseBranch,
		CreateBranch:     boolWithDefault(body.CreateBranch, true),
		StartFromRemote:  body.StartFromRemote,
		RepoRelPaths:     body.RepoRelPaths,
		DisplayName:      body.DisplayName,
		ParentWorktreeID: body.ParentWorktreeID,
		AcquireLease:     boolWithDefault(body.AcquireLease, true),
		LeaseMode:        body.LeaseMode,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusCreated, map[string]any{
		"ok":   true,
		"data": resp,
	})
}

// InternalHandoverWorktree handles POST /internal/v1/worktree/handover (INTERNAL-035).
func (h *Handler) InternalHandoverWorktree(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var body struct {
		WorktreeID       string  `json:"worktree_id"`
		TargetBotID      string  `json:"target_bot_id"`
		Instruction      *string `json:"instruction"`
		HarnessPolicy    string  `json:"harness_policy"`
		ExpectedRevision *int32  `json:"expected_revision"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "worktree_id") || strings.TrimSpace(body.WorktreeID) == "" ||
		!hasRawField(raw, "target_bot_id") || strings.TrimSpace(body.TargetBotID) == "" {
		writeDomainError(c, errno.ValidationError.WithMessage("worktree_id and target_bot_id are required."))
		return
	}
	if strings.TrimSpace(body.HarnessPolicy) == "" {
		body.HarnessPolicy = "keep_current"
	}
	resp, err := svc.HandoverWorktree(ctx, toInternalWorktreeScope(scope), wsrt.InternalHandoverWorktreeInput{
		WorktreeID:       body.WorktreeID,
		TargetBotID:      body.TargetBotID,
		Instruction:      body.Instruction,
		HarnessPolicy:    body.HarnessPolicy,
		ExpectedRevision: body.ExpectedRevision,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, map[string]any{
		"ok":   true,
		"data": resp,
	})
}

// InternalReleaseWorktree handles POST /internal/v1/worktree/release (INTERNAL-036).
func (h *Handler) InternalReleaseWorktree(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorktreeService(c)
	if !ok {
		return
	}
	var body struct {
		WorktreeID     string `json:"worktree_id"`
		DeleteWorktree bool   `json:"delete_worktree"`
		DeleteBranch   bool   `json:"delete_branch"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "worktree_id") || strings.TrimSpace(body.WorktreeID) == "" {
		writeDomainError(c, errno.ValidationError.WithMessage("worktree_id is required."))
		return
	}
	resp, err := svc.ReleaseWorktree(ctx, toInternalWorktreeScope(scope), wsrt.InternalReleaseWorktreeInput{
		WorktreeID:     body.WorktreeID,
		DeleteWorktree: body.DeleteWorktree,
		DeleteBranch:   body.DeleteBranch,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, map[string]any{
		"ok":   true,
		"data": resp,
	})
}
