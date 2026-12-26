package agentbridge

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	bridgemodel "github.com/LunaY77/ello/server/biz/model/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalListBots handles GET /internal/v1/bots, returning read-only Bot
// directory metadata with zero secrets.
func (h *Handler) InternalListBots(ctx context.Context, c *app.RequestContext) {
	if _, ok := requireCallerScope(ctx, c); !ok {
		return
	}
	if h == nil || h.bots == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_DIRECTORY_UNAVAILABLE", "Bot directory service is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalListBotsRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	page, err := h.bots.List(ctx, botsvc.ListBotsOptions{
		FolderID: nonEmptyPtr(strings.TrimSpace(req.GetFolderId())),
		Cursor:   req.GetCursor(),
		Limit:    limit,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	items := make([]*bridgemodel.InternalBotSummary, 0, len(page.Items))
	for _, b := range page.Items {
		items = append(items, &bridgemodel.InternalBotSummary{
			Id:               b.ID,
			Name:             b.Name,
			Role:             b.Role,
			AvatarRef:        b.AvatarRef,
			DefaultHarnessId: b.DefaultHarnessID,
			DefaultModel:     b.DefaultModel,
			FolderId:         b.FolderID,
		})
	}
	pack.OK(c, &bridgemodel.InternalListBotsResponse{
		Items:      items,
		NextCursor: page.NextCursor,
		HasMore:    page.HasMore,
	})
}

// InternalWhoAmI handles GET /internal/v1/whoami, returning the authenticated
// caller Bot, active Session/worktree context, run/swarm IDs, live ELLO_URL,
// and bundled skill path.
func (h *Handler) InternalWhoAmI(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	botSummary := &bridgemodel.InternalWhoAmIBot{
		Id: scope.BotID,
	}
	if h != nil && h.bots != nil {
		bView, err := h.bots.Get(ctx, scope.BotID)
		if err != nil {
			WriteDomainError(c, err)
			return
		}
		botSummary.Name = bView.Name
		botSummary.Role = bView.Role
		botSummary.DefaultHarnessId = bView.DefaultHarnessID
		botSummary.DefaultModel = bView.DefaultModel
		botSummary.DefaultPermissionMode = bView.DefaultPermissionMode
	}

	sessSummary := &bridgemodel.InternalWhoAmISession{
		Id:        scope.SessionID,
		ProjectId: scope.ProjectID,
	}
	if h != nil && h.sessions != nil && scope.SessionID != "" {
		sView, err := h.sessions.GetSession(ctx, scope.SessionID)
		if err != nil {
			WriteDomainError(c, err)
			return
		}
		sessSummary.Kind = string(sView.SessionKind)
		sessSummary.Title = sView.Title
		sessSummary.ProjectId = sView.ProjectID
		sessSummary.WorktreeId = sView.WorktreeID
		sessSummary.Branch = sView.Branch
		sessSummary.WorktreePath = h.resolveWorktreePath(ctx, sView.WorktreeID)
	}

	var elloURL *string
	if h != nil && h.publicURLFn != nil {
		if u := strings.TrimSpace(h.publicURLFn()); u != "" {
			elloURL = &u
		}
	}
	var skillPath *string
	if h != nil && h.bundledSkillPath != "" {
		p := h.bundledSkillPath
		skillPath = &p
	}

	pack.OK(c, &bridgemodel.InternalWhoAmIResponse{
		Bot:              botSummary,
		Session:          sessSummary,
		RunId:            scope.RunID,
		SwarmId:          scope.SwarmID,
		DispatchId:       scope.DispatchID,
		ElloUrl:          elloURL,
		BundledSkillPath: skillPath,
	})
}

// InternalGetSession handles GET /internal/v1/session, returning a complete
// read-only summary of the caller's active session including worktree/branch,
// active run status, pending inbox/ask counts, and associated work items count.
func (h *Handler) InternalGetSession(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.sessions == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "SESSION_INTROSPECT_UNAVAILABLE", "Session service is not configured on internal bridge.", true, nil)
		return
	}
	sView, err := h.sessions.GetSession(ctx, scope.SessionID)
	if err != nil {
		WriteDomainError(c, err)
		return
	}

	var activeRun *bridgemodel.InternalSessionActiveRun
	if sView.ActiveRun != nil {
		activeRun = &bridgemodel.InternalSessionActiveRun{
			Id:        sView.ActiveRun.ID,
			Status:    string(sView.ActiveRun.Status),
			StartedAt: sView.ActiveRun.StartedAt,
		}
	}

	pendingInbox, pendingAsk, err := h.countSessionPendingInbox(ctx, scope.BotID, scope.SessionID)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	var workItemCount int32
	if h.items != nil {
		cnt, wErr := h.items.CountSessionItems(ctx, scope.SessionID)
		if wErr != nil {
			WriteDomainError(c, wErr)
			return
		}
		workItemCount = int32(cnt)
	}

	pack.OK(c, &bridgemodel.InternalSessionSummaryResponse{
		Id:                sView.ID,
		SessionKind:       string(sView.SessionKind),
		BotId:             sView.BotID,
		BotName:           sView.BotName,
		Title:             sView.Title,
		HarnessId:         sView.HarnessID,
		ProjectId:         sView.ProjectID,
		WorktreeId:        sView.WorktreeID,
		WorktreePath:      h.resolveWorktreePath(ctx, sView.WorktreeID),
		Branch:            sView.Branch,
		ActiveRun:         activeRun,
		QueuedCount:       sView.QueuedCount,
		PendingInboxCount: pendingInbox,
		PendingAskCount:   pendingAsk,
		WorkItemCount:     workItemCount,
		LatestSeq:         sView.LatestSeq,
		UnreadCount:       sView.UnreadCount,
		CreatedAt:         sView.CreatedAt,
		UpdatedAt:         sView.UpdatedAt,
	})
}

func (h *Handler) countSessionPendingInbox(ctx context.Context, botID, sessionID string) (pendingAll, pendingAsk int32, err error) {
	if h == nil || h.inbox == nil {
		return 0, 0, nil
	}
	st := inbox.StatePending
	sid := nonEmptyPtr(sessionID)
	bid := botID
	page, err := h.inbox.ListItems(ctx, inbox.ListOptions{
		State:     &st,
		BotID:     &bid,
		SessionID: sid,
		Limit:     200,
	})
	if err != nil {
		return 0, 0, err
	}
	for _, it := range page.Items {
		pendingAll++
		if it.Kind == inbox.KindChoice {
			pendingAsk++
		}
	}
	return pendingAll, pendingAsk, nil
}

func (h *Handler) resolveWorktreePath(ctx context.Context, worktreeID *string) *string {
	if h == nil || h.worktreePathFn == nil || worktreeID == nil || strings.TrimSpace(*worktreeID) == "" {
		return nil
	}
	p, err := h.worktreePathFn(ctx, strings.TrimSpace(*worktreeID))
	if err != nil || strings.TrimSpace(p) == "" {
		return nil
	}
	clean := strings.TrimSpace(p)
	return &clean
}

type botOfferStorePort interface {
	GetBotOffer(ctx context.Context, offerID, callerSessionID, callerBotID string) (*sessionsvc.BotOfferStatusView, error)
	ListBotOffers(ctx context.Context, sessionID, filterStatus string, limit int) ([]sessionsvc.BotOfferStatusView, error)
}

func botOfferStatusViewToProto(v *sessionsvc.BotOfferStatusView) *bridgemodel.InternalBotOfferStatusResponse {
	p := v.Proposal
	inbID := v.InboxItemID
	if inbID == "" {
		inbID = v.OfferID
	}
	return &bridgemodel.InternalBotOfferStatusResponse{
		OfferId:         v.OfferID,
		InboxItemId:     &inbID,
		SessionId:       v.SessionID,
		ProposerBotId:   v.ProposerBotID,
		ProposerBotName: v.ProposerBotName,
		Status:          v.Status,
		Proposal: &bridgemodel.InternalBotCreateOfferProposal{
			Name:                  p.Name,
			Role:                  p.Role,
			AvatarRef:             p.AvatarRef,
			InitialSoul:           p.InitialSoul,
			DefaultHarnessId:      string(p.DefaultHarnessID),
			DefaultModel:          p.DefaultModel,
			DefaultEffort:         p.DefaultEffort,
			DefaultFast:           p.DefaultFast,
			DefaultPermissionMode: p.DefaultPermissionMode,
			ProjectIds:            p.ProjectIDs,
			ConnectorIds:          p.ConnectorIDs,
		},
		CreatedBotId:   v.CreatedBotID,
		CreatedBotName: v.CreatedBotName,
		OfferedAt:      v.OfferedAt,
		ResolvedAt:     v.ResolvedAt,
		RawStatus:      v.RawStatus,
	}
}

// InternalGetBotOffer handles GET /internal/v1/bots/offers/:offer_id.
// Reads authoritatively from SQLite inbox_items (kind="bot_offer"), restricting
// visibility strictly to the proposing Bot or same-session callers.
func (h *Handler) InternalGetBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || (h.sessions == nil && h.botOffers == nil) {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_OFFER_PORT_UNAVAILABLE", "Session service is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalGetBotOfferRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	offerID := strings.TrimSpace(req.GetOfferId())
	if offerID == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("offer_id must not be empty."))
		return
	}

	if store, ok := h.botOffers.(botOfferStorePort); ok && store != nil {
		view, err := store.GetBotOffer(ctx, offerID, scope.SessionID, scope.BotID)
		if err == nil && view != nil {
			pack.OK(c, botOfferStatusViewToProto(view))
			return
		}
		if err != nil {
			WriteDomainError(c, err)
			return
		}
	}
	if store, ok := h.sessions.(botOfferStorePort); ok && store != nil {
		view, err := store.GetBotOffer(ctx, offerID, scope.SessionID, scope.BotID)
		if err == nil && view != nil {
			pack.OK(c, botOfferStatusViewToProto(view))
			return
		}
		if err != nil {
			WriteDomainError(c, err)
			return
		}
	}

	WriteDomainError(c, errno.ResourceNotFound.WithMessage(
		fmt.Sprintf("Bot offer %q was not found in caller scope.", offerID),
	))
}

// InternalListBotOffers handles GET /internal/v1/bots/offers, listing inline
// Bot creation offers proposed in the caller's session ordered newest-first
// from SQLite inbox_items.
func (h *Handler) InternalListBotOffers(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || (h.sessions == nil && h.botOffers == nil) {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_OFFER_PORT_UNAVAILABLE", "Session service is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalListBotOffersRequest
	if err := pack.Bind(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	limit, err := boundedInt("limit", req.Limit, 50, 1, 200)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	filterStatus := strings.ToLower(strings.TrimSpace(req.GetStatus()))
	switch filterStatus {
	case "accepted", "approved", "resolved":
		filterStatus = "created"
	case "ignored":
		filterStatus = "dismissed"
	}
	switch filterStatus {
	case "", "all", "pending", "created", "rejected", "dismissed", "cancelled", "expired", "superseded":
	default:
		WriteDomainError(c, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid offer status filter %q (allowed: pending, created, resolved, rejected, dismissed, ignored, cancelled, expired, superseded, all).", req.GetStatus()),
		))
		return
	}

	var store botOfferStorePort
	if s, ok := h.botOffers.(botOfferStorePort); ok && s != nil {
		store = s
	} else if s, ok := h.sessions.(botOfferStorePort); ok && s != nil {
		store = s
	}
	if store == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_OFFER_PORT_UNAVAILABLE", "Bot offer query port is not configured.", true, nil)
		return
	}
	views, err := store.ListBotOffers(ctx, scope.SessionID, filterStatus, limit)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	items := make([]*bridgemodel.InternalBotOfferStatusResponse, 0, len(views))
	for i := range views {
		items = append(items, botOfferStatusViewToProto(&views[i]))
	}
	pack.OK(c, &bridgemodel.InternalListBotOffersResponse{
		Ok:    true,
		Items: items,
	})
}

// InternalCancelBotOffer handles POST /internal/v1/bots/offers/:offer_id/cancel.
func (h *Handler) InternalCancelBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	type botOfferCanceller interface {
		CancelBotOffer(ctx context.Context, sessionID, offerID, callerBotID, reason string) (*sessionsvc.ResolveBotOfferResponse, error)
	}
	canceller, ok := h.botOffers.(botOfferCanceller)
	if !ok || canceller == nil {
		WriteInternalError(c, http.StatusServiceUnavailable, "BOT_OFFER_PORT_UNAVAILABLE", "Bot offer cancellation is not configured on internal bridge.", true, nil)
		return
	}
	var req bridgemodel.InternalCancelBotOfferRequest
	if _, err := pack.BindOptional(c, &req); err != nil {
		WriteDomainError(c, err)
		return
	}
	offerID := strings.TrimSpace(req.GetOfferId())
	if offerID == "" {
		WriteDomainError(c, errno.ValidationError.WithMessage("offer_id must not be empty."))
		return
	}
	reason := ""
	if req.Reason != nil {
		reason = strings.TrimSpace(*req.Reason)
	}
	if _, err := canceller.CancelBotOffer(ctx, scope.SessionID, offerID, scope.BotID, reason); err != nil {
		WriteDomainError(c, err)
		return
	}
	if store, ok := h.botOffers.(botOfferStorePort); ok && store != nil {
		if view, err := store.GetBotOffer(ctx, offerID, scope.SessionID, scope.BotID); err == nil && view != nil {
			pack.OK(c, botOfferStatusViewToProto(view))
			return
		}
	}
	inbID := offerID
	pack.OK(c, &bridgemodel.InternalBotOfferStatusResponse{
		OfferId:       offerID,
		InboxItemId:   &inbID,
		SessionId:     scope.SessionID,
		ProposerBotId: scope.BotID,
		Status:        "cancelled",
	})
}
