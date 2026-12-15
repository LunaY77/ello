package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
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
			Updates(map[string]any{
				"archived_at": archivedAt,
				"enabled":     int64(0),
				"paused":      int64(1),
				"revision":    nextRev,
				"updated_at":  now,
			})
		if err != nil {
			return nil, err
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on bot %q.", botID))
		}
		if _, err := tx.Workflow.WithContext(ctx).
			Where(tx.Workflow.BotID.Eq(botID), tx.Workflow.Enabled.Eq(1)).
			Updates(map[string]any{"enabled": int64(0), "updated_at": now}); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionStateChanged,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &nextRev,
			Patch:    map[string]any{"archived_at": archivedAt, "enabled": false, "paused": true},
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
		_ = s.sandbox.removeSubtree("bots/" + botID)
		s.memory.ForgetBot(botID)
	}
	return res, nil
}

func checkHardDeletePreconditionsInTx(
	ctx context.Context,
	tx *query.Query,
	botID string,
	expectedRev *int64,
) (*model.Bot, error) {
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

func (s *Service) hardDeleteWithReassign(
	ctx context.Context,
	botID, targetBotID string,
	expectedRev *int64,
) (*DeleteBotResult, error) {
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
			Patch:    map[string]any{"mode": "hard", "reassign_to_bot_id": targetBotID},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func reassignBotOwnedResourcesInTx(
	ctx context.Context,
	tx *query.Query,
	botID, targetBotID, now string,
	result *DeleteBotResult,
) error {
	rProj, err := tx.Project.WithContext(ctx).
		Where(tx.Project.DefaultBotID.Eq(botID)).
		Updates(map[string]any{"default_bot_id": targetBotID, "revision": gorm.Expr("revision + 1"), "updated_at": now})
	if err != nil {
		return err
	}
	result.ReassignedProjectCount = rProj.RowsAffected

	rConn, err := tx.Connector.WithContext(ctx).
		Where(tx.Connector.DefaultBotID.Eq(botID)).
		Updates(map[string]any{"default_bot_id": targetBotID, "revision": gorm.Expr("revision + 1"), "updated_at": now})
	if err != nil {
		return err
	}
	result.ReassignedConnectorCount = rConn.RowsAffected

	rWT, err := tx.Worktree.WithContext(ctx).
		Where(tx.Worktree.OwnerBotID.Eq(botID)).
		Updates(map[string]any{"owner_bot_id": targetBotID, "revision": gorm.Expr("revision + 1"), "updated_at": now})
	if err != nil {
		return err
	}
	result.ReassignedWorktreeCount = rWT.RowsAffected

	rWF, err := tx.Workflow.WithContext(ctx).
		Where(tx.Workflow.BotID.Eq(botID)).
		Updates(map[string]any{"bot_id": targetBotID, "revision": gorm.Expr("revision + 1"), "updated_at": now})
	if err != nil {
		return err
	}
	result.ReassignedWorkflowCount = rWF.RowsAffected

	// Archive reassigned home chats first so they cannot violate uq_sessions_bot_home on targetBotID.
	rHome, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Eq("home")).
		Updates(map[string]any{
			"bot_id":      targetBotID,
			"archived_at": gorm.Expr("COALESCE(archived_at, ?)", now),
			"revision":    gorm.Expr("revision + 1"),
			"updated_at":  now,
		})
	if err != nil {
		return err
	}
	result.ArchivedSessionCount = rHome.RowsAffected

	rOther, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID), tx.Session.SessionKind.Neq("home")).
		Updates(map[string]any{"bot_id": targetBotID, "revision": gorm.Expr("revision + 1"), "updated_at": now})
	if err != nil {
		return err
	}
	result.ReassignedSessionCount = rHome.RowsAffected + rOther.RowsAffected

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

func (s *Service) hardDeleteOrphanArchive(
	ctx context.Context,
	botID string,
	expectedRev *int64,
) (*DeleteBotResult, error) {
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
				Patch:    map[string]any{"mode": "hard"},
			}}, nil
		}
		res, events, err := tombstoneOrphanBotInTx(ctx, tx, existing, now)
		if err != nil {
			return nil, err
		}
		result = res
		return events, nil
	})
	return result, err
}

func clearBotExternalRefsInTx(ctx context.Context, tx *query.Query, botID, now string) error {
	if _, err := tx.Project.WithContext(ctx).
		Where(tx.Project.DefaultBotID.Eq(botID)).
		Updates(map[string]any{"default_bot_id": nil, "revision": gorm.Expr("revision + 1"), "updated_at": now}); err != nil {
		return err
	}
	if _, err := tx.Connector.WithContext(ctx).
		Where(tx.Connector.DefaultBotID.Eq(botID)).
		Updates(map[string]any{"default_bot_id": nil, "revision": gorm.Expr("revision + 1"), "updated_at": now}); err != nil {
		return err
	}
	if _, err := tx.Worktree.WithContext(ctx).
		Where(tx.Worktree.OwnerBotID.Eq(botID)).
		Updates(map[string]any{"owner_bot_id": nil, "revision": gorm.Expr("revision + 1"), "updated_at": now}); err != nil {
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
	runCnt, err := tx.Run.WithContext(ctx).Where(tx.Run.BotID.Eq(botID)).Count()
	if err != nil || runCnt > 0 {
		return runCnt > 0, err
	}
	wiCnt, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.OwnerBotID.Eq(botID)).Count()
	if err != nil || wiCnt > 0 {
		return wiCnt > 0, err
	}
	nonEmptySess, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(botID)).
		Where(tx.Session.WithContext(ctx).Where(tx.Session.SessionKind.Neq("home")).Or(tx.Session.LatestSeq.Gt(0))).
		Count()
	if err != nil || nonEmptySess > 0 {
		return nonEmptySess > 0, err
	}
	return false, nil
}

func tombstoneName(botID string) (string, string) {
	suffix := strings.ToLower(botID)
	if len(suffix) > 12 {
		suffix = suffix[len(suffix)-12:]
	}
	name := "deleted-" + suffix
	return name, caseFoldString(name)
}

func tombstoneOrphanBotInTx(
	ctx context.Context,
	tx *query.Query,
	existing *model.Bot,
	now string,
) (*DeleteBotResult, []dal.OutboxEvent, error) {
	rSess, err := tx.Session.WithContext(ctx).
		Where(tx.Session.BotID.Eq(existing.ID), tx.Session.ArchivedAt.IsNull()).
		Updates(map[string]any{"archived_at": now, "revision": gorm.Expr("revision + 1"), "updated_at": now})
	if err != nil {
		return nil, nil, err
	}
	archivedAt := now
	if existing.ArchivedAt != nil {
		archivedAt = *existing.ArchivedAt
	}
	tombName, tombKey := tombstoneName(existing.ID)
	nextRev := existing.Revision + 1
	if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(existing.ID)).Updates(map[string]any{
		"name":        tombName,
		"name_key":    tombKey,
		"archived_at": archivedAt,
		"enabled":     int64(0),
		"paused":      int64(1),
		"revision":    nextRev,
		"updated_at":  now,
	}); err != nil {
		return nil, nil, err
	}
	res := &DeleteBotResult{
		BotID:                existing.ID,
		Mode:                 DeleteHard,
		HardDeleted:          false,
		BotArchived:          true,
		OrphanArchived:       true,
		ArchivedAt:           &archivedAt,
		ArchivedSessionCount: rSess.RowsAffected,
	}
	events := []dal.OutboxEvent{{
		Entity:   "bot",
		Action:   dal.ChangeActionStateChanged,
		EntityID: existing.ID,
		Scope:    map[string]string{"bot_id": existing.ID},
		Revision: &nextRev,
		Patch:    map[string]any{"orphan_archived": true, "archived_at": archivedAt},
	}}
	return res, events, nil
}
