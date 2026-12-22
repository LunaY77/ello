package session

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
	"github.com/LunaY77/ello/server/biz/pack"
)

// GetSessionPromptPreview handles GET /v1/sessions/:sid/prompt-preview.
func (h *Handler) GetSessionPromptPreview(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.GetSessionPromptPreviewRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetSessionPromptPreview(ctx, req.GetSid())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetBotPromptPreview handles GET /v1/bots/:bot_id/prompt-preview.
func (h *Handler) GetBotPromptPreview(ctx context.Context, c *app.RequestContext) {
	var req sessionmodel.GetBotPromptPreviewRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.svc.GetBotPromptPreview(ctx, req.GetBotId())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}
