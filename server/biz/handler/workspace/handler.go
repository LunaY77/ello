// Package workspace implements thin Hertz HTTP handlers for the 36 M1-B1a
// public workspace/git control-plane routes (/v1/fs/dirs, /v1/projects/*,
// and /v1/worktrees/*). Handlers strictly bind/validate parameters, invoke
// biz/service/workspace, and map pkg/errno without importing biz/dal.
package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/mw"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const utf8JSONContentType = "application/json; charset=utf-8"

// Handler wires the 36 M1-B1a routes to workspace domain services.
type Handler struct {
	browser *wssvc.DirectoryBrowser
	svc     *wssvc.Service
	prs     *wssvc.PrService
}

// NewHandler constructs a thin workspace HTTP Handler.
func NewHandler(browser *wssvc.DirectoryBrowser, svc *wssvc.Service, prs *wssvc.PrService) *Handler {
	return &Handler{
		browser: browser,
		svc:     svc,
		prs:     prs,
	}
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated route functions.
func ConfigureDefault(h *Handler) {
	defaultHandlerMu.Lock()
	defaultHandler = h
	defaultHandlerMu.Unlock()
}

func currentHandler() *Handler {
	defaultHandlerMu.RLock()
	h := defaultHandler
	defaultHandlerMu.RUnlock()
	return h
}

func writeJSON(c *app.RequestContext, status int, payload any) {
	c.Response.Header.Set("Content-Type", utf8JSONContentType)
	c.JSON(status, payload)
}

func decodeStrictJSON(body []byte, dst any) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errno.ValidationError.WithMessage("Request JSON body is required.")
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return nil, errno.ValidationError.WithMessage("Invalid JSON request body.")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, errno.ValidationError.WithMessage(err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errno.ValidationError.WithMessage("Unexpected trailing tokens in JSON body.")
	}
	return rawMap, nil
}

func decodeOptionalStrictJSON(body []byte, dst any) (map[string]json.RawMessage, bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	rawMap, err := decodeStrictJSON(trimmed, dst)
	if err != nil {
		return nil, false, err
	}
	return rawMap, true, nil
}

func parseBoolQuery(c *app.RequestContext, name string, defaultVal bool) (bool, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	return val, nil
}

func parseIntQuery(c *app.RequestContext, name string, defaultVal, minVal, maxVal int) (int, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || v > maxVal {
		return 0, errno.ValidationError.WithMessage(
			fmt.Sprintf("%s must be an integer between %d and %d.", name, minVal, maxVal),
		)
	}
	return v, nil
}

func optionalQueryString(c *app.RequestContext, name string) *string {
	if !c.QueryArgs().Has(name) {
		return nil
	}
	val := string(c.QueryArgs().Peek(name))
	if val == "" {
		return nil
	}
	return &val
}

// ListDirs handles GET /v1/fs/dirs (HTTP-075).
func (h *Handler) ListDirs(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.browser == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Directory browser is not configured."))
		return
	}
	includeHidden, err := parseBoolQuery(c, "include_hidden", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	limit, err := parseIntQuery(c, "limit", wssvc.DefaultMaxListEntries, 1, wssvc.DefaultMaxListEntries)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	rawPath := string(c.QueryArgs().Peek("path"))
	resp, err := h.browser.ListDirs(ctx, rawPath, includeHidden, limit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
