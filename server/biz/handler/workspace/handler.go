// Package workspace implements thin Hertz HTTP handlers for the public
// workspace and Git control-plane routes (/v1/fs/dirs, /v1/projects/*,
// and /v1/worktrees/*).
package workspace

import (
	"context"
	"fmt"

	"github.com/cloudwego/hertz/pkg/app"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/pack"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsprs "github.com/LunaY77/ello/server/biz/service/workspace/prs"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	defaultListLimit = 50
	maxListLimit     = 200
)

// Handler wires workspace and Git routes to domain services via explicit
// constructor injection.
type Handler struct {
	browser *wssvc.DirectoryBrowser
	svc     *wssvc.Service
	prs     *wsprs.Service
}

// NewHandler constructs a thin workspace HTTP Handler.
func NewHandler(browser *wssvc.DirectoryBrowser, svc *wssvc.Service, prs *wsprs.Service) *Handler {
	return &Handler{
		browser: browser,
		svc:     svc,
		prs:     prs,
	}
}

// ListDirs handles GET /v1/fs/dirs.
func (h *Handler) ListDirs(ctx context.Context, c *app.RequestContext) {
	var req wsmodel.ListDirsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := boundedLimit("limit", req.Limit, wssvc.DefaultMaxListEntries, 1, wssvc.DefaultMaxListEntries)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.browser.ListDirs(ctx, req.GetPath(), req.GetIncludeHidden(), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func boundedLimit(name string, raw *int32, defaultVal, minVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	v := int(*raw)
	if v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func nonEmptyPtr(val string) *string {
	if val == "" {
		return nil
	}
	return &val
}

func boolOrDefault(val *bool, defaultVal bool) bool {
	if val == nil {
		return defaultVal
	}
	return *val
}
