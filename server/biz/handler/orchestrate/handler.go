// Package orchestrate provides thin Hertz HTTP handlers for the unified
// Swarm, Mail, Delegation, Event Wait, and Automation control-plane routes
// (/v1/swarms/*, /v1/mail/*, /v1/delegate/*, /v1/waits*, /v1/automations/*).
package orchestrate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/automation"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/eventwait"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/mailbox"
	orchports "github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/swarm"
	peersvc "github.com/LunaY77/ello/server/biz/service/peer"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Config wires dependencies for the thin Orchestrate Hertz Handler via
// explicit constructor injection.
type Config struct {
	Swarm        *swarm.Service
	Mailbox      *mailbox.Service
	Automation   *automation.Engine
	EventWaits   *eventwait.Service
	Peer         *peersvc.Service
	DrainChecker middleware.DrainChecker
	Redactor     orchports.SecretRedactor
}

// Handler wires the unified control-plane routes to
// biz/service/orchestrate/{swarm,mailbox,automation,eventwait} and peer federation.
type Handler struct {
	swarm        *swarm.Service
	mailbox      *mailbox.Service
	automation   *automation.Engine
	eventWaits   *eventwait.Service
	peer         *peersvc.Service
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
		peer:         cfg.Peer,
		drainChecker: cfg.DrainChecker,
		redactor:     cfg.Redactor,
	}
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

func derefTrimmed(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// resolveScopedSwarmID enforces that whenever the authenticated run token is
// bound to a swarm (scope.SwarmID != nil), any request-body swarm_id must match
// it exactly (otherwise 403 auth.forbidden), and omitted body swarm_id
// inherits scope.SwarmID.
func resolveScopedSwarmID(scope *orchports.CallerScope, reqSwarmID *string) (string, error) {
	tokSwarm := ""
	if scope != nil {
		tokSwarm = derefTrimmed(scope.SwarmID)
	}
	bodySwarm := derefTrimmed(reqSwarmID)
	if tokSwarm != "" {
		if bodySwarm != "" && bodySwarm != tokSwarm {
			return "", errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Run token is scoped to swarm %q, cannot act on swarm %q.", tokSwarm, bodySwarm),
			).WithDetails(map[string]string{
				"scope_kind":         "swarm",
				"token_swarm_id":     tokSwarm,
				"requested_swarm_id": bodySwarm,
			}).WithDiagnosis(errno.CategoryAuth, errno.StageAuthGate, "swarm_scope_mismatch")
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

func rejectNullFields(fields pack.FieldSet, baseErr errno.Spec, keys ...string) error {
	for _, k := range keys {
		if fields.IsNull(k) {
			msg := fmt.Sprintf("Field %q cannot be null.", k)
			return baseErr.WithMessage(msg).
				WithFields(errno.FieldError{
					Path:    "/" + k,
					Reason:  "null_not_allowed",
					Message: msg,
				}).
				WithDetails(map[string]string{"field": k})
		}
	}
	return nil
}

func bindStrictOptionalObject(c *app.RequestContext, req any) (pack.FieldSet, error) {
	trimmed := bytes.TrimSpace(c.Request.Body())
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, errno.InvalidRequest.WithMessage("Request JSON body cannot be null.")
	}
	return pack.BindOptional(c, req)
}

func checkBlankIdempotencyHeader(c *app.RequestContext) error {
	raw := c.Request.Header.Peek(middleware.IdempotencyKeyHeader)
	if len(raw) == 0 {
		return nil
	}
	if strings.TrimSpace(string(raw)) == "" {
		return errno.ValidationError.WithMessage("Idempotency-Key header must not be empty.").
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
		return errno.ServiceUnavailable
	}
	return nil
}

func (h *Handler) requireEventWaits() error {
	if h.eventWaits == nil {
		return errno.ServiceUnavailable.WithMessage("Event wait service is not configured.")
	}
	return nil
}
