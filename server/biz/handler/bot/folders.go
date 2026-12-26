package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
)

// ListBotFolders handles GET /v1/bot-folders.
func (h *Handler) ListBotFolders(ctx context.Context, c *app.RequestContext) {
	pack.RunNoBody(ctx, c, func(ctx context.Context, _ *app.RequestContext) (botsvc.FolderListView, error) {
		items, err := h.folders.ListFolders(ctx)
		if err != nil {
			return botsvc.FolderListView{}, err
		}
		return botsvc.FolderListView{Items: items}, nil
	})
}

// CreateBotFolder handles POST /v1/bot-folders (HTTP 201 Created).
func (h *Handler) CreateBotFolder(ctx context.Context, c *app.RequestContext) {
	pack.RunCreated(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.CreateBotFolderInput) (*botsvc.FolderView, error) {
		return h.folders.CreateFolder(ctx, botsvc.CreateBotFolderInput{
			Name:     req.GetName(),
			Position: req.Position,
			BotIDs:   req.GetBotIds(),
		})
	})
}

// ReorderBotFolders handles POST /v1/bot-folders/reorder.
func (h *Handler) ReorderBotFolders(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.ReorderBotFoldersInput) (botsvc.FolderListView, error) {
		items, err := h.folders.ReorderFolders(ctx, req.GetOrderedIds())
		if err != nil {
			return botsvc.FolderListView{}, err
		}
		return botsvc.FolderListView{Items: items}, nil
	})
}

// UpdateBotFolder handles PATCH /v1/bot-folders/:folder_id.
func (h *Handler) UpdateBotFolder(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.UpdateBotFolderRequest) (*botsvc.FolderView, error) {
		return h.folders.UpdateFolder(ctx, req.GetFolderId(), botsvc.UpdateBotFolderInput{
			ExpectedRevision: req.ExpectedRevision,
			Name:             req.Name,
			Position:         req.Position,
		})
	})
}

// DeleteBotFolder handles DELETE /v1/bot-folders/:folder_id (HTTP 204).
func (h *Handler) DeleteBotFolder(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.DeleteBotFolderRequest) error {
		return h.folders.DeleteFolder(ctx, req.GetFolderId())
	})
}

// MarkBotFolderRead handles POST /v1/bot-folders/:folder_id/mark-read.
func (h *Handler) MarkBotFolderRead(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *botmodel.MarkBotFolderReadRequest) (*botsvc.MarkBotFolderReadResult, error) {
		return h.folders.MarkAllRead(ctx, req.GetFolderId())
	})
}
