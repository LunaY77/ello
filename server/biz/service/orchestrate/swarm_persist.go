package orchestrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type spawnPersistParams struct {
	swarmID          string
	coordinatorSID   string
	coordinatorBotID string
	title            string
	specJSON         string
	assignedBotID    string
	assignedSID      string
	worktreeID       *string
	worktreeMode     SwarmWorktreeMode
	workItemID       *string
	transferOwner    bool
	dependsOnIDs     []string
	policyJSON       *string
	maxAttempts      int64
	depth            int64
	traceparent      *string
	tracestate       *string
}

type spawnIDs struct {
	taskID         string
	dispID         string
	msgID          string
	depsJSON       string
	msgPayloadJSON string
}

func prepareSpawnIDs(p spawnPersistParams) (spawnIDs, error) {
	taskID, err := constants.NewPrefixedID(constants.PrefixSwarmTask)
	if err != nil {
		return spawnIDs{}, err
	}
	dispID, err := constants.NewPrefixedID(constants.PrefixSwarmDispatch)
	if err != nil {
		return spawnIDs{}, err
	}
	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return spawnIDs{}, err
	}
	depsBytes, err := marshalJSONNoEscape(p.dependsOnIDs)
	if err != nil {
		return spawnIDs{}, err
	}
	msgPayloadBytes, err := marshalJSONNoEscape(struct {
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
		return spawnIDs{}, err
	}
	return spawnIDs{
		taskID:         taskID,
		dispID:         dispID,
		msgID:          msgID,
		depsJSON:       string(depsBytes),
		msgPayloadJSON: string(msgPayloadBytes),
	}, nil
}

func (s *SwarmService) persistSpawnedTask(ctx context.Context, p spawnPersistParams) (*model.SwarmTask, *model.SwarmDispatch, *model.BotMessage, error) {
	ids, err := prepareSpawnIDs(p)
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
		var txErr error
		var events []dal.OutboxEvent
		taskRow, dispatchRow, msgRow, events, txErr = createSpawnEntitiesInTx(ctx, tx, p, ids, now)
		return events, txErr
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if p.worktreeID != nil && s.worktrees != nil {
		leaseMode := "exclusive"
		if p.worktreeMode == WorktreeModeExistingSharedReadonly {
			leaseMode = "shared_readonly"
		}
		if err := s.worktrees.AcquireLease(ctx, *p.worktreeID, ids.dispID, p.assignedSID, leaseMode); err != nil {
			return nil, nil, nil, err
		}
	}
	return taskRow, dispatchRow, msgRow, nil
}

func createSpawnEntitiesInTx(
	ctx context.Context,
	tx *query.Query,
	p spawnPersistParams,
	ids spawnIDs,
	now string,
) (*model.SwarmTask, *model.SwarmDispatch, *model.BotMessage, []dal.OutboxEvent, error) {
	initStatus, err := resolveInitialTaskStatusInTx(ctx, tx, p.dependsOnIDs)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	originBot := p.coordinatorBotID
	taskRow := &model.SwarmTask{
		ID:                     ids.taskID,
		SwarmID:                p.swarmID,
		CoordinatorSessionID:   p.coordinatorSID,
		OriginBotID:            &originBot,
		Title:                  p.title,
		SpecJSON:               p.specJSON,
		Status:                 string(initStatus),
		ActiveDispatchID:       &ids.dispID,
		AssignedBotID:          &p.assignedBotID,
		AssignedSessionID:      &p.assignedSID,
		WorktreeID:             p.worktreeID,
		WorkItemID:             p.workItemID,
		DependsOnTaskIDsJSON:   ids.depsJSON,
		VerificationPolicyJSON: p.policyJSON,
		FailureCount:           0,
		MaxAttempts:            p.maxAttempts,
		Depth:                  p.depth,
		Revision:               1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := tx.SwarmTask.WithContext(ctx).Create(taskRow); err != nil {
		return nil, nil, nil, nil, err
	}
	dispatchRow := &model.SwarmDispatch{
		ID:          ids.dispID,
		TaskID:      ids.taskID,
		SessionID:   p.assignedSID,
		BotID:       p.assignedBotID,
		Attempt:     1,
		Status:      string(SwarmDispatchRunning),
		Traceparent: p.traceparent,
		Tracestate:  p.tracestate,
		StartedAt:   now,
	}
	if err := tx.SwarmDispatch.WithContext(ctx).Create(dispatchRow); err != nil {
		return nil, nil, nil, nil, err
	}
	if p.worktreeID != nil {
		if err := upsertWorktreeLeaseInTx(ctx, tx, *p.worktreeID, ids.dispID, p.assignedSID, p.worktreeMode, now); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	msgRow := &model.BotMessage{
		ID:            ids.msgID,
		SwarmID:       p.swarmID,
		FromSessionID: &p.coordinatorSID,
		FromBotID:     p.coordinatorBotID,
		ToSessionID:   &p.assignedSID,
		ToBotID:       p.assignedBotID,
		Kind:          string(BotMessageKindTask),
		PayloadJSON:   ids.msgPayloadJSON,
		Status:        string(BotMessageStatusPending),
		DispatchID:    &ids.dispID,
		Traceparent:   p.traceparent,
		Tracestate:    p.tracestate,
		AwaitsAnswer:  1,
		CreatedAt:     now,
	}
	if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
		return nil, nil, nil, nil, err
	}

	events := make([]dal.OutboxEvent, 0, 4)
	if p.workItemID != nil {
		wiEv, ok, wiErr := syncLinkedWorkItemInTx(ctx, tx, *p.workItemID, ids.taskID, p.assignedBotID, p.coordinatorBotID, p.transferOwner, now)
		if wiErr != nil {
			return nil, nil, nil, nil, wiErr
		}
		if ok {
			events = append(events, wiEv)
		}
	}
	events = append(events, buildSpawnOutboxEvents(p, ids, initStatus)...)
	return taskRow, dispatchRow, msgRow, events, nil
}

func buildSpawnOutboxEvents(p spawnPersistParams, ids spawnIDs, initStatus SwarmTaskStatus) []dal.OutboxEvent {
	scope := map[string]string{"swarm_id": p.swarmID, "bot_id": p.assignedBotID, "session_id": p.assignedSID}
	rev := int64(1)
	return []dal.OutboxEvent{
		{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionCreated,
			EntityID: ids.taskID,
			Scope:    scope,
			Revision: &rev,
			Patch:    swarmTaskCreatedPatch{Status: string(initStatus), ActiveDispatchID: ids.dispID, Title: p.title},
		},
		{
			Entity:   "swarm_dispatch",
			Action:   dal.ChangeActionCreated,
			EntityID: ids.dispID,
			Scope:    scope,
			Patch:    swarmDispatchPatch{TaskID: ids.taskID, Attempt: 1, Status: string(SwarmDispatchRunning)},
		},
		{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: ids.msgID,
			Scope:    scope,
			Patch:    botMessageOutboxPatch{Kind: string(BotMessageKindTask), Status: string(BotMessageStatusPending)},
		},
	}
}

func (s *SwarmService) persistReassign(
	ctx context.Context,
	existing *model.SwarmTask,
	target ResolvedPeerTarget,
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
		var txErr error
		var events []dal.OutboxEvent
		updatedTask, newDispatch, prevDispatch, msgRow, events, txErr = executeReassignInTx(ctx, tx, existing.ID, newDispID, msgID, target, in, now)
		return events, txErr
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return updatedTask, newDispatch, prevDispatch, msgRow, nil
}

func executeReassignInTx(
	ctx context.Context,
	tx *query.Query,
	taskID, newDispID, msgID string,
	target ResolvedPeerTarget,
	in ReassignTaskInput,
	now string,
) (*model.SwarmTask, *model.SwarmDispatch, *model.SwarmDispatch, *model.BotMessage, []dal.OutboxEvent, error) {
	task, err := tx.SwarmTask.WithContext(ctx).Where(tx.SwarmTask.ID.Eq(taskID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", taskID))
		}
		return nil, nil, nil, nil, nil, err
	}
	if isTerminalSwarmTaskStatus(SwarmTaskStatus(task.Status)) {
		return nil, nil, nil, nil, nil, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q is already in terminal status %q and cannot be reassigned.", task.ID, task.Status),
		)
	}

	events := make([]dal.OutboxEvent, 0, 4)
	prevDispatch, prevEv, err := retirePreviousDispatchInTx(ctx, tx, task, now)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if prevEv != nil {
		events = append(events, *prevEv)
	}

	nextAttempt, err := nextDispatchAttemptInTx(ctx, tx, task.ID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	tp := cleanOptionalText(in.Traceparent)
	ts := cleanOptionalText(in.Tracestate)
	newDispatch := &model.SwarmDispatch{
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
		return nil, nil, nil, nil, nil, err
	}
	if err := applyReassignedTaskInTx(ctx, tx, task, target, newDispID, in.WorktreeID, now); err != nil {
		return nil, nil, nil, nil, nil, err
	}
	msgRow, err := createReassignHandoffMsgInTx(ctx, tx, task, prevDispatch, newDispID, msgID, target, in, tp, ts, now)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	events = append(events, buildReassignOutboxEvents(task, target, newDispID, nextAttempt, msgID)...)
	return task, newDispatch, prevDispatch, msgRow, events, nil
}

func retirePreviousDispatchInTx(ctx context.Context, tx *query.Query, task *model.SwarmTask, now string) (*model.SwarmDispatch, *dal.OutboxEvent, error) {
	if task.ActiveDispatchID == nil {
		return nil, nil, nil
	}
	prev, found, err := markPreviousDispatchStaleInTx(ctx, tx, task, now)
	if err != nil || !found {
		return nil, nil, err
	}
	if _, err := tx.WorktreeLease.WithContext(ctx).Where(tx.WorktreeLease.HolderDispatchID.Eq(prev.ID)).Delete(); err != nil {
		return nil, nil, err
	}
	ev := &dal.OutboxEvent{
		Entity:   "swarm_dispatch",
		Action:   dal.ChangeActionStateChanged,
		EntityID: prev.ID,
		Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": prev.BotID, "session_id": prev.SessionID},
		Patch:    swarmDispatchPatch{TaskID: task.ID, Status: string(SwarmDispatchStale)},
	}
	return prev, ev, nil
}

func applyReassignedTaskInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.SwarmTask,
	target ResolvedPeerTarget,
	newDispID string,
	overrideWT *string,
	now string,
) error {
	effWT := task.WorktreeID
	if overrideWT != nil {
		effWT = cleanOptionalText(overrideWT)
	}
	nextRev := task.Revision + 1
	if _, err := tx.SwarmTask.WithContext(ctx).
		Where(tx.SwarmTask.ID.Eq(task.ID)).
		UpdateSimple(
			tx.SwarmTask.ActiveDispatchID.Value(newDispID),
			tx.SwarmTask.AssignedBotID.Value(target.BotID),
			tx.SwarmTask.AssignedSessionID.Value(target.SessionID),
			nullableStringAssign(tx.SwarmTask.WorktreeID, effWT),
			tx.SwarmTask.Status.Value(string(SwarmTaskRunning)),
			tx.SwarmTask.Revision.Value(nextRev),
			tx.SwarmTask.UpdatedAt.Value(now),
		); err != nil {
		return err
	}
	if effWT != nil {
		if err := upsertWorktreeLeaseInTx(ctx, tx, *effWT, newDispID, target.SessionID, WorktreeModeExistingExclusive, now); err != nil {
			return err
		}
	}
	task.ActiveDispatchID = &newDispID
	task.AssignedBotID = &target.BotID
	task.AssignedSessionID = &target.SessionID
	task.WorktreeID = effWT
	task.Status = string(SwarmTaskRunning)
	task.Revision = nextRev
	task.UpdatedAt = now
	return nil
}

func createReassignHandoffMsgInTx(
	ctx context.Context,
	tx *query.Query,
	task *model.SwarmTask,
	prevDispatch *model.SwarmDispatch,
	newDispID, msgID string,
	target ResolvedPeerTarget,
	in ReassignTaskInput,
	tp, ts *string,
	now string,
) (*model.BotMessage, error) {
	var prevID *string
	if prevDispatch != nil {
		prevID = &prevDispatch.ID
	}
	reasonText := ""
	if in.Reason != nil {
		reasonText = *in.Reason
	}
	payloadBytes, err := marshalJSONNoEscape(struct {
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
	if err != nil {
		return nil, err
	}
	msgRow := &model.BotMessage{
		ID:            msgID,
		SwarmID:       task.SwarmID,
		FromSessionID: &in.CallerSessionID,
		FromBotID:     in.CallerBotID,
		ToSessionID:   &target.SessionID,
		ToBotID:       target.BotID,
		Kind:          string(BotMessageKindHandoff),
		PayloadJSON:   string(payloadBytes),
		Status:        string(BotMessageStatusPending),
		DispatchID:    &newDispID,
		Traceparent:   tp,
		Tracestate:    ts,
		AwaitsAnswer:  1,
		CreatedAt:     now,
	}
	if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
		return nil, err
	}
	return msgRow, nil
}

func buildReassignOutboxEvents(task *model.SwarmTask, target ResolvedPeerTarget, newDispID string, nextAttempt int64, msgID string) []dal.OutboxEvent {
	scope := map[string]string{"swarm_id": task.SwarmID, "bot_id": target.BotID, "session_id": target.SessionID}
	rev := task.Revision
	return []dal.OutboxEvent{
		{
			Entity:   "swarm_task",
			Action:   dal.ChangeActionUpdated,
			EntityID: task.ID,
			Scope:    scope,
			Revision: &rev,
			Patch: swarmTaskUpdatedPatch{
				Status:            string(SwarmTaskRunning),
				ActiveDispatchID:  &newDispID,
				AssignedBotID:     &target.BotID,
				AssignedSessionID: &target.SessionID,
			},
		},
		{
			Entity:   "swarm_dispatch",
			Action:   dal.ChangeActionCreated,
			EntityID: newDispID,
			Scope:    scope,
			Patch:    swarmDispatchPatch{TaskID: task.ID, Attempt: nextAttempt, Status: string(SwarmDispatchRunning)},
		},
		{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: msgID,
			Scope:    scope,
			Patch:    botMessageOutboxPatch{Kind: string(BotMessageKindHandoff), Status: string(BotMessageStatusPending)},
		},
	}
}
