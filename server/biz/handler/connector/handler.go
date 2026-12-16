package connector

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	svc "github.com/LunaY77/ello/server/biz/service/connector"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	callerScopeReqKey     = "ello.internal_caller_scope"
	maxWebhookBodyBytes   = 1 << 20 // 1 MiB cap for incoming GitHub webhook payloads
	defaultConnectorLimit = 50
	maxConnectorLimit     = 200
)

type callerScopeCtxKey int

const callerScopeKey callerScopeCtxKey = 1

// Config injects domain services and middleware ports into Handler.
type Config struct {
	Manager          *svc.Manager
	GitHub           *svc.GitHubService
	Verifier         mw.TokenVerifier
	DrainChecker     mw.DrainChecker
	IdempotencyStore mw.IdempotencyStore
	Redactor         svc.SecretRedactor
}

// Handler wires the 18 public connector routes and 4 internal GitHub routes.
type Handler struct {
	manager      *svc.Manager
	github       *svc.GitHubService
	verifier     mw.TokenVerifier
	drainChecker mw.DrainChecker
	idemStore    mw.IdempotencyStore
	redactor     svc.SecretRedactor
}

// NewHandler constructs a thin Connector Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		manager:      cfg.Manager,
		github:       cfg.GitHub,
		verifier:     cfg.Verifier,
		drainChecker: cfg.DrainChecker,
		idemStore:    cfg.IdempotencyStore,
		redactor:     cfg.Redactor,
	}
}

// RegisterRoutes mounts all 17 RBAC-protected connector control-plane routes
// (local_admin and ui_client only; execution_node rejected with 403) and the
// 1 HMAC-authenticated GitHub webhook route onto r.
func (h *Handler) RegisterRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	base := make([]app.HandlerFunc, 0, len(extraMW)+3)
	base = append(base, extraMW...)
	if h.verifier != nil {
		var authOpts []mw.AuthOption
		if h.drainChecker != nil {
			authOpts = append(authOpts, mw.WithDrainChecker(h.drainChecker))
		}
		base = append(base, mw.Auth(h.verifier, authOpts...))
	}
	base = append(base, mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient))

	withBase := func(fn app.HandlerFunc) []app.HandlerFunc {
		chain := make([]app.HandlerFunc, 0, len(base)+1)
		chain = append(chain, base...)
		return append(chain, fn)
	}
	withIdem := func(fn app.HandlerFunc) []app.HandlerFunc {
		chain := make([]app.HandlerFunc, 0, len(base)+2)
		chain = append(chain, base...)
		if h.idemStore != nil {
			chain = append(chain, mw.Idempotency(h.idemStore))
		}
		return append(chain, fn)
	}

	// 17 management control-plane routes.
	r.GET("/v1/connectors", withBase(h.ListConnectors)...)
	r.POST("/v1/connectors", withIdem(h.CreateConnector)...)
	r.GET("/v1/connectors/:cid", withBase(h.GetConnector)...)
	r.PATCH("/v1/connectors/:cid", withBase(h.UpdateConnector)...)
	r.DELETE("/v1/connectors/:cid", withBase(h.DeleteConnector)...)

	r.POST("/v1/connectors/:cid/start", withBase(h.StartConnector)...)
	r.POST("/v1/connectors/:cid/stop", withBase(h.StopConnector)...)
	r.POST("/v1/connectors/:cid/reconnect", withBase(h.ReconnectConnector)...)
	r.POST("/v1/connectors/:cid/probe", withBase(h.ProbeConnector)...)

	r.GET("/v1/connectors/:cid/whitelist", withBase(h.ListWhitelist)...)
	r.POST("/v1/connectors/:cid/whitelist", withBase(h.UpsertWhitelistMember)...)
	r.DELETE("/v1/connectors/:cid/whitelist/:peer_id", withBase(h.RemoveWhitelistMember)...)

	r.GET("/v1/connectors/:cid/bot-acl", withBase(h.ListBotACL)...)
	r.POST("/v1/connectors/:cid/bot-acl", withBase(h.GrantBotACLPost)...)
	r.PUT("/v1/connectors/:cid/bot-acl/:bot_id", withBase(h.GrantBotACLPut)...)
	r.DELETE("/v1/connectors/:cid/bot-acl/:bot_id", withBase(h.RevokeBotACL)...)

	r.GET("/v1/connectors/:cid/github/status", withBase(h.GetGitHubStatus)...)

	// 1 direct GitHub webhook route: authenticated via X-Hub-Signature-256 HMAC-SHA256
	// without Bearer token middleware, protected by body limit and drain guard.
	webhookChain := make([]app.HandlerFunc, 0, len(extraMW)+3)
	webhookChain = append(webhookChain, extraMW...)
	if h.drainChecker != nil {
		webhookChain = append(webhookChain, mw.RequireWriteNotDraining(h.drainChecker))
	}
	webhookChain = append(webhookChain, mw.BodyLimit(mw.BodyLimitConfig{DefaultMaxBytes: maxWebhookBodyBytes}), h.ReceiveGitHubWebhook)
	r.POST("/v1/connectors/:cid/webhooks/github", webhookChain...)
}

// RegisterInternalRoutes mounts all 4 local-only Internal Agent Bridge GitHub routes.
func (h *Handler) RegisterInternalRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	withMW := func(fn app.HandlerFunc) []app.HandlerFunc {
		chain := make([]app.HandlerFunc, 0, len(extraMW)+1)
		chain = append(chain, extraMW...)
		return append(chain, fn)
	}
	r.GET("/internal/v1/github/status", withMW(h.InternalGitHubStatus)...)
	r.GET("/internal/v1/github/pr", withMW(h.InternalGitHubPRView)...)
	r.POST("/internal/v1/github/watch-pr", withMW(h.InternalGitHubWatchPR)...)
	r.DELETE("/internal/v1/github/watch-pr/:wait_id", withMW(h.InternalGitHubCancelWatchPR)...)
}

// SetCallerScope attaches the authenticated internal run token scope to c.
func SetCallerScope(c *app.RequestContext, scope *svc.CallerScope) {
	if c != nil && scope != nil {
		c.Set(callerScopeReqKey, scope)
	}
}

// WithCallerScope attaches the authenticated internal run token scope to ctx.
func WithCallerScope(ctx context.Context, scope *svc.CallerScope) context.Context {
	return context.WithValue(ctx, callerScopeKey, scope)
}

func resolveCallerScope(ctx context.Context, c *app.RequestContext) (*svc.CallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(callerScopeReqKey); ok {
			if s, ok2 := v.(*svc.CallerScope); ok2 && s != nil {
				return s, true
			}
			if b, ok2 := v.(*botsvc.InternalCallerScope); ok2 && b != nil {
				return &svc.CallerScope{
					RunID:      b.RunID,
					SessionID:  b.SessionID,
					BotID:      b.BotID,
					ProjectID:  b.ProjectID,
					SwarmID:    b.SwarmID,
					DispatchID: b.DispatchID,
				}, true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(callerScopeKey).(*svc.CallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

// WriteInternalError writes a structured Internal Agent Bridge error envelope.
func WriteInternalError(c *app.RequestContext, status int, errorCode, message string, retryable bool, details map[string]string) {
	if details == nil {
		details = map[string]string{}
	}
	c.Response.Header.Set("Content-Type", "application/json; charset=utf-8")
	c.AbortWithStatusJSON(status, InternalErrorResponse{
		OK:        false,
		ErrorCode: errorCode,
		Message:   message,
		Retryable: retryable,
		Details:   details,
	})
}

func (h *Handler) activeRedactor() svc.SecretRedactor {
	if h.redactor != nil {
		return h.redactor
	}
	if h.manager != nil {
		return h.manager.Redactor()
	}
	return nil
}

func (h *Handler) redactText(text string) string {
	if text == "" {
		return text
	}
	if r := h.activeRedactor(); r != nil {
		return r.RedactText(text)
	}
	return text
}

func (h *Handler) sanitizeError(err error) errno.ErrNo {
	e := errno.FromError(err)
	if r := h.activeRedactor(); r != nil {
		e.Message = r.RedactText(e.Message)
		if len(e.Details) > 0 {
			redacted := make(map[string]string, len(e.Details))
			for k, v := range e.Details {
				redacted[k] = r.RedactText(v)
			}
			e.Details = redacted
		}
	}
	return e
}

func (h *Handler) writeError(c *app.RequestContext, err error) {
	pack.Error(c, h.sanitizeError(err))
}

func (h *Handler) writeInternalDomainError(c *app.RequestContext, err error) {
	e := h.sanitizeError(err)
	WriteInternalError(c, e.HTTPStatus, e.Key, e.Message, e.Retryable, e.Details)
}

func (h *Handler) requireInternalScope(ctx context.Context, c *app.RequestContext) (*svc.CallerScope, bool) {
	scope, ok := resolveCallerScope(ctx, c)
	if !ok {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.", false, nil)
		return nil, false
	}
	if strings.TrimSpace(scope.BotID) == "" {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Authenticated run token scope is missing bot_id.", false, nil)
		return nil, false
	}
	if err := assertScopeHeadersMatch(c, scope); err != nil {
		h.writeInternalDomainError(c, err)
		return nil, false
	}
	return scope, true
}

func assertScopeHeadersMatch(c *app.RequestContext, scope *svc.CallerScope) error {
	checks := [][2]string{
		{"X-Ello-Run-Id", scope.RunID},
		{"X-Ello-Session-Id", scope.SessionID},
		{"X-Ello-Bot-Id", scope.BotID},
		{"X-Ello-Swarm-Id", derefTrimmed(scope.SwarmID)},
		{"X-Ello-Dispatch-Id", derefTrimmed(scope.DispatchID)},
		{"X-Ello-Project-Id", derefTrimmed(scope.ProjectID)},
	}
	for _, pair := range checks {
		provided := strings.TrimSpace(string(c.Request.Header.Peek(pair[0])))
		if provided != "" && provided != pair[1] {
			return errno.SwarmScopeForbidden.
				WithMessage(fmt.Sprintf("Header %q does not match the authenticated run token scope.", strings.ToLower(pair[0]))).
				WithDetails(map[string]string{
					"header":   strings.ToLower(pair[0]),
					"expected": pair[1],
				})
		}
	}
	return nil
}

func (h *Handler) checkDraining() bool {
	if h.drainChecker != nil && h.drainChecker.IsDraining() {
		return true
	}
	return h.manager != nil && h.manager.IsDraining()
}

func rejectNullFields(fields pack.FieldSet, baseErr errno.ErrNo, keys ...string) error {
	for _, k := range keys {
		if fields.IsNull(k) {
			return baseErr.WithMessage(fmt.Sprintf("Field %q cannot be null.", k)).
				WithDetails(map[string]string{"field": k})
		}
	}
	return nil
}

func validatePageLimit(raw *int) (int, error) {
	if raw == nil {
		return defaultConnectorLimit, nil
	}
	if *raw < 1 || *raw > maxConnectorLimit {
		return 0, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxConnectorLimit))
	}
	return *raw, nil
}

func derefTrimmed(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
