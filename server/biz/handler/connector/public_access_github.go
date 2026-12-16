package connector

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/connector"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListWhitelist handles GET /v1/connectors/:cid/whitelist.
func (h *Handler) ListWhitelist(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	items, err := h.manager.ListWhitelist(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, WhitelistListResponse{Items: items})
}

// UpsertWhitelistMember handles POST /v1/connectors/:cid/whitelist.
func (h *Handler) UpsertWhitelistMember(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req UpsertWhitelistRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "peer_id", "peer_kind", "display_name", "note"); err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.manager.UpsertWhitelistMember(ctx, req.CID, svc.WhitelistMemberInput{
		PeerID:      req.PeerID,
		PeerKind:    svc.PeerKind(strings.TrimSpace(req.PeerKind)),
		DisplayName: req.DisplayName,
		Note:        req.Note,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.Created(c, view)
}

// RemoveWhitelistMember handles DELETE /v1/connectors/:cid/whitelist/:peer_id.
func (h *Handler) RemoveWhitelistMember(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req WhitelistPeerPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	if err := h.manager.RemoveWhitelistMember(ctx, req.CID, req.PeerID); err != nil {
		h.writeError(c, err)
		return
	}
	pack.NoContent(c)
}

// ListBotACL handles GET /v1/connectors/:cid/bot-acl.
func (h *Handler) ListBotACL(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req IDPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	items, err := h.manager.ListBotACL(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, BotACLListResponse{Items: items})
}

// GrantBotACLPost handles POST /v1/connectors/:cid/bot-acl.
func (h *Handler) GrantBotACLPost(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req GrantBotACLRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "bot_id"); err != nil {
		h.writeError(c, err)
		return
	}
	entry, err := h.manager.GrantBotACL(ctx, req.CID, req.BotID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.Created(c, entry)
}

// GrantBotACLPut handles idempotent PUT /v1/connectors/:cid/bot-acl/:bot_id.
func (h *Handler) GrantBotACLPut(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req BotACLPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	entry, err := h.manager.GrantBotACL(ctx, req.CID, req.BotID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, entry)
}

// RevokeBotACL handles DELETE /v1/connectors/:cid/bot-acl/:bot_id.
func (h *Handler) RevokeBotACL(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServerDraining)
		return
	}
	var req BotACLPathRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	if err := h.manager.RevokeBotACL(ctx, req.CID, req.BotID); err != nil {
		h.writeError(c, err)
		return
	}
	pack.NoContent(c)
}

// GetGitHubStatus handles GET /v1/connectors/:cid/github/status.
func (h *Handler) GetGitHubStatus(ctx context.Context, c *app.RequestContext) {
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
	if view.Kind != svc.KindGitHub {
		h.writeError(c, errno.InvalidRequest.WithMessage(fmt.Sprintf("Connector %q is not a github connector.", req.CID)))
		return
	}
	ghAdapter, cleanup, err := h.resolveGitHubAdapter(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	defer cleanup()

	status, err := ghAdapter.BuildStatusView(ctx, false)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if status.Error != nil && *status.Error != "" {
		safe := h.redactText(*status.Error)
		status.Error = &safe
	}
	pack.OK(c, status)
}

// ReceiveGitHubWebhook handles POST /v1/connectors/:cid/webhooks/github using
// independent HMAC-SHA256 verification and X-GitHub-Delivery deduplication.
func (h *Handler) ReceiveGitHubWebhook(ctx context.Context, c *app.RequestContext) {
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
	view, err := h.manager.Get(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if view.Kind != svc.KindGitHub {
		h.writeError(c, errno.InvalidRequest.WithMessage(fmt.Sprintf("Connector %q is not a github connector.", req.CID)))
		return
	}
	whitelist, err := h.manager.ListWhitelist(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	peerIDs := make([]string, len(whitelist))
	for i, w := range whitelist {
		peerIDs[i] = w.PeerID
	}

	ghAdapter, cleanup, err := h.resolveGitHubAdapter(ctx, req.CID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	defer cleanup()

	ghEvent := string(c.Request.Header.Peek("X-GitHub-Event"))
	deliveryID := string(c.Request.Header.Peek("X-GitHub-Delivery"))
	sig256 := string(c.Request.Header.Peek("X-Hub-Signature-256"))

	res, err := ghAdapter.HandleWebhook(ctx, c.Request.Body(), ghEvent, deliveryID, sig256, peerIDs)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, GitHubWebhookResponse{
		Accepted:     res.Accepted,
		Duplicate:    res.Duplicate,
		DeliveryID:   res.DeliveryID,
		GitHubEvent:  res.GitHubEvent,
		EmittedCount: res.EmittedCount,
	})
}

func (h *Handler) resolveGitHubAdapter(ctx context.Context, cid string) (*svc.GitHubAdapter, func(), error) {
	if running := h.manager.GetAdapter(cid); running != nil {
		if gh, ok := running.(*svc.GitHubAdapter); ok {
			return gh, func() {}, nil
		}
		return nil, func() {}, errno.InvalidRequest.WithMessage("Registered github adapter does not support GitHub diagnostics or webhooks.")
	}
	cfg, err := h.manager.GetAdapterConfig(ctx, cid)
	if err != nil {
		return nil, func() {}, err
	}
	adapter, err := h.manager.Adapters().Create(cfg, h.manager.Secrets())
	if err != nil {
		return nil, func() {}, err
	}
	gh, ok := adapter.(*svc.GitHubAdapter)
	if !ok {
		_ = adapter.Disconnect(context.WithoutCancel(ctx))
		return nil, func() {}, errno.InvalidRequest.WithMessage("Registered github adapter does not support GitHub diagnostics or webhooks.")
	}
	return gh, func() { _ = adapter.Disconnect(context.WithoutCancel(ctx)) }, nil
}
