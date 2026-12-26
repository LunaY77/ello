package scheduler

// Mailbox delivery synchronization and wake-delay observability for RunScheduler.
//
// Invariants:
//   - A mailbox message that queued onto run_queue_items stays `status='pending'`
//     with `queued_at` populated until RunScheduler actually consumes/injects
//     that queue item into a live Run; only then does markLinkedBotMessagesConsumed
//     atomically transition `bot_messages` to `status='consumed'` with
//     `delivered_at` and `consumed_at`, rewriting `mailbox_deliveries.operation_id`
//     from the queue item ID to the concrete run ID.
//   - Cancelling a pending queue item (via DeleteQueueItem or CancelPendingQueueLocked)
//     atomically removes its `mailbox_deliveries` claims and resets `queued_at = NULL`
//     on still-pending `bot_messages` so unread mail is never lost.
//   - Any wake queue item (`mailbox_wake` / `swarm_critical_wake`) remaining in
//     `run_queue_items` longer than WakeDelayThreshold (default 30s) emits a
//     structured `slog.Warn` `wake_delivery_delayed` log at most once per queue item
//     (checked both by the background patrol and on dequeue/steer consumption).

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

const (
	defaultWakeDelayThreshold     = 30 * time.Second
	defaultWakeDelaySweepInterval = 10 * time.Second
)

type botMessageWakeSyncPatch struct {
	Status   string  `json:"status"`
	QueuedAt *string `json:"queued_at,omitempty"`
}

func isWakeTriggerKind(triggerKind string) bool {
	return triggerKind == "mailbox_wake" || triggerKind == "swarm_critical_wake"
}

// persistedRunTriggerKind validates and normalizes scheduling trigger kinds onto
// the canonical `ck_runs_trigger_kind` enum persisted in `runs.trigger_kind`.
func persistedRunTriggerKind(triggerKind string) string {
	switch strings.TrimSpace(triggerKind) {
	case "user", "automation", "delegation", "connector", "approval_resume", "mailbox_wake", "swarm_critical_wake", "memory_tidy":
		return strings.TrimSpace(triggerKind)
	default:
		return "user"
	}
}

// StartWakeDelayMonitor launches the bounded background patrol that checks for
// wake queue items delayed beyond WakeDelayThreshold (default 30s). Calling
// StartWakeDelayMonitor multiple times is idempotent.
func (s *RunScheduler) StartWakeDelayMonitor(ctx context.Context) {
	if s == nil || s.db == nil || s.wakeDelayThreshold <= 0 || s.wakeDelaySweepInterval <= 0 {
		return
	}
	s.wakeMonitorMu.Lock()
	if s.wakeMonitorCancel != nil {
		s.wakeMonitorMu.Unlock()
		return
	}
	monCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	s.wakeMonitorCancel = cancel
	s.wakeMonitorDone = done
	interval := s.wakeDelaySweepInterval
	s.wakeMonitorMu.Unlock()

	gopool.CtxGo(monCtx, func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-monCtx.Done():
				return
			case <-ticker.C:
				s.CheckDelayedWakeQueueItems(monCtx)
			}
		}
	})
}

// Close stops background scheduler patrols, cancels all in-flight runs and
// watchers, suppresses queued follow-up drains, and waits for every
// scheduler-owned goroutine to exit cleanly before database teardown
// (idempotent).
func (s *RunScheduler) Close() {
	s.CloseContext(context.Background())
}

// CloseContext stops background scheduler patrols, cancels all in-flight runs
// and watchers, suppresses queued follow-up drains, and waits for every
// scheduler-owned goroutine to exit cleanly while propagating ctx values into
// runner cancel/force-kill calls (idempotent).
func (s *RunScheduler) CloseContext(ctx context.Context) {
	if s == nil {
		return
	}
	baseCtx := context.WithoutCancel(ctx)

	s.activeMu.Lock()
	s.closing = true
	actives := make([]*activeRunState, 0, len(s.activeByRun))
	for _, act := range s.activeByRun {
		if act == nil {
			continue
		}
		act.mu.Lock()
		act.drainQueueOnExit = false
		act.cancelRequested = true
		act.mu.Unlock()
		actives = append(actives, act)
	}
	orphanCancels := s.orphanCancels
	s.orphanCancels = nil
	s.activeMu.Unlock()

	s.wakeMonitorMu.Lock()
	cancel := s.wakeMonitorCancel
	done := s.wakeMonitorDone
	s.wakeMonitorCancel = nil
	s.wakeMonitorDone = nil
	s.wakeMonitorMu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, cancelFn := range orphanCancels {
		if cancelFn != nil {
			cancelFn()
		}
	}

	for _, act := range actives {
		act.mu.Lock()
		cancelFn := act.cancelFunc
		handle := act.handle
		act.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		if handle != nil {
			cancelCtx, cancelTO := context.WithTimeout(baseCtx, s.stopGraceTimeout)
			_ = handle.Cancel(cancelCtx)
			cancelTO()
		}
	}

	unconfirmed := s.awaitClosedActiveRuns(baseCtx, actives)

	if done != nil {
		<-done
	}
	if !unconfirmed {
		s.bgWG.Wait()
	}
}

// awaitClosedActiveRuns waits up to stopGraceTimeout for all cancelled runs to
// exit, escalates to ForceKill for any stubborn handles, and returns true only
// if a run still refused to exit within forceKillConfirmTimeout.
func (s *RunScheduler) awaitClosedActiveRuns(ctx context.Context, actives []*activeRunState) bool {
	if len(actives) == 0 {
		return false
	}
	graceTimer := time.NewTimer(s.stopGraceTimeout)
	defer graceTimer.Stop()

	var stubborn []*activeRunState
	graceExpired := false
	for _, act := range actives {
		if graceExpired {
			select {
			case <-act.done:
				continue
			default:
				stubborn = append(stubborn, act)
				continue
			}
		}
		select {
		case <-act.done:
		case <-graceTimer.C:
			graceExpired = true
			stubborn = append(stubborn, act)
		}
	}
	if len(stubborn) == 0 {
		return false
	}

	for _, act := range stubborn {
		act.mu.Lock()
		handle := act.handle
		act.mu.Unlock()
		if handle != nil {
			killCtx, killTO := context.WithTimeout(ctx, s.forceKillConfirmTimeout)
			if err := handle.ForceKill(killCtx); err != nil {
				s.logger.WarnContext(ctx, "scheduler: force kill during close failed",
					"run_id", act.runID, "session_id", act.sessionID, "error", err)
			}
			killTO()
		}
	}

	confirmTimer := time.NewTimer(s.forceKillConfirmTimeout)
	defer confirmTimer.Stop()
	unconfirmed := false
	confirmExpired := false
	for _, act := range stubborn {
		if confirmExpired {
			select {
			case <-act.done:
				continue
			default:
				unconfirmed = true
				s.logger.WarnContext(ctx, "scheduler: run did not confirm exit before close timeout",
					"run_id", act.runID, "session_id", act.sessionID)
				continue
			}
		}
		select {
		case <-act.done:
		case <-confirmTimer.C:
			confirmExpired = true
			unconfirmed = true
			s.logger.WarnContext(ctx, "scheduler: run did not confirm exit before close timeout",
				"run_id", act.runID, "session_id", act.sessionID)
		}
	}
	return unconfirmed
}

// onQueueItemsDispatched synchronizes linked bot_messages / mailbox_deliveries
// to consumed+delivered once queueRows are genuinely dispatched into runID,
// emits wake_delivery_delayed if any wake item waited longer than threshold,
// and notifies OnWorkItemWakePersisted asynchronously for wiask:/wicmt: wakes
// so their persisted session_nodes anchor is backfilled onto work_item_comments.
func (s *RunScheduler) onQueueItemsDispatched(
	ctx context.Context,
	sessRow *model.Session,
	queueRows []*model.RunQueueItem,
	runID string,
	nodes []*model.SessionNode,
) {
	if s == nil || s.db == nil || sessRow == nil || len(queueRows) == 0 {
		return
	}
	qIDs := make([]string, 0, len(queueRows))
	for _, row := range queueRows {
		if row == nil || strings.TrimSpace(row.ID) == "" {
			continue
		}
		qIDs = append(qIDs, row.ID)
	}
	if len(qIDs) == 0 {
		return
	}

	// Emit wake_delivery_delayed BEFORE updating mailbox_deliveries.operation_id
	// so metadata resolution can still locate linked message_id / task_id.
	s.checkDispatchedWakeDelays(ctx, queueRows, runID)
	s.markLinkedBotMessagesConsumed(ctx, sessRow.ID, qIDs, runID)
	s.forgetWarnedQueueItems(qIDs)
	s.dispatchWorkItemWakeBackfill(ctx, sessRow.ID, queueRows, nodes, runID)
}

func (s *RunScheduler) dispatchWorkItemWakeBackfill(
	ctx context.Context,
	sessionID string,
	queueRows []*model.RunQueueItem,
	nodes []*model.SessionNode,
	runID string,
) {
	cb := s.getOnWorkItemWakePersisted()
	if cb == nil || len(nodes) == 0 {
		return
	}
	type wakeAnchor struct {
		commentID string
		nodeID    string
		runID     *string
	}
	var anchors []wakeAnchor
	for i, row := range queueRows {
		if row == nil || i >= len(nodes) || nodes[i] == nil || strings.TrimSpace(nodes[i].NodeID) == "" {
			continue
		}
		commentID, ok := extractWorkItemCommentIDFromInputID(row.InputID)
		if !ok {
			continue
		}
		var ridPtr *string
		if nodes[i].RunID != nil && strings.TrimSpace(*nodes[i].RunID) != "" {
			r := strings.TrimSpace(*nodes[i].RunID)
			ridPtr = &r
		} else if trimmed := strings.TrimSpace(runID); trimmed != "" {
			r := trimmed
			ridPtr = &r
		}
		anchors = append(anchors, wakeAnchor{
			commentID: commentID,
			nodeID:    nodes[i].NodeID,
			runID:     ridPtr,
		})
	}
	if len(anchors) == 0 {
		return
	}
	s.activeMu.Lock()
	if s.closing {
		s.activeMu.Unlock()
		return
	}
	s.bgWG.Add(1)
	s.activeMu.Unlock()

	cbCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(cbCtx, func() {
		defer s.bgWG.Done()
		for _, a := range anchors {
			if s.isClosing() {
				return
			}
			cb(cbCtx, a.commentID, sessionID, a.nodeID, a.runID)
		}
	})
}

func extractWorkItemCommentIDFromInputID(inputID string) (string, bool) {
	trimmed := strings.TrimSpace(inputID)
	for _, prefix := range []string{"wiask:", "wicmt:"} {
		if rest, ok := strings.CutPrefix(trimmed, prefix); ok && strings.TrimSpace(rest) != "" {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

func (s *RunScheduler) markLinkedBotMessagesConsumed(
	ctx context.Context,
	sessionID string,
	queueItemIDs []string,
	runID string,
) {
	if s.db == nil || strings.TrimSpace(sessionID) == "" || len(queueItemIDs) == 0 {
		return
	}
	md := s.db.ReaderQuery.MailboxDelivery
	deliveries, err := md.WithContext(ctx).
		Where(md.SessionID.Eq(sessionID), md.OperationID.In(queueItemIDs...)).
		Find()
	if err != nil || len(deliveries) == 0 {
		return
	}
	msgIDs := make([]string, 0, len(deliveries))
	for _, d := range deliveries {
		if d != nil && strings.TrimSpace(d.MessageID) != "" {
			msgIDs = append(msgIDs, d.MessageID)
		}
	}
	if len(msgIDs) == 0 {
		return
	}

	now := s.db.NowISO()
	persistCtx := context.WithoutCancel(ctx)
	if wErr := s.db.WriteTx(persistCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if strings.TrimSpace(runID) != "" {
			if _, uErr := tx.MailboxDelivery.WithContext(persistCtx).
				Where(
					tx.MailboxDelivery.SessionID.Eq(sessionID),
					tx.MailboxDelivery.MessageID.In(msgIDs...),
				).
				UpdateSimple(
					tx.MailboxDelivery.OperationID.Value(runID),
					tx.MailboxDelivery.DeliveredAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
		}
		rows, fErr := tx.BotMessage.WithContext(persistCtx).
			Where(
				tx.BotMessage.ID.In(msgIDs...),
				tx.BotMessage.Status.In("pending", "delivered"),
			).
			Find()
		if fErr != nil {
			return nil, fErr
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, m := range rows {
			if _, uErr := tx.BotMessage.WithContext(persistCtx).
				Where(tx.BotMessage.ID.Eq(m.ID)).
				UpdateSimple(
					tx.BotMessage.Status.Value("consumed"),
					tx.BotMessage.DeliveredAt.Value(now),
					tx.BotMessage.ConsumedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			scope := map[string]string{"bot_id": m.ToBotID}
			if m.ToSessionID != nil {
				scope["session_id"] = *m.ToSessionID
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionStateChanged,
				EntityID: m.ID,
				Scope:    scope,
				Patch:    botMessageWakeSyncPatch{Status: "consumed"},
			})
		}
		return events, nil
	}); wErr != nil {
		s.logger.WarnContext(ctx, "scheduler: failed to mark queued bot_messages consumed on dispatch",
			"session_id", sessionID, "queue_item_ids", queueItemIDs, "run_id", runID, "error", wErr)
	}
}

// releaseCancelledQueueMailboxClaimsInTx deletes mailbox_deliveries claims
// referencing cancelled queueItemIDs and resets queued_at = NULL on any still-
// pending linked bot_messages so unread messages remain visible in inbox.
func releaseCancelledQueueMailboxClaimsInTx(
	ctx context.Context,
	tx *query.Query,
	sessionID string,
	queueItemIDs []string,
) ([]dal.OutboxEvent, error) {
	if tx == nil || strings.TrimSpace(sessionID) == "" || len(queueItemIDs) == 0 {
		return nil, nil
	}
	deliveries, err := tx.MailboxDelivery.WithContext(ctx).
		Where(
			tx.MailboxDelivery.SessionID.Eq(sessionID),
			tx.MailboxDelivery.OperationID.In(queueItemIDs...),
		).
		Find()
	if err != nil || len(deliveries) == 0 {
		return nil, err
	}
	msgIDs := make([]string, 0, len(deliveries))
	for _, d := range deliveries {
		if d != nil && strings.TrimSpace(d.MessageID) != "" {
			msgIDs = append(msgIDs, d.MessageID)
		}
	}
	if _, err := tx.MailboxDelivery.WithContext(ctx).
		Where(
			tx.MailboxDelivery.SessionID.Eq(sessionID),
			tx.MailboxDelivery.OperationID.In(queueItemIDs...),
		).
		Delete(); err != nil {
		return nil, err
	}
	if len(msgIDs) == 0 {
		return nil, nil
	}
	pendingMsgs, err := tx.BotMessage.WithContext(ctx).
		Where(
			tx.BotMessage.ID.In(msgIDs...),
			tx.BotMessage.Status.Eq("pending"),
		).
		Find()
	if err != nil || len(pendingMsgs) == 0 {
		return nil, err
	}
	events := make([]dal.OutboxEvent, 0, len(pendingMsgs))
	for _, m := range pendingMsgs {
		if _, err := tx.BotMessage.WithContext(ctx).
			Where(tx.BotMessage.ID.Eq(m.ID), tx.BotMessage.Status.Eq("pending")).
			UpdateSimple(tx.BotMessage.QueuedAt.Null()); err != nil {
			return nil, err
		}
		scope := map[string]string{"bot_id": m.ToBotID}
		if m.ToSessionID != nil {
			scope["session_id"] = *m.ToSessionID
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_message",
			Action:   dal.ChangeActionUpdated,
			EntityID: m.ID,
			Scope:    scope,
			Patch:    botMessageWakeSyncPatch{Status: "pending"},
		})
	}
	return events, nil
}

// CheckDelayedWakeQueueItems inspects all currently queued/steering wake items
// and emits a one-shot structured `slog.Warn` `wake_delivery_delayed` log for
// any item that has waited longer than WakeDelayThreshold (default 30s).
func (s *RunScheduler) CheckDelayedWakeQueueItems(ctx context.Context) {
	if s == nil || s.db == nil || s.wakeDelayThreshold <= 0 {
		return
	}
	rq := s.db.ReaderQuery.RunQueueItem
	rows, err := rq.WithContext(ctx).
		Where(
			rq.Status.In(string(QueueStatusQueued), string(QueueStatusSteering)),
			rq.TriggerKind.In("mailbox_wake", "swarm_critical_wake"),
		).
		Find()
	if err != nil {
		return
	}
	activeIDs := make(map[string]struct{}, len(rows))
	now := s.clockNow()
	for _, row := range rows {
		if row == nil {
			continue
		}
		activeIDs[row.ID] = struct{}{}
		s.maybeWarnDelayedWakeItem(ctx, row, now, "")
	}
	s.pruneWarnedQueueItems(activeIDs)
}

func (s *RunScheduler) checkDispatchedWakeDelays(ctx context.Context, rows []*model.RunQueueItem, dispatchedRunID string) {
	if s.wakeDelayThreshold <= 0 {
		return
	}
	now := s.clockNow()
	for _, row := range rows {
		if row == nil || !isWakeTriggerKind(row.TriggerKind) {
			continue
		}
		s.maybeWarnDelayedWakeItem(ctx, row, now, dispatchedRunID)
	}
}

func (s *RunScheduler) maybeWarnDelayedWakeItem(ctx context.Context, row *model.RunQueueItem, now time.Time, fallbackRunID string) {
	createdAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(row.CreatedAt))
	if err != nil {
		return
	}
	queuedFor := now.Sub(createdAt)
	if queuedFor <= s.wakeDelayThreshold {
		return
	}
	if !s.claimWakeDelayWarnOnce(row.ID) {
		return
	}

	msgID, dispatchID, taskID := s.resolveWakeDelayMetadata(ctx, row)
	activeRunID, blockingReason := s.resolveWakeBlockingReason(ctx, row.SessionID, fallbackRunID)

	s.logger.WarnContext(ctx, "wake_delivery_delayed",
		"message_id", msgID,
		"queue_item_id", row.ID,
		"session_id", row.SessionID,
		"task_id", taskID,
		"dispatch_id", dispatchID,
		"queued_for_ms", queuedFor.Milliseconds(),
		"active_run_id", activeRunID,
		"blocking_reason", blockingReason,
	)
}

func (s *RunScheduler) resolveWakeDelayMetadata(ctx context.Context, row *model.RunQueueItem) (msgID, dispatchID, taskID string) {
	if row.DispatchID != nil {
		dispatchID = strings.TrimSpace(*row.DispatchID)
	}
	if md, err := s.db.ReaderQuery.MailboxDelivery.WithContext(ctx).
		Where(
			s.db.ReaderQuery.MailboxDelivery.SessionID.Eq(row.SessionID),
			s.db.ReaderQuery.MailboxDelivery.OperationID.Eq(row.ID),
		).
		First(); err == nil && md != nil {
		msgID = strings.TrimSpace(md.MessageID)
	}
	if msgID == "" {
		for _, prefix := range []string{"mbx:", "bmsg:", "bmsg_batch:"} {
			if strings.HasPrefix(row.InputID, prefix) {
				msgID = strings.TrimPrefix(row.InputID, prefix)
				break
			}
		}
	}
	if msgID != "" {
		if msg, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
			Select(s.db.ReaderQuery.BotMessage.DispatchID).
			Where(s.db.ReaderQuery.BotMessage.ID.Eq(msgID)).
			First(); err == nil && msg != nil && msg.DispatchID != nil && strings.TrimSpace(*msg.DispatchID) != "" {
			dispatchID = strings.TrimSpace(*msg.DispatchID)
		}
	}
	if dispatchID != "" {
		if disp, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Select(s.db.ReaderQuery.DelegationDispatch.TaskID).
			Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(dispatchID)).
			First(); err == nil && disp != nil {
			taskID = strings.TrimSpace(disp.TaskID)
		}
	}
	return msgID, dispatchID, taskID
}

func (s *RunScheduler) resolveWakeBlockingReason(ctx context.Context, sessionID, fallbackRunID string) (activeRunID, reason string) {
	if aid := s.ActiveRunID(sessionID); aid != nil && strings.TrimSpace(*aid) != "" {
		activeRunID = strings.TrimSpace(*aid)
	}
	if activeRunID != "" {
		if row, err := s.db.ReaderQuery.Run.WithContext(ctx).
			Select(s.db.ReaderQuery.Run.Status).
			Where(s.db.ReaderQuery.Run.ID.Eq(activeRunID)).
			First(); err == nil && row != nil {
			switch row.Status {
			case string(RunStatusWaitingForUser):
				return activeRunID, "waiting_for_user"
			case string(RunStatusWaitingForPeer):
				return activeRunID, "waiting_for_peer"
			case string(RunStatusQueued):
				return activeRunID, "concurrency_gate"
			}
		}
		return activeRunID, "session_busy"
	}
	var dbRun model.Run
	err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("id, status").
		Where("session_id = ? AND status IN ?", sessionID, []string{
			string(RunStatusRunning),
			string(RunStatusWaitingForUser),
			string(RunStatusWaitingForPeer),
			string(RunStatusQueued),
		}).
		Order("created_at DESC, id DESC").
		Take(&dbRun).Error
	if err == nil && dbRun.ID != "" {
		switch dbRun.Status {
		case string(RunStatusWaitingForUser):
			return dbRun.ID, "waiting_for_user"
		case string(RunStatusWaitingForPeer):
			return dbRun.ID, "waiting_for_peer"
		case string(RunStatusQueued):
			return dbRun.ID, "concurrency_gate"
		default:
			return dbRun.ID, "session_busy"
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || err != nil {
		if fallbackRunID != "" {
			return fallbackRunID, "session_busy"
		}
	}
	return "", "concurrency_gate"
}

func (s *RunScheduler) clockNow() time.Time {
	if s != nil && s.clock != nil {
		return s.clock()
	}
	return time.Now().UTC()
}

func (s *RunScheduler) claimWakeDelayWarnOnce(queueItemID string) bool {
	s.wakeMonitorMu.Lock()
	defer s.wakeMonitorMu.Unlock()
	if s.warnedDelayedQueueItems == nil {
		s.warnedDelayedQueueItems = make(map[string]struct{})
	}
	if _, already := s.warnedDelayedQueueItems[queueItemID]; already {
		return false
	}
	s.warnedDelayedQueueItems[queueItemID] = struct{}{}
	return true
}

func (s *RunScheduler) forgetWarnedQueueItems(queueItemIDs []string) {
	if len(queueItemIDs) == 0 {
		return
	}
	s.wakeMonitorMu.Lock()
	for _, id := range queueItemIDs {
		delete(s.warnedDelayedQueueItems, id)
	}
	s.wakeMonitorMu.Unlock()
}

func (s *RunScheduler) pruneWarnedQueueItems(activeIDs map[string]struct{}) {
	s.wakeMonitorMu.Lock()
	for id := range s.warnedDelayedQueueItems {
		if _, alive := activeIDs[id]; !alive {
			delete(s.warnedDelayedQueueItems, id)
		}
	}
	s.wakeMonitorMu.Unlock()
}
