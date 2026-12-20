package agentbridge

import (
	"context"
	"encoding/json"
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

const systemNoticeRecordKind = "system.notice"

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

// NoticeRecordEnvelope decodes the JSON payload of a session system.notice record.
type NoticeRecordEnvelope struct {
	Code     string          `json:"code"`
	Text     string          `json:"text"`
	Metadata json.RawMessage `json:"metadata"`
}

// OfferNoticeMeta decodes the metadata of a bot.create_offer notice record.
type OfferNoticeMeta struct {
	OfferID         string                            `json:"offer_id"`
	ProposerBotID   string                            `json:"proposer_bot_id"`
	ProposerBotName string                            `json:"proposer_bot_name"`
	Proposal        sessionsvc.BotCreateOfferProposal `json:"proposal"`
	Status          string                            `json:"status"`
	CreatedBotID    *string                           `json:"created_bot_id"`
	OfferedAt       string                            `json:"offered_at"`
}

// OfferResolvedNoticeMeta decodes the metadata of a bot.create_offer.resolved
// notice record.
type OfferResolvedNoticeMeta struct {
	OfferID        string  `json:"offer_id"`
	Status         string  `json:"status"`
	CreatedBotID   *string `json:"created_bot_id"`
	CreatedBotName *string `json:"created_bot_name"`
	ResolvedAt     string  `json:"resolved_at"`
}

// InternalGetBotOffer handles GET /internal/v1/bots/offers/:offer_id.
// Visibility is restricted strictly to the proposing Bot or callers executing
// inside the same session where the offer card was emitted.
func (h *Handler) InternalGetBotOffer(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.sessions == nil {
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

	// 1. Check the caller's active session first (same-session authorization).
	if scope.SessionID != "" {
		resp, found, err := h.scanSessionForOffer(ctx, scope.SessionID, offerID, "")
		if err != nil {
			WriteDomainError(c, err)
			return
		}
		if found {
			pack.OK(c, resp)
			return
		}
	}

	// 2. Fallback: scan other sessions owned by the same Bot, accepting only
	// offers originally proposed by scope.BotID.
	includeHome := true
	sessPage, err := h.sessions.ListSessions(ctx, sessionsvc.ListRequest{
		BotID:            scope.BotID,
		IncludeHome:      &includeHome,
		IncludeEphemeral: true,
		IncludeArchived:  true,
		Limit:            100,
	})
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	for _, s := range sessPage.Items {
		if s.ID == scope.SessionID {
			continue
		}
		resp, found, scanErr := h.scanSessionForOffer(ctx, s.ID, offerID, scope.BotID)
		if scanErr != nil {
			WriteDomainError(c, scanErr)
			return
		}
		if found {
			pack.OK(c, resp)
			return
		}
	}

	WriteDomainError(c, errno.ResourceNotFound.WithMessage(
		fmt.Sprintf("Bot offer %q was not found in caller scope.", offerID),
	))
}

func (h *Handler) scanSessionForOffer(
	ctx context.Context,
	sessionID, offerID, requireProposerBotID string,
) (*bridgemodel.InternalBotOfferStatusResponse, bool, error) {
	var (
		offerMeta    *OfferNoticeMeta
		resolvedMeta *OfferResolvedNoticeMeta
		cursor       string
	)
	for range 20 {
		page, err := h.sessions.ListRecords(ctx, sessionID, sessionsvc.RecordsRequest{
			Branch: sessionsvc.RecordBranchAll,
			Cursor: cursor,
			Limit:  200,
		})
		if err != nil {
			return nil, false, err
		}
		for _, rec := range page.Items {
			if string(rec.Kind) != systemNoticeRecordKind || len(rec.Data) == 0 {
				continue
			}
			var env NoticeRecordEnvelope
			if uErr := json.Unmarshal(rec.Data, &env); uErr != nil {
				continue
			}
			switch env.Code {
			case sessionsvc.BotCreateOfferCode:
				var m OfferNoticeMeta
				if json.Unmarshal(env.Metadata, &m) == nil && m.OfferID == offerID {
					cp := m
					offerMeta = &cp
				}
			case sessionsvc.BotCreateOfferResolvedCode:
				var rm OfferResolvedNoticeMeta
				if json.Unmarshal(env.Metadata, &rm) == nil && rm.OfferID == offerID {
					cp := rm
					resolvedMeta = &cp
				}
			}
		}
		if !page.HasMore || page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	if offerMeta == nil {
		return nil, false, nil
	}
	if requireProposerBotID != "" && offerMeta.ProposerBotID != requireProposerBotID {
		return nil, false, nil
	}

	rawStatusVal := offerMeta.Status
	createdBotID := offerMeta.CreatedBotID
	var (
		createdBotName *string
		resolvedAt     *string
	)
	if resolvedMeta != nil {
		if strings.TrimSpace(resolvedMeta.Status) != "" {
			rawStatusVal = resolvedMeta.Status
		}
		if resolvedMeta.CreatedBotID != nil {
			createdBotID = resolvedMeta.CreatedBotID
		}
		if resolvedMeta.CreatedBotName != nil {
			createdBotName = resolvedMeta.CreatedBotName
		}
		if strings.TrimSpace(resolvedMeta.ResolvedAt) != "" {
			ra := resolvedMeta.ResolvedAt
			resolvedAt = &ra
		}
	}
	if createdBotID != nil && *createdBotID != "" && createdBotName == nil && h.bots != nil {
		if bView, bErr := h.bots.Get(ctx, *createdBotID); bErr == nil && bView != nil {
			name := bView.Name
			createdBotName = &name
		}
	}

	status, rawStatus := normalizeInternalOfferStatus(rawStatusVal)
	return h.buildInternalOfferStatusView(sessionID, offerMeta, status, rawStatus, createdBotID, createdBotName, resolvedAt), true, nil
}

func normalizeInternalOfferStatus(raw string) (canonical string, rawAlias *string) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	switch clean {
	case "", "pending":
		return "pending", nil
	case "accepted":
		alias := "accepted"
		return "created", &alias
	case "created":
		return "created", nil
	case "dismissed":
		return "dismissed", nil
	case "cancelled", "canceled":
		return "cancelled", nil
	default:
		return clean, nil
	}
}

func (h *Handler) buildInternalOfferStatusView(
	sessionID string,
	offerMeta *OfferNoticeMeta,
	status string,
	rawStatus *string,
	createdBotID, createdBotName, resolvedAt *string,
) *bridgemodel.InternalBotOfferStatusResponse {
	p := offerMeta.Proposal
	return &bridgemodel.InternalBotOfferStatusResponse{
		OfferId:         offerMeta.OfferID,
		SessionId:       sessionID,
		ProposerBotId:   offerMeta.ProposerBotID,
		ProposerBotName: offerMeta.ProposerBotName,
		Status:          status,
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
			ToolsConfig: &bridgemodel.InternalBotOfferToolsConfig{
				Web:      p.ToolsConfig.Web,
				Browser:  p.ToolsConfig.Browser,
				Terminal: p.ToolsConfig.Terminal,
			},
			ConnectorIds: p.ConnectorIDs,
		},
		CreatedBotId:   createdBotID,
		CreatedBotName: createdBotName,
		OfferedAt:      offerMeta.OfferedAt,
		ResolvedAt:     resolvedAt,
		RawStatus:      rawStatus,
	}
}

// InternalListBotOffers handles GET /internal/v1/bots/offers, listing inline
// Bot creation offers proposed in the caller's session ordered newest-first.
func (h *Handler) InternalListBotOffers(ctx context.Context, c *app.RequestContext) {
	scope, ok := requireCallerScope(ctx, c)
	if !ok {
		return
	}
	if h == nil || h.sessions == nil {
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
	if filterStatus == "accepted" {
		filterStatus = "created"
	}
	if filterStatus != "" && filterStatus != "all" &&
		filterStatus != "pending" && filterStatus != "created" &&
		filterStatus != "dismissed" && filterStatus != "cancelled" {
		WriteDomainError(c, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid offer status filter %q (allowed: pending, created, dismissed, cancelled, all).", req.GetStatus()),
		))
		return
	}

	items, err := h.listSessionOffers(ctx, scope.SessionID, filterStatus, limit)
	if err != nil {
		WriteDomainError(c, err)
		return
	}
	pack.OK(c, &bridgemodel.InternalListBotOffersResponse{
		Ok:    true,
		Items: items,
	})
}

func (h *Handler) listSessionOffers(
	ctx context.Context,
	sessionID, filterStatus string,
	limit int,
) ([]*bridgemodel.InternalBotOfferStatusResponse, error) {
	if strings.TrimSpace(sessionID) == "" {
		return []*bridgemodel.InternalBotOfferStatusResponse{}, nil
	}
	order := make([]string, 0)
	offersByID := make(map[string]*OfferNoticeMeta)
	resolvedByID := make(map[string]*OfferResolvedNoticeMeta)
	cursor := ""
	for range 20 {
		page, err := h.sessions.ListRecords(ctx, sessionID, sessionsvc.RecordsRequest{
			Branch: sessionsvc.RecordBranchAll,
			Cursor: cursor,
			Limit:  200,
		})
		if err != nil {
			return nil, err
		}
		for _, rec := range page.Items {
			if string(rec.Kind) != systemNoticeRecordKind || len(rec.Data) == 0 {
				continue
			}
			var env NoticeRecordEnvelope
			if uErr := json.Unmarshal(rec.Data, &env); uErr != nil {
				continue
			}
			switch env.Code {
			case sessionsvc.BotCreateOfferCode:
				var m OfferNoticeMeta
				if json.Unmarshal(env.Metadata, &m) == nil && m.OfferID != "" {
					cp := m
					if _, exists := offersByID[m.OfferID]; !exists {
						order = append(order, m.OfferID)
					}
					offersByID[m.OfferID] = &cp
				}
			case sessionsvc.BotCreateOfferResolvedCode:
				var rm OfferResolvedNoticeMeta
				if json.Unmarshal(env.Metadata, &rm) == nil && rm.OfferID != "" {
					cp := rm
					resolvedByID[rm.OfferID] = &cp
				}
			}
		}
		if !page.HasMore || page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}

	out := make([]*bridgemodel.InternalBotOfferStatusResponse, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		oid := order[i]
		om := offersByID[oid]
		rm := resolvedByID[oid]
		rawStatusVal := om.Status
		createdBotID := om.CreatedBotID
		var createdBotName, resolvedAt *string
		if rm != nil {
			if strings.TrimSpace(rm.Status) != "" {
				rawStatusVal = rm.Status
			}
			if rm.CreatedBotID != nil {
				createdBotID = rm.CreatedBotID
			}
			if rm.CreatedBotName != nil {
				createdBotName = rm.CreatedBotName
			}
			if strings.TrimSpace(rm.ResolvedAt) != "" {
				ra := rm.ResolvedAt
				resolvedAt = &ra
			}
		}
		if createdBotID != nil && *createdBotID != "" && createdBotName == nil && h.bots != nil {
			if bView, bErr := h.bots.Get(ctx, *createdBotID); bErr == nil && bView != nil {
				n := bView.Name
				createdBotName = &n
			}
		}
		status, rawAlias := normalizeInternalOfferStatus(rawStatusVal)
		if filterStatus != "" && filterStatus != "all" && status != filterStatus {
			continue
		}
		out = append(out, h.buildInternalOfferStatusView(sessionID, om, status, rawAlias, createdBotID, createdBotName, resolvedAt))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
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
	if h.sessions != nil {
		if resp, found, err := h.scanSessionForOffer(ctx, scope.SessionID, offerID, ""); err == nil && found {
			pack.OK(c, resp)
			return
		}
	}
	pack.OK(c, &bridgemodel.InternalBotOfferStatusResponse{
		OfferId:       offerID,
		SessionId:     scope.SessionID,
		ProposerBotId: scope.BotID,
		Status:        "cancelled",
	})
}
