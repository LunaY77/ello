package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
)

// Compile-time anchor keeping the hz-managed IDL model import active across
// idempotent `go run ./cmd/idlgen` re-runs.
var _ *botmodel.BotView

// ListBotFolders handles GET /v1/bot-folders via the configured default Handler.
// @router /v1/bot-folders [GET]
func ListBotFolders(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListBotFolders(ctx, c)
}

// CreateBotFolder handles POST /v1/bot-folders via the configured default Handler.
// @router /v1/bot-folders [POST]
func CreateBotFolder(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateBotFolder(ctx, c)
}

// ReorderBotFolders handles POST /v1/bot-folders/reorder via the configured default Handler.
// @router /v1/bot-folders/reorder [POST]
func ReorderBotFolders(ctx context.Context, c *app.RequestContext) {
	currentHandler().ReorderBotFolders(ctx, c)
}

// UpdateBotFolder handles PATCH /v1/bot-folders/:folder_id via the configured default Handler.
// @router /v1/bot-folders/:folder_id [PATCH]
func UpdateBotFolder(ctx context.Context, c *app.RequestContext) {
	currentHandler().UpdateBotFolder(ctx, c)
}

// DeleteBotFolder handles DELETE /v1/bot-folders/:folder_id via the configured default Handler.
// @router /v1/bot-folders/:folder_id [DELETE]
func DeleteBotFolder(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteBotFolder(ctx, c)
}

// MarkBotFolderRead handles POST /v1/bot-folders/:folder_id/mark-read via the configured default Handler.
// @router /v1/bot-folders/:folder_id/mark-read [POST]
func MarkBotFolderRead(ctx context.Context, c *app.RequestContext) {
	currentHandler().MarkBotFolderRead(ctx, c)
}

// ListBots handles GET /v1/bots via the configured default Handler.
// @router /v1/bots [GET]
func ListBots(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListBots(ctx, c)
}

// CreateBot handles POST /v1/bots via the configured default Handler.
// @router /v1/bots [POST]
func CreateBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateBot(ctx, c)
}

// GetBot handles GET /v1/bots/:bot_id via the configured default Handler.
// @router /v1/bots/:bot_id [GET]
func GetBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetBot(ctx, c)
}

// UpdateBot handles PATCH /v1/bots/:bot_id via the configured default Handler.
// @router /v1/bots/:bot_id [PATCH]
func UpdateBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().UpdateBot(ctx, c)
}

// DeleteBot handles DELETE /v1/bots/:bot_id via the configured default Handler.
// @router /v1/bots/:bot_id [DELETE]
func DeleteBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteBot(ctx, c)
}

// ResetBotHomeSession handles POST /v1/bots/:bot_id/home-session/reset via the configured default Handler.
// @router /v1/bots/:bot_id/home-session/reset [POST]
func ResetBotHomeSession(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResetBotHomeSession(ctx, c)
}

// PauseBot handles POST /v1/bots/:bot_id/pause via the configured default Handler.
// @router /v1/bots/:bot_id/pause [POST]
func PauseBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().PauseBot(ctx, c)
}

// ResumeBot handles POST /v1/bots/:bot_id/resume via the configured default Handler.
// @router /v1/bots/:bot_id/resume [POST]
func ResumeBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResumeBot(ctx, c)
}

// MuteBot handles POST /v1/bots/:bot_id/mute via the configured default Handler.
// @router /v1/bots/:bot_id/mute [POST]
func MuteBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().MuteBot(ctx, c)
}

// UnmuteBot handles POST /v1/bots/:bot_id/unmute via the configured default Handler.
// @router /v1/bots/:bot_id/unmute [POST]
func UnmuteBot(ctx context.Context, c *app.RequestContext) {
	currentHandler().UnmuteBot(ctx, c)
}

// ListBotProjects handles GET /v1/bots/:bot_id/projects via the configured default Handler.
// @router /v1/bots/:bot_id/projects [GET]
func ListBotProjects(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListBotProjects(ctx, c)
}

// GrantBotProject handles PUT /v1/bots/:bot_id/projects/:project_id via the configured default Handler.
// @router /v1/bots/:bot_id/projects/:project_id [PUT]
func GrantBotProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().GrantBotProject(ctx, c)
}

// RevokeBotProject handles DELETE /v1/bots/:bot_id/projects/:project_id via the configured default Handler.
// @router /v1/bots/:bot_id/projects/:project_id [DELETE]
func RevokeBotProject(ctx context.Context, c *app.RequestContext) {
	currentHandler().RevokeBotProject(ctx, c)
}

// GetBotSoul handles GET /v1/bots/:bot_id/soul via the configured default Handler.
// @router /v1/bots/:bot_id/soul [GET]
func GetBotSoul(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetBotSoul(ctx, c)
}

// PutBotSoul handles PUT /v1/bots/:bot_id/soul via the configured default Handler.
// @router /v1/bots/:bot_id/soul [PUT]
func PutBotSoul(ctx context.Context, c *app.RequestContext) {
	currentHandler().PutBotSoul(ctx, c)
}

// ListBotMemory handles GET /v1/bots/:bot_id/memory via the configured default Handler.
// @router /v1/bots/:bot_id/memory [GET]
func ListBotMemory(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListBotMemory(ctx, c)
}

// TriggerBotMemoryTidy handles POST /v1/bots/:bot_id/memory/tidy via the configured default Handler.
// @router /v1/bots/:bot_id/memory/tidy [POST]
func TriggerBotMemoryTidy(ctx context.Context, c *app.RequestContext) {
	currentHandler().TriggerBotMemoryTidy(ctx, c)
}

// ListBotTidyRuns handles GET /v1/bots/:bot_id/memory/tidy-runs via the configured default Handler.
// @router /v1/bots/:bot_id/memory/tidy-runs [GET]
func ListBotTidyRuns(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListBotTidyRuns(ctx, c)
}

// GetBotTidyRun handles GET /v1/bots/:bot_id/memory/tidy-runs/:run_id via the configured default Handler.
// @router /v1/bots/:bot_id/memory/tidy-runs/:run_id [GET]
func GetBotTidyRun(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetBotTidyRun(ctx, c)
}

// UndoBotTidyRun handles POST /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo via the configured default Handler.
// @router /v1/bots/:bot_id/memory/tidy-runs/:run_id/undo [POST]
func UndoBotTidyRun(ctx context.Context, c *app.RequestContext) {
	currentHandler().UndoBotTidyRun(ctx, c)
}

// GetBotMemoryTopic handles GET /v1/bots/:bot_id/memory/:topic via the configured default Handler.
// @router /v1/bots/:bot_id/memory/:topic [GET]
func GetBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetBotMemoryTopic(ctx, c)
}

// PutBotMemoryTopic handles PUT /v1/bots/:bot_id/memory/:topic via the configured default Handler.
// @router /v1/bots/:bot_id/memory/:topic [PUT]
func PutBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	currentHandler().PutBotMemoryTopic(ctx, c)
}

// DeleteBotMemoryTopic handles DELETE /v1/bots/:bot_id/memory/:topic via the configured default Handler.
// @router /v1/bots/:bot_id/memory/:topic [DELETE]
func DeleteBotMemoryTopic(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteBotMemoryTopic(ctx, c)
}

// ListProjectMemory handles GET /v1/projects/:project_id/memory via the configured default Handler.
// @router /v1/projects/:project_id/memory [GET]
func ListProjectMemory(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListProjectMemory(ctx, c)
}

// GetProjectMemoryTopic handles GET /v1/projects/:project_id/memory/:topic via the configured default Handler.
// @router /v1/projects/:project_id/memory/:topic [GET]
func GetProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetProjectMemoryTopic(ctx, c)
}

// PutProjectMemoryTopic handles PUT /v1/projects/:project_id/memory/:topic via the configured default Handler.
// @router /v1/projects/:project_id/memory/:topic [PUT]
func PutProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	currentHandler().PutProjectMemoryTopic(ctx, c)
}

// DeleteProjectMemoryTopic handles DELETE /v1/projects/:project_id/memory/:topic via the configured default Handler.
// @router /v1/projects/:project_id/memory/:topic [DELETE]
func DeleteProjectMemoryTopic(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteProjectMemoryTopic(ctx, c)
}

// ListWorkItems handles GET /v1/items via the configured default Handler.
// @router /v1/items [GET]
func ListWorkItems(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListWorkItems(ctx, c)
}

// CreateWorkItem handles POST /v1/items via the configured default Handler.
// @router /v1/items [POST]
func CreateWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().CreateWorkItem(ctx, c)
}

// GetWorkItem handles GET /v1/items/:item_id via the configured default Handler.
// @router /v1/items/:item_id [GET]
func GetWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetWorkItem(ctx, c)
}

// UpdateWorkItem handles PATCH /v1/items/:item_id via the configured default Handler.
// @router /v1/items/:item_id [PATCH]
func UpdateWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().UpdateWorkItem(ctx, c)
}

// DeleteWorkItem handles DELETE /v1/items/:item_id via the configured default Handler.
// @router /v1/items/:item_id [DELETE]
func DeleteWorkItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteWorkItem(ctx, c)
}

// ListWorkItemComments handles GET /v1/items/:item_id/comments via the configured default Handler.
// @router /v1/items/:item_id/comments [GET]
func ListWorkItemComments(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListWorkItemComments(ctx, c)
}

// AddWorkItemComment handles POST /v1/items/:item_id/comments via the configured default Handler.
// @router /v1/items/:item_id/comments [POST]
func AddWorkItemComment(ctx context.Context, c *app.RequestContext) {
	currentHandler().AddWorkItemComment(ctx, c)
}

// AddWorkItemDependency handles POST /v1/items/:item_id/dependencies via the configured default Handler.
// @router /v1/items/:item_id/dependencies [POST]
func AddWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	currentHandler().AddWorkItemDependency(ctx, c)
}

// RemoveWorkItemDependency handles DELETE /v1/items/:item_id/dependencies/:depends_on_item_id via the configured default Handler.
// @router /v1/items/:item_id/dependencies/:depends_on_item_id [DELETE]
func RemoveWorkItemDependency(ctx context.Context, c *app.RequestContext) {
	currentHandler().RemoveWorkItemDependency(ctx, c)
}

// AddWorkItemLink handles POST /v1/items/:item_id/links via the configured default Handler.
// @router /v1/items/:item_id/links [POST]
func AddWorkItemLink(ctx context.Context, c *app.RequestContext) {
	currentHandler().AddWorkItemLink(ctx, c)
}

// DeleteWorkItemLink handles DELETE /v1/items/:item_id/links/:link_id via the configured default Handler.
// @router /v1/items/:item_id/links/:link_id [DELETE]
func DeleteWorkItemLink(ctx context.Context, c *app.RequestContext) {
	currentHandler().DeleteWorkItemLink(ctx, c)
}

// GetWorkItemAttachment handles GET /v1/items/:item_id/attachments/:filename via the configured default Handler.
// @router /v1/items/:item_id/attachments/:filename [GET]
func GetWorkItemAttachment(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetWorkItemAttachment(ctx, c)
}

// ListInboxItems handles GET /v1/inbox via the configured default Handler.
// @router /v1/inbox [GET]
func ListInboxItems(ctx context.Context, c *app.RequestContext) {
	currentHandler().ListInboxItems(ctx, c)
}

// GetInboxItem handles GET /v1/inbox/:item_id via the configured default Handler.
// @router /v1/inbox/:item_id [GET]
func GetInboxItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().GetInboxItem(ctx, c)
}

// ResolveInboxItem handles POST /v1/inbox/:item_id/resolve via the configured default Handler.
// @router /v1/inbox/:item_id/resolve [POST]
func ResolveInboxItem(ctx context.Context, c *app.RequestContext) {
	currentHandler().ResolveInboxItem(ctx, c)
}
