package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	settingFollowUpBehavior          = "follow_up_behavior"
	settingContinueThreadsAfterStart = "continue_threads_after_restart"
	maxInfraRecoveryRetries          = 3
)

// RunSchedulerOptions configures a RunScheduler instance.
type RunSchedulerOptions struct {
	DB            *dal.DBPair
	Journal       *JournalCoordinator
	Runner        RunnerPort
	Bus           *EventBus
	Gate          *ConcurrencyGate
	GitCheckpoint GitCheckpointPort
	Logger        *slog.Logger
}

type activeRunState struct {
	mu               sync.Mutex
	runID            string
	sessionID        string
	botID            string
	harnessID        HarnessID
	dispatchID       *string
	cancelFunc       context.CancelFunc
	handle           RunHandle
	cancelRequested  bool
	drainQueueOnExit bool
	done             chan struct{}
}

// RunScheduler coordinates single-session serial run execution, multi-axis
// concurrency quotas, Steer/Queue/Interrupt mid-run delivery, and crash recovery.
type RunScheduler struct {
	db            *dal.DBPair
	journal       *JournalCoordinator
	runner        RunnerPort
	bus           *EventBus
	gate          *ConcurrencyGate
	gitCheckpoint GitCheckpointPort
	logger        *slog.Logger

	sessionLocksMu sync.Mutex
	sessionLocks   map[string]*sync.Mutex

	activeMu        sync.Mutex
	activeBySession map[string]*activeRunState
	activeByRun     map[string]*activeRunState
}

// NewRunScheduler constructs a RunScheduler with its concurrency gate and locks.
func NewRunScheduler(opts RunSchedulerOptions) *RunScheduler {
	gate := opts.Gate
	if gate == nil {
		gate = NewConcurrencyGate(nil, nil)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &RunScheduler{
		db:              opts.DB,
		journal:         opts.Journal,
		runner:          opts.Runner,
		bus:             opts.Bus,
		gate:            gate,
		gitCheckpoint:   opts.GitCheckpoint,
		logger:          logger,
		sessionLocks:    make(map[string]*sync.Mutex),
		activeBySession: make(map[string]*activeRunState),
		activeByRun:     make(map[string]*activeRunState),
	}
}

// Gate returns the underlying ConcurrencyGate.
func (s *RunScheduler) Gate() *ConcurrencyGate {
	return s.gate
}

// SessionLock returns the per-session mutex shared with Service operations to
// prevent TOCTOU races between mutations and active runs.
func (s *RunScheduler) SessionLock(sessionID string) *sync.Mutex {
	s.sessionLocksMu.Lock()
	defer s.sessionLocksMu.Unlock()
	if mu, ok := s.sessionLocks[sessionID]; ok {
		return mu
	}
	mu := &sync.Mutex{}
	s.sessionLocks[sessionID] = mu
	return mu
}

// ActiveRunID returns the currently active in-memory run ID for sessionID, if any.
func (s *RunScheduler) ActiveRunID(sessionID string) *string {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if act, ok := s.activeBySession[sessionID]; ok {
		id := act.runID
		return &id
	}
	return nil
}

// WaitActiveRun blocks until any currently active run for sessionID finishes or ctx cancels.
func (s *RunScheduler) WaitActiveRun(ctx context.Context, sessionID string) error {
	s.activeMu.Lock()
	act := s.activeBySession[sessionID]
	s.activeMu.Unlock()
	if act == nil {
		return nil
	}
	select {
	case <-act.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SubmitMessage submits a user or system turn to sessionID. When the session
// is idle, it appends the turn node and launches a managed run via gopool.CtxGo.
// When busy, it applies Interrupt, Steer (degrading to Queue), or Queue.
func (s *RunScheduler) SubmitMessage(
	ctx context.Context,
	sessionID string,
	item RunInputItem,
	deliveryMode DeliveryMode,
	triggerKind string,
	dispatchID *string,
) (RunSubmissionResult, error) {
	if deliveryMode == "" {
		deliveryMode = DeliveryAuto
	}
	if triggerKind == "" {
		triggerKind = "user"
	}

	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return RunSubmissionResult{}, err
	}
	priority := DefaultPriorityForTrigger(triggerKind)

	s.activeMu.Lock()
	active := s.activeBySession[sessionID]
	s.activeMu.Unlock()
	if active != nil {
		return s.handleMidRunSubmissionLocked(ctx, sessRow, active, item, deliveryMode, triggerKind, priority, dispatchID)
	}

	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	node, err := s.appendUserTurnNode(ctx, sessRow, item, &runID)
	if err != nil {
		return RunSubmissionResult{}, err
	}
	if err := s.spawnManagedRunLocked(ctx, sessRow, []RunInputItem{item}, triggerKind, priority, runID, dispatchID); err != nil {
		return RunSubmissionResult{}, err
	}
	return RunSubmissionResult{
		Disposition:  DispositionStarted,
		SessionID:    sessRow.ID,
		RunID:        &runID,
		NodeID:       &node.NodeID,
		DeliveryMode: deliveryMode,
	}, nil
}

// StopSession gracefully cancels the active run (or cleans up an orphan DB
// active run row) for sessionID.
func (s *RunScheduler) StopSession(ctx context.Context, sessionID string) (*model.Run, error) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	if _, err := s.requireSession(ctx, sessionID); err != nil {
		return nil, err
	}
	s.activeMu.Lock()
	active := s.activeBySession[sessionID]
	s.activeMu.Unlock()
	if active == nil {
		return s.cancelOrphanActiveRow(ctx, sessionID)
	}
	active.mu.Lock()
	active.drainQueueOnExit = false
	active.mu.Unlock()

	s.cancelActiveRun(ctx, active)
	return s.loadRunByID(ctx, active.runID)
}

// ResumeSession resumes an interrupted or failed session, optionally updating
// model_override and marking harness_ref stale for in-place handoff. If the
// session has no failed/interrupted run, no pending queue items, and no
// fallback_model, it returns 409 NO_RECOVERABLE_RUN.
func (s *RunScheduler) ResumeSession(
	ctx context.Context,
	sessionID string,
	req ResumeSessionRequest,
) (*model.Run, error) {
	mu := s.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.assertNoActiveRun(ctx, sessionID); err != nil {
		return nil, err
	}

	pendingItems, err := s.checkResumeRecoverable(ctx, sessionID, req)
	if err != nil {
		return nil, err
	}

	var handoffContext string
	if req.FallbackModel != nil && strings.TrimSpace(*req.FallbackModel) != "" {
		fallback := strings.TrimSpace(*req.FallbackModel)
		sessRow, err = s.applyFallbackModel(ctx, sessRow, fallback, req.AllowInPlaceHandoff)
		if err != nil {
			return nil, err
		}
		if req.AllowInPlaceHandoff {
			handoffContext = fmt.Sprintf("Resumed session after switching model to %s.", fallback)
		}
	}

	runID, inputs, triggerKind, dispatchID, err := s.prepareResumeInputsLocked(ctx, sessRow, pendingItems)
	if err != nil {
		return nil, err
	}
	if err := s.spawnManagedRunWithHandoffLocked(ctx, sessRow, inputs, triggerKind, PriorityInteractive, runID, dispatchID, handoffContext); err != nil {
		return nil, err
	}
	return s.loadRunByID(ctx, runID)
}

func (s *RunScheduler) checkResumeRecoverable(
	ctx context.Context,
	sessionID string,
	req ResumeSessionRequest,
) ([]*model.RunQueueItem, error) {
	r := s.db.ReaderQuery.Run
	latestRun, err := r.WithContext(ctx).
		Where(r.SessionID.Eq(sessionID)).
		Order(r.CreatedAt.Desc(), r.ID.Desc()).
		First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("load latest run for resume %q: %w", sessionID, err)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		latestRun = nil
	}

	rq := s.db.ReaderQuery.RunQueueItem
	pendingItems, qErr := rq.WithContext(ctx).
		Where(
			rq.SessionID.Eq(sessionID),
			rq.Status.In(string(QueueStatusQueued), string(QueueStatusSteering)),
		).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if qErr != nil {
		return nil, fmt.Errorf("list pending queue items for resume %q: %w", sessionID, qErr)
	}

	hasFallback := req.FallbackModel != nil && strings.TrimSpace(*req.FallbackModel) != ""
	hasRecoverableRun := latestRun != nil &&
		(latestRun.Status == string(RunStatusInterrupted) || latestRun.Status == string(RunStatusFailed))
	if !hasRecoverableRun && len(pendingItems) == 0 && !hasFallback {
		return nil, ErrNoRecoverableRun.WithMessage(
			fmt.Sprintf("Session %q has no interrupted or failed run to resume.", sessionID),
		)
	}
	return pendingItems, nil
}

func (s *RunScheduler) prepareResumeInputsLocked(
	ctx context.Context,
	sessRow *model.Session,
	pendingItems []*model.RunQueueItem,
) (runID string, inputs []RunInputItem, triggerKind string, dispatchID *string, err error) {
	if len(pendingItems) > 0 {
		consumed, consumedRunID, cErr := s.consumeQueuedItemLocked(ctx, sessRow, pendingItems[0])
		if cErr != nil {
			return "", nil, "", nil, cErr
		}
		trigger := consumed.TriggerKind
		if trigger == "" {
			trigger = "user"
		}
		if consumed.DispatchID != nil && trigger == "user" {
			trigger = "delegation"
		}
		return consumedRunID, []RunInputItem{deserializeQueueInput(consumed)}, trigger, consumed.DispatchID, nil
	}
	return constants.MustNewPrefixedID(constants.PrefixRun), []RunInputItem{{
		InputID:    constants.MustNewPrefixedID("inp_"),
		Text:       "Continue from the previous interrupted state.",
		SourceKind: "app",
	}}, "user", nil, nil
}

// RecoverOnStartup atomically marks leftover incomplete runs (queued, running,
// waiting_for_user, waiting_for_peer) as interrupted, publishes run.state
// events, optionally auto-resumes eligible sessions, recovers eligible swarm
// dispatches, and drains idle queued sessions.
func (s *RunScheduler) RecoverOnStartup(ctx context.Context) (StartupRecoveryReport, error) {
	staleRuns, err := s.interruptIncompleteRuns(ctx)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	continueAfterRestart := s.readBoolSetting(ctx, settingContinueThreadsAfterStart, false)
	interruptedRunIDs, interruptedSessionIDs, waitingSessions := s.publishInterruptedRuns(staleRuns)

	recoveredDispatches, dispatchSessions, err := s.scanRecoverableDispatches(ctx)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	resumed, autoResumed := s.autoResumeRecoveredSessions(ctx, continueAfterRestart, interruptedSessionIDs, waitingSessions, dispatchSessions)
	drained, err := s.drainIdleQueuedSessions(ctx, resumed)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	return StartupRecoveryReport{
		InterruptedRunIDs:           interruptedRunIDs,
		InterruptedSessionIDs:       interruptedSessionIDs,
		AutoResumedSessionIDs:       autoResumed,
		ContinueThreadsAfterRestart: continueAfterRestart,
		RecoveredDispatchIDs:        recoveredDispatches,
		DrainedQueueSessionIDs:      drained,
	}, nil
}

func (s *RunScheduler) publishInterruptedRuns(staleRuns []staleRunSnap) ([]string, []string, map[string]struct{}) {
	runIDs := make([]string, 0, len(staleRuns))
	sessionIDs := make([]string, 0, len(staleRuns))
	seen := make(map[string]struct{}, len(staleRuns))
	waiting := make(map[string]struct{})
	for _, snap := range staleRuns {
		runIDs = append(runIDs, snap.runID)
		if _, dup := seen[snap.sessionID]; !dup {
			seen[snap.sessionID] = struct{}{}
			sessionIDs = append(sessionIDs, snap.sessionID)
		}
		if snap.prevStatus == string(RunStatusWaitingForUser) || snap.prevStatus == string(RunStatusWaitingForPeer) {
			waiting[snap.sessionID] = struct{}{}
		}
		s.publishRunState(snap.sessionID, NormalizeHarnessID(snap.harnessID), snap.runID, RunStatusInterrupted)
	}
	return runIDs, sessionIDs, waiting
}

func (s *RunScheduler) autoResumeRecoveredSessions(
	ctx context.Context,
	continueAfterRestart bool,
	interruptedSessions []string,
	waitingSessions map[string]struct{},
	dispatchSessions []string,
) (map[string]struct{}, []string) {
	resumed := make(map[string]struct{})
	autoResumed := make([]string, 0)
	tryResume := func(sid string) {
		if _, already := resumed[sid]; already {
			return
		}
		if _, err := s.ResumeSession(ctx, sid, ResumeSessionRequest{}); err == nil {
			resumed[sid] = struct{}{}
			autoResumed = append(autoResumed, sid)
		}
	}
	if continueAfterRestart {
		for _, sid := range interruptedSessions {
			if _, waiting := waitingSessions[sid]; !waiting {
				tryResume(sid)
			}
		}
	}
	for _, sid := range dispatchSessions {
		tryResume(sid)
	}
	return resumed, autoResumed
}

type staleRunSnap struct {
	runID      string
	sessionID  string
	harnessID  string
	prevStatus string
}

func (s *RunScheduler) interruptIncompleteRuns(ctx context.Context) ([]staleRunSnap, error) {
	now := s.db.NowISO()
	var snaps []staleRunSnap
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		r := tx.Run
		rows, err := r.WithContext(ctx).
			Where(r.Status.In(
				string(RunStatusQueued),
				string(RunStatusRunning),
				string(RunStatusWaitingForUser),
				string(RunStatusWaitingForPeer),
			)).
			Order(r.CreatedAt.Asc()).
			Find()
		if err != nil {
			return nil, fmt.Errorf("scan incomplete runs on startup: %w", err)
		}
		if len(rows) == 0 {
			return nil, nil
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		snaps = make([]staleRunSnap, 0, len(rows))
		for _, row := range rows {
			snaps = append(snaps, staleRunSnap{
				runID:      row.ID,
				sessionID:  row.SessionID,
				harnessID:  row.HarnessID,
				prevStatus: row.Status,
			})
			if _, uErr := r.WithContext(ctx).
				Where(r.ID.Eq(row.ID)).
				Updates(map[string]any{
					"status":   string(RunStatusInterrupted),
					"ended_at": now,
				}); uErr != nil {
				return nil, fmt.Errorf("mark run %q interrupted: %w", row.ID, uErr)
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]any{"bot_id": row.BotID, "session_id": row.SessionID, "run_id": row.ID},
				Patch:    map[string]any{"status": string(RunStatusInterrupted), "previous_status": row.Status},
			})
		}
		return events, nil
	})
	return snaps, err
}

func (s *RunScheduler) scanRecoverableDispatches(ctx context.Context) ([]string, []string, error) {
	var dispatchIDs []string
	var sessionIDs []string
	seenSess := make(map[string]struct{})
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		sd := tx.SwarmDispatch
		st := tx.SwarmTask
		rows, err := sd.WithContext(ctx).
			Join(st, sd.TaskID.EqCol(st.ID)).
			Where(
				sd.Status.Eq("running"),
				st.Status.In("ready", "running"),
				sd.InfraRetryCount.Lt(maxInfraRecoveryRetries),
			).
			Find()
		if err != nil {
			return nil, fmt.Errorf("scan recoverable swarm dispatches: %w", err)
		}
		for _, row := range rows {
			if _, uErr := sd.WithContext(ctx).
				Where(sd.ID.Eq(row.ID)).
				Update(sd.InfraRetryCount, row.InfraRetryCount+1); uErr != nil {
				return nil, fmt.Errorf("increment dispatch %q retry count: %w", row.ID, uErr)
			}
			dispatchIDs = append(dispatchIDs, row.ID)
			if _, dup := seenSess[row.SessionID]; !dup {
				seenSess[row.SessionID] = struct{}{}
				sessionIDs = append(sessionIDs, row.SessionID)
			}
		}
		return nil, nil
	})
	return dispatchIDs, sessionIDs, err
}

func (s *RunScheduler) drainIdleQueuedSessions(ctx context.Context, alreadyResumed map[string]struct{}) ([]string, error) {
	now := s.db.NowISO()
	rq := s.db.ReaderQuery.RunQueueItem
	qRows, err := rq.WithContext(ctx).
		Where(rq.Status.Eq(string(QueueStatusQueued))).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan queued run_queue_items for startup drain: %w", err)
	}
	if len(qRows) == 0 {
		return []string{}, nil
	}

	r := s.db.ReaderQuery.Run
	activeRows, err := r.WithContext(ctx).
		Where(r.Status.In(
			string(RunStatusQueued),
			string(RunStatusRunning),
			string(RunStatusWaitingForUser),
			string(RunStatusWaitingForPeer),
		)).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan active runs for startup drain: %w", err)
	}
	busy := make(map[string]struct{}, len(alreadyResumed)+len(activeRows))
	for sid := range alreadyResumed {
		busy[sid] = struct{}{}
	}
	for _, row := range activeRows {
		busy[row.SessionID] = struct{}{}
	}

	drained := make([]string, 0)
	for _, item := range qRows {
		if item.NotBeforeAt != nil && *item.NotBeforeAt > now {
			continue
		}
		if _, skip := busy[item.SessionID]; skip {
			continue
		}
		busy[item.SessionID] = struct{}{}
		s.scheduleQueueDrain(ctx, item.SessionID)
		drained = append(drained, item.SessionID)
	}
	return drained, nil
}

func (s *RunScheduler) applyFallbackModel(
	ctx context.Context,
	sessRow *model.Session,
	fallbackModel string,
	allowInPlaceHandoff bool,
) (*model.Session, error) {
	now := s.db.NowISO()
	var updated *model.Session
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessRow.ID))
			}
			return nil, fmt.Errorf("load session for fallback model: %w", err)
		}
		updates := map[string]any{
			"model_override": fallbackModel,
			"revision":       live.Revision + 1,
			"updated_at":     now,
		}
		stale := live.HarnessRefStale
		if allowInPlaceHandoff {
			updates["harness_ref_stale"] = int64(1)
			stale = 1
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).Updates(updates); uErr != nil {
			return nil, fmt.Errorf("update session fallback model: %w", uErr)
		}
		live.ModelOverride = &fallbackModel
		live.HarnessRefStale = stale
		live.Revision++
		live.UpdatedAt = now
		updated = live
		rev := live.Revision
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: live.ID,
			Scope:    map[string]any{"bot_id": live.BotID, "session_id": live.ID},
			Revision: &rev,
			Patch:    map[string]any{"model_override": fallbackModel, "harness_ref_stale": stale != 0},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	if allowInPlaceHandoff && s.journal != nil {
		_, _ = s.journal.AppendNotice(
			ctx,
			sessRow.ID,
			"harness.epoch",
			fmt.Sprintf("In-place context handoff activated with fallback model '%s'.", fallbackModel),
			map[string]any{"fallback_model": fallbackModel},
			nil,
		)
	}
	return updated, nil
}

func (s *RunScheduler) cancelOrphanActiveRow(ctx context.Context, sessionID string) (*model.Run, error) {
	r := s.db.ReaderQuery.Run
	row, err := r.WithContext(ctx).
		Where(
			r.SessionID.Eq(sessionID),
			r.Status.In(
				string(RunStatusQueued),
				string(RunStatusRunning),
				string(RunStatusWaitingForUser),
				string(RunStatusWaitingForPeer),
			),
		).
		Order(r.CreatedAt.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("find orphan active run for %q: %w", sessionID, err)
	}
	updated, err := s.updateRunStatus(ctx, row.ID, row.SessionID, row.BotID, RunStatusCancelled, nil, nil)
	if err != nil {
		return nil, err
	}
	s.publishRunState(sessionID, NormalizeHarnessID(row.HarnessID), row.ID, RunStatusCancelled)
	return updated, nil
}

func (s *RunScheduler) cancelActiveRun(ctx context.Context, active *activeRunState) {
	active.mu.Lock()
	active.cancelRequested = true
	cancelFn := active.cancelFunc
	handle := active.handle
	active.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if handle != nil {
		if err := handle.Cancel(ctx); err != nil {
			s.logger.WarnContext(ctx, "graceful run cancel failed; escalating force kill", "run_id", active.runID, "error", err)
			_ = handle.ForceKill(ctx)
		}
	}
}

func (s *RunScheduler) scheduleQueueDrain(ctx context.Context, sessionID string) {
	drainCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(drainCtx, func() {
		s.drainNextQueuedItem(drainCtx, sessionID)
	})
}

func (s *RunScheduler) requireSession(ctx context.Context, sessionID string) (*model.Session, error) {
	sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessionID))
		}
		return nil, fmt.Errorf("load session %q: %w", sessionID, err)
	}
	return sess, nil
}

func (s *RunScheduler) loadRunByID(ctx context.Context, runID string) (*model.Run, error) {
	row, err := s.db.ReaderQuery.Run.WithContext(ctx).
		Where(s.db.ReaderQuery.Run.ID.Eq(runID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Run %q not found.", runID))
		}
		return nil, fmt.Errorf("load run %q: %w", runID, err)
	}
	return row, nil
}

func (s *RunScheduler) assertNoActiveRun(ctx context.Context, sessionID string) error {
	if s.ActiveRunID(sessionID) != nil {
		return errno.RunActive.WithMessage(fmt.Sprintf("Session %q has an active run.", sessionID))
	}
	r := s.db.ReaderQuery.Run
	row, err := r.WithContext(ctx).
		Where(
			r.SessionID.Eq(sessionID),
			r.Status.In(
				string(RunStatusQueued),
				string(RunStatusRunning),
				string(RunStatusWaitingForUser),
				string(RunStatusWaitingForPeer),
			),
		).
		First()
	if err == nil && row != nil {
		return errno.RunActive.WithMessage(fmt.Sprintf("Session %q has an active run %q.", sessionID, row.ID))
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("check active run for session %q: %w", sessionID, err)
	}
	return nil
}

func (s *RunScheduler) readBoolSetting(ctx context.Context, key string, fallback bool) bool {
	row, err := s.db.Settings().Get(ctx, key)
	if err != nil || row == nil {
		return fallback
	}
	var b bool
	if err := json.Unmarshal([]byte(row.ValueJSON), &b); err == nil {
		return b
	}
	return fallback
}

func (s *RunScheduler) publishRunState(sessionID string, harness HarnessID, runID string, status RunStatus) {
	if s.bus == nil || s.bus.IsClosed() {
		return
	}
	rid := runID
	_, _ = s.bus.Publish(sessionID, EventRunState, harness, &rid, map[string]any{"status": string(status)})
}
