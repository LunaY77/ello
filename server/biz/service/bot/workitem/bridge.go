package workitem

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ---- Internal Agent Bridge Operations ----

// ResolveOwnerBotID resolves a Bot ID or case-insensitive Bot name to an active Bot ID.
func (s *Service) ResolveOwnerBotID(ctx context.Context, rawRef string) (string, error) {
	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" {
		return "", errno.ValidationError.WithMessage("owner bot reference must not be empty.")
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.ID.Eq(trimmed), s.db.ReaderQuery.Bot.ArchivedAt.IsNull()).
		First()
	if err == nil {
		return row.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	nameKey, kErr := s.normalizeBotName(trimmed)
	if kErr != nil {
		return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", trimmed))
	}
	byName, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.NameKey.Eq(nameKey), s.db.ReaderQuery.Bot.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", trimmed))
		}
		return "", err
	}
	return byName.ID, nil
}

// InternalListItems lists work items visible inside caller's Bot or Swarm scope.
func (s *Service) InternalListItems(ctx context.Context, caller InternalCallerScope, opts ListOptions) (*ListResponse, error) {
	limit := inbox.ClampPageLimit(opts.Limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curUpdated, curID, hasCursor, err := inbox.DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	callerSwarmID, err := s.resolveCallerSwarmID(ctx, caller)
	if err != nil {
		return nil, err
	}

	unscopedParent := false
	if opts.ParentItemID != nil && *opts.ParentItemID != "" {
		parentRow, pErr := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItem.ID.Eq(*opts.ParentItemID)).First()
		if pErr == nil {
			canView, _, sErr := s.hasInternalWriteScope(ctx, parentRow, caller, callerSwarmID)
			if sErr == nil && canView {
				unscopedParent = true
			}
		}
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItem{})
	db = applyListFilters(db, opts, curUpdated, curID, hasCursor)
	if !unscopedParent {
		if callerSwarmID != "" {
			db = db.Where(
				"(owner_bot_id = ? OR origin_bot_id = ?"+
					" OR swarm_task_id IN (SELECT id FROM swarm_tasks WHERE swarm_id = ?)"+
					" OR id IN (SELECT work_item_id FROM swarm_tasks WHERE work_item_id IS NOT NULL AND (assigned_bot_id = ? OR origin_bot_id = ? OR swarm_id = ?))"+
					" OR id IN (SELECT item_id FROM work_item_shares WHERE bot_id = ?))",
				caller.BotID, caller.BotID,
				callerSwarmID,
				caller.BotID, caller.BotID, callerSwarmID,
				caller.BotID,
			)
		} else {
			db = db.Where(
				"(owner_bot_id = ? OR origin_bot_id = ?"+
					" OR id IN (SELECT work_item_id FROM swarm_tasks WHERE work_item_id IS NOT NULL AND (assigned_bot_id = ? OR origin_bot_id = ?))"+
					" OR id IN (SELECT item_id FROM work_item_shares WHERE bot_id = ?))",
				caller.BotID, caller.BotID,
				caller.BotID, caller.BotID,
				caller.BotID,
			)
		}
	}

	var rows []*model.WorkItem
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("internal list work items: %w", err)
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	views, err := s.hydrateWorkItems(ctx, rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := inbox.EncodeCursor(last.UpdatedAt, last.ID)
		nextCursor = &enc
	}
	return &ListResponse{Items: views, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// InternalGetItem fetches a work item detail after asserting read scope (including child->parent readonly).
func (s *Service) InternalGetItem(ctx context.Context, caller InternalCallerScope, itemID string) (*DetailView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, true); err != nil {
		return nil, err
	}
	return s.GetItem(ctx, itemID)
}

// InternalCreateItem validates referenced parent/dependencies/swarm_task scope before creating a work item.
func (s *Service) InternalCreateItem(ctx context.Context, caller InternalCallerScope, in CreateInput) (*View, error) {
	if in.SwarmTaskID != nil {
		if err := s.assertSwarmTaskInScope(ctx, *in.SwarmTaskID, caller); err != nil {
			return nil, err
		}
	}
	if in.ParentItemID != nil {
		parentRow, err := s.loadReadRow(ctx, *in.ParentItemID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, parentRow, caller, false); err != nil {
			return nil, err
		}
	}
	for _, depID := range dedupeIDs(in.DependsOnItemIDs) {
		depRow, err := s.loadReadRow(ctx, depID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, depRow, caller, true); err != nil {
			return nil, err
		}
	}
	return s.createItem(ctx, in, caller.SessionID, caller.RunID)
}

// InternalUpdateItem enforces write scope, forbids unbinding swarm_task_id, and forbids force=true.
func (s *Service) InternalUpdateItem(ctx context.Context, caller InternalCallerScope, itemID string, in UpdateInput) (*View, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	if in.SetSwarmTaskID {
		if row.SwarmTaskID != nil && !equalStrPtr(in.SwarmTaskID, row.SwarmTaskID) {
			return nil, errno.WorkItemScopeForbidden.WithMessage(
				fmt.Sprintf("Bot %q cannot unbind or replace existing swarm_task_id %q on work item %q.", caller.BotID, *row.SwarmTaskID, itemID),
			)
		}
		if in.SwarmTaskID != nil {
			if err := s.assertSwarmTaskInScope(ctx, *in.SwarmTaskID, caller); err != nil {
				return nil, err
			}
		}
	}
	if in.SetParentItemID && in.ParentItemID != nil {
		parentRow, err := s.loadReadRow(ctx, *in.ParentItemID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, parentRow, caller, false); err != nil {
			return nil, err
		}
	}
	in.Force = false
	in.ForceReason = nil
	in.AllowReopen = false
	return s.updateItem(ctx, itemID, in, caller.SessionID, caller.RunID)
}

// InternalAddComment enforces write scope and binds author_kind="bot" + author_bot_id=caller.BotID.
func (s *Service) InternalAddComment(
	ctx context.Context,
	caller InternalCallerScope,
	itemID, body string,
	attachments []string,
) (*CommentView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	botID := caller.BotID
	return s.AddComment(ctx, itemID, CreateCommentInput{
		AuthorKind:  CommentAuthorBot,
		AuthorBotID: &botID,
		Body:        body,
		Attachments: attachments,
	})
}

// InternalAddLink enforces write scope before binding a link to itemID.
func (s *Service) InternalAddLink(ctx context.Context, caller InternalCallerScope, itemID string, in CreateLinkInput) (*LinkView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	return s.AddLink(ctx, itemID, in)
}

// InternalShareItem grants another active Bot explicit read or write access to
// itemID. Only callers holding write scope on itemID may grant or update shares.
func (s *Service) InternalShareItem(
	ctx context.Context,
	caller InternalCallerScope,
	itemID, targetBotRef string,
	accessLevel ShareAccessLevel,
) (*ShareView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	if accessLevel == "" {
		accessLevel = ShareAccessRead
	}
	if accessLevel != ShareAccessRead && accessLevel != ShareAccessWrite {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid share access_level %q (allowed: read, write).", accessLevel),
		)
	}
	targetBotID, err := s.ResolveOwnerBotID(ctx, targetBotRef)
	if err != nil {
		return nil, err
	}
	targetBotRow, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.Eq(targetBotID)).
		First()
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	grantedBy := caller.BotID
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
			return nil, err
		}
		sh := tx.WorkItemShare
		existing, findErr := sh.WithContext(ctx).
			Where(sh.ItemID.Eq(itemID), sh.BotID.Eq(targetBotID)).
			First()
		switch {
		case findErr == nil && existing != nil:
			if _, err := sh.WithContext(ctx).
				Where(sh.ItemID.Eq(itemID), sh.BotID.Eq(targetBotID)).
				UpdateSimple(
					sh.AccessLevel.Value(string(accessLevel)),
					sh.GrantedByBotID.Value(grantedBy),
					sh.CreatedAt.Value(now),
				); err != nil {
				return nil, err
			}
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			if err := sh.WithContext(ctx).Create(&model.WorkItemShare{
				ItemID:         itemID,
				BotID:          targetBotID,
				AccessLevel:    string(accessLevel),
				GrantedByBotID: &grantedBy,
				CreatedAt:      now,
			}); err != nil {
				return nil, err
			}
		default:
			return nil, findErr
		}
		return touchWorkItemInTx(ctx, tx, item, now)
	}); err != nil {
		return nil, err
	}
	return &ShareView{
		ItemID:         itemID,
		BotID:          targetBotID,
		BotName:        targetBotRow.Name,
		AccessLevel:    accessLevel,
		GrantedByBotID: &grantedBy,
		CreatedAt:      now,
	}, nil
}

// CountSessionItems returns the number of work items directly associated with sessionID.
func (s *Service) CountSessionItems(ctx context.Context, sessionID string) (int64, error) {
	if strings.TrimSpace(sessionID) == "" {
		return 0, nil
	}
	return s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItem.SessionID.Eq(sessionID)).
		Count()
}

// InternalCheckReadScope verifies that caller has read visibility on itemID.
func (s *Service) InternalCheckReadScope(ctx context.Context, caller InternalCallerScope, itemID string) error {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return err
	}
	return s.assertInternalScope(ctx, row, caller, true)
}

// InternalDeleteItem deletes a work item strictly originated by caller.BotID.
// Human-created items (origin_bot_id == nil), items delegated from another Bot,
// and shared collaborator items cannot be deleted over the internal Agent Bridge.
func (s *Service) InternalDeleteItem(ctx context.Context, caller InternalCallerScope, itemID string) error {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return err
	}
	if row.OriginBotID == nil || *row.OriginBotID != caller.BotID {
		return errno.WorkItemScopeForbidden.WithMessage(
			fmt.Sprintf("Bot %q can only delete work items it originated.", caller.BotID),
		).WithDetails(map[string]string{"item_id": row.ID, "caller_bot_id": caller.BotID})
	}
	return s.DeleteItem(ctx, itemID, false)
}

// InternalUnshareItem revokes targetBotRef's share grant on itemID.
// Only callers holding write scope on itemID may revoke shares.
func (s *Service) InternalUnshareItem(
	ctx context.Context,
	caller InternalCallerScope,
	itemID, targetBotRef string,
) (resolvedBotID string, unshared bool, err error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return "", false, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return "", false, err
	}
	cleanTarget := strings.TrimSpace(targetBotRef)
	if cleanTarget == "" {
		return "", false, errno.ValidationError.WithMessage("bot_id must not be empty.")
	}
	targetID := cleanTarget
	if resolved, rErr := s.ResolveOwnerBotID(ctx, cleanTarget); rErr == nil {
		targetID = resolved
	} else {
		// Allow revoking a share referencing an archived Bot ID directly.
		var cnt int64
		if cErr := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItemShare{}).
			Where("item_id = ? AND bot_id = ?", itemID, cleanTarget).Count(&cnt).Error; cErr != nil {
			return "", false, cErr
		}
		if cnt == 0 {
			return "", false, rErr
		}
	}
	now := s.db.NowISO()
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, lErr := loadWorkItemOr404InTx(ctx, tx, itemID)
		if lErr != nil {
			return nil, lErr
		}
		sh := tx.WorkItemShare
		res, dErr := sh.WithContext(ctx).
			Where(sh.ItemID.Eq(itemID), sh.BotID.Eq(targetID)).
			Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		unshared = true
		return touchWorkItemInTx(ctx, tx, item, now)
	}); err != nil {
		return "", false, err
	}
	return targetID, unshared, nil
}

func (s *Service) loadReadRow(ctx context.Context, itemID string) (*model.WorkItem, error) {
	row, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).Where(s.db.ReaderQuery.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	return row, nil
}

func (s *Service) resolveCallerSwarmID(ctx context.Context, caller InternalCallerScope) (string, error) {
	if caller.SwarmID != nil && strings.TrimSpace(*caller.SwarmID) != "" {
		return strings.TrimSpace(*caller.SwarmID), nil
	}
	if caller.SessionID == "" {
		return "", nil
	}
	task, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.CoordinatorSessionID.Eq(caller.SessionID)).
		First()
	if err == nil {
		return task.SwarmID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	task2, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.AssignedSessionID.Eq(caller.SessionID)).
		First()
	if err == nil {
		return task2.SwarmID, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return "", err
}

func (s *Service) assertSwarmTaskInScope(ctx context.Context, swarmTaskID string, caller InternalCallerScope) error {
	callerSwarm, err := s.resolveCallerSwarmID(ctx, caller)
	if err != nil {
		return err
	}
	task, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).Where(s.db.ReaderQuery.SwarmTask.ID.Eq(swarmTaskID)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if callerSwarm == "" || task == nil || task.SwarmID != callerSwarm {
		return errno.WorkItemScopeForbidden.WithMessage(fmt.Sprintf("Swarm task %q is outside caller swarm scope.", swarmTaskID))
	}
	return nil
}

func (s *Service) hasAncestorBotOwnerOrOrigin(
	ctx context.Context,
	row *model.WorkItem,
	botID string,
) (bool, error) {
	if row == nil || row.ParentItemID == nil || botID == "" {
		return false, nil
	}
	visited := map[string]struct{}{row.ID: {}}
	curParentID := row.ParentItemID
	for depth := 0; curParentID != nil && depth < MaxItemTreeDepth+1; depth++ {
		pid := strings.TrimSpace(*curParentID)
		if pid == "" {
			break
		}
		if _, seen := visited[pid]; seen {
			break
		}
		visited[pid] = struct{}{}
		parent, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItem.ID.Eq(pid)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
		if isBotOwnerOrOrigin(parent, botID) {
			return true, nil
		}
		curParentID = parent.ParentItemID
	}
	return false, nil
}

func (s *Service) hasInternalWriteScope(
	ctx context.Context,
	row *model.WorkItem,
	caller InternalCallerScope,
	knownSwarmID string,
) (bool, string, error) {
	if isBotOwnerOrOrigin(row, caller.BotID) {
		return true, knownSwarmID, nil
	}
	if ok, err := s.hasAncestorBotOwnerOrOrigin(ctx, row, caller.BotID); err != nil {
		return false, knownSwarmID, err
	} else if ok {
		return true, knownSwarmID, nil
	}
	callerSwarm := knownSwarmID
	if callerSwarm == "" {
		var err error
		callerSwarm, err = s.resolveCallerSwarmID(ctx, caller)
		if err != nil {
			return false, "", err
		}
	}
	if row.SwarmTaskID != nil {
		if task, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
			Where(s.db.ReaderQuery.SwarmTask.ID.Eq(*row.SwarmTaskID)).First(); err == nil {
			if (task.AssignedBotID != nil && *task.AssignedBotID == caller.BotID) ||
				(task.OriginBotID != nil && *task.OriginBotID == caller.BotID) ||
				(caller.SessionID != "" && task.CoordinatorSessionID == caller.SessionID) {
				return true, callerSwarm, nil
			}
		}
	}
	// Explicit work_item_shares with access_level='write' also confer write scope.
	shareWriteCnt, sErr := s.db.ReaderQuery.WorkItemShare.WithContext(ctx).
		Where(
			s.db.ReaderQuery.WorkItemShare.ItemID.Eq(row.ID),
			s.db.ReaderQuery.WorkItemShare.BotID.Eq(caller.BotID),
			s.db.ReaderQuery.WorkItemShare.AccessLevel.Eq(string(ShareAccessWrite)),
		).
		Count()
	if sErr != nil {
		return false, callerSwarm, sErr
	}
	if shareWriteCnt > 0 {
		return true, callerSwarm, nil
	}
	return false, callerSwarm, nil
}

func (s *Service) assertInternalScope(
	ctx context.Context,
	row *model.WorkItem,
	caller InternalCallerScope,
	allowReadOnly bool,
) error {
	allowed, callerSwarm, err := s.hasInternalWriteScope(ctx, row, caller, "")
	if err != nil {
		return err
	}
	if allowed {
		return nil
	}
	if allowReadOnly {
		// 1. Descendant->ancestor readonly visibility (across up to 3 tree levels).
		if ok, dErr := s.hasDescendantOwnedByBot(ctx, row.ID, caller.BotID); dErr == nil && ok {
			return nil
		}
		// 2. Explicit work_item_shares read (or write) grant.
		shareCnt, shErr := s.db.ReaderQuery.WorkItemShare.WithContext(ctx).
			Where(
				s.db.ReaderQuery.WorkItemShare.ItemID.Eq(row.ID),
				s.db.ReaderQuery.WorkItemShare.BotID.Eq(caller.BotID),
			).
			Count()
		if shErr != nil {
			return shErr
		}
		if shareCnt > 0 {
			return nil
		}
		// 3. Forward swarm_task_id peer visibility within the same Swarm (read-only).
		if row.SwarmTaskID != nil && callerSwarm != "" {
			if task, tErr := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
				Where(s.db.ReaderQuery.SwarmTask.ID.Eq(*row.SwarmTaskID)).First(); tErr == nil && task.SwarmID == callerSwarm {
				return nil
			}
		}
		// 4. Reverse swarm_tasks.work_item_id link for assigned/origin Bot or same Swarm.
		if ok, rErr := s.hasReverseSwarmTaskReadScope(ctx, row.ID, caller.BotID, callerSwarm); rErr != nil {
			return rErr
		} else if ok {
			return nil
		}
	}
	return errno.WorkItemScopeForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to access work item %q.", caller.BotID, row.ID),
	).WithDetails(map[string]string{"item_id": row.ID, "caller_bot_id": caller.BotID})
}

func (s *Service) hasDescendantOwnedByBot(ctx context.Context, rootID, botID string) (bool, error) {
	children, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Select(s.db.ReaderQuery.WorkItem.ID, s.db.ReaderQuery.WorkItem.OwnerBotID).
		Where(s.db.ReaderQuery.WorkItem.ParentItemID.Eq(rootID)).
		Find()
	if err != nil || len(children) == 0 {
		return false, err
	}
	childIDs := make([]string, 0, len(children))
	for _, c := range children {
		if c.OwnerBotID == botID {
			return true, nil
		}
		childIDs = append(childIDs, c.ID)
	}
	grandCnt, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Where(
			s.db.ReaderQuery.WorkItem.ParentItemID.In(childIDs...),
			s.db.ReaderQuery.WorkItem.OwnerBotID.Eq(botID),
		).
		Count()
	if err != nil {
		return false, err
	}
	return grandCnt > 0, nil
}

func (s *Service) hasReverseSwarmTaskReadScope(
	ctx context.Context,
	itemID, callerBotID, callerSwarmID string,
) (bool, error) {
	q := s.db.ReaderDB.WithContext(ctx).Model(&model.SwarmTask{}).Where("work_item_id = ?", itemID)
	if callerSwarmID != "" {
		q = q.Where("(assigned_bot_id = ? OR origin_bot_id = ? OR swarm_id = ?)", callerBotID, callerBotID, callerSwarmID)
	} else {
		q = q.Where("(assigned_bot_id = ? OR origin_bot_id = ?)", callerBotID, callerBotID)
	}
	var cnt int64
	if err := q.Count(&cnt).Error; err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func isBotOwnerOrOrigin(row *model.WorkItem, botID string) bool {
	return row.OwnerBotID == botID || (row.OriginBotID != nil && *row.OriginBotID == botID)
}
