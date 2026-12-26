package workitem

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/page"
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
		return "", errno.NotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", trimmed))
	}
	byName, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.NameKey.Eq(nameKey), s.db.ReaderQuery.Bot.ArchivedAt.IsNull()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.NotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", trimmed))
		}
		return "", err
	}
	return byName.ID, nil
}

// InternalListItems lists work items visible inside caller's Bot or Swarm scope.
func (s *Service) InternalListItems(ctx context.Context, caller InternalCallerScope, opts ListOptions) (*ListResponse, error) {
	limit := page.ClampLimit(opts.Limit, DefaultItemsPageLimit, MaxItemsPageLimit)
	curUpdated, curID, hasCursor, err := page.DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	callerSwarmID, err := s.resolveCallerSwarmID(ctx, caller)
	if err != nil {
		return nil, err
	}

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.WorkItem{})
	db = applyListFilters(db, opts, curUpdated, curID, hasCursor)
	if callerSwarmID != "" {
		db = db.Where(
			"(owner_bot_id = ? OR origin_bot_id = ?"+
				" OR swarm_task_id IN (SELECT id FROM delegation_tasks WHERE swarm_id = ?)"+
				" OR id IN (SELECT work_item_id FROM delegation_tasks WHERE work_item_id IS NOT NULL AND (assigned_bot_id = ? OR origin_bot_id = ? OR swarm_id = ?))"+
				" OR id IN (SELECT item_id FROM work_item_shares WHERE bot_id = ?))",
			caller.BotID, caller.BotID,
			callerSwarmID,
			caller.BotID, caller.BotID, callerSwarmID,
			caller.BotID,
		)
	} else {
		db = db.Where(
			"(owner_bot_id = ? OR origin_bot_id = ?"+
				" OR id IN (SELECT work_item_id FROM delegation_tasks WHERE work_item_id IS NOT NULL AND (assigned_bot_id = ? OR origin_bot_id = ?))"+
				" OR id IN (SELECT item_id FROM work_item_shares WHERE bot_id = ?))",
			caller.BotID, caller.BotID,
			caller.BotID, caller.BotID,
			caller.BotID,
		)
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
	viewPtrs := make([]*View, len(views))
	for i := range views {
		viewPtrs[i] = &views[i]
	}
	s.filterInternalSources(ctx, caller, callerSwarmID, viewPtrs, nil)
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		enc := page.EncodeCursor(last.UpdatedAt, last.ID)
		nextCursor = &enc
	}
	return &ListResponse{Items: views, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// InternalGetItem fetches a work item detail after asserting read scope.
func (s *Service) InternalGetItem(ctx context.Context, caller InternalCallerScope, itemID string) (*DetailView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, true); err != nil {
		return nil, err
	}
	detail, err := s.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	viewPtrs := make([]*View, 0, 1+len(detail.Children))
	viewPtrs = append(viewPtrs, &detail.View)
	for i := range detail.Children {
		viewPtrs = append(viewPtrs, &detail.Children[i])
	}
	cmtPtrs := make([]*CommentView, len(detail.Comments))
	for i := range detail.Comments {
		cmtPtrs[i] = &detail.Comments[i]
	}
	s.filterInternalSources(ctx, caller, "", viewPtrs, cmtPtrs)
	return detail, nil
}

// InternalCreateItem validates referenced delegation scope before creating a
// flat work item.
func (s *Service) InternalCreateItem(ctx context.Context, caller InternalCallerScope, in CreateInput) (*View, error) {
	if in.SwarmTaskID != nil {
		if err := s.assertSwarmTaskInScope(ctx, *in.SwarmTaskID, caller); err != nil {
			return nil, err
		}
	}
	view, err := s.createItem(ctx, in, caller.SessionID, caller.RunID)
	if err != nil {
		return nil, err
	}
	s.filterInternalSources(ctx, caller, "", []*View{view}, nil)
	return view, nil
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
	if in.SwarmTaskID.Set {
		nextTaskID := in.SwarmTaskID.Ptr()
		if row.SwarmTaskID != nil && !equalStrPtr(nextTaskID, row.SwarmTaskID) {
			return nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Bot %q cannot unbind or replace existing swarm_task_id %q on work item %q.", caller.BotID, *row.SwarmTaskID, itemID),
			)
		}
		if nextTaskID != nil {
			if err := s.assertSwarmTaskInScope(ctx, *nextTaskID, caller); err != nil {
				return nil, err
			}
		}
	}
	in.Force = false
	in.ForceReason = nil
	in.AllowReopen = false
	view, err := s.updateItem(ctx, itemID, in, caller.SessionID, caller.RunID)
	if err != nil {
		return nil, err
	}
	s.filterInternalSources(ctx, caller, "", []*View{view}, nil)
	return view, nil
}

// InternalAddComment enforces write scope and binds author_kind="bot" + author_bot_id=caller.BotID,
// publishing a `commented` session.activity notice and backfilling the comment's source anchor.
func (s *Service) InternalAddComment(
	ctx context.Context,
	caller InternalCallerScope,
	itemID, body string,
	attachments []string,
) (*CommentView, error) {
	return s.InternalAddCommentWithOptions(ctx, caller, itemID, CreateCommentInput{
		Body:        body,
		Attachments: attachments,
	})
}

// InternalAddCommentWithOptions appends a bot-authored comment or structured
// progress checkpoint after verifying write scope.
func (s *Service) InternalAddCommentWithOptions(
	ctx context.Context,
	caller InternalCallerScope,
	itemID string,
	in CreateCommentInput,
) (*CommentView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	botID := caller.BotID
	in.AuthorKind = CommentAuthorBot
	in.AuthorBotID = &botID
	in.ReplyToAskID = nil
	in.SelectedOptionID = nil
	cmtView, err := s.AddComment(ctx, itemID, in)
	if err != nil {
		return nil, err
	}
	if targetSID := resolveActivitySessionID(caller.SessionID, row.SessionID); targetSID != "" {
		runIDPtr := optionalNonEmptyPtr(caller.RunID)
		if node := s.emitWorkItemCommentActivity(
			ctx,
			targetSID,
			runIDPtr,
			row.ID,
			row.Title,
			Status(row.Status),
			cmtView.Body,
		); node != nil {
			if s.backfillCommentSource(ctx, row.ID, cmtView.ID, node.SessionID, node.NodeID, runIDPtr) {
				cmtView.Source = sourceViewFromNode(node, runIDPtr)
			}
		}
	}
	s.filterInternalSources(ctx, caller, "", nil, []*CommentView{cmtView})
	return cmtView, nil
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
	grantedBy := caller.BotID
	return s.ShareWorkItem(ctx, itemID, targetBotRef, accessLevel, &grantedBy)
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

// InternalCheckWriteScope verifies that caller has write visibility on itemID.
func (s *Service) InternalCheckWriteScope(ctx context.Context, caller InternalCallerScope, itemID string) error {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return err
	}
	return s.assertInternalScope(ctx, row, caller, false)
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
		return errno.AuthForbidden.WithMessage(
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
	return s.UnshareWorkItem(ctx, itemID, targetBotRef)
}

// InternalListArtifacts lists shared artifacts for itemID after verifying read scope.
func (s *Service) InternalListArtifacts(
	ctx context.Context,
	caller InternalCallerScope,
	itemID string,
) (*ArtifactListResponse, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, true); err != nil {
		return nil, err
	}
	return s.listArtifactsUnchecked(ctx, itemID)
}

// InternalRegisterArtifact registers or writes an artifact under
// items/<item_id>/artifacts/ after verifying write scope on itemID.
func (s *Service) InternalRegisterArtifact(
	ctx context.Context,
	caller InternalCallerScope,
	itemID string,
	in RegisterArtifactInput,
) (*ArtifactView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, false); err != nil {
		return nil, err
	}
	if in.ProducerBotID == nil && strings.TrimSpace(caller.BotID) != "" {
		b := strings.TrimSpace(caller.BotID)
		in.ProducerBotID = &b
	}
	return s.RegisterArtifact(ctx, itemID, in)
}

// InternalGetArtifactMetadata returns read-only artifact metadata after
// verifying read scope on itemID.
func (s *Service) InternalGetArtifactMetadata(
	ctx context.Context,
	caller InternalCallerScope,
	itemID, relPath string,
) (*ArtifactView, error) {
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if err := s.assertInternalScope(ctx, row, caller, true); err != nil {
		return nil, err
	}
	return s.GetArtifactMetadata(ctx, itemID, relPath)
}

// CheckBotWriteScopeInTx verifies inside an open database query/transaction
// whether (botID, sessionID) holds write scope on row: owner/origin Bot,
// assigned/origin/coordinator of row.SwarmTaskID, or an explicit
// work_item_shares row with access_level='write'. Unauthorized callers receive
// 403 WORK_ITEM_SCOPE_FORBIDDEN.
func CheckBotWriteScopeInTx(
	ctx context.Context,
	q *query.Query,
	row *model.WorkItem,
	botID, sessionID string,
) error {
	cleanBot := strings.TrimSpace(botID)
	cleanSess := strings.TrimSpace(sessionID)
	if row == nil || cleanBot == "" {
		return errno.AuthForbidden.WithMessage("Authenticated Bot write scope is required for this work item.")
	}
	if isBotOwnerOrOrigin(row, cleanBot) {
		return nil
	}
	if row.SwarmTaskID != nil && strings.TrimSpace(*row.SwarmTaskID) != "" {
		task, err := q.DelegationTask.WithContext(ctx).
			Where(q.DelegationTask.ID.Eq(strings.TrimSpace(*row.SwarmTaskID))).
			First()
		if err == nil && task != nil {
			if (task.AssignedBotID != nil && *task.AssignedBotID == cleanBot) ||
				(task.OriginBotID != nil && *task.OriginBotID == cleanBot) ||
				(cleanSess != "" && task.CoordinatorSessionID == cleanSess) {
				return nil
			}
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	shareWriteCnt, sErr := q.WorkItemShare.WithContext(ctx).
		Where(
			q.WorkItemShare.ItemID.Eq(row.ID),
			q.WorkItemShare.BotID.Eq(cleanBot),
			q.WorkItemShare.AccessLevel.Eq(string(ShareAccessWrite)),
		).
		Count()
	if sErr != nil {
		return sErr
	}
	if shareWriteCnt > 0 {
		return nil
	}
	return errno.AuthForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to modify work item %q.", cleanBot, row.ID),
	).WithDetails(map[string]string{"item_id": row.ID, "caller_bot_id": cleanBot})
}

// RecordBotStatusComment records a Bot-to-Bot status update directly on the
// target work item's timeline after verifying write scope for authorBotID.
func (s *Service) RecordBotStatusComment(
	ctx context.Context,
	itemID, authorBotID, callerSessionID, body string,
) (string, error) {
	botID := strings.TrimSpace(authorBotID)
	if botID == "" {
		return "", errno.ValidationError.WithMessage("author_bot_id is required to record a status comment.")
	}
	row, err := s.loadReadRow(ctx, itemID)
	if err != nil {
		return "", err
	}
	if err := s.assertInternalScope(ctx, row, InternalCallerScope{
		BotID:     botID,
		SessionID: strings.TrimSpace(callerSessionID),
	}, false); err != nil {
		return "", err
	}
	cmt, err := s.AddComment(ctx, itemID, CreateCommentInput{
		AuthorKind:  CommentAuthorBot,
		AuthorBotID: &botID,
		Body:        body,
	})
	if err != nil {
		return "", err
	}
	return cmt.ID, nil
}

func (s *Service) loadReadRow(ctx context.Context, itemID string) (*model.WorkItem, error) {
	row, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).Where(s.db.ReaderQuery.WorkItem.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
		}
		return nil, err
	}
	return row, nil
}

func (s *Service) resolveCallerSwarmID(ctx context.Context, caller InternalCallerScope) (string, error) {
	if caller.SwarmID != nil && strings.TrimSpace(*caller.SwarmID) != "" {
		return strings.TrimSpace(*caller.SwarmID), nil
	}
	sid := strings.TrimSpace(caller.SessionID)
	if sid == "" {
		return "", nil
	}
	var taskRow model.DelegationTask
	err := s.db.ReaderDB.WithContext(ctx).
		Select("swarm_id").
		Where("coordinator_session_id = ? OR assigned_session_id = ?", sid, sid).
		Order("updated_at DESC, id DESC").
		Limit(1).
		Take(&taskRow).Error
	if err == nil && taskRow.SwarmID != "" {
		return taskRow.SwarmID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	var dispRow struct {
		SwarmID string `gorm:"column:swarm_id"`
	}
	err = s.db.ReaderDB.WithContext(ctx).
		Table("delegation_tasks").
		Select("delegation_tasks.swarm_id").
		Joins("JOIN delegation_dispatches ON delegation_dispatches.task_id = delegation_tasks.id").
		Where("delegation_dispatches.session_id = ?", sid).
		Order("delegation_dispatches.started_at DESC, delegation_dispatches.id DESC").
		Limit(1).
		Take(&dispRow).Error
	if err == nil && dispRow.SwarmID != "" {
		return dispRow.SwarmID, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	sess, sErr := s.db.ReaderQuery.Session.WithContext(ctx).Where(s.db.ReaderQuery.Session.ID.Eq(sid)).First()
	if errors.Is(sErr, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if sErr != nil {
		return "", sErr
	}
	if sess.ParentCallID == nil || !strings.HasPrefix(*sess.ParentCallID, "swarm:") {
		return "", nil
	}
	parts := strings.SplitN(*sess.ParentCallID, ":", 3)
	if len(parts) >= 2 && parts[1] != "" {
		return parts[1], nil
	}
	return "", nil
}

func (s *Service) assertSwarmTaskInScope(ctx context.Context, swarmTaskID string, caller InternalCallerScope) error {
	callerSwarm, err := s.resolveCallerSwarmID(ctx, caller)
	if err != nil {
		return err
	}
	task, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).Where(s.db.ReaderQuery.DelegationTask.ID.Eq(swarmTaskID)).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if callerSwarm == "" || task == nil || task.SwarmID != callerSwarm {
		return errno.AuthForbidden.WithMessage(fmt.Sprintf("Swarm task %q is outside caller swarm scope.", swarmTaskID))
	}
	return nil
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
	callerSwarm := knownSwarmID
	if callerSwarm == "" {
		var err error
		callerSwarm, err = s.resolveCallerSwarmID(ctx, caller)
		if err != nil {
			return false, "", err
		}
	}
	if row.SwarmTaskID != nil {
		if task, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
			Where(s.db.ReaderQuery.DelegationTask.ID.Eq(*row.SwarmTaskID)).First(); err == nil {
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
		// 1. Explicit work_item_shares read (or write) grant.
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
		// 2. Forward swarm_task_id peer visibility within the same scope (read-only).
		if row.SwarmTaskID != nil && callerSwarm != "" {
			if task, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
				Where(s.db.ReaderQuery.DelegationTask.ID.Eq(*row.SwarmTaskID)).First(); tErr == nil && task.SwarmID == callerSwarm {
				return nil
			}
		}
		// 3. Reverse delegation_tasks.work_item_id link for assigned/origin Bot or same scope.
		if ok, rErr := s.hasReverseSwarmTaskReadScope(ctx, row.ID, caller.BotID, callerSwarm); rErr != nil {
			return rErr
		} else if ok {
			return nil
		}
	}
	return errno.AuthForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to access work item %q.", caller.BotID, row.ID),
	).WithDetails(map[string]string{"item_id": row.ID, "caller_bot_id": caller.BotID})
}

func (s *Service) hasReverseSwarmTaskReadScope(
	ctx context.Context,
	itemID, callerBotID, callerSwarmID string,
) (bool, error) {
	q := s.db.ReaderDB.WithContext(ctx).Model(&model.DelegationTask{}).Where("work_item_id = ?", itemID)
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
