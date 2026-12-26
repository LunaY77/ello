// Package orchestrate provides thin Hertz HTTP handlers for the public
// Swarm & Automation control-plane routes (/v1/swarms/*, /v1/automations/*) and
// the internal Agent Bridge routes (/internal/v1/swarm/*, /internal/v1/mail/*,
// /internal/v1/automations/*).
package orchestrate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type callerScopeCtxKey int

const callerScopeKey callerScopeCtxKey = 1

// Config wires dependencies for the thin Orchestrate Hertz Handler via
// explicit constructor injection.
type Config struct {
	Swarm        *swarm.Service
	Mailbox      *mailbox.Service
	Automation   *automation.Engine
	EventWaits   *eventwait.Service
	DrainChecker middleware.DrainChecker
	Redactor     orchports.SecretRedactor
}

// Handler wires the public control-plane routes and internal Agent Bridge
// routes to biz/service/orchestrate/{swarm,mailbox,automation,eventwait}.
type Handler struct {
	swarm        *swarm.Service
	mailbox      *mailbox.Service
	automation   *automation.Engine
	eventWaits   *eventwait.Service
	drainChecker middleware.DrainChecker
	redactor     orchports.SecretRedactor
}

// NewHandler constructs a thin Orchestrate Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		swarm:        cfg.Swarm,
		mailbox:      cfg.Mailbox,
		automation:   cfg.Automation,
		eventWaits:   cfg.EventWaits,
		drainChecker: cfg.DrainChecker,
		redactor:     cfg.Redactor,
	}
}

// SetCallerScope attaches the authenticated run token scope to c.
func SetCallerScope(c *app.RequestContext, scope *orchports.CallerScope) {
	if c != nil && scope != nil {
		c.Set(middleware.AgentScopeReqKey, scope)
	}
}

// WithCallerScope attaches the authenticated run token scope to ctx.
func WithCallerScope(ctx context.Context, scope *orchports.CallerScope) context.Context {
	return context.WithValue(ctx, callerScopeKey, scope)
}

func resolveCallerScope(ctx context.Context, c *app.RequestContext) (*orchports.CallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(middleware.AgentScopeReqKey); ok {
			if s, ok2 := v.(*orchports.CallerScope); ok2 && s != nil {
				return s, true
			}
			if a, ok2 := v.(*middleware.AgentScope); ok2 && a != nil {
				return orchScopeFromAgentScope(a), true
			}
			if b, ok2 := v.(*workitem.InternalCallerScope); ok2 && b != nil {
				return &orchports.CallerScope{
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
	if a, ok := middleware.AgentScopeFromRequest(ctx, c); ok && a != nil {
		return orchScopeFromAgentScope(a), true
	}
	if ctx != nil {
		if s, ok := ctx.Value(callerScopeKey).(*orchports.CallerScope); ok && s != nil {
			return s, true
		}
	}
	return nil, false
}

func orchScopeFromAgentScope(a *middleware.AgentScope) *orchports.CallerScope {
	if a == nil {
		return nil
	}
	return &orchports.CallerScope{
		RunID:      a.RunID,
		SessionID:  a.SessionID,
		BotID:      a.BotID,
		ProjectID:  a.ProjectID,
		SwarmID:    a.SwarmID,
		DispatchID: a.DispatchID,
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

// WriteInternalError writes a structured Internal Agent Bridge error response.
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

func (h *Handler) writeInternalDomainError(ctx context.Context, c *app.RequestContext, err error) {
	e := errno.FromError(err)
	var domainErr errno.ErrNo
	isDomainErr := errors.As(err, &domainErr)
	if e.HTTPStatus >= http.StatusInternalServerError || !isDomainErr {
		rawErr := "<nil>"
		if err != nil {
			rawErr = err.Error()
		}
		redactedErr := h.redactErrorText(rawErr)
		reqPath := ""
		if c != nil {
			reqPath = string(c.Request.URI().Path())
		}
		slog.ErrorContext(
			ctx,
			"internal orchestrate bridge error",
			"path", reqPath,
			"error_code", e.Key,
			"http_status", e.HTTPStatus,
			"error", redactedErr,
		)
	}
	WriteInternalError(c, e.HTTPStatus, e.Key, e.Message, e.Retryable, e.Details)
}

func (h *Handler) redactErrorText(text string) string {
	if text == "" {
		return ""
	}
	if h != nil && h.redactor != nil {
		return h.redactor.RedactText(text)
	}
	return eventbus.NewSecretRedactor().RedactText(text)
}

func (h *Handler) requireInternalScope(ctx context.Context, c *app.RequestContext) (*orchports.CallerScope, bool) {
	scope, ok := resolveCallerScope(ctx, c)
	if !ok {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.", false, nil)
		return nil, false
	}
	if err := assertScopeHeadersMatch(c, scope); err != nil {
		h.writeInternalDomainError(ctx, c, err)
		return nil, false
	}
	return scope, true
}

func assertScopeHeadersMatch(c *app.RequestContext, scope *orchports.CallerScope) error {
	if scope == nil {
		return nil
	}
	return middleware.AssertAgentScopeHeadersMatch(c, &middleware.AgentScope{
		RunID:      scope.RunID,
		SessionID:  scope.SessionID,
		BotID:      scope.BotID,
		ProjectID:  scope.ProjectID,
		SwarmID:    scope.SwarmID,
		DispatchID: scope.DispatchID,
	})
}

func derefTrimmed(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// resolveScopedSwarmID enforces that whenever the authenticated run token is
// bound to a swarm (scope.SwarmID != nil), any request-body swarm_id must match
// it exactly (otherwise 403 SWARM_SCOPE_FORBIDDEN), and omitted body swarm_id
// inherits scope.SwarmID.
func resolveScopedSwarmID(scope *orchports.CallerScope, reqSwarmID *string) (string, error) {
	tokSwarm := ""
	if scope != nil {
		tokSwarm = derefTrimmed(scope.SwarmID)
	}
	bodySwarm := derefTrimmed(reqSwarmID)
	if tokSwarm != "" {
		if bodySwarm != "" && bodySwarm != tokSwarm {
			return "", errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Run token is scoped to swarm %q, cannot act on swarm %q.", tokSwarm, bodySwarm),
			).WithDetails(map[string]string{
				"token_swarm_id":     tokSwarm,
				"requested_swarm_id": bodySwarm,
			})
		}
		return tokSwarm, nil
	}
	return bodySwarm, nil
}

func optionalStringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func extractTraceHeaders(c *app.RequestContext, bodyTP, bodyTS *string) (tp, ts *string) {
	tp = bodyTP
	if tp == nil || strings.TrimSpace(*tp) == "" {
		if hdr := strings.TrimSpace(string(c.Request.Header.Peek("Traceparent"))); hdr != "" {
			tp = &hdr
		}
	}
	ts = bodyTS
	if ts == nil || strings.TrimSpace(*ts) == "" {
		if hdr := strings.TrimSpace(string(c.Request.Header.Peek("Tracestate"))); hdr != "" {
			ts = &hdr
		}
	}
	return tp, ts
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

func bindStrictOptionalObject(c *app.RequestContext, req any) (pack.FieldSet, error) {
	trimmed := bytes.TrimSpace(c.Request.Body())
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, errno.ValidationError.WithMessage("Request JSON body cannot be null.")
	}
	return pack.BindOptional(c, req)
}

func checkBlankIdempotencyHeader(c *app.RequestContext) error {
	raw := c.Request.Header.Peek(middleware.IdempotencyKeyHeader)
	if len(raw) == 0 {
		return nil
	}
	if strings.TrimSpace(string(raw)) == "" {
		return errno.WorkflowValidationError.WithMessage("Idempotency-Key header must not be empty.").
			WithDetails(map[string]string{"header": middleware.IdempotencyKeyHeader})
	}
	return nil
}

func (h *Handler) checkDraining() bool {
	if h.drainChecker != nil && h.drainChecker.IsDraining() {
		return true
	}
	return h.automation != nil && h.automation.IsDraining()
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

func validatePageLimit32(raw *int32, defaultVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	val := int(*raw)
	if val < 1 || val > maxVal {
		return 0, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxVal))
	}
	return val, nil
}

func intOrDefault(raw *int32, defaultVal int) int {
	if raw == nil {
		return defaultVal
	}
	return int(*raw)
}

func boolOrDefault(raw *bool, defaultVal bool) bool {
	if raw == nil {
		return defaultVal
	}
	return *raw
}

func timeoutFromSeconds(raw *float64) time.Duration {
	if raw == nil {
		return 0
	}
	return time.Duration(*raw * float64(time.Second))
}

func rejectLiteralNullBody(c *app.RequestContext) error {
	if bytes.Equal(bytes.TrimSpace(c.Request.Body()), []byte("null")) {
		return errno.ValidationError.WithMessage("Request JSON body cannot be null.")
	}
	return nil
}

func (h *Handler) requireSwarm(msg string) error {
	if h.swarm == nil {
		return errno.ServiceUnavailable.WithMessage(msg)
	}
	return nil
}

func (h *Handler) requireMailbox() error {
	if h.mailbox == nil {
		return errno.ServiceUnavailable.WithMessage("Mailbox service is not configured.")
	}
	return nil
}

func (h *Handler) requireAutomation() error {
	if h.automation == nil {
		return errno.ServiceUnavailable.WithMessage("Automation engine is not configured.")
	}
	return nil
}

func (h *Handler) requireAutomationWritable() error {
	if err := h.requireAutomation(); err != nil {
		return err
	}
	if h.checkDraining() {
		return errno.ServerDraining
	}
	return nil
}

func (h *Handler) requireEventWaits() error {
	if h.eventWaits == nil {
		return errno.ServiceUnavailable.WithMessage("Event wait service is not configured.")
	}
	return nil
}
