package bot

import (
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
)

// MiddlewareConfig configures authentication, role enforcement, token scope
// enforcement, drain guard, and idempotency middlewares for public Bot,
// Folder, Memory, WorkItem, and Inbox routes.
type MiddlewareConfig struct {
	Verifier    middleware.TokenVerifier
	DrainCheck  middleware.DrainChecker
	Idempotency middleware.IdempotencyStore
}

// RegisterProtected mounts all public BotService routes onto r with explicit
// per-route RBAC and fine-grained Scope enforcement.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig, extraMW ...app.HandlerFunc) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware, extraMW...)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	switch op {
	case "ListBots":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeBotsRead,
			false,
		)
	case "GetBotSoul":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeBotsSoulRead,
			false,
		)
	case "ListBotMemory",
		"GetBotMemoryTopic",
		"ListProjectMemory",
		"GetProjectMemoryTopic",
		"SearchPublicMemory":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeMemoryRead,
			false,
		)
	case "PutBotMemoryTopic",
		"DeleteBotMemoryTopic",
		"PutProjectMemoryTopic",
		"DeleteProjectMemoryTopic":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeMemoryWrite,
			true,
		)
	case "ListWorkItems",
		"GetWorkItem",
		"ListWorkItemComments",
		"GetWorkItemAttachment",
		"ListWorkItemArtifacts",
		"GetWorkItemArtifactMetadata":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeItemsRead,
			false,
		)
	case "CreateWorkItem",
		"UpdateWorkItem",
		"DeleteWorkItem",
		"AddWorkItemComment",
		"ShareWorkItem",
		"UnshareWorkItem",
		"AddWorkItemDependency",
		"RemoveWorkItemDependency",
		"AddWorkItemLink",
		"DeleteWorkItemLink",
		"UploadWorkItemAttachment",
		"RegisterWorkItemArtifact":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient, middleware.RoleAgentRun},
			middleware.ScopeItemsWrite,
			true,
		)
	case "ListBotFolders",
		"GetBot",
		"ListBotProjects",
		"GetBotMemoryIndex",
		"ListBotTidyRuns",
		"GetBotTidyRun",
		"ListInboxItems",
		"GetInboxItem":
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIRead,
			false,
		)
	default:
		return cfg.scopedAuthMw(
			[]middleware.Role{middleware.RoleLocalAdmin, middleware.RoleUIClient},
			middleware.ScopeAPIWrite,
			true,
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
