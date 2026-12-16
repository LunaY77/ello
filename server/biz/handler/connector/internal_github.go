package connector

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/connector"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalGitHubStatus handles GET /internal/v1/github/status.
func (h *Handler) InternalGitHubStatus(ctx context.Context, c *app.RequestContext) {
	if _, ok := h.requireInternalScope(ctx, c); !ok {
		return
	}
	if h.github == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "GITHUB_SERVICE_UNAVAILABLE", "GitHub service is not configured on internal bridge.", false, nil)
		return
	}
	var req InternalGitHubStatusRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	view, err := h.github.BuildStatus(ctx, svc.GitHubStatusOptions{
		RequireWorkflowScope: req.RequireWorkflowScope,
		FailOnAuthError:      true,
	})
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if view.Error != nil && *view.Error != "" {
		safe := h.redactText(*view.Error)
		view.Error = &safe
	}
	pack.OK(c, view)
}

// InternalGitHubPRView handles GET /internal/v1/github/pr.
func (h *Handler) InternalGitHubPRView(ctx context.Context, c *app.RequestContext) {
	if _, ok := h.requireInternalScope(ctx, c); !ok {
		return
	}
	if h.github == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "GITHUB_SERVICE_UNAVAILABLE", "GitHub service is not configured on internal bridge.", false, nil)
		return
	}
	var req InternalGitHubPRRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.Ref) == "" {
		h.writeInternalDomainError(c, errno.GitHubValidationError.WithMessage("Query parameter 'ref' is required."))
		return
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		host = "github.com"
	}
	res, err := h.github.ViewPR(ctx, req.Ref, host, req.Refresh)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, res)
}

// InternalGitHubWatchPR handles POST /internal/v1/github/watch-pr.
func (h *Handler) InternalGitHubWatchPR(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.github == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "GITHUB_SERVICE_UNAVAILABLE", "GitHub service is not configured on internal bridge.", false, nil)
		return
	}
	var req InternalWatchPRRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "subject", "timeout_seconds", "max_fix", "fix_attempt", "host"); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.Subject) == "" {
		h.writeInternalDomainError(c, errno.GitHubValidationError.WithMessage("subject is required."))
		return
	}
	// Prevent callers from registering watches on behalf of another bot.
	targetBotID := scope.BotID
	if req.Bot != nil && strings.TrimSpace(*req.Bot) != "" && strings.TrimSpace(*req.Bot) != scope.BotID {
		h.writeInternalDomainError(c, errno.GitHubForbiddenOperation.WithMessage("Cannot register watch-pr for a different bot than the authenticated scope."))
		return
	}

	timeoutSec := svc.DefaultWatchPRTimeoutSeconds
	if req.TimeoutSeconds != nil {
		timeoutSec = *req.TimeoutSeconds
	}
	maxFix := 2
	if req.MaxFix != nil {
		maxFix = *req.MaxFix
	}
	fixAttempt := 1
	if req.FixAttempt != nil {
		fixAttempt = *req.FixAttempt
	}
	host := "github.com"
	if req.Host != nil && strings.TrimSpace(*req.Host) != "" {
		host = strings.TrimSpace(*req.Host)
	}
	var sessPtr *string
	if strings.TrimSpace(scope.SessionID) != "" {
		s := strings.TrimSpace(scope.SessionID)
		sessPtr = &s
	}

	view, err := h.github.WatchPR(ctx, svc.WatchPRInput{
		Subject:        req.Subject,
		BotID:          targetBotID,
		SessionID:      sessPtr,
		WorkItemID:     req.ItemID,
		TimeoutSeconds: timeoutSec,
		MaxFix:         maxFix,
		FixAttempt:     fixAttempt,
		Host:           host,
		Prompt:         req.Prompt,
	})
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	pack.Created(c, view)
}

// InternalGitHubCancelWatchPR handles DELETE /internal/v1/github/watch-pr/:wait_id.
func (h *Handler) InternalGitHubCancelWatchPR(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	if h.github == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "GITHUB_SERVICE_UNAVAILABLE", "GitHub service is not configured on internal bridge.", false, nil)
		return
	}
	var req InternalCancelWatchPRRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	cancelled, err := h.github.CancelWatchPR(ctx, req.WaitID, scope.BotID)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, cancelled)
}
