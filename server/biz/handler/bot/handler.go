// Package bot implements thin Hertz HTTP handlers for the public Bot, Folder,
// Memory, WorkItem (+Range attachment streaming), and Inbox control-plane
// routes. Handlers bind IDL DTOs via biz/pack, delegate to biz/service/bot,
// enforce RoleAgentRun ownership/visibility boundaries when authenticated with
// an ert_ run token, and write canonical errors without ever importing biz/dal.
package bot

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// ProjectVisibilityChecker verifies whether an agent run caller (botID with
// optional session-bound boundProjectID) is authorized to access targetProjectID
// under Ello's 3-tier project visibility model (session-bound, default_bot_id,
// or explicit bot_projects grant).
type ProjectVisibilityChecker func(ctx context.Context, botID, boundProjectID, targetProjectID string) (bool, error)

// Option configures optional dependencies on bot.Handler.
type Option func(*Handler)

// WithProjectVisibility injects a cross-domain visibility checker for
// RoleAgentRun project memory endpoints.
func WithProjectVisibility(fn ProjectVisibilityChecker) Option {
	return func(h *Handler) {
		h.projectVisibility = fn
	}
}

// WithSecretRedactor injects a secret redactor used to scrub memory search
// snippets returned to callers.
func WithSecretRedactor(r *eventbus.SecretRedactor) Option {
	return func(h *Handler) {
		h.redactor = r
	}
}

// Handler wires public Bot, Folder, Memory, WorkItem (+Range), and Inbox
// endpoints to their corresponding biz/service/bot domain services via
// explicit constructor injection.
type Handler struct {
	bots              *botsvc.Service
	folders           *botsvc.FolderService
	memory            *memory.Service
	items             *workitem.Service
	inbox             *inbox.Service
	waiters           *inbox.AskWaiterRegistry
	projectVisibility ProjectVisibilityChecker
	redactor          *eventbus.SecretRedactor
}

// NewHandler constructs a thin public Bot control-plane Handler.
func NewHandler(
	bots *botsvc.Service,
	folders *botsvc.FolderService,
	memSvc *memory.Service,
	items *workitem.Service,
	inboxSvc *inbox.Service,
	waiters *inbox.AskWaiterRegistry,
	opts ...Option,
) *Handler {
	h := &Handler{
		bots:    bots,
		folders: folders,
		memory:  memSvc,
		items:   items,
		inbox:   inboxSvc,
		waiters: waiters,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// resolveAgentRunScope inspects the request Principal. When the caller is a
// RoleAgentRun principal it returns (scope, true); for local_admin/ui_client
// callers it returns (nil, false).
func resolveAgentRunScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || strings.TrimSpace(scope.BotID) == "" {
		return nil, true
	}
	return &workitem.InternalCallerScope{
		RunID:      scope.RunID,
		SessionID:  scope.SessionID,
		BotID:      scope.BotID,
		ProjectID:  scope.ProjectID,
		WorktreeID: scope.WorktreeID,
		SwarmID:    scope.SwarmID,
		DispatchID: scope.DispatchID,
	}, true
}

func (h *Handler) checkAgentProjectVisible(ctx context.Context, scope *workitem.InternalCallerScope, projectID string) error {
	pid := strings.TrimSpace(projectID)
	if scope == nil || strings.TrimSpace(scope.BotID) == "" {
		return errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
	}
	if pid == "" {
		return errno.ValidationError.WithMessage("project_id is required.")
	}
	boundPID := ""
	if scope.ProjectID != nil {
		boundPID = strings.TrimSpace(*scope.ProjectID)
	}
	if boundPID != "" {
		if boundPID != pid {
			return errno.Forbidden.WithMessage("Project is outside the calling session's bound project scope.")
		}
		return nil
	}
	if h.projectVisibility != nil {
		ok, err := h.projectVisibility(ctx, scope.BotID, boundPID, pid)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		return errno.Forbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
	}
	if h.bots != nil {
		grants, err := h.bots.ListProjects(ctx, scope.BotID)
		if err == nil {
			for _, g := range grants {
				if g.ProjectID == pid {
					return nil
				}
			}
		}
	}
	return errno.Forbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
}

func boundedInt(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	v := int(*raw)
	if v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func nonEmptyPtr(val string) *string {
	if val == "" {
		return nil
	}
	return &val
}

func boolOrDefault(val *bool, defaultVal bool) bool {
	if val == nil {
		return defaultVal
	}
	return *val
}
