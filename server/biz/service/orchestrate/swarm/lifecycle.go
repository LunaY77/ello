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
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// Cancel terminates any active or queued worker run FIRST via RunCancelPort
// and only commits cancellation + releases worktree leases once subprocess
// exit is confirmed. If RunCancelPort cannot confirm process exit, Cancel
// retains the worktree lease and propagates STOP_UNKNOWN (never swallowing
// failures into 200 OK).
func (s *Service) Cancel(ctx context.Context, in CancelTaskInput) (*CancelTaskResult, error) {
	taskRow, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := verifyTaskCoordinatorCaller(taskRow, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if isTerminalSwarmTaskStatus(TaskStatus(taskRow.Status)) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Task %q is already in terminal status %q and cannot be cancelled.", taskRow.ID, taskRow.Status),
		)
	}

	targetSID, targetDispID, targetRunID := s.resolveCancelTarget(ctx, taskRow)
	runCancelled := false
	if canceller := s.runCanceller(); canceller != nil && targetSID != "" {
		stopped, cErr := canceller.CancelDispatchRun(ctx, targetSID, targetDispID, targetRunID)
		runCancelled = stopped
		if cErr != nil {
			s.logger.Warn("swarm: worker run did not confirm exit during cancel; retaining worktree lease",
				"task_id", taskRow.ID, "dispatch_id", targetDispID, "session_id", targetSID, "err", cErr)
			if errors.Is(cErr, scheduler.ErrStopUnknown) {
				return nil, cErr
			}
			return nil, scheduler.ErrStopUnknown.WithMessage(
				fmt.Sprintf("Unable to confirm worker exit for task %q: %v", taskRow.ID, cErr),
			)
		}
	}

	cleanReason := ports.CleanOptionalText(in.Reason)
	resBytes, err := ports.MarshalJSONNoEscape(struct {
		Cancelled bool    `json:"cancelled"`
		Reason    *string `json:"reason,omitempty"`
	}{Cancelled: true, Reason: cleanReason})
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	now := s.db.NowISO()

	var (
		updatedTask   *model.DelegationTask
		updatedDisp   *model.DelegationDispatch
		resolvedWaits []ports.ResolvedEventWait
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, qErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(in.TaskID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Delegation task %q was not found.", in.TaskID))
			}
			return nil, qErr
		}
		if isTerminalSwarmTaskStatus(TaskStatus(task.Status)) {
			return nil, errno.Conflict.WithMessage(
				fmt.Sprintf("Task %q is already in terminal status %q and cannot be cancelled.", task.ID, task.Status),
			)
		}
		nextRev := task.Revision + 1
		if _, uErr := tx.DelegationTask.WithContext(ctx).
			Where(tx.DelegationTask.ID.Eq(task.ID)).
			UpdateSimple(
				tx.DelegationTask.Status.Value(string(SwarmTaskCancelled)),
				tx.DelegationTask.ResultJSON.Value(resStr),
				tx.DelegationTask.Revision.Value(nextRev),
				tx.DelegationTask.UpdatedAt.Value(now),
			); uErr != nil {
			return nil, uErr
		}
		task.Status = string(SwarmTaskCancelled)
		task.ResultJSON = &resStr
		task.Revision = nextRev
		task.UpdatedAt = now
		updatedTask = task

		events := make([]dal.OutboxEvent, 0, 5)
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: task.ID,
			Scope:    swarmTaskOutboxScope(task),
			Revision: &nextRev,
			Patch:    swarmTaskUpdatedPatch{Status: string(SwarmTaskCancelled), ActiveDispatchID: task.ActiveDispatchID},
		})

		targetBotID := ""
		if task.AssignedBotID != nil {
			targetBotID = strings.TrimSpace(*task.AssignedBotID)
		}
		matchRefs := []string{task.ID}
		if task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) != "" {
			dispID := strings.TrimSpace(*task.ActiveDispatchID)
			targetDispID = dispID
			matchRefs = append(matchRefs, dispID)
			if disp, dErr := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(dispID)).First(); dErr == nil && disp != nil {
				if targetBotID == "" {
					targetBotID = disp.BotID
				}
				if disp.Status == string(SwarmDispatchRunning) || disp.Status == string(SwarmDispatchPending) {
					if cleanReason != nil {
						if _, uErr := tx.DelegationDispatch.WithContext(ctx).
							Where(tx.DelegationDispatch.ID.Eq(disp.ID)).
							UpdateSimple(
								tx.DelegationDispatch.Status.Value(string(SwarmDispatchCancelled)),
								tx.DelegationDispatch.EndedAt.Value(now),
								tx.DelegationDispatch.ProgressNote.Value(*cleanReason),
							); uErr != nil {
							return nil, uErr
						}
						disp.ProgressNote = cleanReason
					} else {
						if _, uErr := tx.DelegationDispatch.WithContext(ctx).
							Where(tx.DelegationDispatch.ID.Eq(disp.ID)).
							UpdateSimple(
								tx.DelegationDispatch.Status.Value(string(SwarmDispatchCancelled)),
								tx.DelegationDispatch.EndedAt.Value(now),
							); uErr != nil {
							return nil, uErr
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
			if _, dErr := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderDispatchID.Eq(dispID)).Delete(); dErr != nil {
				return nil, dErr
			}
			if _, dErr := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderKey.Eq("dispatch:" + dispID)).Delete(); dErr != nil {
				return nil, dErr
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
		if s.eventWaits != nil {
			rWaits, ewEvs, ewErr := s.eventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", matchRefs, now)
			if ewErr != nil {
				return nil, ewErr
			}
			resolvedWaits = rWaits
			events = append(events, ewEvs...)
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	if targetDispID != "" {
		s.releaseExternalLeases(context.WithoutCancel(ctx), targetDispID)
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
	workerBot := ""
	if updatedTask.AssignedBotID != nil {
		workerBot = *updatedTask.AssignedBotID
	}
	s.emitSwarmSettledActivity(ctx, updatedTask, targetSID, workerBot, SwarmTaskCancelled, &resStr)
	_, _ = s.wakeTaskWaiters(updatedTask, SwarmTaskCancelled, "")
	s.dispatchNonDuplicateEventWaits(ctx, resolvedWaits, in.CallerSessionID, strings.TrimSpace(in.CallerSessionID) != "",
		fmt.Sprintf("Delegation %q (%s) was cancelled.", updatedTask.Title, updatedTask.ID))

	return &CancelTaskResult{
		TaskID:       updatedTask.ID,
		DispatchID:   optionalString(targetDispID),
		Status:       SwarmTaskCancelled,
		RunCancelled: runCancelled,
		Reason:       cleanReason,
		Task:         taskView,
		Dispatch:     dispView,
	}, nil
}

// verifyTaskCoordinatorCaller enforces coordinator ownership and optional
// expectedSwarmID boundaries on mutating coordinator operations (Followup and
// Cancel). When callerSID is populated (always true for RoleAgentRun and
// internal agent callers), unrelated third-party sessions and assigned workers
// are rejected with 403 SWARM_SCOPE_FORBIDDEN.
func verifyTaskCoordinatorCaller(
	task *model.DelegationTask,
	callerSID, callerBotID string,
	callerDispatchID, expectedSwarmID *string,
) error {
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" &&
		strings.TrimSpace(*expectedSwarmID) != task.SwarmID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Task %q belongs to swarm %q, outside expected swarm %q.", task.ID, task.SwarmID, strings.TrimSpace(*expectedSwarmID)),
		)
	}
	cleanCaller := strings.TrimSpace(callerSID)
	if callerDispatchID != nil && strings.TrimSpace(*callerDispatchID) != "" &&
		task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) == strings.TrimSpace(*callerDispatchID) {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Assigned worker dispatch %q cannot control its own task %q.", *callerDispatchID, task.ID),
		)
	}
	if cleanCaller != "" && task.AssignedSessionID != nil &&
		strings.TrimSpace(*task.AssignedSessionID) == cleanCaller &&
		strings.TrimSpace(task.CoordinatorSessionID) != cleanCaller {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Assigned worker session %q cannot control its own task %q.", cleanCaller, task.ID),
		)
	}
	if cleanCaller == "" {
		return nil
	}
	coordSID := strings.TrimSpace(task.CoordinatorSessionID)
	if coordSID != "" {
		if coordSID == cleanCaller {
			return nil
		}
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Caller session %q is not the coordinator of task %q.", cleanCaller, task.ID),
		)
	}
	cleanBot := strings.TrimSpace(callerBotID)
	if cleanBot != "" && task.OriginBotID != nil && strings.TrimSpace(*task.OriginBotID) == cleanBot {
		return nil
	}
	return errno.AuthForbidden.WithMessage(
		fmt.Sprintf("Caller session %q is not authorized to control task %q.", cleanCaller, task.ID),
	)
}

// verifyTaskParticipantOrSwarmScope enforces read/wait visibility on task for
// Status(task_id) and Wait(task_id). When callerSID is populated, only the
// task's coordinator session, assigned worker session, or another session
// belonging to task.SwarmID is permitted; unrelated callers receive 403
// SWARM_SCOPE_FORBIDDEN.
func (s *Service) verifyTaskParticipantOrSwarmScope(
	ctx context.Context,
	task *model.DelegationTask,
	callerSID string,
	expectedSwarmID *string,
) error {
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" &&
		strings.TrimSpace(*expectedSwarmID) != task.SwarmID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Task %q belongs to swarm %q, outside expected swarm %q.", task.ID, task.SwarmID, strings.TrimSpace(*expectedSwarmID)),
		)
	}
	cleanCaller := strings.TrimSpace(callerSID)
	if cleanCaller == "" {
		return nil
	}
	if strings.TrimSpace(task.CoordinatorSessionID) == cleanCaller {
		return nil
	}
	if task.AssignedSessionID != nil && strings.TrimSpace(*task.AssignedSessionID) == cleanCaller {
		return nil
	}
	inSwarm, err := s.isSessionInSwarm(ctx, cleanCaller, task.SwarmID)
	if err != nil {
		return err
	}
	if !inSwarm {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Caller session %q is outside delegation scope for task %q.", cleanCaller, task.ID),
		)
	}
	return nil
}

// verifySwarmReadCaller enforces swarm membership when Status queries a target
// swarm_id on behalf of a scoped caller session.
func (s *Service) verifySwarmReadCaller(
	ctx context.Context,
	targetSwarmID, callerSID string,
	expectedSwarmID *string,
) error {
	cleanSwarm := strings.TrimSpace(targetSwarmID)
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" &&
		strings.TrimSpace(*expectedSwarmID) != cleanSwarm {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Swarm %q is outside expected swarm %q.", cleanSwarm, strings.TrimSpace(*expectedSwarmID)),
		)
	}
	cleanCaller := strings.TrimSpace(callerSID)
	if cleanCaller == "" || cleanSwarm == "" {
		return nil
	}
	inSwarm, err := s.isSessionInSwarm(ctx, cleanCaller, cleanSwarm)
	if err != nil {
		return err
	}
	if !inSwarm {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Caller session %q is not a participant of swarm %q.", cleanCaller, cleanSwarm),
		)
	}
	return nil
}

// isSessionInSwarm reports whether sessionID participates in swarmID via any
// task (as coordinator or assigned session), dispatch, or delegation parent
// call binding.
func (s *Service) isSessionInSwarm(ctx context.Context, sessionID, swarmID string) (bool, error) {
	var taskCnt int64
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.DelegationTask{}).
		Where("swarm_id = ? AND (coordinator_session_id = ? OR assigned_session_id = ?)", swarmID, sessionID, sessionID).
		Count(&taskCnt).Error; err != nil {
		return false, err
	}
	if taskCnt > 0 {
		return true, nil
	}

	var dispCnt int64
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("delegation_dispatches").
		Joins("JOIN delegation_tasks ON delegation_tasks.id = delegation_dispatches.task_id").
		Where("delegation_tasks.swarm_id = ? AND delegation_dispatches.session_id = ?", swarmID, sessionID).
		Count(&dispCnt).Error; err != nil {
		return false, err
	}
	if dispCnt > 0 {
		return true, nil
	}

	sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.ParentCallID).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sess.ParentCallID == nil {
		return false, nil
	}
	parent := strings.TrimSpace(*sess.ParentCallID)
	return parent == "swarm:"+swarmID || strings.HasPrefix(parent, "swarm:"+swarmID+":"), nil
}

func (s *Service) resolveCancelTarget(ctx context.Context, task *model.DelegationTask) (sessionID, dispatchID, runID string) {
	if task.AssignedSessionID != nil {
		sessionID = strings.TrimSpace(*task.AssignedSessionID)
	}
	if task.ActiveDispatchID != nil {
		dispatchID = strings.TrimSpace(*task.ActiveDispatchID)
	}
	if dispatchID != "" {
		if disp, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(dispatchID)).First(); err == nil && disp != nil {
			if sessionID == "" {
				sessionID = strings.TrimSpace(disp.SessionID)
			}
			if disp.RunID != nil {
				runID = strings.TrimSpace(*disp.RunID)
			}
		}
	}
	return sessionID, dispatchID, runID
}

// RecoverOrphanRunningTasks scans persisted running tasks after server startup
// and converges any stranded task with no active/queued run to failed.
func (s *Service) RecoverOrphanRunningTasks(ctx context.Context) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	runningRows, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationTask.Status.Eq(string(SwarmTaskRunning))).
		Order(s.db.ReaderQuery.DelegationTask.UpdatedAt.Asc(), s.db.ReaderQuery.DelegationTask.ID.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan running delegation tasks for orphan recovery: %w", err)
	}
	return s.reconcileOrphanRows(ctx, runningRows, true)
}

func (s *Service) reconcileOrphanRunningTasksForSwarm(ctx context.Context, swarmID string) ([]string, error) {
	if s == nil || s.db == nil || strings.TrimSpace(swarmID) == "" {
		return nil, nil
	}
	runningRows, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(
			s.db.ReaderQuery.DelegationTask.SwarmID.Eq(swarmID),
			s.db.ReaderQuery.DelegationTask.Status.Eq(string(SwarmTaskRunning)),
		).
		Find()
	if err != nil {
		return nil, err
	}
	return s.reconcileOrphanRows(ctx, runningRows, false)
}

func (s *Service) reconcileOrphanRows(ctx context.Context, runningRows []*model.DelegationTask, startupMode bool) ([]string, error) {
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
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).Select("session_id, dispatch_id").
			Where("session_id IN ? AND status IN ?", sessionIDs, activeStatuses).Find(&runs).Error; err != nil {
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
		var qItems []*model.RunQueueItem
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.RunQueueItem{}).Select("session_id, dispatch_id").
			Where("(dispatch_id IN ? OR session_id IN ?) AND status IN ?", dispIDs, sessionIDs, []string{"queued", "steering"}).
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

	dispatchByID := make(map[string]*model.DelegationDispatch, len(dispIDs))
	if len(dispIDs) > 0 {
		if dRows, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Where(s.db.ReaderQuery.DelegationDispatch.ID.In(dispIDs...)).Find(); err == nil {
			for _, d := range dRows {
				dispatchByID[d.ID] = d
			}
		}
	}

	taskIDs := make([]string, len(runningRows))
	for i, r := range runningRows {
		taskIDs[i] = r.ID
	}
	outboundPeerTasks := make(map[string]bool)
	if len(taskIDs) > 0 {
		pl := s.db.ReaderQuery.PeerLink
		if links, lErr := pl.WithContext(ctx).
			Select(pl.LocalRefID).
			Where(pl.Direction.Eq("outbound"), pl.Kind.Eq("delegate"), pl.LocalRefID.In(taskIDs...)).
			Find(); lErr == nil {
			for _, l := range links {
				outboundPeerTasks[l.LocalRefID] = true
			}
		}
	}

	var recoveredIDs []string
	for _, row := range runningRows {
		if outboundPeerTasks[row.ID] {
			// Outbound federated tasks execute on a paired server and are
			// governed by peer_links reconnect grace windows rather than local runs.
			continue
		}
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
			terminated, tErr := s.hasTerminatedRunEvidence(ctx, row, dispatchByID[did])
			if tErr != nil || !terminated {
				continue
			}
		}
		converged, failedTask, releasedDispID, resJSON, resolvedWaits, cErr := s.convergeOrphanTaskToFailed(ctx, row.ID)
		if cErr != nil || !converged {
			continue
		}
		recoveredIDs = append(recoveredIDs, row.ID)
		if releasedDispID != "" {
			s.releaseExternalLeases(ctx, releasedDispID)
		}
		workerBot := ""
		if failedTask.AssignedBotID != nil {
			workerBot = strings.TrimSpace(*failedTask.AssignedBotID)
		}
		coordNotified := false
		if nErr := s.notifyCoordinatorSettled(ctx, failedTask, releasedDispID, sid, workerBot, SwarmTaskFailed, &resJSON); nErr != nil {
			s.logger.Warn("swarm: notify coordinator on orphan failure failed", "task_id", failedTask.ID, "err", nErr)
		} else if strings.TrimSpace(failedTask.CoordinatorSessionID) != "" && failedTask.CoordinatorSessionID != sid {
			coordNotified = true
		}
		s.dispatchNonDuplicateEventWaits(ctx, resolvedWaits, failedTask.CoordinatorSessionID, coordNotified, OrphanTaskFailureSummary)
	}
	return recoveredIDs, nil
}

func (s *Service) hasTerminatedRunEvidence(ctx context.Context, task *model.DelegationTask, disp *model.DelegationDispatch) (bool, error) {
	abnormal := []string{"interrupted", "failed", "cancelled"}
	if disp != nil && disp.RunID != nil && strings.TrimSpace(*disp.RunID) != "" {
		var cnt int64
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).
			Where("id = ? AND status IN ?", strings.TrimSpace(*disp.RunID), abnormal).Count(&cnt).Error; err != nil {
			return false, err
		}
		if cnt > 0 {
			return true, nil
		}
	}
	if task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) != "" {
		did := strings.TrimSpace(*task.ActiveDispatchID)
		var cnt int64
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).
			Where("dispatch_id = ? AND status IN ?", did, abnormal).Count(&cnt).Error; err != nil {
			return false, err
		}
		if cnt > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) convergeOrphanTaskToFailed(ctx context.Context, taskID string) (bool, *model.DelegationTask, string, string, []ports.ResolvedEventWait, error) {
	now := s.db.NowISO()
	resBytes, err := ports.MarshalJSONNoEscape(struct {
		FailureSummary  string `json:"failure_summary"`
		OrphanRecovered bool   `json:"orphan_recovered"`
	}{FailureSummary: OrphanTaskFailureSummary, OrphanRecovered: true})
	if err != nil {
		return false, nil, "", "", nil, err
	}
	resStr := string(resBytes)

	var (
		converged      bool
		failedTask     *model.DelegationTask
		releasedDispID string
		resolvedWaits  []ports.ResolvedEventWait
		drainPeerID    string
	)
	hook := s.peerSyncHook()
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, qErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(taskID)).First()
		if qErr != nil || task.Status != string(SwarmTaskRunning) {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, qErr
		}
		nextRev := task.Revision + 1
		if _, uErr := tx.DelegationTask.WithContext(ctx).
			Where(tx.DelegationTask.ID.Eq(task.ID), tx.DelegationTask.Status.Eq(string(SwarmTaskRunning))).
			UpdateSimple(
				tx.DelegationTask.Status.Value(string(SwarmTaskFailed)),
				tx.DelegationTask.ResultJSON.Value(resStr),
				tx.DelegationTask.Revision.Value(nextRev),
				tx.DelegationTask.UpdatedAt.Value(now),
			); uErr != nil {
			return nil, uErr
		}
		task.Status = string(SwarmTaskFailed)
		task.ResultJSON = &resStr
		task.Revision = nextRev
		task.UpdatedAt = now
		failedTask = task
		events := []dal.OutboxEvent{{
			Entity: "swarm_task", Action: dal.ChangeActionUpdated, EntityID: task.ID,
			Scope: swarmTaskOutboxScope(task), Revision: &nextRev,
			Patch: swarmTaskUpdatedPatch{Status: string(SwarmTaskFailed), ActiveDispatchID: task.ActiveDispatchID},
		}}
		matchRefs := []string{task.ID}
		var failedDisp *model.DelegationDispatch
		if task.ActiveDispatchID != nil && strings.TrimSpace(*task.ActiveDispatchID) != "" {
			dispID := strings.TrimSpace(*task.ActiveDispatchID)
			releasedDispID = dispID
			matchRefs = append(matchRefs, dispID)
			if _, uErr := tx.DelegationDispatch.WithContext(ctx).
				Where(tx.DelegationDispatch.ID.Eq(dispID), tx.DelegationDispatch.Status.Eq(string(SwarmDispatchRunning))).
				UpdateSimple(
					tx.DelegationDispatch.Status.Value(string(SwarmDispatchFailed)),
					tx.DelegationDispatch.EndedAt.Value(now),
					tx.DelegationDispatch.ProgressNote.Value(OrphanTaskFailureSummary),
				); uErr != nil {
				return nil, uErr
			}
			note := OrphanTaskFailureSummary
			failedDisp = &model.DelegationDispatch{
				ID:           dispID,
				TaskID:       task.ID,
				Status:       string(SwarmDispatchFailed),
				ProgressNote: &note,
			}
			if _, dErr := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderDispatchID.Eq(dispID)).Delete(); dErr != nil {
				return nil, dErr
			}
			if _, dErr := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderKey.Eq("dispatch:" + dispID)).Delete(); dErr != nil {
				return nil, dErr
			}
		}
		if task.WorkItemID != nil && strings.TrimSpace(*task.WorkItemID) != "" {
			botID := ""
			if task.AssignedBotID != nil {
				botID = *task.AssignedBotID
			}
			targetName := workitem.LookupPureBotNameInTx(ctx, tx, botID)
			body := workitem.FormatSwarmTaskSettledEvent(string(SwarmTaskFailed), targetName, task.Title)
			if wiEvs, wiErr := workitem.RecordSystemEventInTx(ctx, tx, *task.WorkItemID, body, now); wiErr != nil {
				return nil, wiErr
			} else {
				events = append(events, wiEvs...)
			}
		}
		if s.eventWaits != nil {
			rWaits, ewEvs, ewErr := s.eventWaits.ResolveMatchingInTx(ctx, tx, "delegate_settled", matchRefs, now)
			if ewErr != nil {
				return nil, ewErr
			}
			resolvedWaits = rWaits
			events = append(events, ewEvs...)
		}
		if hook != nil {
			pID, hErr := hook.NotifyTaskUpdatedInTx(ctx, tx, task, failedDisp, now)
			if hErr != nil {
				return nil, hErr
			}
			drainPeerID = pID
		}
		converged = true
		return events, nil
	})
	if err == nil && drainPeerID != "" && hook != nil {
		hook.TriggerOutboxDrain(ctx, drainPeerID)
	}
	return converged, failedTask, releasedDispID, resStr, resolvedWaits, err
}

func (s *Service) dispatchToScheduler(
	ctx context.Context,
	task *model.DelegationTask,
	dispatch *model.DelegationDispatch,
	dispatchRun bool,
	msgRow *model.BotMessage,
	extraPrompt string,
) (*string, *string, *model.DelegationDispatch) {
	if !dispatchRun || s.scheduler == nil {
		d := "skipped"
		return nil, &d, dispatch
	}
	if !s.isDispatchStillActiveRunning(ctx, task.ID, dispatch.ID) {
		d := "cancelled"
		return nil, &d, dispatch
	}
	text := s.formatConciseDelegatePrompt(ctx, task, dispatch, extraPrompt)
	sub, err := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    dispatch.SessionID,
		InputID:      "sdsp:" + dispatch.ID,
		Text:         text,
		SourceKind:   "swarm",
		TriggerKind:  "delegation",
		DeliveryMode: "auto",
		SwarmID:      &task.SwarmID,
		DispatchID:   &dispatch.ID,
		Traceparent:  dispatch.Traceparent,
		Tracestate:   dispatch.Tracestate,
	})
	if err != nil {
		if errors.Is(err, errno.ServiceUnavailable) {
			d := "deferred_draining"
			return nil, &d, dispatch
		}
		s.logger.Warn("swarm: failed to submit dispatch to scheduler", "task_id", task.ID, "dispatch_id", dispatch.ID, "err", err)
		d := "failed"
		return nil, &d, dispatch
	}

	if sub.Disposition == "started" && sub.RunID != nil && *sub.RunID != "" {
		cancelledDuringSubmit := false
		if uErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			tRow, tErr := tx.DelegationTask.WithContext(ctx).
				Select(tx.DelegationTask.Status, tx.DelegationTask.ActiveDispatchID).
				Where(tx.DelegationTask.ID.Eq(task.ID)).First()
			if tErr != nil {
				return nil, tErr
			}
			if tRow.Status != string(SwarmTaskRunning) || tRow.ActiveDispatchID == nil || *tRow.ActiveDispatchID != dispatch.ID {
				cancelledDuringSubmit = true
				return nil, nil
			}
			info, err := tx.DelegationDispatch.WithContext(ctx).
				Where(tx.DelegationDispatch.ID.Eq(dispatch.ID), tx.DelegationDispatch.Status.Eq(string(SwarmDispatchRunning))).
				UpdateSimple(tx.DelegationDispatch.RunID.Value(*sub.RunID))
			if err != nil {
				return nil, err
			}
			if info.RowsAffected == 0 {
				cancelledDuringSubmit = true
			}
			return nil, nil
		}); uErr == nil && !cancelledDuringSubmit {
			dispatch.RunID = sub.RunID
		} else if cancelledDuringSubmit {
			if canceller := s.runCanceller(); canceller != nil {
				_, _ = canceller.CancelDispatchRun(context.WithoutCancel(ctx), dispatch.SessionID, dispatch.ID, strings.TrimSpace(*sub.RunID))
			}
			d := "cancelled"
			return nil, &d, dispatch
		}
	}

	if msgRow != nil {
		if _, uErr := routing.PersistSubmittedBotMessageReceipt(ctx, s.db, dispatch.SessionID, []*model.BotMessage{msgRow}, sub); uErr != nil {
			s.logger.Warn("swarm: failed to persist dispatch delivery receipt", "msg_id", msgRow.ID, "err", uErr)
		}
	}
	disp := sub.Disposition
	return sub.RunID, &disp, dispatch
}

func (s *Service) formatConciseDelegatePrompt(ctx context.Context, task *model.DelegationTask, dispatch *model.DelegationDispatch, extraPrompt string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[delegate] task_id=%s dispatch_id=%s attempt=%d", task.ID, dispatch.ID, dispatch.Attempt)
	if coordSID := strings.TrimSpace(task.CoordinatorSessionID); coordSID != "" {
		fmt.Fprintf(&b, " from_session_id=%s", coordSID)
	}
	if task.WorkItemID != nil && strings.TrimSpace(*task.WorkItemID) != "" {
		fmt.Fprintf(&b, " work_item_id=%s", strings.TrimSpace(*task.WorkItemID))
	}
	if wtPath := s.resolveWorktreePath(ctx, task.WorktreeID); wtPath != "" {
		fmt.Fprintf(&b, " worktree_path=%s", wtPath)
	}
	fmt.Fprintf(&b, "\nTitle: %s", task.Title)
	if spec := strings.TrimSpace(task.SpecJSON); spec != "" && spec != "{}" {
		fmt.Fprintf(&b, "\nSpec: %s", spec)
	}
	if strings.TrimSpace(extraPrompt) != "" {
		fmt.Fprintf(&b, "\n%s", strings.TrimSpace(extraPrompt))
	}
	return b.String()
}

func (s *Service) notifyCoordinatorSettled(
	ctx context.Context,
	task *model.DelegationTask,
	dispatchID, workerSID, workerBotID string,
	status TaskStatus,
	resultJSON *string,
) error {
	s.emitSwarmSettledActivity(ctx, task, workerSID, workerBotID, status, resultJSON)
	summary := fmt.Sprintf("Delegation '%s' (task_id=%s, dispatch_id=%s) settled with status=%s.", task.Title, task.ID, dispatchID, status)
	resRaw := json.RawMessage("{}")
	if resultJSON != nil && json.Valid([]byte(*resultJSON)) {
		resRaw = json.RawMessage(*resultJSON)
	}
	payloadBytes, err := ports.MarshalJSONNoEscape(struct {
		TaskID        string          `json:"task_id"`
		DispatchID    string          `json:"dispatch_id"`
		Title         string          `json:"title"`
		Status        string          `json:"status"`
		Result        json.RawMessage `json:"result"`
		Body          string          `json:"body"`
		FromBotID     string          `json:"from_bot_id,omitempty"`
		FromSessionID string          `json:"from_session_id,omitempty"`
	}{
		TaskID:        task.ID,
		DispatchID:    dispatchID,
		Title:         task.Title,
		Status:        string(status),
		Result:        resRaw,
		Body:          summary,
		FromBotID:     workerBotID,
		FromSessionID: workerSID,
	})
	if err != nil {
		return err
	}
	return s.deliverCoordinatorNotification(ctx, task, dispatchID, workerSID, workerBotID, string(payloadBytes), status)
}

func (s *Service) deliverCoordinatorNotification(
	ctx context.Context,
	task *model.DelegationTask,
	dispatchID, workerSID, workerBotID, payloadJSON string,
	status TaskStatus,
) error {
	if task.CoordinatorSessionID == "" || task.CoordinatorSessionID == workerSID {
		_, _ = s.wakeTaskWaiters(task, status, "")
		return nil
	}
	coordSess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(task.CoordinatorSessionID)).First()
	if err != nil || coordSess.ArchivedAt != nil {
		_, _ = s.wakeTaskWaiters(task, status, "")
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
	var tpPtr, tsPtr *string
	if tracer.HasRemoteParent(ctx) {
		if tp, ts := tracer.InjectTraceHeaders(ctx); tp != "" {
			tpPtr = optionalString(tp)
			tsPtr = optionalString(ts)
		}
	}
	if tpPtr == nil {
		if dispRow, dErr := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Select(s.db.ReaderQuery.DelegationDispatch.Traceparent, s.db.ReaderQuery.DelegationDispatch.Tracestate).
			Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(dispatchID)).First(); dErr == nil && dispRow != nil {
			tpPtr = ports.CleanOptionalText(dispRow.Traceparent)
			tsPtr = ports.CleanOptionalText(dispRow.Tracestate)
		}
	}
	if tpPtr == nil {
		if tp, ts := tracer.InjectTraceHeaders(ctx); tp != "" {
			tpPtr = optionalString(tp)
			tsPtr = optionalString(ts)
		}
	}

	now := s.db.NowISO()
	var fromSessPtr *string
	if strings.TrimSpace(workerSID) != "" {
		ws := strings.TrimSpace(workerSID)
		fromSessPtr = &ws
	}
	fromBotID := strings.TrimSpace(workerBotID)
	if fromBotID == "" || fromSessPtr == nil {
		// External federated completions have no local worker session or local
		// worker Bot row; bind from_bot_id to the local coordinator Bot so
		// bot_messages satisfies PRAGMA foreign_keys = ON cleanly.
		fromBotID = coordBotID
	}
	var dispPtr *string
	if strings.TrimSpace(dispatchID) != "" {
		d := strings.TrimSpace(dispatchID)
		dispPtr = &d
	}
	msgRow := &model.BotMessage{
		ID:            msgID,
		FromSessionID: fromSessPtr,
		FromBotID:     fromBotID,
		ToSessionID:   &task.CoordinatorSessionID,
		ToBotID:       coordBotID,
		Kind:          "reply",
		PayloadJSON:   payloadJSON,
		Status:        "pending",
		DispatchID:    dispPtr,
		Traceparent:   tpPtr,
		Tracestate:    tsPtr,
		AwaitsAnswer:  0,
		CreatedAt:     now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity: "bot_message", Action: dal.ChangeActionCreated, EntityID: msgID,
			Scope: routing.BotMessageOutboxScope(msgRow, task.CoordinatorSessionID),
			Patch: botMessageOutboxPatch{Kind: "reply", Status: "pending"},
		}}, nil
	}); err != nil {
		return err
	}

	if inlineWoken, wokenRunID := s.wakeTaskWaiters(task, status, msgID); inlineWoken {
		opID := "swarm_wait:" + msgID
		if wokenRunID != "" {
			opID = wokenRunID
		}
		_, _ = routing.PersistSubmittedBotMessageReceipt(ctx, s.db, task.CoordinatorSessionID, []*model.BotMessage{msgRow}, ports.RunSubmissionResult{
			RunID:       &opID,
			Disposition: "started",
		})
		return nil
	}
	if s.scheduler == nil {
		return nil
	}
	coordBot, bErr := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(coordBotID)).First()
	if bErr != nil || coordBot == nil || coordBot.Enabled == 0 || coordBot.Paused != 0 || coordBot.ArchivedAt != nil {
		return nil
	}
	wakeText := fmt.Sprintf("[delegate:settled] from=%s msg_id=%s\n%s", msgRow.FromBotID, msgRow.ID, msgRow.PayloadJSON)
	sub, subErr := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    task.CoordinatorSessionID,
		InputID:      "mbx:" + msgID,
		Text:         wakeText,
		SourceKind:   "mailbox",
		TriggerKind:  "swarm_critical_wake",
		DeliveryMode: "auto",
		SwarmID:      optionalString(task.SwarmID),
		Traceparent:  tpPtr,
		Tracestate:   tsPtr,
	})
	if subErr != nil {
		if !errors.Is(subErr, errno.ServiceUnavailable) {
			s.logger.Warn("swarm: failed to wake coordinator notification",
				"task_id", task.ID, "coordinator_session_id", task.CoordinatorSessionID, "err", subErr)
		}
		return nil
	}
	if _, uErr := routing.PersistSubmittedBotMessageReceipt(ctx, s.db, task.CoordinatorSessionID, []*model.BotMessage{msgRow}, sub); uErr != nil {
		s.logger.Warn("swarm: failed to persist coordinator notification receipt", "msg_id", msgID, "err", uErr)
	}
	return nil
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

func (s *Service) isDispatchStillActiveRunning(ctx context.Context, taskID, dispatchID string) bool {
	tRow, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Select(s.db.ReaderQuery.DelegationTask.Status, s.db.ReaderQuery.DelegationTask.ActiveDispatchID).
		Where(s.db.ReaderQuery.DelegationTask.ID.Eq(taskID)).First()
	if tErr != nil || tRow == nil || tRow.Status != string(SwarmTaskRunning) {
		return false
	}
	if tRow.ActiveDispatchID == nil || strings.TrimSpace(*tRow.ActiveDispatchID) != dispatchID {
		return false
	}
	dRow, dErr := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
		Select(s.db.ReaderQuery.DelegationDispatch.Status).
		Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(dispatchID)).First()
	return dErr == nil && dRow != nil && dRow.Status == string(SwarmDispatchRunning)
}

func (s *Service) getTaskRow(ctx context.Context, taskID string) (*model.DelegationTask, error) {
	row, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationTask.ID.Eq(taskID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Delegation task %q was not found.", taskID))
		}
		return nil, err
	}
	return row, nil
}

func (s *Service) getParentDepthForSession(ctx context.Context, sessionID string) (int64, error) {
	if strings.TrimSpace(sessionID) == "" {
		return 0, nil
	}
	row, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Select(s.db.ReaderQuery.DelegationTask.Depth).
		Where(s.db.ReaderQuery.DelegationTask.AssignedSessionID.Eq(sessionID)).
		Order(s.db.ReaderQuery.DelegationTask.CreatedAt.Desc(), s.db.ReaderQuery.DelegationTask.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return row.Depth, nil
}

func (s *Service) queryTasksBySwarm(ctx context.Context, swarmID string, status *TaskStatus, limit, offset int) ([]*model.DelegationTask, error) {
	q := s.db.ReaderQuery.DelegationTask.WithContext(ctx).Where(s.db.ReaderQuery.DelegationTask.SwarmID.Eq(swarmID))
	if status != nil && *status != "" {
		q = q.Where(s.db.ReaderQuery.DelegationTask.Status.Eq(string(*status)))
	}
	return q.Order(s.db.ReaderQuery.DelegationTask.UpdatedAt.Desc(), s.db.ReaderQuery.DelegationTask.ID.Desc()).
		Offset(offset).Limit(limit).Find()
}

func (s *Service) queryDispatchesBySwarm(ctx context.Context, swarmID string, limit int) ([]*model.DelegationDispatch, error) {
	var rows []*model.DelegationDispatch
	err := s.db.ReaderDB.WithContext(ctx).
		Table("delegation_dispatches").
		Joins("JOIN delegation_tasks ON delegation_tasks.id = delegation_dispatches.task_id").
		Where("delegation_tasks.swarm_id = ?", swarmID).
		Order("delegation_dispatches.started_at DESC, delegation_dispatches.id DESC").
		Limit(limit).Find(&rows).Error
	return rows, err
}

func (s *Service) lookupSessionWorktreeID(ctx context.Context, sessionID string) *string {
	if strings.TrimSpace(sessionID) == "" || s.db == nil {
		return nil
	}
	sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.WorktreeID).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).First()
	if err != nil || sess == nil {
		return nil
	}
	return ports.CleanOptionalText(sess.WorktreeID)
}

func (s *Service) prepareTaskWorktree(ctx context.Context, coordinatorSID string, explicitWT *string, mode WorktreeMode, title string) (string, error) {
	if clean := ports.CleanOptionalText(explicitWT); clean != nil {
		return *clean, nil
	}
	if mode != WorktreeModeNewChild || s.worktrees == nil {
		return "", nil
	}
	caller, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(coordinatorSID)).First()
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
	createdID, err := s.worktrees.CreateChildWorktree(ctx, *caller.ProjectID, caller.WorktreeID, branch, ports.TruncateRunes(title, 60))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(createdID), nil
}

func (s *Service) resolveWorktreePath(ctx context.Context, wtID *string) string {
	if wtID == nil || strings.TrimSpace(*wtID) == "" {
		return ""
	}
	wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
		Where(s.db.ReaderQuery.Worktree.ID.Eq(*wtID)).First()
	if err != nil {
		return ""
	}
	return wt.Path
}

func (s *Service) releaseExternalLeases(ctx context.Context, dispatchID string) {
	if s.worktrees == nil {
		return
	}
	if err := s.worktrees.ReleaseDispatchLeases(ctx, dispatchID); err != nil {
		s.logger.Warn("swarm: failed to release external worktree leases", "dispatch_id", dispatchID, "err", err)
	}
}

func (s *Service) emitSwarmActivity(ctx context.Context, sessionID string, ev sessjournal.SessionActivityEvent) {
	pub := s.activityPublisher()
	if pub == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(ev.TargetID) == "" {
		return
	}
	if _, err := pub.PublishActivity(ctx, sessionID, ev, nil); err != nil {
		s.logger.Warn("swarm: failed to publish session.activity notice",
			"session_id", sessionID, "activity_id", ev.ActivityID, "state", ev.State, "err", err)
	}
}

func (s *Service) emitSwarmSettledActivity(ctx context.Context, task *model.DelegationTask, workerSID, workerBotID string, status TaskStatus, resultJSON *string) {
	if task == nil || strings.TrimSpace(task.CoordinatorSessionID) == "" {
		return
	}
	targetSID := strings.TrimSpace(workerSID)
	if targetSID == "" && task.AssignedSessionID != nil {
		targetSID = strings.TrimSpace(*task.AssignedSessionID)
	}
	botID := strings.TrimSpace(workerBotID)
	if botID == "" && task.AssignedBotID != nil {
		botID = strings.TrimSpace(*task.AssignedBotID)
	}
	summaryText := task.Title
	if resultJSON != nil && strings.TrimSpace(*resultJSON) != "" {
		var body struct {
			Summary        string `json:"summary"`
			FailureSummary string `json:"failure_summary"`
		}
		if json.Unmarshal([]byte(*resultJSON), &body) == nil {
			if trimmed := strings.TrimSpace(body.Summary); trimmed != "" {
				summaryText = trimmed
			} else if trimmed := strings.TrimSpace(body.FailureSummary); trimmed != "" {
				summaryText = trimmed
			}
		}
	}
	s.emitSwarmActivity(ctx, task.CoordinatorSessionID, sessjournal.SessionActivityEvent{
		ActivityID:   "swarm:" + task.ID,
		Domain:       sessjournal.ActivityDomainSwarm,
		Verb:         sessjournal.ActivityVerbSpawned,
		EntityID:     task.ID,
		State:        string(status),
		SubjectLabel: s.lookupBotDisplayName(ctx, botID),
		Summary:      s.summarizeSwarmText(summaryText, task.Title),
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     targetSID,
	})
}

func (s *Service) lookupBotDisplayName(ctx context.Context, botID string) string {
	if strings.TrimSpace(botID) == "" || s.db == nil {
		return strings.TrimLeft(strings.TrimSpace(botID), "@")
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err == nil && row != nil && strings.TrimSpace(row.Name) != "" {
		return strings.TrimLeft(strings.TrimSpace(row.Name), "@")
	}
	return strings.TrimLeft(strings.TrimSpace(botID), "@")
}

func (s *Service) summarizeSwarmText(raw, fallback string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		text = fallback
	}
	if s.redactor != nil {
		text = s.redactor.RedactText(text)
	}
	return ports.TruncateRunes(strings.Join(strings.Fields(text), " "), 160)
}
