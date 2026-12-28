package app

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// RunTokenVerifier abstracts single-run agent credential verification and
// terminal-run revocation behind a narrow seam so local RunTokenStore or
// remote cloud token introspectors plug into compositeTokenVerifier cleanly.
type RunTokenVerifier interface {
	VerifyRunToken(ctx context.Context, rawToken string) (*workitem.InternalCallerScope, error)
	RevokeByRun(runID string)
}

var _ RunTokenVerifier = (*RunTokenStore)(nil)

// compositeTokenVerifier unifies DeviceAuthService (local api.token and paired
// ello_dev_* tokens) with RunTokenVerifier (loopback-only single-run ert_* tokens)
// behind middleware.TokenVerifier so /v1/* serves humans, UI clients,
// and scoped agent runs over a single listener.
type compositeTokenVerifier struct {
	devices   middleware.TokenVerifier
	runTokens RunTokenVerifier
}

func newCompositeTokenVerifier(devices middleware.TokenVerifier, runTokens RunTokenVerifier) middleware.TokenVerifier {
	if runTokens == nil {
		return devices
	}
	return &compositeTokenVerifier{
		devices:   devices,
		runTokens: runTokens,
	}
}

// VerifyBearerToken validates local api.token, paired device tokens, and
// loopback-bound single-run ert_ tokens under one unified TokenVerifier contract.
func (v *compositeTokenVerifier) VerifyBearerToken(ctx context.Context, rawToken, clientIP string) (*middleware.Principal, error) {
	if strings.HasPrefix(rawToken, RunTokenPrefix) && v.runTokens != nil {
		if !middleware.IsLoopbackIPString(clientIP) {
			return nil, errno.AuthForbidden.
				WithMessage("Agent run tokens are only accepted over loopback or Unix domain socket connections.").
				WithDetails(map[string]string{"reason": "agent_run_loopback_required"})
		}
		scope, err := v.runTokens.VerifyRunToken(ctx, rawToken)
		if err != nil {
			return nil, err
		}
		return &middleware.Principal{
			Kind:       "agent_run",
			Role:       middleware.RoleAgentRun,
			Scopes:     middleware.DefaultAgentRunScopes(),
			AgentScope: agentScopeFromWorkItem(scope),
		}, nil
	}
	if v.devices == nil {
		return nil, errno.AuthUnauthenticated
	}
	return v.devices.VerifyBearerToken(ctx, rawToken, clientIP)
}

// VerifyStreamTicket delegates short-lived SSE/WS ticket validation to DeviceAuthService.
func (v *compositeTokenVerifier) VerifyStreamTicket(ctx context.Context, ticket, channel string) (*middleware.Principal, error) {
	if v.devices == nil {
		return nil, errno.AuthUnauthenticated
	}
	return v.devices.VerifyStreamTicket(ctx, ticket, channel)
}

func agentScopeFromWorkItem(in *workitem.InternalCallerScope) *middleware.AgentScope {
	if in == nil {
		return nil
	}
	scope := &middleware.AgentScope{
		RunID:      in.RunID,
		SessionID:  in.SessionID,
		BotID:      in.BotID,
		ProjectID:  in.ProjectID,
		WorktreeID: in.WorktreeID,
		SwarmID:    in.SwarmID,
		DispatchID: in.DispatchID,
	}
	return scope.Clone()
}
