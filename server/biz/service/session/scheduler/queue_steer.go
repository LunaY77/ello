package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type queueItemUpdateSpec struct {
	deliveryMode *string
	payloadJSON  *string
	status       *string
	updatedAt    string
}

// --- Queue CRUD & promotion ---

// ListQueue returns pending (queued/steering) queue items for sessionID in the
// exact effective execution order used by drainNextQueuedItem (explicitly
// promoted items with position <= 0 first, then higher scheduling priority,
// then FIFO position).
func (s *RunScheduler) ListQueue(ctx context.Context, sessionID string) ([]*model.RunQueueItem, error) {
	if _, err := s.RequireSession(ctx, sessionID); err != nil {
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
	slices.SortStableFunc(rows, compareQueueItems)
	return rows, nil
}

// UpdateQueueItem updates a queued item's content and/or delivery mode.
func (s *RunScheduler) UpdateQueueItem(
	ctx context.Context,
	sessionID, queueItemID string,
	item *RunInputItem,
	deliveryMode *DeliveryMode,
) (*model.RunQueueItem, error) {
	unlock := s.LockSession(sessionID)
	defer unlock()

	sessRow, err := s.RequireSession(ctx, sessionID)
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

	spec := queueItemUpdateSpec{updatedAt: s.db.NowISO()}
	if deliveryMode != nil {
		if err := validateStoredQueueDeliveryMode(*deliveryMode); err != nil {
			return nil, err
		}
		dm := string(*deliveryMode)
		spec.deliveryMode = &dm
	}
	if item != nil {
		raw, mErr := json.Marshal(item)
		if mErr != nil {
			return nil, fmt.Errorf("marshal updated queue item: %w", mErr)
		}
		pj := string(raw)
		spec.payloadJSON = &pj
	}

	updated, err := s.applyQueueItemUpdates(ctx, sessRow, queueItemID, spec, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}
	s.publishQueueUpdated(sessRow, updated)
	return updated, nil
}

// DeleteQueueItem cancels a queued or steering queue item.
func (s *RunScheduler) DeleteQueueItem(ctx context.Context, sessionID, queueItemID string) (*model.RunQueueItem, error) {
	unlock := s.LockSession(sessionID)
	defer unlock()

	sessRow, err := s.RequireSession(ctx, sessionID)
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
	cancelledStatus := string(QueueStatusCancelled)
	cancelled, err := s.applyQueueItemUpdates(ctx, sessRow, queueItemID, queueItemUpdateSpec{
		status:    &cancelledStatus,
		updatedAt: s.db.NowISO(),
	}, dal.ChangeActionDeleted)
	if err != nil {
		return nil, err
	}
	s.forgetWarnedQueueItems([]string{queueItemID})
	s.publishQueueUpdated(sessRow, cancelled)
	return cancelled, nil
}

// PromoteOutcome describes the concrete scheduling outcome of promoting a queued item.
type PromoteOutcome string

// Canonical outcomes returned by PromoteQueueItemWithOptions.
const (
	PromoteOutcomeLiveSteered              PromoteOutcome = "live_steered"
	PromoteOutcomePromotedToFront          PromoteOutcome = "promoted_to_front"
	PromoteOutcomeInterruptedAndDispatched PromoteOutcome = "interrupted_and_dispatched"
	PromoteOutcomeDispatchedImmediately    PromoteOutcome = "dispatched_immediately"
)

// PromoteQueueOptions customizes PromoteQueueItemWithOptions behavior.
type PromoteQueueOptions struct {
	Interrupt bool
}

// PromoteQueueResult carries the updated RunQueueItem along with honest
// live-steer capability and active-run interruption metadata.
type PromoteQueueResult struct {
	Item                 *model.RunQueueItem
	Outcome              PromoteOutcome
	LiveSteerSupported   *bool
	ActiveRunInterrupted bool
}

// PromoteQueueItem moves queueItemID to the front of the queue and either
// steers the live run (if supported) or immediately starts a run when idle.
func (s *RunScheduler) PromoteQueueItem(ctx context.Context, sessionID, queueItemID string) (*model.RunQueueItem, error) {
	res, err := s.PromoteQueueItemWithOptions(ctx, sessionID, queueItemID, PromoteQueueOptions{})
	if err != nil {
		return nil, err
	}
	return res.Item, nil
}

// PromoteQueueItemWithOptions moves queueItemID to the front of the queue
// (`position = first - 1`) and dispatches it according to opts.Interrupt and
// the active harness's LiveSteer capability:
//   - Active run + opts.Interrupt == true: sets drainQueueOnExit=true and
//     cancels the active run so the scheduler immediately starts a fresh turn
//     for queueItemID (`promote_outcome = "interrupted_and_dispatched"`,
//     `active_run_interrupted = true`).
//   - Active run + opts.Interrupt == false: attempts live steering when
//     Capabilities.LiveSteer is true (`promote_outcome = "live_steered"`,
//     `live_steer_supported = true`); when LiveSteer is false or live steering
//     is unavailable, leaves the item promoted at the front for the next turn
//     (`promote_outcome = "promoted_to_front"`, `live_steer_supported = false`).
//   - Idle session: consumes and dispatches queueItemID immediately.
func (s *RunScheduler) PromoteQueueItemWithOptions(
	ctx context.Context,
	sessionID, queueItemID string,
	opts PromoteQueueOptions,
) (*PromoteQueueResult, error) {
	unlock := s.LockSession(sessionID)
	defer unlock()

	sessRow, err := s.RequireSession(ctx, sessionID)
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
		liveSteer := s.runner != nil && s.runner.Capabilities(active.harnessID).LiveSteer
		if opts.Interrupt {
			s.publishQueueUpdated(sessRow, promoted)
			active.mu.Lock()
			active.drainQueueOnExit = true
			active.mu.Unlock()
			if cErr := s.cancelActiveRun(ctx, active); cErr != nil {
				s.logger.WarnContext(ctx, "scheduler: promote interrupt cancel active run returned error",
					"session_id", sessionID, "run_id", active.runID, "err", cErr)
			}
			ls := liveSteer
			return &PromoteQueueResult{
				Item:                 promoted,
				Outcome:              PromoteOutcomeInterruptedAndDispatched,
				LiveSteerSupported:   &ls,
				ActiveRunInterrupted: true,
			}, nil
		}
		if liveSteer {
			updated, _, steerErr := s.tryLiveSteerLocked(ctx, sessRow, active, promoted, inputItem)
			if steerErr != nil {
				return nil, steerErr
			}
			if updated.Status == string(QueueStatusInjected) {
				supported := true
				return &PromoteQueueResult{
					Item:               updated,
					Outcome:            PromoteOutcomeLiveSteered,
					LiveSteerSupported: &supported,
				}, nil
			}
			supported := false
			return &PromoteQueueResult{
				Item:               updated,
				Outcome:            PromoteOutcomePromotedToFront,
				LiveSteerSupported: &supported,
			}, nil
		}
		s.publishQueueUpdated(sessRow, promoted)
		supported := false
		return &PromoteQueueResult{
			Item:               promoted,
			Outcome:            PromoteOutcomePromotedToFront,
			LiveSteerSupported: &supported,
		}, nil
	}

	consumed, consumedNode, runID, err := s.consumeQueuedItemLocked(ctx, sessRow, promoted)
	if err != nil {
		return nil, err
	}
	if err := s.spawnManagedRunLocked(ctx, sessRow, []RunInputItem{inputItem}, promoted.TriggerKind, promoted.Priority, runID, promoted.DispatchID); err != nil {
		s.deleteQueuedRunRowLocked(ctx, runID)
		s.rollbackConsumedQueueItemLocked(ctx, sessRow, consumed.ID, err)
		return nil, err
	}
	s.onQueueItemsDispatched(ctx, sessRow, []*model.RunQueueItem{consumed}, runID, []*model.SessionNode{consumedNode})
	liveSteer := s.runner != nil && s.runner.Capabilities(sse.NormalizeHarnessID(sessRow.HarnessID)).LiveSteer
	return &PromoteQueueResult{
		Item:               consumed,
		Outcome:            PromoteOutcomeDispatchedImmediately,
		LiveSteerSupported: &liveSteer,
	}, nil
}

// CancelPendingQueueLocked cancels all pending queue items for sessionID while
// the caller already holds LockSession(sessionID).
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
		cancelledIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			if _, uErr := rq.WithContext(ctx).Where(rq.ID.Eq(row.ID)).UpdateSimple(
				rq.Status.Value(string(QueueStatusCancelled)),
				rq.UpdatedAt.Value(now),
			); uErr != nil {
				return nil, fmt.Errorf("cancel queue item %q: %w", row.ID, uErr)
			}
			row.Status = string(QueueStatusCancelled)
			row.UpdatedAt = now
			cancelled = append(cancelled, row)
			cancelledIDs = append(cancelledIDs, row.ID)
			events = append(events, dal.OutboxEvent{
				Entity:   "run_queue",
				Action:   dal.ChangeActionDeleted,
				EntityID: row.ID,
				Scope:    map[string]string{"session_id": sessionID},
				Patch:    queueItemStatusPatch{Status: string(QueueStatusCancelled)},
			})
		}
		mbxEvents, mbxErr := releaseCancelledQueueMailboxClaimsInTx(ctx, tx, sessionID, cancelledIDs)
		if mbxErr != nil {
			return nil, mbxErr
		}
		events = append(events, mbxEvents...)
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	if len(cancelled) > 0 {
		ids := make([]string, len(cancelled))
		for i, row := range cancelled {
			ids[i] = row.ID
		}
		s.forgetWarnedQueueItems(ids)
		sessRow, sErr := s.RequireSession(ctx, sessionID)
		if sErr != nil {
			s.logger.WarnContext(ctx, "failed to load session to broadcast cancelled queue items", "session_id", sessionID, "error", sErr)
		} else {
			for _, row := range cancelled {
				s.publishQueueUpdated(sessRow, row)
			}
		}
	}
	return cancelled, nil
}

// isWorkItemWakeSource reports whether sourceKind originates from a human
// answering a Needs you ask card or commenting on a work item. Such wakes
// prefer mid-run live steering when supported by the active harness and
// coalesce consecutively at queue drain time when queued.
func isWorkItemWakeSource(sourceKind string) bool {
	return sourceKind == "work_item_ask_answered" || sourceKind == "work_item_comment"
}

// --- Mid-run Steer / Interrupt / Queue state machine ---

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
		return s.handleInterruptSubmissionLocked(ctx, sessRow, active, item, triggerKind, priority, dispatchID)
	}
	allowSteer := dispatchID == nil || (active.dispatchID != nil && *dispatchID == *active.dispatchID)
	// Work item ask answers/comments and mailbox/swarm critical wakes always
	// attempt live steering when the active harness supports LiveSteer (unless
	// the caller explicitly forced DeliveryQueue), independent of global
	// follow_up_behavior settings.
	preferLiveSteer := (isWorkItemWakeSource(item.SourceKind) ||
		triggerKind == "mailbox_wake" ||
		triggerKind == "swarm_critical_wake") &&
		deliveryMode != DeliveryQueue &&
		s.runner != nil &&
		s.runner.Capabilities(active.harnessID).LiveSteer
	if allowSteer && (preferLiveSteer || s.shouldTrySteer(ctx, active.harnessID, deliveryMode)) {
		return s.handleSteerSubmissionLocked(ctx, sessRow, active, item, triggerKind, priority, dispatchID)
	}
	storedMode := DeliveryAuto
	if deliveryMode == DeliveryQueue {
		storedMode = DeliveryQueue
	}
	queued, err := s.enqueueItem(ctx, sessRow, item, storedMode, QueueStatusQueued, triggerKind, priority, dispatchID)
	if err != nil {
		return RunSubmissionResult{}, err
	}
	// Guarantee newly enqueued mailbox/delegation and work item wakes are
	// drained as soon as the active turn exits, even if an earlier StopSession
	// cleared the flag.
	if triggerKind == "mailbox_wake" || triggerKind == "swarm_critical_wake" || triggerKind == "delegation" || isWorkItemWakeSource(item.SourceKind) {
		active.mu.Lock()
		active.drainQueueOnExit = true
		active.mu.Unlock()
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

func (s *RunScheduler) handleInterruptSubmissionLocked(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	item RunInputItem,
	triggerKind string,
	priority int64,
	dispatchID *string,
) (RunSubmissionResult, error) {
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
	if cErr := s.cancelActiveRun(ctx, active); cErr != nil {
		s.logger.WarnContext(ctx, "scheduler: interrupt submission cancel active run returned error",
			"session_id", sessRow.ID, "run_id", active.runID, "err", cErr)
	}
	runID := active.runID
	return RunSubmissionResult{
		Disposition:  DispositionInterrupting,
		SessionID:    sessRow.ID,
		RunID:        &runID,
		QueueItemID:  &promoted.ID,
		DeliveryMode: DeliveryInterrupt,
	}, nil
}

func (s *RunScheduler) handleSteerSubmissionLocked(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	item RunInputItem,
	triggerKind string,
	priority int64,
	dispatchID *string,
) (RunSubmissionResult, error) {
	queued, err := s.enqueueItem(ctx, sessRow, item, DeliverySteer, QueueStatusSteering, triggerKind, priority, dispatchID)
	if err != nil {
		return RunSubmissionResult{}, err
	}
	updated, steeredNode, err := s.tryLiveSteerLocked(ctx, sessRow, active, queued, item)
	if err != nil {
		return RunSubmissionResult{}, err
	}
	disp := DispositionQueued
	resMode := DeliveryQueue
	if updated.Status == string(QueueStatusInjected) {
		disp = DispositionSteered
		resMode = DeliverySteer
	} else if triggerKind == "mailbox_wake" || triggerKind == "swarm_critical_wake" || triggerKind == "delegation" || isWorkItemWakeSource(item.SourceKind) {
		// Live steer degraded to queued: ensure the queued delegation or work
		// item wake drains immediately once the active run exits.
		active.mu.Lock()
		active.drainQueueOnExit = true
		active.mu.Unlock()
	}
	runID := active.runID
	var nodeID *string
	if steeredNode != nil && steeredNode.NodeID != "" {
		nid := steeredNode.NodeID
		nodeID = &nid
	}
	return RunSubmissionResult{
		Disposition:  disp,
		SessionID:    sessRow.ID,
		RunID:        &runID,
		NodeID:       nodeID,
		QueueItemID:  &updated.ID,
		DeliveryMode: resMode,
	}, nil
}

func (s *RunScheduler) tryLiveSteerLocked(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	qRow *model.RunQueueItem,
	item RunInputItem,
) (*model.RunQueueItem, *model.SessionNode, error) {
	active.mu.Lock()
	handle := active.handle
	cancelled := active.cancelRequested
	active.mu.Unlock()

	injected := false
	if handle != nil && !cancelled {
		ok, err := handle.Steer(ctx, item)
		if err != nil {
			s.logger.WarnContext(ctx, "live steer injection failed; degrading to queued",
				"run_id", active.runID,
				"session_id", sessRow.ID,
				"queue_item_id", qRow.ID,
				"error", err,
			)
		} else if ok {
			injected = true
		}
	}
	nextStatus := string(QueueStatusQueued)
	if injected {
		nextStatus = string(QueueStatusInjected)
	}
	updated, err := s.applyQueueItemUpdates(ctx, sessRow, qRow.ID, queueItemUpdateSpec{
		status:    &nextStatus,
		updatedAt: s.db.NowISO(),
	}, dal.ChangeActionStateChanged)
	if err != nil {
		return nil, nil, err
	}
	var steeredNode *model.SessionNode
	if injected {
		rid := active.runID
		node, jErr := s.appendUserTurnNode(ctx, sessRow, item, &rid)
		if jErr != nil {
			s.logger.ErrorContext(ctx, "failed to persist steered user turn node",
				"run_id", active.runID,
				"session_id", sessRow.ID,
				"queue_item_id", qRow.ID,
				"error", jErr,
			)
		} else {
			steeredNode = node
		}
		s.onQueueItemsDispatched(ctx, sessRow, []*model.RunQueueItem{updated}, active.runID, []*model.SessionNode{steeredNode})
	}
	s.publishQueueUpdated(sessRow, updated)
	return updated, steeredNode, nil
}

func (s *RunScheduler) shouldTrySteer(ctx context.Context, harnessID sse.HarnessID, mode DeliveryMode) bool {
	if mode == DeliveryQueue || s.runner == nil {
		return false
	}
	caps := s.runner.Capabilities(harnessID)
	if mode == DeliverySteer {
		return caps.LiveSteer
	}
	if s.db != nil {
		if globalRow, gErr := s.db.Settings().Get(ctx, "global"); gErr == nil && globalRow != nil && globalRow.ValueJSON != "" {
			var cfg struct {
				DefaultDeliveryMode string `json:"default_delivery_mode"`
			}
			if json.Unmarshal([]byte(globalRow.ValueJSON), &cfg) == nil && strings.TrimSpace(cfg.DefaultDeliveryMode) != "" {
				return strings.EqualFold(strings.TrimSpace(cfg.DefaultDeliveryMode), "steer") && caps.LiveSteer
			}
		}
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

// --- Queue persistence helpers ---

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
	item.Traceparent = strings.TrimSpace(item.Traceparent)
	item.Tracestate = strings.TrimSpace(item.Tracestate)
	if item.Traceparent == "" {
		ctxTP, ctxTS := tracer.InjectTraceHeaders(ctx)
		item.Traceparent = ctxTP
		if item.Tracestate == "" {
			item.Tracestate = ctxTS
		}
	}
	var traceparentPtr, tracestatePtr *string
	if item.Traceparent != "" {
		tp := item.Traceparent
		traceparentPtr = &tp
	}
	if item.Tracestate != "" {
		ts := item.Tracestate
		tracestatePtr = &ts
	}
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
		if lErr != nil && !errors.Is(lErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("query max queue position for session %q: %w", sessRow.ID, lErr)
		}
		if lErr == nil && last != nil && last.Position >= 1 {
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
			DispatchID:   sse.CloneStringPtr(dispatchID),
			Traceparent:  traceparentPtr,
			Tracestate:   tracestatePtr,
		}
		if cErr := rq.WithContext(ctx).Create(row); cErr != nil {
			return nil, fmt.Errorf("insert run_queue_item %q: %w", qid, cErr)
		}
		created = row
		return []dal.OutboxEvent{{
			Entity:   "run_queue",
			Action:   dal.ChangeActionCreated,
			EntityID: qid,
			Scope:    map[string]string{"session_id": sessRow.ID},
			Patch:    queueItemCreatedPatch{Status: string(status), Position: nextPos},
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
		if fErr != nil && !errors.Is(fErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("query front queue position for session %q: %w", sessRow.ID, fErr)
		}
		// Invariant: explicitly promoted items MUST occupy position <= 0 (while
		// normal queued items occupy position >= 1) so compareQueueItems always
		// prioritizes explicit PromoteQueueItem / DeliveryInterrupt ahead of
		// non-promoted higher-priority turns, even after prior rows pushed
		// pending positions above 1. Repeated promotions decrement strictly below
		// the current front promoted position so the newest promotion runs first.
		var newPos int64
		if fErr == nil && first != nil && first.Position <= 0 {
			newPos = first.Position - 1
		}
		if _, uErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).UpdateSimple(
			rq.Position.Value(newPos),
			rq.UpdatedAt.Value(now),
		); uErr != nil {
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
			Scope:    map[string]string{"session_id": sessRow.ID},
			Patch:    queueItemPositionPatch{Position: newPos},
		}}, nil
	})
	return promoted, err
}

func (s *RunScheduler) applyQueueItemUpdates(
	ctx context.Context,
	sessRow *model.Session,
	queueItemID string,
	spec queueItemUpdateSpec,
	action string,
) (*model.RunQueueItem, error) {
	var updated *model.RunQueueItem
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rq := tx.RunQueueItem
		assigns := []field.AssignExpr{rq.UpdatedAt.Value(spec.updatedAt)}
		if spec.deliveryMode != nil {
			assigns = append(assigns, rq.DeliveryMode.Value(*spec.deliveryMode))
		}
		if spec.payloadJSON != nil {
			assigns = append(assigns, rq.PayloadJSON.Value(*spec.payloadJSON))
		}
		if spec.status != nil {
			assigns = append(assigns, rq.Status.Value(*spec.status))
		}
		if _, uErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update run_queue_item %q: %w", queueItemID, uErr)
		}
		row, gErr := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).First()
		if gErr != nil {
			return nil, fmt.Errorf("reload run_queue_item %q: %w", queueItemID, gErr)
		}
		updated = row
		events := []dal.OutboxEvent{{
			Entity:   "run_queue",
			Action:   action,
			EntityID: queueItemID,
			Scope:    map[string]string{"session_id": sessRow.ID},
			Patch: queueItemUpdatePatch{
				DeliveryMode: spec.deliveryMode,
				PayloadJSON:  spec.payloadJSON,
				Status:       spec.status,
				UpdatedAt:    spec.updatedAt,
			},
		}}
		if spec.status != nil && *spec.status == string(QueueStatusCancelled) {
			mbxEvents, mbxErr := releaseCancelledQueueMailboxClaimsInTx(ctx, tx, sessRow.ID, []string{queueItemID})
			if mbxErr != nil {
				return nil, mbxErr
			}
			events = append(events, mbxEvents...)
		}
		return events, nil
	})
	return updated, err
}

func (s *RunScheduler) requireQueueItem(ctx context.Context, sessionID, queueItemID string) (*model.RunQueueItem, error) {
	rq := s.db.ReaderQuery.RunQueueItem
	row, err := rq.WithContext(ctx).Where(rq.ID.Eq(queueItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Queue item %q not found.", queueItemID))
		}
		return nil, fmt.Errorf("load queue item %q: %w", queueItemID, err)
	}
	if row.SessionID != sessionID {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Queue item %q not found in session %q.", queueItemID, sessionID))
	}
	return row, nil
}

func (s *RunScheduler) publishQueueUpdated(sessRow *model.Session, item *model.RunQueueItem) {
	if s.bus == nil || s.bus.IsClosed() || item == nil {
		return
	}
	_, _ = s.bus.Publish(sessRow.ID, sse.EventQueueUpdated, sse.NormalizeHarnessID(sessRow.HarnessID), nil, sse.QueueUpdatedEventPayload{
		QueueItemID:  item.ID,
		Status:       item.Status,
		DeliveryMode: item.DeliveryMode,
		Position:     item.Position,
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
		parsed = RunInputItem{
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
	if strings.TrimSpace(parsed.Traceparent) == "" && row.Traceparent != nil {
		parsed.Traceparent = strings.TrimSpace(*row.Traceparent)
	}
	if strings.TrimSpace(parsed.Tracestate) == "" && row.Tracestate != nil {
		parsed.Tracestate = strings.TrimSpace(*row.Tracestate)
	}
	return parsed
}

// FormatQueueItemResponse converts a persisted RunQueueItem row into its API response.
func FormatQueueItemResponse(row *model.RunQueueItem) QueueItemResponse {
	parsed := deserializeQueueInput(row)
	parts := parsed.Parts
	if parts == nil {
		parts = []json.RawMessage{}
	}
	segs := parsed.Segments
	if segs == nil {
		segs = []json.RawMessage{}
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
