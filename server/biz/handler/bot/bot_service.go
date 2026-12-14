// Package bot handles public /v1/bots HTTP endpoints generated from idl/public/bot.proto.
package bot

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	botmodel "github.com/LunaY77/ello/server/biz/model/public/bot"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListBots handles GET /v1/bots.
// @router /v1/bots [GET]
func ListBots(_ context.Context, c *app.RequestContext) {
	var req botmodel.ListBotsRequest
	if err := c.BindAndValidate(&req); err != nil {
		c.JSON(consts.StatusBadRequest, errno.InvalidRequest.WithMessage(err.Error()).ToEnvelope())
		return
	}
	resp := &botmodel.ListBotsResponse{
		Items: []*botmodel.BotSummary{},
	}
	c.JSON(consts.StatusOK, resp)
}

// GetBot handles GET /v1/bots/:bot_id.
// @router /v1/bots/:bot_id [GET]
func GetBot(_ context.Context, c *app.RequestContext) {
	var req botmodel.GetBotRequest
	if err := c.BindAndValidate(&req); err != nil {
		c.JSON(consts.StatusBadRequest, errno.InvalidRequest.WithMessage(err.Error()).ToEnvelope())
		return
	}
	resp := &botmodel.GetBotResponse{
		Bot: &botmodel.BotSummary{Id: req.GetBotId()},
	}
	c.JSON(consts.StatusOK, resp)
}

// CreateBot handles POST /v1/bots.
// @router /v1/bots [POST]
func CreateBot(_ context.Context, c *app.RequestContext) {
	var req botmodel.CreateBotRequest
	if err := c.BindAndValidate(&req); err != nil {
		c.JSON(consts.StatusBadRequest, errno.InvalidRequest.WithMessage(err.Error()).ToEnvelope())
		return
	}
	resp := &botmodel.CreateBotResponse{
		Bot: &botmodel.BotSummary{
			Name:     req.GetName(),
			Role:     req.GetRole(),
			FolderId: req.GetFolderId(),
		},
	}
	c.JSON(consts.StatusOK, resp)
}
