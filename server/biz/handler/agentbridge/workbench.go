package agentbridge

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

func toWorkbenchCallerScope(scope *workitem.InternalCallerScope) workbench.CallerScope {
	return workbench.CallerScope{
		RunID:     scope.RunID,
		SessionID: scope.SessionID,
		BotID:     scope.BotID,
		ProjectID: derefScopeStr(scope.ProjectID),
	}
}

func (h *Handler) requireWorkbenchService(c *app.RequestContext) (*workbench.Service, bool) {
	if h == nil || h.workbench == nil {
		WriteInternalError(
			c,
			http.StatusServiceUnavailable,
			"WORKBENCH_UNAVAILABLE",
			"WorkbenchService is not configured on this internal bridge.",
			true,
			nil,
		)
		return nil, false
	}
	return h.workbench, true
}

// InternalWorkbenchTerminalRun handles POST /internal/v1/workbench/terminal/run.
func (h *Handler) InternalWorkbenchTerminalRun(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchTerminalRunRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("cmd") {
		WriteDomainError(c, errno.ValidationError.WithMessage("cmd is required."))
		return
	}
	resp, err := svc.TerminalRun(ctx, toWorkbenchCallerScope(scope), workbench.SpaceTerminalRunRequest{
		Cmd:         req.GetCmd(),
		Name:        req.GetName(),
		Reuse:       boolWithDefault(req.Reuse, true),
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		Timeout:     durationFromOptionalSeconds(req.TimeoutSeconds),
		Lease:       proc.LeaseLevel(req.GetLease()),
		LeaseID:     req.GetLeaseId(),
		ItemID:      req.GetItemId(),
		Focus:       boolWithDefault(req.Focus, false),
		Split:       req.GetSplit(),
		Cwd:         req.GetCwd(),
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalWorkbenchBrowserOpen handles POST /internal/v1/workbench/browser/open.
func (h *Handler) InternalWorkbenchBrowserOpen(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchBrowserOpenRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("url") {
		WriteDomainError(c, errno.ValidationError.WithMessage("url is required."))
		return
	}
	resp, err := svc.BrowserOpen(ctx, toWorkbenchCallerScope(scope), workbench.SpaceBrowserOpenRequest{
		URL:         req.GetUrl(),
		Split:       req.GetSplit(),
		ReuseOrigin: boolWithDefault(req.ReuseOrigin, true),
		Focus:       boolWithDefault(req.Focus, true),
		Title:       req.GetTitle(),
		LeaseID:     req.GetLeaseId(),
		Summary:     req.GetSummary(),
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalWorkbenchFileOpen handles POST /internal/v1/workbench/file/open.
func (h *Handler) InternalWorkbenchFileOpen(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchFileOpenRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("path") {
		WriteDomainError(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	resp, err := svc.FileOpen(ctx, toWorkbenchCallerScope(scope), workbench.SpaceFileOpenRequest{
		Path:       req.GetPath(),
		Line:       intPtrFromInt32(req.Line),
		Mode:       req.GetMode(),
		Split:      req.GetSplit(),
		Focus:      boolWithDefault(req.Focus, true),
		Title:      req.GetTitle(),
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalWorkbenchStage handles POST /internal/v1/workbench/stage.
func (h *Handler) InternalWorkbenchStage(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchStageRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	if !fields.Has("cmd") {
		WriteDomainError(c, errno.ValidationError.WithMessage("cmd is required."))
		return
	}
	stageLease := proc.LeaseLevel(req.GetLease())
	if !fields.Has("lease") || stageLease == "" {
		stageLease = proc.LeaseLevelAcceptance
	}
	resp, err := svc.Stage(ctx, toWorkbenchCallerScope(scope), workbench.SpaceStageRequest{
		Cmd:         req.GetCmd(),
		Name:        req.GetName(),
		Reuse:       boolWithDefault(req.Reuse, true),
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		URL:         req.GetUrl(),
		Timeout:     durationFromOptionalSeconds(req.TimeoutSeconds),
		Lease:       stageLease,
		ItemID:      req.GetItemId(),
		Split:       req.GetSplit(),
		ReuseOrigin: boolWithDefault(req.ReuseOrigin, true),
		Focus:       boolWithDefault(req.Focus, true),
		Title:       req.GetTitle(),
		Summary:     req.GetSummary(),
		Cwd:         req.GetCwd(),
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalWorkbenchList handles GET /internal/v1/workbench/list.
func (h *Handler) InternalWorkbenchList(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchListRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.ListSpace(ctx, toWorkbenchCallerScope(scope), req.GetBotId(), req.GetSessionId())
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

// InternalWorkbenchCleanup handles POST /internal/v1/workbench/cleanup.
func (h *Handler) InternalWorkbenchCleanup(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchCleanupRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.Cleanup(ctx, toWorkbenchCallerScope(scope), workbench.SpaceCleanupRequest{
		LeaseID:   req.GetLeaseId(),
		AllOwned:  req.GetAllOwned(),
		BotID:     req.GetBotId(),
		SessionID: req.GetSessionId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}
