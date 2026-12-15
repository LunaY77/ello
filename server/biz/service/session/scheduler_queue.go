package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListQueue returns pending (queued/steering) queue items for sessionID in order.
func (s *RunScheduler) ListQueue(ctx context.Context, sessionID string) ([]*model.RunQueueItem, error) {
	if _, err := s.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}
	rq := s.db.ReaderQuery.RunQueueItem
	rows, err := rq.WithContext(ctx).
		Where(
			rq.SessionID.Eq(sessionID),
			rq.Status.In(string(QueueStatusQueued), string(QueueStatusSteering)),
		).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list queue for session %q: %w", sessionID, err)
	}
	return rows, nil
}

// UpdateQueueItem updates a queued item's content and/or delivery mode.
func (s *RunScheduler) UpdateQueueItem(
	ctx context.Context,
	sessionID, queueItemID string,
	item *RunInputItem,
	deliveryMode *DeliveryMode,
) (*model.RunQueueItem, error) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	existing, err := s.requireQueueItem(ctx, sessionID, queueItemID)
	if err != nil {
		return nil, err
	}
	if existing.Status != string(QueueStatusQueued) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Queue item %q in status %q cannot be modified.", queueItemID, existing.Status),
		)
	}

	updates := map[string]any{"updated_at": s.db.NowISO()}
	if deliveryMode != nil {
		if err := validateStoredQueueDeliveryMode(*deliveryMode); err != nil {
			return nil, err
		}
		updates["delivery_mode"] = string(*deliveryMode)
	}
	if item != nil {
		raw, mErr := json.Marshal(item)
		if mErr != nil {
			return nil, fmt.Errorf("marshal updated queue item: %w", mErr)
		}
		updates["payload_json"] = string(raw)
	}

	updated, err := s.applyQueueItemUpdates(ctx, sessRow, queueItemID, updates, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}
	s.publishQueueUpdated(sessRow, updated)
	return updated, nil
}

// DeleteQueueItem cancels a queued or steering queue item.
func (s *RunScheduler) DeleteQueueItem(ctx context.Context, sessionID, queueItemID string) (*model.RunQueueItem, error) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	existing, err := s.requireQueueItem(ctx, sessionID, queueItemID)
	if err != nil {
		return nil, err
	}
	if existing.Status != string(QueueStatusQueued) && existing.Status != string(QueueStatusSteering) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Queue item %q in status %q cannot be cancelled.", queueItemID, existing.Status),
		)
	}
	cancelled, err := s.applyQueueItemUpdates(ctx, sessRow, queueItemID, map[string]any{
		"status":     string(QueueStatusCancelled),
		"updated_at": s.db.NowISO(),
	}, dal.ChangeActionDeleted)
	if err != nil {
		return nil, err
	}
	s.publishQueueUpdated(sessRow, cancelled)
	return cancelled, nil
}

// PromoteQueueItem moves queueItemID to the front of the queue and either
// steers the live run (if supported) or immediately starts a run when idle.
func (s *RunScheduler) PromoteQueueItem(ctx context.Context, sessionID, queueItemID string) (*model.RunQueueItem, error) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	existing, err := s.requireQueueItem(ctx, sessionID, queueItemID)
	if err != nil {
		return nil, err
	}
	if existing.Status != string(QueueStatusQueued) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Queue item %q in status %q cannot be promoted.", queueItemID, existing.Status),
		)
	}
	promoted, err := s.promoteQueueItemRow(ctx, sessRow, queueItemID)
	if err != nil {
		return nil, err
	}
	inputItem := deserializeQueueInput(promoted)

	s.activeMu.Lock()
	active := s.activeBySession[sessionID]
	s.activeMu.Unlock()
	if active != nil {
		if s.runner != nil && s.runner.Capabilities(active.harnessID).LiveSteer {
			return s.tryLiveSteerLocked(ctx, sessRow, active, promoted, inputItem)
		}
		s.publishQueueUpdated(sessRow, promoted)
		return promoted, nil
	}

	consumed, runID, err := s.consumeQueuedItemLocked(ctx, sessRow, promoted)
	if err != nil {
		return nil, err
	}
	if err := s.spawnManagedRunLocked(ctx, sessRow, []RunInputItem{inputItem}, promoted.TriggerKind, promoted.Priority, runID, promoted.DispatchID); err != nil {
		return nil, err
	}
	return consumed, nil
}

// CancelPendingQueueLocked cancels all pending queue items for sessionID while
// the caller already holds SessionLock(sessionID).
func (s *RunScheduler) CancelPendingQueueLocked(ctx context.Context, sessionID string) ([]*model.RunQueueItem, error) {
	now := s.db.NowISO()
	var cancelled []*model.RunQueueItem
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rq := tx.RunQueueItem
		rows, err := rq.WithContext(ctx).
			Where(
				rq.SessionID.Eq(sessionID),
				rq.Status.In(string(QueueStatusQueued), string(QueueStatusSteering)),
			).
			Find()
		if err != nil {
			return nil, fmt.Errorf("list pending queue for cancel: %w", err)
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, row := range rows {
			if _, uErr := rq.WithContext(ctx).Where(rq.ID.Eq(row.ID)).Updates(map[string]any{
				"status":     string(QueueStatusCancelled),
				"updated_at": now,
			}); uErr != nil {
				return nil, fmt.Errorf("cancel queue item %q: %w", row.ID, uErr)
			}
			row.Status = string(QueueStatusCancelled)
			row.UpdatedAt = now
			cancelled = append(cancelled, row)
			events = append(events, dal.OutboxEvent{
				Entity:   "run_queue",
				Action:   dal.ChangeActionDeleted,
				EntityID: row.ID,
				Scope:    map[string]any{"session_id": sessionID},
				Patch:    map[string]any{"status": string(QueueStatusCancelled)},
			})
		}
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	if len(cancelled) > 0 {
		if sessRow, sErr := s.requireSession(ctx, sessionID); sErr == nil {
			for _, row := range cancelled {
				s.publishQueueUpdated(sessRow, row)
			}
		}
	}
	return cancelled, nil
}

func (s *RunScheduler) handleMidRunSubmissionLocked(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	item RunInputItem,
	deliveryMode DeliveryMode,
	triggerKind string,
	priority int64,
	dispatchID *string,
) (RunSubmissionResult, error) {
	if deliveryMode == DeliveryInterrupt {
		queued, err := s.enqueueItem(ctx, sessRow, item, DeliverySteer, QueueStatusQueued, triggerKind, priority, dispatchID)
		if err != nil {
			return RunSubmissionResult{}, err
		}
		promoted, err := s.promoteQueueItemRow(ctx, sessRow, queued.ID)
		if err != nil {
			return RunSubmissionResult{}, err
		}
		s.publishQueueUpdated(sessRow, promoted)
		active.mu.Lock()
		active.drainQueueOnExit = true
		active.mu.Unlock()
		s.cancelActiveRun(ctx, active)
		runID := active.runID
		return RunSubmissionResult{
			Disposition:  DispositionInterrupting,
			SessionID:    sessRow.ID,
			RunID:        &runID,
			QueueItemID:  &promoted.ID,
			DeliveryMode: DeliveryInterrupt,
		}, nil
	}

	allowSteer := dispatchID == nil || (active.dispatchID != nil && *dispatchID == *active.dispatchID)
	if allowSteer && s.shouldTrySteer(ctx, active.harnessID, deliveryMode) {
		queued, err := s.enqueueItem(ctx, sessRow, item, DeliverySteer, QueueStatusSteering, triggerKind, priority, dispatchID)
		if err != nil {
			return RunSubmissionResult{}, err
		}
		updated, err := s.tryLiveSteerLocked(ctx, sessRow, active, queued, item)
		if err != nil {
			return RunSubmissionResult{}, err
		}
		disp := DispositionQueued
		resMode := DeliveryQueue
		if updated.Status == string(QueueStatusInjected) {
			disp = DispositionSteered
			resMode = DeliverySteer
		}
		runID := active.runID
		return RunSubmissionResult{
			Disposition:  disp,
			SessionID:    sessRow.ID,
			RunID:        &runID,
			QueueItemID:  &updated.ID,
			DeliveryMode: resMode,
		}, nil
	}

	storedMode := DeliveryAuto
	if deliveryMode == DeliveryQueue {
		storedMode = DeliveryQueue
	}
	queued, err := s.enqueueItem(ctx, sessRow, item, storedMode, QueueStatusQueued, triggerKind, priority, dispatchID)
	if err != nil {
		return RunSubmissionResult{}, err
	}
	s.publishQueueUpdated(sessRow, queued)
	runID := active.runID
	return RunSubmissionResult{
		Disposition:  DispositionQueued,
		SessionID:    sessRow.ID,
		RunID:        &runID,
		QueueItemID:  &queued.ID,
		DeliveryMode: DeliveryQueue,
	}, nil
}

func (s *RunScheduler) tryLiveSteerLocked(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	qRow *model.RunQueueItem,
	item RunInputItem,
) (*model.RunQueueItem, error) {
	active.mu.Lock()
	handle := active.handle
	cancelled := active.cancelRequested
	active.mu.Unlock()

	injected := false
	if handle != nil && !cancelled {
		ok, err := handle.Steer(ctx, item)
		if err == nil && ok {
			injected = true
		}
	}
	nextStatus := QueueStatusQueued
	if injected {
		nextStatus = QueueStatusInjected
	}
	updated, err := s.applyQueueItemUpdates(ctx, sessRow, qRow.ID, map[string]any{
		"status":     string(nextStatus),
		"updated_at": s.db.NowISO(),
	}, dal.ChangeActionStateChanged)
	if err != nil {
		return nil, err
	}
	if injected {
		rid := active.runID
		_, _ = s.appendUserTurnNode(ctx, sessRow, item, &rid)
	}
	s.publishQueueUpdated(sessRow, updated)
	return updated, nil
}

func (s *RunScheduler) shouldTrySteer(ctx context.Context, harnessID HarnessID, mode DeliveryMode) bool {
	if mode == DeliveryQueue || s.runner == nil {
		return false
	}
	caps := s.runner.Capabilities(harnessID)
	if mode == DeliverySteer {
		return caps.LiveSteer
	}
	row, err := s.db.Settings().Get(ctx, settingFollowUpBehavior)
	if err != nil || row == nil {
		return false
	}
	var behavior string
	if json.Unmarshal([]byte(row.ValueJSON), &behavior) == nil {
		return strings.EqualFold(strings.TrimSpace(behavior), "steer") && caps.LiveSteer
	}
	return false
}

func (s *RunScheduler) spawnManagedRunLocked(
	ctx context.Context,
	sessRow *model.Session,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
) error {
	return s.spawnManagedRunWithHandoffLocked(ctx, sessRow, inputs, triggerKind, priority, runID, dispatchID, "")
}

func (s *RunScheduler) spawnManagedRunWithHandoffLocked(
	ctx context.Context,
	sessRow *model.Session,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
	handoffContext string,
) error {
	freshSess, switchHandoff, err := s.applyPendingHarnessSwitch(ctx, sessRow, runID)
	if err != nil {
		return err
	}
	sessRow = freshSess
	mergedHandoff := joinNonEmpty("\n\n", switchHandoff, handoffContext)

	now := s.db.NowISO()
	runRow := &model.Run{
		ID:          runID,
		SessionID:   sessRow.ID,
		BotID:       sessRow.BotID,
		HarnessID:   sessRow.HarnessID,
		Status:      string(RunStatusQueued),
		TriggerKind: triggerKind,
		Priority:    priority,
		CreatedAt:   now,
		DispatchID:  cloneStringPtr(dispatchID),
	}
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Run.WithContext(ctx).Create(runRow); cErr != nil {
			return nil, fmt.Errorf("insert run %q: %w", runID, cErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionCreated,
			EntityID: runID,
			Scope:    map[string]any{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": runID},
			Patch:    map[string]any{"status": string(RunStatusQueued)},
		}}, nil
	})
	if err != nil {
		return err
	}

	harnessID := NormalizeHarnessID(sessRow.HarnessID)
	s.publishRunState(sessRow.ID, harnessID, runID, RunStatusQueued)

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	active := &activeRunState{
		runID:            runID,
		sessionID:        sessRow.ID,
		botID:            sessRow.BotID,
		harnessID:        harnessID,
		dispatchID:       cloneStringPtr(dispatchID),
		cancelFunc:       cancel,
		drainQueueOnExit: true,
		done:             make(chan struct{}),
	}
	s.activeMu.Lock()
	s.activeBySession[sessRow.ID] = active
	s.activeByRun[runID] = active
	s.activeMu.Unlock()

	sessCopy := *sessRow
	gopool.CtxGo(runCtx, func() {
		s.executeRun(runCtx, &sessCopy, active, inputs, triggerKind, priority, mergedHandoff)
	})
	return nil
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, sep)
}

func (s *RunScheduler) applyPendingHarnessSwitch(
	ctx context.Context,
	sessRow *model.Session,
	currentRunID string,
) (*model.Session, string, error) {
	live, err := s.requireSession(ctx, sessRow.ID)
	if err != nil {
		return sessRow, "", err
	}
	if live.PendingHarnessSwitch == nil || strings.TrimSpace(*live.PendingHarnessSwitch) == "" {
		return live, "", nil
	}
	prevHarness := live.HarnessID
	targetHarness := strings.TrimSpace(*live.PendingHarnessSwitch)
	if targetHarness == prevHarness {
		updated, cErr := s.clearNoopPendingSwitch(ctx, live)
		return updated, "", cErr
	}

	preNodes, preRecs := s.loadPreTurnActiveRecords(ctx, live.ID, currentRunID)
	headNodeID := live.ActiveHeadNodeID
	if len(preNodes) > 0 {
		nid := preNodes[len(preNodes)-1].NodeID
		headNodeID = &nid
	}
	targetRef, handoffMD, syncMode := s.buildHarnessSwitchPlan(ctx, live, prevHarness, targetHarness, preNodes, preRecs, headNodeID)

	updated, err := s.commitPendingHarnessSwitchTx(ctx, live.ID, prevHarness, targetHarness, targetRef, headNodeID)
	if err != nil {
		return live, "", err
	}
	if s.journal != nil {
		_, _ = s.journal.AppendNotice(ctx, live.ID, "harness.epoch",
			fmt.Sprintf("Switched harness from %s to %s for new turn.", prevHarness, targetHarness),
			map[string]any{
				"from_harness":      prevHarness,
				"to_harness":        targetHarness,
				"sync_mode":         syncMode,
				"reused_native_ref": targetRef != nil,
			}, nil)
	}
	return updated, handoffMD, nil
}

func (s *RunScheduler) clearNoopPendingSwitch(ctx context.Context, live *model.Session) (*model.Session, error) {
	now := s.db.NowISO()
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cur, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).First()
		if lErr != nil {
			return nil, lErr
		}
		newRev := cur.Revision + 1
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).Updates(map[string]any{
			"pending_harness_switch": nil,
			"revision":               newRev,
			"updated_at":             now,
		}); uErr != nil {
			return nil, uErr
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: cur.ID,
			Scope:    map[string]any{"bot_id": cur.BotID, "session_id": cur.ID},
			Revision: &newRev,
			Patch:    map[string]any{"pending_harness_switch": nil},
		}}, nil
	})
	if err != nil {
		return live, err
	}
	return s.requireSession(ctx, live.ID)
}

func (s *RunScheduler) loadPreTurnActiveRecords(
	ctx context.Context,
	sessionID string,
	currentRunID string,
) ([]*model.SessionNode, []*journal.Record) {
	if s.journal == nil {
		return nil, nil
	}
	nodes, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil || len(nodes) == 0 {
		return nil, nil
	}
	end := len(nodes)
	for end > 0 && currentRunID != "" && nodes[end-1].RunID != nil && *nodes[end-1].RunID == currentRunID {
		end--
	}
	if end < len(recs) {
		return nodes[:end], recs[:end]
	}
	return nodes[:end], recs
}

func (s *RunScheduler) buildHarnessSwitchPlan(
	ctx context.Context,
	live *model.Session,
	prevHarness, targetHarness string,
	preNodes []*model.SessionNode,
	preRecs []*journal.Record,
	headNodeID *string,
) (nativeRef *string, handoffMD string, syncMode string) {
	sht := s.db.ReaderQuery.SessionHarnessThread
	targetThread, err := sht.WithContext(ctx).
		Where(sht.SessionID.Eq(live.ID), sht.HarnessID.Eq(targetHarness)).
		First()
	if err == nil && targetThread != nil && strings.TrimSpace(targetThread.NativeRef) != "" && targetThread.SyncedUpToNodeID != nil {
		anchor := *targetThread.SyncedUpToNodeID
		for i, n := range preNodes {
			if n.NodeID == anchor {
				deltaRecs := []*journal.Record{}
				if i+1 < len(preRecs) {
					deltaRecs = preRecs[i+1:]
				}
				ref := strings.TrimSpace(targetThread.NativeRef)
				md := CompileHandoffPack(HandoffPackInput{
					Strategy:        HandoffRecentTurns,
					SourceSessionID: live.ID,
					ForkedAtNodeID:  headNodeID,
					Note:            fmt.Sprintf("Harness switched from %s to %s (delta sync).", prevHarness, targetHarness),
					Records:         deltaRecs,
				})
				return &ref, md, "delta"
			}
		}
	}
	md := CompileHandoffPack(HandoffPackInput{
		Strategy:        HandoffRecentTurns,
		SourceSessionID: live.ID,
		ForkedAtNodeID:  headNodeID,
		Note:            fmt.Sprintf("Harness switched from %s to %s.", prevHarness, targetHarness),
		Records:         preRecs,
	})
	return nil, md, "full_new"
}

func (s *RunScheduler) commitPendingHarnessSwitchTx(
	ctx context.Context,
	sessionID, prevHarness, targetHarness string,
	targetRef, headNodeID *string,
) (*model.Session, error) {
	now := s.db.NowISO()
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, lErr
		}
		if live.PendingHarnessSwitch == nil || strings.TrimSpace(*live.PendingHarnessSwitch) != targetHarness {
			return nil, nil
		}
		if live.HarnessRef != nil && strings.TrimSpace(*live.HarnessRef) != "" && live.HarnessRefStale == 0 {
			if uErr := upsertSessionHarnessThreadTx(ctx, tx, live.ID, prevHarness, strings.TrimSpace(*live.HarnessRef), headNodeID, now); uErr != nil {
				return nil, uErr
			}
		}
		newRev := live.Revision + 1
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).Updates(map[string]any{
			"harness_id":             targetHarness,
			"harness_ref":            targetRef,
			"harness_ref_stale":      int64(0),
			"pending_harness_switch": nil,
			"revision":               newRev,
			"updated_at":             now,
		}); uErr != nil {
			return nil, fmt.Errorf("commit harness switch for session %q: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: live.ID,
			Scope:    map[string]any{"bot_id": live.BotID, "session_id": live.ID},
			Revision: &newRev,
			Patch: map[string]any{
				"harness_id":             targetHarness,
				"harness_ref":            targetRef,
				"pending_harness_switch": nil,
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.requireSession(ctx, sessionID)
}

func upsertSessionHarnessThreadTx(
	ctx context.Context,
	tx *query.Query,
	sessionID, harnessID, nativeRef string,
	syncedUpTo *string,
	now string,
) error {
	sht := tx.SessionHarnessThread
	existing, err := sht.WithContext(ctx).
		Where(sht.SessionID.Eq(sessionID), sht.HarnessID.Eq(harnessID)).
		First()
	if err == nil && existing != nil {
		_, uErr := sht.WithContext(ctx).
			Where(sht.SessionID.Eq(sessionID), sht.HarnessID.Eq(harnessID)).
			Updates(map[string]any{
				"native_ref":          nativeRef,
				"synced_up_to_node_id": syncedUpTo,
				"updated_at":          now,
			})
		return uErr
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return sht.WithContext(ctx).Create(&model.SessionHarnessThread{
		SessionID:        sessionID,
		HarnessID:        harnessID,
		NativeRef:        nativeRef,
		SyncedUpToNodeID: cloneStringPtr(syncedUpTo),
		UpdatedAt:        now,
	})
}

func (s *RunScheduler) executeRun(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	handoffMarkdown string,
) {
	defer s.finalizeActiveRun(ctx, active)

	persistCtx := context.WithoutCancel(ctx)
	permit, err := s.gate.Acquire(ctx, active.runID, active.botID, active.harnessID, priority, IsBackgroundTrigger(triggerKind))
	if err != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}
	defer s.gate.Release(permit)

	if _, staggerErr := s.gate.ApplyLaunchStagger(ctx, active.harnessID); staggerErr != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}

	if _, uErr := s.updateRunStatus(ctx, active.runID, sessRow.ID, sessRow.BotID, RunStatusRunning, nil, nil); uErr != nil {
		s.logger.WarnContext(ctx, "failed to mark run running", "run_id", active.runID, "error", uErr)
	}
	s.publishRunState(sessRow.ID, active.harnessID, active.runID, RunStatusRunning)

	outcome := s.invokeRunner(ctx, sessRow, active, inputs, handoffMarkdown)
	s.persistTerminalOutcome(persistCtx, sessRow, active, outcome)
}

func (s *RunScheduler) invokeRunner(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	handoffMarkdown string,
) RunOutcome {
	if s.runner == nil {
		return RunOutcome{
			Status:        RunStatusCompleted,
			AssistantText: "",
		}
	}
	req := s.buildRunExecRequest(ctx, sessRow, active, inputs, handoffMarkdown)
	handle, err := s.runner.StartRun(ctx, req)
	if err != nil {
		if ctx.Err() != nil {
			return RunOutcome{Status: RunStatusCancelled}
		}
		msg := err.Error()
		code := "HARNESS_PROCESS_ERROR"
		return RunOutcome{Status: RunStatusFailed, ErrorCode: &code, ErrorMessage: &msg}
	}

	active.mu.Lock()
	active.handle = handle
	cancelled := active.cancelRequested
	active.mu.Unlock()
	if cancelled {
		_ = handle.Cancel(context.WithoutCancel(ctx))
	}
	if pid := handle.PID(); pid > 0 {
		s.recordRunPID(ctx, active.runID, int64(pid))
	}

	outcome, waitErr := handle.Wait(ctx)
	if waitErr != nil {
		if ctx.Err() != nil {
			return RunOutcome{Status: RunStatusCancelled}
		}
		msg := waitErr.Error()
		code := "HARNESS_PROCESS_ERROR"
		return RunOutcome{Status: RunStatusFailed, ErrorCode: &code, ErrorMessage: &msg}
	}
	if outcome.Status == "" {
		outcome.Status = RunStatusCompleted
	}
	return outcome
}

func (s *RunScheduler) buildRunExecRequest(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	handoffMarkdown string,
) RunExecRequest {
	var botRow *model.Bot
	if b, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(sessRow.BotID)).First(); err == nil {
		botRow = b
	}
	eff := resolveEffectiveConfig(sessRow, botRow)
	modelName := ""
	if eff.Model != nil {
		modelName = *eff.Model
	}
	cwd := ""
	if sessRow.WorktreeID != nil {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil {
			cwd = wt.Path
		}
	}
	var harnessRef *string
	if sessRow.HarnessRefStale == 0 {
		harnessRef = cloneStringPtr(sessRow.HarnessRef)
	}
	return RunExecRequest{
		RunID:           active.runID,
		SessionID:       sessRow.ID,
		BotID:           sessRow.BotID,
		HarnessID:       active.harnessID,
		HarnessRef:      harnessRef,
		Model:           modelName,
		Effort:          eff.Effort,
		Fast:            eff.Fast,
		PermissionMode:  eff.PermissionMode,
		CWD:             cwd,
		HandoffMarkdown: handoffMarkdown,
		Inputs:          inputs,
		EventBus:        s.bus,
	}
}

func (s *RunScheduler) persistTerminalOutcome(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	outcome RunOutcome,
) {
	if outcome.AssistantText != "" && s.journal != nil {
		rid := active.runID
		_, _ = s.journal.AppendItem(ctx, AppendItemParams{
			SessionID:      sessRow.ID,
			Role:           "assistant",
			Content:        outcome.AssistantText,
			RunID:          &rid,
			HasFileChanges: outcome.HasFileChanges,
		})
	}
	now := s.db.NowISO()
	runUpdates := buildTerminalRunUpdates(outcome, now)
	sessUpdates := buildPostRunSessionUpdates(sessRow, outcome, now)

	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(active.runID)).Updates(runUpdates); err != nil {
			return nil, fmt.Errorf("persist terminal run %q: %w", active.runID, err)
		}
		if _, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).Updates(sessUpdates); err != nil {
			return nil, fmt.Errorf("update session after run %q: %w", active.runID, err)
		}
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: active.runID,
			Scope:    map[string]any{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": active.runID},
			Patch:    map[string]any{"status": string(outcome.Status)},
		}}, nil
	})

	if s.journal != nil {
		rid := active.runID
		_, _ = s.journal.AppendControlRecord(ctx, sessRow.ID, journal.KindRunEnded, &rid, map[string]any{
			"run_id": active.runID,
			"status": string(outcome.Status),
		})
	}
	s.publishRunState(sessRow.ID, active.harnessID, active.runID, outcome.Status)
}

func buildTerminalRunUpdates(outcome RunOutcome, now string) map[string]any {
	updates := map[string]any{
		"status":                string(outcome.Status),
		"ended_at":              now,
		"cost_usd_est":          outcome.CostUSDEst,
		"cache_savings_usd_est": outcome.CacheSavingsUSDEst,
	}
	if outcome.Usage != nil {
		if raw, err := json.Marshal(outcome.Usage); err == nil {
			updates["usage_json"] = string(raw)
		}
	}
	if outcome.ErrorCode != nil {
		updates["error_code"] = *outcome.ErrorCode
	}
	if outcome.ErrorMessage != nil {
		updates["error_message"] = *outcome.ErrorMessage
	}
	return updates
}

func buildPostRunSessionUpdates(sessRow *model.Session, outcome RunOutcome, now string) map[string]any {
	updates := map[string]any{"updated_at": now}
	if outcome.HarnessRef != nil && *outcome.HarnessRef != "" {
		updates["harness_ref"] = *outcome.HarnessRef
		updates["harness_ref_stale"] = int64(0)
	}
	if outcome.ContextTokens > 0 {
		updates["context_prev_tokens"] = sessRow.ContextTokens
		updates["context_tokens"] = outcome.ContextTokens
	}
	if outcome.ContextWindow > 0 {
		updates["context_window"] = outcome.ContextWindow
	}
	if outcome.ContextBreakdown != nil {
		if raw, err := json.Marshal(outcome.ContextBreakdown); err == nil {
			updates["context_breakdown_json"] = string(raw)
		}
	}
	if outcome.LastSuggestion != nil {
		updates["last_suggestion"] = *outcome.LastSuggestion
	}
	return updates
}

func (s *RunScheduler) finalizeActiveRun(ctx context.Context, active *activeRunState) {
	s.activeMu.Lock()
	if s.activeBySession[active.sessionID] == active {
		delete(s.activeBySession, active.sessionID)
	}
	if s.activeByRun[active.runID] == active {
		delete(s.activeByRun, active.runID)
	}
	s.activeMu.Unlock()

	active.mu.Lock()
	shouldDrain := active.drainQueueOnExit
	cancelFn := active.cancelFunc
	active.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	close(active.done)

	if shouldDrain {
		s.scheduleQueueDrain(ctx, active.sessionID)
	}
}

func (s *RunScheduler) drainNextQueuedItem(ctx context.Context, sessionID string) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	s.activeMu.Lock()
	busy := s.activeBySession[sessionID] != nil
	s.activeMu.Unlock()
	if busy {
		return
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return
	}
	rq := s.db.ReaderQuery.RunQueueItem
	rows, err := rq.WithContext(ctx).
		Where(rq.SessionID.Eq(sessionID), rq.Status.Eq(string(QueueStatusQueued))).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if err != nil {
		return
	}
	now := s.db.NowISO()
	var nextRow *model.RunQueueItem
	for _, row := range rows {
		if row.NotBeforeAt == nil || *row.NotBeforeAt <= now {
			nextRow = row
			break
		}
	}
	if nextRow == nil {
		return
	}
	consumed, runID, err := s.consumeQueuedItemLocked(ctx, sessRow, nextRow)
	if err != nil {
		return
	}
	nextInput := deserializeQueueInput(consumed)
	_ = s.spawnManagedRunLocked(ctx, sessRow, []RunInputItem{nextInput}, consumed.TriggerKind, consumed.Priority, runID, consumed.DispatchID)
}

func (s *RunScheduler) consumeQueuedItemLocked(
	ctx context.Context,
	sessRow *model.Session,
	qRow *model.RunQueueItem,
) (*model.RunQueueItem, string, error) {
	consumed, err := s.applyQueueItemUpdates(ctx, sessRow, qRow.ID, map[string]any{
		"status":     string(QueueStatusConsumed),
		"updated_at": s.db.NowISO(),
	}, dal.ChangeActionStateChanged)
	if err != nil {
		return nil, "", err
	}
	s.publishQueueUpdated(sessRow, consumed)
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	nextInput := deserializeQueueInput(consumed)
	if _, err := s.appendUserTurnNode(ctx, sessRow, nextInput, &runID); err != nil {
		return nil, "", err
	}
	return consumed, runID, nil
}

func (s *RunScheduler) appendUserTurnNode(
	ctx context.Context,
	sessRow *model.Session,
	item RunInputItem,
	runID *string,
) (*model.SessionNode, error) {
	var checkpointRef *string
	if sessRow.WorktreeID != nil && s.gitCheckpoint != nil {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil {
			if ref, cErr := s.gitCheckpoint.CreateCheckpoint(ctx, wt.Path, fmt.Sprintf("turn:%s:%s", sessRow.ID, item.InputID)); cErr == nil && ref != "" {
				checkpointRef = &ref
			}
		}
	}
	var content any = item.Text
	if len(item.Parts) > 0 {
		content = item.Parts
	}
	meta := map[string]any{}
	if len(item.Segments) > 0 {
		meta["segments"] = item.Segments
	}
	if len(item.Parts) > 0 {
		meta["parts"] = item.Parts
	}
	hasImages := false
	for _, p := range item.Parts {
		if t, _ := p["type"].(string); t == "input_image" {
			hasImages = true
			break
		}
	}
	var srcKind *string
	if item.SourceKind != "" {
		sk := item.SourceKind
		srcKind = &sk
	}
	inpID := item.InputID
	return s.journal.AppendItem(ctx, AppendItemParams{
		SessionID:         sessRow.ID,
		Role:              "user",
		Content:           content,
		Metadata:          meta,
		ReplyToNodeID:     item.ReplyToNodeID,
		RunID:             runID,
		InputID:           &inpID,
		SourceKind:        srcKind,
		SourceConnectorID: item.SourceConnectorID,
		GitCheckpointRef:  checkpointRef,
		HasImages:         hasImages,
	})
}

func (s *RunScheduler) enqueueItem(
	ctx context.Context,
	sessRow *model.Session,
	item RunInputItem,
	deliveryMode DeliveryMode,
	status QueueItemStatus,
	triggerKind string,
	priority int64,
	dispatchID *string,
) (*model.RunQueueItem, error) {
	rawPayload, err := json.Marshal(item)
	if err != nil {
		return nil, fmt.Errorf("marshal run_queue_item payload: %w", err)
	}
	now := s.db.NowISO()
	qid := constants.MustNewPrefixedID(constants.PrefixRunQueue)
	var created *model.RunQueueItem
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rq := tx.RunQueueItem
		var nextPos int64 = 1
		last, lErr := rq.WithContext(ctx).
			Where(rq.SessionID.Eq(sessRow.ID)).
			Order(rq.Position.Desc()).
			First()
		if lErr == nil && last != nil {
			nextPos = last.Position + 1
		}
		row := &model.RunQueueItem{
			ID:           qid,
			SessionID:    sessRow.ID,
			DeliveryMode: string(deliveryMode),
			Status:       string(status),
			InputID:      item.InputID,
			PayloadJSON:  string(rawPayload),
			Position:     nextPos,
			CreatedAt:    now,
			UpdatedAt:    now,
			TriggerKind:  triggerKind,
			Priority:     priority,
			DispatchID:   cloneStringPtr(dispatchID),
		}
		if cErr := rq.WithContext(ctx).Create(row); cErr != nil {
			return nil, fmt.Errorf("insert run_queue_item %q: %w", qid, cErr)
		}
		created = row
		return []dal.OutboxEvent{{
			Entity:   "run_queue",
			Action:   dal.ChangeActionCreated,
			EntityID: qid,
			Scope:    map[string]any{"session_id": sessRow.ID},
			Patch:    map[string]any{"status": string(status), "position": nextPos},
		}}, nil
	})
	return created, err
}

func (s *RunScheduler) promoteQueueItemRow(ctx context.Context, sessRow *model.Session, queueItemID string) (*model.RunQueueItem, error) {
	now := s.db.NowISO()
	var promoted *model.RunQueueItem
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rq := tx.RunQueueItem
		first, fErr := rq.WithContext(ctx).
			Where(rq.SessionID.Eq(sessRow.ID), rq.Status.In(string(QueueStatusQueued), string(QueueStatusSteering))).
			Order(rq.Position.Asc()).
			First()
		var newPos int64
		if fErr == nil && first != nil {
			newPos = first.Position - 1
		}
		if _, uErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).Updates(map[string]any{
			"position":   newPos,
			"updated_at": now,
		}); uErr != nil {
			return nil, fmt.Errorf("promote queue item %q: %w", queueItemID, uErr)
		}
		row, gErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).First()
		if gErr != nil {
			return nil, fmt.Errorf("reload promoted queue item %q: %w", queueItemID, gErr)
		}
		promoted = row
		return []dal.OutboxEvent{{
			Entity:   "run_queue",
			Action:   dal.ChangeActionUpdated,
			EntityID: queueItemID,
			Scope:    map[string]any{"session_id": sessRow.ID},
			Patch:    map[string]any{"position": newPos},
		}}, nil
	})
	return promoted, err
}

func (s *RunScheduler) applyQueueItemUpdates(
	ctx context.Context,
	sessRow *model.Session,
	queueItemID string,
	updates map[string]any,
	action string,
) (*model.RunQueueItem, error) {
	var updated *model.RunQueueItem
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rq := tx.RunQueueItem
		if _, uErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).Updates(updates); uErr != nil {
			return nil, fmt.Errorf("update run_queue_item %q: %w", queueItemID, uErr)
		}
		row, gErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).First()
		if gErr != nil {
			return nil, fmt.Errorf("reload run_queue_item %q: %w", queueItemID, gErr)
		}
		updated = row
		return []dal.OutboxEvent{{
			Entity:   "run_queue",
			Action:   action,
			EntityID: queueItemID,
			Scope:    map[string]any{"session_id": sessRow.ID},
			Patch:    updates,
		}}, nil
	})
	return updated, err
}

func (s *RunScheduler) updateRunStatus(
	ctx context.Context,
	runID, sessionID, botID string,
	status RunStatus,
	errCode, errMsg *string,
) (*model.Run, error) {
	now := s.db.NowISO()
	var updated *model.Run
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		updates := map[string]any{"status": string(status)}
		if status == RunStatusRunning {
			updates["started_at"] = now
		}
		if status == RunStatusCompleted || status == RunStatusFailed || status == RunStatusCancelled || status == RunStatusInterrupted {
			updates["ended_at"] = now
		}
		if errCode != nil {
			updates["error_code"] = *errCode
		}
		if errMsg != nil {
			updates["error_message"] = *errMsg
		}
		if _, uErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(runID)).Updates(updates); uErr != nil {
			return nil, fmt.Errorf("update run %q status to %q: %w", runID, status, uErr)
		}
		row, gErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(runID)).First()
		if gErr != nil {
			return nil, fmt.Errorf("reload run %q: %w", runID, gErr)
		}
		updated = row
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionStateChanged,
			EntityID: runID,
			Scope:    map[string]any{"bot_id": botID, "session_id": sessionID, "run_id": runID},
			Patch:    map[string]any{"status": string(status)},
		}}, nil
	})
	return updated, err
}

func (s *RunScheduler) recordRunPID(ctx context.Context, runID string, pid int64) {
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(runID)).Update(tx.Run.HarnessPID, pid)
		return nil, err
	})
}

func (s *RunScheduler) requireQueueItem(ctx context.Context, sessionID, queueItemID string) (*model.RunQueueItem, error) {
	rq := s.db.ReaderQuery.RunQueueItem
	row, err := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Queue item %q not found.", queueItemID))
		}
		return nil, fmt.Errorf("load queue item %q: %w", queueItemID, err)
	}
	if row.SessionID != sessionID {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Queue item %q not found in session %q.", queueItemID, sessionID))
	}
	return row, nil
}

func (s *RunScheduler) publishQueueUpdated(sessRow *model.Session, item *model.RunQueueItem) {
	if s.bus == nil || s.bus.IsClosed() || item == nil {
		return
	}
	_, _ = s.bus.Publish(sessRow.ID, EventQueueUpdated, NormalizeHarnessID(sessRow.HarnessID), nil, map[string]any{
		"queue_item_id": item.ID,
		"status":        item.Status,
		"delivery_mode": item.DeliveryMode,
		"position":      item.Position,
	})
}

func validateStoredQueueDeliveryMode(m DeliveryMode) error {
	switch m {
	case DeliveryAuto, DeliverySteer, DeliveryQueue:
		return nil
	default:
		return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid queue delivery_mode %q.", m))
	}
}

func deserializeQueueInput(row *model.RunQueueItem) RunInputItem {
	var parsed RunInputItem
	if err := json.Unmarshal([]byte(row.PayloadJSON), &parsed); err != nil {
		return RunInputItem{
			InputID:    row.InputID,
			Text:       row.PayloadJSON,
			SourceKind: "app",
		}
	}
	if parsed.InputID == "" {
		parsed.InputID = row.InputID
	}
	if parsed.SourceKind == "" {
		parsed.SourceKind = "app"
	}
	return parsed
}

// FormatQueueItemResponse converts a persisted RunQueueItem row into its API response.
func FormatQueueItemResponse(row *model.RunQueueItem) QueueItemResponse {
	parsed := deserializeQueueInput(row)
	parts := parsed.Parts
	if parts == nil {
		parts = []map[string]any{}
	}
	segs := parsed.Segments
	if segs == nil {
		segs = []map[string]any{}
	}
	return QueueItemResponse{
		ID:           row.ID,
		SessionID:    row.SessionID,
		DeliveryMode: DeliveryMode(row.DeliveryMode),
		Status:       QueueItemStatus(row.Status),
		InputID:      row.InputID,
		SourceKind:   parsed.SourceKind,
		Text:         parsed.Text,
		Parts:        parts,
		Segments:     segs,
		Position:     row.Position,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}
