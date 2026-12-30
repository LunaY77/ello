package connector

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	connmodel "github.com/LunaY77/ello/server/biz/model/public/connector"
	"github.com/LunaY77/ello/server/biz/pack"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	conngh "github.com/LunaY77/ello/server/biz/service/connector/github"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListConnectorWhitelist handles GET /v1/connectors/:cid/whitelist.
func (h *Handler) ListConnectorWhitelist(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req connmodel.ListConnectorWhitelistRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	items, err := h.manager.ListWhitelist(ctx, req.GetCid())
	if err != nil {
		h.writeError(c, err)
		return
	}
	out := make([]*connmodel.ConnectorWhitelistMemberView, 0, len(items))
	for _, it := range items {
		out = append(out, &connmodel.ConnectorWhitelistMemberView{
			ConnectorId: it.ConnectorID,
			PeerId:      it.PeerID,
			PeerKind:    string(it.PeerKind),
			DisplayName: it.DisplayName,
			Note:        it.Note,
			CreatedAt:   it.CreatedAt,
		})
	}
	pack.OK(c, &connmodel.ConnectorWhitelistListResponse{Items: out})
}

// UpsertConnectorWhitelistMember handles POST /v1/connectors/:cid/whitelist.
func (h *Handler) UpsertConnectorWhitelistMember(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.UpsertConnectorWhitelistRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "peer_id", "peer_kind", "display_name", "note"); err != nil {
		h.writeError(c, err)
		return
	}
	view, err := h.manager.UpsertWhitelistMember(ctx, req.GetCid(), conncore.WhitelistMemberInput{
		PeerID:      req.GetPeerId(),
		PeerKind:    conncore.PeerKind(strings.TrimSpace(req.GetPeerKind())),
		DisplayName: req.GetDisplayName(),
		Note:        req.GetNote(),
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.Created(c, view)
}

// RemoveConnectorWhitelistMember handles DELETE /v1/connectors/:cid/whitelist/:peer_id.
func (h *Handler) RemoveConnectorWhitelistMember(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.RemoveConnectorWhitelistRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	if err := h.manager.RemoveWhitelistMember(ctx, req.GetCid(), req.GetPeerId()); err != nil {
		h.writeError(c, err)
		return
	}
	pack.NoContent(c)
}

// ListConnectorBotACL handles GET /v1/connectors/:cid/bot-acl.
func (h *Handler) ListConnectorBotACL(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req connmodel.ListConnectorBotACLRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	items, err := h.manager.ListBotACL(ctx, req.GetCid())
	if err != nil {
		h.writeError(c, err)
		return
	}
	out := make([]*connmodel.ConnectorBotACLEntryView, 0, len(items))
	for _, it := range items {
		out = append(out, &connmodel.ConnectorBotACLEntryView{
			ConnectorId: it.ConnectorID,
			BotId:       it.BotID,
		})
	}
	pack.OK(c, &connmodel.ConnectorBotACLListResponse{Items: out})
}

// GrantConnectorBotACLPost handles POST /v1/connectors/:cid/bot-acl.
func (h *Handler) GrantConnectorBotACLPost(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.GrantConnectorBotACLRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "bot_id"); err != nil {
		h.writeError(c, err)
		return
	}
	entry, err := h.manager.GrantBotACL(ctx, req.GetCid(), req.GetBotId())
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.Created(c, entry)
}

// GrantConnectorBotACLPut handles idempotent PUT /v1/connectors/:cid/bot-acl/:bot_id.
func (h *Handler) GrantConnectorBotACLPut(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.PutConnectorBotACLRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	entry, err := h.manager.GrantBotACL(ctx, req.GetCid(), req.GetBotId())
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, entry)
}

// RevokeConnectorBotACL handles DELETE /v1/connectors/:cid/bot-acl/:bot_id.
func (h *Handler) RevokeConnectorBotACL(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.RevokeConnectorBotACLRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	if err := h.manager.RevokeBotACL(ctx, req.GetCid(), req.GetBotId()); err != nil {
		h.writeError(c, err)
		return
	}
	pack.NoContent(c)
}

// GetConnectorGitHubStatus handles GET /v1/connectors/:cid/github/status.
func (h *Handler) GetConnectorGitHubStatus(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req connmodel.GetConnectorGitHubStatusRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	cid := req.GetCid()
	view, err := h.manager.Get(ctx, cid)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if view.Kind != conngh.KindGitHub {
		h.writeError(c, errno.InvalidRequest.WithMessage(fmt.Sprintf("Connector %q is not a github connector.", cid)))
		return
	}
	ghAdapter, cleanup, err := h.resolveGitHubAdapter(ctx, cid)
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
	if status.OK && status.AuthMode == conngh.GitHubAuthCLI {
		_ = h.manager.SyncGitHubCLIConnected(ctx, &cid)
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
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.ReceiveGitHubWebhookRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	cid := req.GetCid()
	view, err := h.manager.Get(ctx, cid)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if view.Kind != conngh.KindGitHub {
		h.writeError(c, errno.InvalidRequest.WithMessage(fmt.Sprintf("Connector %q is not a github connector.", cid)))
		return
	}
	whitelist, err := h.manager.ListWhitelist(ctx, cid)
	if err != nil {
		h.writeError(c, err)
		return
	}
	peerIDs := make([]string, len(whitelist))
	for i, w := range whitelist {
		peerIDs[i] = w.PeerID
	}

	ghAdapter, cleanup, err := h.resolveGitHubAdapter(ctx, cid)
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
	pack.OK(c, &connmodel.GitHubWebhookResponse{
		Accepted:     res.Accepted,
		Duplicate:    res.Duplicate,
		DeliveryId:   res.DeliveryID,
		GithubEvent:  res.GitHubEvent,
		EmittedCount: int32(res.EmittedCount),
	})
}

func (h *Handler) resolveGitHubAdapter(ctx context.Context, cid string) (*conngh.Adapter, func(), error) {
	if running := h.manager.GetAdapter(cid); running != nil {
		if gh, ok := running.(*conngh.Adapter); ok {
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
	gh, ok := adapter.(*conngh.Adapter)
	if !ok {
		_ = adapter.Disconnect(context.WithoutCancel(ctx))
		return nil, func() {}, errno.InvalidRequest.WithMessage("Registered github adapter does not support GitHub diagnostics or webhooks.")
	}
	return gh, func() { _ = adapter.Disconnect(context.WithoutCancel(ctx)) }, nil
}

// GetGitHubPolicy handles GET /v1/connectors/github/policy.
func (h *Handler) GetGitHubPolicy(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	var req connmodel.GetGitHubPolicyRequest
	if err := pack.Bind(c, &req); err != nil {
		h.writeError(c, err)
		return
	}
	policy, err := h.manager.GetGitHubPolicy(ctx)
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, toGitHubAccessPolicyView(policy))
}

// UpdateGitHubPolicy handles PUT /v1/connectors/github/policy.
func (h *Handler) UpdateGitHubPolicy(ctx context.Context, c *app.RequestContext) {
	if h.manager == nil {
		h.writeError(c, errno.ServiceUnavailable.WithMessage("Connector manager is not configured."))
		return
	}
	if h.checkDraining() {
		h.writeError(c, errno.ServiceUnavailable)
		return
	}
	var req connmodel.UpdateGitHubPolicyRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if err := rejectNullFields(fields, errno.ValidationError, "mode"); err != nil {
		h.writeError(c, err)
		return
	}
	policy, err := h.manager.UpdateGitHubPolicy(ctx, req.GetMode(), req.GetAllowedBotIds())
	if err != nil {
		h.writeError(c, err)
		return
	}
	pack.OK(c, toGitHubAccessPolicyView(policy))
}

// ListConnectorAuditLogs handles GET /v1/connectors/audit-logs.
// RoleAgentRun callers are strictly confined to GitHub audit entries belonging
// to their own authenticated Bot ID.
func (h *Handler) ListConnectorAuditLogs(ctx context.Context, c *app.RequestContext) {
	pack.RunJSON(ctx, c, func(ctx context.Context, c *app.RequestContext, req *connmodel.ListConnectorAuditLogsRequest) (*connmodel.ConnectorAuditLogListResponse, error) {
		filter := conncore.AuditLogFilter{
			Kind:        strings.TrimSpace(req.GetKind()),
			ConnectorID: strings.TrimSpace(req.GetCid()),
			BotID:       strings.TrimSpace(req.GetBotId()),
			Outcome:     strings.TrimSpace(req.GetOutcome()),
			Cursor:      req.GetCursor(),
			Limit:       int32OrDefault(req.Limit, defaultConnectorLimit),
		}
		scope, _, err := callerPublicConnectorAgentScope(ctx, c)
		if err != nil {
			return nil, h.sanitizeError(err)
		}
		if scope != nil {
			if filter.Kind != "" && !strings.EqualFold(filter.Kind, conngh.KindGitHub) {
				return nil, errno.AuthForbidden.WithMessage("Agent run callers may only query github connector audit logs.")
			}
			if filter.BotID != "" && filter.BotID != scope.BotID {
				return nil, errno.AuthForbidden.WithMessage("Agent run callers may only query audit logs for their own Bot.")
			}
			filter.Kind = conngh.KindGitHub
			filter.BotID = scope.BotID
		}
		page, err := h.listConnectorAuditLogs(ctx, filter)
		if err != nil {
			return nil, h.sanitizeError(err)
		}
		items := make([]*connmodel.ConnectorAuditLogView, 0, len(page.Items))
		for _, it := range page.Items {
			items = append(items, &connmodel.ConnectorAuditLogView{
				Id:            it.ID,
				ConnectorId:   it.ConnectorID,
				ConnectorKind: it.ConnectorKind,
				BotId:         it.BotID,
				BotName:       it.BotName,
				SessionId:     it.SessionID,
				RunId:         it.RunID,
				Operation:     it.Operation,
				TargetRef:     it.TargetRef,
				Outcome:       it.Outcome,
				Detail:        it.Detail,
				CreatedAt:     it.CreatedAt,
			})
		}
		return &connmodel.ConnectorAuditLogListResponse{
			Items:      items,
			NextCursor: page.NextCursor,
			HasMore:    page.HasMore,
		}, nil
	})
}

func toGitHubAccessPolicyView(p *conncore.GitHubAccessPolicy) *connmodel.GitHubAccessPolicyView {
	allowed := p.AllowedBotIDs
	if allowed == nil {
		allowed = []string{}
	}
	return &connmodel.GitHubAccessPolicyView{
		ConnectorId:   p.ConnectorID,
		Mode:          p.Mode,
		AllowedBotIds: allowed,
		Revision:      p.Revision,
		UpdatedAt:     p.UpdatedAt,
	}
}
