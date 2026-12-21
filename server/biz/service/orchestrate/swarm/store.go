package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Concurrency & transactional invariants for Swarm persistence:
//
//  1. Single-writer fencing: Every worker state transition (Complete, Submit,
//     Review, Rework, CircuitBreak) runs inside a single SQLite IMMEDIATE write
//     transaction (db.WriteTx) that checks BOTH `task.ActiveDispatchID == dispatchID`
//     AND `dispatch.Status == "running"`. A stale or reassigned worker is
//     atomically marked `stale` and rejected with 409 STALE_DISPATCH.
//  2. Atomic Outbox emission: Every swarm_task, swarm_dispatch, bot_message, and
//     work_item write returns its dal.OutboxEvent slice from the same WriteTx
//     callback so change_events.seq increases strictly monotonically.
//  3. Fail-closed metadata integrity: Stored verification_policy_json and
//     depends_on_task_ids_json are never ignored on JSON corruption; parse
//     errors abort progression with SWARM_INVALID_STATE instead of bypassing
//     verification or dependency gates.
//  4. External lease compensation: If WorktreePort.AcquireLease fails after a
//     spawn transaction commits, persistSpawnedTask rolls back the spawned row
//     and releases the DB lease in a compensating WriteTx so no orphaned running
//     task remains in SQLite.

type spawnPersistParams struct {
	swarmID          string
	coordinatorSID   string
	coordinatorBotID string
	title            string
	specJSON         string
	assignedBotID    string
	assignedSID      string
	worktreeID       *string
	worktreeMode     WorktreeMode
	workItemID       *string
	dependsOnIDs     []string
	policyJSON       *string
	maxAttempts      int64
	depth            int64
	dispatchRun      bool
	traceparent      *string
	tracestate       *string
}

type fencedUpdateParams struct {
	taskID                 string
	dispatchID             string
	newStatus              TaskStatus
	resultJSON             *string
	progressNote           *string
	handoffPayloadJSON     *string
	incrementFailureCount  bool
	dispatchStatusOverride *DispatchStatus
	latestReceiptID        *string
}

type fencedUpdateOutcome struct {
	applied          bool
	task             *model.SwarmTask
	dispatch         *model.SwarmDispatch
	activeDispatchID *string
	promotedTaskIDs  []string
}

func (s *Service) persistSpawnedTask(ctx context.Context, p spawnPersistParams) (*model.SwarmTask, *model.SwarmDispatch, *model.BotMessage, error) {
	taskID, err := constants.NewPrefixedID(constants.PrefixSwarmTask)
	if err != nil {
		return nil, nil, nil, err
	}
	dispID, err := constants.NewPrefixedID(constants.PrefixSwarmDispatch)
	if err != nil {
		return nil, nil, nil, err
	}
	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, nil, nil, err
	}
	depsBytes, err := ports.MarshalJSONNoEscape(p.dependsOnIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	msgPayloadBytes, err := ports.MarshalJSONNoEscape(struct {
		TaskID     string          `json:"task_id"`
		DispatchID string          `json:"dispatch_id"`
		Title      string          `json:"title"`
		Spec       json.RawMessage `json:"spec"`
	}{
		TaskID:     taskID,
		DispatchID: dispID,
		Title:      p.title,
		Spec:       json.RawMessage(p.specJSON),
	})
	if err != nil {
		return nil, nil, nil, err
	}

	now := s.db.NowISO()
	var (
		taskRow     *model.SwarmTask
		dispatchRow *model.SwarmDispatch
		msgRow      *model.BotMessage
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		initStatus, depErr := resolveInitialTaskStatusInTx(ctx, tx, p.dependsOnIDs, p.dispatchRun)
		if depErr != nil {
			return nil, depErr
		}
		originBot := p.coordinatorBotID
		taskRow = &model.SwarmTask{
			ID:                     taskID,
			SwarmID:                p.swarmID,
			CoordinatorSessionID:   p.coordinatorSID,
			OriginBotID:            &originBot,
			Title:                  p.title,
			SpecJSON:               p.specJSON,
			Status:                 string(initStatus),
			ActiveDispatchID:       &dispID,
			AssignedBotID:          &p.assignedBotID,
			AssignedSessionID:      &p.assignedSID,
			WorktreeID:             p.worktreeID,
			WorkItemID:             p.workItemID,
			DependsOnTaskIDsJSON:   string(depsBytes),
			VerificationPolicyJSON: p.policyJSON,
			FailureCount:           0,
			MaxAttempts:            p.maxAttempts,
			Depth:                  p.depth,
			Revision:               1,
			CreatedAt:              now,
			UpdatedAt:              now,
		}
		if err := tx.SwarmTask.WithContext(ctx).Create(taskRow); err != nil {
			return nil, err
		}
		dispatchRow = &model.SwarmDispatch{
			ID:          dispID,
			TaskID:      taskID,
			SessionID:   p.assignedSID,
			BotID:       p.assignedBotID,
			Attempt:     1,
			Status:      string(SwarmDispatchRunning),
			Traceparent: p.traceparent,
			Tracestate:  p.tracestate,
			StartedAt:   now,
		}
		if err := tx.SwarmDispatch.WithContext(ctx).Create(dispatchRow); err != nil {
			return nil, err
		}
		if p.worktreeID != nil {
			if err := upsertWorktreeLeaseInTx(ctx, tx, *p.worktreeID, dispID, p.assignedSID, p.worktreeMode, now); err != nil {
				return nil, err
			}
		}
		msgRow = &model.BotMessage{
			ID:            msgID,
			SwarmID:       p.swarmID,
			FromSessionID: &p.coordinatorSID,
			FromBotID:     p.coordinatorBotID,
			ToSessionID:   &p.assignedSID,
			ToBotID:       p.assignedBotID,
			Kind:          "task",
			PayloadJSON:   string(msgPayloadBytes),
			Status:        "pending",
			DispatchID:    &dispID,
			Traceparent:   p.traceparent,
			Tracestate:    p.tracestate,
			AwaitsAnswer:  1,
			CreatedAt:     now,
		}
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}

		events := make([]dal.OutboxEvent, 0, 4)
		if p.workItemID != nil {
			wiEv, ok, wiErr := syncLinkedWorkItemInTx(ctx, tx, *p.workItemID, taskID, p.title, p.assignedBotID, p.coordinatorBotID, now)
			if wiErr != nil {
				return nil, wiErr
			}
			if ok {
				events = append(events, wiEv)
			}
		}
		scope := map[string]string{"swarm_id": p.swarmID, "bot_id": p.assignedBotID, "session_id": p.assignedSID}
		rev := int64(1)
		events = append(events,
			dal.OutboxEvent{
				Entity:   "swarm_task",
				Action:   dal.ChangeActionCreated,
				EntityID: taskID,
				Scope:    scope,
				Revision: &rev,
				Patch:    swarmTaskCreatedPatch{Status: string(initStatus), ActiveDispatchID: dispID, Title: p.title},
			},
			dal.OutboxEvent{
				Entity:   "swarm_dispatch",
				Action:   dal.ChangeActionCreated,
				EntityID: dispID,
				Scope:    scope,
				Patch:    swarmDispatchPatch{TaskID: taskID, Attempt: 1, Status: string(SwarmDispatchRunning)},
			},
			dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionCreated,
				EntityID: msgID,
				Scope:    scope,
				Patch:    botMessageOutboxPatch{Kind: "task", Status: "pending"},
			},
		)
		return events, nil
	})
	if err != nil {
		return nil, nil, nil, err
	}

	if p.worktreeID != nil && s.worktrees != nil {
		leaseMode := "exclusive"
		if p.worktreeMode == WorktreeModeExistingSharedReadonly {
			leaseMode = "shared_readonly"
		}
		if leaseErr := s.worktrees.AcquireLease(ctx, *p.worktreeID, dispID, p.assignedSID, leaseMode); leaseErr != nil {
			s.compensateFailedSpawnLease(ctx, taskID, dispID, p.swarmID, p.assignedBotID, p.assignedSID, p.workItemID, p.title)
			return nil, nil, nil, leaseErr
		}
	}
	return taskRow, dispatchRow, msgRow, nil
}

// compensateFailedSpawnLease marks a newly spawned task and dispatch cancelled,
// removes its SQLite worktree lease, and records a cancelled subtask system
// entry on any linked work item if external WorktreePort.AcquireLease fails
// after the initial transaction committed.
func (s *Service) compensateFailedSpawnLease(
	ctx context.Context,
	taskID, dispID, swarmID, botID, sessionID string,
	workItemID *string,
	taskTitle string,
) {
	compCtx := context.WithoutCancel(ctx)
	now := s.db.NowISO()
	if err := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.WorktreeLease.WithContext(compCtx).
			Where(tx.WorktreeLease.HolderDispatchID.Eq(dispID)).
			Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.SwarmDispatch.WithContext(compCtx).
			Where(tx.SwarmDispatch.ID.Eq(dispID)).
			UpdateSimple(
				tx.SwarmDispatch.Status.Value(string(SwarmDispatchCancelled)),
				tx.SwarmDispatch.EndedAt.Value(now),
			); err != nil {
			return nil, err
		}
		if _, err := tx.SwarmTask.WithContext(compCtx).
			Where(tx.SwarmTask.ID.Eq(taskID)).
			UpdateSimple(
				tx.SwarmTask.Status.Value(string(SwarmTaskCancelled)),
				tx.SwarmTask.Revision.Value(2),
				tx.SwarmTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		rev := int64(2)
		scope := map[string]string{"swarm_id": swarmID, "bot_id": botID, "session_id": sessionID}
		events := []dal.OutboxEvent{
			{
				Entity:   "swarm_task",
				Action:   dal.ChangeActionUpdated,
				EntityID: taskID,
				Scope:    scope,
				Revision: &rev,
				Patch:    swarmTaskUpdatedPatch{Status: string(SwarmTaskCancelled)},
			},
			{
				Entity:   "swarm_dispatch",
				Action:   dal.ChangeActionStateChanged,
				EntityID: dispID,
				Scope:    scope,
				Patch:    swarmDispatchPatch{TaskID: taskID, Status: string(SwarmDispatchCancelled)},
			},
		}
		if workItemID != nil && strings.TrimSpace(*workItemID) != "" {
			targetName := workitem.LookupPureBotNameInTx(compCtx, tx, botID)
			body := workitem.FormatSwarmTaskSettledEvent(string(SwarmTaskCancelled), targetName, taskTitle)
			if wiEvs, wiErr := workitem.RecordSystemEventInTx(compCtx, tx, *workItemID, body, now); wiErr != nil {
				return nil, wiErr
			} else {
				events = append(events, wiEvs...)
			}
		}
		return events, nil
	}); err != nil {
		s.logger.Error("swarm: failed to compensate task after worktree lease failure",
			"task_id", taskID, "dispatch_id", dispID, "err", err)
	}
}

func (s *Service) persistReassign(
	ctx context.Context,
	existing *model.SwarmTask,
	target routing.ResolvedPeerTarget,
	in ReassignTaskInput,
) (*model.SwarmTask, *model.SwarmDispatch, *model.SwarmDispatch, *model.BotMessage, error) {
	newDispID, err := constants.NewPrefixedID(constants.PrefixSwarmDispatch)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	now := s.db.NowISO()
	var (
		updatedTask  *model.SwarmTask
		newDispatch  *model.SwarmDispatch
		prevDispatch *model.SwarmDispatch
		msgRow       *model.BotMessage
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, qErr := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(existing.ID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", existing.ID))
			}
			return nil, qErr
		}
		if task.Status == string(SwarmTaskCompleted) || task.Status == string(SwarmTaskCancelled) {
			return nil, errno.SwarmInvalidState.WithMessage(
				fmt.Sprintf("Task %q is already in terminal status %q and cannot be reassigned.", task.ID, task.Status),
			)
		}

		events := make([]dal.OutboxEvent, 0, 4)
		if task.ActiveDispatchID != nil {
			prev, found, pErr := markPreviousDispatchStaleInTx(ctx, tx, task, now)
			if pErr != nil {
				return nil, pErr
			}
			if found {
				if _, dErr := tx.WorktreeLease.WithContext(ctx).
					Where(tx.WorktreeLease.HolderDispatchID.Eq(prev.ID)).
					Delete(); dErr != nil {
					return nil, dErr
				}
				prevDispatch = prev
				events = append(events, dal.OutboxEvent{
					Entity:   "swarm_dispatch",
					Action:   dal.ChangeActionStateChanged,
					EntityID: prev.ID,
					Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": prev.BotID, "session_id": prev.SessionID},
					Patch:    swarmDispatchPatch{TaskID: task.ID, Status: string(SwarmDispatchStale)},
				})
			}
		}

		nextAttempt, aErr := nextDispatchAttemptInTx(ctx, tx, task.ID)
		if aErr != nil {
			return nil, aErr
		}
		tp := ports.CleanOptionalText(in.Traceparent)
		ts := ports.CleanOptionalText(in.Tracestate)
		newDispatch = &model.SwarmDispatch{
			ID:          newDispID,
			TaskID:      task.ID,
			SessionID:   target.SessionID,
			BotID:       target.BotID,
			Attempt:     nextAttempt,
			Status:      string(SwarmDispatchRunning),
			Traceparent: tp,
			Tracestate:  ts,
			StartedAt:   now,
		}
		if err := tx.SwarmDispatch.WithContext(ctx).Create(newDispatch); err != nil {
			return nil, err
		}

		effWT := task.WorktreeID
		if in.WorktreeID != nil {
			effWT = ports.CleanOptionalText(in.WorktreeID)
		}
		reassignStatus := SwarmTaskRunning
		if !in.DispatchRun {
			reassignStatus = SwarmTaskPending
		}
		nextRev := task.Revision + 1
		nextFailureCount := task.FailureCount
		if task.Status == string(SwarmTaskFailed) {
			// Reviving a failed/orphaned task via explicit coordinator Reassign
			// starts a fresh verification budget for the new assignee.
			nextFailureCount = 0
		}
		if _, err := tx.SwarmTask.WithContext(ctx).
			Where(tx.SwarmTask.ID.Eq(task.ID)).
			UpdateSimple(
				tx.SwarmTask.ActiveDispatchID.Value(newDispID),
				tx.SwarmTask.AssignedBotID.Value(target.BotID),
				tx.SwarmTask.AssignedSessionID.Value(target.SessionID),
				ports.NullableStringAssign(tx.SwarmTask.WorktreeID, effWT),
				tx.SwarmTask.Status.Value(string(reassignStatus)),
				tx.SwarmTask.FailureCount.Value(nextFailureCount),
				tx.SwarmTask.Revision.Value(nextRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		if effWT != nil {
			if err := upsertWorktreeLeaseInTx(ctx, tx, *effWT, newDispID, target.SessionID, WorktreeModeExistingExclusive, now); err != nil {
				return nil, err
			}
		}
		if task.WorkItemID != nil && *task.WorkItemID != "" {
			if err := ensureWorkItemReadShareByIDInTx(ctx, tx, *task.WorkItemID, target.BotID, in.CallerBotID, now); err != nil {
				return nil, err
			}
		}
		task.ActiveDispatchID = &newDispID
		task.AssignedBotID = &target.BotID
		task.AssignedSessionID = &target.SessionID
		task.WorktreeID = effWT
		task.Status = string(reassignStatus)
		task.FailureCount = nextFailureCount
		task.Revision = nextRev
		task.UpdatedAt = now
		updatedTask = task

		var prevID *string
		if prevDispatch != nil {
			prevID = &prevDispatch.ID
		}
		reasonText := ""
		if in.Reason != nil {
			reasonText = *in.Reason
		}
		payloadBytes, mErr := ports.MarshalJSONNoEscape(struct {
			TaskID             string  `json:"task_id"`
			DispatchID         string  `json:"dispatch_id"`
			PreviousDispatchID *string `json:"previous_dispatch_id,omitempty"`
			Reason             string  `json:"reason"`
		}{
			TaskID:             task.ID,
			DispatchID:         newDispID,
			PreviousDispatchID: prevID,
			Reason:             reasonText,
		})
		if mErr != nil {
			return nil, mErr
		}
		msgRow = &model.BotMessage{
			ID:            msgID,
			SwarmID:       task.SwarmID,
			FromSessionID: &in.CallerSessionID,
			FromBotID:     in.CallerBotID,
			ToSessionID:   &target.SessionID,
			ToBotID:       target.BotID,
			Kind:          "handoff",
			PayloadJSON:   string(payloadBytes),
			Status:        "pending",
			DispatchID:    &newDispID,
			Traceparent:   tp,
			Tracestate:    ts,
			AwaitsAnswer:  1,
			CreatedAt:     now,
		}
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}

		scope := map[string]string{"swarm_id": task.SwarmID, "bot_id": target.BotID, "session_id": target.SessionID}
		rev := task.Revision
		events = append(events,
			dal.OutboxEvent{
				Entity:   "swarm_task",
				Action:   dal.ChangeActionUpdated,
				EntityID: task.ID,
				Scope:    scope,
				Revision: &rev,
				Patch: swarmTaskUpdatedPatch{
					Status:            string(reassignStatus),
					ActiveDispatchID:  &newDispID,
					AssignedBotID:     &target.BotID,
					AssignedSessionID: &target.SessionID,
				},
			},
			dal.OutboxEvent{
				Entity:   "swarm_dispatch",
				Action:   dal.ChangeActionCreated,
				EntityID: newDispID,
				Scope:    scope,
				Patch:    swarmDispatchPatch{TaskID: task.ID, Attempt: nextAttempt, Status: string(SwarmDispatchRunning)},
			},
			dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionCreated,
				EntityID: msgID,
				Scope:    scope,
				Patch:    botMessageOutboxPatch{Kind: "handoff", Status: "pending"},
			},
		)
		return events, nil
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return updatedTask, newDispatch, prevDispatch, msgRow, nil
}

// fencedUpdateTask executes an epoch-fenced state transition inside a single
// SQLite write transaction. Only the currently active, running dispatch may
// mutate the task; any stale dispatch is atomically transitioned to stale and
// rejected with applied=false so callers return 409 STALE_DISPATCH.
func (s *Service) fencedUpdateTask(ctx context.Context, p fencedUpdateParams) (fencedUpdateOutcome, error) {
	now := s.db.NowISO()
	var out fencedUpdateOutcome
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(p.taskID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", p.taskID))
			}
			return nil, err
		}
		disp, dErr := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(p.dispatchID)).First()
		if dErr != nil && !errors.Is(dErr, gorm.ErrRecordNotFound) {
			return nil, dErr
		}

		belongs := disp != nil && disp.TaskID == p.taskID
		isActive := belongs && task.ActiveDispatchID != nil && *task.ActiveDispatchID == p.dispatchID
		if !isActive {
			ev, emitted, rErr := rejectStaleDispatchInTx(ctx, tx, task, disp, belongs, now)
			if rErr != nil {
				return nil, rErr
			}
			out = fencedUpdateOutcome{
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
		if isTerminalSwarmTaskStatus(TaskStatus(task.Status)) {
			return nil, taskAlreadyTerminalErr(task.ID, task.Status)
		}
		if disp.Status != string(SwarmDispatchRunning) {
			ev, emitted, rErr := rejectStaleDispatchInTx(ctx, tx, task, disp, belongs, now)
			if rErr != nil {
				return nil, rErr
			}
			out = fencedUpdateOutcome{
				applied:          false,
				task:             task,
				activeDispatchID: task.ActiveDispatchID,
				dispatch:         disp,
			}
			if emitted {
				return []dal.OutboxEvent{ev}, nil
			}
			return nil, nil
		}

		if !isLegalSwarmTaskTransition(TaskStatus(task.Status), p.newStatus) {
			return nil, errno.SwarmInvalidState.WithMessage(
				fmt.Sprintf("Illegal SwarmTask transition %q -> %q.", task.Status, p.newStatus),
			).WithDetails(map[string]string{
				"task_id":     task.ID,
				"from_status": task.Status,
				"to_status":   string(p.newStatus),
			})
		}

		if err := applyFencedTaskAndDispatchInTx(ctx, tx, task, disp, p, now); err != nil {
			return nil, err
		}
		if p.latestReceiptID != nil && task.WorkItemID != nil {
			if _, err := tx.WorkItem.WithContext(ctx).
				Where(tx.WorkItem.ID.Eq(*task.WorkItemID)).
				UpdateSimple(
					tx.WorkItem.LatestReceiptID.Value(*p.latestReceiptID),
					tx.WorkItem.UpdatedAt.Value(now),
				); err != nil {
				return nil, err
			}
		}

		events := make([]dal.OutboxEvent, 0, 5)
		if isTerminalSwarmTaskStatus(p.newStatus) && task.WorkItemID != nil && strings.TrimSpace(*task.WorkItemID) != "" {
			targetBotID := disp.BotID
			if task.AssignedBotID != nil && strings.TrimSpace(*task.AssignedBotID) != "" {
				targetBotID = *task.AssignedBotID
			}
			targetName := workitem.LookupPureBotNameInTx(ctx, tx, targetBotID)
			body := workitem.FormatSwarmTaskSettledEvent(string(p.newStatus), targetName, task.Title)
			wiEvs, wiErr := workitem.RecordSystemEventInTx(ctx, tx, *task.WorkItemID, body, now)
			if wiErr != nil {
				return nil, wiErr
			}
			events = append(events, wiEvs...)
		}
		promoted := []string{}
		if p.newStatus == SwarmTaskCompleted {
			promIDs, promEvents, pErr := promoteReadyTasksInTx(ctx, tx, task.SwarmID, now)
			if pErr != nil {
				return nil, pErr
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
				Status:           string(p.newStatus),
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

func applyFencedTaskAndDispatchInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.SwarmTask,
	disp *model.SwarmDispatch,
	p fencedUpdateParams,
	now string,
) error {
	nextRev := task.Revision + 1
	nextFailureCount := task.FailureCount
	if p.incrementFailureCount {
		nextFailureCount++
	}
	taskAssigns := []field.AssignExpr{
		tx.SwarmTask.Status.Value(string(p.newStatus)),
		tx.SwarmTask.FailureCount.Value(nextFailureCount),
		tx.SwarmTask.Revision.Value(nextRev),
		tx.SwarmTask.UpdatedAt.Value(now),
	}
	if p.resultJSON != nil {
		taskAssigns = append(taskAssigns, tx.SwarmTask.ResultJSON.Value(*p.resultJSON))
		task.ResultJSON = p.resultJSON
	}
	if p.handoffPayloadJSON != nil {
		taskAssigns = append(taskAssigns, tx.SwarmTask.HandoffPayloadJSON.Value(*p.handoffPayloadJSON))
		task.HandoffPayloadJSON = p.handoffPayloadJSON
	}
	if _, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(task.ID)).UpdateSimple(taskAssigns...); err != nil {
		return err
	}
	task.Status = string(p.newStatus)
	task.FailureCount = nextFailureCount
	task.Revision = nextRev
	task.UpdatedAt = now

	dispStatus := DispatchStatus(disp.Status)
	if p.dispatchStatusOverride != nil {
		dispStatus = *p.dispatchStatusOverride
	} else if isTerminalSwarmTaskStatus(p.newStatus) {
		dispStatus = DispatchStatus(p.newStatus)
	}
	var dispAssigns []field.AssignExpr
	if dispStatus != DispatchStatus(disp.Status) {
		dispAssigns = append(dispAssigns, tx.SwarmDispatch.Status.Value(string(dispStatus)))
		if dispStatus != SwarmDispatchRunning {
			dispAssigns = append(dispAssigns, tx.SwarmDispatch.EndedAt.Value(now))
			disp.EndedAt = &now
		}
		disp.Status = string(dispStatus)
	}
	if p.progressNote != nil {
		note := *p.progressNote
		dispAssigns = append(dispAssigns, tx.SwarmDispatch.ProgressNote.Value(note))
		disp.ProgressNote = &note
	}
	if len(dispAssigns) > 0 {
		if _, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(disp.ID)).UpdateSimple(dispAssigns...); err != nil {
			return err
		}
	}
	if dispStatus != SwarmDispatchRunning {
		if _, err := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderDispatchID.Eq(disp.ID)).Delete(); err != nil {
			return err
		}
	}
	return nil
}

// EvaluateDAGConvergence inspects the Swarm DAG and broadcasts dag.stalled
// when pending/blocked tasks remain with zero active or ready tasks.
func (s *Service) EvaluateDAGConvergence(ctx context.Context, swarmID string) (DagConvergenceReport, error) {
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
func (s *Service) enforceReverseCloseGate(ctx context.Context, task *model.SwarmTask) error {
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

func resolveInitialTaskStatusInTx(ctx context.Context, tx *query.Query, deps []string, dispatchRun bool) (TaskStatus, error) {
	if !dispatchRun {
		return SwarmTaskPending, nil
	}
	if len(deps) == 0 {
		return SwarmTaskRunning, nil
	}
	rows, err := tx.SwarmTask.WithContext(ctx).
		Select(tx.SwarmTask.ID, tx.SwarmTask.Status).
		Where(tx.SwarmTask.ID.In(deps...)).
		Find()
	if err != nil {
		return "", err
	}
	completed := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r.Status == string(SwarmTaskCompleted) {
			completed[r.ID] = struct{}{}
		}
	}
	for _, dep := range deps {
		if _, ok := completed[dep]; !ok {
			return SwarmTaskPending, nil
		}
	}
	return SwarmTaskRunning, nil
}

func formatSwarmLeaseHolderKey(dispatchID, sessionID string) string {
	if disp := strings.TrimSpace(dispatchID); disp != "" {
		if strings.HasPrefix(disp, "dispatch:") {
			return disp
		}
		return "dispatch:" + disp
	}
	sess := strings.TrimSpace(sessionID)
	if strings.HasPrefix(sess, "session:") {
		return sess
	}
	return "session:" + sess
}

func upsertWorktreeLeaseInTx(ctx context.Context, tx *query.Query, worktreeID, dispatchID, sessionID string, mode WorktreeMode, now string) error {
	leaseMode := "exclusive"
	if mode == WorktreeModeExistingSharedReadonly {
		leaseMode = "shared_readonly"
	}
	holderKey := formatSwarmLeaseHolderKey(dispatchID, sessionID)
	l := tx.WorktreeLease
	existing, err := l.WithContext(ctx).Where(l.WorktreeID.Eq(worktreeID)).Find()
	if err != nil {
		return err
	}
	expiredKeys := make([]string, 0)
	alreadyHeld := false
	for _, row := range existing {
		if row.ExpiresAt != nil && strings.TrimSpace(*row.ExpiresAt) != "" && *row.ExpiresAt <= now {
			expiredKeys = append(expiredKeys, row.HolderKey)
			continue
		}
		if row.HolderKey == holderKey {
			alreadyHeld = true
			continue
		}
		if row.Mode == "exclusive" || leaseMode == "exclusive" {
			return errno.WorkspaceConflict.WithMessage("Target worktree is leased by another active dispatch.")
		}
	}
	if len(expiredKeys) > 0 {
		if _, err := l.WithContext(ctx).
			Where(l.WorktreeID.Eq(worktreeID), l.HolderKey.In(expiredKeys...)).
			Delete(); err != nil {
			return err
		}
	}
	if alreadyHeld {
		_, err := l.WithContext(ctx).
			Where(l.WorktreeID.Eq(worktreeID), l.HolderKey.Eq(holderKey)).
			UpdateSimple(
				l.Mode.Value(leaseMode),
				l.HolderDispatchID.Value(dispatchID),
				l.HolderSessionID.Value(sessionID),
				l.AcquiredAt.Value(now),
			)
		return err
	}
	return l.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID:       worktreeID,
		HolderKey:        holderKey,
		HolderDispatchID: &dispatchID,
		HolderSessionID:  &sessionID,
		Mode:             leaseMode,
		AcquiredAt:       now,
	})
}

// compensateFailedReassignLease rolls back a committed persistReassign write
// transaction when external WorktreePort.AcquireLease fails, restoring the
// prior task state, active dispatch, and lease without leaving orphan rows.
func (s *Service) compensateFailedReassignLease(
	ctx context.Context,
	priorTask *model.SwarmTask,
	newDispID string,
	prevDispatch *model.SwarmDispatch,
	msgID string,
) {
	if priorTask == nil {
		return
	}
	compCtx := context.WithoutCancel(ctx)
	now := s.db.NowISO()
	if err := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.WorktreeLease.WithContext(compCtx).
			Where(tx.WorktreeLease.HolderDispatchID.Eq(newDispID)).
			Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.SwarmDispatch.WithContext(compCtx).
			Where(tx.SwarmDispatch.ID.Eq(newDispID)).
			UpdateSimple(
				tx.SwarmDispatch.Status.Value(string(SwarmDispatchCancelled)),
				tx.SwarmDispatch.EndedAt.Value(now),
			); err != nil {
			return nil, err
		}
		if msgID != "" {
			if _, err := tx.BotMessage.WithContext(compCtx).
				Where(tx.BotMessage.ID.Eq(msgID)).
				Delete(); err != nil {
				return nil, err
			}
		}
		events := make([]dal.OutboxEvent, 0, 3)
		if prevDispatch != nil {
			if _, err := tx.SwarmDispatch.WithContext(compCtx).
				Where(tx.SwarmDispatch.ID.Eq(prevDispatch.ID)).
				UpdateSimple(
					tx.SwarmDispatch.Status.Value(string(SwarmDispatchRunning)),
					tx.SwarmDispatch.EndedAt.Null(),
				); err != nil {
				return nil, err
			}
			if priorTask.WorktreeID != nil && *priorTask.WorktreeID != "" {
				_ = upsertWorktreeLeaseInTx(compCtx, tx, *priorTask.WorktreeID, prevDispatch.ID, prevDispatch.SessionID, WorktreeModeExistingExclusive, now)
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "swarm_dispatch",
				Action:   dal.ChangeActionStateChanged,
				EntityID: prevDispatch.ID,
				Scope:    map[string]string{"swarm_id": priorTask.SwarmID, "bot_id": prevDispatch.BotID, "session_id": prevDispatch.SessionID},
				Patch:    swarmDispatchPatch{TaskID: priorTask.ID, Status: string(SwarmDispatchRunning)},
			})
		}
		restoredRev := priorTask.Revision + 2
		if _, err := tx.SwarmTask.WithContext(compCtx).
			Where(tx.SwarmTask.ID.Eq(priorTask.ID)).
			UpdateSimple(
				ports.NullableStringAssign(tx.SwarmTask.ActiveDispatchID, priorTask.ActiveDispatchID),
				ports.NullableStringAssign(tx.SwarmTask.AssignedBotID, priorTask.AssignedBotID),
				ports.NullableStringAssign(tx.SwarmTask.AssignedSessionID, priorTask.AssignedSessionID),
				ports.NullableStringAssign(tx.SwarmTask.WorktreeID, priorTask.WorktreeID),
				tx.SwarmTask.Status.Value(priorTask.Status),
				tx.SwarmTask.Revision.Value(restoredRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		events = append(events,
			dal.OutboxEvent{
				Entity:   "swarm_task",
				Action:   dal.ChangeActionUpdated,
				EntityID: priorTask.ID,
				Scope:    swarmTaskOutboxScope(priorTask),
				Revision: &restoredRev,
				Patch: swarmTaskUpdatedPatch{
					Status:            priorTask.Status,
					ActiveDispatchID:  priorTask.ActiveDispatchID,
					AssignedBotID:     priorTask.AssignedBotID,
					AssignedSessionID: priorTask.AssignedSessionID,
				},
			},
			dal.OutboxEvent{
				Entity:   "swarm_dispatch",
				Action:   dal.ChangeActionStateChanged,
				EntityID: newDispID,
				Scope:    swarmTaskOutboxScope(priorTask),
				Patch:    swarmDispatchPatch{TaskID: priorTask.ID, Status: string(SwarmDispatchCancelled)},
			},
		)
		return events, nil
	}); err != nil {
		s.logger.Error("swarm: failed to compensate task after reassign worktree lease failure",
			"task_id", priorTask.ID, "dispatch_id", newDispID, "err", err)
	}
}

// claimPromotedReadyTask atomically transitions a DAG-promoted ready task into
// running and loads its active dispatch and pending task BotMessage ID so
// downstream tasks auto-advance onto the scheduler once upstream prerequisites finish.
func (s *Service) claimPromotedReadyTask(ctx context.Context, taskID string) (*model.SwarmTask, *model.SwarmDispatch, string, bool, error) {
	now := s.db.NowISO()
	var (
		claimedTask *model.SwarmTask
		activeDisp  *model.SwarmDispatch
		taskMsgID   string
		claimed     bool
	)
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(taskID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if task.Status != string(SwarmTaskReady) || task.ActiveDispatchID == nil || *task.ActiveDispatchID == "" {
			return nil, nil
		}
		disp, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(*task.ActiveDispatchID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if disp.Status != string(SwarmDispatchRunning) {
			return nil, nil
		}
		nextRev := task.Revision + 1
		if _, err := tx.SwarmTask.WithContext(ctx).
			Where(tx.SwarmTask.ID.Eq(task.ID), tx.SwarmTask.Status.Eq(string(SwarmTaskReady))).
			UpdateSimple(
				tx.SwarmTask.Status.Value(string(SwarmTaskRunning)),
				tx.SwarmTask.Revision.Value(nextRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		task.Status = string(SwarmTaskRunning)
		task.Revision = nextRev
		task.UpdatedAt = now

		if msg, mErr := tx.BotMessage.WithContext(ctx).
			Select(tx.BotMessage.ID).
			Where(
				tx.BotMessage.DispatchID.Eq(disp.ID),
				tx.BotMessage.Kind.Eq("task"),
				tx.BotMessage.Status.Eq("pending"),
			).
			First(); mErr == nil && msg != nil {
			taskMsgID = msg.ID
		}

		claimedTask = task
		activeDisp = disp
		claimed = true
		return []dal.OutboxEvent{{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: task.ID,
			Scope:    swarmTaskOutboxScope(task),
			Revision: &nextRev,
			Patch: swarmTaskUpdatedPatch{
				Status:           string(SwarmTaskRunning),
				ActiveDispatchID: task.ActiveDispatchID,
				PromotedByDAG:    true,
			},
		}}, nil
	})
	return claimedTask, activeDisp, taskMsgID, claimed, err
}

// syncLinkedWorkItemInTx links a newly spawned Swarm task to workItemID and
// records a single dispatch system timeline entry on the work item.
//
// Permission & audit invariant:
//   - When assignedBotID differs from item.OwnerBotID, ownership stays with the
//     owner and an idempotent read-only work_item_shares row is granted silently
//     to assignedBotID (never downgrading an existing write grant) so the
//     timeline records only the single subtask dispatch entry without extra
//     share noise.
//   - Only self-assigned tasks (assignedBotID == item.OwnerBotID) bind the
//     forward work_items.swarm_task_id column if unset.
func syncLinkedWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	workItemID, taskID, taskTitle, assignedBotID, originBotID string,
	now string,
) (dal.OutboxEvent, bool, error) {
	item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(workItemID)).First()
	if err != nil {
		return dal.OutboxEvent{}, false, err
	}
	targetBotName := workitem.LookupPureBotNameInTx(ctx, tx, assignedBotID)
	spawnBody := workitem.FormatSwarmTaskSpawnedEvent(targetBotName, taskTitle)
	if cErr := workitem.AppendSystemEventInTx(ctx, tx, item.ID, spawnBody, now); cErr != nil {
		return dal.OutboxEvent{}, false, cErr
	}

	nextRev := item.Revision + 1
	patch := linkedWorkItemSyncPatch{
		Status: item.Status,
		Title:  item.Title,
	}
	assigns := []field.AssignExpr{
		tx.WorkItem.Revision.Value(nextRev),
		tx.WorkItem.UpdatedAt.Value(now),
	}
	if assignedBotID != item.OwnerBotID {
		if sErr := ensureWorkItemReadShareInTx(ctx, tx, item, assignedBotID, originBotID, now); sErr != nil {
			return dal.OutboxEvent{}, false, sErr
		}
	} else if item.SwarmTaskID == nil {
		assigns = append(assigns, tx.WorkItem.SwarmTaskID.Value(taskID))
		patch.SwarmTaskID = &taskID
	}
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(item.ID)).UpdateSimple(assigns...); err != nil {
		return dal.OutboxEvent{}, false, err
	}
	scope := map[string]string{"bot_id": item.OwnerBotID, "item_id": item.ID}
	if item.ProjectID != nil {
		scope["project_id"] = *item.ProjectID
	}
	if item.SessionID != nil {
		scope["session_id"] = *item.SessionID
	}
	return dal.OutboxEvent{
		Entity:   "work_item",
		Action:   dal.ChangeActionUpdated,
		EntityID: item.ID,
		Scope:    scope,
		Revision: &nextRev,
		Patch:    patch,
	}, true, nil
}

func ensureWorkItemReadShareByIDInTx(
	ctx context.Context,
	tx *query.Query,
	workItemID, targetBotID, grantedByBotID, now string,
) error {
	item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(workItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	return ensureWorkItemReadShareInTx(ctx, tx, item, targetBotID, grantedByBotID, now)
}

func ensureWorkItemReadShareInTx(
	ctx context.Context,
	tx *query.Query,
	item *model.WorkItem,
	targetBotID, grantedByBotID, now string,
) error {
	if item == nil || targetBotID == "" || targetBotID == item.OwnerBotID {
		return nil
	}
	sh := tx.WorkItemShare
	_, err := sh.WithContext(ctx).
		Where(sh.ItemID.Eq(item.ID), sh.BotID.Eq(targetBotID)).
		First()
	if err == nil {
		// Conflict: preserve existing share without downgrading write -> read.
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var grantedBy *string
	if trimmed := strings.TrimSpace(grantedByBotID); trimmed != "" {
		grantedBy = &trimmed
	}
	return sh.WithContext(ctx).Create(&model.WorkItemShare{
		ItemID:         item.ID,
		BotID:          targetBotID,
		AccessLevel:    "read",
		GrantedByBotID: grantedBy,
		CreatedAt:      now,
	})
}

func markPreviousDispatchStaleInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, now string) (*model.SwarmDispatch, bool, error) {
	prev, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(*task.ActiveDispatchID)).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if prev.Status != string(SwarmDispatchRunning) {
		return prev, true, nil
	}
	if _, err := tx.SwarmDispatch.WithContext(ctx).
		Where(tx.SwarmDispatch.ID.Eq(prev.ID)).
		UpdateSimple(
			tx.SwarmDispatch.Status.Value(string(SwarmDispatchStale)),
			tx.SwarmDispatch.EndedAt.Value(now),
		); err != nil {
		return nil, false, err
	}
	prev.Status = string(SwarmDispatchStale)
	prev.EndedAt = &now
	return prev, true, nil
}

func nextDispatchAttemptInTx(ctx context.Context, tx *query.Query, taskID string) (int64, error) {
	row, err := tx.SwarmDispatch.WithContext(ctx).
		Select(tx.SwarmDispatch.Attempt).
		Where(tx.SwarmDispatch.TaskID.Eq(taskID)).
		Order(tx.SwarmDispatch.Attempt.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Attempt + 1, nil
}

func rejectStaleDispatchInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, disp *model.SwarmDispatch, belongs bool, now string) (dal.OutboxEvent, bool, error) {
	if disp == nil || !belongs || disp.Status == string(SwarmDispatchStale) {
		return dal.OutboxEvent{}, false, nil
	}
	assigns := []field.AssignExpr{tx.SwarmDispatch.Status.Value(string(SwarmDispatchStale))}
	if disp.EndedAt == nil {
		assigns = append(assigns, tx.SwarmDispatch.EndedAt.Value(now))
		disp.EndedAt = &now
	}
	if _, err := tx.SwarmDispatch.WithContext(ctx).Where(tx.SwarmDispatch.ID.Eq(disp.ID)).UpdateSimple(assigns...); err != nil {
		return dal.OutboxEvent{}, false, err
	}
	disp.Status = string(SwarmDispatchStale)
	return dal.OutboxEvent{
		Entity:   "swarm_dispatch",
		Action:   dal.ChangeActionStateChanged,
		EntityID: disp.ID,
		Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": disp.BotID, "session_id": disp.SessionID},
		Patch:    swarmDispatchPatch{TaskID: task.ID, Status: string(SwarmDispatchStale)},
	}, true, nil
}

// promoteReadyTasksInTx promotes every pending task whose DAG dependencies have
// all completed. Any corrupted depends_on_task_ids_json fails closed and aborts
// the promotion transaction rather than prematurely unlocking dependent tasks.
func promoteReadyTasksInTx(ctx context.Context, tx *query.Query, swarmID, now string) ([]string, []dal.OutboxEvent, error) {
	allRows, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.SwarmID.Eq(swarmID)).Find()
	if err != nil {
		return nil, nil, err
	}
	completed := make(map[string]struct{}, len(allRows))
	for _, r := range allRows {
		if r.Status == string(SwarmTaskCompleted) {
			completed[r.ID] = struct{}{}
		}
	}
	var (
		promoted []string
		events   []dal.OutboxEvent
	)
	for _, cand := range allRows {
		if cand.Status != string(SwarmTaskPending) {
			continue
		}
		ready, depErr := allDepsCompleted(cand.DependsOnTaskIDsJSON, completed)
		if depErr != nil {
			return nil, nil, errno.SwarmInvalidState.WithMessage(
				fmt.Sprintf("Corrupted depends_on_task_ids_json for task %q: %v", cand.ID, depErr),
			)
		}
		if !ready {
			continue
		}
		nextRev := cand.Revision + 1
		if _, err := tx.SwarmTask.WithContext(ctx).
			Where(tx.SwarmTask.ID.Eq(cand.ID)).
			UpdateSimple(
				tx.SwarmTask.Status.Value(string(SwarmTaskReady)),
				tx.SwarmTask.Revision.Value(nextRev),
				tx.SwarmTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, nil, err
		}
		promoted = append(promoted, cand.ID)
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: cand.ID,
			Scope:    swarmTaskOutboxScope(cand),
			Revision: &nextRev,
			Patch:    swarmTaskUpdatedPatch{Status: string(SwarmTaskReady), PromotedByDAG: true},
		})
	}
	return promoted, events, nil
}

// allDepsCompleted parses rawDepsJSON strictly and verifies the task declares
// at least one upstream dependency and every referenced upstream task ID is
// present in completed. Tasks with no declared dependencies (such as those
// explicitly created with --dispatch-run=false) stay pending until started.
// Corrupted JSON fails closed with an explicit error.
func allDepsCompleted(rawDepsJSON string, completed map[string]struct{}) (bool, error) {
	trimmed := strings.TrimSpace(rawDepsJSON)
	if trimmed == "" || trimmed == "null" {
		return false, nil
	}
	var deps []string
	if err := json.Unmarshal([]byte(trimmed), &deps); err != nil {
		return false, err
	}
	if len(deps) == 0 {
		return false, nil
	}
	for _, dep := range deps {
		if _, ok := completed[dep]; !ok {
			return false, nil
		}
	}
	return true, nil
}

// loadStoredVerificationPolicy parses task.VerificationPolicyJSON strictly.
// Returns (policy, true, nil) when a policy is configured, (nil, false, nil)
// when no policy is attached, or an error when the stored JSON is corrupted
// (fail-closed with SWARM_INVALID_STATE instead of skipping verification).
func loadStoredVerificationPolicy(task *model.SwarmTask) (*VerificationPolicy, bool, error) {
	if task == nil || task.VerificationPolicyJSON == nil || strings.TrimSpace(*task.VerificationPolicyJSON) == "" {
		return nil, false, nil
	}
	policy, _, err := ParseVerificationPolicy(json.RawMessage(*task.VerificationPolicyJSON))
	if err != nil {
		return nil, false, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Corrupted verification_policy_json on task %q: %v", task.ID, err),
		)
	}
	return policy, policy != nil, nil
}

func swarmTaskOutboxScope(task *model.SwarmTask) map[string]string {
	scope := map[string]string{"swarm_id": task.SwarmID}
	if task.AssignedBotID != nil {
		scope["bot_id"] = *task.AssignedBotID
	}
	if task.AssignedSessionID != nil {
		scope["session_id"] = *task.AssignedSessionID
	}
	return scope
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

func taskAlreadyTerminalErr(taskID, currentStatus string) error {
	return ErrTaskAlreadyTerminal.WithMessage(
		fmt.Sprintf("Swarm task %q is already in terminal status %q and cannot be completed again.", taskID, currentStatus),
	).WithDetails(map[string]string{
		"task_id": taskID,
		"status":  currentStatus,
	})
}

func mergeResultAndSummary(result json.RawMessage, summary *string) (string, bool, error) {
	hasResult := len(bytes.TrimSpace(result)) > 0 && !bytes.Equal(bytes.TrimSpace(result), []byte("null"))
	if !hasResult && summary == nil {
		return "", false, nil
	}
	fields := make(map[string]json.RawMessage)
	if hasResult {
		norm, err := ports.NormalizeJSONObject(result, false)
		if err != nil {
			return "", false, err
		}
		if err := json.Unmarshal(norm, &fields); err != nil {
			return "", false, errno.ValidationError.WithMessage("result must be a JSON object.")
		}
	}
	if summary != nil {
		sb, err := ports.MarshalJSONNoEscape(*summary)
		if err != nil {
			return "", false, err
		}
		fields["summary"] = json.RawMessage(sb)
	}
	encoded, err := ports.MarshalJSONNoEscape(fields)
	if err != nil {
		return "", false, err
	}
	return string(encoded), true, nil
}

func cleanStringSlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func mapKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	return keys
}

func slugifyTitle(title string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "task"
	}
	return out
}
