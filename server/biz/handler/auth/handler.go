// Package auth implements thin Hertz HTTP handlers for the 13 M1-A public
// control-plane routes (health, bootstrap, stream-ticket, devices, pairing,
// change events, global SSE stream, and global settings).
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"

	"github.com/LunaY77/ello/server/biz/handler/realtime"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/mw"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const utf8JSONContentType = "application/json; charset=utf-8"

// Handler wires the 13 M1-A control-plane routes to domain services and the
// realtime Hub without embedding business logic or persistence queries.
type Handler struct {
	devices   *authsvc.DeviceAuthService
	settings  *authsvc.SettingsService
	events    *authsvc.EventsService
	bootstrap *authsvc.BootstrapService
	hub       *realtime.Hub
}

// NewHandler constructs a thin auth control-plane Handler.
func NewHandler(
	devices *authsvc.DeviceAuthService,
	settings *authsvc.SettingsService,
	events *authsvc.EventsService,
	bootstrap *authsvc.BootstrapService,
	hub *realtime.Hub,
) *Handler {
	return &Handler{
		devices:   devices,
		settings:  settings,
		events:    events,
		bootstrap: bootstrap,
		hub:       hub,
	}
}

var (
	defaultHandlerMu sync.RWMutex
	defaultHandler   *Handler
)

// ConfigureDefault sets the active Handler invoked by hz-generated package-level
// route functions in auth_control_plane_service.go.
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

// GetHealth handles GET /v1/health.
func (h *Handler) GetHealth(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.bootstrap == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Bootstrap service is not configured."))
		return
	}
	resp, err := h.bootstrap.GetHealth(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// GetBootstrap handles GET /v1/bootstrap.
func (h *Handler) GetBootstrap(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.bootstrap == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Bootstrap service is not configured."))
		return
	}
	resp, err := h.bootstrap.GetBootstrap(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// IssueStreamTicket handles POST /v1/auth/stream-ticket.
func (h *Handler) IssueStreamTicket(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	principal, ok := mw.PrincipalFromRequest(c)
	if !ok {
		principal, ok = mw.PrincipalFromContext(ctx)
	}
	if !ok {
		mw.WriteError(c, errno.MissingAuth)
		return
	}
	channel := strings.TrimSpace(string(c.QueryArgs().Peek("channel")))
	resp, err := h.devices.IssueStreamTicket(ctx, principal, channel)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ListDevices handles GET /v1/devices.
func (h *Handler) ListDevices(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	includeRevoked := false
	if raw := strings.TrimSpace(string(c.QueryArgs().Peek("include_revoked"))); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			mw.WriteError(c, errno.ValidationError.WithMessage("include_revoked must be a boolean."))
			return
		}
		includeRevoked = parsed
	}
	resp, err := h.devices.ListDevices(ctx, includeRevoked)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RenameDevice handles PATCH /v1/devices/:device_id.
func (h *Handler) RenameDevice(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	deviceID := c.Param("device_id")
	var body struct {
		Name string `json:"name"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}
	resp, err := h.devices.RenameDevice(ctx, deviceID, body.Name)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// RevokeDevice handles DELETE /v1/devices/:device_id.
func (h *Handler) RevokeDevice(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	deviceID := c.Param("device_id")
	if _, err := h.devices.RevokeDevice(ctx, deviceID); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// CreatePairingCode handles POST /v1/pairing/codes (HTTP 201 Created).
func (h *Handler) CreatePairingCode(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	var body struct {
		Role          string  `json:"role"`
		Label         *string `json:"label"`
		TTLSeconds    *int32  `json:"ttl_seconds"`
		TransportHint *string `json:"transport_hint"`
	}
	rawFields, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	var ttl int32 = 300
	if _, hasTTL := rawFields["ttl_seconds"]; hasTTL {
		if body.TTLSeconds == nil || *body.TTLSeconds < 60 || *body.TTLSeconds > 900 {
			mw.WriteError(c, errno.ValidationError.WithMessage("ttl_seconds must be between 60 and 900."))
			return
		}
		ttl = *body.TTLSeconds
	}
	hint := "direct"
	if _, hasHint := rawFields["transport_hint"]; hasHint {
		if body.TransportHint == nil || !authsvc.IsValidTransportHint(*body.TransportHint) {
			mw.WriteError(c, errno.ValidationError.WithMessage("transport_hint must be 'direct' or 'relay'."))
			return
		}
		hint = *body.TransportHint
	}
	resp, err := h.devices.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{
		Role:          body.Role,
		Label:         body.Label,
		TtlSeconds:    ttl,
		TransportHint: hint,
	})
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, http.StatusCreated, resp)
}

// RevokePairingCode handles DELETE /v1/pairing/codes/:pair_id (HTTP 204 No Content).
func (h *Handler) RevokePairingCode(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	pairID := c.Param("pair_id")
	if err := h.devices.RevokePairingCode(ctx, pairID); err != nil {
		mw.WriteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ExchangePairingCode handles POST /v1/pairing/exchange (unauthenticated, rate-limited).
func (h *Handler) ExchangePairingCode(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.devices == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Device auth service is not configured."))
		return
	}
	var body struct {
		Code       string  `json:"code"`
		Challenge  string  `json:"challenge"`
		DeviceName string  `json:"device_name"`
		Platform   string  `json:"platform"`
		HostID     *string `json:"host_id"`
		PublicKey  *string `json:"public_key"`
	}
	if _, err := decodeStrictJSON(c.Request.Body(), &body); err != nil {
		mw.WriteError(c, err)
		return
	}

	clientIP := "127.0.0.1"
	if addr, isUnix, ok := mw.ExtractRealClientIP(c); ok && !isUnix {
		clientIP = addr.String()
	}

	resp, err := h.devices.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       body.Code,
		Challenge:  body.Challenge,
		DeviceName: body.DeviceName,
		Platform:   body.Platform,
		HostId:     body.HostID,
		PublicKey:  body.PublicKey,
	}, clientIP)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// ListChanges handles GET /v1/events/changes.
func (h *Handler) ListChanges(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.events == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Events service is not configured."))
		return
	}
	var after int32
	if c.QueryArgs().Has("after") {
		raw := strings.TrimSpace(string(c.QueryArgs().Peek("after")))
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || v < 0 {
			mw.WriteError(c, errno.ValidationError.WithMessage("after must be a non-negative integer."))
			return
		}
		after = int32(v)
	}
	var limit int32 = 200
	if c.QueryArgs().Has("limit") {
		raw := strings.TrimSpace(string(c.QueryArgs().Peek("limit")))
		v, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || v < 1 || v > 500 {
			mw.WriteError(c, errno.ValidationError.WithMessage("limit must be an integer between 1 and 500."))
			return
		}
		limit = int32(v)
	}
	resp, err := h.events.ListChanges(ctx, after, limit)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// StreamEvents handles GET /v1/events/stream (Global Delta SSE).
func (h *Handler) StreamEvents(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.hub == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Realtime hub is not configured."))
		return
	}
	cursor := strings.TrimSpace(string(c.Request.Header.Peek("Last-Event-ID")))
	if cursor == "" {
		cursor = strings.TrimSpace(string(c.QueryArgs().Peek("after")))
	}
	var deviceID string
	if p, ok := mw.PrincipalFromRequest(c); ok && p != nil {
		deviceID = p.DeviceID
	} else if p, ok := mw.PrincipalFromContext(ctx); ok && p != nil {
		deviceID = p.DeviceID
	}
	var cleanup func()
	if h.devices != nil && deviceID != "" {
		cleanup = h.devices.TrackSSEConnection(deviceID)
	}
	h.hub.ServeGlobalSSE(ctx, c, cursor, deviceID, cleanup)
}

// GetSettings handles GET /v1/settings.
func (h *Handler) GetSettings(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.settings == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Settings service is not configured."))
		return
	}
	resp, err := h.settings.GetSettings(ctx)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}

// PatchSettings handles PATCH /v1/settings.
func (h *Handler) PatchSettings(ctx context.Context, c *app.RequestContext) {
	if h == nil || h.settings == nil {
		mw.WriteError(c, errno.ServiceUnavailable.WithMessage("Settings service is not configured."))
		return
	}
	var body struct {
		ExpectedRevision                  int32   `json:"expected_revision"`
		ContinueThreadsAfterRestart       *bool   `json:"continue_threads_after_restart"`
		GhostSuggestionsEnabled           *bool   `json:"ghost_suggestions_enabled"`
		SuppressNotificationsWhileFocused *bool   `json:"suppress_notifications_while_focused"`
		DefaultDeliveryMode               *string `json:"default_delivery_mode"`
		NoiseReductionMode                *string `json:"noise_reduction_mode"`
		KeepAwake                         *bool   `json:"keep_awake"`
		QuitHold                          *bool   `json:"quit_hold"`
		StripAgentCoauthors               *bool   `json:"strip_agent_coauthors"`
		FallbackModel                     *string `json:"fallback_model"`
		DefaultPermissionMode             *string `json:"default_permission_mode"`
		MaxGlobalRuns                     *int32  `json:"max_global_runs"`
		MaxRunsPerBot                     *int32  `json:"max_runs_per_bot"`
		MaxBackgroundRuns                 *int32  `json:"max_background_runs"`
	}
	rawFields, err := decodeStrictJSON(c.Request.Body(), &body)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	_, hasFallback := rawFields["fallback_model"]
	resp, err := h.settings.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{
		ExpectedRevision:                  body.ExpectedRevision,
		ContinueThreadsAfterRestart:       body.ContinueThreadsAfterRestart,
		GhostSuggestionsEnabled:           body.GhostSuggestionsEnabled,
		SuppressNotificationsWhileFocused: body.SuppressNotificationsWhileFocused,
		DefaultDeliveryMode:               body.DefaultDeliveryMode,
		NoiseReductionMode:                body.NoiseReductionMode,
		KeepAwake:                         body.KeepAwake,
		QuitHold:                          body.QuitHold,
		StripAgentCoauthors:               body.StripAgentCoauthors,
		FallbackModel:                     body.FallbackModel,
		DefaultPermissionMode:             body.DefaultPermissionMode,
		MaxGlobalRuns:                     body.MaxGlobalRuns,
		MaxRunsPerBot:                     body.MaxRunsPerBot,
		MaxBackgroundRuns:                 body.MaxBackgroundRuns,
	}, hasFallback)
	if err != nil {
		mw.WriteError(c, err)
		return
	}
	writeJSON(c, consts.StatusOK, resp)
}
