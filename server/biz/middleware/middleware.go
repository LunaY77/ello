// Package middleware provides composable Hertz HTTP middlewares for the Ello
// control-plane and Internal Agent Bridge servers:
//   - RequestID: propagates or mints a sanitized X-Request-ID header, stripping
//     control characters to prevent HTTP response splitting.
//   - Recovery / RecoveryWithHook: converts handler panics into sanitized 500
//     INTERNAL_ERROR envelopes without leaking stack traces or secrets.
//   - OTelTracing: integrates hertz-contrib/obs-opentelemetry with zero-cost
//     no-op fallback when no SDK exporter is configured.
//   - ExtractRealClientIP: extracts the real transport peer address (or Unix
//     socket indicator) strictly from c.RemoteAddr, ignoring spoofable
//     X-Forwarded-For / X-Real-IP headers, for RoleAgentRun loopback checks and
//     peer IP recording.
//   - BodyLimit: enforces fail-closed global and per-route request body caps
//     for both buffered and streamed Hertz payloads.
//   - Auth / RequireRole / RequireScope / RequireWriteNotDraining: verifies
//     Bearer tokens or one-time channel-bound stream tickets, enforces role
//     isolation and fine-grained scope checks, and rejects mutating requests
//     with 503 SERVER_DRAINING during graceful shutdown.
//   - Idempotency: serializes concurrent mutating requests sharing an
//     Idempotency-Key and binds cached responses to (method, route,
//     canonical_body_sha256) with 409 IDEMPOTENCY_CONFLICT on drift.
//
// Concurrency invariant: all middlewares are stateless or guard shared state
// with per-key reference-counted locks / atomics, safe for concurrent Hertz
// requests without global handler singletons.
package middleware

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	requestIDCtxKey = "ello.request_id"
	jsonContentType = "application/json; charset=utf-8"
)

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

// WriteError writes err as a canonical Ello JSON error envelope with the
// appropriate HTTP status code and optional Retry-After header for 429 errors.
func WriteError(c *app.RequestContext, err error) {
	e := errno.FromError(err)
	if retryAfter, ok := e.RetryAfterHeader(); ok {
		c.Response.Header.Set("Retry-After", retryAfter)
	}
	c.Response.Header.Set("Content-Type", jsonContentType)
	c.AbortWithStatusJSON(e.HTTPStatus, e.ToEnvelope())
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
// 500 INTERNAL_ERROR envelope without leaking stack traces or secrets to clients.
func Recovery() app.HandlerFunc {
	return RecoveryWithHook(nil)
}

// RecoveryWithHook installs a panic recovery middleware that invokes onPanic
// (when non-nil) for server-side observability while still returning a
// sanitized 500 INTERNAL_ERROR envelope to the client.
func RecoveryWithHook(onPanic func(ctx context.Context, c *app.RequestContext, recovered any, stack []byte)) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		defer func() {
			if r := recover(); r != nil {
				if onPanic != nil {
					onPanic(ctx, c, r, debug.Stack())
				}
				c.Response.Header.Set("Content-Type", jsonContentType)
				c.AbortWithStatusJSON(http.StatusInternalServerError, errno.InternalError.ToEnvelope())
			}
		}()
		c.Next(ctx)
	}
}
