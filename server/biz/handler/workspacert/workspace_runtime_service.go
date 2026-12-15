package workspacert

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	wsrtmodel "github.com/LunaY77/ello/server/biz/model/public/workspacert"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *wsrtmodel.CodeCommentView

// ListCodeComments handles GET /v1/code-comments via the configured default Handler.
// @router /v1/code-comments [GET]
func ListCodeComments(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListCodeComments(ctx, c)
}

// CreateCodeComment handles POST /v1/code-comments via the configured default Handler.
// @router /v1/code-comments [POST]
func CreateCodeComment(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateCodeComment(ctx, c)
}

// BatchSendCodeComments handles POST /v1/code-comments/batch-send via the configured default Handler.
// @router /v1/code-comments/batch-send [POST]
func BatchSendCodeComments(ctx context.Context, c *app.RequestContext) {
	currentHandler().BatchSendCodeComments(ctx, c)
}

// GetCodeComment handles GET /v1/code-comments/:comment_id via the configured default Handler.
// @router /v1/code-comments/:comment_id [GET]
func GetCodeComment(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetCodeComment(ctx, c)
}

// UpdateCodeComment handles PATCH /v1/code-comments/:comment_id via the configured default Handler.
// @router /v1/code-comments/:comment_id [PATCH]
func UpdateCodeComment(ctx context.Context, c *app.RequestContext) {
	currentHandler().UpdateCodeComment(ctx, c)
}

// DeleteCodeComment handles DELETE /v1/code-comments/:comment_id via the configured default Handler.
// @router /v1/code-comments/:comment_id [DELETE]
func DeleteCodeComment(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteCodeComment(ctx, c)
}

// ListTerminals handles GET /v1/worktrees/:wid/terminals via the configured default Handler.
// @router /v1/worktrees/:wid/terminals [GET]
func ListTerminals(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListTerminals(ctx, c)
}

// CreateTerminal handles POST /v1/worktrees/:wid/terminals via the configured default Handler.
// @router /v1/worktrees/:wid/terminals [POST]
func CreateTerminal(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateTerminal(ctx, c)
}

// DeleteTerminal handles DELETE /v1/terminals/:tid via the configured default Handler.
// @router /v1/terminals/:tid [DELETE]
func DeleteTerminal(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteTerminal(ctx, c)
}

// ResizeTerminal handles POST /v1/terminals/:tid/resize via the configured default Handler.
// @router /v1/terminals/:tid/resize [POST]
func ResizeTerminal(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResizeTerminal(ctx, c)
}

// SignalTerminal handles POST /v1/terminals/:tid/signal via the configured default Handler.
// @router /v1/terminals/:tid/signal [POST]
func SignalTerminal(ctx context.Context, c *app.RequestContext) {
	currentHandler().SignalTerminal(ctx, c)
}

// ListWorktreePorts handles GET /v1/worktrees/:wid/ports via the configured default Handler.
// @router /v1/worktrees/:wid/ports [GET]
func ListWorktreePorts(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListWorktreePorts(ctx, c)
}

// GetWorktreeTree handles GET /v1/worktrees/:worktree_id/tree via the configured default Handler.
// @router /v1/worktrees/:worktree_id/tree [GET]
func GetWorktreeTree(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetWorktreeTree(ctx, c)
}

// SearchWorktree handles GET /v1/worktrees/:worktree_id/search via the configured default Handler.
// @router /v1/worktrees/:worktree_id/search [GET]
func SearchWorktree(ctx context.Context, c *app.RequestContext) {
	currentHandler().SearchWorktree(ctx, c)
}

// ReadWorktreeFile handles GET /v1/worktrees/:worktree_id/files/content via the configured default Handler.
// @router /v1/worktrees/:worktree_id/files/content [GET]
func ReadWorktreeFile(ctx context.Context, c *app.RequestContext) {
	currentHandler().ReadWorktreeFile(ctx, c)
}

// WriteWorktreeFile handles PUT /v1/worktrees/:worktree_id/files/content via the configured default Handler.
// @router /v1/worktrees/:worktree_id/files/content [PUT]
func WriteWorktreeFile(ctx context.Context, c *app.RequestContext) {
	currentHandler().WriteWorktreeFile(ctx, c)
}

// CreateWorktreeFile handles POST /v1/worktrees/:worktree_id/files via the configured default Handler.
// @router /v1/worktrees/:worktree_id/files [POST]
func CreateWorktreeFile(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateWorktreeFile(ctx, c)
}

// DeleteWorktreePath handles DELETE /v1/worktrees/:worktree_id/files via the configured default Handler.
// @router /v1/worktrees/:worktree_id/files [DELETE]
func DeleteWorktreePath(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteWorktreePath(ctx, c)
}

// RenameWorktreePath handles POST /v1/worktrees/:worktree_id/files/rename via the configured default Handler.
// @router /v1/worktrees/:worktree_id/files/rename [POST]
func RenameWorktreePath(ctx context.Context, c *app.RequestContext) {
	currentHandler().RenameWorktreePath(ctx, c)
}

// CreateWorktreeDir handles POST /v1/worktrees/:worktree_id/dirs via the configured default Handler.
// @router /v1/worktrees/:worktree_id/dirs [POST]
func CreateWorktreeDir(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateWorktreeDir(ctx, c)
}

// AckWorkbenchCommand handles POST /v1/workbench/ack via the configured default Handler.
// @router /v1/workbench/ack [POST]
func AckWorkbenchCommand(ctx context.Context, c *app.RequestContext) {
	currentHandler().AckWorkbenchCommand(ctx, c)
}
