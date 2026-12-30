// Package middleware provides composable Hertz HTTP middlewares for the Ello
// control-plane server:
//   - RequestID: propagates or mints a sanitized X-Request-ID header, stripping
//     control characters to prevent HTTP response splitting.
//   - OTelTracing: integrates hertz-contrib/obs-opentelemetry with zero-cost
//     no-op fallback when no SDK exporter is configured.
//   - TraceID: writes X-Trace-ID onto every HTTP response (2xx through 5xx)
//     when an active OpenTelemetry trace exists, without mutating 2xx JSON bodies.
//   - Recovery / RecoveryWithHook: converts handler panics into sanitized 500
//     common.internal_error RFC 9457 responses with structured slog & OTel spans.
//   - WriteError: single control-plane HTTP error exit emitting flat RFC 9457
//     application/problem+json payloads, Retry-After headers, OTel span error
//     attributes, and structured slog diagnostics.
//   - ExtractRealClientIP: extracts the real transport peer address strictly
//     from c.RemoteAddr for RoleAgentRun loopback checks and peer IP recording.
//   - BodyLimit: enforces fail-closed global and per-route request body caps.
//   - Auth / RequireRole / RequireScope / RequireWriteNotDraining: verifies
//     Bearer tokens or one-time stream tickets and enforces role/scope/drain gates.
//   - Idempotency: serializes concurrent mutating requests sharing an
//     Idempotency-Key with 409 common.idempotency_conflict on payload drift.
package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

const (
	requestIDCtxKey     = "ello.request_id"
	traceIDCtxKey       = "ello.trace_id"
	traceSpanCtxKey     = "ello.trace_span"
	errorRedactorCtxKey = "ello.error_redactor"
)

// SetErrorRedactor attaches a request-scoped secret scrubber invoked by
// WriteError / WriteErrorFromRequest on ProblemDetail.Instance in addition to
// global tracer redaction.
func SetErrorRedactor(c *app.RequestContext, fn func(string) string) {
	if c != nil && fn != nil {
		c.Set(errorRedactorCtxKey, fn)
	}
}

var reqSeq atomic.Uint64

// RegisterGoPoolPanicHandler installs a process-wide gopool panic guard so a
// panic inside an asynchronous task never crashes the ello-server daemon.
func RegisterGoPoolPanicHandler(onPanic func(ctx context.Context, r any, stack []byte)) {
	gopool.SetPanicHandler(func(ctx context.Context, r any) {
		if onPanic != nil {
			onPanic(ctx, r, debug.Stack())
		}
	})
}

// TraceID attaches a 32-character hex trace ID to the X-Trace-ID response
// header for every HTTP response (2xx, 3xx, 4xx, and 5xx) and caches the
// active span on RequestContext for downstream error writers. When an active
// OpenTelemetry SDK span is present, its trace ID is used; otherwise an inbound
// W3C traceparent or freshly minted 32-hex correlation ID is bound so error
// payloads (including common.not_found) always carry a valid trace_id. It never
// modifies 2xx response bodies.
func TraceID() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		traceID := resolveOrMintTraceID(ctx, c)
		c.Set(traceIDCtxKey, traceID)
		c.Response.Header.Set("X-Trace-ID", traceID)
		if span := trace.SpanFromContext(ctx); span != nil && span.SpanContext().IsValid() {
			c.Set(traceSpanCtxKey, span)
		}
		c.Next(ctx)
	}
}

func resolveOrMintTraceID(ctx context.Context, c *app.RequestContext) string {
	if traceID := tracer.ActiveTraceID(ctx); traceID != "" {
		return traceID
	}
	return resolveOrMintTraceIDFromRequest(c)
}

func resolveOrMintTraceIDFromRequest(c *app.RequestContext) string {
	if traceID := TraceIDFromRequest(c); tracer.IsValidTraceID(traceID) {
		return traceID
	}
	if c != nil {
		if tp := strings.TrimSpace(string(c.Request.Header.Peek("traceparent"))); tp != "" {
			if traceID := parseTraceParentTraceID(tp); traceID != "" {
				return traceID
			}
		}
	}
	return mintRandomTraceID()
}

func parseTraceParentTraceID(traceparent string) string {
	parts := strings.Split(strings.TrimSpace(traceparent), "-")
	if len(parts) < 4 {
		return ""
	}
	candidate := strings.ToLower(strings.TrimSpace(parts[1]))
	if tracer.IsValidTraceID(candidate) {
		return candidate
	}
	return ""
}

func mintRandomTraceID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err == nil {
		id := hex.EncodeToString(buf[:])
		if tracer.IsValidTraceID(id) {
			return id
		}
	}
	seq := reqSeq.Add(1)
	return fmt.Sprintf("%032x", seq)
}

// TraceIDFromRequest returns the 32-hex trace ID recorded on c by TraceID.
func TraceIDFromRequest(c *app.RequestContext) string {
	if c == nil {
		return ""
	}
	v, ok := c.Get(traceIDCtxKey)
	if !ok {
		return ""
	}
	id, _ := v.(string)
	return id
}

// SpanFromRequest returns the active OpenTelemetry span recorded on c by TraceID.
func SpanFromRequest(c *app.RequestContext) trace.Span {
	if c == nil {
		return nil
	}
	v, ok := c.Get(traceSpanCtxKey)
	if !ok {
		return nil
	}
	span, _ := v.(trace.Span)
	return span
}

// WriteErrorFromRequest writes err as a canonical flat RFC 9457 error response
// using only the RequestContext (recovering any cached OTel span and trace ID
// recorded by TraceID). Prefer WriteError when a request context.Context is
// directly available.
func WriteErrorFromRequest(c *app.RequestContext, err error) {
	span := SpanFromRequest(c)
	traceID := TraceIDFromRequest(c)
	renderAndWriteError(c, span, traceID, err, slog.Error, slog.Debug)
}

// WriteError is the single HTTP error response exit for the control plane.
// It emits a flat RFC 9457 application/problem+json payload populated with
// instance, request_id, trace_id, and Retry-After (when applicable), attaches
// low-cardinality error attributes to the active OTel span, marks 5xx/unknown
// errors on the span with redacted exception details, and emits structured
// slog diagnostics.
func WriteError(ctx context.Context, c *app.RequestContext, err error) {
	var span trace.Span
	if ctx != nil {
		span = trace.SpanFromContext(ctx)
	}
	if span == nil || !span.SpanContext().IsValid() {
		if cached := SpanFromRequest(c); cached != nil && cached.SpanContext().IsValid() {
			span = cached
		}
	}
	traceID := ""
	if ctx != nil {
		traceID = tracer.ActiveTraceID(ctx)
	}
	if traceID == "" {
		traceID = TraceIDFromRequest(c)
	}
	logErr := slog.Error
	logDbg := slog.Debug
	if ctx != nil {
		logErr = func(msg string, args ...any) { slog.ErrorContext(ctx, msg, args...) }
		logDbg = func(msg string, args ...any) { slog.DebugContext(ctx, msg, args...) }
	}
	renderAndWriteError(c, span, traceID, err, logErr, logDbg)
}

func renderAndWriteError(
	c *app.RequestContext,
	span trace.Span,
	traceID string,
	err error,
	logErr func(msg string, args ...any),
	logDbg func(msg string, args ...any),
) {
	if traceID == "" && span != nil && span.SpanContext().IsValid() {
		if candidate := span.SpanContext().TraceID().String(); tracer.IsValidTraceID(candidate) {
			traceID = candidate
		}
	}
	if !tracer.IsValidTraceID(traceID) {
		traceID = resolveOrMintTraceIDFromRequest(c)
		if c != nil {
			c.Set(traceIDCtxKey, traceID)
		}
	}
	c.Response.Header.Set("X-Trace-ID", traceID)

	requestID := RequestIDFromRequest(c)
	instance := sanitizeInstancePath(c, string(c.Request.URI().Path()))
	method := string(c.Request.Method())

	appErr, known := errno.AsError(err)
	if !known {
		appErr = errno.FromError(err)
	}
	if appErr.Code() == errno.NotFound.Code {
		appErr = enrichNotFoundSelfHealing(appErr, instance)
	}
	diag := appErr.Diagnosis()
	status := appErr.HTTPStatus()

	if span != nil && span.IsRecording() {
		tracer.AttachErrorAttributes(span, appErr)
	}

	if status >= http.StatusInternalServerError || !known {
		if span != nil && span.IsRecording() {
			tracer.RecordRedactedError(span, appErr)
		}
		attrs := []any{
			"request_id", requestID,
			"trace_id", traceID,
			"method", method,
			"path", instance,
			"http_status", status,
			"code", appErr.Code(),
			"origin", string(appErr.Origin()),
			"category", string(diag.Category),
			"stage", string(diag.Stage),
			"reason", diag.Reason,
			"retryable", appErr.Retryable(),
			"err", tracer.RedactErrorMessage(appErr),
		}
		if stack := appErr.FormatStack(); stack != "" {
			attrs = append(attrs, "stacktrace", stack)
		}
		logErr("http request failed", attrs...)
	} else {
		// Prevent hertz-contrib/obs-opentelemetry's ServerTracer.Finish hook
		// (which calls semconv.SpanStatusFromHTTPStatusCode without SpanKind)
		// from marking 4xx client errors as codes.Error and polluting server
		// SLA metrics. In OTel SDK, codes.Ok > codes.Error so subsequent Error
		// status updates are ignored.
		if span != nil && span.IsRecording() {
			span.SetStatus(codes.Ok, "")
		}
		logDbg("http client error",
			"request_id", requestID,
			"trace_id", traceID,
			"method", method,
			"path", instance,
			"http_status", status,
			"code", appErr.Code(),
			"origin", string(appErr.Origin()),
			"category", string(diag.Category),
			"stage", string(diag.Stage),
			"reason", diag.Reason,
			"retryable", appErr.Retryable(),
		)
	}

	if retryAfter, ok := appErr.RetryAfterHeader(); ok {
		c.Response.Header.Set("Retry-After", retryAfter)
	}
	payload := appErr.ToProblemDetail(instance, requestID, traceID)
	raw, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		raw = []byte(`{"type":"urn:ello:error:common.internal_error","title":"Internal Server Error","status":500,"detail":"Internal server error.","code":"common.internal_error","origin":"system","retryable":false}`)
		status = http.StatusInternalServerError
	}
	c.Data(status, errno.ProblemJSONContentType, raw)
	c.Abort()
}

func enrichNotFoundSelfHealing(appErr *errno.Error, instance string) *errno.Error {
	if appErr == nil {
		return nil
	}
	if len(appErr.NextActions()) > 0 {
		return appErr
	}
	entity := ""
	if details := appErr.Details(); details != nil {
		entity = strings.ToLower(strings.TrimSpace(details["entity"]))
	}
	if entity == "" {
		entity = inferNotFoundEntityFromPath(instance)
	}
	actions, hint := defaultNotFoundRecovery(entity)
	out := appErr.WithNextActions(actions...)
	if (strings.TrimSpace(out.Hint()) == "" || out.Hint() == errno.NotFound.DefaultHint) && hint != "" {
		out = out.WithHint(hint)
	}
	return out
}

func inferNotFoundEntityFromPath(path string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(path), "/v1/")
	seg, _, _ := strings.Cut(trimmed, "/")
	switch strings.ToLower(seg) {
	case "bots":
		return "bot"
	case "sessions":
		return "session"
	case "items":
		return "work_item"
	case "inbox":
		return "inbox_item"
	case "projects":
		return "project"
	case "worktrees":
		return "worktree"
	case "automations":
		return "automation"
	case "connectors":
		return "connector"
	case "swarms":
		return "swarm"
	default:
		return "route"
	}
}

func defaultNotFoundRecovery(entity string) ([]errno.NextAction, string) {
	switch entity {
	case "bot":
		return []errno.NextAction{
			{Label: "List available bots", Command: "ello bot list --json", Method: http.MethodGet, Path: "/v1/bots"},
		}, "Run 'ello bot list --json' or GET /v1/bots to inspect valid bot IDs before retrying."
	case "session":
		return []errno.NextAction{
			{Label: "List available sessions", Command: "ello session list --json", Method: http.MethodGet, Path: "/v1/sessions"},
		}, "Run 'ello session list --json' or GET /v1/sessions to confirm the session ID."
	case "work_item", "item":
		return []errno.NextAction{
			{Label: "List work items", Command: "ello item list --json", Method: http.MethodGet, Path: "/v1/items"},
		}, "Run 'ello item list --json' or GET /v1/items to inspect active work item IDs."
	case "inbox_item", "inbox":
		return []errno.NextAction{
			{Label: "List pending inbox cards", Command: "ello inbox list --json", Method: http.MethodGet, Path: "/v1/inbox"},
		}, "Run 'ello inbox list --json' or GET /v1/inbox to inspect valid inbox item IDs."
	case "project":
		return []errno.NextAction{
			{Label: "List registered projects", Command: "ello project list --json", Method: http.MethodGet, Path: "/v1/projects"},
		}, "Run 'ello project list --json' or GET /v1/projects to inspect valid project IDs."
	case "worktree":
		return []errno.NextAction{
			{Label: "List worktrees", Command: "ello worktree list --json", Method: http.MethodGet, Path: "/v1/worktrees"},
		}, "Run 'ello worktree list --json' or GET /v1/worktrees to inspect valid worktree IDs."
	case "automation":
		return []errno.NextAction{
			{Label: "List automations", Command: "ello automation list --json", Method: http.MethodGet, Path: "/v1/automations"},
		}, "Run 'ello automation list --json' or GET /v1/automations to inspect valid automation IDs."
	case "connector":
		return []errno.NextAction{
			{Label: "List connectors", Command: "ello connector list --json", Method: http.MethodGet, Path: "/v1/connectors"},
		}, "Run 'ello connector list --json' or GET /v1/connectors to inspect valid connector IDs."
	case "swarm", "delegation", "task":
		return []errno.NextAction{
			{Label: "Check delegation status", Command: "ello delegate status --json", Method: http.MethodPost, Path: "/v1/delegate/status"},
		}, "Run 'ello delegate status --json' or POST /v1/delegate/status to inspect active delegation task IDs."
	default:
		return []errno.NextAction{
			{Label: "Inspect control-plane OpenAPI schema", Command: "ello schema --json"},
			{Label: "Verify server health", Method: http.MethodGet, Path: "/v1/health"},
		}, "Run 'ello schema --json' to list valid /v1/ endpoints and parameters."
	}
}

func sanitizeInstancePath(c *app.RequestContext, raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	cleaned = tracer.RedactSpanText(cleaned, 256)
	if c != nil {
		if rawFn, ok := c.Get(errorRedactorCtxKey); ok {
			if fn, ok := rawFn.(func(string) string); ok && fn != nil {
				cleaned = fn(cleaned)
			}
		}
	}
	return truncateUTF8Bytes(cleaned, 256)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > maxBytes {
			break
		}
		i += size
		cut = i
	}
	return s[:cut]
}

// RequestIDFromRequest returns the request ID assigned by the RequestID middleware.
func RequestIDFromRequest(c *app.RequestContext) string {
	if c == nil {
		return ""
	}
	v, ok := c.Get(requestIDCtxKey)
	if !ok {
		return ""
	}
	id, _ := v.(string)
	return id
}

func sanitizeRequestID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 128 {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch < 0x20 || ch == 0x7f {
			return ""
		}
	}
	return trimmed
}

// RequestID injects an X-Request-ID header on responses if not already present,
// rejecting control characters to prevent HTTP response splitting.
func RequestID() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id := sanitizeRequestID(string(c.Request.Header.Peek("X-Request-ID")))
		if id == "" {
			id = fmt.Sprintf("req_%d", reqSeq.Add(1))
		}
		c.Set(requestIDCtxKey, id)
		c.Response.Header.Set("X-Request-ID", id)
		c.Next(ctx)
	}
}

// Recovery catches panics inside Hertz handlers and maps them to a structured
// 500 common.internal_error RFC 9457 response without leaking stack traces or
// secrets to clients.
func Recovery() app.HandlerFunc {
	return RecoveryWithHook(nil)
}

// RecoveryWithHook installs a panic recovery middleware that invokes onPanic
// (when non-nil) for server-side observability and delegates client rendering,
// OTel span error recording, and structured slog logging to WriteError.
func RecoveryWithHook(onPanic func(ctx context.Context, c *app.RequestContext, recovered any, stack []byte)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		defer func() {
			if r := recover(); r != nil {
				stack := debug.Stack()
				if onPanic != nil {
					onPanic(ctx, c, r, stack)
				}
				panicErr := errno.InternalError.
					WithCause(fmt.Errorf("http panic recovered: %v", r)).
					WithDiagnosis(errno.CategoryInternal, errno.StageService, "panic_recovered")
				WriteError(ctx, c, panicErr)
			}
		}()
		c.Next(ctx)
	}
}
