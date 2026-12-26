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
	pack.RunNoBody(ctx, c, func(ctx context.Context, _ *app.RequestContext) (*authmodel.HealthResponse, error) {
		return h.bootstrap.GetHealth(ctx)
	})
}

// GetBootstrap handles GET /v1/bootstrap.
func (h *Handler) GetBootstrap(ctx context.Context, c *app.RequestContext) {
	pack.RunNoBody(ctx, c, func(ctx context.Context, _ *app.RequestContext) (*authmodel.BootstrapResponse, error) {
		return h.bootstrap.GetBootstrap(ctx)
	})
}

// IssueStreamTicket handles POST /v1/auth/stream-ticket.
func (h *Handler) IssueStreamTicket(ctx context.Context, c *app.RequestContext) {
	principal, ok := resolvePrincipal(ctx, c)
	if !ok {
		pack.Error(c, errno.AuthUnauthenticated)
		return
	}
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.IssueStreamTicketRequest) (*authmodel.StreamTicketResponse, error) {
		return h.devices.IssueStreamTicket(ctx, principal, strings.TrimSpace(req.GetChannel()))
	})
}

// ListDevices handles GET /v1/devices.
func (h *Handler) ListDevices(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.ListDevicesRequest) (*authmodel.DeviceListResponse, error) {
		return h.devices.ListDevices(ctx, req.GetIncludeRevoked())
	})
}

// RenameDevice handles PATCH /v1/devices/:device_id.
func (h *Handler) RenameDevice(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.RenameDeviceRequest) (*authmodel.DeviceView, error) {
		return h.devices.RenameDevice(ctx, req.GetDeviceId(), req.GetName())
	})
}

// RevokeDevice handles DELETE /v1/devices/:device_id.
func (h *Handler) RevokeDevice(ctx context.Context, c *app.RequestContext) {
	pack.RunVoid(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.RevokeDeviceRequest) error {
		_, err := h.devices.RevokeDevice(ctx, req.GetDeviceId())
		return err
	})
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
	pack.RunVoid(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.RevokePairingCodeRequest) error {
		return h.devices.RevokePairingCode(ctx, req.GetPairId())
	})
}

// ExchangePairingCode handles POST /v1/pairing/exchange (unauthenticated, rate-limited).
func (h *Handler) ExchangePairingCode(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *authmodel.PairingExchangeRequest) (*authmodel.PairingExchangeResponse, error) {
		return h.devices.ExchangePairingCode(ctx, req, pack.ClientIP(c))
	})
}

// ListChanges handles GET /v1/events/changes.
func (h *Handler) ListChanges(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.ListChangesRequest) (*authmodel.ChangeEventsResponse, error) {
		limit := int32(defaultChangesLimit)
		if req.Limit != nil {
			limit = *req.Limit
		}
		return h.events.ListChanges(ctx, req.GetAfter(), limit)
	})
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
	pack.RunNoBody(ctx, c, func(ctx context.Context, _ *app.RequestContext) (*authmodel.AppSettingsView, error) {
		return h.settings.GetSettings(ctx)
	})
}

// PatchSettings handles PATCH /v1/settings.
func (h *Handler) PatchSettings(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.AppSettingsPatchRequest, fields pack.FieldSet) (*authmodel.AppSettingsView, error) {
		return h.settings.PatchSettings(ctx, req, fields.Has("fallback_model"))
	})
}

// GetGlobalRules handles GET /v1/settings/global-rules.
func (h *Handler) GetGlobalRules(ctx context.Context, c *app.RequestContext) {
	pack.RunNoBody(ctx, c, func(ctx context.Context, _ *app.RequestContext) (*authmodel.GlobalRulesDocument, error) {
		return h.settings.GetGlobalRules(ctx)
	})
}

// PutGlobalRules handles PUT /v1/settings/global-rules.
func (h *Handler) PutGlobalRules(ctx context.Context, c *app.RequestContext) {
	pack.RunJSONPatch(ctx, c, func(ctx context.Context, _ *app.RequestContext, req *authmodel.PutGlobalRulesRequest, fields pack.FieldSet) (*authmodel.GlobalRulesDocument, error) {
		if !fields.Has("content") || fields.IsNull("content") || strings.TrimSpace(req.GetExpectedEtag()) == "" {
			return nil, errno.ValidationError.WithMessage("content and non-empty expected_etag are required.")
		}
		return h.settings.PutGlobalRules(ctx, req.GetContent(), req.GetExpectedEtag())
	})
}

func resolvePrincipal(ctx context.Context, c *app.RequestContext) (*middleware.Principal, bool) {
	if p, ok := middleware.PrincipalFromRequest(c); ok && p != nil {
		return p, true
	}
	p, ok := middleware.PrincipalFromContext(ctx)
	return p, ok && p != nil
}
