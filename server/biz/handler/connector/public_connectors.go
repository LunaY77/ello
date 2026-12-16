package connector

import (
	"context"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/connector"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListConnectors handles GET /v1/connectors.
func (h *Handler) ListConnectors(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req ListConnectorsRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit)
	if err != nil {
		h.writeError(c, err)
		return
	}
	res, err := h.manager.List(ctx, svc.ListFilter{
		Kind:        req.Kind,
		EnabledOnly: req.EnabledOnly,
		Cursor:      req.Cursor,
		Limit:       limit,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, res)
}

// CreateConnector handles POST /v1/connectors.
func (h *Handler) CreateConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req CreateConnectorRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"kind", "name", "mark", "enabled", "auto_start", "config",
		"app_secret", "secret_ref", "encrypt_key", "encrypt_key_ref",
	); err != nil {
		h.writeError(c, err)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	var tm *svc.TransportMode
	if req.TransportMode != nil {
		v := svc.TransportMode(strings.TrimSpace(*req.TransportMode))
		tm = &v
	}
	view, err := h.manager.Create(ctx, svc.CreateInput{
		Kind:          req.Kind,
		Name:          req.Name,
		Mark:          req.Mark,
		Enabled:       enabled,
		TransportMode: tm,
		Endpoint:      req.Endpoint,
		AppID:         req.AppID,
		SecretRef:     req.SecretRef,
		AppSecret:     req.AppSecret,
		EncryptKeyRef: req.EncryptKeyRef,
		EncryptKey:    req.EncryptKey,
		Config:        req.Config,
		DefaultBotID:  req.DefaultBotID,
		AutoStart:     req.AutoStart,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.Created(c, view)
}

// GetConnector handles GET /v1/connectors/:cid.
func (h *Handler) GetConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.manager.Get(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, view)
}

// UpdateConnector handles PATCH /v1/connectors/:cid with optimistic locking
// and explicit SQL NULL clearing for nullable columns.
func (h *Handler) UpdateConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req UpdateConnectorRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError,
		"expected_revision", "name", "mark", "enabled",
		"clear_secret", "clear_encrypt_key", "config",
		"app_secret", "secret_ref", "encrypt_key", "encrypt_key_ref",
	); err != nil {
		h.writeError(c, err)
		return
	}
	if !fields.Has("expected_revision") {
		h.writeError(c, errno.ValidationError.WithMessage("expected_revision is required."))
		return
	}

	in := svc.UpdateInput{
		ExpectedRevision: req.ExpectedRevision,
		HasName:          fields.Has("name"),
		Name:             req.Name,
		HasMark:          fields.Has("mark"),
		Mark:             req.Mark,
		HasEnabled:       fields.Has("enabled"),
		Enabled:          req.Enabled,
		HasTransportMode: fields.Has("transport_mode"),
		HasEndpoint:      fields.Has("endpoint"),
		Endpoint:         req.Endpoint,
		HasAppID:         fields.Has("app_id"),
		AppID:            req.AppID,
		SecretRef:        req.SecretRef,
		AppSecret:        req.AppSecret,
		ClearSecret:      req.ClearSecret,
		EncryptKeyRef:    req.EncryptKeyRef,
		EncryptKey:       req.EncryptKey,
		ClearEncryptKey:  req.ClearEncryptKey,
		HasConfig:        fields.Has("config"),
		Config:           req.Config,
		HasDefaultBotID:  fields.Has("default_bot_id"),
		DefaultBotID:     req.DefaultBotID,
	}
	if in.HasTransportMode && req.TransportMode != nil {
		v := svc.TransportMode(strings.TrimSpace(*req.TransportMode))
		in.TransportMode = &v
	}

	view, err := h.manager.Update(ctx, req.CID, in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, view)
}

// DeleteConnector handles DELETE /v1/connectors/:cid.
func (h *Handler) DeleteConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	if err := h.manager.Delete(ctx, req.CID); err != nil {
		h.writeError(c, err)
		return
	}
	pack.NoContent(c)
}

// StartConnector handles POST /v1/connectors/:cid/start.
func (h *Handler) StartConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.manager.Start(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, view)
}

// StopConnector handles POST /v1/connectors/:cid/stop.
func (h *Handler) StopConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.manager.Stop(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, view)
}

// ReconnectConnector handles POST /v1/connectors/:cid/reconnect.
func (h *Handler) ReconnectConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.manager.Reconnect(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, view)
}

// ProbeConnector handles POST /v1/connectors/:cid/probe.
func (h *Handler) ProbeConnector(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	res, err := h.manager.Probe(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, res)
}
