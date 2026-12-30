package workspacert

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	wsrtmodel "github.com/LunaY77/ello/server/biz/model/public/workspacert"
	"github.com/LunaY77/ello/server/biz/pack"
	wswb "github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

func (h *Handler) requireWorkbench(c *app.RequestContext) (*wswb.Service, bool) {
	if h == nil || h.workbench == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("WorkbenchService is not configured."))
		return nil, false
	}
	return h.workbench, true
}

// resolveWorkbenchCaller builds a CallerScope for unified /v1/workbench/*
// requests. RoleAgentRun callers are strictly locked to their verified
// AgentScope; local_admin and ui_client callers supply target bot_id and
// session_id (with optional worktree_id).
func resolveWorkbenchCaller(
	ctx context.Context,
	c *app.RequestContext,
	reqBotID, reqSessionID, reqWorktreeID string,
	requireTargetForAdmin bool,
) (wswb.CallerScope, error) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if ok && principal != nil && principal.IsAgentRun() {
		scope := principal.AgentScope
		if scope == nil {
			scope, _ = middleware.AgentScopeFromRequest(ctx, c)
		}
		if scope == nil || strings.TrimSpace(scope.BotID) == "" || strings.TrimSpace(scope.SessionID) == "" {
			return wswb.CallerScope{}, errno.AuthForbidden.WithMessage("Authenticated agent run scope is required.")
		}
		var projID, wtID, swarmID string
		if scope.ProjectID != nil {
			projID = strings.TrimSpace(*scope.ProjectID)
		}
		if scope.WorktreeID != nil {
			wtID = strings.TrimSpace(*scope.WorktreeID)
		}
		if scope.SwarmID != nil {
			swarmID = strings.TrimSpace(*scope.SwarmID)
		}
		return wswb.CallerScope{
			RunID:      strings.TrimSpace(scope.RunID),
			SessionID:  strings.TrimSpace(scope.SessionID),
			BotID:      strings.TrimSpace(scope.BotID),
			ProjectID:  projID,
			WorktreeID: wtID,
			SwarmID:    swarmID,
			IsAgentRun: true,
		}, nil
	}

	botID := strings.TrimSpace(reqBotID)
	sessionID := strings.TrimSpace(reqSessionID)
	if requireTargetForAdmin && (botID == "" || sessionID == "") {
		return wswb.CallerScope{}, errno.ValidationError.WithMessage("bot_id and session_id are required for operator workbench requests.")
	}
	return wswb.CallerScope{
		SessionID:  sessionID,
		BotID:      botID,
		WorktreeID: strings.TrimSpace(reqWorktreeID),
	}, nil
}

// WorkbenchList handles GET /v1/workbench/list.
func (h *Handler) WorkbenchList(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchListRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), "", false)
	if err != nil {
		pack.Error(c, err)
		return
	}
	includeExited, err := parseWorkbenchBoolQuery(c, "include_exited", "all")
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.ListSpaceWithOptions(ctx, caller, wswb.SpaceListOptions{
		BotID:         req.GetBotId(),
		SessionID:     req.GetSessionId(),
		IncludeExited: includeExited,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WorkbenchTerminalRun handles POST /v1/workbench/terminals/run.
func (h *Handler) WorkbenchTerminalRun(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchTerminalRunRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("cmd") {
		pack.Error(c, errno.ValidationError.WithMessage("cmd is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	tailLines, err := boundedInt("tail_lines", req.TailLines, 0, 0, wswb.MaxTerminalReadLines)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.TerminalRun(ctx, caller, wswb.SpaceTerminalRunRequest{
		Cmd:         req.GetCmd(),
		Name:        req.GetName(),
		Reuse:       boolOrDefault(req.Reuse, true),
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		WaitExit:    boolOrDefault(req.WaitExit, false),
		TailLines:   tailLines,
		Timeout:     durationFromOptSeconds(req.TimeoutSeconds),
		Lease:       proc.LeaseLevel(req.GetLease()),
		LeaseID:     req.GetLeaseId(),
		ItemID:      req.GetItemId(),
		Focus:       boolOrDefault(req.Focus, false),
		Split:       req.GetSplit(),
		Cwd:         req.GetCwd(),
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WorkbenchTerminalRead handles GET /v1/workbench/terminals/read.
func (h *Handler) WorkbenchTerminalRead(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchTerminalReadRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	termID := strings.TrimSpace(req.GetTerminalId())
	if termID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("terminal_id is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	lines, err := boundedInt("lines", req.Lines, wswb.DefaultTerminalReadLines, 1, wswb.MaxTerminalReadLines)
	if err != nil {
		pack.Error(c, err)
		return
	}
	probeLines := lines
	if lines < wswb.MaxTerminalReadLines {
		probeLines = lines + 1
	}
	resp, err := svc.TerminalRead(ctx, caller, wswb.SpaceTerminalReadRequest{
		TerminalID: termID,
		Lines:      probeLines,
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	output, truncated := clipWorkbenchTailLines(resp.TailOutput, lines)
	pack.OK(c, &wsrtmodel.WorkbenchTerminalReadResponse{
		Ok:         resp.OK,
		TerminalId: resp.TerminalID,
		Name:       resp.Name,
		Cmd:        resp.Cmd,
		Alive:      resp.Alive,
		Pgid:       clampInt32(resp.PGID),
		ExitCode:   int32PtrFromInt(resp.ExitCode),
		Ports:      intSliceToInt32(resp.Ports),
		TailOutput: output,
		Output:     output,
		Truncated:  truncated,
		LeaseId:    nonEmptyPtr(resp.LeaseID),
		StartedAt:  resp.StartedAt,
	})
}

// WorkbenchTerminalWait handles POST /v1/workbench/terminals/wait.
func (h *Handler) WorkbenchTerminalWait(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchTerminalWaitRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	termID := strings.TrimSpace(req.GetTerminalId())
	if !fields.Has("terminal_id") || termID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("terminal_id is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	timeoutPtr, err := resolveWorkbenchWaitTimeout(req.TimeoutSec, req.TimeoutSeconds)
	if err != nil {
		pack.Error(c, err)
		return
	}
	lines, err := resolveWorkbenchWaitLines(req.TailLines, req.Lines)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.TerminalWait(ctx, caller, wswb.SpaceTerminalWaitRequest{
		TerminalID:  termID,
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		WaitExit:    boolOrDefault(req.WaitExit, false),
		Timeout:     durationFromOptSeconds(timeoutPtr),
		Lines:       lines,
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WorkbenchTerminalKill handles POST /v1/workbench/terminals/kill.
func (h *Handler) WorkbenchTerminalKill(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchTerminalKillRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	termID := strings.TrimSpace(req.GetTerminalId())
	if !fields.Has("terminal_id") || termID == "" {
		pack.Error(c, errno.ValidationError.WithMessage("terminal_id is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.TerminalKill(ctx, caller, wswb.SpaceTerminalKillRequest{
		TerminalID: termID,
		Grace:      durationFromOptSeconds(req.GraceSeconds),
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	releasedLeases := []string{}
	if resp.LeaseReleased && strings.TrimSpace(resp.LeaseID) != "" {
		releasedLeases = []string{resp.LeaseID}
	}
	pack.OK(c, &wsrtmodel.WorkbenchTerminalKillResponse{
		Ok:               resp.OK,
		TerminalId:       resp.TerminalID,
		Name:             resp.Name,
		Killed:           resp.Killed,
		Pgid:             clampInt32(resp.PGID),
		ExitCode:         int32PtrFromInt(resp.ExitCode),
		LeaseId:          nonEmptyPtr(resp.LeaseID),
		LeaseReleased:    resp.LeaseReleased,
		ReleasedLeaseIds: releasedLeases,
		ReleasedPorts:    intSliceToInt32(resp.ReleasedPorts),
	})
}

// WorkbenchBrowserOpen handles POST /v1/workbench/browser/open.
func (h *Handler) WorkbenchBrowserOpen(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchBrowserOpenRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("url") {
		pack.Error(c, errno.ValidationError.WithMessage("url is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.BrowserOpen(ctx, caller, wswb.SpaceBrowserOpenRequest{
		URL:         req.GetUrl(),
		Split:       req.GetSplit(),
		ReuseOrigin: boolOrDefault(req.ReuseOrigin, true),
		Focus:       boolOrDefault(req.Focus, true),
		NoOpen:      boolOrDefault(req.NoOpen, false),
		Title:       req.GetTitle(),
		LeaseID:     req.GetLeaseId(),
		Summary:     req.GetSummary(),
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WorkbenchFileOpen handles POST /v1/workbench/file/open.
func (h *Handler) WorkbenchFileOpen(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchFileOpenRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("path") {
		pack.Error(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.FileOpen(ctx, caller, wswb.SpaceFileOpenRequest{
		Path:       req.GetPath(),
		Line:       intPtrFromInt32(req.Line),
		Mode:       req.GetMode(),
		Split:      req.GetSplit(),
		Focus:      boolOrDefault(req.Focus, true),
		Title:      req.GetTitle(),
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WorkbenchStage handles POST /v1/workbench/stage.
func (h *Handler) WorkbenchStage(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchStageRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("cmd") {
		pack.Error(c, errno.ValidationError.WithMessage("cmd is required."))
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), req.GetWorktreeId(), true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	stageLease := proc.LeaseLevel(req.GetLease())
	if !fields.Has("lease") || stageLease == "" {
		stageLease = proc.LeaseLevelAcceptance
	}
	resp, err := svc.Stage(ctx, caller, wswb.SpaceStageRequest{
		Cmd:         req.GetCmd(),
		Name:        req.GetName(),
		Reuse:       boolOrDefault(req.Reuse, true),
		WaitPort:    intPtrFromInt32(req.WaitPort),
		WaitHTTP:    req.GetWaitHttp(),
		WaitPattern: req.GetWaitPattern(),
		URL:         req.GetUrl(),
		Timeout:     durationFromOptSeconds(req.TimeoutSeconds),
		Lease:       stageLease,
		ItemID:      req.GetItemId(),
		Split:       req.GetSplit(),
		ReuseOrigin: boolOrDefault(req.ReuseOrigin, true),
		Focus:       boolOrDefault(req.Focus, true),
		NoOpen:      boolOrDefault(req.NoOpen, false),
		Title:       req.GetTitle(),
		Summary:     req.GetSummary(),
		Cwd:         req.GetCwd(),
		BotID:       req.GetBotId(),
		SessionID:   req.GetSessionId(),
		WorktreeID:  req.GetWorktreeId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// WorkbenchCleanup handles POST /v1/workbench/cleanup.
func (h *Handler) WorkbenchCleanup(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchCleanupRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	caller, err := resolveWorkbenchCaller(ctx, c, req.GetBotId(), req.GetSessionId(), "", true)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := svc.Cleanup(ctx, caller, wswb.SpaceCleanupRequest{
		LeaseID:   req.GetLeaseId(),
		AllOwned:  req.GetAllOwned(),
		BotID:     req.GetBotId(),
		SessionID: req.GetSessionId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// FocusWorkbench handles POST /v1/workbench/focus.
// It enforces anti-focus-hijack boundaries (RoleAgentRun and non-local/non-admin
// callers are locked to focus=false), validates target existence and scope
// isolation, broadcasts a transient ui.navigate Global SSE event when a GUI
// subscriber is online, and awaits optional acknowledgement.
func (h *Handler) FocusWorkbench(ctx context.Context, c *app.RequestContext) {
	svc, ok := h.requireWorkbench(c)
	if !ok {
		return
	}
	var req wsrtmodel.WorkbenchFocusRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("target_type") || strings.TrimSpace(req.GetTargetType()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("target_type is required."))
		return
	}

	caller, err := resolveFocusCaller(ctx, c)
	if err != nil {
		pack.Error(c, err)
		return
	}

	resp, err := svc.Focus(ctx, caller, wswb.FocusRequest{
		TargetType: req.GetTargetType(),
		TargetID:   req.GetTargetId(),
		BotID:      req.GetBotId(),
		SessionID:  req.GetSessionId(),
		WorktreeID: req.GetWorktreeId(),
		FilePath:   req.GetFilePath(),
		Line:       intPtrFromInt32(req.Line),
		URL:        req.GetUrl(),
		Tab:        req.GetTab(),
		Focus:      boolOrDefault(req.Focus, false),
		RequestID:  req.GetRequestId(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, &wsrtmodel.WorkbenchFocusResponse{
		Ok:               resp.OK,
		RequestId:        resp.RequestID,
		TargetType:       resp.TargetType,
		TargetId:         resp.TargetID,
		Focus:            resp.Focus,
		DeliveredToGui:   resp.DeliveredToGUI,
		AckStatus:        resp.AckStatus,
		AllowedLocalRoot: resp.AllowedLocalRoot,
	})
}

func resolveFocusCaller(ctx context.Context, c *app.RequestContext) (wswb.FocusCaller, error) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if ok && principal != nil && principal.IsAgentRun() {
		scope := principal.AgentScope
		if scope == nil {
			scope, _ = middleware.AgentScopeFromRequest(ctx, c)
		}
		if scope == nil || strings.TrimSpace(scope.BotID) == "" || strings.TrimSpace(scope.SessionID) == "" {
			return wswb.FocusCaller{}, errno.AuthForbidden.WithMessage("Authenticated agent run scope is required.")
		}
		var projID, wtID, swarmID string
		if scope.ProjectID != nil {
			projID = strings.TrimSpace(*scope.ProjectID)
		}
		if scope.WorktreeID != nil {
			wtID = strings.TrimSpace(*scope.WorktreeID)
		}
		if scope.SwarmID != nil {
			swarmID = strings.TrimSpace(*scope.SwarmID)
		}
		return wswb.FocusCaller{
			IsAgentRun: true,
			AllowFocus: false,
			BotID:      strings.TrimSpace(scope.BotID),
			SessionID:  strings.TrimSpace(scope.SessionID),
			RunID:      strings.TrimSpace(scope.RunID),
			ProjectID:  projID,
			WorktreeID: wtID,
			SwarmID:    swarmID,
		}, nil
	}

	addr, isUnix, peerOK := middleware.ExtractRealClientIP(c)
	isLocalPeer := isUnix || (peerOK && addr.IsLoopback())
	allowFocus := ok && principal != nil && principal.Role == middleware.RoleLocalAdmin && isLocalPeer
	return wswb.FocusCaller{
		IsAgentRun: false,
		AllowFocus: allowFocus,
	}, nil
}

func parseWorkbenchBoolQuery(c *app.RequestContext, keys ...string) (bool, error) {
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

func clipWorkbenchTailLines(raw string, limit int) (output string, truncated bool) {
	if raw == "" {
		return "", false
	}
	lines := strings.Split(raw, "\n")
	if limit < wswb.MaxTerminalReadLines && len(lines) > limit {
		return strings.Join(lines[len(lines)-limit:], "\n"), true
	}
	if limit >= wswb.MaxTerminalReadLines && len(lines) >= wswb.MaxTerminalReadLines {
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
		return nil, errno.ValidationError.WithMessage("timeout_sec must be > 0 and <= 300 seconds.")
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
	return boundedInt("tail_lines", chosen, wswb.DefaultTerminalReadLines, 1, wswb.MaxTerminalReadLines)
}

func durationFromOptSeconds(sec *float64) time.Duration {
	if sec == nil || *sec <= 0 {
		return 0
	}
	return time.Duration(*sec * float64(time.Second))
}

func intPtrFromInt32(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func clampInt32(v int) int32 {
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
	n := clampInt32(*v)
	return &n
}

func intSliceToInt32(vals []int) []int32 {
	out := make([]int32, len(vals))
	for i, v := range vals {
		out[i] = clampInt32(v)
	}
	return out
}
