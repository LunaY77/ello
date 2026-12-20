package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// --- Inline bot creation offers ---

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
	ProposerBotID   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Proposal        BotCreateOfferProposal `json:"proposal"`
	Status          string                 `json:"status"`
	CreatedBotID    *string                `json:"created_bot_id"`
	OfferedAt       string                 `json:"offered_at"`
}

type botOfferResolvedNoticeMeta struct {
	OfferID             string  `json:"offer_id"`
	Status              string  `json:"status"`
	CreatedBotID        *string `json:"created_bot_id"`
	CreatedBotName      *string `json:"created_bot_name"`
	CreatedBotAvatarRef *string `json:"created_bot_avatar_ref"`
	ResolvedAt          string  `json:"resolved_at"`
}

type storedBotOfferState struct {
	offer        *botCreateOfferNoticeMeta
	resolved     *botOfferResolvedNoticeMeta
	resolvedNode *daljournal.Record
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
		permMode = "accept_edits"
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

// CreateBotOffer persists a pending inline bot creation proposal into the
// session's JSONL v4 journal without silently creating any bot entity, and
// broadcasts a system.notice event on EventBus.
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
	// Pre-validate case-insensitive duplicate Bot name so proposing an already
	// existing Bot name fails immediately with 409 CONFLICT instead of deferring
	// the conflict until owner acceptance.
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
	node, err := s.journal.AppendNotice(ctx, sessionID, BotCreateOfferCode, fmt.Sprintf("Proposed creating bot %s.", proposal.Name), botCreateOfferNoticeMeta{
		OfferID:         offerID,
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
		_, _ = s.bus.Publish(sessionID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), runID, sse.BotOfferNoticeEventPayload{
			Code:    BotCreateOfferCode,
			OfferID: offerID,
			NodeID:  node.NodeID,
			Seq:     node.Seq,
		})
	}
	return &BotCreateOfferResponse{
		OfferID:         offerID,
		SessionID:       sessionID,
		NodeID:          node.NodeID,
		Seq:             node.Seq,
		ProposerBotID:   proposerBotID,
		ProposerBotName: proposerName,
		Proposal:        proposal,
		Status:          BotOfferPending,
		OfferedAt:       offeredAt,
	}, nil
}

// BotOfferCancelled is the canonical status for an offer withdrawn by its proposer.
const BotOfferCancelled BotOfferStatus = "cancelled"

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

// CancelBotOffer withdraws a pending inline bot creation offer proposed in
// sessionID by callerBotID, appending a bot.create_offer.resolved notice with
// status="cancelled" and broadcasting it over EventBus.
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

	state, err := s.loadBotOfferState(ctx, sessRow.ID, cleanOfferID)
	if err != nil {
		return nil, err
	}
	if state.offer == nil {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found in session %q.", cleanOfferID, sessRow.ID))
	}
	if callerBotID != "" && state.offer.ProposerBotID != "" && state.offer.ProposerBotID != callerBotID {
		return nil, errno.Forbidden.WithMessage(fmt.Sprintf("Bot %q cannot cancel offer %q proposed by another bot.", callerBotID, cleanOfferID))
	}
	if state.resolved != nil && strings.TrimSpace(state.resolved.Status) != "" && state.resolved.Status != string(BotOfferPending) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Bot offer %q is already in terminal state %q and cannot be cancelled.", cleanOfferID, state.resolved.Status),
		)
	}
	_ = strings.TrimSpace(reason)
	return s.persistBotOfferResolution(ctx, sessRow, cleanOfferID, BotOfferCancelled, nil, nil, nil, state.offer.ProposerBotID)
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
	inheritedModel := req.DefaultModel
	if inheritedModel == nil && validated.harness == nil {
		inheritedModel = botDefaultModel
	}
	tools := BotOfferToolsConfig{Web: true, Browser: true, Terminal: true}
	if req.ToolsConfig != nil {
		tools = *req.ToolsConfig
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
		DefaultModel:          trimOptionalPtr(inheritedModel),
		DefaultEffort:         validated.effort,
		DefaultFast:           req.DefaultFast,
		DefaultPermissionMode: validated.permissionMode,
		ProjectIDs:            projectIDs,
		ToolsConfig:           tools,
		ConnectorIDs:          connectorIDs,
	}, nil
}

// ResolveBotOffer resolves an inline bot offer card (POST /v1/sessions/{sid}/bot-offers/{offer_id}).
//
// Two compatible modes are supported:
//  1. Atomic server-side approval (action == "accept"|"approve" or status == "accepted"
//     without a pre-supplied created_bot_id): under a per-offer single-flight mutex,
//     creates the Bot from the proposal (+ optional overrides), grants all requested
//     connector ACLs (rolling back the Bot if any grant fails), records the terminal
//     resolution in the session journal + SSE + proposer mailbox, and wakes the
//     originating session if it is currently idle.
//  2. Backward-compatible resolution (status == "created" with created_bot_id, or
//     "dismissed"/"pending"): persists the resolution notice, emits SSE, and delivers
//     a non-blocking status receipt to the proposer mailbox without waking extra runs.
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
	return s.persistBotOfferResolution(ctx, sessRow, cleanOfferID, targetStatus, trimOptionalPtr(req.CreatedBotID), trimOptionalPtr(req.CreatedBotName), trimOptionalPtr(req.CreatedBotAvatarRef), "")
}

func normalizeResolveBotOfferIntent(req ResolveBotOfferRequest) (BotOfferStatus, bool, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	rawStatus := strings.ToLower(strings.TrimSpace(string(req.Status)))
	if action == "" && rawStatus == "" {
		return "", false, errno.ValidationError.WithMessage("Either action or status is required.")
	}
	if rawStatus != "" {
		switch BotOfferStatus(rawStatus) {
		case BotOfferPending, BotOfferCreated, BotOfferAccepted, BotOfferDismissed:
		default:
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported bot offer status %q.", req.Status))
		}
	}
	preCreatedID := trimOptionalPtr(req.CreatedBotID)
	switch action {
	case "":
		st := BotOfferStatus(rawStatus)
		return st, st == BotOfferAccepted && preCreatedID == nil, nil
	case "accept", "approve":
		if rawStatus != "" && BotOfferStatus(rawStatus) != BotOfferAccepted && BotOfferStatus(rawStatus) != BotOfferCreated {
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Conflicting action %q and status %q.", req.Action, req.Status))
		}
		st := BotOfferAccepted
		if rawStatus != "" {
			st = BotOfferStatus(rawStatus)
		}
		return st, preCreatedID == nil, nil
	case "dismiss":
		if rawStatus != "" && BotOfferStatus(rawStatus) != BotOfferDismissed {
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Conflicting action %q and status %q.", req.Action, req.Status))
		}
		return BotOfferDismissed, false, nil
	case "reopen", "pending":
		if rawStatus != "" && BotOfferStatus(rawStatus) != BotOfferPending {
			return "", false, errno.ValidationError.WithMessage(fmt.Sprintf("Conflicting action %q and status %q.", req.Action, req.Status))
		}
		return BotOfferPending, false, nil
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

		offerState, err := s.loadBotOfferState(ctx, sessRow.ID, offerID)
		if err != nil {
			resolveErr = err
			return
		}
		if offerState.offer == nil {
			resolveErr = errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot offer %q was not found in session %q.", offerID, sessRow.ID))
			return
		}
		// Terminal-state idempotency guard: concurrent double-clicks or retries
		// return the already-created Bot without spawning duplicates.
		if offerState.resolved != nil &&
			(offerState.resolved.Status == string(BotOfferAccepted) || offerState.resolved.Status == string(BotOfferCreated)) &&
			offerState.resolved.CreatedBotID != nil && strings.TrimSpace(*offerState.resolved.CreatedBotID) != "" {
			woken := false
			var nodeID string
			var seq int64
			if offerState.resolvedNode != nil {
				nodeID = offerState.resolvedNode.NodeID
				seq = offerState.resolvedNode.Seq
			}
			resp = &ResolveBotOfferResponse{
				OfferID:             offerID,
				SessionID:           sessRow.ID,
				NodeID:              nodeID,
				Seq:                 seq,
				Status:              BotOfferStatus(offerState.resolved.Status),
				CreatedBotID:        sse.CloneStringPtr(offerState.resolved.CreatedBotID),
				CreatedBotName:      sse.CloneStringPtr(offerState.resolved.CreatedBotName),
				CreatedBotAvatarRef: sse.CloneStringPtr(offerState.resolved.CreatedBotAvatarRef),
				ResolvedAt:          offerState.resolved.ResolvedAt,
				SessionWoken:        &woken,
			}
			return
		}

		creator := s.getBotOfferCreator()
		if creator == nil {
			resolveErr = errno.ServiceUnavailable.WithMessage("Atomic bot offer creation port is not configured.")
			return
		}
		createIn, err := s.mergeOfferCreateInput(ctx, offerState.offer.Proposal, req.Override)
		if err != nil {
			resolveErr = err
			return
		}
		createdBot, err := creator.CreateBotForOffer(ctx, createIn)
		if err != nil {
			resolveErr = err
			return
		}

		createdID := createdBot.BotID
		createdName := createdBot.BotName
		persisted, err := s.persistBotOfferResolution(
			ctx, sessRow, offerID, targetStatus,
			&createdID, &createdName, sse.CloneStringPtr(createdBot.AvatarRef),
			offerState.offer.ProposerBotID,
		)
		if err != nil {
			resolveErr = err
			return
		}

		resp = persisted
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

func (s *Service) persistBotOfferResolution(
	ctx context.Context,
	sessRow *model.Session,
	cleanOfferID string,
	status BotOfferStatus,
	createdBotID, createdBotName, createdBotAvatar *string,
	knownProposerBotID string,
) (*ResolveBotOfferResponse, error) {
	resolvedAt := s.db.NowISO()
	node, err := s.journal.AppendNotice(ctx, sessRow.ID, BotCreateOfferResolvedCode, fmt.Sprintf("Bot offer %s updated to %s.", cleanOfferID, status), botOfferResolvedNoticeMeta{
		OfferID:             cleanOfferID,
		Status:              string(status),
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil)
	if err != nil {
		return nil, err
	}

	if s.bus != nil && !s.bus.IsClosed() {
		_, _ = s.bus.Publish(sessRow.ID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), nil, sse.BotOfferResolvedEventPayload{
			Code:         BotCreateOfferResolvedCode,
			OfferID:      cleanOfferID,
			Status:       string(status),
			CreatedBotID: createdBotID,
			NodeID:       node.NodeID,
			Seq:          node.Seq,
		})
	}
	if s.onBotOfferResolved != nil && (status == BotOfferCreated || status == BotOfferAccepted || status == BotOfferDismissed) {
		proposerBotID := strings.TrimSpace(knownProposerBotID)
		if proposerBotID == "" {
			proposerBotID = s.findOfferProposerBotID(ctx, sessRow.ID, cleanOfferID, sessRow.BotID)
		}
		s.invokeBotOfferResolvedHook(ctx, BotOfferResolvedEvent{
			OfferID:        cleanOfferID,
			SessionID:      sessRow.ID,
			ProposerBotID:  proposerBotID,
			Status:         status,
			CreatedBotID:   createdBotID,
			CreatedBotName: createdBotName,
			ResolvedAt:     resolvedAt,
		})
	}
	return &ResolveBotOfferResponse{
		OfferID:             cleanOfferID,
		SessionID:           sessRow.ID,
		NodeID:              node.NodeID,
		Seq:                 node.Seq,
		Status:              status,
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil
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
		ToolsConfig:           &base.ToolsConfig,
		ConnectorIDs:          base.ConnectorIDs,
	}
	tools := base.ToolsConfig
	computerUse := false
	if ov != nil {
		if ov.Name != nil {
			req.Name = *ov.Name
		}
		if ov.Role != nil {
			req.Role = *ov.Role
		}
		if ov.AvatarRef != nil {
			req.AvatarRef = ov.AvatarRef
		}
		if ov.InitialSoul != nil {
			req.InitialSoul = *ov.InitialSoul
		}
		if ov.DefaultHarnessID != nil {
			req.DefaultHarnessID = ov.DefaultHarnessID
		}
		if ov.DefaultModel != nil {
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
		if ov.ToolsConfig != nil {
			if ov.ToolsConfig.Web != nil {
				tools.Web = *ov.ToolsConfig.Web
			}
			if ov.ToolsConfig.Browser != nil {
				tools.Browser = *ov.ToolsConfig.Browser
			}
			if ov.ToolsConfig.Terminal != nil {
				tools.Terminal = *ov.ToolsConfig.Terminal
			}
			if ov.ToolsConfig.ComputerUse != nil {
				computerUse = *ov.ToolsConfig.ComputerUse
			}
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
		ToolsConfig:           tools,
		ComputerUse:           computerUse,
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
	key := sessionID + "::" + offerID
	s.offerLocksMu.Lock()
	if s.offerLocks == nil {
		s.offerLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := s.offerLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.offerLocks[key] = mu
	}
	s.offerLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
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

func (s *Service) loadBotOfferState(ctx context.Context, sessionID, offerID string) (storedBotOfferState, error) {
	_, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil {
		return storedBotOfferState{}, err
	}
	var st storedBotOfferState
	for _, rec := range recs {
		if rec == nil || rec.Kind != daljournal.KindSystemNotice {
			continue
		}
		var env struct {
			Code     string          `json:"code"`
			Metadata json.RawMessage `json:"metadata"`
		}
		if err := json.Unmarshal(rec.Data, &env); err != nil {
			continue
		}
		switch env.Code {
		case BotCreateOfferCode:
			var m botCreateOfferNoticeMeta
			if json.Unmarshal(env.Metadata, &m) == nil && m.OfferID == offerID {
				cp := m
				st.offer = &cp
			}
		case BotCreateOfferResolvedCode:
			var rm botOfferResolvedNoticeMeta
			if json.Unmarshal(env.Metadata, &rm) == nil && rm.OfferID == offerID {
				cp := rm
				st.resolved = &cp
				st.resolvedNode = rec
			}
		}
	}
	return st, nil
}

func (s *Service) findOfferProposerBotID(ctx context.Context, sessionID, offerID, fallbackBotID string) string {
	st, err := s.loadBotOfferState(ctx, sessionID, offerID)
	if err == nil && st.offer != nil {
		if pid := strings.TrimSpace(st.offer.ProposerBotID); pid != "" {
			return pid
		}
	}
	return fallbackBotID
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
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", cid))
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
