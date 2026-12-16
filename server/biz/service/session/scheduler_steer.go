package session

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
)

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
	if allowSteer && s.shouldTrySteer(ctx, active.harnessID, deliveryMode) {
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
	nextStatus := string(QueueStatusQueued)
	if injected {
		nextStatus = string(QueueStatusInjected)
	}
	updated, err := s.applyQueueItemUpdates(ctx, sessRow, qRow.ID, queueItemUpdateSpec{
		status:    &nextStatus,
		updatedAt: s.db.NowISO(),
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
