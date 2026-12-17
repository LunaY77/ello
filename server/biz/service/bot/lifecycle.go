package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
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

// Delete removes or archives a Bot following strict safety policies:
//   - mode="archive" (default): soft-archives the Bot and disables its workflows.
//   - mode="hard": rejects with errno.BotDeletePolicyViolation (400) unless either
//     ReassignToBotID is provided (different active Bot) or AllowOrphanArchive is true.
func (s *Service) Delete(ctx context.Context, botID string, opts DeleteBotOptions) (*DeleteBotResult, error) {
	mode := opts.Mode
	if mode == "" {
		mode = DeleteArchive
	}
	switch mode {
	case DeleteArchive:
		return s.archiveBot(ctx, botID, opts.ExpectedRevision)
	case DeleteHard:
		return s.hardDeleteBot(ctx, botID, opts)
	default:
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported bot delete mode %q.", mode))
	}
}

func (s *Service) archiveBot(ctx context.Context, botID string, expectedRev *int64) (*DeleteBotResult, error) {
	now := s.db.NowISO()
	var archivedAt string
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
			}
			return nil, fmt.Errorf("load bot for archive: %w", err)
		}
		targetRev := existing.Revision
		if expectedRev != nil {
			targetRev = *expectedRev
			if existing.Revision != targetRev {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
			}
		}
		archivedAt = now
		if existing.ArchivedAt != nil {
			archivedAt = *existing.ArchivedAt
		}
		nextRev := targetRev + 1
		res, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(targetRev)).
			UpdateSimple(
				tx.Bot.ArchivedAt.Value(archivedAt),
				tx.Bot.Enabled.Value(0),
				tx.Bot.Paused.Value(1),
				tx.Bot.Revision.Value(nextRev),
				tx.Bot.UpdatedAt.Value(now),
			)
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
		}
		if _, err := tx.Workflow.WithContext(ctx).
			Where(tx.Workflow.BotID.Eq(botID), tx.Workflow.Enabled.Eq(1)).
			UpdateSimple(tx.Workflow.Enabled.Value(0), tx.Workflow.UpdatedAt.Value(now)); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionStateChanged,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &nextRev,
			Patch:    botArchivedPatch{ArchivedAt: archivedAt, Enabled: false, Paused: true},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return &DeleteBotResult{
		BotID:       botID,
		Mode:        DeleteArchive,
		BotArchived: true,
		ArchivedAt:  &archivedAt,
	}, nil
}

func (s *Service) hardDeleteBot(ctx context.Context, botID string, opts DeleteBotOptions) (*DeleteBotResult, error) {
	if opts.ReassignToBotID == nil && !opts.AllowOrphanArchive {
		return nil, errno.BotDeletePolicyViolation.WithMessage(
			"Hard delete rejected: specify reassign_to_bot_id or allow_orphan_archive=true.",
		).WithDetails(map[string]string{"bot_id": botID, "mode": "hard"})
	}
	if opts.ReassignToBotID != nil && *opts.ReassignToBotID == botID {
		return nil, errno.BotDeletePolicyViolation.WithMessage(
			"reassign_to_bot_id must be a different bot.",
		).WithDetails(map[string]string{"bot_id": botID, "reassign_to_bot_id": *opts.ReassignToBotID})
	}

	var (
		res *DeleteBotResult
		err error
	)
	if opts.ReassignToBotID != nil {
		res, err = s.hardDeleteWithReassign(ctx, botID, *opts.ReassignToBotID, opts.ExpectedRevision)
	} else {
		res, err = s.hardDeleteOrphanArchive(ctx, botID, opts.ExpectedRevision)
	}
	if err != nil {
		return nil, err
	}
	if res.HardDeleted {
		if rmErr := s.sandbox.RemoveSubtree("bots/" + botID); rmErr != nil {
			s.logger.WarnContext(ctx, "bot: failed to remove bot sandbox directory after hard delete",
				"bot_id", botID, "error", rmErr)
		}
		s.memory.ForgetBot(botID)
	}
	return res, nil
}

func checkHardDeletePreconditionsInTx(ctx context.Context, tx *query.Query, botID string, expectedRev *int64) (*model.Bot, error) {
	existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("load bot for hard delete: %w", err)
	}
	if expectedRev != nil && existing.Revision != *expectedRev {
		return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
	}
	activeRuns, err := tx.Run.WithContext(ctx).
		Where(tx.Run.BotID.Eq(botID), tx.Run.Status.In("running", "waiting_for_user")).
		Count()
	if err != nil {
		return nil, fmt.Errorf("count active runs: %w", err)
	}
	if activeRuns > 0 {
		return nil, errno.RunActive.WithMessage(
			fmt.Sprintf("Bot %q has %d active run(s); cancel or wait before hard deletion.", botID, activeRuns),
		)
	}
	return existing, nil
}

func (s *Service) hardDeleteWithReassign(ctx context.Context, botID, targetBotID string, expectedRev *int64) (*DeleteBotResult, error) {
	now := s.db.NowISO()
	result := &DeleteBotResult{
		BotID:           botID,
		Mode:            DeleteHard,
		HardDeleted:     true,
		ReassignToBotID: &targetBotID,
	}

	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := checkHardDeletePreconditionsInTx(ctx, tx, botID, expectedRev); err != nil {
			return nil, err
		}
		target, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(targetBotID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Reassignment target bot %q was not found.", targetBotID))
			}
			return nil, err
		}
		if target.ArchivedAt != nil {
			return nil, errno.BotArchived.WithMessage(fmt.Sprintf("Reassignment target bot %q is archived.", targetBotID))
		}
		if err := reassignBotOwnedResourcesInTx(ctx, tx, botID, targetBotID, now, result); err != nil {
			return nil, err
		}
		if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).Delete(); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionDeleted,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    botDeletedPatch{Mode: "hard", ReassignToBotID: targetBotID},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func reassignBotOwnedResourcesInTx(ctx context.Context, tx *query.Query, botID, targetBotID, now string, result *DeleteBotResult) error {
	rProj, err := tx.Project.WithContext(ctx).
		Where(tx.Project.DefaultBotID.Eq(botID)).
		UpdateSimple(tx.Project.DefaultBotID.Value(targetBotID), tx.Project.Revision.Add(1), tx.Project.UpdatedAt.Value(now))
	if err != nil {
		return err
	}
	result.ReassignedProjectCount = rProj.RowsAffected

	rConn, err := tx.Connector.WithContext(ctx).
		Where(tx.Connector.DefaultBotID.Eq(botID)).
		UpdateSimple(tx.Connector.DefaultBotID.Value(targetBotID), tx.Connector.Revision.Add(1), tx.Connector.UpdatedAt.Value(now))
	if err != nil {
		return err
	}
	result.ReassignedConnectorCount = rConn.RowsAffected

	rWT, err := tx.Worktree.WithContext(ctx).
		Where(tx.Worktree.OwnerBotID.Eq(botID)).
		UpdateSimple(tx.Worktree.OwnerBotID.Value(targetBotID), tx.Worktree.Revision.Add(1), tx.Worktree.UpdatedAt.Value(now))
	if err != nil {
		return err
	}
	result.ReassignedWorktreeCount = rWT.RowsAffected

	rWF, err := tx.Workflow.WithContext(ctx).
		Where(tx.Workflow.BotID.Eq(botID)).
		UpdateSimple(tx.Workflow.BotID.Value(targetBotID), tx.Workflow.Revision.Add(1), tx.Workflow.UpdatedAt.Value(now))
	if err != nil {
		return err
	}
	result.ReassignedWorkflowCount = rWF.RowsAffected

	// Archive active home chats before transferring ownership so they cannot
	// violate uq_sessions_bot_home on targetBotID while preserving existing
	// archived_at timestamps on already-archived home chats.
	rHomeActive, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Eq("home"), tx.Session.ArchivedAt.IsNull()).
		UpdateSimple(
			tx.Session.BotID.Value(targetBotID),
			tx.Session.ArchivedAt.Value(now),
			tx.Session.Revision.Add(1),
			tx.Session.UpdatedAt.Value(now),
		)
	if err != nil {
		return err
	}
	rHomeArchived, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Eq("home"), tx.Session.ArchivedAt.IsNotNull()).
		UpdateSimple(
			tx.Session.BotID.Value(targetBotID),
			tx.Session.Revision.Add(1),
			tx.Session.UpdatedAt.Value(now),
		)
	if err != nil {
		return err
	}
	homeCount := rHomeActive.RowsAffected + rHomeArchived.RowsAffected
	result.ArchivedSessionCount = homeCount

	rOther, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Neq("home")).
		UpdateSimple(tx.Session.BotID.Value(targetBotID), tx.Session.Revision.Add(1), tx.Session.UpdatedAt.Value(now))
	if err != nil {
		return err
	}
	result.ReassignedSessionCount = homeCount + rOther.RowsAffected

	rRuns, err := tx.Run.WithContext(ctx).Where(tx.Run.BotID.Eq(botID)).Update(tx.Run.BotID, targetBotID)
	if err != nil {
		return err
	}
	result.ReassignedRunCount = rRuns.RowsAffected

	if _, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.BotID.Eq(botID)).Update(tx.InboxItem.BotID, targetBotID); err != nil {
		return err
	}
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.OwnerBotID.Eq(botID)).Update(tx.WorkItem.OwnerBotID, targetBotID); err != nil {
		return err
	}
	return nil
}

func (s *Service) hardDeleteOrphanArchive(ctx context.Context, botID string, expectedRev *int64) (*DeleteBotResult, error) {
	now := s.db.NowISO()
	var result *DeleteBotResult
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, err := checkHardDeletePreconditionsInTx(ctx, tx, botID, expectedRev)
		if err != nil {
			return nil, err
		}
		if err := clearBotExternalRefsInTx(ctx, tx, botID, now); err != nil {
			return nil, err
		}
		hasAudit, err := botHasHistoricalAuditInTx(ctx, tx, botID)
		if err != nil {
			return nil, err
		}
		if !hasAudit {
			if _, err := tx.Session.WithContext(ctx).Where(tx.Session.BotID.Eq(botID)).Delete(); err != nil {
				return nil, err
			}
			if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).Delete(); err != nil {
				return nil, err
			}
			result = &DeleteBotResult{
				BotID:       botID,
				Mode:        DeleteHard,
				HardDeleted: true,
			}
			return []dal.OutboxEvent{{
				Entity:   "bot",
				Action:   dal.ChangeActionDeleted,
				EntityID: botID,
				Scope:    map[string]string{"bot_id": botID},
				Patch:    botDeletedPatch{Mode: "hard"},
			}}, nil
		}
		rSess, err := tx.Session.WithContext(ctx).
			Where(tx.Session.BotID.Eq(existing.ID), tx.Session.ArchivedAt.IsNull()).
			UpdateSimple(tx.Session.ArchivedAt.Value(now), tx.Session.Revision.Add(1), tx.Session.UpdatedAt.Value(now))
		if err != nil {
			return nil, err
		}
		archivedAt := now
		if existing.ArchivedAt != nil {
			archivedAt = *existing.ArchivedAt
		}
		suffix := strings.ToLower(existing.ID)
		if len(suffix) > 12 {
			suffix = suffix[len(suffix)-12:]
		}
		tombName := "deleted-" + suffix
		tombKey := caseFoldString(tombName)
		nextRev := existing.Revision + 1
		if _, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(existing.ID)).
			UpdateSimple(
				tx.Bot.Name.Value(tombName),
				tx.Bot.NameKey.Value(tombKey),
				tx.Bot.ArchivedAt.Value(archivedAt),
				tx.Bot.Enabled.Value(0),
				tx.Bot.Paused.Value(1),
				tx.Bot.Revision.Value(nextRev),
				tx.Bot.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		result = &DeleteBotResult{
			BotID:                existing.ID,
			Mode:                 DeleteHard,
			HardDeleted:          false,
			BotArchived:          true,
			OrphanArchived:       true,
			ArchivedAt:           &archivedAt,
			ArchivedSessionCount: rSess.RowsAffected,
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionStateChanged,
			EntityID: existing.ID,
			Scope:    map[string]string{"bot_id": existing.ID},
			Revision: &nextRev,
			Patch:    botOrphanArchivedPatch{OrphanArchived: true, ArchivedAt: archivedAt},
		}}, nil
	})
	return result, err
}

func clearBotExternalRefsInTx(ctx context.Context, tx *query.Query, botID, now string) error {
	if _, err := tx.Project.WithContext(ctx).Where(tx.Project.DefaultBotID.Eq(botID)).
		UpdateSimple(tx.Project.DefaultBotID.Null(), tx.Project.Revision.Add(1), tx.Project.UpdatedAt.Value(now)); err != nil {
		return err
	}
	if _, err := tx.Connector.WithContext(ctx).Where(tx.Connector.DefaultBotID.Eq(botID)).
		UpdateSimple(tx.Connector.DefaultBotID.Null(), tx.Connector.Revision.Add(1), tx.Connector.UpdatedAt.Value(now)); err != nil {
		return err
	}
	if _, err := tx.Worktree.WithContext(ctx).Where(tx.Worktree.OwnerBotID.Eq(botID)).
		UpdateSimple(tx.Worktree.OwnerBotID.Null(), tx.Worktree.Revision.Add(1), tx.Worktree.UpdatedAt.Value(now)); err != nil {
		return err
	}
	if _, err := tx.BotProject.WithContext(ctx).Where(tx.BotProject.BotID.Eq(botID)).Delete(); err != nil {
		return err
	}
	if _, err := tx.Workflow.WithContext(ctx).Where(tx.Workflow.BotID.Eq(botID)).Delete(); err != nil {
		return err
	}
	if _, err := tx.ConnectorBotACL.WithContext(ctx).Where(tx.ConnectorBotACL.BotID.Eq(botID)).Delete(); err != nil {
		return err
	}
	if _, err := tx.ConnectorRoute.WithContext(ctx).Where(tx.ConnectorRoute.BotID.Eq(botID)).Delete(); err != nil {
		return err
	}
	return nil
}

func botHasHistoricalAuditInTx(ctx context.Context, tx *query.Query, botID string) (bool, error) {
	if cnt, err := tx.Run.WithContext(ctx).Where(tx.Run.BotID.Eq(botID)).Count(); err != nil || cnt > 0 {
		return cnt > 0, err
	}
	if cnt, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.OwnerBotID.Eq(botID)).Count(); err != nil || cnt > 0 {
		return cnt > 0, err
	}
	nonEmptySess, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID)).
		Where(tx.Session.WithContext(ctx).Where(tx.Session.SessionKind.Neq("home")).Or(tx.Session.LatestSeq.Gt(0))).
		Count()
	return nonEmptySess > 0, err
}

// ---- Home Session Rotation ----

// ResetHomeSession atomically archives botID's current active Home Chat and
// creates a fresh Home Chat inside BEGIN IMMEDIATE, enforcing optimistic locking
// and busy checks unless ForceStop is true.
func (s *Service) ResetHomeSession(ctx context.Context, botID string, in HomeSessionResetInput) (*HomeSessionResetResult, error) {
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
		ignoredRes  []*inbox.ResolutionResult
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		bRow, oldHome, clearedInbox, events, txErr := rotateHomeSessionInTx(ctx, tx, botID, newSessionID, in, now)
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

func rotateHomeSessionInTx(
	ctx context.Context,
	tx *query.Query,
	botID, newSessionID string,
	in HomeSessionResetInput,
	now string,
) (*model.Bot, *model.Session, []*inbox.ResolutionResult, []dal.OutboxEvent, error) {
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
) ([]dal.OutboxEvent, []*inbox.ResolutionResult, error) {
	activeRuns, err := tx.Run.WithContext(ctx).
		Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In("running", "waiting_for_user", "queued")).
		Find()
	if err != nil {
		return nil, nil, err
	}
	pendingItems, err := tx.InboxItem.WithContext(ctx).
		Where(tx.InboxItem.SessionID.Eq(sessionID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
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
	if len(activeRuns) > 0 {
		if _, err := tx.Run.WithContext(ctx).
			Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In("running", "waiting_for_user", "queued")).
			UpdateSimple(tx.Run.Status.Value("cancelled"), tx.Run.EndedAt.Value(now)); err != nil {
			return nil, nil, err
		}
		for _, r := range activeRuns {
			events = append(events, dal.OutboxEvent{
				Entity:   "run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: r.ID,
				Scope:    map[string]string{"bot_id": botID, "session_id": sessionID},
				Patch:    runCancelledPatch{Status: "cancelled", EndedAt: now, Reason: "home_session_reset"},
			})
		}
	}

	var results []*inbox.ResolutionResult
	if len(pendingItems) > 0 {
		resBytes, err := inbox.MarshalCanonicalJSON(inbox.SystemDismissedResolution{
			Outcome: inbox.OutcomeDismissed,
			Reason:  "home_session_reset",
		})
		if err != nil {
			return nil, nil, fmt.Errorf("marshal home reset inbox resolution: %w", err)
		}
		resStr := string(resBytes)
		resRaw := json.RawMessage(resBytes)
		via := "system"
		results = make([]*inbox.ResolutionResult, 0, len(pendingItems))
		for _, row := range pendingItems {
			nextRev := row.Revision + 1
			if _, err := tx.InboxItem.WithContext(ctx).
				Where(tx.InboxItem.ID.Eq(row.ID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
				UpdateSimple(
					tx.InboxItem.State.Value(string(inbox.StateIgnored)),
					tx.InboxItem.ResolutionJSON.Value(resStr),
					tx.InboxItem.DecidedVia.Value(via),
					tx.InboxItem.ResolvedAt.Value(now),
					tx.InboxItem.Revision.Value(nextRev),
				); err != nil {
				return nil, nil, err
			}
			row.State = string(inbox.StateIgnored)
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
				Patch:    inbox.StatePatch{State: inbox.StateIgnored, Outcome: inbox.OutcomeDismissed, Reason: "home_session_reset"},
			})
			results = append(results, &inbox.ResolutionResult{
				Item:       inbox.RowToView(row),
				Outcome:    inbox.OutcomeDismissed,
				Resolution: resRaw,
			})
		}
	}
	return events, results, nil
}

func buildSessionView(sess *model.Session, bRow *model.Bot) SessionView {
	permMode := bRow.DefaultPermissionMode
	if permMode == "" || permMode == "inherit" {
		permMode = "accept_edits"
	}
	unread := max(int64(0), sess.LatestSeq-sess.LastReadSeq)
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
