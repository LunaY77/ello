// Package auth implements thin Hertz HTTP handlers for the public control-plane
// routes (health, bootstrap, stream tickets, paired devices, Ed25519 pairing,
// incremental change events, global SSE streaming, and global settings).
package auth

import (
	"context"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	"github.com/LunaY77/ello/server/biz/middleware"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/pack"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const defaultChangesLimit = 200

// Handler wires the auth control-plane routes to domain services and the
// realtime Hub via explicit constructor injection.
type Handler struct {
	devices          *authsvc.DeviceAuthService
	settings         *authsvc.SettingsService
	events           *authsvc.EventsService
	bootstrap        *authsvc.BootstrapService
	hub              *realtime.Hub
	whoAmIResolver   WhoAmIAgentContextResolver
	publicURLFn      func() string
	bundledSkillPath string
}

// NewHandler constructs a thin control-plane Handler.
func NewHandler(
	devices *authsvc.DeviceAuthService,
	settings *authsvc.SettingsService,
	events *authsvc.EventsService,
	bootstrap *authsvc.BootstrapService,
	hub *realtime.Hub,
	opts ...Option,
) *Handler {
	h := &Handler{devices: devices, settings: settings, events: events, bootstrap: bootstrap, hub: hub}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// GetHealth handles GET /v1/health.
func (h *Handler) GetHealth(ctx context.Context, c *app.RequestContext) {
	resp, err := h.bootstrap.GetHealth(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetBootstrap handles GET /v1/bootstrap.
func (h *Handler) GetBootstrap(ctx context.Context, c *app.RequestContext) {
	resp, err := h.bootstrap.GetBootstrap(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// IssueStreamTicket handles POST /v1/auth/stream-ticket.
func (h *Handler) IssueStreamTicket(ctx context.Context, c *app.RequestContext) {
	principal, ok := resolvePrincipal(ctx, c)
	if !ok {
		pack.Error(c, errno.MissingAuth)
		return
	}
	var req authmodel.IssueStreamTicketRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.devices.IssueStreamTicket(ctx, principal, strings.TrimSpace(req.GetChannel()))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListDevices handles GET /v1/devices.
func (h *Handler) ListDevices(ctx context.Context, c *app.RequestContext) {
	var req authmodel.ListDevicesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.devices.ListDevices(ctx, req.GetIncludeRevoked())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RenameDevice handles PATCH /v1/devices/:device_id.
func (h *Handler) RenameDevice(ctx context.Context, c *app.RequestContext) {
	var req authmodel.RenameDeviceRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.devices.RenameDevice(ctx, req.GetDeviceId(), req.GetName())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// RevokeDevice handles DELETE /v1/devices/:device_id.
func (h *Handler) RevokeDevice(ctx context.Context, c *app.RequestContext) {
	var req authmodel.RevokeDeviceRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if _, err := h.devices.RevokeDevice(ctx, req.GetDeviceId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// CreatePairingCode handles POST /v1/pairing/codes (HTTP 201 Created).
func (h *Handler) CreatePairingCode(ctx context.Context, c *app.RequestContext) {
	var req authmodel.CreatePairingCodeRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if fields.Has("ttl_seconds") && req.TtlSeconds == nil {
		pack.Error(c, errno.ValidationError.WithMessage("ttl_seconds must be between 60 and 900."))
		return
	}
	if fields.Has("transport_hint") && req.TransportHint == nil {
		pack.Error(c, errno.ValidationError.WithMessage("transport_hint must be 'direct' or 'relay'."))
		return
	}
	resp, err := h.devices.CreatePairingCode(ctx, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.Created(c, resp)
}

// RevokePairingCode handles DELETE /v1/pairing/codes/:pair_id (HTTP 204 No Content).
func (h *Handler) RevokePairingCode(ctx context.Context, c *app.RequestContext) {
	var req authmodel.RevokePairingCodeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	if err := h.devices.RevokePairingCode(ctx, req.GetPairId()); err != nil {
		pack.Error(c, err)
		return
	}
	pack.NoContent(c)
}

// ExchangePairingCode handles POST /v1/pairing/exchange (unauthenticated, rate-limited).
func (h *Handler) ExchangePairingCode(ctx context.Context, c *app.RequestContext) {
	var req authmodel.PairingExchangeRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.devices.ExchangePairingCode(ctx, &req, pack.ClientIP(c))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListChanges handles GET /v1/events/changes.
func (h *Handler) ListChanges(ctx context.Context, c *app.RequestContext) {
	var req authmodel.ListChangesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit := int32(defaultChangesLimit)
	if req.Limit != nil {
		limit = *req.Limit
	}
	resp, err := h.events.ListChanges(ctx, req.GetAfter(), limit)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// StreamEvents handles GET /v1/events/stream (Global Delta SSE).
func (h *Handler) StreamEvents(ctx context.Context, c *app.RequestContext) {
	var req authmodel.StreamEventsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	cursor := strings.TrimSpace(req.GetLastEventId())
	if cursor == "" && c.QueryArgs().Has("after") {
		cursor = strconv.FormatInt(int64(req.GetAfter()), 10)
	}
	var deviceID string
	var cleanup func()
	if p, ok := resolvePrincipal(ctx, c); ok && p != nil {
		deviceID = p.DeviceID
		if deviceID != "" {
			cleanup = h.devices.TrackSSEConnection(deviceID)
		}
	}
	h.hub.ServeGlobalSSEWithClient(ctx, c, cursor, deviceID, req.GetClient(), cleanup)
}

// GetSettings handles GET /v1/settings.
func (h *Handler) GetSettings(ctx context.Context, c *app.RequestContext) {
	resp, err := h.settings.GetSettings(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PatchSettings handles PATCH /v1/settings.
func (h *Handler) PatchSettings(ctx context.Context, c *app.RequestContext) {
	var req authmodel.AppSettingsPatchRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	resp, err := h.settings.PatchSettings(ctx, &req, fields.Has("fallback_model"))
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetGlobalRules handles GET /v1/settings/global-rules.
func (h *Handler) GetGlobalRules(ctx context.Context, c *app.RequestContext) {
	resp, err := h.settings.GetGlobalRules(ctx)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// PutGlobalRules handles PUT /v1/settings/global-rules.
func (h *Handler) PutGlobalRules(ctx context.Context, c *app.RequestContext) {
	var req authmodel.PutGlobalRulesRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("content") || fields.IsNull("content") || strings.TrimSpace(req.GetExpectedEtag()) == "" {
		pack.Error(c, errno.ValidationError.WithMessage("content and non-empty expected_etag are required."))
		return
	}
	resp, err := h.settings.PutGlobalRules(ctx, req.GetContent(), req.GetExpectedEtag())
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func resolvePrincipal(ctx context.Context, c *app.RequestContext) (*middleware.Principal, bool) {
	if p, ok := middleware.PrincipalFromRequest(c); ok && p != nil {
		return p, true
	}
	p, ok := middleware.PrincipalFromContext(ctx)
	return p, ok && p != nil
}
