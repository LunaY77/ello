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

// InternalWorkbenchBrowserOpen handles POST /internal/v1/workbench/browser/open.
// @router /internal/v1/workbench/browser/open [POST]
func InternalWorkbenchBrowserOpen(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalWorkbenchBrowserOpen(ctx, c)
}

// InternalWorkbenchCleanup handles POST /internal/v1/workbench/cleanup.
// @router /internal/v1/workbench/cleanup [POST]
func InternalWorkbenchCleanup(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalWorkbenchCleanup(ctx, c)
}

// InternalWorkbenchFileOpen handles POST /internal/v1/workbench/file/open.
// @router /internal/v1/workbench/file/open [POST]
func InternalWorkbenchFileOpen(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalWorkbenchFileOpen(ctx, c)
}

// InternalWorkbenchList handles GET /internal/v1/workbench/list.
// @router /internal/v1/workbench/list [GET]
func InternalWorkbenchList(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalWorkbenchList(ctx, c)
}

// InternalWorkbenchStage handles POST /internal/v1/workbench/stage.
// @router /internal/v1/workbench/stage [POST]
func InternalWorkbenchStage(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalWorkbenchStage(ctx, c)
}

// InternalWorkbenchTerminalRun handles POST /internal/v1/workbench/terminal/run.
// @router /internal/v1/workbench/terminal/run [POST]
func InternalWorkbenchTerminalRun(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalWorkbenchTerminalRun(ctx, c)
}

// InternalListWorktrees handles GET /internal/v1/worktree.
// @router /internal/v1/worktree [GET]
func InternalListWorktrees(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalListWorktrees(ctx, c)
}

// InternalCreateWorktree handles POST /internal/v1/worktree/create.
// @router /internal/v1/worktree/create [POST]
func InternalCreateWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalCreateWorktree(ctx, c)
}

// InternalHandoverWorktree handles POST /internal/v1/worktree/handover.
// @router /internal/v1/worktree/handover [POST]
func InternalHandoverWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalHandoverWorktree(ctx, c)
}

// InternalReleaseWorktree handles POST /internal/v1/worktree/release.
// @router /internal/v1/worktree/release [POST]
func InternalReleaseWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().InternalReleaseWorktree(ctx, c)
}
