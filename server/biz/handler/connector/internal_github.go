package connector

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/connectorbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	conngh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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

// enforceGitHubBotAccess validates the per-Bot GitHub credential policy and
// records a denied audit log entry when blocked by an allowlist policy.
func (h *Handler) enforceGitHubBotAccess(
	ctx context.Context,
	c *app.RequestContext,
	scope *conncore.CallerScope,
	operation string,
	targetRef string,
) (conncore.GitHubAccessCheckResult, bool) {
	check, err := h.checkGitHubBotAccess(ctx, scope.BotID)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return conncore.GitHubAccessCheckResult{}, false
	}
	if !check.Allowed {
		h.recordGitHubAudit(ctx, check, scope, operation, targetRef, conncore.AuditOutcomeDenied, "blocked by github allowlist policy")
		h.writeInternalDomainError(c, conncore.ErrGitHubBotForbidden.WithDetails(map[string]string{
			"bot_id": scope.BotID,
			"mode":   check.Mode,
		}))
		return check, false
	}
	return check, true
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

// InternalGitHubStatus handles GET /internal/v1/github/status.
func (h *Handler) InternalGitHubStatus(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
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
	check, allowed := h.enforceGitHubBotAccess(ctx, c, scope, "github.status", "")
	if !allowed {
		return
	}
	view, err := h.github.BuildStatus(ctx, conngh.StatusOptions{
		RequireWorkflowScope: req.GetRequireWorkflowScope(),
		FailOnAuthError:      true,
	})
	if err != nil {
		h.recordGitHubAudit(ctx, check, scope, "github.status", "", conncore.AuditOutcomeError, err.Error())
		h.writeInternalDomainError(c, err)
		return
	}
	if view.Error != nil && *view.Error != "" {
		safe := h.redactText(*view.Error)
		view.Error = &safe
	}
	h.recordGitHubAudit(ctx, check, scope, "github.status", view.Host, conncore.AuditOutcomeAllowed, "ok")
	pack.OK(c, view)
}

// InternalGitHubPRView handles GET /internal/v1/github/pr.
func (h *Handler) InternalGitHubPRView(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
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
	ref := strings.TrimSpace(req.GetRef())
	if ref == "" {
		h.writeInternalDomainError(c, errno.GitHubValidationError.WithMessage("Query parameter 'ref' is required."))
		return
	}
	check, allowed := h.enforceGitHubBotAccess(ctx, c, scope, "github.pr_view", ref)
	if !allowed {
		return
	}
	host := strings.TrimSpace(req.GetHost())
	if host == "" {
		host = "github.com"
	}
	res, err := h.github.ViewPR(ctx, ref, host, req.GetRefresh())
	if err != nil {
		h.recordGitHubAudit(ctx, check, scope, "github.pr_view", ref, conncore.AuditOutcomeError, err.Error())
		h.writeInternalDomainError(c, err)
		return
	}
	canonicalRef := fmt.Sprintf("%s/%s#%d", res.Snapshot.Owner, res.Snapshot.Repo, res.Snapshot.Number)
	h.recordGitHubAudit(ctx, check, scope, "github.pr_view", canonicalRef, conncore.AuditOutcomeAllowed, res.Snapshot.State)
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
	subject := strings.TrimSpace(req.GetSubject())
	if subject == "" {
		h.writeInternalDomainError(c, errno.GitHubValidationError.WithMessage("subject is required."))
		return
	}
	check, allowed := h.enforceGitHubBotAccess(ctx, c, scope, "github.watch_pr", subject)
	if !allowed {
		return
	}

	// Allow --bot as caller Bot ID or Bot Name/@Name. If the specified bot does
	// not exist, return 404 RESOURCE_NOT_FOUND; only return 403 when the resolved
	// bot exists and differs from the authenticated caller scope.
	targetBotID := scope.BotID
	if req.Bot != nil && strings.TrimSpace(*req.Bot) != "" {
		rawBot := strings.TrimSpace(*req.Bot)
		if rawBot != scope.BotID {
			resolvedID, rErr := h.github.ResolveBotIdentifier(ctx, rawBot)
			if rErr != nil {
				h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeError, rErr.Error())
				h.writeInternalDomainError(c, rErr)
				return
			}
			if resolvedID != scope.BotID {
				errForbidden := errno.GitHubForbiddenOperation.WithMessage("Cannot register watch-pr for a different bot than the authenticated scope.")
				h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeDenied, errForbidden.Message)
				h.writeInternalDomainError(c, errForbidden)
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
		Subject:                   subject,
		BotID:                     targetBotID,
		SessionID:                 sessPtr,
		WorkItemID:                req.ItemId,
		TimeoutSeconds:            timeoutSec,
		MaxFix:                    maxFix,
		FixAttempt:                fixAttempt,
		Host:                      host,
		Prompt:                    req.Prompt,
		EnforceWorkItemWriteScope: true,
	})
	if err != nil {
		h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", subject, conncore.AuditOutcomeError, err.Error())
		h.writeInternalDomainError(c, err)
		return
	}
	h.recordGitHubAudit(ctx, check, scope, "github.watch_pr", view.Subject, conncore.AuditOutcomeAllowed, view.WaitID)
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
	check, allowed := h.enforceGitHubBotAccess(ctx, c, scope, "github.unwatch_pr", req.GetWaitId())
	if !allowed {
		return
	}
	cancelled, err := h.github.CancelWatchPR(ctx, req.GetWaitId(), scope.BotID)
	if err != nil {
		h.recordGitHubAudit(ctx, check, scope, "github.unwatch_pr", req.GetWaitId(), conncore.AuditOutcomeError, err.Error())
		h.writeInternalDomainError(c, err)
		return
	}
	h.recordGitHubAudit(ctx, check, scope, "github.unwatch_pr", cancelled.ID, conncore.AuditOutcomeAllowed, cancelled.State)
	pack.OK(c, cancelled)
}

// InternalListGitHubAudit handles GET /internal/v1/github/audit, strictly
// returning GitHub invocation audit rows belonging to scope.BotID.
func (h *Handler) InternalListGitHubAudit(ctx context.Context, c *app.RequestContext) {
	scope, ok := h.requireInternalScope(ctx, c)
	if !ok {
		return
	}
	var req bridgemodel.InternalListGitHubAuditRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	limit, err := validatePageLimit32(req.Limit)
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	page, err := h.listConnectorAuditLogs(ctx, conncore.AuditLogFilter{
		Kind:    conngh.KindGitHub,
		BotID:   scope.BotID,
		Outcome: req.GetOutcome(),
		Cursor:  req.GetCursor(),
		Limit:   limit,
	})
	if err != nil {
		h.writeInternalDomainError(c, err)
		return
	}
	items := make([]*bridgemodel.InternalGitHubAuditLogView, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, &bridgemodel.InternalGitHubAuditLogView{
			Id:            it.ID,
			ConnectorId:   it.ConnectorID,
			ConnectorKind: it.ConnectorKind,
			BotId:         it.BotID,
			BotName:       it.BotName,
			SessionId:     it.SessionID,
			RunId:         it.RunID,
			Operation:     it.Operation,
			TargetRef:     it.TargetRef,
			Outcome:       it.Outcome,
			Detail:        it.Detail,
			CreatedAt:     it.CreatedAt,
		})
	}
	pack.OK(c, &bridgemodel.InternalListGitHubAuditResponse{
		Ok:         true,
		Items:      items,
		NextCursor: page.NextCursor,
		HasMore:    page.HasMore,
	})
}
