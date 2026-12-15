package harness

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	harnessmodel "github.com/LunaY77/ello/server/biz/model/public/harness"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *harnessmodel.HarnessProbeResultView

// ListHarnesses handles GET /v1/harnesses via the configured default Handler.
// @router /v1/harnesses [GET]
func ListHarnesses(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListHarnesses(ctx, c)
}

// ProbeHarnesses handles POST /v1/harnesses/probe via the configured default Handler.
// @router /v1/harnesses/probe [POST]
func ProbeHarnesses(ctx context.Context, c *app.RequestContext) {
	currentHandler().ProbeHarnesses(ctx, c)
}

// StartAgyAuthLogin handles POST /v1/harnesses/agy/auth/login via the configured default Handler.
// @router /v1/harnesses/agy/auth/login [POST]
func StartAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	currentHandler().StartAgyAuthLogin(ctx, c)
}

// GetAgyAuthStatus handles GET /v1/harnesses/agy/auth/status via the configured default Handler.
// @router /v1/harnesses/agy/auth/status [GET]
func GetAgyAuthStatus(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetAgyAuthStatus(ctx, c)
}

// CompleteAgyAuthLogin handles POST /v1/harnesses/agy/auth/complete via the configured default Handler.
// @router /v1/harnesses/agy/auth/complete [POST]
func CompleteAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	currentHandler().CompleteAgyAuthLogin(ctx, c)
}

// CancelAgyAuthLogin handles POST /v1/harnesses/agy/auth/cancel via the configured default Handler.
// @router /v1/harnesses/agy/auth/cancel [POST]
func CancelAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	currentHandler().CancelAgyAuthLogin(ctx, c)
}

// ResetAgyCircuitBreaker handles POST /v1/harnesses/agy/circuit-breaker/reset via the configured default Handler.
// @router /v1/harnesses/agy/circuit-breaker/reset [POST]
func ResetAgyCircuitBreaker(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResetAgyCircuitBreaker(ctx, c)
}

// GetAgyQuota handles GET /v1/harnesses/agy/quota via the configured default Handler.
// @router /v1/harnesses/agy/quota [GET]
func GetAgyQuota(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetAgyQuota(ctx, c)
}

// RefreshAgyQuota handles POST /v1/harnesses/agy/quota/refresh via the configured default Handler.
// @router /v1/harnesses/agy/quota/refresh [POST]
func RefreshAgyQuota(ctx context.Context, c *app.RequestContext) {
	currentHandler().RefreshAgyQuota(ctx, c)
}
