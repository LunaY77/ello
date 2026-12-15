package agentbridge

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *bridgemodel.AskUserRequest

// AskUser handles POST /internal/v1/ask via the configured default Handler.
// @router /internal/v1/ask [POST]
func AskUser(ctx context.Context, c *app.RequestContext) {
	currentHandler().AskUser(ctx, c)
}

// CreateBotOffer handles POST /internal/v1/bots/offer via the configured default Handler.
// @router /internal/v1/bots/offer [POST]
func CreateBotOffer(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateBotOffer(ctx, c)
}

// InternalListWorkItems handles GET /internal/v1/items via the configured default Handler.
// @router /internal/v1/items [GET]
func InternalListWorkItems(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalListWorkItems(ctx, c)
}

// InternalCreateWorkItem handles POST /internal/v1/items via the configured default Handler.
// @router /internal/v1/items [POST]
func InternalCreateWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalCreateWorkItem(ctx, c)
}

// InternalGetWorkItem handles GET /internal/v1/items/:item_id via the configured default Handler.
// @router /internal/v1/items/:item_id [GET]
func InternalGetWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalGetWorkItem(ctx, c)
}

// InternalUpdateWorkItem handles PATCH /internal/v1/items/:item_id via the configured default Handler.
// @router /internal/v1/items/:item_id [PATCH]
func InternalUpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalUpdateWorkItem(ctx, c)
}

// InternalAddWorkItemComment handles POST /internal/v1/items/:item_id/comments via the configured default Handler.
// @router /internal/v1/items/:item_id/comments [POST]
func InternalAddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalAddWorkItemComment(ctx, c)
}

// InternalAddWorkItemLink handles POST /internal/v1/items/:item_id/links via the configured default Handler.
// @router /internal/v1/items/:item_id/links [POST]
func InternalAddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalAddWorkItemLink(ctx, c)
}

// ReadMemory handles POST /internal/v1/memory/read via the configured default Handler.
// @router /internal/v1/memory/read [POST]
func ReadMemory(ctx context.Context, c *app.RequestContext) {
	currentHandler().ReadMemory(ctx, c)
}

// SearchMemory handles POST /internal/v1/memory/search via the configured default Handler.
// @router /internal/v1/memory/search [POST]
func SearchMemory(ctx context.Context, c *app.RequestContext) {
	currentHandler().SearchMemory(ctx, c)
}

// WriteMemory handles POST /internal/v1/memory/write via the configured default Handler.
// @router /internal/v1/memory/write [POST]
func WriteMemory(ctx context.Context, c *app.RequestContext) {
	currentHandler().WriteMemory(ctx, c)
}
