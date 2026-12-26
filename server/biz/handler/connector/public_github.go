package connector

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	connmodel "github.com/LunaY77/ello/server/biz/model/public/connector"
	"github.com/LunaY77/ello/server/biz/pack"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	conngh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func resolvePublicConnectorAgentScope(ctx context.Context, c *app.RequestContext) (*conncore.CallerScope, bool) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" {
		return nil, true
	}
	return &conncore.CallerScope{
		RunID:      scope.RunID,
		SessionID:  scope.SessionID,
		BotID:      scope.BotID,
		ProjectID:  scope.ProjectID,
		SwarmID:    scope.SwarmID,
		DispatchID: scope.DispatchID,
	}, true
}

// GetGitHubStatus handles GET /v1/github/status.
// RoleAgentRun callers are validated against the per-Bot GitHub access policy
// and recorded in the connector audit log.
func (h *Handler) GetGitHubStatus(ctx context.Context, c *app.RequestContext) {
	if h.github == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("GitHub service is not configured."))
		return
	}
	var req connmodel.PublicGitHubStatusRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	scope, isAgent := resolvePublicConnectorAgentScope(ctx, c)
	var check conncore.GitHubAccessCheckResult
	if isAgent {
		if scope == nil {
			h.writeError(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		var allowed bool
		check, allowed = h.enforcePublicGitHubBotAccess(ctx, c, scope, "github.status", "")
		if !allowed {
			return
		}
	}
	view, err := h.github.BuildStatus(ctx, conngh.StatusOptions{
		RequireWorkflowScope: req.GetRequireWorkflowScope(),
		FailOnAuthError:      true,
	})
	if err != nil {
		if isAgent {
			h.recordGitHubAudit(ctx, check, scope, "github.status", "", conncore.AuditOutcomeError, err.Error())
		}
		h.writeError(c, err)
		return
	}
	if view.Error != nil && *view.Error != "" {
		safe := h.redactText(*view.Error)
		view.Error = &safe
	}
	if isAgent {
		h.recordGitHubAudit(ctx, check, scope, "github.status", view.Host, conncore.AuditOutcomeAllowed, "ok")
	}
	pack.OK(c, view)
}

// GetGitHubPR handles GET /v1/github/pr.
func (h *Handler) GetGitHubPR(ctx context.Context, c *app.RequestContext) {
	if h.github == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("GitHub service is not configured."))
		return
	}
	var req connmodel.PublicGitHubPRRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	ref := strings.TrimSpace(req.GetRef())
	if ref == "" {
		h.writeError(c, errno.GitHubValidationError.WithMessage("Query parameter 'ref' is required."))
		return
	}
	scope, isAgent := resolvePublicConnectorAgentScope(ctx, c)
	var check conncore.GitHubAccessCheckResult
	if isAgent {
		if scope == nil {
			h.writeError(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		var allowed bool
		check, allowed = h.enforcePublicGitHubBotAccess(ctx, c, scope, "github.pr_view", ref)
		if !allowed {
			return
		}
	}
	host := strings.TrimSpace(req.GetHost())
	if host == "" {
		host = "github.com"
	}
	res, err := h.github.ViewPR(ctx, ref, host, req.GetRefresh())
	if err != nil {
		if isAgent {
			h.recordGitHubAudit(ctx, check, scope, "github.pr_view", ref, conncore.AuditOutcomeError, err.Error())
		}
		h.writeError(c, err)
		return
	}
	if isAgent {
		canonicalRef := fmt.Sprintf("%s/%s#%d", res.Snapshot.Owner, res.Snapshot.Repo, res.Snapshot.Number)
		h.recordGitHubAudit(ctx, check, scope, "github.pr_view", canonicalRef, conncore.AuditOutcomeAllowed, res.Snapshot.State)
	}
	pack.OK(c, res)
}

// WatchGitHubPR handles POST /v1/github/watch-pr (HTTP 201 Created).
func (h *Handler) WatchGitHubPR(ctx context.Context, c *app.RequestContext) {
	if h.github == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("GitHub service is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req connmodel.PublicGitHubWatchPRRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "subject", "timeout_seconds", "max_fix", "fix_attempt", "host"); err != nil {
		h.writeError(c, err)
		return
	}
	subject := strings.TrimSpace(req.GetSubject())
	if subject == "" {
		h.writeError(c, errno.GitHubValidationError.WithMessage("subject is required."))
		return
	}

	scope, isAgent := resolvePublicConnectorAgentScope(ctx, c)
	var (
		check       conncore.GitHubAccessCheckResult
		targetBotID string
		sessPtr     *string
	)
	if isAgent {
		if scope == nil {
			h.writeError(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		var allowed bool
		check, allowed = h.enforcePublicGitHubBotAccess(ctx, c, scope, "github.watch_pr", subject)
		if !allowed {
			return
		}
		targetBotID = scope.BotID
		if req.Bot != nil && strings.TrimSpace(*req.Bot) != "" {
			rawBot := strings.TrimSpace(*req.Bot)
			if rawBot != scope.BotID {
				resolvedID, rErr := h.github.ResolveBotIdentifier(ctx, rawBot)
				if rErr != nil {
					h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeError, rErr.Error())
					h.writeError(c, rErr)
					return
				}
				if resolvedID != scope.BotID {
					errForbidden := errno.GitHubForbiddenOperation.WithMessage("Cannot register watch-pr for a different bot than the authenticated scope.")
					h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeDenied, errForbidden.Message)
					h.writeError(c, errForbidden)
					return
				}
			}
		}
		if s := strings.TrimSpace(scope.SessionID); s != "" {
			sessPtr = &s
		}
	} else {
		rawBot := ""
		if req.Bot != nil {
			rawBot = strings.TrimSpace(*req.Bot)
		}
		if rawBot == "" {
			h.writeError(c, errno.GitHubValidationError.WithMessage("bot is required when registering watch-pr as an operator."))
			return
		}
		resolvedID, rErr := h.github.ResolveBotIdentifier(ctx, rawBot)
		if rErr != nil {
			h.writeError(c, rErr)
			return
		}
		targetBotID = resolvedID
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

	view, err := h.github.WatchPR(ctx, conngh.WatchPRInput{
		Subject:                   subject,
		BotID:                     targetBotID,
		SessionID:                 sessPtr,
		WorkItemID:                req.ItemId,
		TimeoutSeconds:            timeoutSec,
		MaxFix:                    maxFix,
		FixAttempt:                fixAttempt,
		Host:                      host,
		Prompt:                    req.Prompt,
		EnforceWorkItemWriteScope: isAgent,
	})
	if err != nil {
		if isAgent {
			h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeError, err.Error())
		}
		h.writeError(c, err)
		return
	}
	if isAgent {
		h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", view.Subject, conncore.AuditOutcomeAllowed, view.WaitID)
	}
	pack.Created(c, view)
}

// CancelGitHubWatchPR handles DELETE /v1/github/watch-pr/:wait_id.
func (h *Handler) CancelGitHubWatchPR(ctx context.Context, c *app.RequestContext) {
	if h.github == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("GitHub service is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req connmodel.PublicGitHubCancelWatchPRRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	if scope, isAgent := resolvePublicConnectorAgentScope(ctx, c); isAgent {
		if scope == nil {
			h.writeError(c, errno.Forbidden.WithMessage("Authenticated agent run scope is required."))
			return
		}
		check, allowed := h.enforcePublicGitHubBotAccess(ctx, c, scope, "github.unwatch_pr", req.GetWaitId())
		if !allowed {
			return
		}
		cancelled, err := h.github.CancelWatchPR(ctx, req.GetWaitId(), scope.BotID)
		if err != nil {
			h.recordGitHubAudit(ctx, check, scope, "github.unwatch_pr", req.GetWaitId(), conncore.AuditOutcomeError, err.Error())
			h.writeError(c, err)
			return
		}
		h.recordGitHubAudit(ctx, check, scope, "github.unwatch_pr", cancelled.ID, conncore.AuditOutcomeAllowed, cancelled.State)
		pack.OK(c, cancelled)
		return
	}
	cancelled, err := h.github.CancelWatchPRAdmin(ctx, req.GetWaitId())
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, cancelled)
}

func (h *Handler) enforcePublicGitHubBotAccess(
	ctx context.Context,
	c *app.RequestContext,
	scope *conncore.CallerScope,
	operation string,
	targetRef string,
) (conncore.GitHubAccessCheckResult, bool) {
	check, err := h.checkGitHubBotAccess(ctx, scope.BotID)
	if err != nil {
		h.writeError(c, err)
		return conncore.GitHubAccessCheckResult{}, false
	}
	if !check.Allowed {
		h.recordGitHubAudit(ctx, check, scope, operation, targetRef, conncore.AuditOutcomeDenied, "blocked by github allowlist policy")
		h.writeError(c, conncore.ErrGitHubBotForbidden.WithDetails(map[string]string{
			"bot_id": scope.BotID,
			"mode":   check.Mode,
		}))
		return check, false
	}
	return check, true
}
