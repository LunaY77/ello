// Package agentbridge implements thin Hertz HTTP handlers for the
// local-only Internal Agent Bridge routes (/internal/v1/ask,
// /internal/v1/bots*, /internal/v1/whoami, /internal/v1/session,
// /internal/v1/items/*, /internal/v1/memory/*, /internal/v1/workbench/*,
// /internal/v1/worktree*).
// These routes are physically isolated from public OpenAPI and public routers.
package agentbridge

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	botmemory "github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	wsworkbench "github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	utf8JSONContentType = "application/json; charset=utf-8"
	callerScopeReqKey   = "ello.internal_caller_scope"
)

type callerScopeCtxKey int

const callerScopeKey callerScopeCtxKey = 1

// SecretRedactor optionally scrubs secrets from internal bridge tool outputs.
type SecretRedactor interface {
	RedactText(text string) string
}

// SlotReleaser optionally releases and reacquires an LLM concurrency slot while
// POST /internal/v1/ask blocks with wait=true.
type SlotReleaser interface {
	ReleaseSlot(ctx context.Context, scope workitem.InternalCallerScope, inboxItemID string) error
	ReacquireSlot(ctx context.Context, scope workitem.InternalCallerScope, inboxItemID string) error
}

// BotOfferService persists pending inline bot creation proposals to the
// session's JSONL v4 journal and broadcasts system.notice SSE events.
type BotOfferService interface {
	CreateBotOffer(
		ctx context.Context,
		sessionID, proposerBotID string,
		runID *string,
		req sessionsvc.BotCreateOfferRequest,
	) (*sessionsvc.BotCreateOfferResponse, error)
}

// BotDirectoryService provides read-only Bot metadata and SOUL.md lookups for
// the internal agent bridge without exposing credentials or admin mutations.
type BotDirectoryService interface {
	List(ctx context.Context, opts botsvc.ListBotsOptions) (*botsvc.Page, error)
	Get(ctx context.Context, botID string) (*botsvc.View, error)
	GetSoul(ctx context.Context, botID string) (*botmemory.SoulDocument, error)
}

// SessionIntrospectService provides read-only session metadata and JSONL record
// queries for internal agent introspection and bot offer status lookups.
type SessionIntrospectService interface {
	GetSession(ctx context.Context, sessionID string) (*sessionsvc.Response, error)
	ListSessions(ctx context.Context, req sessionsvc.ListRequest) (*sessionsvc.ListResponse, error)
	ListRecords(ctx context.Context, sessionID string, req sessionsvc.RecordsRequest) (*sessionsvc.RecordsResponse, error)
}

// WorktreePathResolver resolves a worktree ID to its local filesystem path.
type WorktreePathResolver func(ctx context.Context, worktreeID string) (string, error)

// PublicURLProvider returns the live loopback control-plane URL (ELLO_URL).
type PublicURLProvider func() string

// WorktreeEnvelope wraps internal worktree bridge payloads in {ok: true, data: ...}.
type WorktreeEnvelope struct {
	OK   bool `json:"ok"`
	Data any  `json:"data"`
}

// Handler wires all local-only Internal Agent Bridge routes to
// biz/service/session, biz/service/bot, and biz/service/workspacert via explicit
// constructor injection.
type Handler struct {
	botOffers            BotOfferService
	bots                 BotDirectoryService
	sessions             SessionIntrospectService
	memory               *botmemory.Service
	items                *workitem.Service
	inbox                *botinbox.Service
	waiters              *botinbox.AskWaiterRegistry
	workbench            *wsworkbench.Service
	worktrees            *wsrt.InternalWorktreeService
	worktreePathFn       WorktreePathResolver
	publicURLFn          PublicURLProvider
	bundledSkillPath     string
	redactor             SecretRedactor
	slots                SlotReleaser
	slotReacquireTimeout time.Duration
}

// HandlerOption customizes optional dependencies on the Agent Bridge Handler.
type HandlerOption func(*Handler)

// WithBots attaches a read-only BotDirectoryService for GET /internal/v1/bots
// and caller identity introspection.
func WithBots(b BotDirectoryService) HandlerOption {
	return func(h *Handler) {
		h.bots = b
	}
}

// WithSessions attaches a read-only SessionIntrospectService for session
// summary, whoami, and bot offer status queries.
func WithSessions(s SessionIntrospectService) HandlerOption {
	return func(h *Handler) {
		h.sessions = s
	}
}

// WithWorktreePathResolver attaches a callback resolving worktree IDs to local
// filesystem paths for whoami and session introspection.
func WithWorktreePathResolver(fn WorktreePathResolver) HandlerOption {
	return func(h *Handler) {
		h.worktreePathFn = fn
	}
}

// WithPublicURLProvider attaches a callback returning the live loopback ELLO_URL.
func WithPublicURLProvider(fn PublicURLProvider) HandlerOption {
	return func(h *Handler) {
		h.publicURLFn = fn
	}
}

// WithBundledSkillPath configures the local bundled skills/ello path surfaced
// by GET /internal/v1/whoami.
func WithBundledSkillPath(p string) HandlerOption {
	return func(h *Handler) {
		h.bundledSkillPath = strings.TrimSpace(p)
	}
}

// WithRedactor attaches a SecretRedactor to scrub internal bridge text outputs.
func WithRedactor(r SecretRedactor) HandlerOption {
	return func(h *Handler) {
		h.redactor = r
	}
}

// WithSlotReleaser attaches a SlotReleaser for POST /internal/v1/ask --wait.
func WithSlotReleaser(s SlotReleaser) HandlerOption {
	return func(h *Handler) {
		h.slots = s
	}
}

// WithSlotReacquireTimeout overrides the bounded deadline used when reacquiring
// a released concurrency slot before returning an inline ask response.
func WithSlotReacquireTimeout(d time.Duration) HandlerOption {
	return func(h *Handler) {
		if d > 0 {
			h.slotReacquireTimeout = d
		}
	}
}

// WithWorkbench attaches a WorkbenchService for /internal/v1/workbench/*.
func WithWorkbench(w *wsworkbench.Service) HandlerOption {
	return func(h *Handler) {
		h.workbench = w
	}
}

// WithWorktree attaches an InternalWorktreeService for /internal/v1/worktree*.
func WithWorktree(w *wsrt.InternalWorktreeService) HandlerOption {
	return func(h *Handler) {
		h.worktrees = w
	}
}

// NewHandler constructs a thin Internal Agent Bridge Handler.
func NewHandler(
	botOffers BotOfferService,
	memory *botmemory.Service,
	items *workitem.Service,
	inbox *botinbox.Service,
	waiters *botinbox.AskWaiterRegistry,
	opts ...HandlerOption,
) *Handler {
	h := &Handler{
		botOffers: botOffers,
		memory:    memory,
		items:     items,
		inbox:     inbox,
		waiters:   waiters,
	}
	if si, ok := botOffers.(SessionIntrospectService); ok {
		h.sessions = si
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
		if provider, ok := h.sessions.(noticeEmitterProvider); ok {
			h.inbox.SetNoticeEmitter(provider.EmitSystemNotice)
		} else if provider, ok := h.botOffers.(noticeEmitterProvider); ok {
			h.inbox.SetNoticeEmitter(provider.EmitSystemNotice)
		}
	}
	return h
}

// SetCallerScope attaches the authenticated Run token scope to c.
func SetCallerScope(c *app.RequestContext, scope *workitem.InternalCallerScope) {
	if c != nil && scope != nil {
		c.Set(callerScopeReqKey, scope)
	}
}

// WithCallerScope attaches the authenticated Run token scope to ctx.
func WithCallerScope(ctx context.Context, scope *workitem.InternalCallerScope) context.Context {
	return context.WithValue(ctx, callerScopeKey, scope)
}

func callerScopeFromRequest(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(callerScopeReqKey); ok {
			if s, ok2 := v.(*workitem.InternalCallerScope); ok2 && s != nil {
				return s, true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(callerScopeKey).(*workitem.InternalCallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

// InternalErrorResponse matches the canonical Internal Agent Bridge error envelope.
type InternalErrorResponse struct {
	OK        bool              `json:"ok"`
	ErrorCode string            `json:"error_code"`
	Message   string            `json:"message"`
	Retryable bool              `json:"retryable"`
	Details   map[string]string `json:"details"`
}

// WriteInternalError writes a structured Internal Agent Bridge error JSON response.
func WriteInternalError(
	c *app.RequestContext,
	status int,
	errorCode, message string,
	retryable bool,
	details map[string]string,
) {
	if details == nil {
		details = map[string]string{}
	}
	c.Response.Header.Set("Content-Type", utf8JSONContentType)
	c.AbortWithStatusJSON(status, InternalErrorResponse{
		OK:        false,
		ErrorCode: errorCode,
		Message:   message,
		Retryable: retryable,
		Details:   details,
	})
}

// WriteDomainError maps a domain pkg/errno error to the canonical Internal Agent
// Bridge error envelope and aborts further middleware execution.
func WriteDomainError(c *app.RequestContext, err error) {
	e := errno.FromError(err)
	WriteInternalError(c, e.HTTPStatus, e.Key, e.Message, e.Retryable, e.Details)
}

func requireCallerScope(ctx context.Context, c *app.RequestContext) (*workitem.InternalCallerScope, bool) {
	scope, ok := callerScopeFromRequest(ctx, c)
	if !ok {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.", false, nil)
		return nil, false
	}
	if err := AssertScopeHeadersMatch(c, scope); err != nil {
		WriteDomainError(c, err)
		return nil, false
	}
	return scope, true
}

func derefScopeStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// AssertScopeHeadersMatch verifies that any caller-supplied X-Ello-* scope
// headers match the authenticated run token scope, rejecting forged headers
// with HTTP 403 SWARM_SCOPE_FORBIDDEN across all /internal/v1/* routes.
func AssertScopeHeadersMatch(c *app.RequestContext, scope *workitem.InternalCallerScope) error {
	checks := [][2]string{
		{"X-Ello-Run-Id", scope.RunID},
		{"X-Ello-Session-Id", scope.SessionID},
		{"X-Ello-Bot-Id", scope.BotID},
		{"X-Ello-Swarm-Id", derefScopeStr(scope.SwarmID)},
		{"X-Ello-Dispatch-Id", derefScopeStr(scope.DispatchID)},
		{"X-Ello-Project-Id", derefScopeStr(scope.ProjectID)},
	}
	for _, pair := range checks {
		provided := strings.TrimSpace(string(c.Request.Header.Peek(pair[0])))
		if provided != "" && provided != pair[1] {
			return errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Header %q does not match the authenticated run token scope.", strings.ToLower(pair[0])),
			).WithDetails(map[string]string{
				"header":   strings.ToLower(pair[0]),
				"expected": pair[1],
			})
		}
	}
	return nil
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

func boolWithDefault(v *bool, defaultVal bool) bool {
	if v == nil {
		return defaultVal
	}
	return *v
}

func intPtrFromInt32(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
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
