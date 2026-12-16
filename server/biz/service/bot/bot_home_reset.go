package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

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

// HomeSessionResetInput configures atomic rotation of a Bot's Home Chat.
type HomeSessionResetInput struct {
	ExpectedRevision *int64
	ForceStop        bool
	// Waiters optionally overrides the service's AskWaiterRegistry so blocked
	// POST /internal/v1/ask --wait callers wake immediately after ForceStop commits.
	Waiters *AskWaiterRegistry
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

type systemDismissedResolution struct {
	Outcome InboxResolutionOutcome `json:"outcome"`
	Reason  string                 `json:"reason"`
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
		ignoredRes  []*InboxResolutionResult
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		bRow, oldHome, clearedInbox, events, txErr := s.rotateHomeSessionInTx(ctx, tx, botID, newSessionID, in, now)
		if txErr != nil {
			return nil, txErr
		}
		botRow = bRow
		archivedID = oldHome.ID
		ignoredRes = clearedInbox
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
	waiters := in.Waiters
	if waiters == nil {
		waiters = s.waiters
	}
	if waiters != nil {
		for _, res := range ignoredRes {
			waiters.Notify(res.Item.ID, res)
		}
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
) (*model.Bot, *model.Session, []*InboxResolutionResult, []dal.OutboxEvent, error) {
	bRow, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, nil, nil, nil, err
	}
	if bRow.ArchivedAt != nil {
		return nil, nil, nil, nil, errno.BotArchived.WithMessage(fmt.Sprintf("Archived bot %q cannot reset home session.", botID))
	}
	oldHome, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Eq("home"), tx.Session.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Home session for bot %q was not found.", botID))
		}
		return nil, nil, nil, nil, err
	}
	if in.ExpectedRevision != nil && oldHome.Revision != *in.ExpectedRevision {
		return nil, nil, nil, nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Home session %q revision mismatch: expected %d, current %d.", oldHome.ID, *in.ExpectedRevision, oldHome.Revision),
		)
	}
	clearEvents, ignoredRes, err := checkAndClearHomeBusyInTx(ctx, tx, bRow.ID, oldHome.ID, in.ForceStop, now)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	nextOldRev := oldHome.Revision + 1
	res, err := tx.Session.WithContext(ctx).
		Where(tx.Session.ID.Eq(oldHome.ID), tx.Session.Revision.Eq(oldHome.Revision), tx.Session.ArchivedAt.IsNull()).
		UpdateSimple(
			tx.Session.ArchivedAt.Value(now),
			tx.Session.Revision.Value(nextOldRev),
			tx.Session.UpdatedAt.Value(now),
		)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if res.RowsAffected == 0 {
		return nil, nil, nil, nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Home session %q was modified concurrently.", oldHome.ID))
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
		return nil, nil, nil, nil, err
	}
	newRev := int64(1)
	events := make([]dal.OutboxEvent, 0, len(clearEvents)+2)
	events = append(events, clearEvents...)
	events = append(events,
		dal.OutboxEvent{
			Entity: "session", Action: dal.ChangeActionStateChanged, EntityID: oldHome.ID,
			Scope: map[string]string{"bot_id": bRow.ID, "session_id": oldHome.ID}, Revision: &nextOldRev,
			Patch: sessionArchivedPatch{ArchivedAt: now},
		},
		dal.OutboxEvent{
			Entity: "session", Action: dal.ChangeActionCreated, EntityID: newSessionID,
			Scope: map[string]string{"bot_id": bRow.ID, "session_id": newSessionID}, Revision: &newRev,
			Patch: sessionCreatedPatch{SessionKind: "home", Title: bRow.Name},
		},
	)
	return bRow, oldHome, ignoredRes, events, nil
}

func checkAndClearHomeBusyInTx(
	ctx context.Context,
	tx *query.Query,
	botID, sessionID string,
	forceStop bool,
	now string,
) ([]dal.OutboxEvent, []*InboxResolutionResult, error) {
	activeRuns, err := tx.Run.WithContext(ctx).
		Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In("running", "waiting_for_user", "queued")).
		Find()
	if err != nil {
		return nil, nil, err
	}
	pendingItems, err := tx.InboxItem.WithContext(ctx).
		Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(InboxStatePending))).
		Find()
	if err != nil {
		return nil, nil, err
	}
	if (len(activeRuns) > 0 || len(pendingItems) > 0) && !forceStop {
		return nil, nil, ErrHomeSessionBusy.WithMessage(
			fmt.Sprintf("Home session %q has an active run or pending inbox items.", sessionID),
		).WithDetails(map[string]string{"session_id": sessionID})
	}
	if !forceStop {
		return nil, nil, nil
	}
	events := make([]dal.OutboxEvent, 0, len(activeRuns)+len(pendingItems))
	runEvents, err := cancelHomeActiveRunsInTx(ctx, tx, botID, sessionID, activeRuns, now)
	if err != nil {
		return nil, nil, err
	}
	events = append(events, runEvents...)

	inboxEvents, ignoredRes, err := ignoreHomePendingInboxInTx(ctx, tx, sessionID, pendingItems, now)
	if err != nil {
		return nil, nil, err
	}
	events = append(events, inboxEvents...)
	return events, ignoredRes, nil
}

func cancelHomeActiveRunsInTx(
	ctx context.Context,
	tx *query.Query,
	botID, sessionID string,
	activeRuns []*model.Run,
	now string,
) ([]dal.OutboxEvent, error) {
	if len(activeRuns) == 0 {
		return nil, nil
	}
	if _, err := tx.Run.WithContext(ctx).
		Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In("running", "waiting_for_user", "queued")).
		UpdateSimple(
			tx.Run.Status.Value("cancelled"),
			tx.Run.EndedAt.Value(now),
		); err != nil {
		return nil, err
	}
	events := make([]dal.OutboxEvent, 0, len(activeRuns))
	for _, r := range activeRuns {
		events = append(events, dal.OutboxEvent{
			Entity:   "run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: r.ID,
			Scope:    map[string]string{"bot_id": botID, "session_id": sessionID},
			Patch:    runCancelledPatch{Status: "cancelled", EndedAt: now, Reason: "home_session_reset"},
		})
	}
	return events, nil
}

func ignoreHomePendingInboxInTx(
	ctx context.Context,
	tx *query.Query,
	sessionID string,
	pendingItems []*model.InboxItem,
	now string,
) ([]dal.OutboxEvent, []*InboxResolutionResult, error) {
	if len(pendingItems) == 0 {
		return nil, nil, nil
	}
	resBytes, err := marshalCanonicalJSON(systemDismissedResolution{
		Outcome: InboxOutcomeDismissed,
		Reason:  "home_session_reset",
	})
	if err != nil {
		return nil, nil, fmt.Errorf("marshal home reset inbox resolution: %w", err)
	}
	resStr := string(resBytes)
	resRaw := json.RawMessage(resBytes)
	via := "system"

	events := make([]dal.OutboxEvent, 0, len(pendingItems))
	results := make([]*InboxResolutionResult, 0, len(pendingItems))
	for _, row := range pendingItems {
		nextRev := row.Revision + 1
		if _, err := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.ID.Eq(row.ID), tx.InboxItem.State.Eq(string(InboxStatePending))).
			UpdateSimple(
				tx.InboxItem.State.Value(string(InboxStateIgnored)),
				tx.InboxItem.ResolutionJSON.Value(resStr),
				tx.InboxItem.DecidedVia.Value(via),
				tx.InboxItem.ResolvedAt.Value(now),
				tx.InboxItem.Revision.Value(nextRev),
			); err != nil {
			return nil, nil, err
		}
		row.State = string(InboxStateIgnored)
		row.ResolutionJSON = &resStr
		row.DecidedVia = &via
		row.ResolvedAt = &now
		row.Revision = nextRev
		events = append(events, dal.OutboxEvent{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessionID},
			Revision: &nextRev,
			Patch:    inboxStatePatch{State: InboxStateIgnored, Outcome: InboxOutcomeDismissed, Reason: "home_session_reset"},
		})
		results = append(results, &InboxResolutionResult{
			Item:       inboxRowToView(row),
			Outcome:    InboxOutcomeDismissed,
			Resolution: resRaw,
		})
	}
	return events, results, nil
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
