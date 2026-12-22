package agentbridge

import (
	"context"
	"math"
	"net/http"
	"strings"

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
	tailLines, err := boundedInt("tail_lines", req.TailLines, 0, 0, workbench.MaxTerminalReadLines)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.TerminalRun(ctx, toWorkbenchCallerScope(scope), workbench.SpaceTerminalRunRequest{
		Cmd:         req.GetCmd(),
		Name:        req.GetName(),
		Reuse:       boolWithDefault(req.Reuse, true),
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		WaitExit:    boolWithDefault(req.WaitExit, false),
		TailLines:   tailLines,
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

// InternalWorkbenchTerminalRead handles GET /internal/v1/workbench/terminal/read.
func (h *Handler) InternalWorkbenchTerminalRead(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchTerminalReadRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	termID := strings.TrimSpace(req.GetTerminalId())
	if termID == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("terminal_id is required."))
		return
	}
	lines, err := boundedInt("lines", req.Lines, workbench.DefaultTerminalReadLines, 1, workbench.MaxTerminalReadLines)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	probeLines := lines
	if lines < workbench.MaxTerminalReadLines {
		probeLines = lines + 1
	}
	resp, err := svc.TerminalRead(ctx, toWorkbenchCallerScope(scope), workbench.SpaceTerminalReadRequest{
		TerminalID: termID,
		Lines:      probeLines,
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	output, truncated := clipTerminalTailLines(resp.TailOutput, lines)
	pack.OK(c, &bridgemodel.InternalWorkbenchTerminalReadResponse{
		Ok:         resp.OK,
		TerminalId: resp.TerminalID,
		Name:       resp.Name,
		Cmd:        resp.Cmd,
		Alive:      resp.Alive,
		Pgid:       clampIntToInt32(resp.PGID),
		ExitCode:   int32PtrFromInt(resp.ExitCode),
		Ports:      intSliceToInt32(resp.Ports),
		TailOutput: output,
		Output:     output,
		Truncated:  truncated,
		LeaseId:    nonEmptyPtr(resp.LeaseID),
		StartedAt:  resp.StartedAt,
	})
}

// InternalWorkbenchTerminalWait handles POST /internal/v1/workbench/terminal/wait.
func (h *Handler) InternalWorkbenchTerminalWait(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchTerminalWaitRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	termID := strings.TrimSpace(req.GetTerminalId())
	if !fields.Has("terminal_id") || termID == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("terminal_id is required."))
		return
	}
	timeoutPtr, err := resolveWorkbenchWaitTimeout(req.TimeoutSec, req.TimeoutSeconds)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	lines, err := resolveWorkbenchWaitLines(req.TailLines, req.Lines)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.TerminalWait(ctx, toWorkbenchCallerScope(scope), workbench.SpaceTerminalWaitRequest{
		TerminalID:  termID,
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		WaitExit:    boolWithDefault(req.WaitExit, false),
		Timeout:     durationFromOptionalSeconds(timeoutPtr),
		Lines:       lines,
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

// InternalWorkbenchTerminalKill handles POST /internal/v1/workbench/terminal/kill.
func (h *Handler) InternalWorkbenchTerminalKill(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var req bridgemodel.InternalWorkbenchTerminalKillRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	termID := strings.TrimSpace(req.GetTerminalId())
	if !fields.Has("terminal_id") || termID == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("terminal_id is required."))
		return
	}
	resp, err := svc.TerminalKill(ctx, toWorkbenchCallerScope(scope), workbench.SpaceTerminalKillRequest{
		TerminalID: termID,
		Grace:      durationFromOptionalSeconds(req.GraceSeconds),
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	releasedLeases := []string{}
	if resp.LeaseReleased && strings.TrimSpace(resp.LeaseID) != "" {
		releasedLeases = []string{resp.LeaseID}
	}
	pack.OK(c, &bridgemodel.InternalWorkbenchTerminalKillResponse{
		Ok:               resp.OK,
		TerminalId:       resp.TerminalID,
		Name:             resp.Name,
		Killed:           resp.Killed,
		Pgid:             clampIntToInt32(resp.PGID),
		ExitCode:         int32PtrFromInt(resp.ExitCode),
		LeaseId:          nonEmptyPtr(resp.LeaseID),
		LeaseReleased:    resp.LeaseReleased,
		ReleasedLeaseIds: releasedLeases,
		ReleasedPorts:    intSliceToInt32(resp.ReleasedPorts),
	})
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
		NoOpen:      boolWithDefault(req.NoOpen, false),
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
		NoOpen:      boolWithDefault(req.NoOpen, false),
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
	includeExited, err := parseOptionalWorkbenchBoolQuery(c, "include_exited", "all")
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	resp, err := svc.ListSpaceWithOptions(ctx, toWorkbenchCallerScope(scope), workbench.SpaceListOptions{
		BotID:         req.GetBotId(),
		SessionID:     req.GetSessionId(),
		IncludeExited: includeExited,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, resp)
}

func parseOptionalWorkbenchBoolQuery(c *app.RequestContext, keys ...string) (bool, error) {
	for _, key := range keys {
		raw := strings.TrimSpace(c.Query(key))
		if raw == "" {
			continue
		}
		switch strings.ToLower(raw) {
		case "true", "1":
			return true, nil
		case "false", "0":
			return false, nil
		default:
			return false, errno.ValidationError.WithMessage(key + " query parameter must be true or false.")
		}
	}
	return false, nil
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

func clipTerminalTailLines(raw string, limit int) (output string, truncated bool) {
	if raw == "" {
		return "", false
	}
	lines := strings.Split(raw, "\n")
	if limit < workbench.MaxTerminalReadLines && len(lines) > limit {
		return strings.Join(lines[len(lines)-limit:], "\n"), true
	}
	if limit >= workbench.MaxTerminalReadLines && len(lines) >= workbench.MaxTerminalReadLines {
		return raw, true
	}
	return raw, false
}

func resolveWorkbenchWaitTimeout(timeoutSec, timeoutSeconds *float64) (*float64, error) {
	if timeoutSec != nil && timeoutSeconds != nil && *timeoutSec != *timeoutSeconds {
		return nil, errno.ValidationError.WithMessage("Specify either timeout_sec or timeout_seconds, not conflicting values.")
	}
	chosen := timeoutSec
	if chosen == nil {
		chosen = timeoutSeconds
	}
	if chosen != nil && (*chosen <= 0 || *chosen > 300) {
		return nil, errno.ValidationError.WithMessage("timeout_sec must be between 0.5 and 300 seconds.")
	}
	return chosen, nil
}

func resolveWorkbenchWaitLines(tailLines, lines *int32) (int, error) {
	if tailLines != nil && lines != nil && *tailLines != *lines {
		return 0, errno.ValidationError.WithMessage("Specify either tail_lines or lines, not conflicting values.")
	}
	chosen := tailLines
	if chosen == nil {
		chosen = lines
	}
	return boundedInt("tail_lines", chosen, workbench.DefaultTerminalReadLines, 1, workbench.MaxTerminalReadLines)
}

func clampIntToInt32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

func int32PtrFromInt(v *int) *int32 {
	if v == nil {
		return nil
	}
	n := clampIntToInt32(*v)
	return &n
}

func intSliceToInt32(vals []int) []int32 {
	out := make([]int32, len(vals))
	for i, v := range vals {
		out[i] = clampIntToInt32(v)
	}
	return out
}
