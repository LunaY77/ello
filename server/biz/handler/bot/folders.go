package bot

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type botFolderListResponse struct {
	Items []botsvc.FolderView `json:"items"`
}

// ListBotFolders handles GET /v1/bot-folders (HTTP-003).
func (h *Handler) ListBotFolders(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.folders != nil, "Bot folder service") {
		return
	}
	items, err := h.folders.ListFolders(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, botFolderListResponse{Items: items})
}

// CreateBotFolder handles POST /v1/bot-folders (HTTP-004, HTTP 201 Created).
func (h *Handler) CreateBotFolder(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.folders != nil, "Bot folder service") {
		return
	}
	var body struct {
		Name     string   `json:"name"`
		Position *int64   `json:"position"`
		BotIDs   []string `json:"bot_ids"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.folders.CreateFolder(ctx, botsvc.CreateBotFolderInput{
		Name:     body.Name,
		Position: body.Position,
		BotIDs:   body.BotIDs,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// ReorderBotFolders handles POST /v1/bot-folders/reorder (HTTP-008).
func (h *Handler) ReorderBotFolders(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.folders != nil, "Bot folder service") {
		return
	}
	var body struct {
		OrderedIDs []string `json:"ordered_ids"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	items, err := h.folders.ReorderFolders(ctx, body.OrderedIDs)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, botFolderListResponse{Items: items})
}

// UpdateBotFolder handles PATCH /v1/bot-folders/:folder_id (HTTP-006).
func (h *Handler) UpdateBotFolder(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.folders != nil, "Bot folder service") {
		return
	}
	var body struct {
		ExpectedRevision *int64  `json:"expected_revision"`
		Name             *string `json:"name"`
		Position         *int64  `json:"position"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	if body.ExpectedRevision != nil && *body.ExpectedRevision < 1 {
		mw.WriteError(c, errno.ValidationError.WithMessage("expected_revision must be >= 1."))
		return
	}
	resp, err := h.folders.UpdateFolder(ctx, c.Param("folder_id"), botsvc.UpdateBotFolderInput{
		ExpectedRevision: body.ExpectedRevision,
		Name:             body.Name,
		Position:         body.Position,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// DeleteBotFolder handles DELETE /v1/bot-folders/:folder_id (HTTP-005, HTTP 204).
func (h *Handler) DeleteBotFolder(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.folders != nil, "Bot folder service") {
		return
	}
	if err := h.folders.DeleteFolder(ctx, c.Param("folder_id")); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// MarkBotFolderRead handles POST /v1/bot-folders/:folder_id/mark-read (HTTP-007).
func (h *Handler) MarkBotFolderRead(ctx context.Context, c *app.RequestContext) {
	if !requireService(c, h != nil && h.folders != nil, "Bot folder service") {
		return
	}
	resp, err := h.folders.MarkAllRead(ctx, c.Param("folder_id"))
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
