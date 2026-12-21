package swarm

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
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// workspaceBoundary describes the resolved filesystem directories authorized
// for a dispatched Swarm worker session.
type workspaceBoundary struct {
	AuthorizedCwd        string
	ReadOnly             bool
	ProjectRoot          string
	CoordinatorWorkspace string
	ExpectedOutputs      []string
}

// RecoverOrphanRunningTasks scans all persisted running Swarm tasks after
// server startup (following RunScheduler.RecoverOnStartup) and converges any
// task that has neither an active run (running/queued/waiting_for_user/
// waiting_for_peer) nor a pending run_queue_items entry (queued/steering) to
// failed with OrphanTaskFailureSummary so coordinators can immediately identify
// and reassign stranded work.
func (s *Service) RecoverOrphanRunningTasks(ctx context.Context) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	runningRows, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.Status.Eq(string(SwarmTaskRunning))).
		Order(s.db.ReaderQuery.SwarmTask.UpdatedAt.Asc(), s.db.ReaderQuery.SwarmTask.ID.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan running swarm tasks for orphan recovery: %w", err)
	}
	return s.reconcileOrphanRows(ctx, runningRows, true)
}

// reconcileOrphanRunningTasksForSwarm checks running tasks inside swarmID
// during Status reconciliation and converges any task whose underlying worker
// run terminated unexpectedly (interrupted/failed/cancelled) with zero remaining
// active or queued runs. Unlike startup recovery, runtime reconciliation
// requires persisted evidence of a terminated run or cancelled queue item so
// deferred or stub-scheduler dispatches that never spawned a DB run row are
// never falsely failed.
func (s *Service) reconcileOrphanRunningTasksForSwarm(ctx context.Context, swarmID string) ([]string, error) {
	if s == nil || s.db == nil || strings.TrimSpace(swarmID) == "" {
		return nil, nil
	}
	runningRows, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(
			s.db.ReaderQuery.SwarmTask.SwarmID.Eq(swarmID),
			s.db.ReaderQuery.SwarmTask.Status.Eq(string(SwarmTaskRunning)),
		).
		Find()
	if err != nil {
		return nil, err
	}
	return s.reconcileOrphanRows(ctx, runningRows, false)
}

func (s *Service) reconcileOrphanRows(ctx context.Context, runningRows []*model.SwarmTask, startupMode bool) ([]string, error) {
	if len(runningRows) == 0 {
		return nil, nil
	}
	sessionSet := make(map[string]struct{}, len(runningRows))
	dispSet := make(map[string]struct{}, len(runningRows))
	for _, row := range runningRows {
		if row.AssignedSessionID != nil && strings.TrimSpace(*row.AssignedSessionID) != "" {
			sessionSet[strings.TrimSpace(*row.AssignedSessionID)] = struct{}{}
		}
		if row.ActiveDispatchID != nil && strings.TrimSpace(*row.ActiveDispatchID) != "" {
			dispSet[strings.TrimSpace(*row.ActiveDispatchID)] = struct{}{}
		}
	}
	sessionIDs := mapKeys(sessionSet)
	dispIDs := mapKeys(dispSet)

	// 1. Detect every session/dispatch that still has an active run in SQLite or in memory.
	activeSessions := make(map[string]bool, len(sessionIDs))
	activeDispatches := make(map[string]bool, len(dispIDs))
	if s.scheduler != nil {
		for _, sid := range sessionIDs {
			if strings.TrimSpace(s.scheduler.ActiveRunID(sid)) != "" {
				activeSessions[sid] = true
			}
		}
	}
	activeStatuses := []string{"running", "queued", "waiting_for_user", "waiting_for_peer"}
	if len(sessionIDs) > 0 {
		var runs []*model.Run
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.Run{}).
			Select("session_id, dispatch_id").
			Where("session_id IN ? AND status IN ?", sessionIDs, activeStatuses).
			Find(&runs).Error; err != nil {
			return nil, err
		}
		for _, r := range runs {
			activeSessions[r.SessionID] = true
			if r.DispatchID != nil && strings.TrimSpace(*r.DispatchID) != "" {
				activeDispatches[strings.TrimSpace(*r.DispatchID)] = true
			}
		}
	}
	if len(dispIDs) > 0 {
		var dispRuns []*model.Run
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.Run{}).
			Select("session_id, dispatch_id").
			Where("dispatch_id IN ? AND status IN ?", dispIDs, activeStatuses).
			Find(&dispRuns).Error; err != nil {
			return nil, err
		}
		for _, r := range dispRuns {
			activeSessions[r.SessionID] = true
			if r.DispatchID != nil && strings.TrimSpace(*r.DispatchID) != "" {
				activeDispatches[strings.TrimSpace(*r.DispatchID)] = true
			}
		}
	}

	// 2. Detect every session/dispatch with a pending queued or steering item.
	queueStatuses := []string{"queued", "steering"}
	if len(sessionIDs) > 0 {
		var qItems []*model.RunQueueItem
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.RunQueueItem{}).
			Select("session_id, dispatch_id").
			Where("session_id IN ? AND status IN ?", sessionIDs, queueStatuses).
			Find(&qItems).Error; err != nil {
			return nil, err
		}
		for _, qi := range qItems {
			activeSessions[qi.SessionID] = true
			if qi.DispatchID != nil && strings.TrimSpace(*qi.DispatchID) != "" {
				activeDispatches[strings.TrimSpace(*qi.DispatchID)] = true
			}
		}
	}
	if len(dispIDs) > 0 {
		var dispQItems []*model.RunQueueItem
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.RunQueueItem{}).
			Select("session_id, dispatch_id").
			Where("dispatch_id IN ? AND status IN ?", dispIDs, queueStatuses).
			Find(&dispQItems).Error; err != nil {
			return nil, err
		}
		for _, qi := range dispQItems {
			activeSessions[qi.SessionID] = true
			if qi.DispatchID != nil && strings.TrimSpace(*qi.DispatchID) != "" {
				activeDispatches[strings.TrimSpace(*qi.DispatchID)] = true
			}
		}
	}

	// 3. Load active dispatch metadata for runtime evidence checks & convergence.
	dispatchByID := make(map[string]*model.SwarmDispatch, len(dispIDs))
	if len(dispIDs) > 0 {
		dRows, err := s.db.ReaderQuery.SwarmDispatch.WithContext(ctx).
			Where(s.db.ReaderQuery.SwarmDispatch.ID.In(dispIDs...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, d := range dRows {
			dispatchByID[d.ID] = d
		}
	}

	var recoveredIDs []string
	affectedSwarms := make(map[string]struct{})
	for _, row := range runningRows {
		sid := ""
		if row.AssignedSessionID != nil {
			sid = strings.TrimSpace(*row.AssignedSessionID)
		}
		did := ""
		if row.ActiveDispatchID != nil {
			did = strings.TrimSpace(*row.ActiveDispatchID)
		}
		if (sid != "" && activeSessions[sid]) || (did != "" && activeDispatches[did]) {
			continue
		}
		if !startupMode {
			// During live Status reconciliation, require positive DB evidence
			// that a worker run for this dispatch/session terminated abnormally
			// (interrupted/failed/cancelled) or its queue item was cancelled.
			terminated, tErr := s.hasTerminatedRunEvidence(ctx, row, dispatchByID[did])
			if tErr != nil {
				return recoveredIDs, tErr
			}
			if !terminated {
				continue
			}
		}
		converged, releasedDispID, cErr := s.convergeOrphanTaskToFailed(ctx, row.ID)
		if cErr != nil {
			s.logger.Warn("swarm: failed to converge orphan running task", "task_id", row.ID, "err", cErr)
			continue
		}
		if converged {
			recoveredIDs = append(recoveredIDs, row.ID)
			affectedSwarms[row.SwarmID] = struct{}{}
			if releasedDispID != "" {
				s.releaseExternalLeases(ctx, releasedDispID)
			}
			s.setAutoDispatchSuppressed(row.ID, false)
			_, _ = s.wakeTaskWaiters(row, SwarmTaskFailed, "", "", "")
		}
	}
	for swarmID := range affectedSwarms {
		if _, dagErr := s.EvaluateDAGConvergence(ctx, swarmID); dagErr != nil {
			s.logger.Warn("swarm: evaluate DAG convergence after orphan recovery failed", "swarm_id", swarmID, "err", dagErr)
		}
	}
	if len(recoveredIDs) > 0 {
		s.logger.Warn("swarm: converged orphan running tasks to failed",
			"count", len(recoveredIDs), "startup_mode", startupMode, "task_ids", recoveredIDs)
	}
	return recoveredIDs, nil
}

func (s *Service) hasTerminatedRunEvidence(ctx context.Context, task *model.SwarmTask, disp *model.SwarmDispatch) (bool, error) {
	abnormalStatuses := []string{"interrupted", "failed", "cancelled"}
	if disp != nil && disp.RunID != nil && strings.TrimSpace(*disp.RunID) != "" {
		var cnt int64
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.Run{}).
			Where("id = ? AND status IN ?", strings.TrimSpace(*disp.RunID), abnormalStatuses).
			Count(&cnt).Error; err != nil {
			return false, err
		}
		if cnt > 0 {
			return true, nil
		}
	}
	if task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) != "" {
		did := strings.TrimSpace(*task.ActiveDispatchID)
		var runCnt int64
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.Run{}).
			Where("dispatch_id = ? AND status IN ?", did, abnormalStatuses).
			Count(&runCnt).Error; err != nil {
			return false, err
		}
		if runCnt > 0 {
			return true, nil
		}
		var qCnt int64
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.RunQueueItem{}).
			Where("dispatch_id = ? AND status = ?", did, "cancelled").
			Count(&qCnt).Error; err != nil {
			return false, err
		}
		if qCnt > 0 {
			return true, nil
		}
	}
	if task.AssignedSessionID != nil && strings.TrimSpace(*task.AssignedSessionID) != "" &&
		disp != nil && strings.TrimSpace(disp.StartedAt) != "" {
		// Fallback for untagged legacy/manual runs (dispatch_id IS NULL) on the
		// assigned session. Never treat another dispatch's run or a user
		// foreground turn as termination evidence, and require strict
		// latest.CreatedAt > disp.StartedAt via dal.ParseISO so same-millisecond
		// prior failures cannot falsely kill a freshly spawned dispatch.
		sid := strings.TrimSpace(*task.AssignedSessionID)
		var latest model.Run
		err := s.db.ReaderDB.WithContext(ctx).
			Where("session_id = ? AND dispatch_id IS NULL AND trigger_kind <> ?", sid, "user").
			Order("created_at DESC, id DESC").
			Take(&latest).Error
		if err == nil {
			latestTime, lErr := dal.ParseISO(latest.CreatedAt)
			startedTime, sErr := dal.ParseISO(disp.StartedAt)
			if lErr != nil || sErr != nil || !latestTime.After(startedTime) {
				return false, nil
			}
			for _, st := range abnormalStatuses {
				if latest.Status == st {
					return true, nil
				}
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
	}
	return false, nil
}

// convergeOrphanTaskToFailed atomically transitions a still-running orphaned
// Swarm task and its active dispatch into failed, writes OrphanTaskFailureSummary
// into result_json and progress_note, deletes its DB worktree leases, records
// a WorkItem settlement timeline entry, and emits Outbox events.
func (s *Service) convergeOrphanTaskToFailed(ctx context.Context, taskID string) (bool, string, error) {
	now := s.db.NowISO()
	resBytes, err := ports.MarshalJSONNoEscape(struct {
		FailureSummary  string `json:"failure_summary"`
		OrphanRecovered bool   `json:"orphan_recovered"`
	}{
		FailureSummary:  OrphanTaskFailureSummary,
		OrphanRecovered: true,
	})
	if err != nil {
		return false, "", err
	}
	resStr := string(resBytes)

	var (
		converged      bool
		releasedDispID string
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, qErr := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(taskID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, qErr
		}
		if task.Status != string(SwarmTaskRunning) {
			return nil, nil
		}
		nextRev := task.Revision + 1
		if _, uErr := tx.SwarmTask.WithContext(ctx).
			Where(tx.SwarmTask.ID.Eq(task.ID), tx.SwarmTask.Status.Eq(string(SwarmTaskRunning))).
			UpdateSimple(
				tx.SwarmTask.Status.Value(string(SwarmTaskFailed)),
				tx.SwarmTask.ResultJSON.Value(resStr),
				tx.SwarmTask.Revision.Value(nextRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); uErr != nil {
			return nil, uErr
		}

		events := make([]dal.OutboxEvent, 0, 4)
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: task.ID,
			Scope:    swarmTaskOutboxScope(task),
			Revision: &nextRev,
			Patch: swarmTaskUpdatedPatch{
				Status:           string(SwarmTaskFailed),
				ActiveDispatchID: task.ActiveDispatchID,
			},
		})

		targetBotID := ""
		if task.AssignedBotID != nil {
			targetBotID = strings.TrimSpace(*task.AssignedBotID)
		}
		if task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) != "" {
			dispID := strings.TrimSpace(*task.ActiveDispatchID)
			releasedDispID = dispID
			if disp, dErr := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(dispID)).First(); dErr == nil && disp != nil {
				if targetBotID == "" {
					targetBotID = disp.BotID
				}
				if disp.Status == string(SwarmDispatchRunning) {
					if _, duErr := tx.SwarmDispatch.WithContext(ctx).
						Where(tx.SwarmDispatch.ID.Eq(disp.ID)).
						UpdateSimple(
							tx.SwarmDispatch.Status.Value(string(SwarmDispatchFailed)),
							tx.SwarmDispatch.EndedAt.Value(now),
							tx.SwarmDispatch.ProgressNote.Value(OrphanTaskFailureSummary),
						); duErr != nil {
						return nil, duErr
					}
					events = append(events, dal.OutboxEvent{
						Entity:   "swarm_dispatch",
						Action:   dal.ChangeActionStateChanged,
						EntityID: disp.ID,
						Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": disp.BotID, "session_id": disp.SessionID},
						Patch:    swarmDispatchPatch{TaskID: task.ID, Status: string(SwarmDispatchFailed)},
					})
				}
			}
			if _, lErr := tx.WorktreeLease.WithContext(ctx).
				Where(tx.WorktreeLease.HolderDispatchID.Eq(dispID)).
				Delete(); lErr != nil {
				return nil, lErr
			}
		}

		if task.WorkItemID != nil && strings.TrimSpace(*task.WorkItemID) != "" {
			targetName := workitem.LookupPureBotNameInTx(ctx, tx, targetBotID)
			body := workitem.FormatSwarmTaskSettledEvent(string(SwarmTaskFailed), targetName, task.Title)
			wiEvs, wiErr := workitem.RecordSystemEventInTx(ctx, tx, *task.WorkItemID, body, now)
			if wiErr != nil {
				return nil, wiErr
			}
			events = append(events, wiEvs...)
		}
		converged = true
		return events, nil
	})
	return converged, releasedDispID, err
}

// Cancel atomically cancels a non-terminal Swarm task and its active dispatch,
// terminates any live or queued worker run via RunCancelPort (releasing its
// concurrency slot), releases worktree leases ONLY after the worker run is
// confirmed stopped, and clears active_run_status.
//
// Authorization invariant: only the task's coordinator session or an ancestor
// coordinator session in the same Swarm may cancel a task; assigned worker
// dispatches/sessions (including self-delegated --to <self> and nested A->B->A
// workers) and out-of-swarm callers are rejected with 403 SWARM_SCOPE_FORBIDDEN.
func (s *Service) Cancel(ctx context.Context, in CancelTaskInput) (*CancelTaskResult, error) {
	taskRow, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.verifyCancelAuthority(ctx, taskRow, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if isTerminalSwarmTaskStatus(TaskStatus(taskRow.Status)) {
		return nil, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q is already in terminal status %q and cannot be cancelled.", taskRow.ID, taskRow.Status),
		)
	}

	cleanReason := ports.CleanOptionalText(in.Reason)
	cancelPayload := struct {
		Cancelled bool    `json:"cancelled"`
		Reason    *string `json:"reason,omitempty"`
	}{
		Cancelled: true,
		Reason:    cleanReason,
	}
	resBytes, err := ports.MarshalJSONNoEscape(cancelPayload)
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)

	now := s.db.NowISO()
	var (
		updatedTask  *model.SwarmTask
		updatedDisp  *model.SwarmDispatch
		targetSID    string
		targetDispID string
		targetRunID  string
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, qErr := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(in.TaskID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", in.TaskID))
			}
			return nil, qErr
		}
		if isTerminalSwarmTaskStatus(TaskStatus(task.Status)) {
			return nil, errno.SwarmInvalidState.WithMessage(
				fmt.Sprintf("Task %q is already in terminal status %q and cannot be cancelled.", task.ID, task.Status),
			)
		}

		nextRev := task.Revision + 1
		if _, uErr := tx.SwarmTask.WithContext(ctx).
			Where(tx.SwarmTask.ID.Eq(task.ID)).
			UpdateSimple(
				tx.SwarmTask.Status.Value(string(SwarmTaskCancelled)),
				tx.SwarmTask.ResultJSON.Value(resStr),
				tx.SwarmTask.Revision.Value(nextRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); uErr != nil {
			return nil, uErr
		}
		task.Status = string(SwarmTaskCancelled)
		task.ResultJSON = &resStr
		task.Revision = nextRev
		task.UpdatedAt = now
		updatedTask = task
		if task.AssignedSessionID != nil {
			targetSID = strings.TrimSpace(*task.AssignedSessionID)
		}

		events := make([]dal.OutboxEvent, 0, 4)
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: task.ID,
			Scope:    swarmTaskOutboxScope(task),
			Revision: &nextRev,
			Patch: swarmTaskUpdatedPatch{
				Status:           string(SwarmTaskCancelled),
				ActiveDispatchID: task.ActiveDispatchID,
			},
		})

		targetBotID := ""
		if task.AssignedBotID != nil {
			targetBotID = strings.TrimSpace(*task.AssignedBotID)
		}
		if task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) != "" {
			dispID := strings.TrimSpace(*task.ActiveDispatchID)
			targetDispID = dispID
			if disp, dErr := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(dispID)).First(); dErr == nil && disp != nil {
				if targetSID == "" {
					targetSID = strings.TrimSpace(disp.SessionID)
				}
				if disp.RunID != nil {
					targetRunID = strings.TrimSpace(*disp.RunID)
				}
				if targetBotID == "" {
					targetBotID = disp.BotID
				}
				if disp.Status == string(SwarmDispatchRunning) || disp.Status == string(SwarmDispatchPending) {
					if cleanReason != nil {
						if _, duErr := tx.SwarmDispatch.WithContext(ctx).
							Where(tx.SwarmDispatch.ID.Eq(disp.ID)).
							UpdateSimple(
								tx.SwarmDispatch.Status.Value(string(SwarmDispatchCancelled)),
								tx.SwarmDispatch.EndedAt.Value(now),
								tx.SwarmDispatch.ProgressNote.Value(*cleanReason),
							); duErr != nil {
							return nil, duErr
						}
						disp.ProgressNote = cleanReason
					} else {
						if _, duErr := tx.SwarmDispatch.WithContext(ctx).
							Where(tx.SwarmDispatch.ID.Eq(disp.ID)).
							UpdateSimple(
								tx.SwarmDispatch.Status.Value(string(SwarmDispatchCancelled)),
								tx.SwarmDispatch.EndedAt.Value(now),
							); duErr != nil {
							return nil, duErr
						}
					}
					disp.Status = string(SwarmDispatchCancelled)
					disp.EndedAt = &now
					events = append(events, dal.OutboxEvent{
						Entity:   "swarm_dispatch",
						Action:   dal.ChangeActionStateChanged,
						EntityID: disp.ID,
						Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": disp.BotID, "session_id": disp.SessionID},
						Patch:    swarmDispatchPatch{TaskID: task.ID, Status: string(SwarmDispatchCancelled)},
					})
				}
				updatedDisp = disp
			}
		}

		if task.WorkItemID != nil && strings.TrimSpace(*task.WorkItemID) != "" {
			targetName := workitem.LookupPureBotNameInTx(ctx, tx, targetBotID)
			body := workitem.FormatSwarmTaskSettledEvent(string(SwarmTaskCancelled), targetName, task.Title)
			wiEvs, wiErr := workitem.RecordSystemEventInTx(ctx, tx, *task.WorkItemID, body, now)
			if wiErr != nil {
				return nil, wiErr
			}
			events = append(events, wiEvs...)
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	s.setAutoDispatchSuppressed(updatedTask.ID, false)

	// Terminate active/queued worker runs BEFORE releasing worktree leases so no
	// concurrent Spawn(existing_exclusive) or Reassign can acquire the worktree
	// while the cancelled worker process is still writing to disk.
	runCancelled := false
	safeToReleaseLease := true
	if canceller := s.runCanceller(); canceller != nil && targetSID != "" {
		stopped, cErr := canceller.CancelDispatchRun(ctx, targetSID, targetDispID, targetRunID)
		runCancelled = stopped
		if cErr != nil {
			safeToReleaseLease = false
			s.logger.Warn("swarm: worker run did not confirm exit during swarm cancel; retaining worktree lease",
				"task_id", updatedTask.ID, "dispatch_id", targetDispID, "session_id", targetSID, "err", cErr)
		}
	}

	if safeToReleaseLease && targetDispID != "" {
		releaseCtx := context.WithoutCancel(ctx)
		if lErr := s.releaseDispatchWorktreeLeases(releaseCtx, targetDispID); lErr != nil {
			s.logger.Warn("swarm: failed to delete worktree_leases after cancel",
				"task_id", updatedTask.ID, "dispatch_id", targetDispID, "err", lErr)
		}
		s.releaseExternalLeases(releaseCtx, targetDispID)
	}

	taskView, err := s.hydrateSingleTask(ctx, updatedTask)
	if err != nil {
		return nil, err
	}
	var dispView *DispatchView
	if updatedDisp != nil {
		dv := rowToSwarmDispatchView(updatedDisp, s.redactor, SwarmTaskCancelled)
		dispView = &dv
	}
	if _, dagErr := s.EvaluateDAGConvergence(ctx, updatedTask.SwarmID); dagErr != nil {
		s.logger.Warn("swarm: evaluate DAG convergence after cancel failed", "swarm_id", updatedTask.SwarmID, "err", dagErr)
	}
	workerBot := ""
	if updatedTask.AssignedBotID != nil {
		workerBot = *updatedTask.AssignedBotID
	}
	s.emitSwarmSettledActivity(ctx, updatedTask, targetSID, workerBot, SwarmTaskCancelled, &resStr)
	_, _ = s.wakeTaskWaiters(updatedTask, SwarmTaskCancelled, "", "", "")

	var respDispID *string
	if targetDispID != "" {
		idCopy := targetDispID
		respDispID = &idCopy
	}
	return &CancelTaskResult{
		TaskID:       updatedTask.ID,
		DispatchID:   respDispID,
		Status:       SwarmTaskCancelled,
		RunCancelled: runCancelled,
		Reason:       cleanReason,
		Task:         taskView,
		Dispatch:     dispView,
	}, nil
}

func (s *Service) runCanceller() ports.RunCancelPort {
	if s == nil {
		return nil
	}
	if s.canceller != nil {
		return s.canceller
	}
	if c, ok := s.scheduler.(ports.RunCancelPort); ok {
		return c
	}
	return nil
}

func (s *Service) releaseDispatchWorktreeLeases(ctx context.Context, dispatchID string) error {
	cleanID := strings.TrimSpace(dispatchID)
	if cleanID == "" {
		return nil
	}
	holderKey := "dispatch:" + cleanID
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.WorktreeLease.WithContext(ctx).
			Where(tx.WorktreeLease.HolderDispatchID.Eq(cleanID)).
			Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.WorktreeLease.WithContext(ctx).
			Where(tx.WorktreeLease.HolderKey.Eq(holderKey)).
			Delete(); err != nil {
			return nil, err
		}
		return nil, nil
	})
}

func (s *Service) verifyCancelAuthority(
	ctx context.Context,
	task *model.SwarmTask,
	callerSID, callerBotID string,
	callerDispatchID, expectedSwarm *string,
) error {
	if err := s.verifyTaskMutationScope(ctx, task, callerSID, expectedSwarm); err != nil {
		return err
	}
	cleanCallerSID := strings.TrimSpace(callerSID)
	cleanCoordSID := strings.TrimSpace(task.CoordinatorSessionID)

	// Hard worker self-cancel guard: reject the task's own active dispatch or
	// assigned worker session even under self-delegation (--to <self>) or nested
	// A->B->A delegation where OriginBotID == AssignedBotID == callerBotID.
	if callerDispatchID != nil && strings.TrimSpace(*callerDispatchID) != "" &&
		task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) == strings.TrimSpace(*callerDispatchID) {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Assigned worker dispatch %q cannot cancel its own task %q.", *callerDispatchID, task.ID),
		).WithDetails(map[string]string{
			"task_id":                task.ID,
			"coordinator_session_id": task.CoordinatorSessionID,
		})
	}
	if cleanCallerSID != "" && task.AssignedSessionID != nil &&
		strings.TrimSpace(*task.AssignedSessionID) == cleanCallerSID &&
		cleanCoordSID != cleanCallerSID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Assigned worker session %q cannot cancel its own task %q.", cleanCallerSID, task.ID),
		).WithDetails(map[string]string{
			"task_id":                task.ID,
			"coordinator_session_id": task.CoordinatorSessionID,
		})
	}

	// Direct coordinator session match.
	if cleanCallerSID != "" && cleanCoordSID == cleanCallerSID {
		return nil
	}

	// Walk up nested coordinator session lineage within the same Swarm (bounded
	// by NestedWorkerMaxDepth). Strictly verify session ancestry rather than
	// OriginBotID so a delegated worker session belonging to the same Bot cannot
	// cancel its own or an ancestor's task.
	curCoordSID := cleanCoordSID
	for range NestedWorkerMaxDepth {
		if curCoordSID == "" {
			break
		}
		parentTask, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
			Select(s.db.ReaderQuery.SwarmTask.CoordinatorSessionID).
			Where(
				s.db.ReaderQuery.SwarmTask.SwarmID.Eq(task.SwarmID),
				s.db.ReaderQuery.SwarmTask.AssignedSessionID.Eq(curCoordSID),
			).
			Order(s.db.ReaderQuery.SwarmTask.UpdatedAt.Desc(), s.db.ReaderQuery.SwarmTask.ID.Desc()).
			First()
		if err != nil {
			break
		}
		parentCoordSID := strings.TrimSpace(parentTask.CoordinatorSessionID)
		if cleanCallerSID != "" && parentCoordSID == cleanCallerSID {
			return nil
		}
		if parentCoordSID == curCoordSID {
			break
		}
		curCoordSID = parentCoordSID
	}
	return errno.SwarmScopeForbidden.WithMessage(
		fmt.Sprintf("Caller %q (session %q) is not a coordinator of task %q and cannot cancel it.", callerBotID, cleanCallerSID, task.ID),
	).WithDetails(map[string]string{
		"task_id":                task.ID,
		"coordinator_session_id": task.CoordinatorSessionID,
	})
}

// notifyCoordinatorAwaitingVerification persists a structured wakeup mail to
// the coordinator and schedules an immediate wake whenever deterministic
// verification passes on a task requiring independent review. On resubmission
// after changes_requested, the prior review notes are attached so the
// coordinator/reviewer sees full round-to-round context alongside an executable
// `ello swarm review` command.
func (s *Service) notifyCoordinatorAwaitingVerification(
	ctx context.Context,
	task *model.SwarmTask,
	dispatchID, workerSID, workerBotID string,
	handoff HandoffPayload,
	receipt VerificationReceiptView,
	policy *VerificationPolicy,
) error {
	s.emitSwarmActivity(ctx, task.CoordinatorSessionID, sessjournal.SessionActivityEvent{
		ActivityID:   "swarm:" + task.ID,
		Domain:       sessjournal.ActivityDomainSwarm,
		Verb:         sessjournal.ActivityVerbSpawned,
		EntityID:     task.ID,
		State:        string(SwarmTaskAwaitingVerification),
		SubjectLabel: s.lookupBotDisplayName(ctx, workerBotID),
		Summary:      s.summarizeSwarmText(handoff.Summary, task.Title),
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     workerSID,
	})

	prevReceiptID, prevChangesNotes := s.lookupPreviousChangesRequested(ctx, task.ID, receipt.ID)
	reviewCmd := fmt.Sprintf(
		"ello swarm review --task %s --receipt %s --verdict approved|changes_requested --notes '...'",
		task.ID, receipt.ID,
	)

	var bodyBuilder strings.Builder
	fmt.Fprintf(&bodyBuilder,
		"Swarm task '%s' (task_id=%s, dispatch_id=%s) passed deterministic verification and is awaiting_verification (receipt=%s).\nHandoff summary: %s",
		task.Title, task.ID, dispatchID, receipt.ID, strings.TrimSpace(handoff.Summary),
	)
	if prevChangesNotes != "" {
		fmt.Fprintf(&bodyBuilder, "\nPrevious changes_requested (%s): %s", prevReceiptID, prevChangesNotes)
	}
	fmt.Fprintf(&bodyBuilder, "\nRun review: %s", reviewCmd)

	var reviewerBotID *string
	if policy != nil {
		reviewerBotID = policy.ReviewerBotID
	}
	payloadBytes, err := ports.MarshalJSONNoEscape(struct {
		TaskID                   string  `json:"task_id"`
		DispatchID               string  `json:"dispatch_id"`
		VerificationReceiptID    string  `json:"verification_receipt_id"`
		Title                    string  `json:"title"`
		Status                   string  `json:"status"`
		HandoffSummary           string  `json:"handoff_summary"`
		PreviousReceiptID        string  `json:"previous_receipt_id,omitempty"`
		PreviousChangesRequested string  `json:"previous_changes_requested,omitempty"`
		ReviewerBotID            *string `json:"reviewer_bot_id,omitempty"`
		ReviewCommand            string  `json:"review_command"`
		Body                     string  `json:"body"`
		FromBotID                string  `json:"from_bot_id,omitempty"`
		FromSessionID            string  `json:"from_session_id,omitempty"`
	}{
		TaskID:                   task.ID,
		DispatchID:               dispatchID,
		VerificationReceiptID:    receipt.ID,
		Title:                    task.Title,
		Status:                   string(SwarmTaskAwaitingVerification),
		HandoffSummary:           strings.TrimSpace(handoff.Summary),
		PreviousReceiptID:        prevReceiptID,
		PreviousChangesRequested: prevChangesNotes,
		ReviewerBotID:            reviewerBotID,
		ReviewCommand:            reviewCmd,
		Body:                     bodyBuilder.String(),
		FromBotID:                workerBotID,
		FromSessionID:            workerSID,
	})
	if err != nil {
		return err
	}
	return s.deliverCoordinatorNotification(ctx, task, dispatchID, workerSID, workerBotID, string(payloadBytes), coordinatorNotifyMeta{
		status:        SwarmTaskAwaitingVerification,
		receiptID:     receipt.ID,
		reviewCommand: reviewCmd,
	})
}

func (s *Service) lookupPreviousChangesRequested(ctx context.Context, taskID, currentReceiptID string) (receiptID, notes string) {
	if s == nil || s.db == nil {
		return "", ""
	}
	vr := s.db.ReaderQuery.VerificationReceipt
	prev, err := vr.WithContext(ctx).
		Where(
			vr.TaskID.Eq(taskID),
			vr.ID.Neq(currentReceiptID),
			vr.ReviewVerdict.Eq(string(VerdictChangesRequested)),
		).
		Order(vr.VerifiedAt.Desc(), vr.ID.Desc()).
		First()
	if err != nil || prev == nil {
		return "", ""
	}
	noteText := ""
	if prev.ReviewNotes != nil {
		noteText = strings.TrimSpace(*prev.ReviewNotes)
	}
	if noteText == "" {
		noteText = "Changes requested in previous review round."
	}
	return prev.ID, noteText
}

type coordinatorNotifyMeta struct {
	status        TaskStatus
	receiptID     string
	reviewCommand string
}

// deliverCoordinatorNotification persists a coordinator reply BotMessage,
// wakes any synchronously blocked `ello swarm wait` coordinator inline (marking
// the notification consumed to skip redundant cold wakes), or otherwise wakes
// the coordinator session at PrioritySwarmCritical (`swarm_critical_wake`)
// honoring the three-stage pending -> queued -> consumed state machine.
func (s *Service) deliverCoordinatorNotification(
	ctx context.Context,
	task *model.SwarmTask,
	dispatchID, workerSID, workerBotID, payloadJSON string,
	meta coordinatorNotifyMeta,
) error {
	if task.CoordinatorSessionID == "" || task.CoordinatorSessionID == workerSID {
		_, _ = s.wakeTaskWaiters(task, meta.status, meta.receiptID, meta.reviewCommand, "")
		return nil
	}
	coordSess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(task.CoordinatorSessionID)).
		First()
	if err != nil || coordSess.ArchivedAt != nil {
		_, _ = s.wakeTaskWaiters(task, meta.status, meta.receiptID, meta.reviewCommand, "")
		return nil
	}
	coordBotID := coordSess.BotID
	if task.OriginBotID != nil && *task.OriginBotID != "" {
		coordBotID = *task.OriginBotID
	}

	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return err
	}
	now := s.db.NowISO()
	msgRow := &model.BotMessage{
		ID:            msgID,
		SwarmID:       task.SwarmID,
		FromSessionID: &workerSID,
		FromBotID:     workerBotID,
		ToSessionID:   &task.CoordinatorSessionID,
		ToBotID:       coordBotID,
		Kind:          "reply",
		PayloadJSON:   payloadJSON,
		Status:        "pending",
		DispatchID:    &dispatchID,
		AwaitsAnswer:  0,
		CreatedAt:     now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: msgID,
			Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": coordBotID, "session_id": task.CoordinatorSessionID},
			Patch:    botMessageOutboxPatch{Kind: "reply", Status: "pending"},
		}}, nil
	}); err != nil {
		return err
	}

	// If the coordinator is already synchronously awaiting this task via
	// `ello swarm wait`, wake it inline and mark the notification consumed so
	// no redundant cold wake turn is queued behind the active wait.
	if inlineWoken, wokenRunID := s.wakeTaskWaiters(task, meta.status, meta.receiptID, meta.reviewCommand, msgID); inlineWoken {
		opID := "swarm_wait:" + msgID
		if wokenRunID != "" {
			opID = wokenRunID
		}
		if uErr := s.persistSubmittedBotMessageReceipt(
			ctx, task.SwarmID, coordBotID, task.CoordinatorSessionID, msgID, "reply",
			ports.RunSubmissionResult{RunID: &opID, Disposition: "started"},
		); uErr != nil {
			s.logger.Warn("swarm: failed to mark inline-woken coordinator notification consumed", "msg_id", msgID, "err", uErr)
		}
		return nil
	}

	if s.scheduler == nil {
		return nil
	}
	coordBot, bErr := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.ID.Eq(coordBotID)).
		First()
	if bErr != nil || coordBot == nil || coordBot.Enabled == 0 || coordBot.Paused != 0 || coordBot.ArchivedAt != nil {
		return nil
	}
	wakeText := formatSettledReplyWakeText(msgRow)
	// Do NOT attach the worker's dispatchID to the coordinator's SubmitMessage
	// request: the coordinator is NOT executing the worker's dispatch, and
	// passing DispatchID: nil lets RunScheduler attempt LiveSteer seamlessly.
	sub, subErr := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    task.CoordinatorSessionID,
		InputID:      "mbx:" + msgID,
		Text:         wakeText,
		SourceKind:   "mailbox",
		TriggerKind:  "swarm_critical_wake",
		DeliveryMode: "auto",
		SwarmID:      &task.SwarmID,
		DispatchID:   nil,
	})
	if subErr != nil {
		if !errors.Is(subErr, errno.ServerDraining) {
			s.logger.Warn("swarm: failed to wake coordinator notification",
				"task_id", task.ID, "coordinator_session_id", task.CoordinatorSessionID, "err", subErr)
		}
		return nil
	}
	if uErr := s.persistSubmittedBotMessageReceipt(
		ctx, task.SwarmID, coordBotID, task.CoordinatorSessionID, msgID, "reply", sub,
	); uErr != nil {
		s.logger.Warn("swarm: failed to persist coordinator notification delivery receipt", "msg_id", msgID, "err", uErr)
	}
	return nil
}

// resolveWorkerWorkspaceBoundary collects the resolved working directory,
// lease access mode, project root, coordinator workspace, and expected output
// paths for inclusion in the worker's dispatch prompt.
func (s *Service) resolveWorkerWorkspaceBoundary(ctx context.Context, task *model.SwarmTask, dispatch *model.SwarmDispatch) workspaceBoundary {
	var b workspaceBoundary
	if s == nil || s.db == nil || task == nil {
		return b
	}
	var wtID string
	if task.WorktreeID != nil {
		wtID = strings.TrimSpace(*task.WorktreeID)
	}
	var assignedProjectID string
	if dispatch != nil && strings.TrimSpace(dispatch.SessionID) != "" {
		if sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.WorktreeID, s.db.ReaderQuery.Session.ProjectID).
			Where(s.db.ReaderQuery.Session.ID.Eq(dispatch.SessionID)).
			First(); err == nil && sess != nil {
			if wtID == "" && sess.WorktreeID != nil {
				wtID = strings.TrimSpace(*sess.WorktreeID)
			}
			if sess.ProjectID != nil {
				assignedProjectID = strings.TrimSpace(*sess.ProjectID)
			}
		}
	}
	if wtID != "" {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
			Select(s.db.ReaderQuery.Worktree.Path, s.db.ReaderQuery.Worktree.ProjectID).
			Where(s.db.ReaderQuery.Worktree.ID.Eq(wtID)).
			First(); err == nil && wt != nil {
			b.AuthorizedCwd = strings.TrimSpace(wt.Path)
			if assignedProjectID == "" {
				assignedProjectID = strings.TrimSpace(wt.ProjectID)
			}
		}
	}
	if dispatch != nil && strings.TrimSpace(dispatch.ID) != "" {
		if lease, err := s.db.ReaderQuery.WorktreeLease.WithContext(ctx).
			Select(s.db.ReaderQuery.WorktreeLease.Mode).
			Where(s.db.ReaderQuery.WorktreeLease.HolderDispatchID.Eq(dispatch.ID)).
			First(); err == nil && lease != nil && lease.Mode == "shared_readonly" {
			b.ReadOnly = true
		}
	}
	if strings.TrimSpace(task.CoordinatorSessionID) != "" {
		if coordSess, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.WorktreeID, s.db.ReaderQuery.Session.ProjectID).
			Where(s.db.ReaderQuery.Session.ID.Eq(task.CoordinatorSessionID)).
			First(); err == nil && coordSess != nil {
			if coordSess.WorktreeID != nil && strings.TrimSpace(*coordSess.WorktreeID) != "" {
				if cwt, wErr := s.db.ReaderQuery.Worktree.WithContext(ctx).
					Select(s.db.ReaderQuery.Worktree.Path).
					Where(s.db.ReaderQuery.Worktree.ID.Eq(strings.TrimSpace(*coordSess.WorktreeID))).
					First(); wErr == nil && cwt != nil {
					b.CoordinatorWorkspace = strings.TrimSpace(cwt.Path)
				}
			}
			if assignedProjectID == "" && coordSess.ProjectID != nil {
				assignedProjectID = strings.TrimSpace(*coordSess.ProjectID)
			}
		}
	}
	if assignedProjectID != "" {
		if proj, err := s.db.ReaderQuery.Project.WithContext(ctx).
			Select(s.db.ReaderQuery.Project.RootPath).
			Where(s.db.ReaderQuery.Project.ID.Eq(assignedProjectID)).
			First(); err == nil && proj != nil {
			b.ProjectRoot = strings.TrimSpace(proj.RootPath)
		}
	}
	if b.AuthorizedCwd == "" {
		if b.ProjectRoot != "" {
			b.AuthorizedCwd = b.ProjectRoot
		} else if b.CoordinatorWorkspace != "" {
			b.AuthorizedCwd = b.CoordinatorWorkspace
		}
	}
	if task.VerificationPolicyJSON != nil && strings.TrimSpace(*task.VerificationPolicyJSON) != "" {
		if pol, _, pErr := ParseVerificationPolicy(json.RawMessage(*task.VerificationPolicyJSON)); pErr == nil && pol != nil && len(pol.ExpectedOutputs) > 0 {
			b.ExpectedOutputs = pol.ExpectedOutputs
		}
	}
	return b
}

func formatWorkspaceBoundaryBlock(b workspaceBoundary) string {
	if b.AuthorizedCwd == "" && b.ProjectRoot == "" && b.CoordinatorWorkspace == "" && len(b.ExpectedOutputs) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("\nWorkspace Boundary:")
	if b.AuthorizedCwd != "" {
		mode := "writable"
		if b.ReadOnly {
			mode = "shared_readonly — do not edit files here"
		}
		fmt.Fprintf(&out, "\n- Authorized cwd: %s (%s)", b.AuthorizedCwd, mode)
	}
	if b.ProjectRoot != "" && b.ProjectRoot != b.AuthorizedCwd {
		fmt.Fprintf(&out, "\n- Project root: %s", b.ProjectRoot)
	}
	if b.CoordinatorWorkspace != "" && b.CoordinatorWorkspace != b.AuthorizedCwd && b.CoordinatorWorkspace != b.ProjectRoot {
		fmt.Fprintf(&out, "\n- Coordinator workspace: %s", b.CoordinatorWorkspace)
	}
	if len(b.ExpectedOutputs) > 0 {
		fmt.Fprintf(&out, "\n- Expected outputs (relative to cwd): %s", strings.Join(b.ExpectedOutputs, ", "))
	}
	if b.AuthorizedCwd != "" && !b.ReadOnly {
		out.WriteString("\n- Write only inside the authorized working directory above unless the task spec explicitly grants another target path.")
	}
	return out.String()
}
