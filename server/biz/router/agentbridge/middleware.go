package agentbridge

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
)

// RunTokenVerifier validates a single-run ELLO_RUN_TOKEN on the local-only
// Internal Agent Bridge listener and returns the bound caller scope.
type RunTokenVerifier interface {
	VerifyRunToken(ctx context.Context, rawToken string) (*workitem.InternalCallerScope, error)
}

// MiddlewareConfig holds security middlewares mounted exclusively on the local
// Internal Agent Bridge routes (/internal/v1/*).
type MiddlewareConfig struct {
	RunTokens   RunTokenVerifier
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all 21 Internal Agent Bridge routes onto r with
// explicit dependency injection, Run Token authentication, 6-header scope
// anti-forgery validation, and optional idempotency replay protection.
func RegisterProtected(r *server.Hertz, h ServiceHandler, cfg MiddlewareConfig) {
	RegisterWithMiddleware(r, h, nil, AuthMiddleware(cfg)...)
}

// AuthMiddleware builds the Run Token authentication, 6-header scope
// anti-forgery, and optional idempotency middleware chain shared across all
// local-only Internal Agent Bridge domains.
func AuthMiddleware(cfg MiddlewareConfig) []app.HandlerFunc {
	return cfg.authMw()
}

func (cfg MiddlewareConfig) authMw() []app.HandlerFunc {
	chain := []app.HandlerFunc{requireRunTokenMiddleware(cfg.RunTokens)}
	if cfg.Idempotency != nil {
		chain = append(chain, middleware.Idempotency(cfg.Idempotency))
	}
	return chain
}

func requireRunTokenMiddleware(verifier RunTokenVerifier) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if verifier == nil {
			bridgehandler.WriteInternalError(
				c,
				http.StatusServiceUnavailable,
				"INTERNAL_BRIDGE_NOT_CONFIGURED",
				"Internal bridge run token verifier is not configured.",
				false,
				nil,
			)
			return
		}
		token, ok := extractBearerToken(string(c.Request.Header.Peek("Authorization")))
		if !ok {
			bridgehandler.WriteInternalError(
				c,
				http.StatusUnauthorized,
				"INVALID_RUN_TOKEN",
				"Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.",
				false,
				nil,
			)
			return
		}
		scope, err := verifier.VerifyRunToken(ctx, token)
		if err != nil || scope == nil {
			bridgehandler.WriteInternalError(
				c,
				http.StatusUnauthorized,
				"INVALID_RUN_TOKEN",
				"Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.",
				false,
				nil,
			)
			return
		}
		if err := bridgehandler.AssertScopeHeadersMatch(c, scope); err != nil {
			bridgehandler.WriteDomainError(c, err)
			return
		}
		bridgehandler.SetCallerScope(c, scope)
		nextCtx := bridgehandler.WithCallerScope(ctx, scope)
		nextCtx = middleware.WithAgentScope(nextCtx, &middleware.AgentScope{
			RunID:      scope.RunID,
			SessionID:  scope.SessionID,
			BotID:      scope.BotID,
			ProjectID:  scope.ProjectID,
			WorktreeID: scope.WorktreeID,
			SwarmID:    scope.SwarmID,
			DispatchID: scope.DispatchID,
		})
		c.Next(nextCtx)
	}
}

func extractBearerToken(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parts := strings.SplitN(trimmed, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}
