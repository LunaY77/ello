package agentbridge

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
)

// RunTokenVerifier validates a single-run ELLO_RUN_TOKEN on the local-only
// Internal Agent Bridge listener and returns the bound caller scope.
type RunTokenVerifier interface {
	VerifyRunToken(ctx context.Context, rawToken string) (*botsvc.InternalCallerScope, error)
}

// MiddlewareConfig holds security middlewares mounted exclusively on the local
// Internal Agent Bridge routes (/internal/v1/*).
type MiddlewareConfig struct {
	RunTokens   RunTokenVerifier
	Idempotency mw.IdempotencyStore
}

var (
	mwMu  sync.RWMutex
	mwCfg MiddlewareConfig
)

// ConfigureMiddleware sets the middlewares attached when Register(r) runs.
func ConfigureMiddleware(cfg MiddlewareConfig) {
	mwMu.Lock()
	mwCfg = cfg
	mwMu.Unlock()
}

func currentMwConfig() MiddlewareConfig {
	mwMu.RLock()
	cfg := mwCfg
	mwMu.RUnlock()
	return cfg
}

func internalBridgeAuthMw() []app.HandlerFunc {
	cfg := currentMwConfig()
	chain := []app.HandlerFunc{requireRunTokenMiddleware(cfg.RunTokens)}
	if cfg.Idempotency != nil {
		chain = append(chain, mw.Idempotency(cfg.Idempotency))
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
		c.Next(bridgehandler.WithCallerScope(ctx, scope))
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

func rootMw() []app.HandlerFunc                        { return nil }
func _internalMw() []app.HandlerFunc                   { return nil }
func _v1Mw() []app.HandlerFunc                         { return internalBridgeAuthMw() }
func _askuserMw() []app.HandlerFunc                    { return nil }
func _memoryMw() []app.HandlerFunc                     { return nil }
func _searchmemoryMw() []app.HandlerFunc               { return nil }
func _internallistworkitemsMw() []app.HandlerFunc      { return nil }
func _internalcreateworkitemMw() []app.HandlerFunc     { return nil }
func _botsMw() []app.HandlerFunc                       { return nil }
func _createbotofferMw() []app.HandlerFunc             { return nil }
func _itemsMw() []app.HandlerFunc                      { return nil }
func _internalgetworkitemMw() []app.HandlerFunc        { return nil }
func _internalupdateworkitemMw() []app.HandlerFunc     { return nil }
func _item_idMw() []app.HandlerFunc                    { return nil }
func _internaladdworkitemcommentMw() []app.HandlerFunc { return nil }
func _internaladdworkitemlinkMw() []app.HandlerFunc    { return nil }
func _readmemoryMw() []app.HandlerFunc                 { return nil }
func _writememoryMw() []app.HandlerFunc                { return nil }

func _internallistworktreesMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _workbenchMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalworkbenchcleanupMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalworkbenchlistMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalworkbenchstageMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _browserMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalworkbenchbrowseropenMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _fileMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalworkbenchfileopenMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _terminalMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalworkbenchterminalrunMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _worktreeMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalcreateworktreeMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalhandoverworktreeMw() []app.HandlerFunc {
	// your code...
	return nil
}

func _internalreleaseworktreeMw() []app.HandlerFunc {
	// your code...
	return nil
}
