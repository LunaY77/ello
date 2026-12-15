package auth

import (
	"context"

	auth "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/cloudwego/hertz/pkg/app"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *auth.HealthResponse

// GetHealth handles GET /v1/health via the configured default Handler.
// @router /v1/health [GET]
func GetHealth(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetHealth(ctx, c)
}

// GetBootstrap handles GET /v1/bootstrap via the configured default Handler.
// @router /v1/bootstrap [GET]
func GetBootstrap(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetBootstrap(ctx, c)
}

// IssueStreamTicket handles POST /v1/auth/stream-ticket via the configured default Handler.
// @router /v1/auth/stream-ticket [POST]
func IssueStreamTicket(ctx context.Context, c *app.RequestContext) {
	currentHandler().IssueStreamTicket(ctx, c)
}

// ListDevices handles GET /v1/devices via the configured default Handler.
// @router /v1/devices [GET]
func ListDevices(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListDevices(ctx, c)
}

// RenameDevice handles PATCH /v1/devices/:device_id via the configured default Handler.
// @router /v1/devices/:device_id [PATCH]
func RenameDevice(ctx context.Context, c *app.RequestContext) {
	currentHandler().RenameDevice(ctx, c)
}

// RevokeDevice handles DELETE /v1/devices/:device_id via the configured default Handler.
// @router /v1/devices/:device_id [DELETE]
func RevokeDevice(ctx context.Context, c *app.RequestContext) {
	currentHandler().RevokeDevice(ctx, c)
}

// CreatePairingCode handles POST /v1/pairing/codes via the configured default Handler.
// @router /v1/pairing/codes [POST]
func CreatePairingCode(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreatePairingCode(ctx, c)
}

// RevokePairingCode handles DELETE /v1/pairing/codes/:pair_id via the configured default Handler.
// @router /v1/pairing/codes/:pair_id [DELETE]
func RevokePairingCode(ctx context.Context, c *app.RequestContext) {
	currentHandler().RevokePairingCode(ctx, c)
}

// ExchangePairingCode handles POST /v1/pairing/exchange via the configured default Handler.
// @router /v1/pairing/exchange [POST]
func ExchangePairingCode(ctx context.Context, c *app.RequestContext) {
	currentHandler().ExchangePairingCode(ctx, c)
}

// ListChanges handles GET /v1/events/changes via the configured default Handler.
// @router /v1/events/changes [GET]
func ListChanges(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListChanges(ctx, c)
}

// StreamEvents handles GET /v1/events/stream via the configured default Handler.
// @router /v1/events/stream [GET]
func StreamEvents(ctx context.Context, c *app.RequestContext) {
	currentHandler().StreamEvents(ctx, c)
}

// GetSettings handles GET /v1/settings via the configured default Handler.
// @router /v1/settings [GET]
func GetSettings(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetSettings(ctx, c)
}

// PatchSettings handles PATCH /v1/settings via the configured default Handler.
// @router /v1/settings [PATCH]
func PatchSettings(ctx context.Context, c *app.RequestContext) {
	currentHandler().PatchSettings(ctx, c)
}
