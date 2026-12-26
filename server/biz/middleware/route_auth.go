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
	Verifier           TokenVerifier
	DrainCheck         DrainChecker
	Idempotency        IdempotencyStore
	IdempotencyHandler app.HandlerFunc
}

// NewRouteMiddlewareConfig constructs a RouteMiddlewareConfig with a single
// shared Idempotency middleware instance (and keyLocker) reused across every
// mounted route group.
func NewRouteMiddlewareConfig(
	verifier TokenVerifier,
	drainCheck DrainChecker,
	idempotency IdempotencyStore,
) RouteMiddlewareConfig {
	return RouteMiddlewareConfig{
		Verifier:    verifier,
		DrainCheck:  drainCheck,
		Idempotency: idempotency,
	}.WithSharedIdempotency()
}

// WithSharedIdempotency returns a copy of cfg whose IdempotencyHandler is
// initialized once from cfg.Idempotency so every route registered with the
// resulting config shares a single in-flight keyLocker instead of allocating a
// separate locker per route.
func (cfg RouteMiddlewareConfig) WithSharedIdempotency() RouteMiddlewareConfig {
	if cfg.IdempotencyHandler == nil && cfg.Idempotency != nil {
		cfg.IdempotencyHandler = Idempotency(cfg.Idempotency)
	}
	return cfg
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
// single control-plane RPC from cfg and policy.
//
// Ordering and fail-closed invariants:
//   - Public routes skip Bearer authentication and optionally attach
//     RequireWriteNotDraining followed by a per-route BodyLimit cap.
//   - Non-public routes with an empty Roles list fail closed with HTTP 403
//     auth.forbidden so manually constructed empty policies can never bypass RBAC.
//   - Non-public routes with a nil cfg.Verifier fail closed with HTTP 503
//     common.service_unavailable and never execute downstream handlers.
//   - Protected routes run Auth -> RequireRole -> RequireScope -> shared
//     Idempotency (when enabled) -> BodyLimit (when configured).
func BuildRouteMiddleware(cfg RouteMiddlewareConfig, policy RoutePolicy) []app.HandlerFunc {
	if policy.Public {
		return buildPublicRouteMiddleware(cfg, policy)
	}
	if !hasConfiguredRole(policy.Roles) {
		return []app.HandlerFunc{denyUnconfiguredRoutePolicy()}
	}
	if cfg.Verifier == nil {
		return []app.HandlerFunc{denyMissingVerifier()}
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
	if policy.Idempotent {
		if cfg.IdempotencyHandler != nil {
			chain = append(chain, cfg.IdempotencyHandler)
		} else if cfg.Idempotency != nil {
			chain = append(chain, Idempotency(cfg.Idempotency))
		}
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
	return func(ctx context.Context, c *app.RequestContext) {
		WriteError(ctx, c, errno.AuthForbidden.
			WithMessage("Route authorization policy requires explicit roles or public access.").
			WithDetails(map[string]string{"reason": "route_policy_missing_roles"}).
			WithDiagnosis(errno.CategoryAuth, errno.StageAuthGate, "route_policy_missing_roles"))
	}
}

func denyMissingVerifier() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		WriteError(ctx, c, errno.ServiceUnavailable.
			WithMessage("Authentication verifier is not configured.").
			WithDetails(map[string]string{"reason": "route_auth_verifier_missing"}).
			WithDiagnosis(errno.CategoryRuntime, errno.StageAuthGate, "route_auth_verifier_missing"))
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
