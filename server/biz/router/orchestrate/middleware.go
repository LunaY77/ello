package orchestrate

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig configures authentication, RBAC, token scope enforcement,
// drain guard, and idempotency middleware for public Swarm, Workflow, Mail,
// Delegation, and Event Wait routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all public OrchestrateService routes onto r with
// per-route RBAC, fine-grained Scope enforcement, and idempotency protection.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig, extraMW ...app.HandlerFunc) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware, extraMW...)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	switch op {
	case "GetWorkflowConstraints",
		"ListWorkflows",
		"GetWorkflow",
		"ListWorkflowRuns",
		"GetWorkflowRun":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeWorkflowsRead,
			false,
		)
	case "CreateWorkflow", "RunWorkflow":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeWorkflowsWrite,
			true,
		)
	case "UpdateWorkflow", "DeleteWorkflow":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeWorkflowsWrite,
			false,
		)
	case "SendBotMail", "AskBotMail", "ReplyBotMail":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeMailAccess,
			true,
		)
	case "ListBotMailInbox":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeMailAccess,
			false,
		)
	case "StartDelegation":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeDelegateAccess,
			true,
		)
	case "FollowupDelegation",
		"GetDelegationStatus",
		"WaitDelegation",
		"CompleteDelegation",
		"CancelDelegation":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeDelegateAccess,
			false,
		)
	case "CreateEventWait":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeWaitAccess,
			true,
		)
	case "ListEventWaits", "CancelEventWait":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeWaitAccess,
			false,
		)
	case "ListSwarmTasks", "ListSwarmMessages":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIRead,
			false,
		)
	default:
		// TriggerEventWorkflows and any future administrative orchestration routes.
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIWrite,
			false,
		)
	}
}

func (cfg MiddlewareConfig) scopedAuthMw(roles []middleware.Role, scope string, withIdempotency bool) []app.HandlerFunc {
	if cfg.Verifier == nil {
		if withIdempotency && cfg.Idempotency != nil {
			return []app.HandlerFunc{middleware.Idempotency(cfg.Idempotency)}
		}
		return nil
	}
	var opts []middleware.AuthOption
	if cfg.DrainCheck != nil {
		opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
	}
	chain := []app.HandlerFunc{
		middleware.Auth(cfg.Verifier, opts...),
		middleware.RequireRole(roles...),
		middleware.RequireScope(scope),
	}
	if withIdempotency && cfg.Idempotency != nil {
		chain = append(chain, middleware.Idempotency(cfg.Idempotency))
	}
	return chain
}
