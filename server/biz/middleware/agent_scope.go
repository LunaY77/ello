package middleware

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// AgentScopeReqKey is the canonical Hertz RequestContext key holding the
// authenticated single-run scope across /v1/* handlers.
const AgentScopeReqKey = "ello.internal_caller_scope"

// AgentRunTokenPrefix prefixes single-run agent bearer tokens issued by
// RunTokenStore and enforced to loopback or Unix domain sockets only.
const AgentRunTokenPrefix = "ert_"

type agentScopeCtxKeyType struct{}

// AgentScope carries the immutable single-run execution identity bound to an
// ert_ run token. It is propagated strictly in server memory and never
// serialized directly from Principal.
type AgentScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  *string
	WorktreeID *string
	SwarmID    *string
	DispatchID *string
}

// Clone returns a deep copy of s so callers cannot mutate shared token state.
func (s *AgentScope) Clone() *AgentScope {
	if s == nil {
		return nil
	}
	out := &AgentScope{
		RunID:     s.RunID,
		SessionID: s.SessionID,
		BotID:     s.BotID,
	}
	if s.ProjectID != nil {
		v := *s.ProjectID
		out.ProjectID = &v
	}
	if s.WorktreeID != nil {
		v := *s.WorktreeID
		out.WorktreeID = &v
	}
	if s.SwarmID != nil {
		v := *s.SwarmID
		out.SwarmID = &v
	}
	if s.DispatchID != nil {
		v := *s.DispatchID
		out.DispatchID = &v
	}
	return out
}

// SetAgentScope attaches scope to c under AgentScopeReqKey.
func SetAgentScope(c *app.RequestContext, scope *AgentScope) {
	if c != nil && scope != nil {
		c.Set(AgentScopeReqKey, scope)
	}
}

// WithAgentScope attaches scope to ctx.
func WithAgentScope(ctx context.Context, scope *AgentScope) context.Context {
	if scope == nil {
		return ctx
	}
	return context.WithValue(ctx, agentScopeCtxKeyType{}, scope)
}

// AgentScopeFromRequest resolves the authenticated AgentScope from c or ctx,
// falling back to Principal.AgentScope when set by Auth middleware.
func AgentScopeFromRequest(ctx context.Context, c *app.RequestContext) (*AgentScope, bool) {
	if c != nil {
		if p, ok := PrincipalFromRequest(c); ok && p != nil && p.AgentScope != nil {
			return p.AgentScope, true
		}
		if v, ok := c.Get(AgentScopeReqKey); ok {
			if s, ok2 := v.(*AgentScope); ok2 && s != nil {
				return s, true
			}
		}
	}
	if ctx != nil {
		if p, ok := PrincipalFromContext(ctx); ok && p != nil && p.AgentScope != nil {
			return p.AgentScope, true
		}
		if s, ok := ctx.Value(agentScopeCtxKeyType{}).(*AgentScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

// AssertAgentScopeHeadersMatch verifies that any caller-supplied X-Ello-*
// scope headers match the authenticated run token scope, rejecting forged
// headers with HTTP 403 auth.forbidden.
func AssertAgentScopeHeadersMatch(c *app.RequestContext, scope *AgentScope) error {
	if c == nil || scope == nil {
		return nil
	}
	checks := [][2]string{
		{"X-Ello-Run-Id", strings.TrimSpace(scope.RunID)},
		{"X-Ello-Session-Id", strings.TrimSpace(scope.SessionID)},
		{"X-Ello-Bot-Id", strings.TrimSpace(scope.BotID)},
		{"X-Ello-Swarm-Id", derefTrimmedScope(scope.SwarmID)},
		{"X-Ello-Dispatch-Id", derefTrimmedScope(scope.DispatchID)},
		{"X-Ello-Project-Id", derefTrimmedScope(scope.ProjectID)},
	}
	for _, pair := range checks {
		provided := strings.TrimSpace(string(c.Request.Header.Peek(pair[0])))
		if provided != "" && provided != pair[1] {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Header %q does not match the authenticated run token scope.", strings.ToLower(pair[0])),
			).WithDetails(map[string]string{
				"scope_kind": "agent_header",
				"header":     strings.ToLower(pair[0]),
				"expected":   pair[1],
			}).WithDiagnosis(errno.CategoryAuth, errno.StageAuthGate, "forged_agent_scope_header")
		}
	}
	return nil
}

// IsLoopbackOrUnixPeer reports whether c originated from a local Unix domain
// socket or a loopback TCP peer address (127.0.0.1 / ::1), strictly ignoring
// spoofable proxy headers.
func IsLoopbackOrUnixPeer(c *app.RequestContext) bool {
	addr, isUnix, ok := ExtractRealClientIP(c)
	if isUnix {
		return true
	}
	return ok && addr.Unmap().IsLoopback()
}

// IsLoopbackIPString reports whether raw parses as a loopback IPv4/IPv6
// address (127.0.0.0/8 or ::1).
func IsLoopbackIPString(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

func derefTrimmedScope(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
