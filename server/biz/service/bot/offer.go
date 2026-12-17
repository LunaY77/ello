package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	validOfferHarnessIDs = map[string]struct{}{
		"native": {}, "claude": {}, "codex": {}, "agy": {}, "antigravity": {},
	}
	validOfferEfforts = map[string]struct{}{
		"none": {}, "minimal": {}, "low": {}, "medium": {},
		"high": {}, "xhigh": {}, "max": {}, "ultra": {},
	}
)

const (
	maxOfferRoleRunes         = 500
	maxOfferAvatarRefRunes    = 256
	maxOfferInitialSoulRunes  = 8000
	maxOfferDefaultModelRunes = 128
)

// OfferToolsConfig aligns proposed tool capability toggles with CreateOfferProposal.
type OfferToolsConfig struct {
	Web      bool `json:"web"`
	Browser  bool `json:"browser"`
	Terminal bool `json:"terminal"`
}

// CreateOfferProposal is the normalized pending Bot offer payload.
type CreateOfferProposal struct {
	Name                  string           `json:"name"`
	Role                  string           `json:"role"`
	AvatarRef             *string          `json:"avatar_ref"`
	InitialSoul           string           `json:"initial_soul"`
	DefaultHarnessID      string           `json:"default_harness_id"`
	DefaultModel          *string          `json:"default_model"`
	DefaultEffort         string           `json:"default_effort"`
	DefaultFast           bool             `json:"default_fast"`
	DefaultPermissionMode string           `json:"default_permission_mode"`
	ProjectIDs            []string         `json:"project_ids"`
	ToolsConfig           OfferToolsConfig `json:"tools_config"`
	ConnectorIDs          []string         `json:"connector_ids"`
}

// CreateBotOfferInput captures parameters for POST /internal/v1/bots/offer.
type CreateBotOfferInput struct {
	SessionID             string
	ProposerBotID         string
	RunID                 *string
	Name                  string
	Role                  string
	AvatarRef             *string
	InitialSoul           string
	DefaultHarnessID      *string
	DefaultModel          *string
	DefaultEffort         string
	DefaultFast           bool
	DefaultPermissionMode string
	ProjectIDs            []string
	ToolsConfig           *OfferToolsConfig
	ConnectorIDs          []string
}

// CreateOfferResult is the strongly typed receipt returned by CreateBotOffer.
type CreateOfferResult struct {
	OfferID         string              `json:"offer_id"`
	SessionID       string              `json:"session_id"`
	NodeID          string              `json:"node_id"`
	Seq             int64               `json:"seq"`
	ProposerBotID   string              `json:"proposer_bot_id"`
	ProposerBotName string              `json:"proposer_bot_name"`
	Proposal        CreateOfferProposal `json:"proposal"`
	Status          string              `json:"status"`
	CreatedBotID    *string             `json:"created_bot_id"`
	OfferedAt       string              `json:"offered_at"`
}

// CreateBotOffer validates a Bot creation proposal from an active Run and emits
// a pending bot.create_offer notice without ever silently creating a Bot row.
func (s *Service) CreateBotOffer(ctx context.Context, in CreateBotOfferInput) (*CreateOfferResult, error) {
	proposal, err := normalizeBotOfferProposal(in)
	if err != nil {
		return nil, err
	}
	sessRow, err := s.db.ReaderQuery.Session.WithContext(ctx).Where(s.db.ReaderQuery.Session.ID.Eq(in.SessionID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q was not found.", in.SessionID))
		}
		return nil, err
	}
	proposerRow, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(in.ProposerBotID)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("load proposer bot %q: %w", in.ProposerBotID, err)
	}
	proposerName := in.ProposerBotID
	if proposerRow != nil {
		proposerName = proposerRow.Name
	}

	applyOfferInheritance(&proposal, in, proposerRow, sessRow)
	resolvedProjects, err := s.resolveProjectRefs(ctx, in.ProjectIDs)
	if err != nil {
		return nil, err
	}
	proposal.ProjectIDs = resolvedProjects

	offerID := "offer_" + randomHex12()
	nodeID := "node_" + randomHex12()
	offeredAt := s.db.NowISO()
	var nextSeq int64

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cur, txErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(in.SessionID)).First()
		if txErr != nil {
			if errors.Is(txErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q was not found.", in.SessionID))
			}
			return nil, txErr
		}
		nextSeq = cur.LatestSeq + 1
		nextRev := cur.Revision + 1
		if _, err := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(in.SessionID)).
			UpdateSimple(
				tx.Session.LatestSeq.Value(nextSeq),
				tx.Session.Revision.Value(nextRev),
				tx.Session.UpdatedAt.Value(offeredAt),
			); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity: "session", Action: dal.ChangeActionUpdated, EntityID: in.SessionID,
			Scope:    map[string]string{"bot_id": in.ProposerBotID, "session_id": in.SessionID},
			Revision: &nextRev,
			Patch: sessionBotOfferPatch{
				Code:    "bot.create_offer",
				OfferID: offerID,
				NodeID:  nodeID,
				Seq:     nextSeq,
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}

	return &CreateOfferResult{
		OfferID:         offerID,
		SessionID:       in.SessionID,
		NodeID:          nodeID,
		Seq:             nextSeq,
		ProposerBotID:   in.ProposerBotID,
		ProposerBotName: proposerName,
		Proposal:        proposal,
		Status:          "pending",
		CreatedBotID:    nil,
		OfferedAt:       offeredAt,
	}, nil
}

func normalizeBotOfferProposal(in CreateBotOfferInput) (CreateOfferProposal, error) {
	name, err := ValidateBotName(in.Name)
	if err != nil {
		return CreateOfferProposal{}, err
	}
	if utf8.RuneCountInString(in.Role) > maxOfferRoleRunes {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("role length must be <= %d characters.", maxOfferRoleRunes))
	}
	if in.AvatarRef != nil && utf8.RuneCountInString(*in.AvatarRef) > maxOfferAvatarRefRunes {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("avatar_ref length must be <= %d characters.", maxOfferAvatarRefRunes))
	}
	if utf8.RuneCountInString(in.InitialSoul) > maxOfferInitialSoulRunes {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("initial_soul length must be <= %d characters.", maxOfferInitialSoulRunes))
	}
	if in.DefaultModel != nil && utf8.RuneCountInString(*in.DefaultModel) > maxOfferDefaultModelRunes {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("default_model length must be <= %d characters.", maxOfferDefaultModelRunes))
	}
	if in.DefaultHarnessID != nil {
		trimmedHarness := strings.TrimSpace(*in.DefaultHarnessID)
		if _, ok := validOfferHarnessIDs[trimmedHarness]; !ok {
			return CreateOfferProposal{}, errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid default_harness_id %q.", *in.DefaultHarnessID),
			)
		}
	}
	permMode := defaultIfEmpty(in.DefaultPermissionMode, "accept_edits")
	if _, ok := validBotPermModes[permMode]; !ok {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", permMode))
	}
	effort := defaultIfEmpty(in.DefaultEffort, "medium")
	if _, ok := validOfferEfforts[effort]; !ok {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_effort %q.", effort))
	}
	tools := OfferToolsConfig{Web: true, Browser: true, Terminal: true}
	if in.ToolsConfig != nil {
		tools = *in.ToolsConfig
	}
	return CreateOfferProposal{
		Name:                  name,
		Role:                  strings.TrimSpace(in.Role),
		AvatarRef:             trimOptionalStr(in.AvatarRef),
		InitialSoul:           strings.TrimSpace(in.InitialSoul),
		DefaultEffort:         effort,
		DefaultFast:           in.DefaultFast,
		DefaultPermissionMode: permMode,
		ProjectIDs:            []string{},
		ToolsConfig:           tools,
		ConnectorIDs:          cleanDedupeTrimmed(in.ConnectorIDs),
	}, nil
}

func applyOfferInheritance(p *CreateOfferProposal, in CreateBotOfferInput, proposer *model.Bot, sess *model.Session) {
	harness := "native"
	if in.DefaultHarnessID != nil {
		harness = strings.TrimSpace(*in.DefaultHarnessID)
	} else if proposer != nil && proposer.DefaultHarnessID != "" {
		if _, ok := validOfferHarnessIDs[proposer.DefaultHarnessID]; ok {
			harness = proposer.DefaultHarnessID
		}
	} else if sess != nil {
		if _, ok := validOfferHarnessIDs[sess.HarnessID]; ok {
			harness = sess.HarnessID
		}
	}
	p.DefaultHarnessID = harness
	if harness == "agy" || harness == "antigravity" {
		p.ToolsConfig.Web = true
	}
	modelRef := trimOptionalStr(in.DefaultModel)
	if modelRef == nil && in.DefaultHarnessID == nil && proposer != nil {
		modelRef = trimOptionalStr(proposer.DefaultModel)
	}
	p.DefaultModel = modelRef
}

// resolveProjectRefs resolves caller-supplied project IDs or case-insensitive
// project names via a targeted WHERE query (avoiding a full projects table scan).
func (s *Service) resolveProjectRefs(ctx context.Context, refs []string) ([]string, error) {
	cleaned := cleanDedupeTrimmed(refs)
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
	for _, r := range rows {
		byID[r.ID] = struct{}{}
		byName[strings.ToLower(r.Name)] = r.ID
	}
	resolved := make([]string, 0, len(cleaned))
	seen := make(map[string]struct{}, len(cleaned))
	for _, ref := range cleaned {
		target := ref
		if _, isID := byID[ref]; !isID {
			if mapped, ok := byName[strings.ToLower(ref)]; ok {
				target = mapped
			}
		}
		if _, dup := seen[target]; !dup {
			seen[target] = struct{}{}
			resolved = append(resolved, target)
		}
	}
	return resolved, nil
}

func cleanDedupeTrimmed(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, item := range in {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

func trimOptionalStr(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	if t == "" {
		return nil
	}
	return &t
}

func randomHex12() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
