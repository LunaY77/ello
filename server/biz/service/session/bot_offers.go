package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Canonical system.notice codes for inline bot creation offers.
const (
	BotCreateOfferCode         = "bot.create_offer"
	BotCreateOfferResolvedCode = "bot.create_offer.resolved"
)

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

// CreateBotOffer persists a pending inline bot creation proposal into the
// session's JSONL v4 journal without silently creating any bot entity, and
// broadcasts a system.notice event on EventBus.
func (s *Service) CreateBotOffer(
	ctx context.Context,
	sessionID, proposerBotID string,
	runID *string,
	req BotCreateOfferRequest,
) (*BotCreateOfferResponse, error) {
	cleanName, err := validateOfferBotName(req.Name)
	if err != nil {
		return nil, err
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	proposerName, proposal := s.buildOfferProposal(ctx, proposerBotID, sessRow.HarnessID, cleanName, req)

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
		_, _ = s.bus.Publish(sessionID, EventSystemNotice, NormalizeHarnessID(sessRow.HarnessID), runID, botOfferNoticeEventPayload{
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

func (s *Service) buildOfferProposal(
	ctx context.Context,
	proposerBotID, sessionHarness, cleanName string,
	req BotCreateOfferRequest,
) (string, BotCreateOfferProposal) {
	proposerName := proposerBotID
	var botDefaultHarness, botDefaultModel *string
	if botRow, bErr := s.requireBot(ctx, proposerBotID); bErr == nil {
		proposerName = botRow.Name
		dh := botRow.DefaultHarnessID
		botDefaultHarness = &dh
		botDefaultModel = botRow.DefaultModel
	}
	inheritedHarness := resolveOfferHarness(req.DefaultHarnessID, botDefaultHarness, sessionHarness)
	inheritedModel := req.DefaultModel
	if inheritedModel == nil && req.DefaultHarnessID == nil {
		inheritedModel = botDefaultModel
	}
	tools := BotOfferToolsConfig{Web: true, Browser: true, Terminal: true}
	if req.ToolsConfig != nil {
		tools = *req.ToolsConfig
	}
	if inheritedHarness == HarnessAgy {
		tools.Web = true
	}
	effort := strings.TrimSpace(req.DefaultEffort)
	if effort == "" {
		effort = "medium"
	}
	permMode := strings.TrimSpace(req.DefaultPermissionMode)
	if permMode == "" {
		permMode = "accept_edits"
	}
	return proposerName, BotCreateOfferProposal{
		Name:                  cleanName,
		Role:                  strings.TrimSpace(req.Role),
		AvatarRef:             trimOptionalPtr(req.AvatarRef),
		InitialSoul:           strings.TrimSpace(req.InitialSoul),
		DefaultHarnessID:      inheritedHarness,
		DefaultModel:          trimOptionalPtr(inheritedModel),
		DefaultEffort:         effort,
		DefaultFast:           req.DefaultFast,
		DefaultPermissionMode: permMode,
		ProjectIDs:            s.resolveProjectRefs(ctx, req.ProjectIDs),
		ToolsConfig:           tools,
		ConnectorIDs:          dedupeTrimmed(req.ConnectorIDs),
	}
}

// ResolveBotOffer persists the user's resolution (created / dismissed / pending)
// for an inline bot offer card (POST /v1/sessions/{sid}/bot-offers/{offer_id}).
func (s *Service) ResolveBotOffer(
	ctx context.Context,
	sessionID, offerID string,
	req ResolveBotOfferRequest,
) (*ResolveBotOfferResponse, error) {
	cleanOfferID := strings.TrimSpace(offerID)
	if cleanOfferID == "" {
		return nil, errno.InvalidRequest.WithMessage("offer_id must not be empty.")
	}
	if req.Status != BotOfferPending && req.Status != BotOfferCreated && req.Status != BotOfferDismissed {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported bot offer status %q.", req.Status))
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	resolvedAt := s.db.NowISO()
	createdBotID := trimOptionalPtr(req.CreatedBotID)
	createdBotName := trimOptionalPtr(req.CreatedBotName)
	createdBotAvatar := trimOptionalPtr(req.CreatedBotAvatarRef)

	node, err := s.journal.AppendNotice(ctx, sessionID, BotCreateOfferResolvedCode, fmt.Sprintf("Bot offer %s updated to %s.", cleanOfferID, req.Status), botOfferResolvedNoticeMeta{
		OfferID:             cleanOfferID,
		Status:              string(req.Status),
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil)
	if err != nil {
		return nil, err
	}

	if s.bus != nil && !s.bus.IsClosed() {
		_, _ = s.bus.Publish(sessionID, EventSystemNotice, NormalizeHarnessID(sessRow.HarnessID), nil, botOfferResolvedEventPayload{
			Code:         BotCreateOfferResolvedCode,
			OfferID:      cleanOfferID,
			Status:       string(req.Status),
			CreatedBotID: createdBotID,
			NodeID:       node.NodeID,
			Seq:          node.Seq,
		})
	}
	return &ResolveBotOfferResponse{
		OfferID:             cleanOfferID,
		SessionID:           sessionID,
		NodeID:              node.NodeID,
		Seq:                 node.Seq,
		Status:              req.Status,
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil
}

func validateOfferBotName(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" || strings.HasPrefix(clean, "@") || len([]rune(clean)) > 64 {
		return "", errno.InvalidBotName.WithMessage("Bot offer name must be 1..64 chars without '@' prefix.")
	}
	for _, r := range clean {
		if r < 0x20 || r == 0x7f {
			return "", errno.InvalidBotName.WithMessage("Bot offer name contains forbidden control characters.")
		}
	}
	return clean, nil
}

func resolveOfferHarness(reqHarness *HarnessID, botDefault *string, sessionHarness string) HarnessID {
	if reqHarness != nil && IsValidHarnessID(string(*reqHarness)) {
		return *reqHarness
	}
	if botDefault != nil && IsValidHarnessID(*botDefault) {
		return HarnessID(*botDefault)
	}
	return NormalizeHarnessID(sessionHarness)
}

func (s *Service) resolveProjectRefs(ctx context.Context, rawRefs []string) []string {
	cleaned := dedupeTrimmed(rawRefs)
	if len(cleaned) == 0 {
		return []string{}
	}
	projects, err := s.db.ReaderQuery.Project.WithContext(ctx).Find()
	if err != nil {
		return cleaned
	}
	byID := make(map[string]struct{}, len(projects))
	byName := make(map[string]string, len(projects))
	for _, p := range projects {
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
	return out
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
