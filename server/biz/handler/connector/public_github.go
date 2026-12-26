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

// callerPublicConnectorAgentScope returns (scope, true, nil) when authenticated
// as RoleAgentRun, (nil, false, nil) for operator callers, or (nil, true, 403)
// if a RoleAgentRun principal lacks a bound Bot ID.
func callerPublicConnectorAgentScope(ctx context.Context, c *app.RequestContext) (*conncore.CallerScope, bool, error) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false, nil
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" {
		return nil, true, errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
	}
	return connScopeFromAgentScope(scope), true, nil
}

// GetGitHubStatus handles GET /v1/github/status.
// RoleAgentRun callers are validated against the per-Bot GitHub access policy
// and recorded in the connector audit log.
func (h *Handler) GetGitHubStatus(ctx context.Context, c *app.RequestContext) {
	if err := h.requireGitHub(false); err != nil {
		h.writeError(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *connmodel.PublicGitHubStatusRequest) (conngh.ConnectorStatusView, error) {
		scope, check, err := h.authorizePublicGitHubAgent(ctx, c, "github.status", "")
		if err != nil {
			return conngh.ConnectorStatusView{}, err
		}
		view, err := h.github.BuildStatus(ctx, conngh.StatusOptions{
			RequireWorkflowScope: req.GetRequireWorkflowScope(),
			FailOnAuthError:      true,
		})
		if err := h.finishPublicGitHubCall(ctx, scope, check, "github.status", view.Host, "ok", err); err != nil {
			return conngh.ConnectorStatusView{}, err
		}
		if view.Error != nil && *view.Error != "" {
			safe := h.redactText(*view.Error)
			view.Error = &safe
		}
		return view, nil
	})
}

// GetGitHubPR handles GET /v1/github/pr.
func (h *Handler) GetGitHubPR(ctx context.Context, c *app.RequestContext) {
	if err := h.requireGitHub(false); err != nil {
		h.writeError(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *connmodel.PublicGitHubPRRequest) (conngh.PRViewResult, error) {
		ref := strings.TrimSpace(req.GetRef())
		if ref == "" {
			return conngh.PRViewResult{}, errno.GitHubValidationError.WithMessage("Query parameter 'ref' is required.")
		}
		scope, check, err := h.authorizePublicGitHubAgent(ctx, c, "github.pr_view", ref)
		if err != nil {
			return conngh.PRViewResult{}, err
		}
		host := strings.TrimSpace(req.GetHost())
		if host == "" {
			host = "github.com"
		}
		res, err := h.github.ViewPR(ctx, ref, host, req.GetRefresh())
		targetRef := ref
		detail := ""
		if err == nil {
			targetRef = fmt.Sprintf("%s/%s#%d", res.Snapshot.Owner, res.Snapshot.Repo, res.Snapshot.Number)
			detail = res.Snapshot.State
		}
		if err := h.finishPublicGitHubCall(ctx, scope, check, "github.pr_view", targetRef, detail, err); err != nil {
			return conngh.PRViewResult{}, err
		}
		return res, nil
	})
}

// WatchGitHubPR handles POST /v1/github/watch-pr (HTTP 201 Created).
func (h *Handler) WatchGitHubPR(ctx context.Context, c *app.RequestContext) {
	if err := h.requireGitHub(true); err != nil {
		h.writeError(c, err)
		return
	}
	var req connmodel.PublicGitHubWatchPRRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.execWatchGitHubPR(ctx, c, &req, fields)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.Created(c, view)
}

func (h *Handler) execWatchGitHubPR(
	ctx context.Context,
	c *app.RequestContext,
	req *connmodel.PublicGitHubWatchPRRequest,
	fields pack.FieldSet,
) (conngh.WatchPRView, error) {
	if err := rejectNullFields(fields, errno.ValidationError, "subject", "timeout_seconds", "max_fix", "fix_attempt", "host"); err != nil {
		return conngh.WatchPRView{}, err
	}
	subject := strings.TrimSpace(req.GetSubject())
	if subject == "" {
		return conngh.WatchPRView{}, errno.GitHubValidationError.WithMessage("subject is required.")
	}
	scope, check, err := h.authorizePublicGitHubAgent(ctx, c, "github.watch_pr", subject)
	if err != nil {
		return conngh.WatchPRView{}, err
	}
	targetBotID, sessPtr, err := h.resolveWatchPRTarget(ctx, scope, check, subject, strings.TrimSpace(req.GetBot()))
	if err != nil {
		return conngh.WatchPRView{}, err
	}
	host := strings.TrimSpace(req.GetHost())
	if host == "" {
		host = "github.com"
	}
	view, err := h.github.WatchPR(ctx, conngh.WatchPRInput{
		Subject:                   subject,
		BotID:                     targetBotID,
		SessionID:                 sessPtr,
		WorkItemID:                req.ItemId,
		TimeoutSeconds:            int32OrDefault(req.TimeoutSeconds, conngh.DefaultWatchPRTimeoutSeconds),
		MaxFix:                    int32OrDefault(req.MaxFix, 2),
		FixAttempt:                int32OrDefault(req.FixAttempt, 1),
		Host:                      host,
		Prompt:                    req.Prompt,
		EnforceWorkItemWriteScope: scope != nil,
	})
	targetRef := subject
	if err == nil {
		targetRef = view.Subject
	}
	if err := h.finishPublicGitHubCall(ctx, scope, check, "github.watch_pr", targetRef, view.WaitID, err); err != nil {
		return conngh.WatchPRView{}, err
	}
	return view, nil
}

func (h *Handler) resolveWatchPRTarget(
	ctx context.Context,
	scope *conncore.CallerScope,
	check conncore.GitHubAccessCheckResult,
	subject, rawBot string,
) (botID string, sessionID *string, err error) {
	if scope == nil {
		if rawBot == "" {
			return "", nil, errno.GitHubValidationError.WithMessage("bot is required when registering watch-pr as an operator.")
		}
		resolvedID, rErr := h.github.ResolveBotIdentifier(ctx, rawBot)
		if rErr != nil {
			return "", nil, rErr
		}
		return resolvedID, nil, nil
	}
	if rawBot != "" && rawBot != scope.BotID {
		resolvedID, rErr := h.github.ResolveBotIdentifier(ctx, rawBot)
		if rErr != nil {
			h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeError, rErr.Error())
			return "", nil, rErr
		}
		if resolvedID != scope.BotID {
			denied := errno.GitHubForbiddenOperation.WithMessage("Cannot register watch-pr for a different bot than the authenticated scope.")
			h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeDenied, denied.Message)
			return "", nil, denied
		}
	}
	if s := strings.TrimSpace(scope.SessionID); s != "" {
		sessionID = &s
	}
	return scope.BotID, sessionID, nil
}

// CancelGitHubWatchPR handles DELETE /v1/github/watch-pr/:wait_id.
func (h *Handler) CancelGitHubWatchPR(ctx context.Context, c *app.RequestContext) {
	if err := h.requireGitHub(true); err != nil {
		h.writeError(c, err)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *connmodel.PublicGitHubCancelWatchPRRequest) (conngh.CancelWatchResult, error) {
		scope, check, err := h.authorizePublicGitHubAgent(ctx, c, "github.unwatch_pr", req.GetWaitId())
		if err != nil {
			return conngh.CancelWatchResult{}, err
		}
		var cancelled conngh.CancelWatchResult
		if scope != nil {
			cancelled, err = h.github.CancelWatchPR(ctx, req.GetWaitId(), scope.BotID)
		} else {
			cancelled, err = h.github.CancelWatchPRAdmin(ctx, req.GetWaitId())
		}
		targetRef := req.GetWaitId()
		if err == nil {
			targetRef = cancelled.ID
		}
		if err := h.finishPublicGitHubCall(ctx, scope, check, "github.unwatch_pr", targetRef, cancelled.State, err); err != nil {
			return conngh.CancelWatchResult{}, err
		}
		return cancelled, nil
	})
}

func (h *Handler) requireGitHub(checkDraining bool) error {
	if h.github == nil {
		return errno.ServiceUnavailable.WithMessage("GitHub service is not configured.")
	}
	if checkDraining && h.checkDraining() {
		return errno.ServerDraining
	}
	return nil
}

func (h *Handler) authorizePublicGitHubAgent(
	ctx context.Context,
	c *app.RequestContext,
	operation, targetRef string,
) (*conncore.CallerScope, conncore.GitHubAccessCheckResult, error) {
	scope, isAgent, err := callerPublicConnectorAgentScope(ctx, c)
	if err != nil || !isAgent {
		return nil, conncore.GitHubAccessCheckResult{}, err
	}
	check, err := h.checkGitHubBotAccess(ctx, scope.BotID)
	if err != nil {
		return nil, conncore.GitHubAccessCheckResult{}, h.sanitizeError(err)
	}
	if !check.Allowed {
		h.recordGitHubAudit(ctx, check, scope, operation, targetRef, conncore.AuditOutcomeDenied, "blocked by github allowlist policy")
		return nil, check, h.sanitizeError(conncore.ErrGitHubBotForbidden.WithDetails(map[string]string{
			"bot_id": scope.BotID,
			"mode":   check.Mode,
		}))
	}
	return scope, check, nil
}

func (h *Handler) finishPublicGitHubCall(
	ctx context.Context,
	scope *conncore.CallerScope,
	check conncore.GitHubAccessCheckResult,
	operation, targetRef, okDetail string,
	err error,
) error {
	if err != nil {
		if scope != nil {
			h.recordGitHubAudit(ctx, check, scope, operation, targetRef, conncore.AuditOutcomeError, err.Error())
		}
		return h.sanitizeError(err)
	}
	if scope != nil {
		h.recordGitHubAudit(ctx, check, scope, operation, targetRef, conncore.AuditOutcomeAllowed, okDetail)
	}
	return nil
}

func int32OrDefault(raw *int32, defaultVal int) int {
	if raw == nil {
		return defaultVal
	}
	return int(*raw)
}

func (h *Handler) checkGitHubBotAccess(ctx context.Context, botID string) (conncore.GitHubAccessCheckResult, error) {
	if h.manager != nil {
		return h.manager.CheckGitHubBotAccess(ctx, botID)
	}
	if h.github != nil {
		return h.github.CheckBotAccess(ctx, botID)
	}
	return conncore.GitHubAccessCheckResult{Allowed: true, Mode: conncore.GitHubPolicyModeAll}, nil
}

func (h *Handler) listConnectorAuditLogs(ctx context.Context, filter conncore.AuditLogFilter) (*conncore.AuditLogPage, error) {
	if h.manager != nil {
		return h.manager.ListAuditLogs(ctx, filter)
	}
	if h.github != nil {
		return h.github.ListAuditLogs(ctx, filter)
	}
	return nil, errno.ServiceUnavailable.WithMessage("Connector storage is not configured.")
}

func (h *Handler) recordGitHubAudit(
	ctx context.Context,
	check conncore.GitHubAccessCheckResult,
	scope *conncore.CallerScope,
	operation string,
	targetRef string,
	outcome conncore.AuditOutcome,
	detail string,
) {
	if scope == nil {
		return
	}
	var sessPtr, runPtr, refPtr *string
	if s := strings.TrimSpace(scope.SessionID); s != "" {
		sessPtr = &s
	}
	if r := strings.TrimSpace(scope.RunID); r != "" {
		runPtr = &r
	}
	if t := strings.TrimSpace(targetRef); t != "" {
		refPtr = &t
	}
	in := conncore.AuditLogInput{
		ConnectorID:   check.ConnectorID,
		ConnectorKind: conngh.KindGitHub,
		BotID:         scope.BotID,
		BotName:       check.BotName,
		SessionID:     sessPtr,
		RunID:         runPtr,
		Operation:     operation,
		TargetRef:     refPtr,
		Outcome:       outcome,
		Detail:        detail,
	}
	if h.manager != nil {
		_ = h.manager.RecordAuditLog(ctx, h.activeRedactor(), in)
		return
	}
	if h.github != nil {
		_ = h.github.RecordAuditLog(ctx, h.activeRedactor(), in)
	}
}
