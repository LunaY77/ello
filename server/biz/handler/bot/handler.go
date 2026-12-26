// Package bot implements thin Hertz HTTP handlers for the public Bot, Folder,
// Memory, WorkItem (+Range attachment streaming), and Inbox control-plane
// routes. Handlers bind IDL DTOs via biz/pack, delegate to biz/service/bot,
// enforce RoleAgentRun ownership/visibility boundaries when authenticated with
// an ert_ run token, and write canonical errors without ever importing biz/dal.
package bot

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/middleware"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// OfferResolver delegates kind="bot_offer" Inbox card resolution to the
// unified session Bot Offer single-WriteTx state machine.
type OfferResolver interface {
	ResolveBotOfferByID(ctx context.Context, offerID string, req sessionsvc.ResolveBotOfferRequest) (*sessionsvc.ResolveBotOfferResponse, error)
}

// ProjectVisibilityChecker verifies whether an agent run caller (botID with
// optional session-bound boundProjectID) is authorized to access targetProjectID
// under Ello's 3-tier project visibility model (session-bound, default_bot_id,
// or explicit bot_projects grant).
type ProjectVisibilityChecker func(ctx context.Context, botID, boundProjectID, targetProjectID string) (bool, error)

// Option configures optional dependencies on bot.Handler.
type Option func(*Handler)

// WithBotOfferResolver injects an OfferResolver so
// POST /v1/inbox/:item_id/resolve handles kind="bot_offer" atomically.
func WithBotOfferResolver(resolver OfferResolver) Option {
	return func(h *Handler) {
		h.botOffers = resolver
	}
}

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
	botOffers         OfferResolver
	projectVisibility ProjectVisibilityChecker
	redactor          *eventbus.SecretRedactor
}

// SetBotOfferResolver attaches an optional OfferResolver so
// POST /v1/inbox/:item_id/resolve handles kind="bot_offer" atomically.
func (h *Handler) SetBotOfferResolver(resolver OfferResolver) {
	if h != nil {
		h.botOffers = resolver
	}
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

// callerAgentScope returns (scope, true, nil) when authenticated as a valid
// RoleAgentRun principal, (nil, false, nil) for operator callers, or
// (nil, true, 403 Forbidden) if a RoleAgentRun principal lacks a bound scope.
func callerAgentScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool, error) {
	principal, ok := middleware.PrincipalFromRequest(c)
	if !ok || principal == nil || !principal.IsAgentRun() {
		return nil, false, nil
	}
	scope := principal.AgentScope
	if scope == nil {
		scope, _ = middleware.AgentScopeFromRequest(ctx, c)
	}
	if scope == nil || trimmed(scope.BotID) == "" {
		return nil, true, errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
	}
	return &workitem.InternalCallerScope{
		RunID:      scope.RunID,
		SessionID:  scope.SessionID,
		BotID:      scope.BotID,
		ProjectID:  scope.ProjectID,
		WorktreeID: scope.WorktreeID,
		SwarmID:    scope.SwarmID,
		DispatchID: scope.DispatchID,
	}, true, nil
}

// requireOwnBot enforces that RoleAgentRun callers may only target their own
// Bot ID and returns (scope, true, nil) for agents or (nil, false, nil) for operators.
func requireOwnBot(ctx context.Context, c *app.RequestContext, botID, deniedMsg string) (*workitem.InternalCallerScope, bool, error) {
	scope, isAgent, err := callerAgentScope(ctx, c)
	if err != nil {
		return nil, true, errno.Forbidden.WithMessage(deniedMsg)
	}
	if isAgent && trimmed(botID) != scope.BotID {
		return nil, true, errno.Forbidden.WithMessage(deniedMsg)
	}
	return scope, isAgent, nil
}

// requireProjectScope verifies 3-tier project visibility for RoleAgentRun
// callers and returns (scope, true, nil) for agents or (nil, false, nil) for operators.
func (h *Handler) requireProjectScope(ctx context.Context, c *app.RequestContext, projectID string) (*workitem.InternalCallerScope, bool, error) {
	scope, isAgent, err := callerAgentScope(ctx, c)
	if err != nil || !isAgent {
		return nil, isAgent, err
	}
	if err := h.checkAgentProjectVisible(ctx, scope, projectID); err != nil {
		return nil, true, err
	}
	return scope, true, nil
}

// requireItemWriteScope enforces work-item write scope when the caller is RoleAgentRun.
func (h *Handler) requireItemWriteScope(ctx context.Context, c *app.RequestContext, itemID string) (*workitem.InternalCallerScope, bool, error) {
	scope, isAgent, err := callerAgentScope(ctx, c)
	if err != nil || !isAgent {
		return nil, isAgent, err
	}
	if err := h.items.InternalCheckWriteScope(ctx, *scope, itemID); err != nil {
		return nil, true, err
	}
	return scope, true, nil
}

// requireItemReadScope enforces work-item read scope when the caller is RoleAgentRun.
func (h *Handler) requireItemReadScope(ctx context.Context, c *app.RequestContext, itemID string) (*workitem.InternalCallerScope, bool, error) {
	scope, isAgent, err := callerAgentScope(ctx, c)
	if err != nil || !isAgent {
		return nil, isAgent, err
	}
	if err := h.items.InternalCheckReadScope(ctx, *scope, itemID); err != nil {
		return nil, true, err
	}
	return scope, true, nil
}

func (h *Handler) checkAgentProjectVisible(ctx context.Context, scope *workitem.InternalCallerScope, projectID string) error {
	pid := trimmed(projectID)
	if scope == nil || trimmed(scope.BotID) == "" {
		return errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
	}
	if pid == "" {
		return errno.ValidationError.WithMessage("project_id is required.")
	}
	boundPID := ""
	if scope.ProjectID != nil {
		boundPID = trimmed(*scope.ProjectID)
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

func trimmed(val string) string {
	return strings.TrimSpace(val)
}

func intOrDefault(raw *int32, defaultVal int) int {
	if raw == nil {
		return defaultVal
	}
	return int(*raw)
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

// decodeBase64Payload strips an optional data URI prefix and decodes standard base64.
func decodeBase64Payload(raw string) ([]byte, error) {
	cleaned := trimmed(raw)
	if idx := strings.Index(cleaned, ";base64,"); idx >= 0 && strings.HasPrefix(cleaned, "data:") {
		cleaned = cleaned[idx+len(";base64,"):]
	}
	data, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil, errno.ValidationError.WithMessage("data_base64 is not valid base64.")
	}
	return data, nil
}
