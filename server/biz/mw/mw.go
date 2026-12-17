// Package mw provides composable Hertz HTTP middlewares (RequestID, Recovery,
// OTelTracing, NetworkBoundary, BodyLimit, Idempotency, Auth, RequireRole,
// RequireScope) and ByteDance gopool panic handler registration.
package mw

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
