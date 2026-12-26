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

// TraceID attaches the active 32-character OTel trace ID to the X-Trace-ID
// response header for every HTTP response (2xx, 3xx, 4xx, and 5xx) and caches
// the active span on RequestContext for downstream error writers. It never
// modifies 2xx response bodies.
func TraceID() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if traceID := tracer.ActiveTraceID(ctx); traceID != "" {
			c.Set(traceIDCtxKey, traceID)
			c.Response.Header.Set("X-Trace-ID", traceID)
		}
		if span := trace.SpanFromContext(ctx); span != nil && span.SpanContext().IsValid() {
			c.Set(traceSpanCtxKey, span)
		}
		c.Next(ctx)
	}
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
	if traceID != "" {
		c.Response.Header.Set("X-Trace-ID", traceID)
	}

	requestID := RequestIDFromRequest(c)
	instance := sanitizeInstancePath(c, string(c.Request.URI().Path()))
	method := string(c.Request.Method())

	appErr, known := errno.AsError(err)
	if !known {
		appErr = errno.FromError(err)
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
