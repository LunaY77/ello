package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// Role identifies the authorization class of an authenticated principal.
type Role string

// Canonical roles and wire role aliases enforced across REST, SSE, and WS.
const (
	RoleLocalAdmin    Role = "local_admin"
	RoleUIClient      Role = "ui_client"
	RoleExecutionNode Role = "execution_node"
	RoleAgentRun      Role = "agent_run"
	RoleRemoteMobile  Role = "remote_mobile"
	RoleRemoteNode    Role = "remote_node"
)

// Principal represents an authenticated caller injected into request context
// by the Auth middleware.
type Principal struct {
	Kind       string      `json:"kind"`
	DeviceID   string      `json:"device_id,omitempty"`
	Role       Role        `json:"role"`
	Scopes     []string    `json:"scopes"`
	HostID     string      `json:"host_id,omitempty"`
	AgentScope *AgentScope `json:"-"`
}

// IsAgentRun reports whether p represents a loopback-bound single-run agent
// caller carrying a non-nil AgentScope.
func (p *Principal) IsAgentRun() bool {
	return p != nil && canonicalRoleClass(p.Role) == RoleAgentRun && p.AgentScope != nil
}

// CanManageControlPlane reports whether p may access control-plane management
// and UI endpoints (local_admin, ui_client / remote_mobile).
func (p *Principal) CanManageControlPlane() bool {
	if p == nil {
		return false
	}
	cls := canonicalRoleClass(p.Role)
	return cls == RoleLocalAdmin || cls == RoleUIClient
}

// CanConnectHostBridge reports whether p may access execution node endpoints
// (local_admin, execution_node / remote_node).
func (p *Principal) CanConnectHostBridge() bool {
	if p == nil {
		return false
	}
	cls := canonicalRoleClass(p.Role)
	return cls == RoleLocalAdmin || cls == RoleExecutionNode
}

// HasScope reports whether p holds the required permission scope. Wildcard
// "*" grants all scopes, and namespace wildcards of the form "<prefix>:*" grant
// every scope starting with "<prefix>:".
func (p *Principal) HasScope(required string) bool {
	if p == nil {
		return false
	}
	req := strings.TrimSpace(required)
	if req == "" {
		return false
	}
	for _, granted := range p.Scopes {
		s := strings.TrimSpace(granted)
		if s == "*" || s == req {
			return true
		}
		if strings.HasSuffix(s, ":*") && strings.HasPrefix(req, strings.TrimSuffix(s, "*")) {
			return true
		}
		if scopeImpliedByGranted(s, req) {
			return true
		}
	}
	return false
}

// HasAllScopes reports whether p holds every scope in required.
func (p *Principal) HasAllScopes(required ...string) bool {
	if p == nil {
		return false
	}
	for _, scope := range required {
		if !p.HasScope(scope) {
			return false
		}
	}
	return true
}

// LocalAdminPrincipal returns a fresh Principal representing the local daemon admin.
func LocalAdminPrincipal() *Principal {
	return &Principal{
		Kind:   "local_admin",
		Role:   RoleLocalAdmin,
		Scopes: []string{"*"},
	}
}

func canonicalRoleClass(r Role) Role {
	switch Role(strings.ToLower(strings.TrimSpace(string(r)))) {
	case RoleLocalAdmin:
		return RoleLocalAdmin
	case RoleUIClient, RoleRemoteMobile:
		return RoleUIClient
	case RoleExecutionNode, RoleRemoteNode:
		return RoleExecutionNode
	case RoleAgentRun:
		return RoleAgentRun
	default:
		return r
	}
}

// TokenVerifier is the narrow authentication seam consumed by Auth middleware.
type TokenVerifier interface {
	VerifyBearerToken(ctx context.Context, rawToken string, clientIP string) (*Principal, error)
	VerifyStreamTicket(ctx context.Context, ticket string, channel string) (*Principal, error)
}

// DrainChecker reports whether the server is currently draining write traffic.
type DrainChecker interface {
	IsDraining() bool
}

// AuthOption customizes Auth middleware behavior.
type AuthOption func(*authConfig)

type authConfig struct {
	streamChannel string
	drainChecker  DrainChecker
}

// WithStreamChannel enables one-time ?ticket= stream ticket authentication
// bound to channel (e.g. "events", "session", "terminal", "host_bridge").
func WithStreamChannel(channel string) AuthOption {
	return func(cfg *authConfig) {
		cfg.streamChannel = channel
	}
}

// WithDrainChecker rejects mutating requests with 503 SERVER_DRAINING when
// checker reports the server is shutting down.
func WithDrainChecker(checker DrainChecker) AuthOption {
	return func(cfg *authConfig) {
		cfg.drainChecker = checker
	}
}

type principalCtxKeyType struct{}

const principalReqKey = "ello.auth_principal"

// WithPrincipal attaches p to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalCtxKeyType{}, p)
}

// PrincipalFromContext retrieves the authenticated Principal from ctx.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(principalCtxKeyType{}).(*Principal)
	return p, ok && p != nil
}

// PrincipalFromRequest retrieves the authenticated Principal from c.
func PrincipalFromRequest(c *app.RequestContext) (*Principal, bool) {
	if c == nil {
		return nil, false
	}
	v, ok := c.Get(principalReqKey)
	if !ok {
		return nil, false
	}
	p, ok := v.(*Principal)
	return p, ok && p != nil
}

// Auth verifies Authorization: Bearer tokens (and optional one-time
// stream_ticket query params when WithStreamChannel is configured), injects the
// authenticated Principal into both Hertz RequestContext and context.Context,
// and optionally enforces write-path drain gating.
func Auth(verifier TokenVerifier, opts ...AuthOption) app.HandlerFunc {
	var cfg authConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return func(ctx context.Context, c *app.RequestContext) {
		if strings.EqualFold(string(c.Request.Header.Method()), http.MethodOptions) {
			c.Next(ctx)
			return
		}
		if verifier == nil {
			WriteError(c, errno.ServiceUnavailable.WithMessage("Authentication verifier is not configured."))
			return
		}

		principal, err := authenticateRequest(ctx, c, verifier, cfg.streamChannel)
		if err != nil {
			WriteError(c, err)
			return
		}

		if cfg.drainChecker != nil && cfg.drainChecker.IsDraining() && isWriteMethod(strings.ToUpper(string(c.Request.Header.Method()))) {
			WriteError(c, errno.ServerDraining)
			return
		}

		c.Set(principalReqKey, principal)
		nextCtx := WithPrincipal(ctx, principal)
		if principal.AgentScope != nil {
			SetAgentScope(c, principal.AgentScope)
			nextCtx = WithAgentScope(nextCtx, principal.AgentScope)
		}
		c.Next(nextCtx)
	}
}

func authenticateRequest(
	ctx context.Context,
	c *app.RequestContext,
	verifier TokenVerifier,
	streamChannel string,
) (*Principal, error) {
	rawAuth := strings.TrimSpace(string(c.Request.Header.Peek("Authorization")))
	if rawAuth != "" {
		token, ok := parseBearerHeader(rawAuth)
		if !ok {
			return nil, errno.Unauthorized
		}
		if strings.HasPrefix(token, AgentRunTokenPrefix) && !IsLoopbackOrUnixPeer(c) {
			return nil, errno.Forbidden.
				WithMessage("Agent run tokens are only accepted over loopback or Unix domain socket connections.").
				WithDetails(map[string]string{"reason": "agent_run_loopback_required"})
		}
		clientIP := peerIPString(c)
		principal, err := verifier.VerifyBearerToken(ctx, token, clientIP)
		if err != nil {
			return nil, mapAuthError(err)
		}
		if principal == nil {
			return nil, errno.Unauthorized
		}
		if canonicalRoleClass(principal.Role) == RoleAgentRun {
			if !IsLoopbackOrUnixPeer(c) {
				return nil, errno.Forbidden.
					WithMessage("Agent run tokens are only accepted over loopback or Unix domain socket connections.").
					WithDetails(map[string]string{"reason": "agent_run_loopback_required"})
			}
			if principal.AgentScope == nil ||
				strings.TrimSpace(principal.AgentScope.RunID) == "" ||
				strings.TrimSpace(principal.AgentScope.SessionID) == "" ||
				strings.TrimSpace(principal.AgentScope.BotID) == "" {
				return nil, errno.Unauthorized.WithMessage("Invalid agent run token scope.")
			}
			if err := AssertAgentScopeHeadersMatch(c, principal.AgentScope); err != nil {
				return nil, err
			}
		}
		return principal, nil
	}

	if streamChannel != "" {
		ticket := strings.TrimSpace(string(c.QueryArgs().Peek("ticket")))
		if ticket != "" {
			principal, err := verifier.VerifyStreamTicket(ctx, ticket, streamChannel)
			if err != nil {
				return nil, mapAuthError(err)
			}
			if principal != nil {
				return principal, nil
			}
			return nil, errno.Unauthorized
		}
	}

	return nil, errno.MissingAuth
}

func parseBearerHeader(raw string) (string, bool) {
	parts := strings.SplitN(raw, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return "", false
	}
	return token, true
}

func peerIPString(c *app.RequestContext) string {
	addr, isUnix, ok := ExtractRealClientIP(c)
	if isUnix {
		return "127.0.0.1"
	}
	if !ok {
		return "unknown"
	}
	return addr.String()
}

func mapAuthError(err error) error {
	var target errno.ErrNo
	if errors.As(err, &target) {
		return target
	}
	return errno.Unauthorized
}

// RequireRole enforces strict role isolation on authenticated routes. It
// normalizes wire role aliases (remote_mobile <-> ui_client, remote_node <->
// execution_node) so callers may pass either wire or policy role constants.
func RequireRole(allowed ...Role) app.HandlerFunc {
	allowedSet := make(map[Role]struct{}, len(allowed))
	for _, r := range allowed {
		allowedSet[canonicalRoleClass(r)] = struct{}{}
	}
	return func(ctx context.Context, c *app.RequestContext) {
		if strings.EqualFold(string(c.Request.Header.Method()), http.MethodOptions) {
			c.Next(ctx)
			return
		}
		principal, ok := PrincipalFromRequest(c)
		if !ok {
			principal, ok = PrincipalFromContext(ctx)
		}
		if !ok || principal == nil {
			WriteError(c, errno.MissingAuth)
			return
		}
		if _, permitted := allowedSet[canonicalRoleClass(principal.Role)]; !permitted {
			WriteError(c, errno.Forbidden.
				WithMessage("Caller role is not permitted to access this endpoint.").
				WithDetails(map[string]string{"role": string(principal.Role)}))
			return
		}
		c.Next(ctx)
	}
}

// RequireScope enforces fine-grained token scope authorization on
// authenticated routes. Every scope in required must be satisfied by the
// authenticated Principal (exact match, "<prefix>:*" namespace wildcard, or
// global "*"). Unauthenticated requests fail with 401 MISSING_AUTH; missing
// scopes fail with 403 FORBIDDEN.
func RequireScope(required ...string) app.HandlerFunc {
	reqs := make([]string, 0, len(required))
	for _, scope := range required {
		if trimmed := strings.TrimSpace(scope); trimmed != "" {
			reqs = append(reqs, trimmed)
		}
	}
	return func(ctx context.Context, c *app.RequestContext) {
		if strings.EqualFold(string(c.Request.Header.Method()), http.MethodOptions) {
			c.Next(ctx)
			return
		}
		principal, ok := PrincipalFromRequest(c)
		if !ok {
			principal, ok = PrincipalFromContext(ctx)
		}
		if !ok || principal == nil {
			WriteError(c, errno.MissingAuth)
			return
		}
		for _, scope := range reqs {
			if !principal.HasScope(scope) {
				WriteError(c, errno.Forbidden.
					WithMessage("Caller token does not include the required scope.").
					WithDetails(map[string]string{
						"role":           string(principal.Role),
						"required_scope": scope,
					}))
				return
			}
		}
		c.Next(ctx)
	}
}

// RequireWriteNotDraining rejects mutating requests with 503 SERVER_DRAINING
// when checker reports draining state, without requiring Bearer auth (for
// endpoints like POST /v1/pairing/exchange).
func RequireWriteNotDraining(checker DrainChecker) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if checker != nil && checker.IsDraining() && isWriteMethod(strings.ToUpper(string(c.Request.Header.Method()))) {
			WriteError(c, errno.ServerDraining)
			return
		}
		c.Next(ctx)
	}
}
