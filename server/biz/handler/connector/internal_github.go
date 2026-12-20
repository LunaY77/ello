package connector

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/connectorbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	conngh "github.com/LunaY77/ello/server/biz/service/connector/github"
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
	var req bridgemodel.InternalGitHubStatusRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	view, err := h.github.BuildStatus(ctx, conngh.StatusOptions{
		RequireWorkflowScope: req.GetRequireWorkflowScope(),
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
	var req bridgemodel.InternalGitHubPRRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.GetRef()) == "" {
		h.writeInternalDomainError(c, errno.GitHubValidationError.WithMessage("Query parameter 'ref' is required."))
		return
	}
	host := strings.TrimSpace(req.GetHost())
	if host == "" {
		host = "github.com"
	}
	res, err := h.github.ViewPR(ctx, req.GetRef(), host, req.GetRefresh())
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
	var req bridgemodel.InternalGitHubWatchPRRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "subject", "timeout_seconds", "max_fix", "fix_attempt", "host"); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	if strings.TrimSpace(req.GetSubject()) == "" {
		h.writeInternalDomainError(c, errno.GitHubValidationError.WithMessage("subject is required."))
		return
	}
	// Allow --bot as caller Bot ID or Bot Name/@Name, while strictly rejecting
	// watches targeting any bot outside the authenticated caller scope.
	targetBotID := scope.BotID
	if req.Bot != nil && strings.TrimSpace(*req.Bot) != "" {
		rawBot := strings.TrimSpace(*req.Bot)
		if rawBot != scope.BotID {
			resolvedID, rErr := h.github.ResolveBotIdentifier(ctx, rawBot)
			if rErr != nil || resolvedID != scope.BotID {
				h.writeInternalDomainError(c, errno.GitHubForbiddenOperation.WithMessage("Cannot register watch-pr for a different bot than the authenticated scope."))
				return
			}
		}
	}

	timeoutSec := conngh.DefaultWatchPRTimeoutSeconds
	if req.TimeoutSeconds != nil {
		timeoutSec = int(*req.TimeoutSeconds)
	}
	maxFix := 2
	if req.MaxFix != nil {
		maxFix = int(*req.MaxFix)
	}
	fixAttempt := 1
	if req.FixAttempt != nil {
		fixAttempt = int(*req.FixAttempt)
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

	view, err := h.github.WatchPR(ctx, conngh.WatchPRInput{
		Subject:        req.GetSubject(),
		BotID:          targetBotID,
		SessionID:      sessPtr,
		WorkItemID:     req.ItemId,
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
	var req bridgemodel.InternalGitHubCancelWatchPRRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	cancelled, err := h.github.CancelWatchPR(ctx, req.GetWaitId(), scope.BotID)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	pack.OK(c, cancelled)
}
