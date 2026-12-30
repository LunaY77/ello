// Package bot implements thin Hertz HTTP handlers for the public Bot, Folder,
// Memory, WorkItem (+Range attachment streaming), and Inbox control-plane
// routes. Handlers bind IDL DTOs via biz/pack, delegate to biz/service/bot,
// enforce RoleAgentRun ownership/visibility boundaries when authenticated with
// an ert_ run token, and write canonical errors without ever importing biz/dal.
package bot

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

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

// OfferLifecycle defines the session-backed Bot creation offer creation,
// query, and cancellation port consumed by /v1/bots/offer* handlers.
type OfferLifecycle interface {
	CreateBotOffer(
		ctx context.Context,
		sessionID, proposerBotID string,
		runID *string,
		req sessionsvc.BotCreateOfferRequest,
	) (*sessionsvc.BotCreateOfferResponse, error)
	GetBotOffer(ctx context.Context, offerID, callerSessionID, callerBotID string) (*sessionsvc.BotOfferStatusView, error)
	ListBotOffers(ctx context.Context, sessionID, filterStatus string, limit int) ([]sessionsvc.BotOfferStatusView, error)
	CancelBotOffer(ctx context.Context, sessionID, offerID, callerBotID, reason string) (*sessionsvc.ResolveBotOfferResponse, error)
}

// SlotReleaser optionally releases and reacquires an LLM concurrency slot while
// POST /v1/ask or POST /v1/bots/soul/propose blocks with wait=true.
type SlotReleaser interface {
	ReleaseSlot(ctx context.Context, scope workitem.InternalCallerScope, inboxItemID string) error
	ReacquireSlot(ctx context.Context, scope workitem.InternalCallerScope, inboxItemID string) error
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
// When resolver also implements OfferLifecycle, it backs /v1/bots/offer*.
func WithBotOfferResolver(resolver OfferResolver) Option {
	return func(h *Handler) {
		h.botOffers = resolver
		if lifecycle, ok := resolver.(OfferLifecycle); ok {
			h.botOfferLifecycle = lifecycle
		}
	}
}

// WithBotOfferLifecycle injects an OfferLifecycle port for /v1/bots/offer*.
func WithBotOfferLifecycle(lifecycle OfferLifecycle) Option {
	return func(h *Handler) {
		h.botOfferLifecycle = lifecycle
	}
}

// WithSlotReleaser injects a SlotReleaser for blocking --wait calls on
// POST /v1/ask and POST /v1/bots/soul/propose.
func WithSlotReleaser(slots SlotReleaser) Option {
	return func(h *Handler) {
		h.slots = slots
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
// snippets and ask/SOUL outputs returned to callers.
func WithSecretRedactor(r *eventbus.SecretRedactor) Option {
	return func(h *Handler) {
		h.redactor = r
	}
}

// Handler wires Bot, Folder, Memory, WorkItem (+Range), Inbox, Ask, SOUL
// proposal, and Bot Offer endpoints to their domain services via explicit
// constructor injection.
type Handler struct {
	bots              *botsvc.Service
	folders           *botsvc.FolderService
	memory            *memory.Service
	items             *workitem.Service
	inbox             *inbox.Service
	waiters           *inbox.AskWaiterRegistry
	botOffers         OfferResolver
	botOfferLifecycle OfferLifecycle
	slots             SlotReleaser
	projectVisibility ProjectVisibilityChecker
	redactor          *eventbus.SecretRedactor
}

// SetBotOfferResolver attaches an optional OfferResolver so
// POST /v1/inbox/:item_id/resolve handles kind="bot_offer" atomically.
func (h *Handler) SetBotOfferResolver(resolver OfferResolver) {
	if h != nil {
		h.botOffers = resolver
		if lifecycle, ok := resolver.(OfferLifecycle); ok {
			h.botOfferLifecycle = lifecycle
		}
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
	if h.inbox != nil {
		type noticeEmitterProvider interface {
			EmitSystemNotice(ctx context.Context, sessionID, code, text string, metadata any, runID *string) (string, int64, error)
		}
		if provider, ok := h.botOfferLifecycle.(noticeEmitterProvider); ok {
			h.inbox.SetNoticeEmitter(provider.EmitSystemNotice)
		} else if provider, ok := h.botOffers.(noticeEmitterProvider); ok {
			h.inbox.SetNoticeEmitter(provider.EmitSystemNotice)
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
		return nil, true, errno.AuthForbidden.WithMessage("Authenticated agent run scope is required.")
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
		return nil, true, errno.AuthForbidden.WithMessage(deniedMsg)
	}
	if isAgent && trimmed(botID) != scope.BotID {
		return nil, true, errno.AuthForbidden.WithMessage(deniedMsg)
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

// requireProjectWriteScope verifies 3-tier project visibility AND non-readonly
// member write permission (bot_projects.access_role != "readonly") for
// RoleAgentRun callers, returning errno.AuthForbidden when write access is denied.
func (h *Handler) requireProjectWriteScope(ctx context.Context, c *app.RequestContext, projectID string) (*workitem.InternalCallerScope, bool, error) {
	scope, isAgent, err := h.requireProjectScope(ctx, c, projectID)
	if err != nil || !isAgent {
		return scope, isAgent, err
	}
	if h.memory != nil {
		if err := h.memory.CheckBotProjectWriteAccess(ctx, scope.BotID, projectID); err != nil {
			return nil, true, err
		}
	}
	return scope, true, nil
}

func toMemoryWriteCaller(scope *workitem.InternalCallerScope, isAgent bool) memory.WriteCaller {
	if !isAgent || scope == nil {
		return memory.WriteCaller{}
	}
	return memory.WriteCaller{
		IsAgentRun: true,
		BotID:      scope.BotID,
		SessionID:  scope.SessionID,
		RunID:      scope.RunID,
	}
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
		return errno.AuthForbidden.WithMessage("Authenticated agent run scope is required.")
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
			return errno.AuthForbidden.WithMessage("Project is outside the calling session's bound project scope.")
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
		return errno.AuthForbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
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
	return errno.AuthForbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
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

// requireAgentScope extracts a verified RoleAgentRun scope (requiring non-empty
// BotID) or returns an error suitable for pack.Error.
func requireAgentScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, error) {
	scope, isAgent, err := callerAgentScope(ctx, c)
	if err != nil {
		return nil, err
	}
	if !isAgent || scope == nil {
		return nil, errno.AuthForbidden.WithMessage("This endpoint requires an authenticated agent_run scope.")
	}
	return scope, nil
}

func boundedInt32(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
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

func durationFromOptionalSeconds(sec *float64) time.Duration {
	if sec == nil || *sec <= 0 {
		return 0
	}
	return time.Duration(*sec * float64(time.Second))
}

func (h *Handler) redactText(s string) string {
	if h == nil || h.redactor == nil || s == "" {
		return s
	}
	return h.redactor.RedactText(s)
}
