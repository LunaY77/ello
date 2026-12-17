// Package connector provides thin Hertz HTTP handlers for the 18 public
// connector control-plane/webhook routes (/v1/connectors/*) and 4 internal
// GitHub Agent Bridge routes (/internal/v1/github/*).
package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	conngh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	callerScopeReqKey     = "ello.internal_caller_scope"
	defaultConnectorLimit = 50
	maxConnectorLimit     = 200
)

type callerScopeCtxKey int

const callerScopeKey callerScopeCtxKey = 1

// Config injects domain services and middleware ports into Handler.
type Config struct {
	Manager      *conncore.Manager
	GitHub       *conngh.Service
	DrainChecker middleware.DrainChecker
	Redactor     conncore.SecretRedactor
}

// Handler wires the 18 public connector routes and 4 internal GitHub routes.
type Handler struct {
	manager      *conncore.Manager
	github       *conngh.Service
	drainChecker middleware.DrainChecker
	redactor     conncore.SecretRedactor
}

// NewHandler constructs a thin Connector Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		manager:      cfg.Manager,
		github:       cfg.GitHub,
		drainChecker: cfg.DrainChecker,
		redactor:     cfg.Redactor,
	}
}

// InternalErrorResponse matches the canonical Internal Agent Bridge error envelope.
type InternalErrorResponse struct {
	OK        bool              `json:"ok"`
	ErrorCode string            `json:"error_code"`
	Message   string            `json:"message"`
	Retryable bool              `json:"retryable"`
	Details   map[string]string `json:"details"`
}

// SetCallerScope attaches the authenticated internal run token scope to c.
func SetCallerScope(c *app.RequestContext, scope *conncore.CallerScope) {
	if c != nil && scope != nil {
		c.Set(callerScopeReqKey, scope)
	}
}

// WithCallerScope attaches the authenticated internal run token scope to ctx.
func WithCallerScope(ctx context.Context, scope *conncore.CallerScope) context.Context {
	return context.WithValue(ctx, callerScopeKey, scope)
}

func resolveCallerScope(ctx context.Context, c *app.RequestContext) (*conncore.CallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(callerScopeReqKey); ok {
			if s, ok2 := v.(*conncore.CallerScope); ok2 && s != nil {
				return s, true
			}
			if b, ok2 := v.(*workitem.InternalCallerScope); ok2 && b != nil {
				return &conncore.CallerScope{
					RunID:      b.RunID,
					SessionID:  b.SessionID,
					BotID:      b.BotID,
					ProjectID:  b.ProjectID,
					SwarmID:    b.SwarmID,
					DispatchID: b.DispatchID,
				}, true
			}
		}
	}
	if ctx != nil {
		if s, ok := ctx.Value(callerScopeKey).(*conncore.CallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

// WriteInternalError writes a structured Internal Agent Bridge error envelope.
func WriteInternalError(c *app.RequestContext, status int, errorCode, message string, retryable bool, details map[string]string) {
	if details == nil {
		details = map[string]string{}
	}
	c.Response.Header.Set("Content-Type", "application/json; charset=utf-8")
	c.AbortWithStatusJSON(status, InternalErrorResponse{
		OK:        false,
		ErrorCode: errorCode,
		Message:   message,
		Retryable: retryable,
		Details:   details,
	})
}

func (h *Handler) activeRedactor() conncore.SecretRedactor {
	if h.redactor != nil {
		return h.redactor
	}
	if h.manager != nil {
		return h.manager.Redactor()
	}
	return nil
}

func (h *Handler) redactText(text string) string {
	if text == "" {
		return text
	}
	if r := h.activeRedactor(); r != nil {
		return r.RedactText(text)
	}
	return text
}

func (h *Handler) sanitizeError(err error) errno.ErrNo {
	e := errno.FromError(err)
	if r := h.activeRedactor(); r != nil {
		e.Message = r.RedactText(e.Message)
		if len(e.Details) > 0 {
			redacted := make(map[string]string, len(e.Details))
			for k, v := range e.Details {
				redacted[k] = r.RedactText(v)
			}
			e.Details = redacted
		}
	}
	return e
}

func (h *Handler) writeError(c *app.RequestContext, err error) {
	pack.Error(c, h.sanitizeError(err))
}

func (h *Handler) writeInternalDomainError(c *app.RequestContext, err error) {
	e := h.sanitizeError(err)
	WriteInternalError(c, e.HTTPStatus, e.Key, e.Message, e.Retryable, e.Details)
}

func (h *Handler) requireInternalScope(ctx context.Context, c *app.RequestContext) (*conncore.CallerScope, bool) {
	scope, ok := resolveCallerScope(ctx, c)
	if !ok {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.", false, nil)
		return nil, false
	}
	if strings.TrimSpace(scope.BotID) == "" {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Authenticated run token scope is missing bot_id.", false, nil)
		return nil, false
	}
	if err := assertScopeHeadersMatch(c, scope); err != nil {
		h.writeInternalDomainError(c, err)
		return nil, false
	}
	return scope, true
}

func assertScopeHeadersMatch(c *app.RequestContext, scope *conncore.CallerScope) error {
	checks := [][2]string{
		{"X-Ello-Run-Id", scope.RunID},
		{"X-Ello-Session-Id", scope.SessionID},
		{"X-Ello-Bot-Id", scope.BotID},
		{"X-Ello-Swarm-Id", derefTrimmed(scope.SwarmID)},
		{"X-Ello-Dispatch-Id", derefTrimmed(scope.DispatchID)},
		{"X-Ello-Project-Id", derefTrimmed(scope.ProjectID)},
	}
	for _, pair := range checks {
		provided := strings.TrimSpace(string(c.Request.Header.Peek(pair[0])))
		if provided != "" && provided != pair[1] {
			return errno.SwarmScopeForbidden.
				WithMessage(fmt.Sprintf("Header %q does not match the authenticated run token scope.", strings.ToLower(pair[0]))).
				WithDetails(map[string]string{
					"header":   strings.ToLower(pair[0]),
					"expected": pair[1],
				})
		}
	}
	return nil
}

func (h *Handler) checkDraining() bool {
	if h.drainChecker != nil && h.drainChecker.IsDraining() {
		return true
	}
	return h.manager != nil && h.manager.IsDraining()
}

func rejectNullFields(fields pack.FieldSet, baseErr errno.ErrNo, keys ...string) error {
	for _, k := range keys {
		if fields.IsNull(k) {
			return baseErr.WithMessage(fmt.Sprintf("Field %q cannot be null.", k)).
				WithDetails(map[string]string{"field": k})
		}
	}
	return nil
}

func validatePageLimit32(raw *int32) (int, error) {
	if raw == nil {
		return defaultConnectorLimit, nil
	}
	val := int(*raw)
	if val < 1 || val > maxConnectorLimit {
		return 0, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxConnectorLimit))
	}
	return val, nil
}

func structToRawJSON(st *structpb.Struct) (json.RawMessage, error) {
	if st == nil {
		return nil, nil
	}
	raw, err := st.MarshalJSON()
	if err != nil {
		return nil, errno.ValidationError.WithMessage("JSON object field could not be serialized.")
	}
	return json.RawMessage(raw), nil
}

func derefTrimmed(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
