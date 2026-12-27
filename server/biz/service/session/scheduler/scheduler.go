// Package scheduler coordinates single-session serial run execution,
// multi-axis concurrency quotas, mid-run Steer/Queue/Interrupt delivery,
// pending harness switches, and crash recovery on server startup.
//
// Lock ordering invariant (strictly acyclic):
//  1. RunScheduler.LockSession(sessionID)  (reference-counted via pkg/keylock)
//  2. RunScheduler.activeMu                (protects closing / activeBySession / activeByRun / orphanCancels / consumedOrphanApprovals / lastRecoveryReport / promptAssembler / onWorkItemWakePersisted / onRunCompleted and serializes bgWG.Add(1) against Close())
//  3. activeRunState.mu                    (protects per-run handle/cancel flags)
//
// Never acquire a session lock while holding activeMu or active.mu, and never
// perform blocking DB/runner I/O while holding activeMu.
// StopSession releases LockSession before blocking on subprocess termination
// so concurrent queue/status reads on the session do not stall during teardown.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

const (
	settingFollowUpBehavior          = "follow_up_behavior"
	settingContinueThreadsAfterStart = "continue_threads_after_restart"
	defaultStopGraceTimeout          = 3 * time.Second
	defaultForceKillConfirmTimeout   = 2 * time.Second
)

// RunSchedulerOptions configures a RunScheduler instance.
type RunSchedulerOptions struct {
	DB                      *dal.DBPair
	Journal                 *sessionjournal.Coordinator
	Runner                  RunnerPort
	Bus                     *sse.EventBus
	Gate                    *ConcurrencyGate
	GitCheckpoint           GitCheckpointPort
	PromptAssembler         *sessionprompt.Assembler
	Redactor                *eventbus.SecretRedactor
	GlobalActivity          GlobalRunActivityPublisher
	OnSessionStopped        func(sessionID string)
	OnWorkItemWakePersisted func(ctx context.Context, commentID, sessionID, nodeID string, runID *string)
	OnRunCompleted          func(ctx context.Context, sessRow *model.Session, runID string)
	WakeDelayThreshold      time.Duration
	WakeDelaySweepInterval  time.Duration
	StopGraceTimeout        time.Duration
	ForceKillConfirmTimeout time.Duration
	Clock                   func() time.Time
	Logger                  *slog.Logger
}

type activeRunState struct {
	mu                       sync.Mutex
	runID                    string
	sessionID                string
	botID                    string
	harnessID                sse.HarnessID
	dispatchID               *string
	traceparent              string
	tracestate               string
	traceID                  string
	startBotSeq              uint64
	hadPeerBotRunAtStart     bool
	selfWroteBotMemory       bool
	externalTouchedBotMemory bool
	selfWroteProjects        map[string]struct{}
	externalTouchedProjects  map[string]struct{}
	cancelFunc               context.CancelFunc
	handle                   RunHandle
	cancelRequested          bool
	drainQueueOnExit         bool
	done                     chan struct{}
}

// RunScheduler coordinates single-session serial run execution, multi-axis
// concurrency quotas, Steer/Queue/Interrupt mid-run delivery, and crash recovery.
type RunScheduler struct {
	db                      *dal.DBPair
	journal                 *sessionjournal.Coordinator
	runner                  RunnerPort
	bus                     *sse.EventBus
	gate                    *ConcurrencyGate
	gitCheckpoint           GitCheckpointPort
	promptAssembler         *sessionprompt.Assembler
	redactor                *eventbus.SecretRedactor
	activity                *RunActivityTracker
	onSessionStopped        func(sessionID string)
	onWorkItemWakePersisted func(ctx context.Context, commentID, sessionID, nodeID string, runID *string)
	onRunCompleted          func(ctx context.Context, sessRow *model.Session, runID string)
	wakeDelayThreshold      time.Duration
	wakeDelaySweepInterval  time.Duration
	stopGraceTimeout        time.Duration
	forceKillConfirmTimeout time.Duration
	clock                   func() time.Time
	logger                  *slog.Logger

	sessionLocks *keylock.Map[string]

	activeMu                sync.Mutex
	closing                 bool
	activeBySession         map[string]*activeRunState
	activeByRun             map[string]*activeRunState
	botRunSeq               map[string]uint64
	orphanCancels           []context.CancelFunc
	consumedOrphanApprovals map[string]struct{}
	orphanWakeCh            chan struct{}
	lastRecoveryReport      StartupRecoveryReport

	bgWG sync.WaitGroup

	wakeMonitorMu           sync.Mutex
	wakeMonitorCancel       context.CancelFunc
	wakeMonitorDone         chan struct{}
	warnedDelayedQueueItems map[string]struct{}
}

// NewRunScheduler constructs a RunScheduler with its concurrency gate and
// reference-counted per-session keylock map.
func NewRunScheduler(opts RunSchedulerOptions) *RunScheduler {
	gate := opts.Gate
	if gate == nil {
		gate = NewConcurrencyGate(nil, nil)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	wakeThreshold := opts.WakeDelayThreshold
	if wakeThreshold <= 0 {
		wakeThreshold = defaultWakeDelayThreshold
	}
	wakeSweep := opts.WakeDelaySweepInterval
	if wakeSweep <= 0 {
		wakeSweep = defaultWakeDelaySweepInterval
	}
	stopGrace := opts.StopGraceTimeout
	if stopGrace <= 0 {
		stopGrace = defaultStopGraceTimeout
	}
	forceConfirm := opts.ForceKillConfirmTimeout
	if forceConfirm <= 0 {
		forceConfirm = defaultForceKillConfirmTimeout
	}
	clk := opts.Clock
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	redactor := opts.Redactor
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	tracker := NewRunActivityTracker(redactor, opts.GlobalActivity)
	sched := &RunScheduler{
		db:                      opts.DB,
		journal:                 opts.Journal,
		runner:                  opts.Runner,
		bus:                     opts.Bus,
		gate:                    gate,
		gitCheckpoint:           opts.GitCheckpoint,
		promptAssembler:         opts.PromptAssembler,
		redactor:                redactor,
		activity:                tracker,
		onSessionStopped:        opts.OnSessionStopped,
		onWorkItemWakePersisted: opts.OnWorkItemWakePersisted,
		onRunCompleted:          opts.OnRunCompleted,
		wakeDelayThreshold:      wakeThreshold,
		wakeDelaySweepInterval:  wakeSweep,
		stopGraceTimeout:        stopGrace,
		forceKillConfirmTimeout: forceConfirm,
		clock:                   clk,
		logger:                  logger,
		sessionLocks:            keylock.New[string](),
		activeBySession:         make(map[string]*activeRunState),
		activeByRun:             make(map[string]*activeRunState),
		botRunSeq:               make(map[string]uint64),
		consumedOrphanApprovals: make(map[string]struct{}),
		orphanWakeCh:            make(chan struct{}, 1),
		warnedDelayedQueueItems: make(map[string]struct{}),
	}
	if opts.Bus != nil {
		opts.Bus.SetOnPublish(tracker.ObserveEvent)
	}
	return sched
}

// CurrentActivityForRun returns the latest in-memory redacted activity phrase
// for runID, or nil when no live activity has been recorded.
func (s *RunScheduler) CurrentActivityForRun(runID string) *string {
	if s == nil || s.activity == nil {
		return nil
	}
	return s.activity.CurrentActivityForRun(runID)
}

// CurrentActivityForSession returns the latest in-memory redacted activity
// phrase for sessionID's active run, or nil when none is active.
func (s *RunScheduler) CurrentActivityForSession(sessionID string) *string {
	if s == nil || s.activity == nil {
		return nil
	}
	return s.activity.CurrentActivityForSession(sessionID)
}

// ActivityTracker returns the scheduler's in-memory RunActivityTracker.
func (s *RunScheduler) ActivityTracker() *RunActivityTracker {
	if s == nil {
		return nil
	}
	return s.activity
}

// RecordMemoryMutation records an active Bot or Project memory disk mutation
// against all currently active runs. A non-empty runID attributes the write to
// that specific Run (enabling scoped zero-echo baseline refresh on completion);
// every other active Run touching the same Bot or Project marks that scope as
// externally modified so concurrent Owner UI/CLI edits, Inbox approvals, or
// peer-Bot project writes are never silently swallowed.
func (s *RunScheduler) RecordMemoryMutation(runID, scopeKind, scopeID string) {
	if s == nil {
		return
	}
	cleanScope := strings.ToLower(strings.TrimSpace(scopeKind))
	cleanScopeID := strings.TrimSpace(scopeID)
	cleanRunID := strings.TrimSpace(runID)
	if cleanScopeID == "" || (cleanScope != "bot" && cleanScope != "project") {
		return
	}

	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	for _, st := range s.activeByRun {
		if st == nil {
			continue
		}
		st.mu.Lock()
		switch cleanScope {
		case "bot":
			if st.botID == cleanScopeID {
				if cleanRunID != "" && st.runID == cleanRunID {
					st.selfWroteBotMemory = true
				} else {
					st.externalTouchedBotMemory = true
				}
			}
		case "project":
			if cleanRunID != "" && st.runID == cleanRunID {
				if st.selfWroteProjects == nil {
					st.selfWroteProjects = make(map[string]struct{})
				}
				st.selfWroteProjects[cleanScopeID] = struct{}{}
			} else {
				if st.externalTouchedProjects == nil {
					st.externalTouchedProjects = make(map[string]struct{})
				}
				st.externalTouchedProjects[cleanScopeID] = struct{}{}
			}
		}
		st.mu.Unlock()
	}
}

// SetPromptAssembler configures the Bot Host System Prompt assembler used by
// buildRunExecRequest when preparing runs across all harnesses.
func (s *RunScheduler) SetPromptAssembler(a *sessionprompt.Assembler) {
	if s == nil {
		return
	}
	s.activeMu.Lock()
	s.promptAssembler = a
	s.activeMu.Unlock()
}

// SetOnWorkItemWakePersisted configures the asynchronous callback invoked after
// a queued work item wake turn (wiask:* / wicmt:*) is persisted to session_nodes
// and its managed run is spawned, allowing work_item_comments.source_* backfill.
func (s *RunScheduler) SetOnWorkItemWakePersisted(fn func(ctx context.Context, commentID, sessionID, nodeID string, runID *string)) {
	if s == nil {
		return
	}
	s.activeMu.Lock()
	s.onWorkItemWakePersisted = fn
	s.activeMu.Unlock()
}

func (s *RunScheduler) getOnWorkItemWakePersisted() func(ctx context.Context, commentID, sessionID, nodeID string, runID *string) {
	if s == nil {
		return nil
	}
	s.activeMu.Lock()
	fn := s.onWorkItemWakePersisted
	s.activeMu.Unlock()
	return fn
}

// SetOnRunCompleted configures the post-persistence callback invoked after a
// run completes and commits cleanly to SQLite.
func (s *RunScheduler) SetOnRunCompleted(fn func(ctx context.Context, sessRow *model.Session, runID string)) {
	if s == nil {
		return
	}
	s.activeMu.Lock()
	s.onRunCompleted = fn
	s.activeMu.Unlock()
}

func (s *RunScheduler) getOnRunCompleted() func(ctx context.Context, sessRow *model.Session, runID string) {
	if s == nil {
		return nil
	}
	s.activeMu.Lock()
	fn := s.onRunCompleted
	s.activeMu.Unlock()
	return fn
}

// PromptAssembler returns the currently configured Bot Host System Prompt
// assembler (or nil when unset).
func (s *RunScheduler) PromptAssembler() *sessionprompt.Assembler {
	return s.getPromptAssembler()
}

func (s *RunScheduler) getPromptAssembler() *sessionprompt.Assembler {
	if s == nil {
		return nil
	}
	s.activeMu.Lock()
	a := s.promptAssembler
	s.activeMu.Unlock()
	return a
}

// Gate returns the underlying ConcurrencyGate.
func (s *RunScheduler) Gate() *ConcurrencyGate {
	return s.gate
}

// Runner returns the configured RunnerPort implementation (or nil when unset).
func (s *RunScheduler) Runner() RunnerPort {
	if s == nil {
		return nil
	}
	return s.runner
}

// LockSession acquires the reference-counted exclusive lock for sessionID and
// returns an idempotent unlock function. Once all holders and waiters release
// the lock, the key is automatically reclaimed from memory.
func (s *RunScheduler) LockSession(sessionID string) func() {
	return s.sessionLocks.Lock(sessionID)
}

func (s *RunScheduler) isClosing() bool {
	if s == nil {
		return true
	}
	s.activeMu.Lock()
	closing := s.closing
	s.activeMu.Unlock()
	return closing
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

// RunDoneChannel returns the completion channel for an active runID (closed
// when the run exits or is cancelled), or nil if runID is no longer active.
// Callers use this to tie concurrency-slot reacquisition to the true Run
// lifetime instead of an ephemeral tool/HTTP request context.
func (s *RunScheduler) RunDoneChannel(runID string) <-chan struct{} {
	cleanID := strings.TrimSpace(runID)
	if s == nil || cleanID == "" {
		return nil
	}
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if act, ok := s.activeByRun[cleanID]; ok && act != nil {
		return act.done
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

	unlock := s.LockSession(sessionID)
	defer unlock()

	if s.isClosing() {
		return RunSubmissionResult{}, errno.ServiceUnavailable.WithMessage("Session scheduler is shutting down.")
	}

	sessRow, err := s.RequireSession(ctx, sessionID)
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
	if err := s.createQueuedRunRowLocked(ctx, sessRow, triggerKind, priority, runID, dispatchID); err != nil {
		return RunSubmissionResult{}, err
	}
	node, err := s.appendUserTurnNode(ctx, sessRow, item, &runID)
	if err != nil {
		s.deleteQueuedRunRowLocked(ctx, runID)
		return RunSubmissionResult{}, err
	}
	if err := s.spawnManagedRunLocked(ctx, sessRow, []RunInputItem{item}, triggerKind, priority, runID, dispatchID); err != nil {
		s.deleteQueuedRunRowLocked(ctx, runID)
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

// LastRecoveryReport returns a copy of the most recent StartupRecoveryReport
// produced by RecoverOnStartup.
func (s *RunScheduler) LastRecoveryReport() StartupRecoveryReport {
	if s == nil {
		return StartupRecoveryReport{}
	}
	s.activeMu.Lock()
	rep := s.lastRecoveryReport
	s.activeMu.Unlock()
	return StartupRecoveryReport{
		InterruptedRunIDs:           slices.Clone(rep.InterruptedRunIDs),
		InterruptedSessionIDs:       slices.Clone(rep.InterruptedSessionIDs),
		InterruptedDispatchIDs:      slices.Clone(rep.InterruptedDispatchIDs),
		AutoResumedSessionIDs:       slices.Clone(rep.AutoResumedSessionIDs),
		ContinueThreadsAfterRestart: rep.ContinueThreadsAfterRestart,
		RecoveredDispatchIDs:        slices.Clone(rep.RecoveredDispatchIDs),
		DrainedQueueSessionIDs:      slices.Clone(rep.DrainedQueueSessionIDs),
	}
}

// StopSession cancels the active run (or cleans up an orphan DB active run row)
// for sessionID in three phases so LockSession is never held while waiting on
// subprocess exit:
//  1. Under LockSession: validate session, mark drainQueueOnExit=false and
//     cancelRequested=true, snapshot the active run reference, and release lock.
//  2. Outside LockSession: execute single-budget graceful cancel -> ForceKill
//     escalation via cancelActiveRun.
//  3. Re-acquire LockSession: persist cancelled state and broadcast Outbox if needed.
//
// When process termination cannot be confirmed, StopSession returns
// ErrStopUnknown instead of falsely reporting success.
func (s *RunScheduler) StopSession(ctx context.Context, sessionID string) (*model.Run, bool, error) {
	active, orphanRow, stopped, err := func() (*activeRunState, *model.Run, bool, error) {
		unlock := s.LockSession(sessionID)
		defer unlock()

		if _, err := s.RequireSession(ctx, sessionID); err != nil {
			return nil, nil, false, err
		}
		if s.onSessionStopped != nil {
			s.onSessionStopped(sessionID)
		}
		s.activeMu.Lock()
		act := s.activeBySession[sessionID]
		s.activeMu.Unlock()
		if act == nil {
			row, ok, cErr := s.cancelOrphanActiveRow(ctx, sessionID)
			return nil, row, ok, cErr
		}
		act.mu.Lock()
		act.drainQueueOnExit = false
		act.cancelRequested = true
		act.mu.Unlock()
		return act, nil, false, nil
	}()
	if err != nil || active == nil {
		return orphanRow, stopped, err
	}

	if err := s.cancelActiveRun(ctx, active); err != nil {
		return nil, false, err
	}

	unlock := s.LockSession(sessionID)
	defer unlock()
	sessRow, err := s.RequireSession(ctx, sessionID)
	if err != nil {
		return nil, false, err
	}
	row, err := s.ensureCancelledRunAndBroadcast(ctx, sessRow, active.runID)
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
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
	unlock := s.LockSession(sessionID)
	defer unlock()

	if s.isClosing() {
		return nil, errno.ServiceUnavailable.WithMessage("Session scheduler is shutting down.")
	}

	sessRow, err := s.RequireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.AssertNoActiveRun(ctx, sessionID); err != nil {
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

	runID, inputs, triggerKind, dispatchID, consumedRows, consumedNodes, claimedApprovalID, err := s.prepareResumeInputsLocked(ctx, sessRow, pendingItems)
	if err != nil {
		return nil, err
	}
	if err := s.spawnManagedRunWithHandoffLocked(ctx, sessRow, inputs, triggerKind, PriorityInteractive, runID, dispatchID, handoffContext); err != nil {
		s.deleteQueuedRunRowLocked(ctx, runID)
		for _, row := range consumedRows {
			s.rollbackConsumedQueueItemLocked(ctx, sessRow, row.ID, err)
		}
		if claimedApprovalID != "" {
			s.unclaimOrphanApproval(claimedApprovalID)
		}
		return nil, err
	}
	if len(consumedRows) > 0 {
		s.onQueueItemsDispatched(ctx, sessRow, consumedRows, runID, consumedNodes)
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
) (runID string, inputs []RunInputItem, triggerKind string, dispatchID *string, consumedRows []*model.RunQueueItem, consumedNodes []*model.SessionNode, claimedApprovalID string, err error) {
	if len(pendingItems) > 0 {
		dueItems := append([]*model.RunQueueItem(nil), pendingItems...)
		slices.SortStableFunc(dueItems, compareQueueItems)
		batchRows, batchInputs := collectLeadingWorkItemWakeBatch(dueItems)
		consumed, nodes, consumedRunID, cErr := s.consumeQueuedBatchLocked(ctx, sessRow, batchRows, batchInputs)
		if cErr != nil {
			return "", nil, "", nil, nil, nil, "", cErr
		}
		lead := consumed[0]
		trigger := lead.TriggerKind
		if trigger == "" {
			trigger = "user"
		}
		if lead.DispatchID != nil && trigger == "user" {
			trigger = "delegation"
		}
		return consumedRunID, batchInputs, trigger, lead.DispatchID, consumed, nodes, "", nil
	}
	if approvedItem := s.findRecentlyApprovedOrphanCard(ctx, sessRow.ID); approvedItem != nil {
		if s.tryClaimOrphanApprovalLocked(ctx, sessRow.ID, approvedItem) {
			s.preApproveRunnerForInboxItem(ctx, sessRow, approvedItem)
			runID = constants.MustNewPrefixedID(constants.PrefixRun)
			if cErr := s.createQueuedRunRowLocked(ctx, sessRow, "approval_resume", PriorityInteractive, runID, nil); cErr != nil {
				s.unclaimOrphanApproval(approvedItem.ID)
				return "", nil, "", nil, nil, nil, "", cErr
			}
			contInput := buildApprovalResumeInput(approvedItem)
			if _, aErr := s.appendUserTurnNode(ctx, sessRow, contInput, &runID); aErr != nil {
				s.deleteQueuedRunRowLocked(ctx, runID)
				s.unclaimOrphanApproval(approvedItem.ID)
				return "", nil, "", nil, nil, nil, "", aErr
			}
			s.signalOrphanWatcher()
			return runID, []RunInputItem{contInput}, "approval_resume", nil, nil, nil, approvedItem.ID, nil
		}
	}
	return constants.MustNewPrefixedID(constants.PrefixRun), []RunInputItem{{
		InputID:    constants.MustNewPrefixedID("inp_"),
		Text:       "Continue from the previous interrupted state.",
		SourceKind: "app",
	}}, "user", nil, nil, nil, "", nil
}

type fallbackEpochNoticeMeta struct {
	FallbackModel string `json:"fallback_model"`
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
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q not found.", sessRow.ID))
			}
			return nil, fmt.Errorf("load session for fallback model: %w", err)
		}
		rev := live.Revision + 1
		assigns := []field.AssignExpr{
			tx.Session.ModelOverride.Value(fallbackModel),
			tx.Session.Revision.Value(rev),
			tx.Session.UpdatedAt.Value(now),
		}
		stale := live.HarnessRefStale
		if allowInPlaceHandoff {
			assigns = append(assigns, tx.Session.HarnessRefStale.Value(1))
			stale = 1
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session fallback model: %w", uErr)
		}
		live.ModelOverride = &fallbackModel
		live.HarnessRefStale = stale
		live.Revision = rev
		live.UpdatedAt = now
		updated = live
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: live.ID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": live.ID},
			Revision: &rev,
			Patch:    sessionFallbackModelPatch{ModelOverride: fallbackModel, HarnessRefStale: stale != 0},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	if allowInPlaceHandoff && s.journal != nil {
		if _, jErr := s.journal.AppendNotice(
			ctx,
			sessRow.ID,
			"harness.epoch",
			fmt.Sprintf("In-place context handoff activated with fallback model '%s'.", fallbackModel),
			fallbackEpochNoticeMeta{FallbackModel: fallbackModel},
			nil,
		); jErr != nil {
			s.logger.WarnContext(ctx, "failed to append fallback model notice", "session_id", sessRow.ID, "error", jErr)
		}
	}
	return updated, nil
}

func (s *RunScheduler) cancelOrphanActiveRow(ctx context.Context, sessionID string) (*model.Run, bool, error) {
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
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("find orphan active run for %q: %w", sessionID, err)
	}
	now := s.db.NowISO()
	var updated *model.Run
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, uErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(row.ID)).UpdateSimple(
			tx.Run.Status.Value(string(RunStatusCancelled)),
			tx.Run.EndedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("cancel orphan run %q: %w", row.ID, uErr)
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("touch session %q on orphan cancel: %w", sessionID, uErr)
		}
		loaded, gErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(row.ID)).First()
		if gErr != nil {
			return nil, gErr
		}
		updated = loaded
		return []dal.OutboxEvent{
			{
				Entity:   "run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessionID, "run_id": row.ID},
				Patch:    runStatusPatch{Status: string(RunStatusCancelled), PreviousStatus: row.Status},
			},
			{
				Entity:   "session",
				Action:   dal.ChangeActionStateChanged,
				EntityID: sessionID,
				Scope:    map[string]string{"bot_id": row.BotID, "session_id": sessionID},
				Patch:    sessionRunStatePatch{RunID: row.ID, Status: string(RunStatusCancelled)},
			},
		}, nil
	})
	if err != nil {
		return nil, false, err
	}
	s.publishRunState(sessionID, sse.NormalizeHarnessID(row.HarnessID), row.ID, RunStatusCancelled)
	return updated, true, nil
}

// ensureCancelledRunAndBroadcast verifies runs.status='cancelled' in SQLite
// after active.done closes and emits a session-level Outbox event if needed.
func (s *RunScheduler) ensureCancelledRunAndBroadcast(
	ctx context.Context,
	sessRow *model.Session,
	runID string,
) (*model.Run, error) {
	row, err := s.loadRunByID(ctx, runID)
	if err != nil {
		return nil, err
	}
	if row.Status == string(RunStatusCancelled) {
		return row, nil
	}
	if row.Status == string(RunStatusCompleted) || row.Status == string(RunStatusFailed) {
		return row, nil
	}
	now := s.db.NowISO()
	var updated *model.Run
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, uErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(runID)).UpdateSimple(
			tx.Run.Status.Value(string(RunStatusCancelled)),
			tx.Run.EndedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("finalize cancelled run %q: %w", runID, uErr)
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).UpdateSimple(
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("touch session %q on cancel: %w", sessRow.ID, uErr)
		}
		loaded, gErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(runID)).First()
		if gErr != nil {
			return nil, gErr
		}
		updated = loaded
		return []dal.OutboxEvent{
			{
				Entity:   "run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: runID,
				Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": runID},
				Patch:    runStatusPatch{Status: string(RunStatusCancelled), PreviousStatus: row.Status},
			},
			{
				Entity:   "session",
				Action:   dal.ChangeActionStateChanged,
				EntityID: sessRow.ID,
				Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID},
				Patch:    sessionRunStatePatch{RunID: runID, Status: string(RunStatusCancelled)},
			},
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// cancelActiveRun sends a graceful cancel signal under a single
// stopGraceTimeout budget (shared across handle.Cancel and awaiting
// active.done), escalates to ForceKill on timeout or cancel error under a
// single forceKillConfirmTimeout budget, and returns ErrStopUnknown if exit
// still cannot be confirmed.
func (s *RunScheduler) cancelActiveRun(ctx context.Context, active *activeRunState) error {
	active.mu.Lock()
	active.cancelRequested = true
	cancelFn := active.cancelFunc
	handle := active.handle
	active.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}

	graceCtx, graceCancel := context.WithTimeout(context.WithoutCancel(ctx), s.stopGraceTimeout)
	defer graceCancel()

	escalateNow := false
	if handle != nil {
		if cErr := handle.Cancel(graceCtx); cErr != nil {
			s.logger.WarnContext(ctx, "graceful run cancel failed; escalating force kill immediately",
				"run_id", active.runID, "session_id", active.sessionID, "error", cErr)
			escalateNow = true
		}
	}

	if !escalateNow {
		select {
		case <-active.done:
			return nil
		default:
		}
		select {
		case <-active.done:
			return nil
		case <-graceCtx.Done():
			select {
			case <-active.done:
				return nil
			default:
			}
		case <-ctx.Done():
			return ErrStopUnknown.WithMessage(
				fmt.Sprintf("Context ended before run %q exit could be confirmed.", active.runID),
			).WithDetails(map[string]string{"run_id": active.runID, "session_id": active.sessionID})
		}
	}

	// Graceful window expired (or handle.Cancel failed) while run is still alive:
	// re-read handle in case StartRun finished attaching it, then ForceKill
	// under a single forceKillConfirmTimeout budget.
	active.mu.Lock()
	handle = active.handle
	active.mu.Unlock()

	killCtx, killCancel := context.WithTimeout(context.WithoutCancel(ctx), s.forceKillConfirmTimeout)
	defer killCancel()

	var forceErr error
	if handle != nil {
		s.logger.WarnContext(ctx, "graceful cancel grace period elapsed; escalating ForceKill",
			"run_id", active.runID, "session_id", active.sessionID, "grace_timeout", s.stopGraceTimeout.String())
		forceErr = handle.ForceKill(killCtx)
		if forceErr != nil {
			s.logger.ErrorContext(ctx, "force kill run failed",
				"run_id", active.runID, "session_id", active.sessionID, "error", forceErr)
		}
	}

	select {
	case <-active.done:
		return nil
	default:
	}
	select {
	case <-active.done:
		return nil
	case <-killCtx.Done():
		select {
		case <-active.done:
			return nil
		default:
		}
		msg := fmt.Sprintf("Run %q did not exit within grace + force-kill window; underlying process state is unknown.", active.runID)
		if forceErr != nil {
			msg = fmt.Sprintf("Force kill failed for run %q and process exit could not be confirmed: %v", active.runID, forceErr)
		}
		return ErrStopUnknown.WithMessage(msg).WithDetails(map[string]string{
			"run_id":     active.runID,
			"session_id": active.sessionID,
		})
	case <-ctx.Done():
		return ErrStopUnknown.WithMessage(
			fmt.Sprintf("Context cancelled while confirming force-kill exit for run %q.", active.runID),
		).WithDetails(map[string]string{
			"run_id":     active.runID,
			"session_id": active.sessionID,
		})
	}
}

// --- Startup crash recovery ---

type staleRunSnap struct {
	runID      string
	sessionID  string
	harnessID  string
	prevStatus string
	traceID    string
}

// RecoverOnStartup atomically marks leftover incomplete runs (queued, running,
// waiting_for_user, waiting_for_peer) as interrupted with error_code
// common.service_unavailable, appends run.ended records to affected journals, resets
// stranded steering queue items back to queued, publishes run.state events,
// registers a bounded self-terminating watcher for startup orphan approval
// cards, optionally auto-resumes user sessions when continue_threads_after_restart
// is enabled, and drains idle queued sessions. It does NOT blindly auto-restart
// interrupted delegations, exposing them transparently in StartupRecoveryReport.
func (s *RunScheduler) RecoverOnStartup(ctx context.Context) (StartupRecoveryReport, error) {
	staleRuns, err := s.interruptIncompleteRuns(ctx)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	if qErr := s.resetStrandedSteeringQueueItems(ctx); qErr != nil {
		s.logger.WarnContext(ctx, "failed to reset stranded steering queue items on startup", "error", qErr)
	}
	continueAfterRestart := s.readBoolSetting(ctx, settingContinueThreadsAfterStart, false)
	interruptedRunIDs, interruptedSessionIDs, waitingSessions := s.publishInterruptedRuns(staleRuns)

	orphanApprovals, orphanApprovalSessions := s.scanPendingStartupApprovalItems(ctx)
	for sid := range orphanApprovalSessions {
		waitingSessions[sid] = struct{}{}
	}

	interruptedDispatches, dispatchSessionSet, err := s.listInterruptedDispatches(ctx)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	for sid := range dispatchSessionSet {
		waitingSessions[sid] = struct{}{}
	}
	resumed, autoResumed := s.autoResumeRecoveredSessions(ctx, continueAfterRestart, interruptedSessionIDs, waitingSessions)
	drained, err := s.drainIdleQueuedSessions(ctx, resumed)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	if len(orphanApprovals) > 0 && s.bus != nil && !s.bus.IsClosed() {
		s.startOrphanApprovalWatcher(ctx, orphanApprovals)
	}
	report := StartupRecoveryReport{
		InterruptedRunIDs:           interruptedRunIDs,
		InterruptedSessionIDs:       interruptedSessionIDs,
		InterruptedDispatchIDs:      interruptedDispatches,
		AutoResumedSessionIDs:       autoResumed,
		ContinueThreadsAfterRestart: continueAfterRestart,
		RecoveredDispatchIDs:        []string{},
		DrainedQueueSessionIDs:      drained,
	}
	s.activeMu.Lock()
	s.lastRecoveryReport = report
	s.activeMu.Unlock()
	return s.LastRecoveryReport(), nil
}

type resumePreApprover interface {
	PreApproveResume(
		sessionID, toolName string,
		rawCommandOrArgs json.RawMessage,
		cwd string,
		roots []string,
		rememberScope string,
	)
}

func (s *RunScheduler) resetStrandedSteeringQueueItems(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rq := tx.RunQueueItem
		rows, err := rq.WithContext(ctx).
			Where(rq.Status.Eq(string(QueueStatusSteering))).
			Find()
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, nil
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, row := range rows {
			if _, uErr := rq.WithContext(ctx).
				Where(rq.ID.Eq(row.ID)).
				UpdateSimple(
					rq.Status.Value(string(QueueStatusQueued)),
					rq.UpdatedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "run_queue",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]string{"session_id": row.SessionID},
				Patch:    queueItemStatusPatch{Status: string(QueueStatusQueued), UpdatedAt: now},
			})
		}
		return events, nil
	})
}

type orphanApprovalEntry struct {
	itemID    string
	sessionID string
	runID     string
}

var orphanApprovalWatchBackoffs = []time.Duration{
	250 * time.Millisecond,
	500 * time.Millisecond,
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
}

// NotifyInboxChanged wakes the startup orphan approval watcher immediately so
// resolved approval cards trigger cold approval_resume without waiting for the
// low-frequency backoff timer.
func (s *RunScheduler) NotifyInboxChanged() {
	s.signalOrphanWatcher()
}

func (s *RunScheduler) signalOrphanWatcher() {
	if s == nil || s.orphanWakeCh == nil {
		return
	}
	select {
	case s.orphanWakeCh <- struct{}{}:
	default:
	}
}

func (s *RunScheduler) isOrphanApprovalConsumed(itemID string) bool {
	if s == nil || itemID == "" {
		return false
	}
	s.activeMu.Lock()
	_, ok := s.consumedOrphanApprovals[itemID]
	s.activeMu.Unlock()
	return ok
}

func (s *RunScheduler) unclaimOrphanApproval(itemID string) {
	if s == nil || itemID == "" {
		return
	}
	s.activeMu.Lock()
	delete(s.consumedOrphanApprovals, itemID)
	s.activeMu.Unlock()
}

// tryClaimOrphanApprovalLocked atomically verifies that inboxRow has not been
// consumed yet AND that sessionID has not advanced past inboxRow's interrupted
// run, preventing duplicate approval_resume runs when ResumeSession and the
// startup orphan watcher race. Caller MUST hold LockSession(sessionID).
func (s *RunScheduler) tryClaimOrphanApprovalLocked(
	ctx context.Context,
	sessionID string,
	inboxRow *model.InboxItem,
) bool {
	if s == nil || inboxRow == nil {
		return false
	}
	itemID := strings.TrimSpace(inboxRow.ID)
	if itemID == "" {
		return false
	}
	if s.isOrphanApprovalConsumed(itemID) {
		return false
	}
	if s.db != nil {
		r := s.db.ReaderQuery.Run
		latestRun, err := r.WithContext(ctx).
			Where(r.SessionID.Eq(sessionID)).
			Order(r.CreatedAt.Desc(), r.ID.Desc()).
			First()
		expectedRunID := ""
		if inboxRow.RunID != nil {
			expectedRunID = strings.TrimSpace(*inboxRow.RunID)
		}
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) || expectedRunID != "" {
				return false
			}
		} else if latestRun != nil {
			if latestRun.Status != string(RunStatusInterrupted) {
				return false
			}
			if expectedRunID != "" && latestRun.ID != expectedRunID {
				return false
			}
		}
	}
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if _, already := s.consumedOrphanApprovals[itemID]; already {
		return false
	}
	s.consumedOrphanApprovals[itemID] = struct{}{}
	return true
}

func (s *RunScheduler) isOrphanEntrySuperseded(ctx context.Context, entry orphanApprovalEntry) bool {
	if s.isOrphanApprovalConsumed(entry.itemID) {
		return true
	}
	if s.db == nil || entry.sessionID == "" {
		return false
	}
	r := s.db.ReaderQuery.Run
	latestRun, err := r.WithContext(ctx).
		Where(r.SessionID.Eq(entry.sessionID)).
		Order(r.CreatedAt.Desc(), r.ID.Desc()).
		First()
	if err != nil {
		return errors.Is(err, gorm.ErrRecordNotFound) && entry.runID != ""
	}
	if latestRun == nil {
		return entry.runID != ""
	}
	if latestRun.Status != string(RunStatusInterrupted) {
		return true
	}
	return entry.runID != "" && latestRun.ID != entry.runID
}

func (s *RunScheduler) scanPendingStartupApprovalItems(ctx context.Context) ([]orphanApprovalEntry, map[string]struct{}) {
	sessions := make(map[string]struct{})
	if s.db == nil {
		return nil, sessions
	}
	nowISO := s.db.NowISO()
	ib := s.db.ReaderQuery.InboxItem
	rows, err := ib.WithContext(ctx).
		Where(
			ib.State.Eq("pending"),
			ib.SessionID.IsNotNull(),
			ib.Kind.In("cmd", "browser_write", "computer_foreground"),
		).
		Find()
	if err != nil || len(rows) == 0 {
		return nil, sessions
	}
	entries := make([]orphanApprovalEntry, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.SessionID == nil || strings.TrimSpace(*row.SessionID) == "" {
			continue
		}
		if row.ExpiresAt != nil && strings.TrimSpace(*row.ExpiresAt) != "" && *row.ExpiresAt <= nowISO {
			continue
		}
		sid := strings.TrimSpace(*row.SessionID)
		rid := ""
		if row.RunID != nil {
			rid = strings.TrimSpace(*row.RunID)
		}
		entries = append(entries, orphanApprovalEntry{
			itemID:    row.ID,
			sessionID: sid,
			runID:     rid,
		})
		sessions[sid] = struct{}{}
	}
	return entries, sessions
}

// startOrphanApprovalWatcher monitors the finite set of startup-orphaned pending
// approval cards and spawns an `approval_resume` run when the user approves one.
// Lifecycle & anti-polling invariants:
//   - Subscribes to EventBus updates for tracked orphan sessions and listens on
//     orphanWakeCh (pulsed by NotifyInboxChanged and new run launches) for
//     immediate wakeups, falling back to stepped exponential backoff (250ms up
//     to 5s) instead of high-frequency fixed polling.
//   - Automatically prunes resolved, rejected, expired, or superseded cards
//     (whenever a session advances to a newer run) and exits immediately once
//     len(pending) == 0 or EventBus.Done() closes on shutdown.
func (s *RunScheduler) startOrphanApprovalWatcher(ctx context.Context, orphans []orphanApprovalEntry) {
	pending := make(map[string]orphanApprovalEntry, len(orphans))
	sessionSet := make(map[string]struct{}, len(orphans))
	for _, entry := range orphans {
		pending[entry.itemID] = entry
		sessionSet[entry.sessionID] = struct{}{}
	}
	busDone := s.bus.Done()
	watchCtx, cancelWatch := context.WithCancel(context.WithoutCancel(ctx))
	s.activeMu.Lock()
	if s.closing {
		s.activeMu.Unlock()
		cancelWatch()
		return
	}
	s.orphanCancels = append(s.orphanCancels, cancelWatch)
	s.bgWG.Add(1)
	s.activeMu.Unlock()

	subs := make([]*sse.Subscription, 0, len(sessionSet))
	for sid := range sessionSet {
		sub, err := s.bus.Subscribe(sid, "")
		if err != nil {
			continue
		}
		subs = append(subs, sub)
		s.activeMu.Lock()
		if s.closing {
			s.activeMu.Unlock()
			sub.Close()
			continue
		}
		s.bgWG.Add(1)
		s.activeMu.Unlock()
		subCopy := sub
		gopool.CtxGo(watchCtx, func() {
			defer s.bgWG.Done()
			for {
				item, ok := subCopy.Next(watchCtx)
				if !ok {
					return
				}
				if item.Event != nil {
					s.signalOrphanWatcher()
				}
			}
		})
	}

	gopool.CtxGo(watchCtx, func() {
		defer s.bgWG.Done()
		defer func() {
			cancelWatch()
			for _, sub := range subs {
				sub.Close()
			}
		}()

		backoffIdx := 0
		timer := time.NewTimer(orphanApprovalWatchBackoffs[0])
		defer timer.Stop()

		for len(pending) > 0 {
			wokeBySignal := false
			select {
			case <-watchCtx.Done():
				return
			case <-busDone:
				return
			case <-s.orphanWakeCh:
				wokeBySignal = true
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
			}
			if watchCtx.Err() != nil {
				return
			}

			s.sweepPendingOrphanApprovals(watchCtx, pending)
			if len(pending) == 0 {
				return
			}

			if wokeBySignal {
				backoffIdx = 0
			} else if backoffIdx < len(orphanApprovalWatchBackoffs)-1 {
				backoffIdx++
			}
			timer.Reset(orphanApprovalWatchBackoffs[backoffIdx])
		}
	})
}

func (s *RunScheduler) sweepPendingOrphanApprovals(ctx context.Context, pending map[string]orphanApprovalEntry) {
	for id, entry := range pending {
		if s.isOrphanEntrySuperseded(ctx, entry) {
			delete(pending, id)
		}
	}
	if len(pending) == 0 {
		return
	}
	ids := make([]string, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	ib := s.db.ReaderQuery.InboxItem
	rows, err := ib.WithContext(ctx).Where(ib.ID.In(ids...)).Find()
	if err != nil {
		return
	}
	nowISO := s.db.NowISO()
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		seen[row.ID] = struct{}{}
		if row.State == "pending" {
			if row.ExpiresAt != nil && strings.TrimSpace(*row.ExpiresAt) != "" && *row.ExpiresAt <= nowISO {
				delete(pending, row.ID)
			}
			continue
		}
		delete(pending, row.ID)
		if row.State == "resolved" && isApprovedInboxResolution(row.ResolutionJSON) {
			if _, rErr := s.ResumeAfterApproval(ctx, row); rErr != nil &&
				!errors.Is(rErr, ErrNoRecoverableRun) &&
				!errors.Is(rErr, errno.ResourceBusy) &&
				!errors.Is(rErr, errno.NotFound) {
				s.logger.WarnContext(ctx, "failed to trigger approval_resume for resolved startup approval item",
					"inbox_item_id", row.ID,
					"error", rErr,
				)
			}
		}
	}
	for id := range pending {
		if _, ok := seen[id]; !ok {
			delete(pending, id)
		}
	}
}

// ResumeAfterApproval launches an `approval_resume` continuation run on an idle
// session after the user approves a cold/orphaned Inbox approval item, pre-seeding
// the approved action on PermissionApprovalBridge so re-execution does not re-prompt.
// Idempotency invariant: guarded per inboxRow.ID and latest interrupted Run under
// LockSession(sessionID), guaranteeing at-most-once resume even under concurrent
// ResumeSession calls.
func (s *RunScheduler) ResumeAfterApproval(ctx context.Context, inboxRow *model.InboxItem) (*model.Run, error) {
	if inboxRow == nil || inboxRow.SessionID == nil || strings.TrimSpace(*inboxRow.SessionID) == "" {
		return nil, errno.InvalidRequest.WithMessage("Approval inbox item is not bound to a session.")
	}
	sessionID := strings.TrimSpace(*inboxRow.SessionID)
	unlock := s.LockSession(sessionID)
	defer unlock()

	if s.isClosing() {
		return nil, errno.ServiceUnavailable.WithMessage("Session scheduler is shutting down.")
	}

	sessRow, err := s.RequireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.AssertNoActiveRun(ctx, sessionID); err != nil {
		return nil, err
	}
	if !s.tryClaimOrphanApprovalLocked(ctx, sessionID, inboxRow) {
		return nil, ErrNoRecoverableRun.WithMessage(
			fmt.Sprintf("Approval item %q is already consumed or superseded for session %q.", inboxRow.ID, sessionID),
		)
	}
	s.preApproveRunnerForInboxItem(ctx, sessRow, inboxRow)

	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	if err := s.createQueuedRunRowLocked(ctx, sessRow, "approval_resume", DefaultPriorityForTrigger("approval_resume"), runID, nil); err != nil {
		s.unclaimOrphanApproval(inboxRow.ID)
		return nil, err
	}
	contInput := buildApprovalResumeInput(inboxRow)
	if _, err := s.appendUserTurnNode(ctx, sessRow, contInput, &runID); err != nil {
		s.deleteQueuedRunRowLocked(ctx, runID)
		s.unclaimOrphanApproval(inboxRow.ID)
		return nil, err
	}
	if err := s.spawnManagedRunLocked(
		ctx,
		sessRow,
		[]RunInputItem{contInput},
		"approval_resume",
		DefaultPriorityForTrigger("approval_resume"),
		runID,
		nil,
	); err != nil {
		s.deleteQueuedRunRowLocked(ctx, runID)
		s.unclaimOrphanApproval(inboxRow.ID)
		return nil, err
	}
	return s.loadRunByID(ctx, runID)
}

func (s *RunScheduler) findRecentlyApprovedOrphanCard(ctx context.Context, sessionID string) *model.InboxItem {
	if s.db == nil {
		return nil
	}
	r := s.db.ReaderQuery.Run
	latestRun, err := r.WithContext(ctx).
		Where(r.SessionID.Eq(sessionID)).
		Order(r.CreatedAt.Desc(), r.ID.Desc()).
		First()
	if err != nil || latestRun == nil || latestRun.Status != string(RunStatusInterrupted) {
		return nil
	}
	ib := s.db.ReaderQuery.InboxItem
	item, iErr := ib.WithContext(ctx).
		Where(
			ib.SessionID.Eq(sessionID),
			ib.RunID.Eq(latestRun.ID),
			ib.State.Eq("resolved"),
			ib.Kind.In("cmd", "browser_write", "computer_foreground"),
		).
		Order(ib.ResolvedAt.Desc()).
		First()
	if iErr != nil || item == nil || !isApprovedInboxResolution(item.ResolutionJSON) {
		return nil
	}
	return item
}

func (s *RunScheduler) preApproveRunnerForInboxItem(ctx context.Context, sessRow *model.Session, inboxRow *model.InboxItem) {
	preApprover, ok := s.runner.(resumePreApprover)
	if !ok || preApprover == nil || inboxRow == nil {
		return
	}
	var payload struct {
		Tool          string          `json:"tool"`
		CommandOrArgs json.RawMessage `json:"command_or_args"`
		ActionArgs    json.RawMessage `json:"action_args"`
		CWD           string          `json:"cwd"`
	}
	_ = json.Unmarshal([]byte(inboxRow.PayloadJSON), &payload)
	toolName := strings.TrimSpace(payload.Tool)
	if toolName == "" {
		switch inboxRow.Kind {
		case "browser_write":
			toolName = "browser_act"
		case "computer_foreground":
			toolName = "computer_act"
		default:
			toolName = "bash"
		}
	}
	rawArgs := payload.CommandOrArgs
	if len(rawArgs) == 0 {
		rawArgs = payload.ActionArgs
	}
	var rememberScope string
	if inboxRow.ResolutionJSON != nil {
		var res struct {
			RememberScope string `json:"remember_scope"`
		}
		_ = json.Unmarshal([]byte(*inboxRow.ResolutionJSON), &res)
		rememberScope = strings.TrimSpace(res.RememberScope)
	}
	var roots []string
	cwd := strings.TrimSpace(payload.CWD)
	if sessRow.WorktreeID != nil && *sessRow.WorktreeID != "" {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil && wt.Path != "" {
			if cwd == "" {
				cwd = wt.Path
			}
			roots = appendUniqueRoot(roots, wt.Path)
		}
	}
	if sessRow.ProjectID != nil && *sessRow.ProjectID != "" {
		if p, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(*sessRow.ProjectID)).First(); err == nil && p.RootPath != "" {
			if cwd == "" {
				cwd = p.RootPath
			}
			roots = appendUniqueRoot(roots, p.RootPath)
		}
	}
	preApprover.PreApproveResume(sessRow.ID, toolName, rawArgs, cwd, roots, rememberScope)
}

func buildApprovalResumeInput(inboxRow *model.InboxItem) RunInputItem {
	summary := strings.TrimSpace(inboxRow.Summary)
	text := "Approved pending action. Continue from the previous interrupted state."
	if summary != "" {
		text = fmt.Sprintf("Approved pending action (%s). Continue and complete the task.", summary)
	}
	return RunInputItem{
		InputID:    constants.MustNewPrefixedID("inp_"),
		Text:       text,
		SourceKind: "app",
	}
}

func isApprovedInboxResolution(rawPtr *string) bool {
	if rawPtr == nil || strings.TrimSpace(*rawPtr) == "" {
		return false
	}
	var res struct {
		Outcome  string `json:"outcome"`
		Decision string `json:"decision"`
		Action   string `json:"action"`
	}
	if json.Unmarshal([]byte(*rawPtr), &res) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(res.Outcome)) {
	case "approved", "approve", "allow", "allowed":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(res.Decision)) {
	case "approve", "approved", "allow", "allowed":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(res.Action)) {
	case "approve", "approved", "allow", "allowed":
		return true
	}
	return false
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
		s.publishRunState(snap.sessionID, sse.NormalizeHarnessID(snap.harnessID), snap.runID, RunStatusInterrupted)
	}
	return runIDs, sessionIDs, waiting
}

func (s *RunScheduler) autoResumeRecoveredSessions(
	ctx context.Context,
	continueAfterRestart bool,
	interruptedSessions []string,
	waitingSessions map[string]struct{},
) (map[string]struct{}, []string) {
	resumed := make(map[string]struct{})
	autoResumed := make([]string, 0)
	if !continueAfterRestart {
		return resumed, autoResumed
	}
	for _, sid := range interruptedSessions {
		if _, waiting := waitingSessions[sid]; waiting {
			continue
		}
		if _, already := resumed[sid]; already {
			continue
		}
		if _, err := s.ResumeSession(ctx, sid, ResumeSessionRequest{}); err != nil {
			if !errors.Is(err, ErrNoRecoverableRun) {
				s.logger.WarnContext(ctx, "startup auto-resume failed for session", "session_id", sid, "error", err)
			}
			continue
		}
		resumed[sid] = struct{}{}
		autoResumed = append(autoResumed, sid)
	}
	return resumed, autoResumed
}

func (s *RunScheduler) interruptIncompleteRuns(ctx context.Context) ([]staleRunSnap, error) {
	now := s.db.NowISO()
	errCode := ErrCodeServerRestarted
	errMsg := "Run interrupted because ello-server restarted."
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
		events := make([]dal.OutboxEvent, 0, len(rows)*2)
		snaps = make([]staleRunSnap, 0, len(rows))
		for _, row := range rows {
			tid := ""
			if row.TraceID != nil {
				tid = strings.TrimSpace(*row.TraceID)
			}
			snaps = append(snaps, staleRunSnap{
				runID:      row.ID,
				sessionID:  row.SessionID,
				harnessID:  row.HarnessID,
				prevStatus: row.Status,
				traceID:    tid,
			})
			if _, uErr := r.WithContext(ctx).
				Where(r.ID.Eq(row.ID)).
				UpdateSimple(
					r.Status.Value(string(RunStatusInterrupted)),
					r.EndedAt.Value(now),
					r.ErrorCode.Value(errCode),
					r.ErrorMessage.Value(errMsg),
				); uErr != nil {
				return nil, fmt.Errorf("mark run %q interrupted: %w", row.ID, uErr)
			}
			events = append(events,
				dal.OutboxEvent{
					Entity:   "run",
					Action:   dal.ChangeActionStateChanged,
					EntityID: row.ID,
					Scope:    map[string]string{"bot_id": row.BotID, "session_id": row.SessionID, "run_id": row.ID},
					Patch:    runStatusPatch{Status: string(RunStatusInterrupted), PreviousStatus: row.Status},
				},
				dal.OutboxEvent{
					Entity:   "session",
					Action:   dal.ChangeActionStateChanged,
					EntityID: row.SessionID,
					Scope:    map[string]string{"bot_id": row.BotID, "session_id": row.SessionID},
					Patch:    sessionRunStatePatch{RunID: row.ID, Status: string(RunStatusInterrupted)},
				},
			)
		}
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	if s.journal != nil {
		for _, snap := range snaps {
			rid := snap.runID
			pd := errno.Project(errCode, errMsg)
			pd.TraceID = snap.traceID
			if _, jErr := s.journal.AppendRunLifecycleRecord(ctx, snap.sessionID, daljournal.KindRunEnded, &rid, runEndedRecordData{
				RunID:        snap.runID,
				At:           now,
				Status:       string(RunStatusInterrupted),
				ErrorCode:    &errCode,
				ErrorMessage: &errMsg,
				Error:        &pd,
			}); jErr != nil {
				s.logger.WarnContext(ctx, "failed to append interrupted run.ended journal record",
					"run_id", snap.runID, "session_id", snap.sessionID, "error", jErr)
			}
		}
	}
	return snaps, nil
}

// listInterruptedDispatches reports active delegation dispatches whose process
// was interrupted by server restart without blindly re-running them.
func (s *RunScheduler) listInterruptedDispatches(ctx context.Context) ([]string, map[string]struct{}, error) {
	sd := s.db.ReaderQuery.DelegationDispatch
	st := s.db.ReaderQuery.DelegationTask
	rows, err := sd.WithContext(ctx).
		Join(st, sd.TaskID.EqCol(st.ID)).
		Where(
			sd.Status.Eq("running"),
			st.Status.In("ready", "running"),
		).
		Find()
	if err != nil {
		return nil, nil, fmt.Errorf("list interrupted delegations on startup: %w", err)
	}
	dispatchIDs := make([]string, 0, len(rows))
	sessions := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		dispatchIDs = append(dispatchIDs, row.ID)
		if strings.TrimSpace(row.SessionID) != "" {
			sessions[row.SessionID] = struct{}{}
		}
	}
	return dispatchIDs, sessions, nil
}

func (s *RunScheduler) drainIdleQueuedSessions(ctx context.Context, alreadyResumed map[string]struct{}) ([]string, error) {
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
		if _, skip := busy[item.SessionID]; skip {
			continue
		}
		busy[item.SessionID] = struct{}{}
		s.scheduleQueueDrain(ctx, item.SessionID)
		drained = append(drained, item.SessionID)
	}
	return drained, nil
}

// --- Pending cross-harness hot switch ---

type harnessSwitchEpochMeta struct {
	FromHarness     string `json:"from_harness"`
	ToHarness       string `json:"to_harness"`
	SyncMode        string `json:"sync_mode"`
	ReusedNativeRef bool   `json:"reused_native_ref"`
}

// applyPendingHarnessSwitch executes a deferred harness switch right before a
// new turn launches (while the caller holds LockSession(sessionID)). It fails
// closed on DB or journal read errors so a transient storage failure never
// wipes conversation context during a switch.
func (s *RunScheduler) applyPendingHarnessSwitch(
	ctx context.Context,
	sessRow *model.Session,
	currentRunID string,
) (*model.Session, string, error) {
	live, err := s.RequireSession(ctx, sessRow.ID)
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

	preNodes, preRecs, err := s.loadPreTurnActiveRecords(ctx, live.ID, currentRunID)
	if err != nil {
		return live, "", fmt.Errorf("load active history before harness switch: %w", err)
	}
	headNodeID := live.ActiveHeadNodeID
	if len(preNodes) > 0 {
		nid := preNodes[len(preNodes)-1].NodeID
		headNodeID = &nid
	}
	targetRef, handoffMD, syncMode, err := s.buildHarnessSwitchPlan(ctx, live, prevHarness, targetHarness, preNodes, preRecs, headNodeID)
	if err != nil {
		return live, "", err
	}

	updated, err := s.commitPendingHarnessSwitchTx(ctx, live.ID, prevHarness, targetHarness, targetRef, headNodeID)
	if err != nil {
		return live, "", err
	}
	if s.journal != nil {
		if _, jErr := s.journal.AppendNotice(ctx, live.ID, "harness.epoch",
			fmt.Sprintf("Switched harness from %s to %s for new turn.", prevHarness, targetHarness),
			harnessSwitchEpochMeta{
				FromHarness:     prevHarness,
				ToHarness:       targetHarness,
				SyncMode:        syncMode,
				ReusedNativeRef: targetRef != nil,
			}, nil); jErr != nil {
			s.logger.WarnContext(ctx, "failed to append harness.epoch notice", "session_id", live.ID, "error", jErr)
		}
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
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).UpdateSimple(
			tx.Session.PendingHarnessSwitch.Null(),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, uErr
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: cur.ID,
			Scope:    map[string]string{"bot_id": cur.BotID, "session_id": cur.ID},
			Revision: &newRev,
			Patch:    sessionPendingSwitchClearedPatch{PendingHarnessSwitch: nil},
		}}, nil
	})
	if err != nil {
		return live, err
	}
	return s.RequireSession(ctx, live.ID)
}

func (s *RunScheduler) loadPreTurnActiveRecords(
	ctx context.Context,
	sessionID string,
	currentRunID string,
) ([]*model.SessionNode, []*daljournal.Record, error) {
	if s.journal == nil {
		return nil, nil, nil
	}
	nodes, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	if len(nodes) == 0 {
		return nil, nil, nil
	}
	end := len(nodes)
	for end > 0 && currentRunID != "" && nodes[end-1].RunID != nil && *nodes[end-1].RunID == currentRunID {
		end--
	}
	if end < len(recs) {
		return nodes[:end], recs[:end], nil
	}
	return nodes[:end], recs, nil
}

func (s *RunScheduler) buildHarnessSwitchPlan(
	ctx context.Context,
	live *model.Session,
	prevHarness, targetHarness string,
	preNodes []*model.SessionNode,
	preRecs []*daljournal.Record,
	headNodeID *string,
) (nativeRef *string, handoffMD, syncMode string, err error) {
	sht := s.db.ReaderQuery.SessionHarnessThread
	targetThread, err := sht.WithContext(ctx).
		Where(sht.SessionID.Eq(live.ID), sht.HarnessID.Eq(targetHarness)).
		First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", "", fmt.Errorf("load harness thread for session %q (%s): %w", live.ID, targetHarness, err)
	}
	if err == nil && targetThread != nil && strings.TrimSpace(targetThread.NativeRef) != "" && targetThread.SyncedUpToNodeID != nil {
		anchor := *targetThread.SyncedUpToNodeID
		for i, n := range preNodes {
			if n.NodeID == anchor {
				deltaRecs := []*daljournal.Record{}
				if i+1 < len(preRecs) {
					deltaRecs = preRecs[i+1:]
				}
				ref := strings.TrimSpace(targetThread.NativeRef)
				md := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
					Strategy:        sessionjournal.HandoffRecentTurns,
					SourceSessionID: live.ID,
					ForkedAtNodeID:  headNodeID,
					Note:            fmt.Sprintf("Harness switched from %s to %s (delta sync).", prevHarness, targetHarness),
					Records:         deltaRecs,
				})
				return &ref, md, "delta", nil
			}
		}
	}
	md := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:        sessionjournal.HandoffRecentTurns,
		SourceSessionID: live.ID,
		ForkedAtNodeID:  headNodeID,
		Note:            fmt.Sprintf("Harness switched from %s to %s.", prevHarness, targetHarness),
		Records:         preRecs,
	})
	return nil, md, "full_new", nil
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
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(
			tx.Session.HarnessID.Value(targetHarness),
			nullableStringAssign(tx.Session.HarnessRef, targetRef),
			tx.Session.HarnessRefStale.Value(0),
			tx.Session.PendingHarnessSwitch.Null(),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("commit harness switch for session %q: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: live.ID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": live.ID},
			Revision: &newRev,
			Patch: sessionHarnessSwitchPatch{
				HarnessID:            targetHarness,
				HarnessRef:           targetRef,
				PendingHarnessSwitch: nil,
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.RequireSession(ctx, sessionID)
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
			UpdateSimple(
				sht.NativeRef.Value(nativeRef),
				nullableStringAssign(sht.SyncedUpToNodeID, syncedUpTo),
				sht.UpdatedAt.Value(now),
			)
		return uErr
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return sht.WithContext(ctx).Create(&model.SessionHarnessThread{
		SessionID:        sessionID,
		HarnessID:        harnessID,
		NativeRef:        nativeRef,
		SyncedUpToNodeID: sse.CloneStringPtr(syncedUpTo),
		UpdatedAt:        now,
	})
}
