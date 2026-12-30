package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// --- Inline bot creation offers backed by inbox_items (kind="bot_offer") ---

type systemNoticeSSEPayload struct {
	Code     string `json:"code"`
	Text     string `json:"text"`
	NodeID   string `json:"node_id"`
	Seq      int64  `json:"seq"`
	Metadata any    `json:"metadata,omitempty"`
}

// EmitSystemNotice appends a structured system.notice record to sessionID's
// JSONL v4 journal and broadcasts the corresponding SSE event on EventBus.
func (s *Service) EmitSystemNotice(
	ctx context.Context,
	sessionID, code, text string,
	metadata any,
	runID *string,
) (string, int64, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return "", 0, err
	}
	node, err := s.journal.AppendNotice(ctx, sessionID, code, text, metadata, runID)
	if err != nil {
		return "", 0, err
	}
	if s.bus != nil && !s.bus.IsClosed() {
		_, _ = s.bus.Publish(sessionID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), runID, systemNoticeSSEPayload{
			Code:     code,
			Text:     text,
			NodeID:   node.NodeID,
			Seq:      node.Seq,
			Metadata: metadata,
		})
	}
	return node.NodeID, node.Seq, nil
}

type botCreateOfferNoticeMeta struct {
	OfferID         string                 `json:"offer_id"`
	InboxItemID     string                 `json:"inbox_item_id"`
	ProposerBotID   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Proposal        BotCreateOfferProposal `json:"proposal"`
	Status          string                 `json:"status"`
	CreatedBotID    *string                `json:"created_bot_id"`
	OfferedAt       string                 `json:"offered_at"`
}

type botOfferResolvedNoticeMeta struct {
	OfferID             string  `json:"offer_id"`
	InboxItemID         string  `json:"inbox_item_id"`
	Status              string  `json:"status"`
	CreatedBotID        *string `json:"created_bot_id"`
	CreatedBotName      *string `json:"created_bot_name"`
	CreatedBotAvatarRef *string `json:"created_bot_avatar_ref"`
	ResolvedAt          string  `json:"resolved_at"`
}

const (
	maxOfferRoleRunes         = 500
	maxOfferAvatarRefRunes    = 256
	maxOfferInitialSoulRunes  = 8000
	maxOfferDefaultModelRunes = 128
)

var (
	validOfferEfforts = map[string]struct{}{
		"none": {}, "minimal": {}, "low": {}, "medium": {},
		"high": {}, "xhigh": {}, "max": {}, "ultra": {},
	}
	validOfferPermissionModes = map[string]struct{}{
		"inherit": {}, "ask": {}, "accept_edits": {}, "smart_auto": {}, "full_access": {},
	}
	busySessionRunStatuses = []string{
		string(scheduler.RunStatusQueued),
		string(scheduler.RunStatusRunning),
		string(scheduler.RunStatusWaitingForUser),
		string(scheduler.RunStatusWaitingForPeer),
	}
)

type validatedOfferFields struct {
	name           string
	harness        *sse.HarnessID
	effort         string
	permissionMode string
}

func validateBotCreateOfferRequest(req BotCreateOfferRequest) (validatedOfferFields, error) {
	cleanName, err := constants.ValidateBotName(req.Name)
	if err != nil {
		return validatedOfferFields{}, err
	}
	if utf8.RuneCountInString(req.Role) > maxOfferRoleRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("role length must be <= %d characters.", maxOfferRoleRunes))
	}
	if req.AvatarRef != nil && utf8.RuneCountInString(*req.AvatarRef) > maxOfferAvatarRefRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("avatar_ref length must be <= %d characters.", maxOfferAvatarRefRunes))
	}
	if utf8.RuneCountInString(req.InitialSoul) > maxOfferInitialSoulRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("initial_soul length must be <= %d characters.", maxOfferInitialSoulRunes))
	}
	if req.DefaultModel != nil && utf8.RuneCountInString(*req.DefaultModel) > maxOfferDefaultModelRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("default_model length must be <= %d characters.", maxOfferDefaultModelRunes))
	}
	var harnessPtr *sse.HarnessID
	if req.DefaultHarnessID != nil {
		trimmed := strings.TrimSpace(string(*req.DefaultHarnessID))
		if trimmed == "antigravity" {
			h := sse.HarnessAgy
			harnessPtr = &h
		} else if sse.IsValidHarnessID(trimmed) {
			h := sse.HarnessID(trimmed)
			harnessPtr = &h
		} else {
			return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_harness_id %q.", string(*req.DefaultHarnessID)))
		}
	}
	effort := strings.TrimSpace(req.DefaultEffort)
	if effort == "" {
		effort = "medium"
	} else if _, ok := validOfferEfforts[effort]; !ok {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_effort %q.", req.DefaultEffort))
	}
	permMode := strings.TrimSpace(req.DefaultPermissionMode)
	if permMode == "" {
		permMode = "inherit"
	} else if _, ok := validOfferPermissionModes[permMode]; !ok {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", req.DefaultPermissionMode))
	}
	return validatedOfferFields{
		name:           cleanName,
		harness:        harnessPtr,
		effort:         effort,
		permissionMode: permMode,
	}, nil
}

// CreateBotOffer atomically persists a pending kind="bot_offer" row into
// inbox_items inside SQLite WriteTx with a Global SSE Outbox event, then
// records a secondary bot.create_offer reference node in the session journal
// and broadcasts it over the session SSE bus.
func (s *Service) CreateBotOffer(
	ctx context.Context,
	sessionID, proposerBotID string,
	runID *string,
	req BotCreateOfferRequest,
) (*BotCreateOfferResponse, error) {
	validated, err := validateBotCreateOfferRequest(req)
	if err != nil {
		return nil, err
	}
	if err := s.assertBotNameAvailable(ctx, validated.name); err != nil {
		return nil, err
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	proposerName, proposal, err := s.buildOfferProposal(ctx, proposerBotID, sessRow.HarnessID, validated, req)
	if err != nil {
		return nil, err
	}

	offerID := constants.MustNewPrefixedID("offer_")
	offeredAt := s.db.NowISO()
	inboxPayloadRaw, err := inbox.MarshalCanonicalJSON(inbox.BotOfferPayload{
		OfferID:         offerID,
		ProposerBotID:   proposerBotID,
		ProposerBotName: proposerName,
		Proposal:        toInboxOfferProposal(proposal),
		OfferedAt:       offeredAt,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal bot_offer payload: %w", err)
	}
	normalizedPayload, err := inbox.ValidatePayload(inbox.KindBotOffer, json.RawMessage(inboxPayloadRaw))
	if err != nil {
		return nil, err
	}
	digest, err := inbox.ComputeArgsHash(inbox.KindBotOffer, normalizedPayload)
	if err != nil {
		return nil, fmt.Errorf("compute bot_offer args_hash: %w", err)
	}

	title := inbox.FormatBotOfferTitle(proposal.Name)
	summary := strings.TrimSpace(proposal.Role)
	if summary == "" {
		summary = title
	}
	sidCopy := sessRow.ID

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		var validRunID *string
		if runID != nil && strings.TrimSpace(*runID) != "" {
			rid := strings.TrimSpace(*runID)
			if _, rErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(rid)).First(); rErr == nil {
				validRunID = &rid
			}
		}
		row := &model.InboxItem{
			ID:          offerID,
			Kind:        string(inbox.KindBotOffer),
			State:       string(inbox.StatePending),
			BotID:       proposerBotID,
			SessionID:   &sidCopy,
			RunID:       validRunID,
			Title:       title,
			Summary:     summary,
			PayloadJSON: string(normalizedPayload),
			ArgsHash:    &digest,
			Revision:    1,
			CreatedAt:   offeredAt,
		}
		if err := tx.InboxItem.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionCreated,
			EntityID: offerID,
			Scope:    map[string]string{"bot_id": proposerBotID, "session_id": sidCopy},
			Revision: &rev,
			Patch:    inbox.CreatedPatch{Kind: inbox.KindBotOffer, State: inbox.StatePending, Title: title},
		}}, nil
	}); err != nil {
		return nil, err
	}

	// Append secondary journal reference node + session SSE notification.
	node, err := s.journal.AppendNotice(ctx, sessRow.ID, BotCreateOfferCode, fmt.Sprintf("Proposed creating bot %s.", proposal.Name), botCreateOfferNoticeMeta{
		OfferID:         offerID,
		InboxItemID:     offerID,
		ProposerBotID:   proposerBotID,
		ProposerBotName: proposerName,
		Proposal:        proposal,
		Status:          string(BotOfferPending),
		CreatedBotID:    nil,
		OfferedAt:       offeredAt,
	}, runID)
	if err != nil {
		return nil, err
	}

	if s.bus != nil && !s.bus.IsClosed() {
		_, _ = s.bus.Publish(sessRow.ID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), runID, sse.BotOfferNoticeEventPayload{
			Code:    BotCreateOfferCode,
			OfferID: offerID,
			NodeID:  node.NodeID,
			Seq:     node.Seq,
		})
	}
	return &BotCreateOfferResponse{
		OfferID:         offerID,
		InboxItemID:     offerID,
		SessionID:       sessRow.ID,
		NodeID:          node.NodeID,
		Seq:             node.Seq,
		ProposerBotID:   proposerBotID,
		ProposerBotName: proposerName,
		Proposal:        proposal,
		Status:          BotOfferPending,
		OfferedAt:       offeredAt,
	}, nil
}

// GetBotOffer loads a kind="bot_offer" row directly from SQLite inbox_items,
// restricting visibility to the same session or the proposing Bot.
func (s *Service) GetBotOffer(
	ctx context.Context,
	offerID, callerSessionID, callerBotID string,
) (*BotOfferStatusView, error) {
	cleanID := strings.TrimSpace(offerID)
	if cleanID == "" {
		return nil, errno.ValidationError.WithMessage("offer_id must not be empty.")
	}
	row, err := s.db.ReaderQuery.InboxItem.WithContext(ctx).
		Where(
			s.db.ReaderQuery.InboxItem.ID.Eq(cleanID),
			s.db.ReaderQuery.InboxItem.Kind.Eq(string(inbox.KindBotOffer)),
		).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found in caller scope.", cleanID))
		}
		return nil, err
	}
	sameSession := callerSessionID != "" && row.SessionID != nil && *row.SessionID == callerSessionID
	sameBot := callerBotID != "" && row.BotID == callerBotID
	if (callerSessionID != "" || callerBotID != "") && !sameSession && !sameBot {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found in caller scope.", cleanID))
	}
	return s.rowToBotOfferStatusView(ctx, row), nil
}

// ListBotOffers lists kind="bot_offer" inbox_items rows in sessionID ordered
// newest-first from SQLite, optionally filtered by normalized offer status.
func (s *Service) ListBotOffers(
	ctx context.Context,
	sessionID, filterStatus string,
	limit int,
) ([]BotOfferStatusView, error) {
	cleanSID := strings.TrimSpace(sessionID)
	if cleanSID == "" {
		return []BotOfferStatusView{}, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []*model.InboxItem
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Where("session_id = ? AND kind = ?", cleanSID, string(inbox.KindBotOffer)).
		Order("created_at DESC, id DESC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list bot offers: %w", err)
	}
	normFilter := strings.ToLower(strings.TrimSpace(filterStatus))
	switch normFilter {
	case "accepted", "approved", "resolved":
		normFilter = "created"
	case "ignored":
		normFilter = "dismissed"
	}
	out := make([]BotOfferStatusView, 0, min(len(rows), limit))
	for _, row := range rows {
		view := s.rowToBotOfferStatusView(ctx, row)
		if normFilter != "" && normFilter != "all" && view.Status != normFilter {
			continue
		}
		out = append(out, *view)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// assertBotNameAvailable checks whether an unarchived Bot with the same
// case-insensitive name_key already exists and returns 409 CONFLICT if taken.
func (s *Service) assertBotNameAvailable(ctx context.Context, cleanName string) error {
	b := s.db.ReaderQuery.Bot
	cnt, err := b.WithContext(ctx).
		Where(b.NameKey.Eq(strings.ToLower(cleanName)), b.ArchivedAt.IsNull()).
		Count()
	if err != nil {
		return fmt.Errorf("check duplicate bot name %q: %w", cleanName, err)
	}
	if cnt > 0 {
		return errno.Conflict.WithMessage(
			fmt.Sprintf("Bot name %q already exists.", cleanName),
		).WithDetails(map[string]string{"name": cleanName})
	}
	return nil
}

// CancelBotOffer atomically withdraws a pending kind="bot_offer" inbox_items
// row in WriteTx via CAS (WHERE id = ? AND state = 'pending' AND revision = ?),
// emits a Global SSE Outbox event so frontends immediately disable action
// buttons, and appends a secondary bot.create_offer.resolved journal notice.
func (s *Service) CancelBotOffer(
	ctx context.Context,
	sessionID, offerID, callerBotID, reason string,
) (*ResolveBotOfferResponse, error) {
	cleanOfferID := strings.TrimSpace(offerID)
	if cleanOfferID == "" {
		return nil, errno.ValidationError.WithMessage("offer_id must not be empty.")
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	unlock := s.lockOffer(sessRow.ID, cleanOfferID)
	defer unlock()

	cleanReason := strings.TrimSpace(reason)
	var reasonPtr *string
	if cleanReason != "" {
		r := cleanReason
		reasonPtr = &r
	}
	resBytes, err := inbox.MarshalCanonicalJSON(inbox.BotOfferResolutionMeta{
		Kind:    string(inbox.KindBotOffer),
		Status:  string(BotOfferCancelled),
		Reason:  reasonPtr,
		Outcome: inbox.OutcomeDismissed,
	})
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	resolvedAt := s.db.NowISO()

	var (
		proposerBotID string
		nextRev       int64
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, rErr := loadBotOfferRowInTx(ctx, tx, sessRow.ID, cleanOfferID)
		if rErr != nil {
			return nil, rErr
		}
		if callerBotID != "" && row.BotID != "" && row.BotID != callerBotID {
			return nil, errno.AuthForbidden.WithMessage(fmt.Sprintf("Bot %q cannot cancel offer %q proposed by another bot.", callerBotID, cleanOfferID))
		}
		if row.State != string(inbox.StatePending) {
			return nil, errno.Conflict.WithMessage(
				fmt.Sprintf("Bot offer %q is already in terminal state %q and cannot be cancelled.", cleanOfferID, row.State),
			)
		}
		nextRev = row.Revision + 1
		upd, uErr := tx.InboxItem.WithContext(ctx).
			Where(
				tx.InboxItem.ID.Eq(cleanOfferID),
				tx.InboxItem.Kind.Eq(string(inbox.KindBotOffer)),
				tx.InboxItem.State.Eq(string(inbox.StatePending)),
				tx.InboxItem.Revision.Eq(row.Revision),
			).
			UpdateSimple(
				tx.InboxItem.State.Value(string(inbox.StateCancelled)),
				tx.InboxItem.ResolutionJSON.Value(resStr),
				tx.InboxItem.DecidedVia.Value("agent_cli"),
				tx.InboxItem.ResolvedAt.Value(resolvedAt),
				tx.InboxItem.Revision.Value(nextRev),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Bot offer %q was concurrently modified.", cleanOfferID))
		}
		proposerBotID = row.BotID
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: cleanOfferID,
			Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessRow.ID},
			Revision: &nextRev,
			Patch:    inbox.StatePatch{State: inbox.StateCancelled, Outcome: inbox.OutcomeDismissed, DecidedVia: "agent_cli", Reason: cleanReason},
		}}, nil
	}); err != nil {
		return nil, err
	}

	nodeID, seq := s.emitBotOfferResolvedNoticeBestEffort(ctx, sessRow, cleanOfferID, BotOfferCancelled, nil, nil, nil, resolvedAt, proposerBotID)
	return &ResolveBotOfferResponse{
		OfferID:     cleanOfferID,
		InboxItemID: cleanOfferID,
		SessionID:   sessRow.ID,
		NodeID:      nodeID,
		Seq:         seq,
		Status:      BotOfferCancelled,
		ResolvedAt:  resolvedAt,
		Revision:    nextRev,
	}, nil
}

func (s *Service) buildOfferProposal(
	ctx context.Context,
	proposerBotID, sessionHarness string,
	validated validatedOfferFields,
	req BotCreateOfferRequest,
) (string, BotCreateOfferProposal, error) {
	proposerName := proposerBotID
	var botDefaultHarness, botDefaultModel *string
	if botRow, bErr := s.requireBot(ctx, proposerBotID); bErr == nil {
		proposerName = botRow.Name
		dh := botRow.DefaultHarnessID
		botDefaultHarness = &dh
		botDefaultModel = botRow.DefaultModel
	}
	inheritedHarness := resolveOfferHarness(validated.harness, botDefaultHarness, sessionHarness)
	inheritedModel := trimOptionalPtr(req.DefaultModel)
	if inheritedModel == nil && validated.harness == nil {
		inheritedModel = trimOptionalPtr(botDefaultModel)
	}
	effort := validated.effort
	if inheritedHarness == sse.HarnessAgy && inheritedModel != nil {
		effortExplicit := strings.TrimSpace(req.DefaultEffort) != ""
		resolved, mErr := s.normalizeHarnessModel(ctx, string(inheritedHarness), *inheritedModel, req.DefaultEffort, effortExplicit)
		if mErr != nil {
			return "", BotCreateOfferProposal{}, mErr
		}
		mCopy := resolved.Model
		inheritedModel = &mCopy
		if !effortExplicit && resolved.Folded && resolved.Effort != "" {
			effort = resolved.Effort
		}
	}
	projectIDs, err := s.resolveProjectRefs(ctx, req.ProjectIDs)
	if err != nil {
		return "", BotCreateOfferProposal{}, err
	}
	connectorIDs, err := s.validateOfferConnectorIDs(ctx, req.ConnectorIDs)
	if err != nil {
		return "", BotCreateOfferProposal{}, err
	}
	return proposerName, BotCreateOfferProposal{
		Name:                  validated.name,
		Role:                  strings.TrimSpace(req.Role),
		AvatarRef:             trimOptionalPtr(req.AvatarRef),
		InitialSoul:           strings.TrimSpace(req.InitialSoul),
		DefaultHarnessID:      inheritedHarness,
		DefaultModel:          inheritedModel,
		DefaultEffort:         effort,
		DefaultFast:           req.DefaultFast,
		DefaultPermissionMode: validated.permissionMode,
		ProjectIDs:            projectIDs,
		ConnectorIDs:          connectorIDs,
	}, nil
}

// ResolveBotOffer resolves a pending kind="bot_offer" inbox_items row atomically
// inside a single SQLite WriteTx CAS (WHERE id = ? AND state = 'pending' AND revision = ?):
//   - Accept/Approve (without pre-created bot_id): claims inbox_items, inserts
//     the Bot, Home session, project grants, and connector ACLs in the exact same
//     WriteTx (rolling back DB + disk on any error), then records secondary
//     journal notice and wakes the originating idle session.
//   - Reject/Dismiss: claims inbox_items to state="rejected" in WriteTx CAS and
//     broadcasts Global SSE.
//   - Any attempt against an already-cancelled, rejected, accepted, expired, or
//     superseded offer fails atomically with HTTP 409 CONFLICT.
func (s *Service) ResolveBotOffer(
	ctx context.Context,
	sessionID, offerID string,
	req ResolveBotOfferRequest,
) (*ResolveBotOfferResponse, error) {
	cleanOfferID := strings.TrimSpace(offerID)
	if cleanOfferID == "" {
		return nil, errno.InvalidRequest.WithMessage("offer_id must not be empty.")
	}
	targetStatus, atomicCreate, err := normalizeResolveBotOfferIntent(req)
	if err != nil {
		return nil, err
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if atomicCreate {
		return s.resolveBotOfferAtomically(ctx, sessRow, cleanOfferID, targetStatus, req)
	}
	return s.resolveBotOfferTerminalTransition(ctx, sessRow, cleanOfferID, targetStatus, req)
}

// ResolveBotOfferByID resolves a kind="bot_offer" inbox item when called from
// the unified POST /v1/inbox/:item_id/resolve endpoint without a session path param.
func (s *Service) ResolveBotOfferByID(
	ctx context.Context,
	offerID string,
	req ResolveBotOfferRequest,
) (*ResolveBotOfferResponse, error) {
	cleanOfferID := strings.TrimSpace(offerID)
	if cleanOfferID == "" {
		return nil, errno.InvalidRequest.WithMessage("offer_id must not be empty.")
	}
	row, err := s.db.ReaderQuery.InboxItem.WithContext(ctx).
		Where(
			s.db.ReaderQuery.InboxItem.ID.Eq(cleanOfferID),
			s.db.ReaderQuery.InboxItem.Kind.Eq(string(inbox.KindBotOffer)),
		).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found.", cleanOfferID))
		}
		return nil, err
	}
	if row.SessionID == nil || strings.TrimSpace(*row.SessionID) == "" {
		return nil, errno.InternalError.WithMessage(fmt.Sprintf("Bot offer %q has no associated session_id.", cleanOfferID))
	}
	return s.ResolveBotOffer(ctx, *row.SessionID, cleanOfferID, req)
}

func normalizeResolveBotOfferIntent(req ResolveBotOfferRequest) (BotOfferStatus, bool, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	rawStatus := strings.ToLower(strings.TrimSpace(string(req.Status)))
	if action == "" && rawStatus == "" {
		return "", false, errno.ValidationError.WithMessage("Either action or status is required.")
	}
	if rawStatus != "" {
		switch BotOfferStatus(rawStatus) {
		case BotOfferCreated, BotOfferAccepted, BotOfferApproved, BotOfferRejected, BotOfferDismissed:
		case BotOfferPending:
			return "", false, errno.Conflict.WithMessage("Resolved or pending bot offers cannot be transitioned back to pending.")
		default:
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported bot offer status %q.", req.Status))
		}
	}
	preCreatedID := trimOptionalPtr(req.CreatedBotID)
	switch action {
	case "":
		st := BotOfferStatus(rawStatus)
		if st == BotOfferCreated && preCreatedID == nil {
			return "", false, errno.ValidationError.WithMessage(
				`status "created" requires created_bot_id, or pass action "accept" to create the bot atomically.`,
			)
		}
		isApprove := st == BotOfferAccepted || st == BotOfferApproved
		return st, isApprove && preCreatedID == nil, nil
	case "accept", "accepted", "approve", "approved", "allow":
		if rawStatus != "" &&
			BotOfferStatus(rawStatus) != BotOfferAccepted &&
			BotOfferStatus(rawStatus) != BotOfferApproved &&
			BotOfferStatus(rawStatus) != BotOfferCreated {
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Conflicting action %q and status %q.", req.Action, req.Status))
		}
		st := BotOfferAccepted
		if rawStatus != "" {
			st = BotOfferStatus(rawStatus)
		}
		return st, preCreatedID == nil, nil
	case "reject", "rejected", "deny":
		if rawStatus != "" && BotOfferStatus(rawStatus) != BotOfferRejected && BotOfferStatus(rawStatus) != BotOfferDismissed {
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Conflicting action %q and status %q.", req.Action, req.Status))
		}
		st := BotOfferRejected
		if rawStatus != "" {
			st = BotOfferStatus(rawStatus)
		}
		return st, false, nil
	case "dismiss", "dismissed":
		if rawStatus != "" && BotOfferStatus(rawStatus) != BotOfferDismissed && BotOfferStatus(rawStatus) != BotOfferRejected {
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Conflicting action %q and status %q.", req.Action, req.Status))
		}
		return BotOfferDismissed, false, nil
	case "reopen", "pending":
		return "", false, errno.Conflict.WithMessage("Terminal bot offers cannot be reopened.")
	default:
		return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported bot offer action %q.", req.Action))
	}
}

func (s *Service) resolveBotOfferAtomically(
	ctx context.Context,
	sessRow *model.Session,
	offerID string,
	targetStatus BotOfferStatus,
	req ResolveBotOfferRequest,
) (*ResolveBotOfferResponse, error) {
	decidedVia := strings.TrimSpace(req.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}

	var (
		resp         *ResolveBotOfferResponse
		created      *AtomicBotOfferCreatedBot
		connectorIDs []string
		shouldWake   bool
		resolveErr   error
	)

	func() {
		unlock := s.lockOffer(sessRow.ID, offerID)
		defer unlock()

		// Pre-flight read to fail fast on already-terminal offers before touching disk.
		preRow, prePayload, err := s.loadPendingOfferPreflight(ctx, sessRow.ID, offerID, req.ExpectedRevision, req.ExpectedArgsHash)
		if err != nil {
			resolveErr = err
			return
		}
		creator := s.getBotOfferCreator()
		if creator == nil {
			resolveErr = errno.ServiceUnavailable.WithMessage("Atomic bot offer creation port is not configured.")
			return
		}
		createIn, err := s.mergeOfferCreateInput(ctx, fromInboxOfferProposal(prePayload.Proposal), req.Override)
		if err != nil {
			resolveErr = err
			return
		}
		prep, err := creator.PrepareBotForOffer(ctx, createIn)
		if err != nil {
			resolveErr = err
			return
		}
		committed := false
		defer func() {
			if !committed && prep != nil && prep.Cleanup != nil {
				prep.Cleanup()
			}
		}()

		createdBot := prep.Bot
		createdID := createdBot.BotID
		createdName := createdBot.BotName
		createdAvatar := sse.CloneStringPtr(createdBot.AvatarRef)
		resolvedAt := s.db.NowISO()
		resBytes, err := inbox.MarshalCanonicalJSON(inbox.BotOfferResolutionMeta{
			Kind:                string(inbox.KindBotOffer),
			Decision:            "allow",
			Status:              string(targetStatus),
			CreatedBotID:        &createdID,
			CreatedBotName:      &createdName,
			CreatedBotAvatarRef: createdAvatar,
			Note:                trimOptionalPtr(req.Note),
			Outcome:             inbox.OutcomeApproved,
		})
		if err != nil {
			resolveErr = err
			return
		}
		resStr := string(resBytes)

		var (
			nextRev       int64
			proposerBotID string
		)
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			row, lErr := loadBotOfferRowInTx(ctx, tx, sessRow.ID, offerID)
			if lErr != nil {
				return nil, lErr
			}
			if err := verifyOfferRowPendingForResolve(row, s.db.Now(), req.ExpectedRevision, req.ExpectedArgsHash); err != nil {
				return nil, err
			}
			if preRow != nil && row.Revision != preRow.Revision {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot offer %q was concurrently modified.", offerID))
			}

			nextRev = row.Revision + 1
			upd, uErr := tx.InboxItem.WithContext(ctx).
				Where(
					tx.InboxItem.ID.Eq(offerID),
					tx.InboxItem.Kind.Eq(string(inbox.KindBotOffer)),
					tx.InboxItem.State.Eq(string(inbox.StatePending)),
					tx.InboxItem.Revision.Eq(row.Revision),
				).
				UpdateSimple(
					tx.InboxItem.State.Value(string(inbox.StateApproved)),
					tx.InboxItem.ResolutionJSON.Value(resStr),
					tx.InboxItem.DecidedVia.Value(decidedVia),
					tx.InboxItem.ResolvedAt.Value(resolvedAt),
					tx.InboxItem.Revision.Value(nextRev),
				)
			if uErr != nil {
				return nil, uErr
			}
			if upd.RowsAffected == 0 {
				return nil, errno.CollabAlreadyResolved.WithMessage(
					fmt.Sprintf("Bot offer %q is no longer pending.", offerID),
				)
			}

			botEvents, applyErr := prep.ApplyTx(ctx, tx, resolvedAt)
			if applyErr != nil {
				return nil, applyErr
			}

			proposerBotID = row.BotID
			events := make([]dal.OutboxEvent, 0, len(botEvents)+1)
			events = append(events, botEvents...)
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: offerID,
				Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessRow.ID},
				Revision: &nextRev,
				Patch:    inbox.StatePatch{State: inbox.StateApproved, Outcome: inbox.OutcomeApproved, DecidedVia: decidedVia},
			})
			return events, nil
		}); err != nil {
			resolveErr = err
			return
		}
		committed = true
		if prep.AfterCommit != nil {
			prep.AfterCommit(ctx)
		}

		nodeID, seq := s.emitBotOfferResolvedNoticeBestEffort(
			ctx, sessRow, offerID, targetStatus,
			&createdID, &createdName, createdAvatar, resolvedAt, proposerBotID,
		)
		resp = &ResolveBotOfferResponse{
			OfferID:             offerID,
			InboxItemID:         offerID,
			SessionID:           sessRow.ID,
			NodeID:              nodeID,
			Seq:                 seq,
			Status:              targetStatus,
			CreatedBotID:        &createdID,
			CreatedBotName:      &createdName,
			CreatedBotAvatarRef: createdAvatar,
			ResolvedAt:          resolvedAt,
			Revision:            nextRev,
		}
		created = createdBot
		connectorIDs = createIn.ConnectorIDs
		shouldWake = true
	}()
	if resolveErr != nil {
		return nil, resolveErr
	}
	if !shouldWake {
		return resp, nil
	}

	woken, wakeRunID := s.wakeIdleSessionAfterBotOfferAccept(ctx, sessRow, offerID, created, connectorIDs)
	resp.SessionWoken = &woken
	resp.WakeRunID = wakeRunID
	return resp, nil
}

func (s *Service) resolveBotOfferTerminalTransition(
	ctx context.Context,
	sessRow *model.Session,
	offerID string,
	targetStatus BotOfferStatus,
	req ResolveBotOfferRequest,
) (*ResolveBotOfferResponse, error) {
	unlock := s.lockOffer(sessRow.ID, offerID)
	defer unlock()

	decidedVia := strings.TrimSpace(req.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}
	createdID := trimOptionalPtr(req.CreatedBotID)
	createdName := trimOptionalPtr(req.CreatedBotName)
	createdAvatar := trimOptionalPtr(req.CreatedBotAvatarRef)

	targetState := inbox.StateRejected
	targetOutcome := inbox.OutcomeDenied
	decisionTok := "deny"
	if targetStatus == BotOfferDismissed {
		targetOutcome = inbox.OutcomeDismissed
	}
	if targetStatus == BotOfferCreated || targetStatus == BotOfferAccepted || targetStatus == BotOfferApproved {
		if createdID == nil {
			return nil, errno.ValidationError.WithMessage(
				`Resolving a bot offer as approved/created without atomic creation requires created_bot_id.`,
			)
		}
		targetState = inbox.StateApproved
		targetOutcome = inbox.OutcomeApproved
		decisionTok = "allow"
	}
	resolvedAt := s.db.NowISO()
	resBytes, err := inbox.MarshalCanonicalJSON(inbox.BotOfferResolutionMeta{
		Kind:                string(inbox.KindBotOffer),
		Decision:            decisionTok,
		Status:              string(targetStatus),
		CreatedBotID:        createdID,
		CreatedBotName:      createdName,
		CreatedBotAvatarRef: createdAvatar,
		Note:                trimOptionalPtr(req.Note),
		Outcome:             targetOutcome,
	})
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)

	var (
		nextRev       int64
		proposerBotID string
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, lErr := loadBotOfferRowInTx(ctx, tx, sessRow.ID, offerID)
		if lErr != nil {
			return nil, lErr
		}
		if err := verifyOfferRowPendingForResolve(row, s.db.Now(), req.ExpectedRevision, req.ExpectedArgsHash); err != nil {
			return nil, err
		}
		nextRev = row.Revision + 1
		upd, uErr := tx.InboxItem.WithContext(ctx).
			Where(
				tx.InboxItem.ID.Eq(offerID),
				tx.InboxItem.Kind.Eq(string(inbox.KindBotOffer)),
				tx.InboxItem.State.Eq(string(inbox.StatePending)),
				tx.InboxItem.Revision.Eq(row.Revision),
			).
			UpdateSimple(
				tx.InboxItem.State.Value(string(targetState)),
				tx.InboxItem.ResolutionJSON.Value(resStr),
				tx.InboxItem.DecidedVia.Value(decidedVia),
				tx.InboxItem.ResolvedAt.Value(resolvedAt),
				tx.InboxItem.Revision.Value(nextRev),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Bot offer %q is no longer pending.", offerID))
		}
		proposerBotID = row.BotID
		return []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: offerID,
			Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessRow.ID},
			Revision: &nextRev,
			Patch:    inbox.StatePatch{State: targetState, Outcome: targetOutcome, DecidedVia: decidedVia},
		}}, nil
	}); err != nil {
		return nil, err
	}

	nodeID, seq := s.emitBotOfferResolvedNoticeBestEffort(
		ctx, sessRow, offerID, targetStatus,
		createdID, createdName, createdAvatar, resolvedAt, proposerBotID,
	)
	return &ResolveBotOfferResponse{
		OfferID:             offerID,
		InboxItemID:         offerID,
		SessionID:           sessRow.ID,
		NodeID:              nodeID,
		Seq:                 seq,
		Status:              targetStatus,
		CreatedBotID:        createdID,
		CreatedBotName:      createdName,
		CreatedBotAvatarRef: createdAvatar,
		ResolvedAt:          resolvedAt,
		Revision:            nextRev,
	}, nil
}

func (s *Service) emitBotOfferResolvedNoticeBestEffort(
	ctx context.Context,
	sessRow *model.Session,
	offerID string,
	status BotOfferStatus,
	createdBotID, createdBotName, createdBotAvatar *string,
	resolvedAt, proposerBotID string,
) (nodeID string, seq int64) {
	node, err := s.journal.AppendNotice(ctx, sessRow.ID, BotCreateOfferResolvedCode, fmt.Sprintf("Bot offer %s updated to %s.", offerID, status), botOfferResolvedNoticeMeta{
		OfferID:             offerID,
		InboxItemID:         offerID,
		Status:              string(status),
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil)
	if err != nil {
		s.logger.WarnContext(ctx, "bot offer resolved: failed to append secondary journal notice",
			"offer_id", offerID, "session_id", sessRow.ID, "status", status, "error", err)
	} else {
		nodeID = node.NodeID
		seq = node.Seq
		if s.bus != nil && !s.bus.IsClosed() {
			_, _ = s.bus.Publish(sessRow.ID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), nil, sse.BotOfferResolvedEventPayload{
				Code:         BotCreateOfferResolvedCode,
				OfferID:      offerID,
				Status:       string(status),
				CreatedBotID: createdBotID,
				NodeID:       node.NodeID,
				Seq:          node.Seq,
			})
		}
	}
	if s.onBotOfferResolved != nil && status != BotOfferPending {
		pid := strings.TrimSpace(proposerBotID)
		if pid == "" {
			pid = sessRow.BotID
		}
		s.invokeBotOfferResolvedHook(ctx, BotOfferResolvedEvent{
			OfferID:        offerID,
			SessionID:      sessRow.ID,
			ProposerBotID:  pid,
			Status:         status,
			CreatedBotID:   createdBotID,
			CreatedBotName: createdBotName,
			ResolvedAt:     resolvedAt,
		})
	}
	return nodeID, seq
}

func (s *Service) loadPendingOfferPreflight(
	ctx context.Context,
	sessionID, offerID string,
	expectedRevision *int64,
	expectedArgsHash *string,
) (*model.InboxItem, *inbox.BotOfferPayload, error) {
	row, err := loadBotOfferRowInTx(ctx, s.db.ReaderQuery, sessionID, offerID)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyOfferRowPendingForResolve(row, s.db.Now(), expectedRevision, expectedArgsHash); err != nil {
		return nil, nil, err
	}
	var payload inbox.BotOfferPayload
	if err := json.Unmarshal([]byte(row.PayloadJSON), &payload); err != nil {
		return nil, nil, errno.ValidationError.WithMessage(fmt.Sprintf("Corrupted bot_offer payload: %v", err))
	}
	return row, &payload, nil
}

func loadBotOfferRowInTx(ctx context.Context, q *query.Query, sessionID, offerID string) (*model.InboxItem, error) {
	row, err := q.InboxItem.WithContext(ctx).
		Where(
			q.InboxItem.ID.Eq(offerID),
			q.InboxItem.Kind.Eq(string(inbox.KindBotOffer)),
		).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found in session %q.", offerID, sessionID))
		}
		return nil, err
	}
	if row.SessionID == nil || *row.SessionID != sessionID {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found in session %q.", offerID, sessionID))
	}
	return row, nil
}

func verifyOfferRowPendingForResolve(
	row *model.InboxItem,
	nowTime time.Time,
	expectedRevision *int64,
	expectedArgsHash *string,
) error {
	if row.State != string(inbox.StatePending) {
		return errno.CollabAlreadyResolved.WithMessage(
			fmt.Sprintf("Bot offer %q is already in terminal state %q.", row.ID, row.State),
		)
	}
	if row.ExpiresAt != nil && strings.TrimSpace(*row.ExpiresAt) != "" {
		if exp, err := dal.ParseISO(*row.ExpiresAt); err == nil && !exp.After(nowTime.UTC()) {
			return errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Bot offer %q has expired.", row.ID))
		}
	}
	if expectedRevision != nil && row.Revision != *expectedRevision {
		return errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Bot offer %q revision mismatch: expected %d, current %d.", row.ID, *expectedRevision, row.Revision),
		)
	}
	if row.ArgsHash != nil && *row.ArgsHash != "" {
		computed, err := inbox.ComputeArgsHash(inbox.KindBotOffer, json.RawMessage(row.PayloadJSON))
		if err != nil || !inbox.VerifyArgsHash(*row.ArgsHash, computed) {
			return errno.Conflict.WithMessage(
				fmt.Sprintf("Stored payload for bot offer %q failed args_hash integrity verification.", row.ID),
			)
		}
		if expectedArgsHash != nil && strings.TrimSpace(*expectedArgsHash) != "" && !inbox.VerifyArgsHash(*row.ArgsHash, *expectedArgsHash) {
			return errno.Conflict.WithMessage(
				fmt.Sprintf("Caller expected_args_hash does not match bot offer %q.", row.ID),
			)
		}
	}
	return nil
}

func (s *Service) rowToBotOfferStatusView(ctx context.Context, row *model.InboxItem) *BotOfferStatusView {
	var payload inbox.BotOfferPayload
	_ = json.Unmarshal([]byte(row.PayloadJSON), &payload)

	var resMeta inbox.BotOfferResolutionMeta
	if row.ResolutionJSON != nil && strings.TrimSpace(*row.ResolutionJSON) != "" {
		_ = json.Unmarshal([]byte(*row.ResolutionJSON), &resMeta)
	}

	rawStatusVal := row.State
	if strings.TrimSpace(resMeta.Status) != "" {
		rawStatusVal = resMeta.Status
	}
	status, rawAlias := normalizeOfferProjectionStatus(row.State, rawStatusVal)
	createdBotID := resMeta.CreatedBotID
	createdBotName := resMeta.CreatedBotName
	if createdBotID != nil && *createdBotID != "" && createdBotName == nil {
		if botRow, bErr := s.requireBot(ctx, *createdBotID); bErr == nil && botRow != nil {
			n := botRow.Name
			createdBotName = &n
		}
	}
	sessID := ""
	if row.SessionID != nil {
		sessID = *row.SessionID
	}
	offeredAt := payload.OfferedAt
	if offeredAt == "" {
		offeredAt = row.CreatedAt
	}
	proposerID := payload.ProposerBotID
	if proposerID == "" {
		proposerID = row.BotID
	}
	proposerName := payload.ProposerBotName
	if proposerName == "" {
		proposerName = proposerID
	}
	return &BotOfferStatusView{
		OfferID:         row.ID,
		InboxItemID:     row.ID,
		SessionID:       sessID,
		ProposerBotID:   proposerID,
		ProposerBotName: proposerName,
		Status:          status,
		RawStatus:       rawAlias,
		Proposal:        fromInboxOfferProposal(payload.Proposal),
		CreatedBotID:    createdBotID,
		CreatedBotName:  createdBotName,
		OfferedAt:       offeredAt,
		ResolvedAt:      row.ResolvedAt,
		Revision:        row.Revision,
	}
}

func normalizeOfferProjectionStatus(dbState, rawMetaStatus string) (canonical string, rawAlias *string) {
	switch inbox.State(strings.ToLower(strings.TrimSpace(dbState))) {
	case inbox.StatePending:
		return "pending", nil
	case inbox.StateApproved, inbox.StateResolved:
		cleanMeta := strings.ToLower(strings.TrimSpace(rawMetaStatus))
		if cleanMeta == "accepted" || cleanMeta == "approved" {
			alias := cleanMeta
			return "created", &alias
		}
		return "created", nil
	case inbox.StateCancelled:
		return "cancelled", nil
	case inbox.StateExpired:
		return "expired", nil
	case inbox.StateSuperseded:
		return "superseded", nil
	case inbox.StateRejected, inbox.StateIgnored:
		cleanMeta := strings.ToLower(strings.TrimSpace(rawMetaStatus))
		if cleanMeta == "dismissed" {
			return "dismissed", nil
		}
		return "rejected", nil
	default:
		return strings.ToLower(strings.TrimSpace(dbState)), nil
	}
}

func toInboxOfferProposal(p BotCreateOfferProposal) inbox.BotOfferProposalPayload {
	projIDs := p.ProjectIDs
	if projIDs == nil {
		projIDs = []string{}
	}
	connIDs := p.ConnectorIDs
	if connIDs == nil {
		connIDs = []string{}
	}
	return inbox.BotOfferProposalPayload{
		Name:                  p.Name,
		Role:                  p.Role,
		AvatarRef:             sse.CloneStringPtr(p.AvatarRef),
		InitialSoul:           p.InitialSoul,
		DefaultHarnessID:      string(p.DefaultHarnessID),
		DefaultModel:          sse.CloneStringPtr(p.DefaultModel),
		DefaultEffort:         p.DefaultEffort,
		DefaultFast:           p.DefaultFast,
		DefaultPermissionMode: p.DefaultPermissionMode,
		ProjectIDs:            projIDs,
		ConnectorIDs:          connIDs,
	}
}

func fromInboxOfferProposal(p inbox.BotOfferProposalPayload) BotCreateOfferProposal {
	projIDs := p.ProjectIDs
	if projIDs == nil {
		projIDs = []string{}
	}
	connIDs := p.ConnectorIDs
	if connIDs == nil {
		connIDs = []string{}
	}
	return BotCreateOfferProposal{
		Name:                  p.Name,
		Role:                  p.Role,
		AvatarRef:             sse.CloneStringPtr(p.AvatarRef),
		InitialSoul:           p.InitialSoul,
		DefaultHarnessID:      sse.NormalizeHarnessID(p.DefaultHarnessID),
		DefaultModel:          sse.CloneStringPtr(p.DefaultModel),
		DefaultEffort:         p.DefaultEffort,
		DefaultFast:           p.DefaultFast,
		DefaultPermissionMode: p.DefaultPermissionMode,
		ProjectIDs:            projIDs,
		ConnectorIDs:          connIDs,
	}
}

func (s *Service) mergeOfferCreateInput(
	ctx context.Context,
	base BotCreateOfferProposal,
	ov *BotOfferProposalOverride,
) (AtomicBotOfferCreateInput, error) {
	req := BotCreateOfferRequest{
		Name:                  base.Name,
		Role:                  base.Role,
		AvatarRef:             sse.CloneStringPtr(base.AvatarRef),
		InitialSoul:           base.InitialSoul,
		DefaultHarnessID:      &base.DefaultHarnessID,
		DefaultModel:          sse.CloneStringPtr(base.DefaultModel),
		DefaultEffort:         base.DefaultEffort,
		DefaultFast:           base.DefaultFast,
		DefaultPermissionMode: base.DefaultPermissionMode,
		ProjectIDs:            base.ProjectIDs,
		ConnectorIDs:          base.ConnectorIDs,
	}
	if ov != nil {
		if ov.Name != nil {
			req.Name = *ov.Name
		}
		if ov.Role != nil {
			req.Role = *ov.Role
		}
		if ov.HasAvatarRef || ov.AvatarRef != nil {
			req.AvatarRef = ov.AvatarRef
		}
		if ov.InitialSoul != nil {
			req.InitialSoul = *ov.InitialSoul
		}
		if ov.DefaultHarnessID != nil {
			req.DefaultHarnessID = ov.DefaultHarnessID
		}
		if ov.HasDefaultModel || ov.DefaultModel != nil {
			req.DefaultModel = ov.DefaultModel
		}
		if ov.DefaultEffort != nil {
			req.DefaultEffort = *ov.DefaultEffort
		}
		if ov.DefaultFast != nil {
			req.DefaultFast = *ov.DefaultFast
		}
		if ov.DefaultPermissionMode != nil {
			req.DefaultPermissionMode = *ov.DefaultPermissionMode
		}
		if ov.HasProjectIDs {
			req.ProjectIDs = ov.ProjectIDs
		}
		if ov.HasConnectorIDs {
			req.ConnectorIDs = ov.ConnectorIDs
		}
	}
	validated, err := validateBotCreateOfferRequest(req)
	if err != nil {
		return AtomicBotOfferCreateInput{}, err
	}
	projectIDs, err := s.resolveProjectRefs(ctx, req.ProjectIDs)
	if err != nil {
		return AtomicBotOfferCreateInput{}, err
	}
	connectorIDs, err := s.validateOfferConnectorIDs(ctx, req.ConnectorIDs)
	if err != nil {
		return AtomicBotOfferCreateInput{}, err
	}
	harnessID := base.DefaultHarnessID
	if validated.harness != nil {
		harnessID = *validated.harness
	}
	return AtomicBotOfferCreateInput{
		Name:                  validated.name,
		Role:                  strings.TrimSpace(req.Role),
		AvatarRef:             trimOptionalPtr(req.AvatarRef),
		InitialSoul:           strings.TrimSpace(req.InitialSoul),
		DefaultHarnessID:      harnessID,
		DefaultModel:          trimOptionalPtr(req.DefaultModel),
		DefaultEffort:         validated.effort,
		DefaultFast:           req.DefaultFast,
		DefaultPermissionMode: validated.permissionMode,
		ProjectIDs:            projectIDs,
		ConnectorIDs:          connectorIDs,
	}, nil
}

// wakeIdleSessionAfterBotOfferAccept wakes the originating session with a
// structured system receipt when no run is currently active and the proposing
// Bot is active (unpaused, unarchived).
func (s *Service) wakeIdleSessionAfterBotOfferAccept(
	ctx context.Context,
	sessRow *model.Session,
	offerID string,
	created *AtomicBotOfferCreatedBot,
	connectorIDs []string,
) (bool, *string) {
	if s.scheduler == nil || sessRow == nil || sessRow.ArchivedAt != nil || created == nil {
		return false, nil
	}
	botRow, err := s.requireBot(ctx, sessRow.BotID)
	if err != nil || botRow.ArchivedAt != nil || botRow.Paused != 0 {
		return false, nil
	}
	if s.isSessionBusy(ctx, sessRow.ID) {
		return false, nil
	}
	wakeText := formatBotOfferAcceptedWakePrompt(offerID, created, connectorIDs)
	subRes, err := s.scheduler.SubmitMessage(
		ctx,
		sessRow.ID,
		scheduler.RunInputItem{
			InputID:    "bot_offer_wake:" + offerID,
			Text:       wakeText,
			SourceKind: "bot_offer_resolved",
		},
		scheduler.DeliveryAuto,
		"mailbox_wake",
		nil,
	)
	if err != nil {
		s.logger.WarnContext(ctx, "bot offer accepted: failed to wake idle originating session",
			"offer_id", offerID, "session_id", sessRow.ID, "created_bot_id", created.BotID, "error", err)
		return false, nil
	}
	if subRes.Disposition == scheduler.DispositionStarted && subRes.RunID != nil {
		return true, sse.CloneStringPtr(subRes.RunID)
	}
	return false, nil
}

func (s *Service) isSessionBusy(ctx context.Context, sessionID string) bool {
	if s.scheduler != nil && s.scheduler.ActiveRunID(sessionID) != nil {
		return true
	}
	r := s.db.ReaderQuery.Run
	cnt, err := r.WithContext(ctx).
		Where(r.SessionID.Eq(sessionID), r.Status.In(busySessionRunStatuses...)).
		Count()
	if err != nil {
		return true
	}
	return cnt > 0
}

func formatBotOfferAcceptedWakePrompt(offerID string, created *AtomicBotOfferCreatedBot, connectorIDs []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[System Receipt: Bot Offer Accepted]\nOffer %s was approved by the owner. Created Bot %q (id: %s).", offerID, created.BotName, created.BotID)
	if len(connectorIDs) > 0 {
		fmt.Fprintf(&b, " Granted connector access: %s.", strings.Join(connectorIDs, ", "))
	}
	b.WriteString("\nContinue your next step with the newly created Bot.")
	return b.String()
}

func (s *Service) lockOffer(sessionID, offerID string) func() {
	return s.offerLocks.Lock(offerLockKey{sessionID: sessionID, offerID: offerID})
}

func (s *Service) invokeBotOfferResolvedHook(ctx context.Context, ev BotOfferResolvedEvent) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.WarnContext(ctx, "bot offer resolved hook panicked; ignoring best-effort notification",
				"offer_id", ev.OfferID, "session_id", ev.SessionID, "panic", r)
		}
	}()
	s.onBotOfferResolved(ctx, ev)
}

func resolveOfferHarness(reqHarness *sse.HarnessID, botDefault *string, sessionHarness string) sse.HarnessID {
	if reqHarness != nil && sse.IsValidHarnessID(string(*reqHarness)) {
		return *reqHarness
	}
	if botDefault != nil && sse.IsValidHarnessID(*botDefault) {
		return sse.HarnessID(*botDefault)
	}
	return sse.NormalizeHarnessID(sessionHarness)
}

// resolveProjectRefs resolves caller-supplied project IDs or case-insensitive
// project names via a targeted WHERE query (avoiding a full projects table scan).
func (s *Service) resolveProjectRefs(ctx context.Context, rawRefs []string) ([]string, error) {
	cleaned := dedupeTrimmed(rawRefs)
	if len(cleaned) == 0 {
		return []string{}, nil
	}
	lowerRefs := make([]string, len(cleaned))
	for i, r := range cleaned {
		lowerRefs[i] = strings.ToLower(r)
	}
	var rows []struct {
		ID   string
		Name string
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Project{}).
		Select("id, name").
		Where("id IN ? OR LOWER(name) IN ?", cleaned, lowerRefs).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]struct{}, len(rows))
	byName := make(map[string]string, len(rows))
	for _, p := range rows {
		byID[p.ID] = struct{}{}
		byName[strings.ToLower(p.Name)] = p.ID
	}
	out := make([]string, 0, len(cleaned))
	seen := make(map[string]struct{}, len(cleaned))
	for _, ref := range cleaned {
		target := ref
		if _, ok := byID[ref]; !ok {
			if mapped, ok2 := byName[strings.ToLower(ref)]; ok2 {
				target = mapped
			}
		}
		if _, dup := seen[target]; !dup {
			seen[target] = struct{}{}
			out = append(out, target)
		}
	}
	return out, nil
}

// validateOfferConnectorIDs deduplicates connector IDs and confirms that every
// referenced connector exists in SQLite before persisting or accepting an offer.
func (s *Service) validateOfferConnectorIDs(ctx context.Context, rawIDs []string) ([]string, error) {
	cleaned := dedupeTrimmed(rawIDs)
	if len(cleaned) == 0 {
		return []string{}, nil
	}
	c := s.db.ReaderQuery.Connector
	rows, err := c.WithContext(ctx).Select(c.ID).Where(c.ID.In(cleaned...)).Find()
	if err != nil {
		return nil, fmt.Errorf("validate offer connector_ids: %w", err)
	}
	found := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		found[row.ID] = struct{}{}
	}
	for _, cid := range cleaned {
		if _, ok := found[cid]; !ok {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", cid))
		}
	}
	return cleaned, nil
}

func dedupeTrimmed(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		t := strings.TrimSpace(item)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

func trimOptionalPtr(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	if t == "" {
		return nil
	}
	return &t
}
