package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ErrHomeSessionBusy is returned with HTTP 409 when resetting a Bot's Home Chat
// while active runs or pending inbox approvals exist and force_stop is false.
var ErrHomeSessionBusy = errno.New(
	40921,
	"HOME_SESSION_BUSY",
	http.StatusConflict,
	false,
	"Home session has an active run or pending inbox items.",
)

var validOfferHarnessIDs = map[string]struct{}{
	"native": {}, "claude_code": {}, "codex": {}, "agy": {},
}

// HomeSessionResetInput configures atomic rotation of a Bot's Home Chat.
type HomeSessionResetInput struct {
	ExpectedRevision *int64
	ForceStop        bool
}

// SessionOverridesView mirrors SessionOverrides in docs/openapi.json.
type SessionOverridesView struct {
	Model          *string `json:"model"`
	Effort         *string `json:"effort"`
	Fast           *bool   `json:"fast"`
	PermissionMode *string `json:"permission_mode"`
	ComputerTarget *string `json:"computer_target"`
}

// SessionEffectiveConfigView mirrors SessionEffectiveConfig in docs/openapi.json.
type SessionEffectiveConfigView struct {
	Model          *string `json:"model"`
	FallbackModel  *string `json:"fallback_model"`
	Effort         string  `json:"effort"`
	Fast           bool    `json:"fast"`
	PermissionMode string  `json:"permission_mode"`
	ComputerTarget string  `json:"computer_target"`
}

// SessionContextStatsView mirrors SessionContextStats in docs/openapi.json.
type SessionContextStatsView struct {
	Tokens     int64          `json:"tokens"`
	PrevTokens int64          `json:"prev_tokens"`
	Window     int64          `json:"window"`
	Breakdown  map[string]int `json:"breakdown"`
}

// SideChatSummaryView mirrors SideChatSummary in docs/openapi.json.
type SideChatSummaryView struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	ForkedAtNodeID *string `json:"forked_at_node_id"`
	UpdatedAt      string  `json:"updated_at"`
}

// ActiveRunSummaryView mirrors ActiveRunSummary in docs/openapi.json.
type ActiveRunSummaryView struct {
	RunID     string  `json:"run_id"`
	Status    string  `json:"status"`
	StartedAt *string `json:"started_at"`
}

// SessionView matches SessionResponse in docs/openapi.json.
type SessionView struct {
	ID                  string                     `json:"id"`
	SessionKind         string                     `json:"session_kind"`
	BotID               string                     `json:"bot_id"`
	BotName             string                     `json:"bot_name"`
	ProjectID           *string                    `json:"project_id"`
	WorktreeID          *string                    `json:"worktree_id"`
	Branch              *string                    `json:"branch"`
	HarnessID           string                     `json:"harness_id"`
	HarnessRefValid     bool                       `json:"harness_ref_valid"`
	Title               string                     `json:"title"`
	Pinned              bool                       `json:"pinned"`
	Muted               bool                       `json:"muted"`
	Ephemeral           bool                       `json:"ephemeral"`
	ArchivedAt          *string                    `json:"archived_at"`
	ParentSessionID     *string                    `json:"parent_session_id"`
	ParentCallID        *string                    `json:"parent_call_id"`
	ForkedFromSessionID *string                    `json:"forked_from_session_id"`
	ForkedAtNodeID      *string                    `json:"forked_at_node_id"`
	LatestSeq           int64                      `json:"latest_seq"`
	LastReadSeq         int64                      `json:"last_read_seq"`
	UnreadCount         int64                      `json:"unread_count"`
	Revision            int64                      `json:"revision"`
	CreatedAt           string                     `json:"created_at"`
	UpdatedAt           string                     `json:"updated_at"`
	Overrides           SessionOverridesView       `json:"overrides"`
	EffectiveConfig     SessionEffectiveConfigView `json:"effective_config"`
	Context             SessionContextStatsView    `json:"context"`
	ActiveRun           *ActiveRunSummaryView      `json:"active_run"`
	QueuedCount         int                        `json:"queued_count"`
	SideChats           []SideChatSummaryView      `json:"side_chats"`
	LastSuggestion      *string                    `json:"last_suggestion"`
	CLIResumeCommand    *string                    `json:"cli_resume_command"`
}

// HomeSessionResetResult is returned by Service.ResetHomeSession.
type HomeSessionResetResult struct {
	Session           SessionView `json:"session"`
	ArchivedSessionID string      `json:"archived_session_id"`
}

// ResetHomeSession atomically archives botID's current active Home Chat and
// creates a fresh Home Chat inside BEGIN IMMEDIATE, enforcing optimistic locking
// and busy checks unless ForceStop is true.
func (s *Service) ResetHomeSession(
	ctx context.Context,
	botID string,
	in HomeSessionResetInput,
) (*HomeSessionResetResult, error) {
	if in.ExpectedRevision != nil && *in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	newSessionID, err := constants.NewPrefixedID(constants.PrefixSession)
	if err != nil {
		return nil, fmt.Errorf("generate home session id: %w", err)
	}
	now := s.db.NowISO()
	var (
		botRow      *model.Bot
		archivedID  string
		createdHome *model.Session
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		bRow, oldHome, events, txErr := s.rotateHomeSessionInTx(ctx, tx, botID, newSessionID, in, now)
		if txErr != nil {
			return nil, txErr
		}
		botRow = bRow
		archivedID = oldHome.ID
		createdHome = &model.Session{
			ID:          newSessionID,
			SessionKind: "home",
			BotID:       bRow.ID,
			HarnessID:   bRow.DefaultHarnessID,
			Title:       bRow.Name,
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	return &HomeSessionResetResult{
		Session:           buildSessionView(createdHome, botRow),
		ArchivedSessionID: archivedID,
	}, nil
}

func (s *Service) rotateHomeSessionInTx(
	ctx context.Context,
	tx *query.Query,
	botID, newSessionID string,
	in HomeSessionResetInput,
	now string,
) (*model.Bot, *model.Session, []dal.OutboxEvent, error) {
	bRow, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, nil, nil, err
	}
	if bRow.ArchivedAt != nil {
		return nil, nil, nil, errno.BotArchived.WithMessage(fmt.Sprintf("Archived bot %q cannot reset home session.", botID))
	}
	oldHome, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Eq("home"), tx.Session.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Home session for bot %q was not found.", botID))
		}
		return nil, nil, nil, err
	}
	if in.ExpectedRevision != nil && oldHome.Revision != *in.ExpectedRevision {
		return nil, nil, nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Home session %q revision mismatch: expected %d, current %d.", oldHome.ID, *in.ExpectedRevision, oldHome.Revision),
		)
	}
	if err := checkAndClearHomeBusyInTx(ctx, tx, oldHome.ID, in.ForceStop, now); err != nil {
		return nil, nil, nil, err
	}

	nextOldRev := oldHome.Revision + 1
	res, err := tx.Session.WithContext(ctx).
		Where(tx.Session.ID.Eq(oldHome.ID), tx.Session.Revision.Eq(oldHome.Revision), tx.Session.ArchivedAt.IsNull()).
		Updates(map[string]any{"archived_at": now, "revision": nextOldRev, "updated_at": now})
	if err != nil {
		return nil, nil, nil, err
	}
	if res.RowsAffected == 0 {
		return nil, nil, nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Home session %q was modified concurrently.", oldHome.ID))
	}
	newHome := &model.Session{
		ID:          newSessionID,
		SessionKind: "home",
		BotID:       bRow.ID,
		HarnessID:   bRow.DefaultHarnessID,
		Title:       bRow.Name,
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := tx.Session.WithContext(ctx).Create(newHome); err != nil {
		return nil, nil, nil, err
	}
	newRev := int64(1)
	events := []dal.OutboxEvent{
		{
			Entity: "session", Action: dal.ChangeActionStateChanged, EntityID: oldHome.ID,
			Scope: map[string]string{"bot_id": bRow.ID, "session_id": oldHome.ID}, Revision: &nextOldRev,
			Patch: map[string]any{"archived_at": now},
		},
		{
			Entity: "session", Action: dal.ChangeActionCreated, EntityID: newSessionID,
			Scope: map[string]string{"bot_id": bRow.ID, "session_id": newSessionID}, Revision: &newRev,
			Patch: map[string]any{"session_kind": "home", "title": bRow.Name},
		},
	}
	return bRow, oldHome, events, nil
}

func checkAndClearHomeBusyInTx(ctx context.Context, tx *query.Query, sessionID string, forceStop bool, now string) error {
	activeRuns, err := tx.Run.WithContext(ctx).
		Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In("running", "waiting_for_user", "queued")).
		Count()
	if err != nil {
		return err
	}
	pendingInbox, err := tx.InboxItem.WithContext(ctx).
		Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(InboxStatePending))).
		Count()
	if err != nil {
		return err
	}
	if (activeRuns > 0 || pendingInbox > 0) && !forceStop {
		return ErrHomeSessionBusy.WithMessage(
			fmt.Sprintf("Home session %q has an active run or pending inbox items.", sessionID),
		).WithDetails(map[string]string{"session_id": sessionID})
	}
	if !forceStop {
		return nil
	}
	if activeRuns > 0 {
		if _, err := tx.Run.WithContext(ctx).
			Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In("running", "waiting_for_user", "queued")).
			Updates(map[string]any{"status": "cancelled", "ended_at": now}); err != nil {
			return err
		}
	}
	if pendingInbox > 0 {
		if _, err := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(InboxStatePending))).
			Updates(map[string]any{
				"state": string(InboxStateIgnored), "decided_via": "system",
				"resolved_at": now, "revision": gorm.Expr("revision + 1"),
			}); err != nil {
			return err
		}
	}
	return nil
}

func buildSessionView(sess *model.Session, bRow *model.Bot) SessionView {
	permMode := bRow.DefaultPermissionMode
	if permMode == "" || permMode == "inherit" {
		permMode = "accept_edits"
	}
	unread := sess.LatestSeq - sess.LastReadSeq
	if unread < 0 {
		unread = 0
	}
	return SessionView{
		ID:              sess.ID,
		SessionKind:     sess.SessionKind,
		BotID:           bRow.ID,
		BotName:         bRow.Name,
		ProjectID:       sess.ProjectID,
		WorktreeID:      sess.WorktreeID,
		HarnessID:       sess.HarnessID,
		HarnessRefValid: sess.HarnessRefStale == 0,
		Title:           sess.Title,
		Pinned:          sess.Pinned != 0,
		Muted:           sess.Muted != 0,
		Ephemeral:       sess.Ephemeral != 0,
		ArchivedAt:      sess.ArchivedAt,
		LatestSeq:       sess.LatestSeq,
		LastReadSeq:     sess.LastReadSeq,
		UnreadCount:     unread,
		Revision:        sess.Revision,
		CreatedAt:       sess.CreatedAt,
		UpdatedAt:       sess.UpdatedAt,
		Overrides:       SessionOverridesView{},
		EffectiveConfig: SessionEffectiveConfigView{
			Model:          bRow.DefaultModel,
			FallbackModel:  bRow.FallbackModel,
			Effort:         bRow.DefaultEffort,
			Fast:           bRow.DefaultFast != 0,
			PermissionMode: permMode,
			ComputerTarget: bRow.ComputerTarget,
		},
		Context:   SessionContextStatsView{Breakdown: map[string]int{}},
		SideChats: []SideChatSummaryView{},
	}
}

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
	proposal, err := s.normalizeBotOfferProposal(ctx, in)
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
	proposerRow, _ := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(in.ProposerBotID)).First()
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
		if _, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(in.SessionID)).Updates(map[string]any{
			"latest_seq": nextSeq, "revision": nextRev, "updated_at": offeredAt,
		}); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity: "session", Action: dal.ChangeActionUpdated, EntityID: in.SessionID,
			Scope:    map[string]string{"bot_id": in.ProposerBotID, "session_id": in.SessionID},
			Revision: &nextRev,
			Patch:    map[string]any{"code": "bot.create_offer", "offer_id": offerID, "node_id": nodeID, "seq": nextSeq},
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

func (s *Service) normalizeBotOfferProposal(_ context.Context, in CreateBotOfferInput) (CreateOfferProposal, error) {
	name, err := ValidateBotName(in.Name)
	if err != nil {
		return CreateOfferProposal{}, err
	}
	permMode := defaultIfEmpty(in.DefaultPermissionMode, "accept_edits")
	if _, ok := validBotPermModes[permMode]; !ok {
		return CreateOfferProposal{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", permMode))
	}
	effort := defaultIfEmpty(in.DefaultEffort, "medium")
	tools := OfferToolsConfig{Web: true, Browser: true, Terminal: true}
	if in.ToolsConfig != nil {
		tools = *in.ToolsConfig
	}
	connectors := cleanDedupeTrimmed(in.ConnectorIDs)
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
		ConnectorIDs:          connectors,
	}, nil
}

func applyOfferInheritance(p *CreateOfferProposal, in CreateBotOfferInput, proposer *model.Bot, sess *model.Session) {
	harness := "native"
	if in.DefaultHarnessID != nil && strings.TrimSpace(*in.DefaultHarnessID) != "" {
		if _, ok := validOfferHarnessIDs[strings.TrimSpace(*in.DefaultHarnessID)]; ok {
			harness = strings.TrimSpace(*in.DefaultHarnessID)
		}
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
	if harness == "agy" {
		p.ToolsConfig.Web = true
	}
	modelRef := trimOptionalStr(in.DefaultModel)
	if modelRef == nil && in.DefaultHarnessID == nil && proposer != nil {
		modelRef = trimOptionalStr(proposer.DefaultModel)
	}
	p.DefaultModel = modelRef
}

func (s *Service) resolveProjectRefs(ctx context.Context, refs []string) ([]string, error) {
	cleaned := cleanDedupeTrimmed(refs)
	if len(cleaned) == 0 {
		return []string{}, nil
	}
	rows, err := s.db.ReaderQuery.Project.WithContext(ctx).
		Select(s.db.ReaderQuery.Project.ID, s.db.ReaderQuery.Project.Name).
		Find()
	if err != nil {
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
