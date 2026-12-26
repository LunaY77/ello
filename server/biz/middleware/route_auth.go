package middleware

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// RouteMiddlewareConfig bundles the shared authentication, write-drain, and
// idempotency dependencies consumed by generated public DI routers.
type RouteMiddlewareConfig struct {
	Verifier    TokenVerifier
	DrainCheck  DrainChecker
	Idempotency IdempotencyStore
}

// RoutePolicy captures the declarative per-RPC authentication, RBAC, scope,
// stream-ticket channel, idempotency, public drain-guard, and optional
// body-limit settings compiled from idl/public/*.proto (ello.auth.route_auth).
type RoutePolicy struct {
	Roles         []Role
	Scope         string
	Idempotent    bool
	StreamChannel string
	Public        bool
	DrainGuard    bool
	MaxBodyBytes  int64
}

// BuildRouteMiddleware assembles the ordered Hertz middleware chain for a
// single public control-plane RPC from cfg and policy.
//
// Ordering and fail-closed invariants:
//   - Public routes skip Bearer authentication and optionally attach
//     RequireWriteNotDraining followed by a per-route BodyLimit cap.
//   - Non-public routes with an empty Roles list fail closed with HTTP 403
//     FORBIDDEN so manually constructed empty policies can never bypass RBAC.
//   - Protected routes run Auth -> RequireRole -> RequireScope -> Idempotency
//     (when enabled) -> BodyLimit (when configured).
//   - When cfg.Verifier is nil (unit tests mounting handlers without auth),
//     auth/RBAC/scope middlewares are omitted for valid non-empty role policies
//     while Idempotency and BodyLimit continue to function.
func BuildRouteMiddleware(cfg RouteMiddlewareConfig, policy RoutePolicy) []app.HandlerFunc {
	if policy.Public {
		return buildPublicRouteMiddleware(cfg, policy)
	}
	if !hasConfiguredRole(policy.Roles) {
		return []app.HandlerFunc{denyUnconfiguredRoutePolicy()}
	}
	if cfg.Verifier == nil {
		return buildUnverifiedRouteMiddleware(cfg, policy)
	}
	var opts []AuthOption
	if ch := strings.TrimSpace(policy.StreamChannel); ch != "" {
		opts = append(opts, WithStreamChannel(ch))
	} else if cfg.DrainCheck != nil {
		opts = append(opts, WithDrainChecker(cfg.DrainCheck))
	}
	chain := make([]app.HandlerFunc, 0, 5)
	chain = append(chain, Auth(cfg.Verifier, opts...), RequireRole(policy.Roles...))
	if sc := strings.TrimSpace(policy.Scope); sc != "" {
		chain = append(chain, RequireScope(sc))
	}
	if policy.Idempotent && cfg.Idempotency != nil {
		chain = append(chain, Idempotency(cfg.Idempotency))
	}
	if policy.MaxBodyBytes > 0 {
		chain = append(chain, BodyLimit(BodyLimitConfig{DefaultMaxBytes: policy.MaxBodyBytes}))
	}
	return chain
}

func hasConfiguredRole(roles []Role) bool {
	for _, r := range roles {
		if strings.TrimSpace(string(r)) != "" {
			return true
		}
	}
	return false
}

func denyUnconfiguredRoutePolicy() app.HandlerFunc {
	return func(_ context.Context, c *app.RequestContext) {
		WriteError(c, errno.Forbidden.
			WithMessage("Route authorization policy requires explicit roles or public access.").
			WithDetails(map[string]string{"reason": "route_policy_missing_roles"}))
	}
}

func buildPublicRouteMiddleware(cfg RouteMiddlewareConfig, policy RoutePolicy) []app.HandlerFunc {
	chain := make([]app.HandlerFunc, 0, 2)
	if policy.DrainGuard && cfg.DrainCheck != nil {
		chain = append(chain, RequireWriteNotDraining(cfg.DrainCheck))
	}
	if policy.MaxBodyBytes > 0 {
		chain = append(chain, BodyLimit(BodyLimitConfig{DefaultMaxBytes: policy.MaxBodyBytes}))
	}
	if len(chain) == 0 {
		return nil
	}
	return chain
}

func buildUnverifiedRouteMiddleware(cfg RouteMiddlewareConfig, policy RoutePolicy) []app.HandlerFunc {
	chain := make([]app.HandlerFunc, 0, 2)
	if policy.Idempotent && cfg.Idempotency != nil {
		chain = append(chain, Idempotency(cfg.Idempotency))
	}
	if policy.MaxBodyBytes > 0 {
		chain = append(chain, BodyLimit(BodyLimitConfig{DefaultMaxBytes: policy.MaxBodyBytes}))
	}
	if len(chain) == 0 {
		return nil
	}
	return chain
}
