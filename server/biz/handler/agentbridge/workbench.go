package agentbridge

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

func toWorkbenchCallerScope(scope *botsvc.InternalCallerScope) wsrt.WorkbenchCallerScope {
	return wsrt.WorkbenchCallerScope{
		RunID:     scope.RunID,
		SessionID: scope.SessionID,
		BotID:     scope.BotID,
		ProjectID: derefScopeStr(scope.ProjectID),
	}
}

func (h *Handler) requireWorkbenchService(c *app.RequestContext) (*wsrt.WorkbenchService, bool) {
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

func durationFromOptionalSeconds(sec *float64) time.Duration {
	if sec == nil || *sec <= 0 {
		return 0
	}
	return time.Duration(*sec * float64(time.Second))
}

func boolWithDefault(v *bool, defaultVal bool) bool {
	if v == nil {
		return defaultVal
	}
	return *v
}

// InternalWorkbenchTerminalRun handles POST /internal/v1/workbench/terminal/run (INTERNAL-032).
func (h *Handler) InternalWorkbenchTerminalRun(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var body struct {
		Cmd            string   `json:"cmd"`
		Name           string   `json:"name"`
		Reuse          *bool    `json:"reuse"`
		WaitPort       *int     `json:"wait_port"`
		WaitHTTP       string   `json:"wait_http"`
		WaitPattern    string   `json:"wait_pattern"`
		TimeoutSeconds *float64 `json:"timeout_seconds"`
		Lease          string   `json:"lease"`
		LeaseID        string   `json:"lease_id"`
		ItemID         string   `json:"item_id"`
		Focus          *bool    `json:"focus"`
		Split          string   `json:"split"`
		Cwd            string   `json:"cwd"`
		BotID          string   `json:"bot_id"`
		SessionID      string   `json:"session_id"`
		WorktreeID     string   `json:"worktree_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "cmd") {
		writeDomainError(c, errno.ValidationError.WithMessage("cmd is required."))
		return
	}
	resp, err := svc.TerminalRun(ctx, toWorkbenchCallerScope(scope), wsrt.SpaceTerminalRunRequest{
		Cmd:         body.Cmd,
		Name:        body.Name,
		Reuse:       boolWithDefault(body.Reuse, true),
		WaitPort:    body.WaitPort,
		WaitHTTP:    body.WaitHTTP,
		WaitPattern: body.WaitPattern,
		Timeout:     durationFromOptionalSeconds(body.TimeoutSeconds),
		Lease:       proc.LeaseLevel(body.Lease),
		LeaseID:     body.LeaseID,
		ItemID:      body.ItemID,
		Focus:       boolWithDefault(body.Focus, false),
		Split:       body.Split,
		Cwd:         body.Cwd,
		BotID:       body.BotID,
		SessionID:   body.SessionID,
		WorktreeID:  body.WorktreeID,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalWorkbenchBrowserOpen handles POST /internal/v1/workbench/browser/open (INTERNAL-027).
func (h *Handler) InternalWorkbenchBrowserOpen(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var body struct {
		URL         string `json:"url"`
		Split       string `json:"split"`
		ReuseOrigin *bool  `json:"reuse_origin"`
		Focus       *bool  `json:"focus"`
		Title       string `json:"title"`
		LeaseID     string `json:"lease_id"`
		Summary     string `json:"summary"`
		BotID       string `json:"bot_id"`
		SessionID   string `json:"session_id"`
		WorktreeID  string `json:"worktree_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "url") {
		writeDomainError(c, errno.ValidationError.WithMessage("url is required."))
		return
	}
	resp, err := svc.BrowserOpen(ctx, toWorkbenchCallerScope(scope), wsrt.SpaceBrowserOpenRequest{
		URL:         body.URL,
		Split:       body.Split,
		ReuseOrigin: boolWithDefault(body.ReuseOrigin, true),
		Focus:       boolWithDefault(body.Focus, true),
		Title:       body.Title,
		LeaseID:     body.LeaseID,
		Summary:     body.Summary,
		BotID:       body.BotID,
		SessionID:   body.SessionID,
		WorktreeID:  body.WorktreeID,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalWorkbenchFileOpen handles POST /internal/v1/workbench/file/open (INTERNAL-029).
func (h *Handler) InternalWorkbenchFileOpen(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var body struct {
		Path       string `json:"path"`
		Line       *int   `json:"line"`
		Mode       string `json:"mode"`
		Split      string `json:"split"`
		Focus      *bool  `json:"focus"`
		Title      string `json:"title"`
		BotID      string `json:"bot_id"`
		SessionID  string `json:"session_id"`
		WorktreeID string `json:"worktree_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "path") {
		writeDomainError(c, errno.ValidationError.WithMessage("path is required."))
		return
	}
	resp, err := svc.FileOpen(ctx, toWorkbenchCallerScope(scope), wsrt.SpaceFileOpenRequest{
		Path:       body.Path,
		Line:       body.Line,
		Mode:       body.Mode,
		Split:      body.Split,
		Focus:      boolWithDefault(body.Focus, true),
		Title:      body.Title,
		BotID:      body.BotID,
		SessionID:  body.SessionID,
		WorktreeID: body.WorktreeID,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalWorkbenchStage handles POST /internal/v1/workbench/stage (INTERNAL-031).
func (h *Handler) InternalWorkbenchStage(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var body struct {
		Cmd            string   `json:"cmd"`
		Name           string   `json:"name"`
		Reuse          *bool    `json:"reuse"`
		WaitPort       *int     `json:"wait_port"`
		WaitHTTP       string   `json:"wait_http"`
		WaitPattern    string   `json:"wait_pattern"`
		URL            string   `json:"url"`
		TimeoutSeconds *float64 `json:"timeout_seconds"`
		Lease          string   `json:"lease"`
		ItemID         string   `json:"item_id"`
		Split          string   `json:"split"`
		ReuseOrigin    *bool    `json:"reuse_origin"`
		Focus          *bool    `json:"focus"`
		Title          string   `json:"title"`
		Summary        string   `json:"summary"`
		Cwd            string   `json:"cwd"`
		BotID          string   `json:"bot_id"`
		SessionID      string   `json:"session_id"`
		WorktreeID     string   `json:"worktree_id"`
	}
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	if !hasRawField(raw, "cmd") || !hasRawField(raw, "url") {
		writeDomainError(c, errno.ValidationError.WithMessage("cmd and url are required."))
		return
	}
	resp, err := svc.Stage(ctx, toWorkbenchCallerScope(scope), wsrt.SpaceStageRequest{
		Cmd:         body.Cmd,
		Name:        body.Name,
		Reuse:       boolWithDefault(body.Reuse, true),
		WaitPort:    body.WaitPort,
		WaitHTTP:    body.WaitHTTP,
		WaitPattern: body.WaitPattern,
		URL:         body.URL,
		Timeout:     durationFromOptionalSeconds(body.TimeoutSeconds),
		Lease:       proc.LeaseLevel(body.Lease),
		ItemID:      body.ItemID,
		Split:       body.Split,
		ReuseOrigin: boolWithDefault(body.ReuseOrigin, true),
		Focus:       boolWithDefault(body.Focus, true),
		Title:       body.Title,
		Summary:     body.Summary,
		Cwd:         body.Cwd,
		BotID:       body.BotID,
		SessionID:   body.SessionID,
		WorktreeID:  body.WorktreeID,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalWorkbenchList handles GET /internal/v1/workbench/list (INTERNAL-030).
func (h *Handler) InternalWorkbenchList(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	resp, err := svc.ListSpace(
		ctx,
		toWorkbenchCallerScope(scope),
		string(c.QueryArgs().Peek("bot_id")),
		string(c.QueryArgs().Peek("session_id")),
	)
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// InternalWorkbenchCleanup handles POST /internal/v1/workbench/cleanup (INTERNAL-028).
func (h *Handler) InternalWorkbenchCleanup(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	svc, ok := h.requireWorkbenchService(c)
	if !ok {
		return
	}
	var body struct {
		LeaseID   string `json:"lease_id"`
		AllOwned  bool   `json:"all_owned"`
		BotID     string `json:"bot_id"`
		SessionID string `json:"session_id"`
	}
	if len(bytes.TrimSpace(c.Request.Body())) > 0 {
		if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
			writeDomainError(c, err)
			return
		}
	}
	resp, err := svc.Cleanup(ctx, toWorkbenchCallerScope(scope), wsrt.SpaceCleanupRequest{
		LeaseID:   body.LeaseID,
		AllOwned:  body.AllOwned,
		BotID:     body.BotID,
		SessionID: body.SessionID,
	})
	if err != nil {
		writeDomainError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
