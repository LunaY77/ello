package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Concurrency & transactional invariants for Delegation persistence:
//   - Single-writer fencing: Every worker state update executes inside a single
//     SQLite BEGIN IMMEDIATE transaction checking BOTH
//     `task.ActiveDispatchID == dispatchID` AND `dispatch.Status == "running"`.
//     Stale dispatches are marked `stale` and rejected with 409 STALE_DISPATCH.
//   - Atomic event_waits dedup: Armed delegation waits are created inside the
//     spawn/followup WriteTx and resolved (`active -> resolved_by_event`) inside
//     the same settlement WriteTx, voiding deadline alarms with zero double-wake.
//   - External lease compensation: If external WorktreePort.AcquireLease fails
//     after SQLite commits, compensating transactions roll back task/dispatch
//     state and remove DB leases cleanly.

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
	maxAttempts      int64
	depth            int64
	dispatchRun      bool
	waitTimeout      time.Duration
	waitNote         *string
	traceparent      *string
	tracestate       *string
	onPersistedTx    func(ctx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch) error
}

type fencedUpdateParams struct {
	taskID       string
	dispatchID   string
	newStatus    TaskStatus
	resultJSON   *string
	progressNote *string
}

type fencedUpdateOutcome struct {
	applied          bool
	task             *model.DelegationTask
	dispatch         *model.DelegationDispatch
	activeDispatchID *string
	resolvedWaits    []ports.ResolvedEventWait
	fromPeer         bool
}

func (s *Service) persistSpawnedTask(
	ctx context.Context,
	p spawnPersistParams,
) (*model.DelegationTask, *model.DelegationDispatch, *model.BotMessage, *string, error) {
	taskID, err := constants.NewPrefixedID(constants.PrefixSwarmTask)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	dispID, err := constants.NewPrefixedID(constants.PrefixSwarmDispatch)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, nil, nil, nil, err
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
		return nil, nil, nil, nil, err
	}

	initStatus := SwarmTaskRunning
	if !p.dispatchRun {
		initStatus = SwarmTaskPending
	}
	nowTime := s.db.Now()
	now := dal.FormatISO(nowTime)

	var (
		taskRow     *model.DelegationTask
		dispatchRow *model.DelegationDispatch
		msgRow      *model.BotMessage
		eventWaitID *string
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		originBot := p.coordinatorBotID
		taskRow = &model.DelegationTask{
			ID:                   taskID,
			SwarmID:              p.swarmID,
			CoordinatorSessionID: p.coordinatorSID,
			OriginBotID:          &originBot,
			Title:                p.title,
			SpecJSON:             p.specJSON,
			Status:               string(initStatus),
			ActiveDispatchID:     nil,
			AssignedBotID:        &p.assignedBotID,
			AssignedSessionID:    &p.assignedSID,
			WorktreeID:           p.worktreeID,
			WorkItemID:           p.workItemID,
			MaxAttempts:          p.maxAttempts,
			Depth:                p.depth,
			Revision:             1,
			CreatedAt:            now,
			UpdatedAt:            now,
		}
		if err := tx.DelegationTask.WithContext(ctx).Create(taskRow); err != nil {
			return nil, err
		}
		dispatchRow = &model.DelegationDispatch{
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
		if err := tx.DelegationDispatch.WithContext(ctx).Create(dispatchRow); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationTask.WithContext(ctx).
			Where(tx.DelegationTask.ID.Eq(taskID)).
			Update(tx.DelegationTask.ActiveDispatchID, dispID); err != nil {
			return nil, err
		}
		taskRow.ActiveDispatchID = &dispID
		if p.worktreeID != nil {
			if err := upsertWorktreeLeaseInTx(ctx, tx, *p.worktreeID, dispID, p.assignedSID, p.worktreeMode, now); err != nil {
				return nil, err
			}
		}
		msgRow = &model.BotMessage{
			ID:            msgID,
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

		events := make([]dal.OutboxEvent, 0, 5)
		if p.workItemID != nil {
			wiEv, ok, wiErr := syncLinkedWorkItemInTx(ctx, tx, *p.workItemID, taskID, p.title, p.assignedBotID, p.coordinatorBotID, now)
			if wiErr != nil {
				return nil, wiErr
			}
			if ok {
				events = append(events, wiEv)
			}
		}
		if p.waitTimeout > 0 && s.eventWaits != nil && strings.TrimSpace(p.coordinatorSID) != "" {
			dl := dal.FormatISO(nowTime.Add(p.waitTimeout))
			note := p.title
			if p.waitNote != nil {
				note = *p.waitNote
			}
			wid, ewEvs, ewErr := s.eventWaits.ArmInTx(ctx, tx, ports.ArmEventWaitParams{
				TargetBotID:     p.coordinatorBotID,
				TargetSessionID: p.coordinatorSID,
				WorkItemID:      p.workItemID,
				WaitKind:        "delegate_settled",
				MatchRefID:      dispID,
				DeadlineISO:     &dl,
				PromptNote:      note,
				Traceparent:     p.traceparent,
				Tracestate:      p.tracestate,
			}, now)
			if ewErr != nil {
				return nil, ewErr
			}
			eventWaitID = &wid
			events = append(events, ewEvs...)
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
				Scope:    routing.BotMessageOutboxScope(msgRow, p.assignedSID),
				Patch:    botMessageOutboxPatch{Kind: "task", Status: "pending"},
			},
		)
		if p.onPersistedTx != nil {
			if cbErr := p.onPersistedTx(ctx, tx, taskRow, dispatchRow); cbErr != nil {
				return nil, cbErr
			}
		}
		return events, nil
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if p.worktreeID != nil && s.worktrees != nil {
		if leaseErr := s.worktrees.AcquireLease(ctx, *p.worktreeID, dispID, p.assignedSID, worktreeModeToLeaseMode(p.worktreeMode)); leaseErr != nil {
			s.compensateFailedSpawnLease(ctx, taskID, dispID, p.swarmID, p.assignedBotID, p.assignedSID, p.workItemID, p.title, eventWaitID)
			return nil, nil, nil, nil, leaseErr
		}
	}
	return taskRow, dispatchRow, msgRow, eventWaitID, nil
}

func (s *Service) persistFollowup(
	ctx context.Context,
	existing *model.DelegationTask,
	target routing.ResolvedPeerTarget,
	effWT *string,
	leaseMode WorktreeMode,
	in FollowupTaskInput,
) (*model.DelegationTask, *model.DelegationDispatch, *model.DelegationDispatch, *model.BotMessage, *string, error) {
	newDispID, err := constants.NewPrefixedID(constants.PrefixSwarmDispatch)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	nowTime := s.db.Now()
	now := dal.FormatISO(nowTime)

	var (
		updatedTask  *model.DelegationTask
		newDispatch  *model.DelegationDispatch
		prevDispatch *model.DelegationDispatch
		msgRow       *model.BotMessage
		eventWaitID  *string
	)
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, qErr := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(existing.ID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Delegation task %q was not found.", existing.ID))
			}
			return nil, qErr
		}
		if task.Status == string(SwarmTaskCancelled) {
			return nil, errno.Conflict.WithMessage(
				fmt.Sprintf("Task %q is cancelled and cannot be followed up.", task.ID),
			)
		}

		events := make([]dal.OutboxEvent, 0, 5)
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
		newDispatch = &model.DelegationDispatch{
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
		if err := tx.DelegationDispatch.WithContext(ctx).Create(newDispatch); err != nil {
			return nil, err
		}

		nextStatus := SwarmTaskRunning
		if !in.DispatchRun {
			nextStatus = SwarmTaskPending
		}
		nextRev := task.Revision + 1
		if _, err := tx.DelegationTask.WithContext(ctx).
			Where(tx.DelegationTask.ID.Eq(task.ID)).
			UpdateSimple(
				tx.DelegationTask.ActiveDispatchID.Value(newDispID),
				tx.DelegationTask.AssignedBotID.Value(target.BotID),
				tx.DelegationTask.AssignedSessionID.Value(target.SessionID),
				dalfield.NullableString(tx.DelegationTask.WorktreeID, effWT),
				tx.DelegationTask.Status.Value(string(nextStatus)),
				tx.DelegationTask.Revision.Value(nextRev),
				tx.DelegationTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		if effWT != nil {
			if err := upsertWorktreeLeaseInTx(ctx, tx, *effWT, newDispID, target.SessionID, leaseMode, now); err != nil {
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
		task.Status = string(nextStatus)
		task.Revision = nextRev
		task.UpdatedAt = now
		updatedTask = task

		var prevID *string
		if prevDispatch != nil {
			prevID = &prevDispatch.ID
		}
		instrText := ""
		if in.Instruction != nil {
			instrText = *in.Instruction
		}
		payloadBytes, mErr := ports.MarshalJSONNoEscape(struct {
			TaskID             string  `json:"task_id"`
			DispatchID         string  `json:"dispatch_id"`
			PreviousDispatchID *string `json:"previous_dispatch_id,omitempty"`
			Instruction        string  `json:"instruction"`
		}{
			TaskID:             task.ID,
			DispatchID:         newDispID,
			PreviousDispatchID: prevID,
			Instruction:        instrText,
		})
		if mErr != nil {
			return nil, mErr
		}
		msgRow = &model.BotMessage{
			ID:            msgID,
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

		if in.WaitTimeout > 0 && s.eventWaits != nil && strings.TrimSpace(in.CallerSessionID) != "" {
			dl := dal.FormatISO(nowTime.Add(in.WaitTimeout))
			note := task.Title
			if clean := ports.CleanOptionalText(in.WaitNote); clean != nil {
				note = *clean
			}
			wid, ewEvs, ewErr := s.eventWaits.ArmInTx(ctx, tx, ports.ArmEventWaitParams{
				TargetBotID:     in.CallerBotID,
				TargetSessionID: in.CallerSessionID,
				WorkItemID:      task.WorkItemID,
				WaitKind:        "delegate_settled",
				MatchRefID:      newDispID,
				DeadlineISO:     &dl,
				PromptNote:      note,
				Traceparent:     tp,
				Tracestate:      ts,
			}, now)
			if ewErr != nil {
				return nil, ewErr
			}
			eventWaitID = &wid
			events = append(events, ewEvs...)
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
					Status:            string(nextStatus),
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
				Scope:    routing.BotMessageOutboxScope(msgRow, target.SessionID),
				Patch:    botMessageOutboxPatch{Kind: "handoff", Status: "pending"},
			},
		)
		if in.OnPersistedTx != nil {
			if cbErr := in.OnPersistedTx(ctx, tx, updatedTask, newDispatch); cbErr != nil {
				return nil, cbErr
			}
		}
		return events, nil
	})
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return updatedTask, newDispatch, prevDispatch, msgRow, eventWaitID, nil
}

func (s *Service) fencedUpdateTask(ctx context.Context, p fencedUpdateParams) (fencedUpdateOutcome, error) {
	now := s.db.NowISO()
	var (
		out         fencedUpdateOutcome
		drainPeerID string
	)
	hook := s.peerSyncHook()
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		task, err := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(p.taskID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Delegation task %q was not found.", p.taskID))
			}
			return nil, err
		}
		disp, dErr := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(p.dispatchID)).First()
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
			out = fencedUpdateOutcome{applied: false, task: task, activeDispatchID: task.ActiveDispatchID}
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
			out = fencedUpdateOutcome{applied: false, task: task, activeDispatchID: task.ActiveDispatchID, dispatch: disp}
			if emitted {
				return []dal.OutboxEvent{ev}, nil
			}
			return nil, nil
		}
		if !isLegalSwarmTaskTransition(TaskStatus(task.Status), p.newStatus) {
			return nil, errno.Conflict.WithMessage(
				fmt.Sprintf("Illegal task transition %q -> %q.", task.Status, p.newStatus),
			)
		}

		if err := applyFencedTaskAndDispatchInTx(ctx, tx, task, disp, p, now); err != nil {
			return nil, err
		}
		if hook != nil {
			pID, hErr := hook.NotifyTaskUpdatedInTx(ctx, tx, task, disp, now)
			if hErr != nil {
				return nil, hErr
			}
			drainPeerID = pID
		}

		events := make([]dal.OutboxEvent, 0, 5)
		var resolvedWaits []ports.ResolvedEventWait
		if isTerminalSwarmTaskStatus(p.newStatus) {
			if task.WorkItemID != nil && strings.TrimSpace(*task.WorkItemID) != "" {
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
			if s.eventWaits != nil {
				rWaits, ewEvs, ewErr := s.eventWaits.ResolveMatchingInTx(
					ctx, tx, "delegate_settled", []string{disp.ID, task.ID}, now,
				)
				if ewErr != nil {
					return nil, ewErr
				}
				resolvedWaits = rWaits
				events = append(events, ewEvs...)
			}
		}

		rev := task.Revision
		events = append(events, dal.OutboxEvent{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: task.ID,
			Scope:    swarmTaskOutboxScope(task),
			Revision: &rev,
			Patch:    swarmTaskUpdatedPatch{Status: string(p.newStatus), ActiveDispatchID: task.ActiveDispatchID},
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
			resolvedWaits:    resolvedWaits,
			fromPeer:         drainPeerID != "",
		}
		return events, nil
	})
	if err == nil && drainPeerID != "" && hook != nil {
		hook.TriggerOutboxDrain(ctx, drainPeerID)
	}
	return out, err
}

func applyFencedTaskAndDispatchInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.DelegationTask,
	disp *model.DelegationDispatch,
	p fencedUpdateParams,
	now string,
) error {
	nextRev := task.Revision + 1
	taskAssigns := []field.AssignExpr{
		tx.DelegationTask.Status.Value(string(p.newStatus)),
		tx.DelegationTask.Revision.Value(nextRev),
		tx.DelegationTask.UpdatedAt.Value(now),
	}
	if p.resultJSON != nil {
		taskAssigns = append(taskAssigns, tx.DelegationTask.ResultJSON.Value(*p.resultJSON))
		task.ResultJSON = p.resultJSON
	}
	if _, err := tx.DelegationTask.WithContext(ctx).Where(tx.DelegationTask.ID.Eq(task.ID)).UpdateSimple(taskAssigns...); err != nil {
		return err
	}
	task.Status = string(p.newStatus)
	task.Revision = nextRev
	task.UpdatedAt = now

	dispStatus := DispatchStatus(disp.Status)
	if isTerminalSwarmTaskStatus(p.newStatus) {
		dispStatus = DispatchStatus(p.newStatus)
	}
	var dispAssigns []field.AssignExpr
	if dispStatus != DispatchStatus(disp.Status) {
		dispAssigns = append(dispAssigns, tx.DelegationDispatch.Status.Value(string(dispStatus)))
		if dispStatus != SwarmDispatchRunning {
			dispAssigns = append(dispAssigns, tx.DelegationDispatch.EndedAt.Value(now))
			disp.EndedAt = &now
		}
		disp.Status = string(dispStatus)
	}
	if p.progressNote != nil {
		note := *p.progressNote
		dispAssigns = append(dispAssigns, tx.DelegationDispatch.ProgressNote.Value(note))
		disp.ProgressNote = &note
	}
	if len(dispAssigns) > 0 {
		if _, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(disp.ID)).UpdateSimple(dispAssigns...); err != nil {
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

func worktreeModeToLeaseMode(mode WorktreeMode) string {
	if mode == WorktreeModeExistingSharedReadonly {
		return "shared_readonly"
	}
	return "exclusive"
}

func upsertWorktreeLeaseInTx(ctx context.Context, tx *query.Query, worktreeID, dispatchID, sessionID string, mode WorktreeMode, now string) error {
	leaseMode := worktreeModeToLeaseMode(mode)
	holderKey := "dispatch:" + strings.TrimSpace(dispatchID)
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
			return errno.Conflict.WithMessage("Target worktree is leased by another active dispatch.")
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

type eventWaitCancelledPatch struct {
	WaitKind   string `json:"wait_kind"`
	MatchRefID string `json:"match_ref_id"`
	State      string `json:"state"`
	ResolvedAt string `json:"resolved_at"`
}

func cancelEventWaitInTx(ctx context.Context, tx *query.Query, eventWaitID *string, now string) ([]dal.OutboxEvent, error) {
	if eventWaitID == nil || strings.TrimSpace(*eventWaitID) == "" {
		return nil, nil
	}
	ewID := strings.TrimSpace(*eventWaitID)
	ew := tx.EventWait
	row, err := ew.WithContext(ctx).Where(ew.ID.Eq(ewID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if row.State != "active" {
		return nil, nil
	}
	upd, err := ew.WithContext(ctx).
		Where(ew.ID.Eq(ewID), ew.State.Eq("active")).
		UpdateSimple(
			ew.State.Value("cancelled"),
			ew.ResolvedAt.Value(now),
		)
	if err != nil {
		return nil, err
	}
	if upd.RowsAffected == 0 {
		return nil, nil
	}
	scope := map[string]string{"bot_id": row.TargetBotID}
	if row.TargetSessionID != nil && strings.TrimSpace(*row.TargetSessionID) != "" {
		scope["session_id"] = *row.TargetSessionID
	}
	if row.WorkItemID != nil {
		scope["work_item_id"] = *row.WorkItemID
	}
	return []dal.OutboxEvent{{
		Entity:   "event_wait",
		Action:   dal.ChangeActionStateChanged,
		EntityID: row.ID,
		Scope:    scope,
		Patch: eventWaitCancelledPatch{
			WaitKind:   row.WaitKind,
			MatchRefID: row.MatchRefID,
			State:      "cancelled",
			ResolvedAt: now,
		},
	}}, nil
}

func (s *Service) compensateFailedSpawnLease(
	ctx context.Context,
	taskID, dispID, swarmID, botID, sessionID string,
	workItemID *string,
	taskTitle string,
	eventWaitID *string,
) {
	compCtx := context.WithoutCancel(ctx)
	now := s.db.NowISO()
	if err := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.WorktreeLease.WithContext(compCtx).Where(tx.WorktreeLease.HolderDispatchID.Eq(dispID)).Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.WorktreeLease.WithContext(compCtx).Where(tx.WorktreeLease.HolderKey.Eq("dispatch:" + dispID)).Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationDispatch.WithContext(compCtx).
			Where(tx.DelegationDispatch.ID.Eq(dispID)).
			UpdateSimple(tx.DelegationDispatch.Status.Value(string(SwarmDispatchCancelled)), tx.DelegationDispatch.EndedAt.Value(now)); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationTask.WithContext(compCtx).
			Where(tx.DelegationTask.ID.Eq(taskID)).
			UpdateSimple(tx.DelegationTask.Status.Value(string(SwarmTaskCancelled)), tx.DelegationTask.Revision.Value(2), tx.DelegationTask.UpdatedAt.Value(now)); err != nil {
			return nil, err
		}
		rev := int64(2)
		scope := map[string]string{"swarm_id": swarmID, "bot_id": botID, "session_id": sessionID}
		events := []dal.OutboxEvent{
			{Entity: "swarm_task", Action: dal.ChangeActionUpdated, EntityID: taskID, Scope: scope, Revision: &rev, Patch: swarmTaskUpdatedPatch{Status: string(SwarmTaskCancelled)}},
			{Entity: "swarm_dispatch", Action: dal.ChangeActionStateChanged, EntityID: dispID, Scope: scope, Patch: swarmDispatchPatch{TaskID: taskID, Status: string(SwarmDispatchCancelled)}},
		}
		if ewEvs, ewErr := cancelEventWaitInTx(compCtx, tx, eventWaitID, now); ewErr != nil {
			return nil, ewErr
		} else {
			events = append(events, ewEvs...)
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
		s.logger.Error("swarm: failed to compensate task after worktree lease failure", "task_id", taskID, "dispatch_id", dispID, "err", err)
	}
}

func (s *Service) compensateFailedReassignLease(
	ctx context.Context,
	priorTask *model.DelegationTask,
	newDispID string,
	prevDispatch *model.DelegationDispatch,
	msgID string,
	eventWaitID *string,
	leaseMode WorktreeMode,
) {
	if priorTask == nil {
		return
	}
	compCtx := context.WithoutCancel(ctx)
	now := s.db.NowISO()
	if err := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.WorktreeLease.WithContext(compCtx).Where(tx.WorktreeLease.HolderDispatchID.Eq(newDispID)).Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.WorktreeLease.WithContext(compCtx).Where(tx.WorktreeLease.HolderKey.Eq("dispatch:" + newDispID)).Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.DelegationDispatch.WithContext(compCtx).
			Where(tx.DelegationDispatch.ID.Eq(newDispID)).
			UpdateSimple(tx.DelegationDispatch.Status.Value(string(SwarmDispatchCancelled)), tx.DelegationDispatch.EndedAt.Value(now)); err != nil {
			return nil, err
		}
		if msgID != "" {
			if _, err := tx.BotMessage.WithContext(compCtx).Where(tx.BotMessage.ID.Eq(msgID)).Delete(); err != nil {
				return nil, err
			}
		}
		events, ewErr := cancelEventWaitInTx(compCtx, tx, eventWaitID, now)
		if ewErr != nil {
			return nil, ewErr
		}
		if prevDispatch != nil {
			if _, err := tx.DelegationDispatch.WithContext(compCtx).
				Where(tx.DelegationDispatch.ID.Eq(prevDispatch.ID)).
				UpdateSimple(tx.DelegationDispatch.Status.Value(string(SwarmDispatchRunning)), tx.DelegationDispatch.EndedAt.Null()); err != nil {
				return nil, err
			}
			if priorTask.WorktreeID != nil && *priorTask.WorktreeID != "" {
				if err := upsertWorktreeLeaseInTx(compCtx, tx, *priorTask.WorktreeID, prevDispatch.ID, prevDispatch.SessionID, leaseMode, now); err != nil {
					return nil, err
				}
			}
		}
		restoredRev := priorTask.Revision + 2
		if _, err := tx.DelegationTask.WithContext(compCtx).
			Where(tx.DelegationTask.ID.Eq(priorTask.ID)).
			UpdateSimple(
				dalfield.NullableString(tx.DelegationTask.ActiveDispatchID, priorTask.ActiveDispatchID),
				dalfield.NullableString(tx.DelegationTask.AssignedBotID, priorTask.AssignedBotID),
				dalfield.NullableString(tx.DelegationTask.AssignedSessionID, priorTask.AssignedSessionID),
				dalfield.NullableString(tx.DelegationTask.WorktreeID, priorTask.WorktreeID),
				tx.DelegationTask.Status.Value(priorTask.Status),
				tx.DelegationTask.Revision.Value(restoredRev),
				tx.DelegationTask.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		return events, nil
	}); err != nil {
		s.logger.Error("swarm: failed to compensate task after followup worktree lease failure", "task_id", priorTask.ID, "dispatch_id", newDispID, "err", err)
	}
}

func syncLinkedWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	workItemID, taskID, taskTitle, assignedBotID, originBotID, now string,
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
	patch := linkedWorkItemSyncPatch{Status: item.Status, Title: item.Title}
	assigns := []field.AssignExpr{tx.WorkItem.Revision.Value(nextRev), tx.WorkItem.UpdatedAt.Value(now)}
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
		Entity: "work_item", Action: dal.ChangeActionUpdated, EntityID: item.ID,
		Scope: scope, Revision: &nextRev, Patch: patch,
	}, true, nil
}

func ensureWorkItemReadShareByIDInTx(ctx context.Context, tx *query.Query, workItemID, targetBotID, grantedByBotID, now string) error {
	item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(workItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	return ensureWorkItemReadShareInTx(ctx, tx, item, targetBotID, grantedByBotID, now)
}

func ensureWorkItemReadShareInTx(ctx context.Context, tx *query.Query, item *model.WorkItem, targetBotID, grantedByBotID, now string) error {
	if item == nil || targetBotID == "" || targetBotID == item.OwnerBotID {
		return nil
	}
	sh := tx.WorkItemShare
	_, err := sh.WithContext(ctx).Where(sh.ItemID.Eq(item.ID), sh.BotID.Eq(targetBotID)).First()
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return sh.WithContext(ctx).Create(&model.WorkItemShare{
		ItemID:         item.ID,
		BotID:          targetBotID,
		AccessLevel:    "read",
		GrantedByBotID: optionalString(grantedByBotID),
		CreatedAt:      now,
	})
}

func markPreviousDispatchStaleInTx(ctx context.Context, tx *query.Query, task *model.DelegationTask, now string) (*model.DelegationDispatch, bool, error) {
	prev, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(*task.ActiveDispatchID)).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if prev.Status != string(SwarmDispatchRunning) {
		return prev, true, nil
	}
	if _, err := tx.DelegationDispatch.WithContext(ctx).
		Where(tx.DelegationDispatch.ID.Eq(prev.ID)).
		UpdateSimple(tx.DelegationDispatch.Status.Value(string(SwarmDispatchStale)), tx.DelegationDispatch.EndedAt.Value(now)); err != nil {
		return nil, false, err
	}
	prev.Status = string(SwarmDispatchStale)
	prev.EndedAt = &now
	return prev, true, nil
}

func nextDispatchAttemptInTx(ctx context.Context, tx *query.Query, taskID string) (int64, error) {
	row, err := tx.DelegationDispatch.WithContext(ctx).
		Select(tx.DelegationDispatch.Attempt).
		Where(tx.DelegationDispatch.TaskID.Eq(taskID)).
		Order(tx.DelegationDispatch.Attempt.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return row.Attempt + 1, nil
}

func rejectStaleDispatchInTx(ctx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch, belongs bool, now string) (dal.OutboxEvent, bool, error) {
	if disp == nil || !belongs || disp.Status == string(SwarmDispatchStale) {
		return dal.OutboxEvent{}, false, nil
	}
	assigns := []field.AssignExpr{tx.DelegationDispatch.Status.Value(string(SwarmDispatchStale))}
	if disp.EndedAt == nil {
		assigns = append(assigns, tx.DelegationDispatch.EndedAt.Value(now))
		disp.EndedAt = &now
	}
	if _, err := tx.DelegationDispatch.WithContext(ctx).Where(tx.DelegationDispatch.ID.Eq(disp.ID)).UpdateSimple(assigns...); err != nil {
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

func swarmTaskOutboxScope(task *model.DelegationTask) map[string]string {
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
	return errno.Conflict.WithMessage(
		fmt.Sprintf("Dispatch %q is stale for task %q (active dispatch: %q).", dispatchID, taskID, active),
	).WithDetails(map[string]string{
		"task_id":            taskID,
		"dispatch_id":        dispatchID,
		"active_dispatch_id": active,
	})
}

func taskAlreadyTerminalErr(taskID, currentStatus string) error {
	return ErrTaskAlreadyTerminal.WithMessage(
		fmt.Sprintf("Delegation task %q is already in terminal status %q and cannot be completed again.", taskID, currentStatus),
	).WithDetails(map[string]string{
		"task_id": taskID,
		"status":  currentStatus,
	})
}

func mergeResultSummaryAndArtifacts(result json.RawMessage, summary *string, artifacts []ArtifactHandle) (string, bool, error) {
	hasResult := len(bytes.TrimSpace(result)) > 0 && !bytes.Equal(bytes.TrimSpace(result), []byte("null"))
	if !hasResult && summary == nil && len(artifacts) == 0 {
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
	if len(artifacts) > 0 {
		ab, err := ports.MarshalJSONNoEscape(artifacts)
		if err != nil {
			return "", false, err
		}
		fields["artifacts"] = json.RawMessage(ab)
	}
	encoded, err := ports.MarshalJSONNoEscape(fields)
	if err != nil {
		return "", false, err
	}
	return string(encoded), true, nil
}

func optionalString(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func mapKeys(set map[string]struct{}) []string {
	return slices.Collect(maps.Keys(set))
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
