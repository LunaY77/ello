package automation

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"

	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MiddlewareConfig configures authentication and drain enforcement for the 14
// public /v1/browser/* routes.
type MiddlewareConfig struct {
	Verifier   middleware.TokenVerifier
	DrainCheck middleware.DrainChecker
}

// RegisterProtected mounts all 14 public browser automation routes onto r with
// control-plane RBAC, API Scope enforcement, and forbidden browser_page_id rejection.
func RegisterProtected(r route.IRouter, h ServiceHandler, cfg MiddlewareConfig, extraMW ...app.HandlerFunc) {
	RegisterWithMiddleware(r, h, cfg.routeMiddleware, extraMW...)
}

func (cfg MiddlewareConfig) routeMiddleware(op string) []app.HandlerFunc {
	chain := make([]app.HandlerFunc, 0, 4)
	if cfg.Verifier != nil {
		var opts []middleware.AuthOption
		if cfg.DrainCheck != nil {
			opts = append(opts, middleware.WithDrainChecker(cfg.DrainCheck))
		}
		scope := middleware.ScopeAPIWrite
		switch op {
		case "ListBrowserProfiles",
			"GetBrowserProfile",
			"ListBrowserTabs",
			"GetBrowserTab",
			"GetBrowserTabSnapshot":
			scope = middleware.ScopeAPIRead
		}
		chain = append(
			chain,
			middleware.Auth(cfg.Verifier, opts...),
			middleware.RequireRole(middleware.RoleLocalAdmin, middleware.RoleUIClient),
			middleware.RequireScope(scope),
		)
	}
	chain = append(chain, RejectForbiddenBrowserPageIDMiddleware())
	return chain
}

// RegisterInternalProtected mounts POST /internal/v1/browser/:action onto r
// with caller-supplied scope middleware and forbidden browser_page_id rejection.
func RegisterInternalProtected(r route.IRouter, h InternalServiceHandler, extraMW ...app.HandlerFunc) {
	chain := make([]app.HandlerFunc, 0, len(extraMW)+1)
	chain = append(chain, extraMW...)
	chain = append(chain, RejectForbiddenBrowserPageIDMiddleware())
	RegisterInternal(r, h, chain...)
}

// RejectForbiddenBrowserPageIDMiddleware rejects any query or JSON body using
// the forbidden browser_page_id identifier in any letter casing.
func RejectForbiddenBrowserPageIDMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var forbiddenErr error
		c.QueryArgs().VisitAll(func(k, _ []byte) {
			if forbiddenErr == nil && strings.EqualFold(string(k), "browser_page_id") {
				forbiddenErr = errno.ValidationError.WithMessage("Use 'browser_tab_id' instead of forbidden 'browser_page_id'.")
			}
		})
		if forbiddenErr != nil {
			pack.Error(c, forbiddenErr)
			c.Abort()
			return
		}
		if err := browser.RejectBrowserPageIDJSON(c.Request.Body()); err != nil {
			pack.Error(c, err)
			c.Abort()
			return
		}
		c.Next(ctx)
	}
}
