package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
var ErrHomeSessionBusy = errno.ResourceBusy.
	WithMessage("Home session has an active run or pending inbox items.").
	WithDetails(map[string]string{"reason": "home_session_busy"}).
	WithDiagnosis(errno.CategoryConflict, errno.StageService, "home_session_busy")

// Delete removes or archives a Bot following strict safety policies:
//   - mode="archive" (default): soft-archives the Bot and disables its automations.
//   - mode="hard": rejects with errno.ValidationError (400) unless either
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
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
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
		if _, err := tx.Automation.WithContext(ctx).
			Where(tx.Automation.BotID.Eq(botID), tx.Automation.Enabled.Eq(1)).
			UpdateSimple(tx.Automation.Enabled.Value(0), tx.Automation.UpdatedAt.Value(now)); err != nil {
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
	s.invalidateBotSessions(botID)
	return &DeleteBotResult{
		BotID:       botID,
		Mode:        DeleteArchive,
		BotArchived: true,
		ArchivedAt:  &archivedAt,
	}, nil
}

// Unarchive restores an archived Bot to active status. When another active Bot
// already owns the same case-insensitive name_key, Unarchive returns
// errno.Conflict without mutating the archived Bot.
func (s *Service) Unarchive(ctx context.Context, botID string, expectedRev *int64) (*View, error) {
	now := s.db.NowISO()
	var (
		restored *model.Bot
		botName  string
	)
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
			}
			return nil, fmt.Errorf("load bot for unarchive: %w", err)
		}
		botName = existing.Name
		targetRev := existing.Revision
		if expectedRev != nil {
			targetRev = *expectedRev
			if existing.Revision != targetRev {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
			}
		}
		if existing.ArchivedAt == nil {
			restored = existing
			return nil, nil
		}
		conflictCnt, err := tx.Bot.WithContext(ctx).
			Where(
				tx.Bot.NameKey.Eq(existing.NameKey),
				tx.Bot.ArchivedAt.IsNull(),
				tx.Bot.ID.Neq(existing.ID),
			).
			Count()
		if err != nil {
			return nil, fmt.Errorf("check active bot name collision: %w", err)
		}
		if conflictCnt > 0 {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Bot name %q is already in use.", existing.Name))
		}
		nextRev := targetRev + 1
		res, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID), tx.Bot.Revision.Eq(targetRev)).
			UpdateSimple(
				tx.Bot.ArchivedAt.Null(),
				tx.Bot.Revision.Value(nextRev),
				tx.Bot.UpdatedAt.Value(now),
			)
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
		}
		row, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			return nil, err
		}
		restored = row
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionStateChanged,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &nextRev,
			Patch:    botUnarchivedPatch{ArchivedAt: nil},
		}}, nil
	})
	if err != nil {
		return nil, mapBotWriteError(err, botName, nil)
	}
	views, err := s.hydrateBots(ctx, []*model.Bot{restored})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

func (s *Service) hardDeleteBot(ctx context.Context, botID string, opts DeleteBotOptions) (*DeleteBotResult, error) {
	if opts.ReassignToBotID == nil && !opts.AllowOrphanArchive {
		return nil, errno.ValidationError.WithMessage(
			"Hard delete rejected: specify reassign_to_bot_id or allow_orphan_archive=true.",
		).WithDetails(map[string]string{"bot_id": botID, "mode": "hard"})
	}
	if opts.ReassignToBotID != nil && *opts.ReassignToBotID == botID {
		return nil, errno.ValidationError.WithMessage(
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
		s.invalidateBotSessions(botID)
		if rmErr := s.sandbox.RemoveSubtree("bots/" + botID); rmErr != nil {
			s.logger.WarnContext(ctx, "bot: failed to remove bot sandbox directory after hard delete",
				"bot_id", botID, "error", rmErr)
		}
	}
	return res, nil
}

func checkHardDeletePreconditionsInTx(ctx context.Context, tx *query.Query, botID string, expectedRev *int64) (*model.Bot, error) {
	existing, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("load bot for hard delete: %w", err)
	}
	if expectedRev != nil && existing.Revision != *expectedRev {
		return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Bot %q revision conflict.", botID))
	}
	activeRuns, err := tx.Run.WithContext(ctx).
		Where(tx.Run.BotID.Eq(botID), tx.Run.Status.In("running", "waiting_for_user", "waiting_for_peer")).
		Count()
	if err != nil {
		return nil, fmt.Errorf("count active runs: %w", err)
	}
	if activeRuns > 0 {
		return nil, errno.ResourceBusy.WithMessage(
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
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Reassignment target bot %q was not found.", targetBotID))
			}
			return nil, err
		}
		if target.ArchivedAt != nil {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Reassignment target bot %q is archived.", targetBotID))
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

	rAuto, err := tx.Automation.WithContext(ctx).
		Where(tx.Automation.BotID.Eq(botID)).
		UpdateSimple(tx.Automation.BotID.Value(targetBotID), tx.Automation.Revision.Add(1), tx.Automation.UpdatedAt.Value(now))
	if err != nil {
		return err
	}
	result.ReassignedAutomationCount = rAuto.RowsAffected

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
	// Transfer delegation dispatches and mailbox messages (both ON DELETE RESTRICT)
	// so Bots that participated in orchestration or mailbox communication can be
	// safely hard-deleted without foreign-key constraint failures.
	if _, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.BotID.Eq(botID)).Update(tx.DelegationDispatch.BotID, targetBotID); err != nil {
		return err
	}
	if _, err := tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.FromBotID.Eq(botID)).Update(tx.BotMessage.FromBotID, targetBotID); err != nil {
		return err
	}
	if _, err := tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.ToBotID.Eq(botID)).Update(tx.BotMessage.ToBotID, targetBotID); err != nil {
		return err
	}
	// Transfer event_waits (ON DELETE CASCADE on target_bot_id) so active waits
	// attached to reassigned sessions are preserved instead of cascaded away.
	if _, err := tx.EventWait.WithContext(ctx).
		Where(tx.EventWait.TargetBotID.Eq(botID)).
		Update(tx.EventWait.TargetBotID, targetBotID); err != nil {
		return err
	}
	// Transfer connector_routes (ON DELETE CASCADE on bot_id) while resolving
	// composite primary-key collisions in favor of existing targetBotID routes.
	srcRoutes, err := tx.ConnectorRoute.WithContext(ctx).
		Where(tx.ConnectorRoute.BotID.Eq(botID)).
		Find()
	if err != nil {
		return err
	}
	for _, route := range srcRoutes {
		exists, cErr := tx.ConnectorRoute.WithContext(ctx).
			Where(
				tx.ConnectorRoute.ConnectorID.Eq(route.ConnectorID),
				tx.ConnectorRoute.PeerID.Eq(route.PeerID),
				tx.ConnectorRoute.BotID.Eq(targetBotID),
			).
			Count()
		if cErr != nil {
			return cErr
		}
		if exists > 0 {
			if _, dErr := tx.ConnectorRoute.WithContext(ctx).
				Where(
					tx.ConnectorRoute.ConnectorID.Eq(route.ConnectorID),
					tx.ConnectorRoute.PeerID.Eq(route.PeerID),
					tx.ConnectorRoute.BotID.Eq(botID),
				).
				Delete(); dErr != nil {
				return dErr
			}
			continue
		}
		if _, uErr := tx.ConnectorRoute.WithContext(ctx).
			Where(
				tx.ConnectorRoute.ConnectorID.Eq(route.ConnectorID),
				tx.ConnectorRoute.PeerID.Eq(route.PeerID),
				tx.ConnectorRoute.BotID.Eq(botID),
			).
			UpdateSimple(
				tx.ConnectorRoute.BotID.Value(targetBotID),
				tx.ConnectorRoute.UpdatedAt.Value(now),
			); uErr != nil {
			return uErr
		}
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
		// Active-only partial unique index uq_bots_active_name_key releases
		// name_key once archived_at is set, so historical audit rows retain
		// their original Bot name without renaming.
		nextRev := existing.Revision + 1
		if _, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(existing.ID)).
			UpdateSimple(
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
	if _, err := tx.Automation.WithContext(ctx).Where(tx.Automation.BotID.Eq(botID)).Delete(); err != nil {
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
	if cnt, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.BotID.Eq(botID)).Count(); err != nil || cnt > 0 {
		return cnt > 0, err
	}
	if cnt, err := tx.BotMessage.WithContext(ctx).
		Where(tx.BotMessage.FromBotID.Eq(botID)).
		Or(tx.BotMessage.ToBotID.Eq(botID)).
		Count(); err != nil || cnt > 0 {
		return cnt > 0, err
	}
	nonEmptySess, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID)).
		Where(tx.Session.WithContext(ctx).Where(tx.Session.SessionKind.Neq("home")).Or(tx.Session.LatestSeq.Gt(0))).
		Count()
	return nonEmptySess > 0, err
}

// ---- Home Session Rotation ----

// homeResetSystemComment is the canonical system timeline note recorded when a
// forced Home Chat reset voids pending user questions and transitions linked
// needs_you work items back to in_progress.
const homeResetSystemComment = "主会话已重置，原提问已作废"

var homeBusyRunStatuses = []string{
	"running",
	"waiting_for_user",
	"waiting_for_peer",
	"queued",
}

// ResetHomeSession atomically archives botID's current active Home Chat (plus
// any unarchived btw side threads forked from it) and creates a fresh Home Chat
// inside BEGIN IMMEDIATE, enforcing optimistic locking and busy checks unless
// ForceStop is true.
func (s *Service) ResetHomeSession(ctx context.Context, botID string, in HomeSessionResetInput) (*HomeSessionResetResult, error) {
	if in.ExpectedRevision != nil && *in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	canceller := in.RunCanceller
	if canceller == nil {
		canceller = s.runCanceller
	}
	if in.ForceStop && canceller != nil {
		if err := s.cancelHomeRunsBeforeReset(ctx, botID, in.ExpectedRevision, canceller); err != nil {
			return nil, err
		}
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
	s.ensureSessionScratchDir(ctx, newSessionID)
	// Revoke any retained idle AGY bridge credentials and idle reactive routes
	// on the archived Home session when ForceStop was false (ForceStop=true
	// already invoked canceller on archivedID before the write transaction).
	if !in.ForceStop && archivedID != "" && canceller != nil {
		_ = canceller(ctx, archivedID)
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

func (s *Service) cancelHomeRunsBeforeReset(
	ctx context.Context,
	botID string,
	expectedRev *int64,
	canceller RunCanceller,
) error {
	bRow, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return err
	}
	if bRow.ArchivedAt != nil {
		return errno.Conflict.WithMessage(fmt.Sprintf("Archived bot %q cannot reset home session.", botID))
	}
	oldHome, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(
			s.db.ReaderQuery.Session.BotID.Eq(botID),
			s.db.ReaderQuery.Session.SessionKind.Eq("home"),
			s.db.ReaderQuery.Session.ArchivedAt.IsNull(),
		).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage(fmt.Sprintf("Home session for bot %q was not found.", botID))
		}
		return err
	}
	if expectedRev != nil && oldHome.Revision != *expectedRev {
		return errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Home session %q revision mismatch: expected %d, current %d.", oldHome.ID, *expectedRev, oldHome.Revision),
		)
	}

	sessionIDs := []string{oldHome.ID}
	btwChildren, err := findUnarchivedBtwSessions(ctx, s.db.ReaderQuery, oldHome.ID)
	if err == nil {
		for _, child := range btwChildren {
			sessionIDs = append(sessionIDs, child.ID)
		}
	}
	for _, sid := range sessionIDs {
		if cErr := canceller(ctx, sid); cErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.logger.WarnContext(ctx, "bot: run canceller returned error during force home reset",
				"bot_id", botID, "session_id", sid, "error", cErr)
		}
	}
	return nil
}

func findUnarchivedBtwSessions(ctx context.Context, q *query.Query, homeSessionID string) ([]*model.Session, error) {
	return q.Session.WithContext(ctx).
		Where(
			q.Session.SessionKind.Eq("btw"),
			q.Session.ArchivedAt.IsNull(),
		).
		Where(
			q.Session.WithContext(ctx).
				Where(q.Session.ParentSessionID.Eq(homeSessionID)).
				Or(q.Session.ForkedFromSessionID.Eq(homeSessionID)),
		).
		Find()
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
			return nil, nil, nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, nil, nil, nil, err
	}
	if bRow.ArchivedAt != nil {
		return nil, nil, nil, nil, errno.Conflict.WithMessage(fmt.Sprintf("Archived bot %q cannot reset home session.", botID))
	}
	oldHome, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Eq("home"), tx.Session.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Home session for bot %q was not found.", botID))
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
	btwEvents, err := archiveLinkedBtwSessionsInTx(ctx, tx, bRow.ID, oldHome.ID, in.ForceStop, now)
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
	events := make([]dal.OutboxEvent, 0, len(clearEvents)+len(btwEvents)+2)
	events = append(events, clearEvents...)
	events = append(events, btwEvents...)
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
		Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In(homeBusyRunStatuses...)).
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
		details := map[string]string{"session_id": sessionID}
		if len(activeRuns) > 0 {
			details["active_run_id"] = activeRuns[0].ID
		}
		return nil, nil, ErrHomeSessionBusy.WithMessage(
			fmt.Sprintf("Home session %q has an active run or pending inbox items.", sessionID),
		).WithDetails(details)
	}
	if !forceStop {
		return nil, nil, nil
	}

	events := make([]dal.OutboxEvent, 0, len(activeRuns)+len(pendingItems)+4)
	if len(activeRuns) > 0 {
		if _, err := tx.Run.WithContext(ctx).
			Where(tx.Run.SessionID.Eq(sessionID), tx.Run.Status.In(homeBusyRunStatuses...)).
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

	queueEvents, err := clearSessionQueueInTx(ctx, tx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	events = append(events, queueEvents...)

	results, inboxEvents, voidedInboxIDs, payloadWorkItemIDs, err := voidPendingInboxItemsInTx(ctx, tx, sessionID, pendingItems, now)
	if err != nil {
		return nil, nil, err
	}
	events = append(events, inboxEvents...)

	itemEvents, err := revertNeedsYouWorkItemsOnResetInTx(ctx, tx, sessionID, voidedInboxIDs, payloadWorkItemIDs, now)
	if err != nil {
		return nil, nil, err
	}
	events = append(events, itemEvents...)

	return events, results, nil
}

func clearSessionQueueInTx(ctx context.Context, tx *query.Query, sessionID string) ([]dal.OutboxEvent, error) {
	rows, err := tx.RunQueueItem.WithContext(ctx).
		Where(tx.RunQueueItem.SessionID.Eq(sessionID)).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list run queue items for session %q: %w", sessionID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if _, err := tx.RunQueueItem.WithContext(ctx).
		Where(tx.RunQueueItem.SessionID.Eq(sessionID)).
		Delete(); err != nil {
		return nil, fmt.Errorf("clear run queue items for session %q: %w", sessionID, err)
	}
	events := make([]dal.OutboxEvent, 0, len(rows))
	for _, row := range rows {
		if row.Status != "queued" && row.Status != "steering" {
			continue
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "run_queue",
			Action:   dal.ChangeActionDeleted,
			EntityID: row.ID,
			Scope:    map[string]string{"session_id": sessionID},
			Patch:    runQueueClearedPatch{Status: "cancelled"},
		})
	}
	return events, nil
}

func archiveLinkedBtwSessionsInTx(
	ctx context.Context,
	tx *query.Query,
	botID, homeSessionID string,
	forceStop bool,
	now string,
) ([]dal.OutboxEvent, error) {
	btwChildren, err := findUnarchivedBtwSessions(ctx, tx, homeSessionID)
	if err != nil || len(btwChildren) == 0 {
		return nil, err
	}
	events := make([]dal.OutboxEvent, 0, len(btwChildren)*2)
	for _, child := range btwChildren {
		if forceStop {
			activeChildRuns, rErr := tx.Run.WithContext(ctx).
				Where(tx.Run.SessionID.Eq(child.ID), tx.Run.Status.In(homeBusyRunStatuses...)).
				Find()
			if rErr != nil {
				return nil, rErr
			}
			if len(activeChildRuns) > 0 {
				if _, uErr := tx.Run.WithContext(ctx).
					Where(tx.Run.SessionID.Eq(child.ID), tx.Run.Status.In(homeBusyRunStatuses...)).
					UpdateSimple(tx.Run.Status.Value("cancelled"), tx.Run.EndedAt.Value(now)); uErr != nil {
					return nil, uErr
				}
				for _, r := range activeChildRuns {
					events = append(events, dal.OutboxEvent{
						Entity:   "run",
						Action:   dal.ChangeActionStateChanged,
						EntityID: r.ID,
						Scope:    map[string]string{"bot_id": botID, "session_id": child.ID},
						Patch:    runCancelledPatch{Status: "cancelled", EndedAt: now, Reason: "home_session_reset"},
					})
				}
			}
			qEvents, qErr := clearSessionQueueInTx(ctx, tx, child.ID)
			if qErr != nil {
				return nil, qErr
			}
			events = append(events, qEvents...)
		}

		nextRev := child.Revision + 1
		if _, err := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(child.ID), tx.Session.ArchivedAt.IsNull()).
			UpdateSimple(
				tx.Session.ArchivedAt.Value(now),
				tx.Session.Revision.Value(nextRev),
				tx.Session.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "session",
			Action:   dal.ChangeActionStateChanged,
			EntityID: child.ID,
			Scope:    map[string]string{"bot_id": botID, "session_id": child.ID},
			Revision: &nextRev,
			Patch:    sessionArchivedPatch{ArchivedAt: now},
		})
	}
	return events, nil
}

func voidPendingInboxItemsInTx(
	ctx context.Context,
	tx *query.Query,
	sessionID string,
	pendingItems []*model.InboxItem,
	now string,
) ([]*inbox.ResolutionResult, []dal.OutboxEvent, []string, []string, error) {
	if len(pendingItems) == 0 {
		return nil, nil, nil, nil, nil
	}
	resBytes, err := inbox.MarshalCanonicalJSON(inbox.SystemDismissedResolution{
		Outcome: inbox.OutcomeDismissed,
		Reason:  "home_session_reset",
	})
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("marshal home reset inbox resolution: %w", err)
	}
	resStr := string(resBytes)
	resRaw := json.RawMessage(resBytes)
	via := "system"
	results := make([]*inbox.ResolutionResult, 0, len(pendingItems))
	events := make([]dal.OutboxEvent, 0, len(pendingItems))
	voidedIDs := make([]string, 0, len(pendingItems))
	var payloadItemIDs []string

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
			return nil, nil, nil, nil, err
		}
		row.State = string(inbox.StateIgnored)
		row.ResolutionJSON = &resStr
		row.DecidedVia = &via
		row.ResolvedAt = &now
		row.Revision = nextRev
		voidedIDs = append(voidedIDs, row.ID)
		if linkedID := extractWorkItemIDFromInboxPayload(row.PayloadJSON); linkedID != "" {
			payloadItemIDs = append(payloadItemIDs, linkedID)
		}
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
	return results, events, voidedIDs, payloadItemIDs, nil
}

func extractWorkItemIDFromInboxPayload(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return ""
	}
	var payload struct {
		ItemID     string `json:"item_id"`
		WorkItemID string `json:"work_item_id"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return ""
	}
	if id := strings.TrimSpace(payload.WorkItemID); id != "" {
		return id
	}
	return strings.TrimSpace(payload.ItemID)
}

func revertNeedsYouWorkItemsOnResetInTx(
	ctx context.Context,
	tx *query.Query,
	sessionID string,
	voidedInboxIDs, payloadWorkItemIDs []string,
	now string,
) ([]dal.OutboxEvent, error) {
	candidateIDs := make(map[string]struct{})
	for _, id := range payloadWorkItemIDs {
		if id != "" {
			candidateIDs[id] = struct{}{}
		}
	}

	sessionItems, err := tx.WorkItem.WithContext(ctx).
		Select(tx.WorkItem.ID).
		Where(tx.WorkItem.SessionID.Eq(sessionID), tx.WorkItem.Status.Eq("needs_you")).
		Find()
	if err != nil {
		return nil, err
	}
	for _, wi := range sessionItems {
		candidateIDs[wi.ID] = struct{}{}
	}

	sessionLinks, err := tx.WorkItemLink.WithContext(ctx).
		Select(tx.WorkItemLink.ItemID).
		Where(tx.WorkItemLink.LinkKind.Eq("session"), tx.WorkItemLink.TargetRef.Eq(sessionID)).
		Find()
	if err != nil {
		return nil, err
	}
	for _, l := range sessionLinks {
		candidateIDs[l.ItemID] = struct{}{}
	}

	if len(voidedInboxIDs) > 0 {
		inboxLinks, lErr := tx.WorkItemLink.WithContext(ctx).
			Select(tx.WorkItemLink.ItemID).
			Where(
				tx.WorkItemLink.WithContext(ctx).
					Where(tx.WorkItemLink.InboxItemID.In(voidedInboxIDs...)).
					Or(tx.WorkItemLink.LinkKind.Eq("inbox_item"), tx.WorkItemLink.TargetRef.In(voidedInboxIDs...)),
			).
			Find()
		if lErr != nil {
			return nil, lErr
		}
		for _, l := range inboxLinks {
			candidateIDs[l.ItemID] = struct{}{}
		}
	}

	if len(candidateIDs) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(candidateIDs))
	for id := range candidateIDs {
		ids = append(ids, id)
	}
	rows, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.In(ids...), tx.WorkItem.Status.Eq("needs_you")).
		Find()
	if err != nil || len(rows) == 0 {
		return nil, err
	}

	events := make([]dal.OutboxEvent, 0, len(rows))
	for _, row := range rows {
		nextRev := row.Revision + 1
		uRes, uErr := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(row.ID), tx.WorkItem.Status.Eq("needs_you")).
			UpdateSimple(
				tx.WorkItem.Status.Value("in_progress"),
				tx.WorkItem.ClosedAt.Null(),
				tx.WorkItem.Revision.Value(nextRev),
				tx.WorkItem.UpdatedAt.Value(now),
			)
		if uErr != nil {
			return nil, uErr
		}
		if uRes.RowsAffected == 0 {
			continue
		}
		commentID, cErr := constants.NewPrefixedID(constants.PrefixWorkItemComment)
		if cErr != nil {
			return nil, cErr
		}
		if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
			ID:              commentID,
			ItemID:          row.ID,
			AuthorKind:      "system",
			AuthorBotID:     nil,
			Body:            homeResetSystemComment,
			AttachmentsJSON: "[]",
			CreatedAt:       now,
		}); err != nil {
			return nil, err
		}
		scope := map[string]string{
			"bot_id":  row.OwnerBotID,
			"item_id": row.ID,
		}
		if row.ProjectID != nil && *row.ProjectID != "" {
			scope["project_id"] = *row.ProjectID
		}
		if row.SessionID != nil && *row.SessionID != "" {
			scope["session_id"] = *row.SessionID
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "work_item",
			Action:   dal.ChangeActionStateChanged,
			EntityID: row.ID,
			Scope:    scope,
			Revision: &nextRev,
			Patch:    workItemResetPatch{Status: "in_progress"},
		})
	}
	return events, nil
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
		Context:            SessionContextStatsView{},
		SideChats:          []SideChatSummaryView{},
		LastMessagePreview: sess.LastMessagePreview,
		OriginBotID:        sess.OriginBotID,
		OriginAutomationID: sess.OriginAutomationID,
	}
}
