package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type fencedUpdateParams struct {
	taskID                 string
	dispatchID             string
	newStatus              SwarmTaskStatus
	resultJSON             *string
	handoffPayloadJSON     *string
	incrementFailureCount  bool
	dispatchStatusOverride *SwarmDispatchStatus
	latestReceiptID        *string
}

type fencedUpdateOutcome struct {
	applied          bool
	task             *model.SwarmTask
	dispatch         *model.SwarmDispatch
	activeDispatchID *string
	promotedTaskIDs  []string
}

func (s *SwarmService) fencedUpdateTask(ctx context.Context, p fencedUpdateParams) (fencedUpdateOutcome, error) {
	now := s.db.NowISO()
	var out fencedUpdateOutcome
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, disp, err := loadFencedTargetsInTx(ctx, tx, p.taskID, p.dispatchID)
		if err != nil {
			return nil, err
		}
		belongs := disp != nil && disp.TaskID == p.taskID
		isActive := belongs && task.ActiveDispatchID != nil && *task.ActiveDispatchID == p.dispatchID
		if !isActive || disp.Status != string(SwarmDispatchRunning) {
			events, rErr := handleStaleFencedInTx(ctx, tx, task, disp, belongs, now, &out)
			return events, rErr
		}
		if err := validateFencedTransition(task, p.newStatus); err != nil {
			return nil, err
		}
		if err := applyFencedTaskInTx(ctx, tx, task, p, now); err != nil {
			return nil, err
		}
		if err := applyFencedDispatchInTx(ctx, tx, disp, p, now); err != nil {
			return nil, err
		}
		if err := syncFencedWorkItemReceiptInTx(ctx, tx, task, p.latestReceiptID, now); err != nil {
			return nil, err
		}
		promoted, events, err := buildFencedOutboxInTx(ctx, tx, task, disp, p.newStatus, now)
		if err != nil {
			return nil, err
		}
		out = fencedUpdateOutcome{
			applied:          true,
			task:             task,
			dispatch:         disp,
			activeDispatchID: task.ActiveDispatchID,
			promotedTaskIDs:  promoted,
		}
		return events, nil
	})
	return out, err
}

func loadFencedTargetsInTx(ctx context.Context, tx *query.Query, taskID, dispatchID string) (*model.SwarmTask, *model.SwarmDispatch, error) {
	task, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(taskID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", taskID))
		}
		return nil, nil, err
	}
	disp, dErr := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(dispatchID)).First()
	if dErr != nil && !errors.Is(dErr, gorm.ErrRecordNotFound) {
		return nil, nil, dErr
	}
	return task, disp, nil
}

func handleStaleFencedInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.SwarmTask,
	disp *model.SwarmDispatch,
	belongs bool,
	now string,
	out *fencedUpdateOutcome,
) ([]dal.OutboxEvent, error) {
	ev, emitted, err := rejectStaleDispatchInTx(ctx, tx, task, disp, belongs, now)
	if err != nil {
		return nil, err
	}
	*out = fencedUpdateOutcome{
		applied:          false,
		task:             task,
		activeDispatchID: task.ActiveDispatchID,
	}
	if belongs {
		out.dispatch = disp
	}
	if emitted {
		return []dal.OutboxEvent{ev}, nil
	}
	return nil, nil
}

func validateFencedTransition(task *model.SwarmTask, next SwarmTaskStatus) error {
	if isLegalSwarmTaskTransition(SwarmTaskStatus(task.Status), next) {
		return nil
	}
	return errno.SwarmInvalidState.WithMessage(
		fmt.Sprintf("Illegal SwarmTask transition %q -> %q.", task.Status, next),
	).WithDetails(map[string]string{
		"task_id":     task.ID,
		"from_status": task.Status,
		"to_status":   string(next),
	})
}

func applyFencedTaskInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, p fencedUpdateParams, now string) error {
	nextRev := task.Revision + 1
	nextFailureCount := task.FailureCount
	if p.incrementFailureCount {
		nextFailureCount++
	}
	assigns := []field.AssignExpr{
		tx.SwarmTask.Status.Value(string(p.newStatus)),
		tx.SwarmTask.FailureCount.Value(nextFailureCount),
		tx.SwarmTask.Revision.Value(nextRev),
		tx.SwarmTask.UpdatedAt.Value(now),
	}
	if p.resultJSON != nil {
		assigns = append(assigns, tx.SwarmTask.ResultJSON.Value(*p.resultJSON))
		task.ResultJSON = p.resultJSON
	}
	if p.handoffPayloadJSON != nil {
		assigns = append(assigns, tx.SwarmTask.HandoffPayloadJSON.Value(*p.handoffPayloadJSON))
		task.HandoffPayloadJSON = p.handoffPayloadJSON
	}
	if _, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(task.ID)).UpdateSimple(assigns...); err != nil {
		return err
	}
	task.Status = string(p.newStatus)
	task.FailureCount = nextFailureCount
	task.Revision = nextRev
	task.UpdatedAt = now
	return nil
}

func applyFencedDispatchInTx(ctx context.Context, tx *query.Query, disp *model.SwarmDispatch, p fencedUpdateParams, now string) error {
	dispStatus := SwarmDispatchStatus(disp.Status)
	if p.dispatchStatusOverride != nil {
		dispStatus = *p.dispatchStatusOverride
	} else if isTerminalSwarmTaskStatus(p.newStatus) {
		dispStatus = SwarmDispatchStatus(p.newStatus)
	}
	if dispStatus != SwarmDispatchStatus(disp.Status) {
		assigns := []field.AssignExpr{tx.SwarmDispatch.Status.Value(string(dispStatus))}
		if dispStatus != SwarmDispatchRunning {
			assigns = append(assigns, tx.SwarmDispatch.EndedAt.Value(now))
			disp.EndedAt = &now
		}
		if _, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(disp.ID)).UpdateSimple(assigns...); err != nil {
			return err
		}
		disp.Status = string(dispStatus)
	}
	if dispStatus != SwarmDispatchRunning {
		if _, err := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderDispatchID.Eq(disp.ID)).Delete(); err != nil {
			return err
		}
	}
	return nil
}

func syncFencedWorkItemReceiptInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, latestReceiptID *string, now string) error {
	if latestReceiptID == nil || task.WorkItemID == nil {
		return nil
	}
	_, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(*task.WorkItemID)).
		UpdateSimple(
			tx.WorkItem.LatestReceiptID.Value(*latestReceiptID),
			tx.WorkItem.UpdatedAt.Value(now),
		)
	return err
}

func buildFencedOutboxInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.SwarmTask,
	disp *model.SwarmDispatch,
	newStatus SwarmTaskStatus,
	now string,
) ([]string, []dal.OutboxEvent, error) {
	events := make([]dal.OutboxEvent, 0, 4)
	promoted := []string{}
	if newStatus == SwarmTaskCompleted {
		promIDs, promEvents, err := promoteReadyTasksInTx(ctx, tx, task.SwarmID, now)
		if err != nil {
			return nil, nil, err
		}
		promoted = promIDs
		events = append(events, promEvents...)
	}
	rev := task.Revision
	events = append(events, dal.OutboxEvent{
		Entity:   "swarm_task",
		Action:   dal.ChangeActionUpdated,
		EntityID: task.ID,
		Scope:    swarmTaskOutboxScope(task),
		Revision: &rev,
		Patch: swarmTaskUpdatedPatch{
			Status:           string(newStatus),
			ActiveDispatchID: task.ActiveDispatchID,
		},
	})
	if disp.Status != string(SwarmDispatchRunning) {
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_dispatch",
			Action:   dal.ChangeActionStateChanged,
			EntityID: disp.ID,
			Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": disp.BotID, "session_id": disp.SessionID},
			Patch:    swarmDispatchPatch{TaskID: task.ID, Status: disp.Status},
		})
	}
	return promoted, events, nil
}

func staleDispatchErr(taskID, dispatchID string, activeDispatchID *string) error {
	active := ""
	if activeDispatchID != nil {
		active = *activeDispatchID
	}
	return errno.StaleDispatch.WithMessage(
		fmt.Sprintf("Dispatch %q is stale for task %q (active dispatch: %q).", dispatchID, taskID, active),
	).WithDetails(map[string]string{
		"task_id":            taskID,
		"dispatch_id":        dispatchID,
		"active_dispatch_id": active,
	})
}

// EvaluateDAGConvergence inspects the Swarm DAG and broadcasts dag.stalled
// when pending/blocked tasks remain with zero active or ready tasks.
func (s *SwarmService) EvaluateDAGConvergence(ctx context.Context, swarmID string) (DagConvergenceReport, error) {
	rows, err := s.queryTasksBySwarm(ctx, swarmID, nil, 500, 0)
	if err != nil {
		return DagConvergenceReport{}, err
	}
	counts := make(map[string]int)
	for _, r := range rows {
		counts[r.Status]++
	}
	active := counts[string(SwarmTaskReady)] + counts[string(SwarmTaskRunning)] + counts[string(SwarmTaskAwaitingVerification)]
	waiting := counts[string(SwarmTaskPending)] + counts[string(SwarmTaskBlocked)]
	stalled := active == 0 && waiting > 0
	reason := ""
	if stalled {
		reason = fmt.Sprintf(
			"DAG stalled: ready=0, running=0, awaiting_verification=0, but pending=%d, blocked=%d.",
			counts[string(SwarmTaskPending)], counts[string(SwarmTaskBlocked)],
		)
		if s.events != nil {
			s.events.PublishNamed(
				"entity.changed",
				"swarm_dag",
				swarmID,
				dal.ChangeActionUpdated,
				nil,
				swarmDAGStalledPayload{
					Event:          "dag.stalled",
					SwarmID:        swarmID,
					CountsByStatus: counts,
					Reason:         reason,
				},
				map[string]string{"swarm_id": swarmID},
				0,
			)
		}
	}
	return DagConvergenceReport{
		SwarmID:        swarmID,
		CountsByStatus: counts,
		Stalled:        stalled,
		StalledReason:  reason,
	}, nil
}

// enforceReverseCloseGate forbids closing a Swarm task when its assigned
// session spawned child tasks in the same Swarm that still have unfinished
// lifecycle states or running child dispatches.
func (s *SwarmService) enforceReverseCloseGate(ctx context.Context, task *model.SwarmTask) error {
	if task.AssignedSessionID == nil || strings.TrimSpace(*task.AssignedSessionID) == "" {
		return nil
	}
	childTasks, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(
			s.db.ReaderQuery.SwarmTask.SwarmID.Eq(task.SwarmID),
			s.db.ReaderQuery.SwarmTask.CoordinatorSessionID.Eq(*task.AssignedSessionID),
			s.db.ReaderQuery.SwarmTask.ID.Neq(task.ID),
			s.db.ReaderQuery.SwarmTask.Status.NotIn(
				string(SwarmTaskCompleted),
				string(SwarmTaskFailed),
				string(SwarmTaskCancelled),
			),
		).
		Limit(5).
		Find()
	if err != nil {
		return err
	}
	if len(childTasks) > 0 {
		ids := make([]string, len(childTasks))
		for i, c := range childTasks {
			ids[i] = c.ID
		}
		return errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q cannot be closed while child task(s) remain unfinished: %s.", task.ID, strings.Join(ids, ", ")),
		).WithDetails(map[string]string{
			"task_id":          task.ID,
			"unfinished_tasks": strings.Join(ids, ","),
		})
	}
	var runningChildDispatches int64
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("swarm_dispatches").
		Joins("JOIN swarm_tasks ON swarm_tasks.id = swarm_dispatches.task_id").
		Where(
			"swarm_tasks.swarm_id = ? AND swarm_tasks.coordinator_session_id = ? AND swarm_tasks.id <> ? AND swarm_dispatches.status = ?",
			task.SwarmID, *task.AssignedSessionID, task.ID, string(SwarmDispatchRunning),
		).
		Count(&runningChildDispatches).Error; err != nil {
		return err
	}
	if runningChildDispatches > 0 {
		return errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q cannot be closed while %d child dispatch(es) are still running.", task.ID, runningChildDispatches),
		).WithDetails(map[string]string{
			"task_id":                  task.ID,
			"running_child_dispatches": strconv.FormatInt(runningChildDispatches, 10),
		})
	}
	return nil
}
