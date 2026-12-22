// Package harness implements thin Hertz HTTP handlers for the public Harness
// control-plane routes: capability discovery, probing, Antigravity Google OAuth
// login lifecycle, circuit-breaker reset, and quota snapshot/refresh.
package harness

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	harnessmodel "github.com/LunaY77/ello/server/biz/model/public/harness"
	"github.com/LunaY77/ello/server/biz/pack"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	hskills "github.com/LunaY77/ello/server/biz/service/harness/skills"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// HandlerOption injects optional sibling services onto Handler.
type HandlerOption func(*Handler)

// WithSkillService injects SkillService for GET /v1/skills.
func WithSkillService(svc *hskills.SkillService) HandlerOption {
	return func(h *Handler) {
		h.skills = svc
	}
}

// WithObservabilityService injects ObservabilityService for observability routes.
func WithObservabilityService(svc *harnesssvc.ObservabilityService) HandlerOption {
	return func(h *Handler) {
		h.observability = svc
	}
}

// Handler wires the public Harness, Skills, and Observability routes via
// explicit constructor injection.
type Handler struct {
	registry      *harnesssvc.Registry
	skills        *hskills.SkillService
	observability *harnesssvc.ObservabilityService
}

// NewHandler constructs a thin Harness HTTP handler.
func NewHandler(registry *harnesssvc.Registry, opts ...HandlerOption) *Handler {
	h := &Handler{registry: registry}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// ListHarnesses handles GET /v1/harnesses.
func (h *Handler) ListHarnesses(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.ListHarnessesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if rawID := strings.TrimSpace(req.GetHarnessId()); rawID != "" {
		h.writeSingleHarness(ctx, c, rawID, req.GetRefresh())
		return
	}
	var (
		resp core.ListResponse
		err  error
	)
	if req.GetRefresh() {
		resp, err = h.registry.ProbeHarnesses(ctx, core.ProbeRequest{})
	} else {
		resp, err = h.registry.ListHarnesses(ctx)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func (h *Handler) writeSingleHarness(ctx context.Context, c *app.RequestContext, rawID string, refresh bool) {
	hid := sse.HarnessID(rawID)
	if _, err := h.registry.Get(hid); err != nil {
		pack.Error(c, err)
		return
	}
	if refresh {
		resp, err := h.registry.ProbeHarnesses(ctx, core.ProbeRequest{
			HarnessIDs: []sse.HarnessID{hid},
		})
		if err != nil {
			pack.Error(c, err)
			return
		}
		pack.OK(c, resp)
		return
	}
	all, err := h.registry.ListHarnesses(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	for _, item := range all.Items {
		if item.HarnessID == hid {
			pack.OK(c, core.ListResponse{Items: []core.ProbeResult{item}})
			return
		}
	}
	pack.Error(c, errno.ResourceNotFound.WithMessage("Unknown harness: "+rawID))
}

// ProbeHarnesses handles POST /v1/harnesses/probe.
func (h *Handler) ProbeHarnesses(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.ProbeHarnessesRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	ids := make([]sse.HarnessID, 0, len(req.GetHarnessIds()))
	for _, id := range req.GetHarnessIds() {
		ids = append(ids, sse.HarnessID(id))
	}
	resp, err := h.registry.ProbeHarnesses(ctx, core.ProbeRequest{HarnessIDs: ids})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// StartAgyAuthLogin handles POST /v1/harnesses/agy/auth/login.
func (h *Handler) StartAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.AgyAuthLoginRequest
	fields, err := pack.BindOptional(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var status agy.AuthFlowStatus
	if fields.Has("intent") && req.Intent != nil {
		status, err = h.registry.StartAgyAuthLogin(ctx, agy.AuthLoginRequest{
			Intent: agy.SignInIntent(*req.Intent),
		})
	} else {
		status, err = h.registry.StartAgyAuthLogin(ctx)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, status)
}

// GetAgyAuthStatus handles GET /v1/harnesses/agy/auth/status.
func (h *Handler) GetAgyAuthStatus(ctx context.Context, c *app.RequestContext) {
	resp, err := h.registry.GetAgyAuthStatus(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CompleteAgyAuthLogin handles POST /v1/harnesses/agy/auth/complete.
func (h *Handler) CompleteAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.AgyAuthCompleteRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("flow_id") {
		pack.Error(c, errno.ValidationError.WithMessage("flow_id is required."))
		return
	}
	if !fields.Has("code_or_url") {
		pack.Error(c, errno.ValidationError.WithMessage("code_or_url is required."))
		return
	}
	resp, err := h.registry.CompleteAgyAuthLogin(ctx, agy.AuthCompleteRequest{
		FlowID:    req.GetFlowId(),
		CodeOrURL: req.GetCodeOrUrl(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// CancelAgyAuthLogin handles POST /v1/harnesses/agy/auth/cancel.
func (h *Handler) CancelAgyAuthLogin(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.AgyAuthCancelRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	var (
		status *agy.AuthFlowStatus
		err    error
	)
	if flowID := strings.TrimSpace(req.GetFlowId()); flowID != "" {
		status, err = h.registry.CancelAgyAuthLogin(ctx, flowID)
	} else {
		status, err = h.registry.CancelAgyAuthLogin(ctx)
	}
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, status)
}

// ResetAgyCircuitBreaker handles POST /v1/harnesses/agy/circuit-breaker/reset.
// It resets the AGY circuit breaker and immediately runs a fresh AGY probe.
func (h *Handler) ResetAgyCircuitBreaker(ctx context.Context, c *app.RequestContext) {
	if _, err := h.registry.ResetAgyCircuitBreaker(ctx); err != nil {
		pack.Error(c, err)
		return
	}
	probed, err := h.registry.ProbeHarnesses(ctx, core.ProbeRequest{
		HarnessIDs: []sse.HarnessID{sse.HarnessAgy},
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	if len(probed.Items) == 0 {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Antigravity (agy) harness adapter is not available."))
		return
	}
	pack.OK(c, probed.Items[0])
}

// GetAgyQuota handles GET /v1/harnesses/agy/quota.
func (h *Handler) GetAgyQuota(ctx context.Context, c *app.RequestContext) {
	resp, err := h.registry.GetAgyQuota(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RefreshAgyQuota handles POST /v1/harnesses/agy/quota/refresh.
func (h *Handler) RefreshAgyQuota(ctx context.Context, c *app.RequestContext) {
	resp, err := h.registry.RefreshAgyQuota(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}
