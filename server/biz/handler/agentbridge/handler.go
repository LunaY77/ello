// Package agentbridge implements thin Hertz HTTP handlers for the 11 M1-B2b
// local-only Internal Agent Bridge routes (/internal/v1/ask,
// /internal/v1/bots/offer, /internal/v1/items/*, /internal/v1/memory/*).
// These routes are physically isolated from public OpenAPI and public routers.
package agentbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"

	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	utf8JSONContentType = "application/json; charset=utf-8"
	callerScopeReqKey   = "ello.internal_caller_scope"
)

type callerScopeCtxKey struct{}

// SecretRedactor optionally scrubs secrets from internal bridge tool outputs.
type SecretRedactor interface {
	RedactText(text string) string
}

// SlotReleaser optionally releases and reacquires an LLM concurrency slot while
// POST /internal/v1/ask blocks with wait=true.
type SlotReleaser interface {
	ReleaseSlot(ctx context.Context, scope botsvc.InternalCallerScope, inboxItemID string) error
	ReacquireSlot(ctx context.Context, scope botsvc.InternalCallerScope, inboxItemID string) error
}

// Handler wires all 21 local-only M1 Agent Bridge routes to biz/service/bot
// and biz/service/workspacert.
type Handler struct {
	bots      *botsvc.Service
	memory    *botsvc.MemoryService
	items     *botsvc.WorkItemService
	inbox     *botsvc.InboxService
	waiters   *botsvc.AskWaiterRegistry
	workbench *wsrt.WorkbenchService
	worktrees *wsrt.InternalWorktreeService
	redactor  SecretRedactor
	slots     SlotReleaser
}

// HandlerOption customizes optional dependencies on the Agent Bridge Handler.
type HandlerOption func(*Handler)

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

// WithWorkbench attaches a WorkbenchService for /internal/v1/workbench/*.
func WithWorkbench(w *wsrt.WorkbenchService) HandlerOption {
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
	bots *botsvc.Service,
	memory *botsvc.MemoryService,
	items *botsvc.WorkItemService,
	inbox *botsvc.InboxService,
	waiters *botsvc.AskWaiterRegistry,
	opts ...HandlerOption,
) *Handler {
	h := &Handler{
		bots:    bots,
		memory:  memory,
		items:   items,
		inbox:   inbox,
		waiters: waiters,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated package
// route functions in agent_bridge_service.go.
func ConfigureDefault(h *Handler) {
	defaultHandlerMu.Lock()
	defaultHandler = h
	defaultHandlerMu.Unlock()
}

func currentHandler() *Handler {
	defaultHandlerMu.RLock()
	h := defaultHandler
	defaultHandlerMu.RUnlock()
	return h
}

// SetCallerScope attaches the authenticated Run token scope to c.
func SetCallerScope(c *app.RequestContext, scope *botsvc.InternalCallerScope) {
	if c != nil && scope != nil {
		c.Set(callerScopeReqKey, scope)
	}
}

// WithCallerScope attaches the authenticated Run token scope to ctx.
func WithCallerScope(ctx context.Context, scope *botsvc.InternalCallerScope) context.Context {
	return context.WithValue(ctx, callerScopeCtxKey{}, scope)
}

func callerScopeFromRequest(ctx context.Context, c *app.RequestContext) (*botsvc.InternalCallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(callerScopeReqKey); ok {
			if s, ok2 := v.(*botsvc.InternalCallerScope); ok2 && s != nil {
				return s, true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(callerScopeCtxKey{}).(*botsvc.InternalCallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

// InternalErrorResponse matches Python's canonical Internal Agent Bridge error shape.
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

func writeDomainError(c *app.RequestContext, err error) {
	WriteDomainError(c, err)
}

func writeJSON(c *app.RequestContext, status int, payload any) {
	c.Response.Header.Set("Content-Type", utf8JSONContentType)
	c.JSON(status, payload)
}

func requireCallerScope(ctx context.Context, c *app.RequestContext) (*botsvc.InternalCallerScope, bool) {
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
func AssertScopeHeadersMatch(c *app.RequestContext, scope *botsvc.InternalCallerScope) error {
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

func decodeStrictJSON(body []byte, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errno.ValidationError.WithMessage("Request JSON body is required.")
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return nil, errno.ValidationError.WithMessage("Invalid JSON request body.")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, errno.ValidationError.WithMessage(err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errno.ValidationError.WithMessage("Unexpected trailing tokens in JSON body.")
	}
	return rawMap, nil
}

func hasRawField(raw map[string]json.RawMessage, key string) bool {
	_, ok := raw[key]
	return ok
}

func parseBoolQuery(c *app.RequestContext, name string, defaultVal bool) (bool, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	return val, nil
}

func parseIntQuery(c *app.RequestContext, name string, defaultVal, minVal, maxVal int) (int, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func optionalQueryString(c *app.RequestContext, name string) *string {
	if !c.QueryArgs().Has(name) {
		return nil
	}
	val := string(c.QueryArgs().Peek(name))
	if val == "" {
		return nil
	}
	return &val
}

func (h *Handler) redactText(s string) string {
	if h == nil || h.redactor == nil || s == "" {
		return s
	}
	return h.redactor.RedactText(s)
}

func (h *Handler) redactStringMap(m map[string]any) map[string]any {
	if h == nil || h.redactor == nil || m == nil {
		return m
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if str, ok := v.(string); ok {
			out[k] = h.redactor.RedactText(str)
		} else {
			out[k] = v
		}
	}
	return out
}
