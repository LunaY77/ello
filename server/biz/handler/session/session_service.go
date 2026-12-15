package session

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *sessionmodel.SessionView

// ListSessions handles GET /v1/sessions via the configured default Handler.
// @router /v1/sessions [GET]
func ListSessions(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListSessions(ctx, c)
}

// CreateSession handles POST /v1/sessions via the configured default Handler.
// @router /v1/sessions [POST]
func CreateSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateSession(ctx, c)
}

// GetSession handles GET /v1/sessions/:sid via the configured default Handler.
// @router /v1/sessions/:sid [GET]
func GetSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetSession(ctx, c)
}

// PatchSession handles PATCH /v1/sessions/:sid via the configured default Handler.
// @router /v1/sessions/:sid [PATCH]
func PatchSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().PatchSession(ctx, c)
}

// DeleteSession handles DELETE /v1/sessions/:sid via the configured default Handler.
// @router /v1/sessions/:sid [DELETE]
func DeleteSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteSession(ctx, c)
}

// ResolveBotOffer handles POST /v1/sessions/:sid/bot-offers/:offer_id.
// @router /v1/sessions/:sid/bot-offers/:offer_id [POST]
func ResolveBotOffer(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResolveBotOffer(ctx, c)
}

// ListSessionBranches handles GET /v1/sessions/:sid/branches.
// @router /v1/sessions/:sid/branches [GET]
func ListSessionBranches(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListSessionBranches(ctx, c)
}

// CancelSession handles POST /v1/sessions/:sid/cancel.
// @router /v1/sessions/:sid/cancel [POST]
func CancelSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().CancelSession(ctx, c)
}

// CompactSession handles POST /v1/sessions/:sid/compact.
// @router /v1/sessions/:sid/compact [POST]
func CompactSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().CompactSession(ctx, c)
}

// ForkSession handles POST /v1/sessions/:sid/fork.
// @router /v1/sessions/:sid/fork [POST]
func ForkSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().ForkSession(ctx, c)
}

// HandoverSession handles POST /v1/sessions/:sid/handover.
// @router /v1/sessions/:sid/handover [POST]
func HandoverSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().HandoverSession(ctx, c)
}

// SendSessionMessage handles POST /v1/sessions/:sid/messages.
// @router /v1/sessions/:sid/messages [POST]
func SendSessionMessage(ctx context.Context, c *app.RequestContext) {
	currentHandler().SendSessionMessage(ctx, c)
}

// PromoteSession handles POST /v1/sessions/:sid/promote.
// @router /v1/sessions/:sid/promote [POST]
func PromoteSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().PromoteSession(ctx, c)
}

// ListSessionQueue handles GET /v1/sessions/:sid/queue.
// @router /v1/sessions/:sid/queue [GET]
func ListSessionQueue(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListSessionQueue(ctx, c)
}

// DeleteSessionQueueItem handles DELETE /v1/sessions/:sid/queue/:qid.
// @router /v1/sessions/:sid/queue/:qid [DELETE]
func DeleteSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteSessionQueueItem(ctx, c)
}

// PatchSessionQueueItem handles PATCH /v1/sessions/:sid/queue/:qid.
// @router /v1/sessions/:sid/queue/:qid [PATCH]
func PatchSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().PatchSessionQueueItem(ctx, c)
}

// PromoteSessionQueueItem handles POST /v1/sessions/:sid/queue/:qid/promote.
// @router /v1/sessions/:sid/queue/:qid/promote [POST]
func PromoteSessionQueueItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().PromoteSessionQueueItem(ctx, c)
}

// ListSessionRecords handles GET /v1/sessions/:sid/records.
// @router /v1/sessions/:sid/records [GET]
func ListSessionRecords(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListSessionRecords(ctx, c)
}

// RestoreSession handles POST /v1/sessions/:sid/restore.
// @router /v1/sessions/:sid/restore [POST]
func RestoreSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().RestoreSession(ctx, c)
}

// ResumeSession handles POST /v1/sessions/:sid/resume.
// @router /v1/sessions/:sid/resume [POST]
func ResumeSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResumeSession(ctx, c)
}

// RewindSession handles POST /v1/sessions/:sid/rewind.
// @router /v1/sessions/:sid/rewind [POST]
func RewindSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().RewindSession(ctx, c)
}

// MergeSideChat handles POST /v1/sessions/:sid/side-chats/:side_id/merge.
// @router /v1/sessions/:sid/side-chats/:side_id/merge [POST]
func MergeSideChat(ctx context.Context, c *app.RequestContext) {
	currentHandler().MergeSideChat(ctx, c)
}

// StopSession handles POST /v1/sessions/:sid/stop.
// @router /v1/sessions/:sid/stop [POST]
func StopSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().StopSession(ctx, c)
}

// StreamSession handles GET /v1/sessions/:sid/stream.
// @router /v1/sessions/:sid/stream [GET]
func StreamSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().StreamSession(ctx, c)
}

// GetSessionVisualImage handles GET /v1/sessions/:sid/visuals/image.
// @router /v1/sessions/:sid/visuals/image [GET]
func GetSessionVisualImage(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetSessionVisualImage(ctx, c)
}

// GetSessionVisual handles GET /v1/sessions/:sid/visuals/:filename.
// @router /v1/sessions/:sid/visuals/:filename [GET]
func GetSessionVisual(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetSessionVisual(ctx, c)
}

// GetUsage handles GET /v1/usage.
// @router /v1/usage [GET]
func GetUsage(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetUsage(ctx, c)
}
