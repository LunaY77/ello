package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"

	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const maxRouteErrorDetailLen = 256

// registerJSONRouteErrorHandlers installs uniform RFC 9457 JSON 404
// (common.not_found) and 405 (common.method_not_allowed) handlers on a Hertz
// server instance so unmatched routes and wrong HTTP methods never fall back
// to text/plain bodies.
//
// Precondition: the Hertz engine must be created with
// server.WithHandleMethodNotAllowed(true) so wrong HTTP methods on existing
// paths dispatch to NoMethod rather than NoRoute.
func registerJSONRouteErrorHandlers(h *server.Hertz) {
	if h == nil {
		return
	}
	h.NoRoute(func(ctx context.Context, c *hertzapp.RequestContext) {
		method := sanitizeRouteErrorToken(string(c.Request.Method()), 32)
		reqPath := sanitizeRouteErrorToken(string(c.Request.URI().Path()), maxRouteErrorDetailLen)
		pack.ErrorContext(ctx, c, errno.NotFound.
			WithMessage(fmt.Sprintf("Route %q was not found.", method+" "+reqPath)).
			WithHint("Check the route path against the /v1/ OpenAPI schema with 'ello schema --json' before retrying.").
			WithNextActions(
				errno.NextAction{Label: "Inspect control-plane OpenAPI schema", Command: "ello schema --json"},
				errno.NextAction{Label: "Verify server health", Method: "GET", Path: "/v1/health"},
			).
			WithDetails(map[string]string{
				"entity": "route",
				"method": method,
				"path":   reqPath,
			}).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "route_not_found"),
		)
	})
	h.NoMethod(func(ctx context.Context, c *hertzapp.RequestContext) {
		method := sanitizeRouteErrorToken(string(c.Request.Method()), 32)
		reqPath := sanitizeRouteErrorToken(string(c.Request.URI().Path()), maxRouteErrorDetailLen)
		pack.ErrorContext(ctx, c, errno.MethodNotAllowed.
			WithMessage(fmt.Sprintf("Method %q is not allowed for %q.", method, reqPath)).
			WithDetails(map[string]string{
				"method": method,
				"path":   reqPath,
			}).
			WithDiagnosis(errno.CategoryValidation, errno.StageHTTPBind, "method_not_allowed"),
		)
	})
}

func sanitizeRouteErrorToken(raw string, maxBytes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	if maxBytes > 0 && len(cleaned) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(cleaned[cut]) {
			cut--
		}
		return cleaned[:cut]
	}
	return cleaned
}
