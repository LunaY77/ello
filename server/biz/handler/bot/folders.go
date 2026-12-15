package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListBotFolders handles GET /v1/bot-folders.
func (h *Handler) ListBotFolders(ctx context.Context, c *app.RequestContext) {
	items, err := h.folders.ListFolders(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, botsvc.FolderListView{Items: items})
}

// CreateBotFolder handles POST /v1/bot-folders (HTTP 201 Created).
func (h *Handler) CreateBotFolder(ctx context.Context, c *app.RequestContext) {
	var req botmodel.CreateBotFolderInput
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.folders.CreateFolder(ctx, botsvc.CreateBotFolderInput{
		Name:     req.GetName(),
		Position: req.Position,
		BotIDs:   req.GetBotIds(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// ReorderBotFolders handles POST /v1/bot-folders/reorder.
func (h *Handler) ReorderBotFolders(ctx context.Context, c *app.RequestContext) {
	var req botmodel.ReorderBotFoldersInput
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	items, err := h.folders.ReorderFolders(ctx, req.GetOrderedIds())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, botsvc.FolderListView{Items: items})
}

// UpdateBotFolder handles PATCH /v1/bot-folders/:folder_id.
func (h *Handler) UpdateBotFolder(ctx context.Context, c *app.RequestContext) {
	var req botmodel.UpdateBotFolderRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		pack.Error(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := h.folders.UpdateFolder(ctx, req.GetFolderId(), botsvc.UpdateBotFolderInput{
		ExpectedRevision: req.ExpectedRevision,
		Name:             req.Name,
		Position:         req.Position,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// DeleteBotFolder handles DELETE /v1/bot-folders/:folder_id (HTTP 204).
func (h *Handler) DeleteBotFolder(ctx context.Context, c *app.RequestContext) {
	var req botmodel.DeleteBotFolderRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.folders.DeleteFolder(ctx, req.GetFolderId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// MarkBotFolderRead handles POST /v1/bot-folders/:folder_id/mark-read.
func (h *Handler) MarkBotFolderRead(ctx context.Context, c *app.RequestContext) {
	var req botmodel.MarkBotFolderReadRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.folders.MarkAllRead(ctx, req.GetFolderId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}
