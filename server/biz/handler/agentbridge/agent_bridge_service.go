// Package agentbridge handles local-only /internal/v1/* Agent Bridge endpoints
// generated from idl/internal/agent_bridge.proto.
package agentbridge

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SearchMemory handles POST /internal/v1/memory/search.
// @router /internal/v1/memory/search [POST]
func SearchMemory(_ context.Context, c *app.RequestContext) {
	var req bridgemodel.MemorySearchRequest
	if err := c.BindAndValidate(&req); err != nil {
		c.JSON(consts.StatusBadRequest, errno.InvalidRequest.WithMessage(err.Error()).ToEnvelope())
		return
	}
	resp := &bridgemodel.MemorySearchResponse{
		Hits: []*bridgemodel.MemoryHit{},
	}
	c.JSON(consts.StatusOK, resp)
}

// AskUser handles POST /internal/v1/ask.
// @router /internal/v1/ask [POST]
func AskUser(_ context.Context, c *app.RequestContext) {
	var req bridgemodel.AskUserRequest
	if err := c.BindAndValidate(&req); err != nil {
		c.JSON(consts.StatusBadRequest, errno.InvalidRequest.WithMessage(err.Error()).ToEnvelope())
		return
	}
	resp := &bridgemodel.AskUserResponse{
		Status: "pending",
	}
	c.JSON(consts.StatusOK, resp)
}
