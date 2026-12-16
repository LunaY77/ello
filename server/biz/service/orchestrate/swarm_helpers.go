package orchestrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func (s *SwarmService) getTaskRow(ctx context.Context, taskID string) (*model.SwarmTask, error) {
	row, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.ID.Eq(taskID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", taskID))
		}
		return nil, err
	}
	return row, nil
}

func (s *SwarmService) getParentDepthForSession(ctx context.Context, sessionID string) (int64, error) {
	if strings.TrimSpace(sessionID) == "" {
		return 0, nil
	}
	row, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Select(s.db.ReaderQuery.SwarmTask.Depth).
		Where(s.db.ReaderQuery.SwarmTask.AssignedSessionID.Eq(sessionID)).
		Order(s.db.ReaderQuery.SwarmTask.CreatedAt.Desc(), s.db.ReaderQuery.SwarmTask.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return row.Depth, nil
}

func (s *SwarmService) queryTasksBySwarm(
	ctx context.Context,
	swarmID string,
	status *SwarmTaskStatus,
	limit, offset int,
) ([]*model.SwarmTask, error) {
	q := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.SwarmID.Eq(swarmID))
	if status != nil && *status != "" {
		q = q.Where(s.db.ReaderQuery.SwarmTask.Status.Eq(string(*status)))
	}
	return q.Order(
		s.db.ReaderQuery.SwarmTask.UpdatedAt.Desc(),
		s.db.ReaderQuery.SwarmTask.ID.Desc(),
	).Offset(offset).Limit(limit).Find()
}

func (s *SwarmService) queryDispatchesBySwarm(ctx context.Context, swarmID string, limit int) ([]*model.SwarmDispatch, error) {
	var rows []*model.SwarmDispatch
	err := s.db.ReaderDB.WithContext(ctx).
		Table("swarm_dispatches").
		Joins("JOIN swarm_tasks ON swarm_tasks.id = swarm_dispatches.task_id").
		Where("swarm_tasks.swarm_id = ?", swarmID).
		Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func (s *SwarmService) hydrateTasks(ctx context.Context, rows []*model.SwarmTask) ([]SwarmTaskView, error) {
	if len(rows) == 0 {
		return []SwarmTaskView{}, nil
	}
	maps, err := s.loadHydrationMaps(ctx, rows)
	if err != nil {
		return nil, err
	}
	views := make([]SwarmTaskView, len(rows))
	for i, row := range rows {
		originID, originName, assignedName, wtBranch := maps.resolve(row)
		views[i] = rowToSwarmTaskView(row, s.redactor, originID, originName, assignedName, wtBranch)
	}
	return views, nil
}

func (s *SwarmService) loadHydrationMaps(ctx context.Context, rows []*model.SwarmTask) (taskHydrationMaps, error) {
	maps := taskHydrationMaps{
		sessionBotIDs:    make(map[string]string),
		botNames:         make(map[string]string),
		worktreeBranches: make(map[string]string),
	}
	missingOriginSIDs, botIDSet, wtIDSet := collectHydrationIDs(rows)
	if err := s.fillMissingOriginSessions(ctx, missingOriginSIDs, maps.sessionBotIDs, botIDSet); err != nil {
		return maps, err
	}
	if err := s.fillBotNames(ctx, botIDSet, maps.botNames); err != nil {
		return maps, err
	}
	if err := s.fillWorktreeBranches(ctx, wtIDSet, maps.worktreeBranches); err != nil {
		return maps, err
	}
	return maps, nil
}

func collectHydrationIDs(rows []*model.SwarmTask) ([]string, map[string]struct{}, map[string]struct{}) {
	missingOriginSIDs := make([]string, 0)
	botIDSet := make(map[string]struct{})
	wtIDSet := make(map[string]struct{})
	for _, r := range rows {
		if r.OriginBotID == nil {
			missingOriginSIDs = append(missingOriginSIDs, r.CoordinatorSessionID)
		} else {
			botIDSet[*r.OriginBotID] = struct{}{}
		}
		if r.AssignedBotID != nil {
			botIDSet[*r.AssignedBotID] = struct{}{}
		}
		if r.WorktreeID != nil {
			wtIDSet[*r.WorktreeID] = struct{}{}
		}
	}
	return missingOriginSIDs, botIDSet, wtIDSet
}

func (s *SwarmService) fillMissingOriginSessions(ctx context.Context, sids []string, dst map[string]string, botIDSet map[string]struct{}) error {
	if len(sids) == 0 {
		return nil
	}
	sessRows, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.BotID).
		Where(s.db.ReaderQuery.Session.ID.In(sids...)).
		Find()
	if err != nil {
		return err
	}
	for _, sr := range sessRows {
		dst[sr.ID] = sr.BotID
		botIDSet[sr.BotID] = struct{}{}
	}
	return nil
}

func (s *SwarmService) fillBotNames(ctx context.Context, botIDSet map[string]struct{}, dst map[string]string) error {
	if len(botIDSet) == 0 {
		return nil
	}
	botRows, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.In(mapKeys(botIDSet)...)).
		Find()
	if err != nil {
		return err
	}
	for _, br := range botRows {
		dst[br.ID] = br.Name
	}
	return nil
}

func (s *SwarmService) fillWorktreeBranches(ctx context.Context, wtIDSet map[string]struct{}, dst map[string]string) error {
	if len(wtIDSet) == 0 {
		return nil
	}
	wtRows, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
		Select(s.db.ReaderQuery.Worktree.ID, s.db.ReaderQuery.Worktree.Branch).
		Where(s.db.ReaderQuery.Worktree.ID.In(mapKeys(wtIDSet)...)).
		Find()
	if err != nil {
		return err
	}
	for _, wr := range wtRows {
		dst[wr.ID] = wr.Branch
	}
	return nil
}

func (s *SwarmService) hydrateAndPublishTask(ctx context.Context, row *model.SwarmTask, op string) (SwarmTaskView, error) {
	views, err := s.hydrateTasks(ctx, []*model.SwarmTask{row})
	if err != nil {
		return SwarmTaskView{}, err
	}
	view := views[0]
	if s.events != nil {
		rev := row.Revision
		s.events.PublishNamed(
			"swarm.task_updated",
			"swarm_task",
			row.ID,
			op,
			&rev,
			swarmTaskEventPayload{
				TaskID:               row.ID,
				SwarmID:              row.SwarmID,
				CoordinatorSessionID: row.CoordinatorSessionID,
				OriginBotID:          view.OriginBotID,
				OriginBotName:        view.OriginBotName,
				Title:                row.Title,
				Status:               row.Status,
				ActiveDispatchID:     row.ActiveDispatchID,
				AssignedBotID:        row.AssignedBotID,
				AssignedBotName:      view.AssignedBotName,
				AssignedSessionID:    row.AssignedSessionID,
				WorktreeID:           row.WorktreeID,
				WorktreeBranch:       view.WorktreeBranch,
				Result:               view.Result,
				Revision:             row.Revision,
			},
			swarmTaskOutboxScope(row),
			0,
		)
	}
	return view, nil
}

func (s *SwarmService) publishDispatchEvent(row *model.SwarmDispatch, swarmID, op string) {
	if s.events == nil || row == nil {
		return
	}
	s.events.PublishNamed(
		"swarm.dispatch_updated",
		"swarm_dispatch",
		row.ID,
		op,
		nil,
		swarmDispatchEventPayload{
			DispatchID: row.ID,
			TaskID:     row.TaskID,
			SwarmID:    swarmID,
			RunID:      row.RunID,
			SessionID:  row.SessionID,
			BotID:      row.BotID,
			Attempt:    row.Attempt,
			Status:     row.Status,
		},
		map[string]string{"swarm_id": swarmID, "bot_id": row.BotID, "session_id": row.SessionID},
		0,
	)
}

func (s *SwarmService) resolveSpawnWorkItem(
	ctx context.Context,
	explicitID *string,
	specJSON json.RawMessage,
	coordinatorBotID, swarmID string,
) (*string, bool, error) {
	resolved := cleanOptionalText(explicitID)
	fromSpec := false
	if resolved == nil {
		var specMeta struct {
			WorkItemID string `json:"work_item_id"`
			ItemID     string `json:"item_id"`
		}
		if err := json.Unmarshal(specJSON, &specMeta); err == nil {
			if w := strings.TrimSpace(specMeta.WorkItemID); w != "" {
				resolved = &w
				fromSpec = true
			} else if id := strings.TrimSpace(specMeta.ItemID); strings.HasPrefix(id, constants.PrefixWorkItem) {
				resolved = &id
				fromSpec = true
			}
		}
	}
	if resolved == nil {
		return nil, false, nil
	}
	item, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItem.ID.Eq(*resolved)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if fromSpec {
				return nil, false, nil
			}
			return nil, false, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", *resolved))
		}
		return nil, false, err
	}
	allowed, err := s.coordinatorCanAccessWorkItem(ctx, item, coordinatorBotID, swarmID)
	if err != nil {
		return nil, false, err
	}
	if allowed {
		return resolved, true, nil
	}
	if fromSpec {
		return nil, false, nil
	}
	return nil, false, errno.WorkItemScopeForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to bind work item %q.", coordinatorBotID, *resolved),
	)
}

func (s *SwarmService) coordinatorCanAccessWorkItem(ctx context.Context, item *model.WorkItem, botID, swarmID string) (bool, error) {
	if item.OwnerBotID == botID || (item.OriginBotID != nil && *item.OriginBotID == botID) {
		return true, nil
	}
	if item.ParentItemID != nil {
		parent, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItem.ID.Eq(*item.ParentItemID)).
			First()
		if err == nil && (parent.OwnerBotID == botID || (parent.OriginBotID != nil && *parent.OriginBotID == botID)) {
			return true, nil
		}
	}
	if item.SwarmTaskID != nil {
		t, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
			Where(s.db.ReaderQuery.SwarmTask.ID.Eq(*item.SwarmTaskID)).
			First()
		if err == nil && t.SwarmID == swarmID {
			return true, nil
		}
	}
	cnt, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(
			s.db.ReaderQuery.SwarmTask.WorkItemID.Eq(item.ID),
			s.db.ReaderQuery.SwarmTask.SwarmID.Eq(swarmID),
		).
		Count()
	return cnt > 0, err
}

func (s *SwarmService) prepareTaskWorktree(
	ctx context.Context,
	coordinatorSID string,
	explicitWT *string,
	mode SwarmWorktreeMode,
	title string,
) (string, error) {
	if clean := cleanOptionalText(explicitWT); clean != nil {
		return *clean, nil
	}
	if mode != WorktreeModeNewChild || s.worktrees == nil {
		return "", nil
	}
	caller, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(coordinatorSID)).
		First()
	if err != nil || caller.ProjectID == nil {
		return "", nil
	}
	suffixID, err := constants.NewPrefixedID(constants.PrefixWorktree)
	if err != nil {
		return "", err
	}
	suffix := strings.ToLower(suffixID)
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	branch := fmt.Sprintf("ello/%s-%s", slugifyTitle(title), suffix)
	createdID, err := s.worktrees.CreateChildWorktree(ctx, *caller.ProjectID, caller.WorktreeID, branch, truncateRunes(title, 60))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(createdID), nil
}

func (s *SwarmService) verifyTaskMutationScope(ctx context.Context, task *model.SwarmTask, callerSID string, expectedSwarm *string) error {
	if expectedSwarm != nil && strings.TrimSpace(*expectedSwarm) != "" && task.SwarmID != strings.TrimSpace(*expectedSwarm) {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Task %q belongs to swarm %q, not %q.", task.ID, task.SwarmID, *expectedSwarm),
		)
	}
	if task.CoordinatorSessionID == callerSID {
		return nil
	}
	bound, err := FindSwarmIDForSession(ctx, s.db, callerSID)
	if err != nil {
		return err
	}
	if bound != task.SwarmID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Session %q does not belong to swarm %q.", callerSID, task.SwarmID),
		)
	}
	return nil
}

func (s *SwarmService) verifyDispatchReportScope(
	ctx context.Context,
	taskID, dispatchID, callerSID, callerBotID string,
	callerDispatchID, expectedSwarmID *string,
) error {
	if callerDispatchID != nil && strings.TrimSpace(*callerDispatchID) != "" && strings.TrimSpace(*callerDispatchID) != dispatchID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Run token is scoped to dispatch %q, cannot report for %q.", *callerDispatchID, dispatchID),
		)
	}
	taskRow, err := s.getTaskRow(ctx, taskID)
	if err != nil {
		return err
	}
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" && taskRow.SwarmID != strings.TrimSpace(*expectedSwarmID) {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Task %q belongs to swarm %q, not %q.", taskID, taskRow.SwarmID, *expectedSwarmID),
		)
	}
	dispRow, err := s.db.ReaderQuery.SwarmDispatch.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmDispatch.ID.Eq(dispatchID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Allow missing or mismatched dispatch IDs to reach fencedUpdateTask so
		// callers consistently receive 409 STALE_DISPATCH instead of 403.
		return nil
	}
	if err != nil {
		return err
	}
	if dispRow.TaskID != taskID {
		return nil
	}
	isOwner := dispRow.BotID == callerBotID && dispRow.SessionID == callerSID
	isCoordinator := taskRow.CoordinatorSessionID == callerSID
	if !isOwner && !isCoordinator {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Caller session %q is not authorized to report dispatch %q.", callerSID, dispatchID),
		)
	}
	return nil
}

func (s *SwarmService) verifyReviewScope(ctx context.Context, task *model.SwarmTask, callerSID string, expectedSwarm *string) error {
	if expectedSwarm != nil && strings.TrimSpace(*expectedSwarm) != "" {
		if task.SwarmID != strings.TrimSpace(*expectedSwarm) {
			return errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Reviewer swarm %q cannot review task %q in swarm %q.", *expectedSwarm, task.ID, task.SwarmID),
			)
		}
		return nil
	}
	if callerSID != "" {
		bound, err := FindSwarmIDForSession(ctx, s.db, callerSID)
		if err != nil {
			return err
		}
		if bound != "" && bound != task.SwarmID {
			return errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Session %q belongs to swarm %q, not %q.", callerSID, bound, task.SwarmID),
			)
		}
	}
	return nil
}

func (s *SwarmService) resolveWorktreePath(ctx context.Context, wtID *string) string {
	if wtID == nil || strings.TrimSpace(*wtID) == "" {
		return ""
	}
	wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
		Where(s.db.ReaderQuery.Worktree.ID.Eq(*wtID)).
		First()
	if err != nil {
		return ""
	}
	return wt.Path
}

func (s *SwarmService) releaseExternalLeases(ctx context.Context, dispatchID string) {
	if s.worktrees != nil {
		_ = s.worktrees.ReleaseDispatchLeases(ctx, dispatchID)
	}
}
