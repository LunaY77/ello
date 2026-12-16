// Package orchestrate provides thin Hertz HTTP handlers for the 10 public
// Swarm & Workflow control-plane routes (/v1/swarms/*, /v1/workflows/*) and
// the 10 internal Agent Bridge routes (/internal/v1/swarm/*, /internal/v1/mail/*).
package orchestrate

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const callerScopeReqKey = "ello.internal_caller_scope"

type callerScopeCtxKey int

const callerScopeKey callerScopeCtxKey = 1

// Config wires dependencies for the thin Orchestrate Hertz Handler via
// explicit constructor injection.
type Config struct {
	Swarm            *svc.SwarmService
	Mailbox          *svc.MailboxService
	Workflow         *svc.WorkflowEngine
	Verifier         mw.TokenVerifier
	DrainChecker     mw.DrainChecker
	IdempotencyStore mw.IdempotencyStore
	Redactor         svc.SecretRedactor
}

// Handler wires the 10 public control-plane routes and 10 internal Agent Bridge
// routes to biz/service/orchestrate.
type Handler struct {
	swarm        *svc.SwarmService
	mailbox      *svc.MailboxService
	workflow     *svc.WorkflowEngine
	verifier     mw.TokenVerifier
	drainChecker mw.DrainChecker
	idemStore    mw.IdempotencyStore
	redactor     svc.SecretRedactor
}

// NewHandler constructs a thin Orchestrate Hertz Handler.
func NewHandler(cfg Config) *Handler {
	return &Handler{
		swarm:        cfg.Swarm,
		mailbox:      cfg.Mailbox,
		workflow:     cfg.Workflow,
		verifier:     cfg.Verifier,
		drainChecker: cfg.DrainChecker,
		idemStore:    cfg.IdempotencyStore,
		redactor:     cfg.Redactor,
	}
}

// RegisterRoutes mounts all 10 public control-plane routes (/v1/swarms/* and
// /v1/workflows/*) onto r, enforcing control-plane RBAC (local_admin and
// ui_client only; execution_node is rejected with 403).
func (h *Handler) RegisterRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	base := make([]app.HandlerFunc, 0, len(extraMW)+3)
	base = append(base, extraMW...)
	if h.verifier != nil {
		var authOpts []mw.AuthOption
		if h.drainChecker != nil {
			authOpts = append(authOpts, mw.WithDrainChecker(h.drainChecker))
		}
		base = append(base, mw.Auth(h.verifier, authOpts...))
	}
	base = append(base, mw.RequireRole(mw.RoleLocalAdmin, mw.RoleUIClient))

	withBase := func(fn app.HandlerFunc) []app.HandlerFunc {
		chain := make([]app.HandlerFunc, 0, len(base)+1)
		chain = append(chain, base...)
		return append(chain, fn)
	}
	withIdem := func(fn app.HandlerFunc) []app.HandlerFunc {
		chain := make([]app.HandlerFunc, 0, len(base)+2)
		chain = append(chain, base...)
		if h.idemStore != nil {
			chain = append(chain, mw.Idempotency(h.idemStore))
		}
		return append(chain, fn)
	}

	// Swarm read-only endpoints.
	r.GET("/v1/swarms/:swarm_id/tasks", withBase(h.ListSwarmTasks)...)
	r.GET("/v1/swarms/:swarm_id/messages", withBase(h.ListSwarmMessages)...)

	// Static prefix /events/:event_name MUST be registered before /:wf_id.
	r.POST("/v1/workflows/events/:event_name", withBase(h.TriggerEventWorkflows)...)
	r.POST("/v1/workflows/:wf_id/run", withIdem(h.RunWorkflow)...)
	r.GET("/v1/workflows/:wf_id/runs", withBase(h.ListWorkflowRuns)...)
	r.GET("/v1/workflows", withBase(h.ListWorkflows)...)
	r.POST("/v1/workflows", withIdem(h.CreateWorkflow)...)
	r.GET("/v1/workflows/:wf_id", withBase(h.GetWorkflow)...)
	r.PATCH("/v1/workflows/:wf_id", withBase(h.UpdateWorkflow)...)
	r.DELETE("/v1/workflows/:wf_id", withBase(h.DeleteWorkflow)...)
}

// RegisterInternalRoutes mounts all 10 local-only Internal Agent Bridge routes
// (/internal/v1/swarm/* and /internal/v1/mail/*) onto r.
func (h *Handler) RegisterInternalRoutes(r route.IRouter, extraMW ...app.HandlerFunc) {
	withMW := func(fn app.HandlerFunc) []app.HandlerFunc {
		chain := make([]app.HandlerFunc, 0, len(extraMW)+1)
		chain = append(chain, extraMW...)
		return append(chain, fn)
	}

	r.POST("/internal/v1/swarm/spawn", withMW(h.SwarmSpawn)...)
	r.POST("/internal/v1/swarm/status", withMW(h.SwarmStatus)...)
	r.POST("/internal/v1/swarm/reassign", withMW(h.SwarmReassign)...)
	r.POST("/internal/v1/swarm/complete", withMW(h.SwarmComplete)...)
	r.POST("/internal/v1/swarm/submit", withMW(h.SwarmSubmit)...)
	r.POST("/internal/v1/swarm/review", withMW(h.SwarmReview)...)

	r.POST("/internal/v1/mail/send", withMW(h.MailSend)...)
	r.POST("/internal/v1/mail/ask", withMW(h.MailAsk)...)
	r.POST("/internal/v1/mail/inbox", withMW(h.MailInbox)...)
	r.POST("/internal/v1/mail/reply", withMW(h.MailReply)...)
}

// SetCallerScope attaches the authenticated run token scope to c.
func SetCallerScope(c *app.RequestContext, scope *svc.CallerScope) {
	if c != nil && scope != nil {
		c.Set(callerScopeReqKey, scope)
	}
}

// WithCallerScope attaches the authenticated run token scope to ctx.
func WithCallerScope(ctx context.Context, scope *svc.CallerScope) context.Context {
	return context.WithValue(ctx, callerScopeKey, scope)
}

func resolveCallerScope(ctx context.Context, c *app.RequestContext) (*svc.CallerScope, bool) {
	if c != nil {
		if v, ok := c.Get(callerScopeReqKey); ok {
			if s, ok2 := v.(*svc.CallerScope); ok2 && s != nil {
				return s, true
			}
			if b, ok2 := v.(*botsvc.InternalCallerScope); ok2 && b != nil {
				return &svc.CallerScope{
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
		if s, ok := ctx.Value(callerScopeKey).(*svc.CallerScope); ok && s != nil {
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

func writeInternalDomainError(c *app.RequestContext, err error) {
	e := errno.FromError(err)
	WriteInternalError(c, e.HTTPStatus, e.Key, e.Message, e.Retryable, e.Details)
}

func requireInternalScope(ctx context.Context, c *app.RequestContext) (*svc.CallerScope, bool) {
	scope, ok := resolveCallerScope(ctx, c)
	if !ok {
		WriteInternalError(c, http.StatusUnauthorized, "INVALID_RUN_TOKEN", "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.", false, nil)
		return nil, false
	}
	if err := assertScopeHeadersMatch(c, scope); err != nil {
		writeInternalDomainError(c, err)
		return nil, false
	}
	return scope, true
}

func assertScopeHeadersMatch(c *app.RequestContext, scope *svc.CallerScope) error {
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
func resolveScopedSwarmID(scope *svc.CallerScope, reqSwarmID *string) (string, error) {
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
	raw := c.Request.Header.Peek(mw.IdempotencyKeyHeader)
	if len(raw) == 0 {
		return nil
	}
	if strings.TrimSpace(string(raw)) == "" {
		return errno.WorkflowValidationError.WithMessage("Idempotency-Key header must not be empty.").
			WithDetails(map[string]string{"header": mw.IdempotencyKeyHeader})
	}
	return nil
}

func (h *Handler) checkDraining() bool {
	if h.drainChecker != nil && h.drainChecker.IsDraining() {
		return true
	}
	return h.workflow != nil && h.workflow.IsDraining()
}
