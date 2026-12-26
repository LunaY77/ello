package app

import (
	"context"
	"net/url"
	"os"
	"strings"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

const (
	corsAllowedMethods = "GET, POST, PATCH, PUT, DELETE, OPTIONS"
	corsAllowedHeaders = "Authorization, Content-Type, Idempotency-Key, Last-Event-ID, X-Request-ID, traceparent, tracestate"
	corsExposedHeaders = "X-Request-ID, X-Trace-ID, Retry-After"
)

// loopbackCORSMiddleware adds strict CORS headers for local loopback desktop/web
// origins (http://127.0.0.1:*, http://localhost:*, http://[::1]:*) and any
// explicitly configured ELLO_CORS_ORIGINS entries. Preflight OPTIONS requests
// return 204 No Content directly before auth middleware runs.
func loopbackCORSMiddleware() hertzapp.HandlerFunc {
	extra := parseConfiguredCORSOrigins(os.Getenv("ELLO_CORS_ORIGINS"))
	return func(ctx context.Context, c *hertzapp.RequestContext) {
		origin := strings.TrimSpace(string(c.Request.Header.Peek("Origin")))
		if origin != "" && isAllowedCORSOrigin(origin, extra) {
			c.Response.Header.Set("Access-Control-Allow-Origin", origin)
			c.Response.Header.Set("Vary", "Origin")
			c.Response.Header.Set("Access-Control-Allow-Methods", corsAllowedMethods)
			c.Response.Header.Set("Access-Control-Allow-Headers", corsAllowedHeaders)
			c.Response.Header.Set("Access-Control-Expose-Headers", corsExposedHeaders)
			c.Response.Header.Set("Access-Control-Max-Age", "600")
		}
		if string(c.Request.Method()) == consts.MethodOptions {
			c.AbortWithStatus(consts.StatusNoContent)
			return
		}
		c.Next(ctx)
	}
}

func parseConfiguredCORSOrigins(raw string) map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "" {
			continue
		}
		parsed, err := url.Parse(candidate)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			continue
		}
		if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
			continue
		}
		out[parsed.Scheme+"://"+parsed.Host] = struct{}{}
	}
	return out
}

func isAllowedCORSOrigin(origin string, extra map[string]struct{}) bool {
	if _, ok := extra[origin]; ok {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}
