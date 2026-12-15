// Package harness implements thin Hertz HTTP handlers for the 9 public
// Harness control-plane routes (HTTP-076..084): capability discovery, probing,
// Antigravity Google OAuth login lifecycle, ToS circuit-breaker reset, and
// zero-billing quota snapshot/refresh.
package harness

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
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const utf8JSONContentType = "application/json; charset=utf-8"

// Handler wires the 9 public Harness routes to biz/service/harness.Registry.
type Handler struct {
	registry *harnesssvc.Registry
}

// NewHandler constructs a thin Harness HTTP handler.
func NewHandler(registry *harnesssvc.Registry) *Handler {
	return &Handler{registry: registry}
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated package
// route functions in harness_service.go.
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

func (h *Handler) requireRegistry(c *app.RequestContext) (*harnesssvc.Registry, bool) {
	if h == nil || h.registry == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("HarnessRegistry is not configured."))
		return nil, false
	}
	return h.registry, true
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

func decodeOptionalStrictJSON(body []byte, dst any) (bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, nil
	}
	_, err := decodeStrictJSON(trimmed, dst)
	return true, err
}

func parseBoolQuery(c *app.RequestContext, name string, defaultVal bool) (bool, error) {
	if !c.QueryArgs().Has(name) {
		return defaultVal, nil
	}
	raw := strings.TrimSpace(string(c.QueryArgs().Peek(name)))
	if raw == "" {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errno.ValidationError.WithMessage(fmt.Sprintf("%s must be a boolean.", name))
	}
	return v, nil
}

// ListHarnesses handles GET /v1/harnesses (HTTP-076).
func (h *Handler) ListHarnesses(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	refresh, err := parseBoolQuery(c, "refresh", false)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if rawID := strings.TrimSpace(string(c.QueryArgs().Peek("harness_id"))); rawID != "" {
		h.writeSingleHarness(ctx, c, reg, rawID, refresh)
		return
	}
	var resp harnesssvc.ListResponse
	if refresh {
		resp, err = reg.ProbeHarnesses(ctx, harnesssvc.ProbeRequest{})
	} else {
		resp, err = reg.ListHarnesses(ctx)
	}
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

func (h *Handler) writeSingleHarness(
	ctx context.Context,
	c *app.RequestContext,
	reg *harnesssvc.Registry,
	rawID string,
	refresh bool,
) {
	hid := sessionsvc.HarnessID(rawID)
	if _, err := reg.Get(hid); err != nil {
		mw.WriteError(c, err)
		return
	}
	if refresh {
		resp, err := reg.ProbeHarnesses(ctx, harnesssvc.ProbeRequest{
			HarnessIDs: []sessionsvc.HarnessID{hid},
		})
		if err != nil {
			mw.WriteError(c, err)
			return
		}
		writeJSON(c, consts.StatusOK, resp)
		return
	}
	all, err := reg.ListHarnesses(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	for _, item := range all.Items {
		if item.HarnessID == hid {
			writeJSON(c, consts.StatusOK, harnesssvc.ListResponse{Items: []harnesssvc.ProbeResult{item}})
			return
		}
	}
	mw.WriteError(c, errno.ResourceNotFound.WithMessage("Unknown harness: "+rawID))
}

// ProbeHarnesses handles POST /v1/harnesses/probe (HTTP-084).
func (h *Handler) ProbeHarnesses(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	var body struct {
		HarnessIDs []sessionsvc.HarnessID `json:"harness_ids"`
	}
	if _, err := decodeOptionalStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := reg.ProbeHarnesses(ctx, harnesssvc.ProbeRequest{HarnessIDs: body.HarnessIDs})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// StartAgyAuthLogin handles POST /v1/harnesses/agy/auth/login (HTTP-079).
func (h *Handler) StartAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	var body harnesssvc.AgyAuthLoginRequest
	hasBody, err := decodeOptionalStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	var status harnesssvc.AgyAuthFlowStatus
	if hasBody {
		status, err = reg.StartAgyAuthLogin(ctx, body)
	} else {
		status, err = reg.StartAgyAuthLogin(ctx)
	}
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, status)
}

// GetAgyAuthStatus handles GET /v1/harnesses/agy/auth/status (HTTP-080).
func (h *Handler) GetAgyAuthStatus(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	resp, err := reg.GetAgyAuthStatus(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CompleteAgyAuthLogin handles POST /v1/harnesses/agy/auth/complete (HTTP-078).
func (h *Handler) CompleteAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	var body harnesssvc.AgyAuthCompleteRequest
	raw, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if _, ok := raw["flow_id"]; !ok {
		mw.WriteError(c, errno.ValidationError.WithMessage("flow_id is required."))
		return
	}
	if _, ok := raw["code_or_url"]; !ok {
		mw.WriteError(c, errno.ValidationError.WithMessage("code_or_url is required."))
		return
	}
	resp, err := reg.CompleteAgyAuthLogin(ctx, body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// CancelAgyAuthLogin handles POST /v1/harnesses/agy/auth/cancel (HTTP-077).
func (h *Handler) CancelAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	var body harnesssvc.AgyAuthCancelRequest
	hasBody, err := decodeOptionalStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	var status *harnesssvc.AgyAuthFlowStatus
	if hasBody && strings.TrimSpace(body.FlowID) != "" {
		status, err = reg.CancelAgyAuthLogin(ctx, body.FlowID)
	} else {
		status, err = reg.CancelAgyAuthLogin(ctx)
	}
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, status)
}

// ResetAgyCircuitBreaker handles POST /v1/harnesses/agy/circuit-breaker/reset (HTTP-081).
// It resets the AGY circuit breaker and immediately runs a fresh AGY probe,
// returning the updated HarnessProbeResult matching docs/openapi.json.
func (h *Handler) ResetAgyCircuitBreaker(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	if _, err := reg.ResetAgyCircuitBreaker(ctx); err != nil {
		mw.WriteError(c, err)
		return
	}
	probed, err := reg.ProbeHarnesses(ctx, harnesssvc.ProbeRequest{
		HarnessIDs: []sessionsvc.HarnessID{sessionsvc.HarnessAgy},
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	if len(probed.Items) == 0 {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Antigravity (agy) harness adapter is not available."))
		return
	}
	writeJSON(c, consts.StatusOK, probed.Items[0])
}

// GetAgyQuota handles GET /v1/harnesses/agy/quota (HTTP-082).
func (h *Handler) GetAgyQuota(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	resp, err := reg.GetAgyQuota(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RefreshAgyQuota handles POST /v1/harnesses/agy/quota/refresh (HTTP-083).
func (h *Handler) RefreshAgyQuota(ctx context.Context, c *app.RequestContext) {
	reg, ok := h.requireRegistry(c)
	if !ok {
		return
	}
	resp, err := reg.RefreshAgyQuota(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
