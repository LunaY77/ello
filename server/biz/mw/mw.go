// Package mw provides Hertz HTTP middlewares (Recovery, RequestID) and
// ByteDance gopool panic handler registration.
package mw

import (
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"sync/atomic"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/pkg/errno"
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

// RequestID injects an X-Request-ID header on responses if not already present.
func RequestID() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		id := string(c.Request.Header.Peek("X-Request-ID"))
		if id == "" {
			id = fmt.Sprintf("req_%d", reqSeq.Add(1))
		}
		c.Response.Header.Set("X-Request-ID", id)
		c.Next(ctx)
	}
}

// Recovery catches panics inside Hertz handlers and maps them to a structured
// 500 INTERNAL_ERROR envelope without leaking stack traces to clients.
func Recovery() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		defer func() {
			if r := recover(); r != nil {
				c.AbortWithStatusJSON(http.StatusInternalServerError, errno.InternalError.ToEnvelope())
			}
		}()
		c.Next(ctx)
	}
}
