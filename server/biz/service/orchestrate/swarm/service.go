package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// Option customizes optional dependencies on Service.
type Option func(*Service)

// WithSwarmScheduler attaches a RunSchedulerPort for waking assigned workers.
func WithSwarmScheduler(sched ports.RunSchedulerPort) Option {
	return func(s *Service) { s.scheduler = sched }
}

// WithSwarmRunCanceller attaches an explicit RunCancelPort for stopping active
// or queued worker runs on Cancel. When unset, Service automatically uses
// scheduler if it implements ports.RunCancelPort.
func WithSwarmRunCanceller(c ports.RunCancelPort) Option {
	return func(s *Service) { s.canceller = c }
}

// WithSwarmWorktreePort attaches a WorktreePort for child worktrees and leases.
func WithSwarmWorktreePort(wt ports.WorktreePort) Option {
	return func(s *Service) { s.worktrees = wt }
}

// WithSwarmEvents attaches a real-time EventPublisher for domain SSE broadcasts.
func WithSwarmEvents(pub ports.EventPublisher) Option {
	return func(s *Service) { s.events = pub }
}

// WithSwarmRedactor overrides the default SecretRedactor on Service.
func WithSwarmRedactor(r ports.SecretRedactor) Option {
	return func(s *Service) {
		if r != nil {
			s.redactor = r
		}
	}
}

// WithSwarmVerifier overrides the default VerifierGate.
func WithSwarmVerifier(v *VerifierGate) Option {
	return func(s *Service) {
		if v != nil {
			s.verifier = v
		}
	}
}

// WithSwarmRouter shares an existing ScopedBotRouter across Swarm and Mailbox.
func WithSwarmRouter(r *routing.ScopedBotRouter) Option {
	return func(s *Service) {
		if r != nil {
			s.router = r
		}
	}
}

// WithSwarmLogger attaches a structured logger to Service.
func WithSwarmLogger(l *slog.Logger) Option {
	return func(s *Service) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithSwarmActivityPublisher attaches an optional session.activity publisher
// so task spawn and completion events emit structured notices into the
// coordinator session's journal and SSE stream.
func WithSwarmActivityPublisher(pub sessjournal.ActivityPublisher) Option {
	return func(s *Service) {
		s.activity = pub
	}
}

// Service manages multi-bot Swarm task lifecycle, atomic active_dispatch_id
// fencing, verifier gating, circuit breaking, and Outbox broadcasting.
type Service struct {
	db        *dal.DBPair
	router    *routing.ScopedBotRouter
	verifier  *VerifierGate
	scheduler ports.RunSchedulerPort
	canceller ports.RunCancelPort
	worktrees ports.WorktreePort
	events    ports.EventPublisher
	redactor  ports.SecretRedactor
	logger    *slog.Logger

	activityMu sync.RWMutex
	activity   sessjournal.ActivityPublisher

	autoMu         sync.Mutex
	noAutoDispatch map[string]struct{}
}

// SetActivityPublisher attaches or replaces the session.activity publisher
// used to emit coordinator-session activity updates on spawn and settlement.
func (s *Service) SetActivityPublisher(pub sessjournal.ActivityPublisher) {
	if s == nil {
		return
	}
	s.activityMu.Lock()
	s.activity = pub
	s.activityMu.Unlock()
}

func (s *Service) activityPublisher() sessjournal.ActivityPublisher {
	if s == nil {
		return nil
	}
	s.activityMu.RLock()
	pub := s.activity
	s.activityMu.RUnlock()
	return pub
}

// NewSwarmService constructs a Service backed by db.
func NewSwarmService(db *dal.DBPair, opts ...Option) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	s := &Service{
		db:             db,
		router:         routing.NewScopedBotRouter(db),
		verifier:       NewSwarmVerifierGate(db),
		redactor:       eventbus.NewSecretRedactor(),
		logger:         slog.Default(),
		noAutoDispatch: make(map[string]struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Spawn creates a SwarmTask with its initial attempt=1 dispatch, acquires
// worktree leases, records a persistent task message, and optionally wakes the worker.
func (s *Service) Spawn(ctx context.Context, in SpawnTaskInput) (*SpawnResult, error) {
	params, target, err := s.prepareSpawnParams(ctx, in)
	if err != nil {
		return nil, err
	}
	taskRow, dispatchRow, msgRow, err := s.persistSpawnedTask(ctx, params)
	if err != nil {
		return nil, err
	}
	if !in.DispatchRun && taskRow.Status == string(SwarmTaskPending) {
		s.setAutoDispatchSuppressed(taskRow.ID, true)
	}
	taskView, err := s.hydrateSingleTask(ctx, taskRow)
	if err != nil {
		return nil, err
	}

	shouldDispatch := in.DispatchRun && taskRow.Status == string(SwarmTaskRunning)
	wokeRunID, disposition, dispatchRow := s.dispatchToScheduler(ctx, taskRow, dispatchRow, shouldDispatch, msgRow.ID)

	s.emitSwarmActivity(ctx, in.CoordinatorSessionID, sessjournal.SessionActivityEvent{
		ActivityID:   "swarm:" + taskRow.ID,
		Domain:       sessjournal.ActivityDomainSwarm,
		Verb:         sessjournal.ActivityVerbSpawned,
		EntityID:     taskRow.ID,
		State:        string(taskView.Status),
		SubjectLabel: target.BotName,
		Summary:      s.summarizeSwarmText(taskRow.Title, "Spawned task"),
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     target.SessionID,
	})

	return &SpawnResult{
		Task:                taskView,
		Dispatch:            rowToSwarmDispatchView(dispatchRow, s.redactor, TaskStatus(taskRow.Status)),
		Target:              target,
		WokeRunID:           wokeRunID,
		DeliveryDisposition: disposition,
	}, nil
}

// SpawnBatch fans out multiple Swarm task specs sharing one resolved Swarm ID.
func (s *Service) SpawnBatch(ctx context.Context, in SpawnBatchInput) ([]SpawnResult, error) {
	if len(in.Items) == 0 {
		return []SpawnResult{}, nil
	}
	if len(in.Items) > 100 {
		return nil, errno.ValidationError.WithMessage("Batch spawn supports at most 100 items.")
	}
	resolvedSwarm, err := routing.ResolveCallerSwarmID(ctx, s.db, in.CoordinatorSessionID, in.SwarmID, true)
	if err != nil {
		return nil, err
	}
	results := make([]SpawnResult, 0, len(in.Items))
	for _, spec := range in.Items {
		res, err := s.Spawn(ctx, SpawnTaskInput{
			CoordinatorSessionID: in.CoordinatorSessionID,
			CoordinatorBotID:     in.CoordinatorBotID,
			SwarmID:              &resolvedSwarm,
			Spec:                 spec,
			Traceparent:          in.Traceparent,
			Tracestate:           in.Tracestate,
			DispatchRun:          in.DispatchRun,
		})
		if err != nil {
			return nil, err
		}
		results = append(results, *res)
	}
	return results, nil
}

// Status returns a hydrated snapshot of tasks, dispatches, and projected status
// counts for the resolved Swarm, enforcing caller scope isolation.
func (s *Service) Status(ctx context.Context, in StatusInput) (*StatusSnapshot, error) {
	limit := ports.ClampLimit(in.Limit, 100, 200)
	resolvedSwarm := ""
	if in.SwarmID != nil {
		resolvedSwarm = strings.TrimSpace(*in.SwarmID)
	}
	if in.CallerSessionID != "" {
		bound, err := routing.FindSwarmIDForSession(ctx, s.db, in.CallerSessionID)
		if err != nil {
			return nil, err
		}
		if resolvedSwarm == "" {
			resolvedSwarm = bound
		} else if bound != "" && bound != resolvedSwarm {
			return nil, errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Session %q belongs to swarm %q, cannot inspect %q.", in.CallerSessionID, bound, resolvedSwarm),
			)
		}
	}
	if resolvedSwarm == "" {
		return &StatusSnapshot{
			SwarmID:        "",
			Tasks:          []TaskView{},
			Dispatches:     []DispatchView{},
			CountsByStatus: map[string]int{},
		}, nil
	}

	if _, recErr := s.reconcileOrphanRunningTasksForSwarm(ctx, resolvedSwarm); recErr != nil {
		s.logger.Warn("swarm: runtime orphan task reconciliation failed", "swarm_id", resolvedSwarm, "err", recErr)
	}

	taskRows, err := s.queryTasksBySwarm(ctx, resolvedSwarm, in.Status, limit, 0)
	if err != nil {
		return nil, err
	}
	dispatchRows, err := s.queryDispatchesBySwarm(ctx, resolvedSwarm, limit)
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateTasks(ctx, taskRows)
	if err != nil {
		return nil, err
	}
	// Count from hydrated public projections so CountsByStatus always matches
	// the status values returned in Tasks.
	counts := make(map[string]int, len(views))
	for _, v := range views {
		counts[string(v.Status)]++
	}
	taskStatusByID := make(map[string]TaskStatus, len(taskRows))
	for _, tr := range taskRows {
		taskStatusByID[tr.ID] = TaskStatus(tr.Status)
	}
	missingTaskIDs := make([]string, 0)
	for _, d := range dispatchRows {
		if _, ok := taskStatusByID[d.TaskID]; !ok {
			missingTaskIDs = append(missingTaskIDs, d.TaskID)
		}
	}
	if len(missingTaskIDs) > 0 {
		extraTasks, qErr := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
			Select(s.db.ReaderQuery.SwarmTask.ID, s.db.ReaderQuery.SwarmTask.Status).
			Where(s.db.ReaderQuery.SwarmTask.ID.In(missingTaskIDs...)).
			Find()
		if qErr == nil {
			for _, et := range extraTasks {
				taskStatusByID[et.ID] = TaskStatus(et.Status)
			}
		}
	}
	dispViews := make([]DispatchView, len(dispatchRows))
	for i, d := range dispatchRows {
		if st, ok := taskStatusByID[d.TaskID]; ok {
			dispViews[i] = rowToSwarmDispatchView(d, s.redactor, st)
		} else {
			dispViews[i] = rowToSwarmDispatchView(d, s.redactor)
		}
	}
	return &StatusSnapshot{
		SwarmID:        resolvedSwarm,
		Tasks:          views,
		Dispatches:     dispViews,
		CountsByStatus: counts,
	}, nil
}

// ListTasks returns an offset-paginated, redacted, hydrated list of tasks for
// GET /v1/swarms/:swarm_id/tasks.
func (s *Service) ListTasks(ctx context.Context, in ListSwarmTasksInput) (*TaskListResponse, error) {
	swarmID := strings.TrimSpace(in.SwarmID)
	if swarmID == "" {
		return nil, errno.InvalidRequest.WithMessage("swarm_id must not be empty.")
	}
	offset, err := ports.ParseOffsetCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	limit := ports.ClampLimit(in.Limit, 50, 200)
	rows, err := s.queryTasksBySwarm(ctx, swarmID, in.Status, limit+1, offset)
	if err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	views, err := s.hydrateTasks(ctx, rows)
	if err != nil {
		return nil, err
	}
	var nextCursor *string
	if hasMore {
		nc := strconv.Itoa(offset + limit)
		nextCursor = &nc
	}
	return &TaskListResponse{
		Items:      views,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// Reassign atomically marks the previous dispatch stale, increments attempt,
// switches active_dispatch_id, updates leases, and dispatches the new worker.
func (s *Service) Reassign(ctx context.Context, in ReassignTaskInput) (*SpawnResult, error) {
	existing, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.verifyTaskMutationScope(ctx, existing, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if existing.Status == string(SwarmTaskCompleted) || existing.Status == string(SwarmTaskCancelled) {
		return nil, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q is already in terminal status %q and cannot be reassigned.", existing.ID, existing.Status),
		)
	}

	effWorktree := existing.WorktreeID
	if in.WorktreeID != nil {
		effWorktree = ports.CleanOptionalText(in.WorktreeID)
	}
	target, err := s.router.Resolve(ctx, routing.ResolvePeerOptions{
		SwarmID:               existing.SwarmID,
		Target:                in.To,
		CallerSessionID:       in.CallerSessionID,
		WorktreeID:            effWorktree,
		DedicatedSession:      true,
		TaskTitle:             existing.Title,
		InheritCallerWorktree: true,
	})
	if err != nil {
		return nil, err
	}

	taskRow, newDispatch, prevDispatch, msgRow, err := s.persistReassign(ctx, existing, target, in)
	if err != nil {
		return nil, err
	}
	if taskRow.WorktreeID != nil && s.worktrees != nil {
		if err := s.worktrees.AcquireLease(ctx, *taskRow.WorktreeID, newDispatch.ID, target.SessionID, "exclusive"); err != nil {
			s.compensateFailedReassignLease(ctx, existing, newDispatch.ID, prevDispatch, msgRow.ID)
			return nil, err
		}
	}
	if prevDispatch != nil && prevDispatch.ID != newDispatch.ID {
		s.releaseExternalLeases(ctx, prevDispatch.ID)
	}
	if in.DispatchRun {
		s.setAutoDispatchSuppressed(taskRow.ID, false)
	}
	taskView, err := s.hydrateSingleTask(ctx, taskRow)
	if err != nil {
		return nil, err
	}

	wokeRunID, disposition, newDispatch := s.dispatchToScheduler(ctx, taskRow, newDispatch, in.DispatchRun, msgRow.ID)
	return &SpawnResult{
		Task:                taskView,
		Dispatch:            rowToSwarmDispatchView(newDispatch, s.redactor, TaskStatus(taskRow.Status)),
		Target:              target,
		WokeRunID:           wokeRunID,
		DeliveryDisposition: disposition,
	}, nil
}

// Complete applies a fenced worker progress or terminal status update to a
// Swarm task, rejecting stale dispatch_id tokens with 409 STALE_DISPATCH and
// enforcing reverse close gates against unfinished child dispatches.
func (s *Service) Complete(ctx context.Context, in CompleteTaskInput) (*CompleteTaskResult, error) {
	status := in.Status
	if status == "" {
		status = SwarmTaskCompleted
	}
	if err := s.verifyDispatchReportScope(ctx, in.TaskID, in.DispatchID, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if status == SwarmTaskCancelled {
		return nil, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Worker %q cannot self-cancel assigned task %q.", in.CallerBotID, in.TaskID),
		)
	}
	mergedResultStr, hasResult, err := mergeResultAndSummary(in.Result, in.Summary)
	if err != nil {
		return nil, err
	}
	var mergedResult *string
	if hasResult {
		mergedResult = &mergedResultStr
	}
	var progressNote *string
	if in.Summary != nil {
		if trimmed := strings.TrimSpace(*in.Summary); trimmed != "" {
			progressNote = &trimmed
		}
	}
	taskRow, gErr := s.getTaskRow(ctx, in.TaskID)
	if gErr != nil {
		return nil, gErr
	}
	if taskRow.ActiveDispatchID != nil && *taskRow.ActiveDispatchID == in.DispatchID && isTerminalSwarmTaskStatus(TaskStatus(taskRow.Status)) {
		return nil, taskAlreadyTerminalErr(taskRow.ID, taskRow.Status)
	}
	if status == SwarmTaskCompleted {
		if taskRow.VerificationPolicyJSON != nil && strings.TrimSpace(*taskRow.VerificationPolicyJSON) != "" {
			return nil, errno.SwarmInvalidState.WithMessage(
				fmt.Sprintf("Task %q has a verification_policy configured and cannot bypass verification via direct completion; use submit instead.", in.TaskID),
			)
		}
		if err := s.enforceReverseCloseGate(ctx, taskRow); err != nil {
			return nil, err
		}
	}

	outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:       in.TaskID,
		dispatchID:   in.DispatchID,
		newStatus:    status,
		resultJSON:   mergedResult,
		progressNote: progressNote,
	})
	if err != nil {
		return nil, err
	}
	if !outcome.applied || outcome.dispatch == nil {
		return nil, staleDispatchErr(in.TaskID, in.DispatchID, outcome.activeDispatchID)
	}

	taskView, err := s.hydrateSingleTask(ctx, outcome.task)
	if err != nil {
		return nil, err
	}

	if status == SwarmTaskCompleted || status == SwarmTaskFailed {
		s.setAutoDispatchSuppressed(outcome.task.ID, false)
		s.releaseExternalLeases(ctx, outcome.dispatch.ID)
		if status == SwarmTaskCompleted {
			s.dispatchPromotedTasks(ctx, outcome.promotedTaskIDs)
		}
		if _, dagErr := s.EvaluateDAGConvergence(ctx, outcome.task.SwarmID); dagErr != nil {
			s.logger.Warn("swarm: evaluate DAG convergence failed", "swarm_id", outcome.task.SwarmID, "err", dagErr)
		}
		if nErr := s.notifyCoordinatorSettled(ctx, outcome.task, outcome.dispatch.ID, in.CallerSessionID, in.CallerBotID, status, mergedResult); nErr != nil {
			s.logger.Warn("swarm: notify coordinator settled failed", "task_id", outcome.task.ID, "err", nErr)
		}
	}
	return &CompleteTaskResult{
		Task:     taskView,
		Dispatch: rowToSwarmDispatchView(outcome.dispatch, s.redactor, TaskStatus(outcome.task.Status)),
	}, nil
}

// Submit validates a 4 KB structured HandoffPayload, transitions the task into
// awaiting_verification under fencing, executes the deterministic verifier
// gate, and applies rework/circuit-breaking or verified completion.
func (s *Service) Submit(ctx context.Context, in SubmitTaskInput) (*VerificationOutcome, error) {
	if err := s.verifyDispatchReportScope(ctx, in.TaskID, in.DispatchID, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	handoff, handoffJSON, err := ValidateHandoffPayload(in.HandoffPayload)
	if err != nil {
		return nil, err
	}
	if handoff.TaskID != in.TaskID || handoff.DispatchID != in.DispatchID {
		return nil, errno.SwarmInvalidState.WithMessage("HandoffPayload task_id and dispatch_id must match the submitted task and dispatch.")
	}
	currentTask, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.enforceReverseCloseGate(ctx, currentTask); err != nil {
		return nil, err
	}
	// Parse stored verification policy BEFORE mutating status so corrupted
	// policies fail closed without leaving the task stuck in awaiting_verification.
	policy, _, err := loadStoredVerificationPolicy(currentTask)
	if err != nil {
		return nil, err
	}

	awaiting, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:             in.TaskID,
		dispatchID:         in.DispatchID,
		newStatus:          SwarmTaskAwaitingVerification,
		handoffPayloadJSON: &handoffJSON,
	})
	if err != nil {
		return nil, err
	}
	if !awaiting.applied || awaiting.dispatch == nil {
		return nil, staleDispatchErr(in.TaskID, in.DispatchID, awaiting.activeDispatchID)
	}

	taskRow := awaiting.task
	if policy == nil {
		return s.finalizeVerifiedCompletion(ctx, taskRow.ID, in.DispatchID, handoff, nil, in.CallerSessionID, in.CallerBotID)
	}

	wtPath := s.resolveWorktreePath(ctx, taskRow.WorktreeID)
	fallbackSHA := "no-worktree"
	if handoff.HeadSHA != nil && strings.TrimSpace(*handoff.HeadSHA) != "" {
		fallbackSHA = strings.TrimSpace(*handoff.HeadSHA)
	}
	gateOut, err := s.verifier.RunDeterministicGate(ctx, DeterministicGateInput{
		TaskID:          taskRow.ID,
		DispatchID:      in.DispatchID,
		WorktreePath:    wtPath,
		Policy:          *policy,
		FallbackHeadSHA: fallbackSHA,
	})
	if err != nil {
		return nil, err
	}
	rv := rowToVerificationReceiptView(gateOut.Receipt, gateOut.Cwd, gateOut.StderrTail)
	if !gateOut.Passed {
		summary := strings.TrimSpace(gateOut.StderrTail)
		if summary == "" {
			summary = strings.TrimSpace(gateOut.StdoutTail)
		} else if strings.TrimSpace(gateOut.StdoutTail) != "" {
			summary = strings.TrimSpace(gateOut.StdoutTail) + "\n" + summary
		}
		if summary == "" {
			summary = fmt.Sprintf("Verification exited with code %d.", gateOut.Receipt.ExitCode)
		}
		return s.handleVerificationRejection(ctx, taskRow, in.DispatchID, rv, summary, in.CallerSessionID, in.CallerBotID)
	}
	if policy.RequireIndependentReview {
		taskView, hErr := s.hydrateSingleTask(ctx, taskRow)
		if hErr != nil {
			return nil, hErr
		}
		if nErr := s.notifyCoordinatorAwaitingVerification(ctx, taskRow, in.DispatchID, in.CallerSessionID, in.CallerBotID, handoff, rv, policy); nErr != nil {
			s.logger.Warn("swarm: notify coordinator awaiting_verification failed", "task_id", taskRow.ID, "receipt_id", rv.ID, "err", nErr)
		}
		return &VerificationOutcome{
			Task:            taskView,
			Dispatch:        rowToSwarmDispatchView(awaiting.dispatch, s.redactor, TaskStatus(taskRow.Status)),
			Receipt:         &rv,
			Verdict:         string(SwarmTaskAwaitingVerification),
			PromotedTaskIDs: []string{},
		}, nil
	}
	return s.finalizeVerifiedCompletion(ctx, taskRow.ID, in.DispatchID, handoff, &rv, in.CallerSessionID, in.CallerBotID)
}

// Review records an independent reviewer's verdict on an awaiting_verification
// task, enforcing swarm scope, non-self-review, active-dispatch fencing (409
// STALE_DISPATCH), and verifier circuit-breaking.
func (s *Service) Review(ctx context.Context, in ReviewTaskInput) (*VerificationOutcome, error) {
	if in.Verdict != VerdictApproved && in.Verdict != VerdictChangesRequested {
		return nil, errno.ValidationError.WithMessage("verdict must be 'approved' or 'changes_requested'.")
	}
	taskRow, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.verifyReviewScope(ctx, taskRow, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if taskRow.Status != string(SwarmTaskAwaitingVerification) || taskRow.ActiveDispatchID == nil {
		return nil, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q is in status %q, expected %q.", taskRow.ID, taskRow.Status, SwarmTaskAwaitingVerification),
		)
	}

	policy, _, err := loadStoredVerificationPolicy(taskRow)
	if err != nil {
		return nil, err
	}
	var expectedReviewer *string
	if policy != nil {
		expectedReviewer = policy.ReviewerBotID
	}
	updatedReceipt, err := s.verifier.RecordIndependentReview(ctx, RecordReviewInput{
		ReceiptID:             in.ReceiptID,
		ReviewerBotID:         in.ReviewerBotID,
		WorkerBotID:           taskRow.AssignedBotID,
		Verdict:               in.Verdict,
		Notes:                 in.Notes,
		ExpectedTaskID:        taskRow.ID,
		ExpectedDispatchID:    *taskRow.ActiveDispatchID,
		ExpectedReviewerBotID: expectedReviewer,
	})
	if err != nil {
		return nil, err
	}
	wtPath := s.resolveWorktreePath(ctx, taskRow.WorktreeID)
	rv := rowToVerificationReceiptView(updatedReceipt, wtPath, "")

	workerSID := taskRow.CoordinatorSessionID
	if taskRow.AssignedSessionID != nil {
		workerSID = *taskRow.AssignedSessionID
	}
	workerBot := in.ReviewerBotID
	if taskRow.AssignedBotID != nil {
		workerBot = *taskRow.AssignedBotID
	}

	if in.Verdict == VerdictChangesRequested {
		summary := "Independent reviewer requested changes."
		if in.Notes != nil && strings.TrimSpace(*in.Notes) != "" {
			summary = strings.TrimSpace(*in.Notes)
		}
		return s.handleVerificationRejection(ctx, taskRow, *taskRow.ActiveDispatchID, rv, summary, workerSID, workerBot)
	}

	handoff := HandoffPayload{
		SchemaVersion:   "1.0",
		TaskID:          taskRow.ID,
		DispatchID:      *taskRow.ActiveDispatchID,
		Summary:         "Approved by independent reviewer.",
		ChangedFiles:    []HandoffChangedFile{},
		UnresolvedRisks: []string{},
	}
	if taskRow.HandoffPayloadJSON != nil && strings.TrimSpace(*taskRow.HandoffPayloadJSON) != "" {
		if parsed, _, pErr := ValidateHandoffPayload(json.RawMessage(*taskRow.HandoffPayloadJSON)); pErr == nil {
			handoff = parsed
		}
	}
	return s.finalizeVerifiedCompletion(ctx, taskRow.ID, *taskRow.ActiveDispatchID, handoff, &rv, workerSID, workerBot)
}

func (s *Service) finalizeVerifiedCompletion(
	ctx context.Context,
	taskID, dispatchID string,
	handoff HandoffPayload,
	receiptView *VerificationReceiptView,
	workerSID, workerBotID string,
) (*VerificationOutcome, error) {
	var latestReceiptID *string
	if receiptView != nil {
		idCopy := receiptView.ID
		shaCopy := receiptView.HeadSHA
		handoff.VerificationReceiptID = &idCopy
		handoff.HeadSHA = &shaCopy
		latestReceiptID = &idCopy
	}
	resBytes, err := ports.MarshalJSONNoEscape(handoff)
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:          taskID,
		dispatchID:      dispatchID,
		newStatus:       SwarmTaskCompleted,
		resultJSON:      &resStr,
		latestReceiptID: latestReceiptID,
	})
	if err != nil {
		return nil, err
	}
	if !outcome.applied || outcome.dispatch == nil {
		return nil, staleDispatchErr(taskID, dispatchID, outcome.activeDispatchID)
	}
	s.setAutoDispatchSuppressed(outcome.task.ID, false)
	s.releaseExternalLeases(ctx, dispatchID)
	taskView, err := s.hydrateSingleTask(ctx, outcome.task)
	if err != nil {
		return nil, err
	}
	s.dispatchPromotedTasks(ctx, outcome.promotedTaskIDs)
	if _, dagErr := s.EvaluateDAGConvergence(ctx, outcome.task.SwarmID); dagErr != nil {
		s.logger.Warn("swarm: evaluate DAG convergence failed", "swarm_id", outcome.task.SwarmID, "err", dagErr)
	}
	if nErr := s.notifyCoordinatorSettled(ctx, outcome.task, dispatchID, workerSID, workerBotID, SwarmTaskCompleted, &resStr); nErr != nil {
		s.logger.Warn("swarm: notify coordinator settled failed", "task_id", outcome.task.ID, "err", nErr)
	}
	return &VerificationOutcome{
		Task:            taskView,
		Dispatch:        rowToSwarmDispatchView(outcome.dispatch, s.redactor, TaskStatus(outcome.task.Status)),
		Receipt:         receiptView,
		Verdict:         "verified_completed",
		PromotedTaskIDs: outcome.promotedTaskIDs,
	}, nil
}

func (s *Service) handleVerificationRejection(
	ctx context.Context,
	taskRow *model.SwarmTask,
	dispatchID string,
	receiptView VerificationReceiptView,
	failureSummary, callerSID, callerBotID string,
) (*VerificationOutcome, error) {
	nextFailures := taskRow.FailureCount + 1
	maxAttempts := max(int64(1), taskRow.MaxAttempts)
	circuitBroken := nextFailures >= maxAttempts

	conciseSummary := summarizeFailureHeadTail(failureSummary, MaxFailureSummaryRunes)
	rejBytes, err := ports.MarshalJSONNoEscape(struct {
		VerificationReceiptID string `json:"verification_receipt_id"`
		FailureCount          int64  `json:"failure_count"`
		MaxAttempts           int64  `json:"max_attempts"`
		CircuitBroken         bool   `json:"circuit_broken"`
		FailureSummary        string `json:"failure_summary"`
	}{
		VerificationReceiptID: receiptView.ID,
		FailureCount:          nextFailures,
		MaxAttempts:           maxAttempts,
		CircuitBroken:         circuitBroken,
		FailureSummary:        conciseSummary,
	})
	if err != nil {
		return nil, err
	}
	rejStr := string(rejBytes)
	if circuitBroken {
		override := SwarmDispatchCircuitBroken
		outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
			taskID:                 taskRow.ID,
			dispatchID:             dispatchID,
			newStatus:              SwarmTaskFailed,
			resultJSON:             &rejStr,
			incrementFailureCount:  true,
			dispatchStatusOverride: &override,
		})
		if err != nil {
			return nil, err
		}
		if !outcome.applied || outcome.dispatch == nil {
			return nil, staleDispatchErr(taskRow.ID, dispatchID, outcome.activeDispatchID)
		}
		s.releaseExternalLeases(ctx, dispatchID)
		taskView, err := s.hydrateSingleTask(ctx, outcome.task)
		if err != nil {
			return nil, err
		}
		if _, dagErr := s.EvaluateDAGConvergence(ctx, outcome.task.SwarmID); dagErr != nil {
			s.logger.Warn("swarm: evaluate DAG convergence failed", "swarm_id", outcome.task.SwarmID, "err", dagErr)
		}
		if nErr := s.notifyCoordinatorSettled(ctx, outcome.task, dispatchID, callerSID, callerBotID, SwarmTaskFailed, &rejStr); nErr != nil {
			s.logger.Warn("swarm: notify coordinator circuit-broken failed", "task_id", outcome.task.ID, "err", nErr)
		}
		fc := outcome.task.FailureCount
		return &VerificationOutcome{
			Task:            taskView,
			Dispatch:        rowToSwarmDispatchView(outcome.dispatch, s.redactor, TaskStatus(outcome.task.Status)),
			Receipt:         &receiptView,
			Verdict:         "circuit_broken",
			FailureCount:    &fc,
			PromotedTaskIDs: []string{},
		}, nil
	}

	rework, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:                taskRow.ID,
		dispatchID:            dispatchID,
		newStatus:             SwarmTaskReady,
		resultJSON:            &rejStr,
		incrementFailureCount: true,
	})
	if err != nil {
		return nil, err
	}
	if !rework.applied || rework.dispatch == nil {
		return nil, staleDispatchErr(taskRow.ID, dispatchID, rework.activeDispatchID)
	}
	targetBot := callerBotID
	if taskRow.AssignedBotID != nil && *taskRow.AssignedBotID != "" {
		targetBot = *taskRow.AssignedBotID
	}
	coordBot := callerBotID
	if taskRow.OriginBotID != nil && *taskRow.OriginBotID != "" {
		coordBot = *taskRow.OriginBotID
	}
	reason := fmt.Sprintf("Verifier rejected (attempt %d/%d): %s", nextFailures, maxAttempts, conciseSummary)
	reassigned, err := s.Reassign(ctx, ReassignTaskInput{
		TaskID:          taskRow.ID,
		To:              targetBot,
		CallerSessionID: taskRow.CoordinatorSessionID,
		CallerBotID:     coordBot,
		WorktreeID:      taskRow.WorktreeID,
		Reason:          &reason,
		DispatchRun:     true,
	})
	if err != nil {
		return nil, err
	}
	fc := rework.task.FailureCount
	return &VerificationOutcome{
		Task:            reassigned.Task,
		Dispatch:        reassigned.Dispatch,
		Receipt:         &receiptView,
		Verdict:         "rework_dispatched",
		FailureCount:    &fc,
		PromotedTaskIDs: []string{},
	}, nil
}

func (s *Service) prepareSpawnParams(ctx context.Context, in SpawnTaskInput) (spawnPersistParams, routing.ResolvedPeerTarget, error) {
	if strings.TrimSpace(in.Spec.To) == "" || strings.TrimSpace(in.Spec.Title) == "" {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.ValidationError.WithMessage("Swarm spawn requires non-empty 'to' and 'title'.")
	}
	parentDepth, err := s.getParentDepthForSession(ctx, in.CoordinatorSessionID)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	effectiveDepth := max(int64(1), max(in.Depth, parentDepth+1))
	if effectiveDepth > NestedWorkerMaxDepth {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Nested worker depth %d exceeds hard limit %d.", effectiveDepth, NestedWorkerMaxDepth),
		).WithDetails(map[string]string{
			"depth":     strconv.FormatInt(effectiveDepth, 10),
			"max_depth": strconv.Itoa(NestedWorkerMaxDepth),
		})
	}
	policy, policyStr, err := ParseVerificationPolicy(in.Spec.VerificationPolicy)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	policyJSON := ports.CleanOptionalText(&policyStr)
	specJSON, err := ports.NormalizeJSONObject(in.Spec.Spec, false)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	// Preflight target Bot existence BEFORE allocating child worktrees
	// or delegation sessions so rejected spawns leave zero orphan resources.
	if _, err := s.router.LookupTargetBot(ctx, in.Spec.To); err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	resolvedSwarm, err := routing.ResolveCallerSwarmID(ctx, s.db, in.CoordinatorSessionID, in.SwarmID, true)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	workItemStr, err := s.resolveSpawnWorkItem(ctx, in.Spec.WorkItemID, specJSON, in.CoordinatorBotID, resolvedSwarm)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	workItemID := ports.CleanOptionalText(&workItemStr)
	worktreeMode := in.Spec.WorktreeMode
	if worktreeMode == "" {
		worktreeMode = WorktreeModeNewChild
	}
	if err := s.preflightVerificationWorkspace(ctx, in.CoordinatorSessionID, in.Spec.WorktreeID, worktreeMode, policy); err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	effWorktreeStr, err := s.prepareTaskWorktree(ctx, in.CoordinatorSessionID, in.Spec.WorktreeID, worktreeMode, in.Spec.Title)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	effWorktree := ports.CleanOptionalText(&effWorktreeStr)
	if effWorktree == nil && worktreeMode != WorktreeModeNewChild {
		effWorktree = s.lookupSessionWorktreeID(ctx, in.CoordinatorSessionID)
	}
	if policyNeedsWorkspace(policy) {
		if err := s.validateResolvedWorktreeDir(ctx, effWorktree); err != nil {
			return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
		}
	}
	target, err := s.router.Resolve(ctx, routing.ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.Spec.To,
		CallerSessionID:       in.CoordinatorSessionID,
		WorktreeID:            effWorktree,
		DedicatedSession:      true,
		TaskTitle:             in.Spec.Title,
		InheritCallerWorktree: worktreeMode != WorktreeModeNewChild,
	})
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	maxAttempts := in.Spec.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	if maxAttempts > MaxTaskAttempts {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.ValidationError.WithMessage("max_attempts must be between 1 and 10.")
	}
	return spawnPersistParams{
		swarmID:          resolvedSwarm,
		coordinatorSID:   in.CoordinatorSessionID,
		coordinatorBotID: in.CoordinatorBotID,
		title:            strings.TrimSpace(in.Spec.Title),
		specJSON:         string(specJSON),
		assignedBotID:    target.BotID,
		assignedSID:      target.SessionID,
		worktreeID:       effWorktree,
		worktreeMode:     worktreeMode,
		workItemID:       workItemID,
		dependsOnIDs:     cleanStringSlice(in.Spec.DependsOnTaskIDs),
		policyJSON:       policyJSON,
		maxAttempts:      maxAttempts,
		depth:            effectiveDepth,
		dispatchRun:      in.DispatchRun,
		traceparent:      ports.CleanOptionalText(in.Traceparent),
		tracestate:       ports.CleanOptionalText(in.Tracestate),
	}, target, nil
}

func (s *Service) isDispatchStillActiveRunning(ctx context.Context, taskID, dispatchID string) bool {
	tRow, tErr := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Select(s.db.ReaderQuery.SwarmTask.Status, s.db.ReaderQuery.SwarmTask.ActiveDispatchID).
		Where(s.db.ReaderQuery.SwarmTask.ID.Eq(taskID)).
		First()
	if tErr != nil || tRow == nil || tRow.Status != string(SwarmTaskRunning) {
		return false
	}
	if tRow.ActiveDispatchID == nil || strings.TrimSpace(*tRow.ActiveDispatchID) != dispatchID {
		return false
	}
	dRow, dErr := s.db.ReaderQuery.SwarmDispatch.WithContext(ctx).
		Select(s.db.ReaderQuery.SwarmDispatch.Status).
		Where(s.db.ReaderQuery.SwarmDispatch.ID.Eq(dispatchID)).
		First()
	return dErr == nil && dRow != nil && dRow.Status == string(SwarmDispatchRunning)
}

func (s *Service) dispatchToScheduler(
	ctx context.Context,
	task *model.SwarmTask,
	dispatch *model.SwarmDispatch,
	dispatchRun bool,
	msgID string,
) (*string, *string, *model.SwarmDispatch) {
	if !dispatchRun || s.scheduler == nil {
		d := "skipped"
		return nil, &d, dispatch
	}
	// Pre-submit concurrency guard: if the task or dispatch was cancelled or
	// superseded between persistSpawnedTask and here, do not launch a zombie run.
	if !s.isDispatchStillActiveRunning(ctx, task.ID, dispatch.ID) {
		d := "cancelled"
		return nil, &d, dispatch
	}
	originBotID, originBotName := s.resolveTaskOriginIdentity(ctx, task)
	boundary := s.resolveWorkerWorkspaceBoundary(ctx, task, dispatch)
	text := formatSwarmTaskDeliveryText(task, dispatch, originBotID, originBotName, boundary)
	sub, err := s.scheduler.SubmitMessage(ctx, ports.RunSubmissionRequest{
		SessionID:    dispatch.SessionID,
		InputID:      "sdsp:" + dispatch.ID,
		Text:         text,
		SourceKind:   "swarm",
		TriggerKind:  "delegation",
		DeliveryMode: "auto",
		SwarmID:      &task.SwarmID,
		DispatchID:   &dispatch.ID,
		Traceparent:  dispatch.Traceparent,
		Tracestate:   dispatch.Tracestate,
	})
	if err != nil {
		if errors.Is(err, errno.ServerDraining) {
			d := "deferred_draining"
			return nil, &d, dispatch
		}
		s.logger.Warn("swarm: failed to submit dispatch to scheduler", "task_id", task.ID, "dispatch_id", dispatch.ID, "err", err)
		d := "failed"
		return nil, &d, dispatch
	}

	// Post-submit concurrency guard: atomically check that the task/dispatch
	// stayed running while persisting run_id. If a concurrent Cancel/Reassign
	// won the race during SubmitMessage, immediately stop the newly submitted
	// run / purge the queued item so zero zombie worker runs survive.
	cancelledDuringSubmit := false
	if sub.Disposition == "started" && sub.RunID != nil && *sub.RunID != "" {
		if uErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			tRow, tErr := tx.SwarmTask.WithContext(ctx).
				Select(tx.SwarmTask.Status, tx.SwarmTask.ActiveDispatchID).
				Where(tx.SwarmTask.ID.Eq(task.ID)).
				First()
			if tErr != nil {
				return nil, tErr
			}
			if tRow.Status != string(SwarmTaskRunning) || tRow.ActiveDispatchID == nil || *tRow.ActiveDispatchID != dispatch.ID {
				cancelledDuringSubmit = true
				return nil, nil
			}
			info, err := tx.SwarmDispatch.WithContext(ctx).
				Where(
					tx.SwarmDispatch.ID.Eq(dispatch.ID),
					tx.SwarmDispatch.Status.Eq(string(SwarmDispatchRunning)),
				).
				UpdateSimple(tx.SwarmDispatch.RunID.Value(*sub.RunID))
			if err != nil {
				return nil, err
			}
			if info.RowsAffected == 0 {
				cancelledDuringSubmit = true
			}
			return nil, nil
		}); uErr != nil {
			s.logger.Warn("swarm: failed to persist dispatch run_id", "dispatch_id", dispatch.ID, "err", uErr)
		} else if !cancelledDuringSubmit {
			dispatch.RunID = sub.RunID
		}
	} else if !s.isDispatchStillActiveRunning(ctx, task.ID, dispatch.ID) {
		cancelledDuringSubmit = true
	}

	if cancelledDuringSubmit {
		runIDStr := ""
		if sub.RunID != nil {
			runIDStr = strings.TrimSpace(*sub.RunID)
		}
		if canceller := s.runCanceller(); canceller != nil {
			if _, cErr := canceller.CancelDispatchRun(context.WithoutCancel(ctx), dispatch.SessionID, dispatch.ID, runIDStr); cErr != nil {
				s.logger.Warn("swarm: failed to rollback concurrently cancelled dispatch run",
					"task_id", task.ID, "dispatch_id", dispatch.ID, "run_id", runIDStr, "err", cErr)
			}
		}
		d := "cancelled"
		return nil, &d, dispatch
	}
	if msgID != "" {
		now := s.db.NowISO()
		compCtx := context.WithoutCancel(ctx)
		if uErr := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			// Task message has been injected directly into the worker session's
			// dialogue stream/queue; mark it consumed immediately to prevent
			// duplicate visibility in `ello mail inbox`.
			_, err := tx.BotMessage.WithContext(compCtx).
				Where(tx.BotMessage.ID.Eq(msgID), tx.BotMessage.Status.Eq("pending")).
				UpdateSimple(
					tx.BotMessage.Status.Value("consumed"),
					tx.BotMessage.DeliveredAt.Value(now),
					tx.BotMessage.ConsumedAt.Value(now),
				)
			return nil, err
		}); uErr != nil {
			s.logger.Warn("swarm: failed to mark task message consumed", "msg_id", msgID, "err", uErr)
		}
	}
	disp := sub.Disposition
	return sub.RunID, &disp, dispatch
}

func (s *Service) setAutoDispatchSuppressed(taskID string, suppressed bool) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	s.autoMu.Lock()
	if suppressed {
		s.noAutoDispatch[taskID] = struct{}{}
	} else {
		delete(s.noAutoDispatch, taskID)
	}
	s.autoMu.Unlock()
}

func (s *Service) isAutoDispatchSuppressed(taskID string) bool {
	s.autoMu.Lock()
	_, ok := s.noAutoDispatch[taskID]
	s.autoMu.Unlock()
	return ok
}

// dispatchPromotedTasks transitions DAG-promoted ready tasks into running and
// submits their initial dispatches onto the session scheduler unless the task
// was explicitly spawned with DispatchRun=false.
func (s *Service) dispatchPromotedTasks(ctx context.Context, promotedTaskIDs []string) {
	if s.scheduler == nil || len(promotedTaskIDs) == 0 {
		return
	}
	for _, taskID := range promotedTaskIDs {
		if s.isAutoDispatchSuppressed(taskID) {
			continue
		}
		promTask, promDisp, msgID, claimed, err := s.claimPromotedReadyTask(ctx, taskID)
		if err != nil {
			s.logger.Warn("swarm: failed to claim DAG-promoted ready task for dispatch", "task_id", taskID, "err", err)
			continue
		}
		if !claimed || promTask == nil || promDisp == nil {
			continue
		}
		_, _, _ = s.dispatchToScheduler(ctx, promTask, promDisp, true, msgID)
	}
}

func (s *Service) resolveTaskOriginIdentity(ctx context.Context, task *model.SwarmTask) (originBotID, originBotName string) {
	if task == nil {
		return "", ""
	}
	if task.OriginBotID != nil {
		originBotID = strings.TrimSpace(*task.OriginBotID)
	}
	if originBotID == "" && strings.TrimSpace(task.CoordinatorSessionID) != "" && s.db != nil {
		if sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.BotID).
			Where(s.db.ReaderQuery.Session.ID.Eq(task.CoordinatorSessionID)).
			First(); err == nil && sess != nil {
			originBotID = strings.TrimSpace(sess.BotID)
		}
	}
	if originBotID != "" && s.db != nil {
		if bot, err := s.db.ReaderQuery.Bot.WithContext(ctx).
			Select(s.db.ReaderQuery.Bot.Name).
			Where(s.db.ReaderQuery.Bot.ID.Eq(originBotID)).
			First(); err == nil && bot != nil {
			originBotName = sanitizeHeaderHandle(bot.Name)
		}
	}
	return originBotID, originBotName
}

func sanitizeHeaderHandle(name string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "@"))
	if trimmed == "" {
		return ""
	}
	return strings.Join(strings.Fields(trimmed), "-")
}

// formatSwarmTaskDeliveryText renders the `[swarm:task]` wakeup prompt sent to
// a worker session, embedding sender Bot handle, Bot ID, coordinator session ID,
// and the resolved authorized workspace boundary so parallel workers share one
// unambiguous writable directory contract.
func formatSwarmTaskDeliveryText(task *model.SwarmTask, dispatch *model.SwarmDispatch, originBotID, originBotName string, boundary workspaceBoundary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[swarm:task] task_id=%s dispatch_id=%s attempt=%d swarm_id=%s", task.ID, dispatch.ID, dispatch.Attempt, task.SwarmID)
	if handle := sanitizeHeaderHandle(originBotName); handle != "" {
		b.WriteString(" from=")
		b.WriteString(handle)
	}
	if botID := strings.TrimSpace(originBotID); botID != "" {
		b.WriteString(" from_bot_id=")
		b.WriteString(botID)
	}
	if coordSID := strings.TrimSpace(task.CoordinatorSessionID); coordSID != "" {
		b.WriteString(" from_session_id=")
		b.WriteString(coordSID)
	}
	fmt.Fprintf(&b, "\nTitle: %s\nSpec: %s", task.Title, task.SpecJSON)
	b.WriteString(formatWorkspaceBoundaryBlock(boundary))
	return b.String()
}

func (s *Service) notifyCoordinatorSettled(
	ctx context.Context,
	task *model.SwarmTask,
	dispatchID, workerSID, workerBotID string,
	status TaskStatus,
	resultJSON *string,
) error {
	s.emitSwarmSettledActivity(ctx, task, workerSID, workerBotID, status, resultJSON)
	summary := fmt.Sprintf("Swarm task '%s' (task_id=%s, dispatch_id=%s) settled with status=%s.", task.Title, task.ID, dispatchID, status)
	resRaw := json.RawMessage("{}")
	if resultJSON != nil && json.Valid([]byte(*resultJSON)) {
		resRaw = json.RawMessage(*resultJSON)
	}
	payloadBytes, err := ports.MarshalJSONNoEscape(struct {
		TaskID        string          `json:"task_id"`
		DispatchID    string          `json:"dispatch_id"`
		Title         string          `json:"title"`
		Status        string          `json:"status"`
		Result        json.RawMessage `json:"result"`
		Body          string          `json:"body"`
		FromBotID     string          `json:"from_bot_id,omitempty"`
		FromSessionID string          `json:"from_session_id,omitempty"`
	}{
		TaskID:        task.ID,
		DispatchID:    dispatchID,
		Title:         task.Title,
		Status:        string(status),
		Result:        resRaw,
		Body:          summary,
		FromBotID:     workerBotID,
		FromSessionID: workerSID,
	})
	if err != nil {
		return err
	}
	return s.deliverCoordinatorNotification(ctx, task, dispatchID, workerSID, workerBotID, string(payloadBytes))
}

func formatSettledReplyWakeText(row *model.BotMessage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[mail:%s] from=%s msg_id=%s swarm_id=%s", row.Kind, row.FromBotID, row.ID, row.SwarmID)
	if row.FromSessionID != nil {
		if fromSID := strings.TrimSpace(*row.FromSessionID); fromSID != "" {
			b.WriteString(" from_session_id=")
			b.WriteString(fromSID)
		}
	}
	b.WriteByte('\n')
	b.WriteString(row.PayloadJSON)
	return b.String()
}

func (s *Service) getTaskRow(ctx context.Context, taskID string) (*model.SwarmTask, error) {
	row, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.ID.Eq(taskID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Swarm task %q was not found.", taskID))
		}
		return nil, err
	}
	return row, nil
}

func (s *Service) getParentDepthForSession(ctx context.Context, sessionID string) (int64, error) {
	if strings.TrimSpace(sessionID) == "" {
		return 0, nil
	}
	row, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Select(s.db.ReaderQuery.SwarmTask.Depth).
		Where(s.db.ReaderQuery.SwarmTask.AssignedSessionID.Eq(sessionID)).
		Order(s.db.ReaderQuery.SwarmTask.CreatedAt.Desc(), s.db.ReaderQuery.SwarmTask.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return row.Depth, nil
}

func (s *Service) queryTasksBySwarm(
	ctx context.Context,
	swarmID string,
	status *TaskStatus,
	limit, offset int,
) ([]*model.SwarmTask, error) {
	q := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmTask.SwarmID.Eq(swarmID))
	if status != nil && *status != "" {
		switch *status {
		case SwarmTaskPending:
			q = q.Where(s.db.ReaderQuery.SwarmTask.Status.In(string(SwarmTaskPending), string(SwarmTaskReady)))
		default:
			q = q.Where(s.db.ReaderQuery.SwarmTask.Status.Eq(string(*status)))
		}
	}
	return q.Order(
		s.db.ReaderQuery.SwarmTask.UpdatedAt.Desc(),
		s.db.ReaderQuery.SwarmTask.ID.Desc(),
	).Offset(offset).Limit(limit).Find()
}

func (s *Service) queryDispatchesBySwarm(ctx context.Context, swarmID string, limit int) ([]*model.SwarmDispatch, error) {
	var rows []*model.SwarmDispatch
	err := s.db.ReaderDB.WithContext(ctx).
		Table("swarm_dispatches").
		Joins("JOIN swarm_tasks ON swarm_tasks.id = swarm_dispatches.task_id").
		Where("swarm_tasks.swarm_id = ?", swarmID).
		Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func (s *Service) hydrateTasks(ctx context.Context, rows []*model.SwarmTask) ([]TaskView, error) {
	if len(rows) == 0 {
		return []TaskView{}, nil
	}
	maps := taskHydrationMaps{
		sessionBotIDs:         make(map[string]string),
		botNames:              make(map[string]string),
		worktreeBranches:      make(map[string]string),
		dispatchProgressNotes: make(map[string]string),
		activeReceiptIDs:      make(map[string]string),
		dispatchRunStatus:     make(map[string]string),
		queuedDispatchIDs:     make(map[string]bool),
		activeRunStatus:       make(map[string]string),
		queuedSessionIDs:      make(map[string]bool),
		pendingApprovalCounts: make(map[string]int),
		pendingApprovals:      make(map[string][]PendingApprovalSummary),
		sessionLastActivity:   make(map[string]string),
	}
	missingOriginSIDs := make([]string, 0)
	botIDSet := make(map[string]struct{})
	wtIDSet := make(map[string]struct{})
	activeDispIDSet := make(map[string]struct{})
	assignedSIDSet := make(map[string]struct{})
	awaitingTaskIDs := make([]string, 0)
	awaitingDispByTask := make(map[string]string)
	for _, r := range rows {
		if r.OriginBotID == nil {
			missingOriginSIDs = append(missingOriginSIDs, r.CoordinatorSessionID)
		} else {
			botIDSet[*r.OriginBotID] = struct{}{}
		}
		if r.AssignedBotID != nil {
			botIDSet[*r.AssignedBotID] = struct{}{}
		}
		if r.WorktreeID != nil {
			wtIDSet[*r.WorktreeID] = struct{}{}
		}
		if r.ActiveDispatchID != nil && strings.TrimSpace(*r.ActiveDispatchID) != "" {
			dispID := strings.TrimSpace(*r.ActiveDispatchID)
			activeDispIDSet[dispID] = struct{}{}
			if r.Status == string(SwarmTaskAwaitingVerification) {
				awaitingTaskIDs = append(awaitingTaskIDs, r.ID)
				awaitingDispByTask[r.ID] = dispID
			}
		}
		if r.AssignedSessionID != nil && strings.TrimSpace(*r.AssignedSessionID) != "" {
			assignedSIDSet[*r.AssignedSessionID] = struct{}{}
		}
	}
	if len(missingOriginSIDs) > 0 {
		sessRows, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.BotID).
			Where(s.db.ReaderQuery.Session.ID.In(missingOriginSIDs...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, sr := range sessRows {
			maps.sessionBotIDs[sr.ID] = sr.BotID
			botIDSet[sr.BotID] = struct{}{}
		}
	}
	if len(botIDSet) > 0 {
		botRows, err := s.db.ReaderQuery.Bot.WithContext(ctx).
			Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
			Where(s.db.ReaderQuery.Bot.ID.In(mapKeys(botIDSet)...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, br := range botRows {
			maps.botNames[br.ID] = br.Name
		}
	}
	if len(wtIDSet) > 0 {
		wtRows, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
			Select(s.db.ReaderQuery.Worktree.ID, s.db.ReaderQuery.Worktree.Branch).
			Where(s.db.ReaderQuery.Worktree.ID.In(mapKeys(wtIDSet)...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, wr := range wtRows {
			maps.worktreeBranches[wr.ID] = wr.Branch
		}
	}
	if len(activeDispIDSet) > 0 {
		dispRows, err := s.db.ReaderQuery.SwarmDispatch.WithContext(ctx).
			Select(s.db.ReaderQuery.SwarmDispatch.ID, s.db.ReaderQuery.SwarmDispatch.ProgressNote).
			Where(s.db.ReaderQuery.SwarmDispatch.ID.In(mapKeys(activeDispIDSet)...)).
			Find()
		if err != nil {
			return nil, err
		}
		for _, dr := range dispRows {
			if dr.ProgressNote != nil && strings.TrimSpace(*dr.ProgressNote) != "" {
				maps.dispatchProgressNotes[dr.ID] = strings.TrimSpace(*dr.ProgressNote)
			}
		}
	}
	if len(awaitingTaskIDs) > 0 {
		vr := s.db.ReaderQuery.VerificationReceipt
		receiptRows, err := vr.WithContext(ctx).
			Select(vr.ID, vr.TaskID, vr.DispatchID).
			Where(vr.TaskID.In(awaitingTaskIDs...), vr.ReviewVerdict.IsNull()).
			Order(vr.VerifiedAt.Desc(), vr.ID.Desc()).
			Find()
		if err != nil {
			return nil, err
		}
		for _, rr := range receiptRows {
			if _, already := maps.activeReceiptIDs[rr.TaskID]; already {
				continue
			}
			if expectedDisp, ok := awaitingDispByTask[rr.TaskID]; ok && rr.DispatchID == expectedDisp {
				maps.activeReceiptIDs[rr.TaskID] = rr.ID
			}
		}
	}
	if len(assignedSIDSet) > 0 || len(activeDispIDSet) > 0 {
		if err := s.hydrateAssignedSessionDiagnostics(ctx, mapKeys(assignedSIDSet), mapKeys(activeDispIDSet), &maps); err != nil {
			return nil, err
		}
	}
	views := make([]TaskView, len(rows))
	for i, row := range rows {
		originID, originName, assignedName, wtBranch := maps.resolve(row)
		var dispProgress *string
		if row.ActiveDispatchID != nil {
			if note, ok := maps.dispatchProgressNotes[*row.ActiveDispatchID]; ok {
				n := note
				dispProgress = &n
			}
		}
		var activeReceipt *string
		if rid, ok := maps.activeReceiptIDs[row.ID]; ok && rid != "" {
			ridCopy := rid
			activeReceipt = &ridCopy
		}
		runtimeDiag := maps.resolveRuntime(row)
		views[i] = rowToSwarmTaskView(row, s.redactor, originID, originName, assignedName, wtBranch, dispProgress, activeReceipt, runtimeDiag)
	}
	return views, nil
}

// hydrateAssignedSessionDiagnostics batch-queries active runs, pending queued
// run_queue_items, pending user approval inbox items, and latest activity
// timestamps across all assigned Swarm sessions in O(1) SQLite queries.
func (s *Service) hydrateAssignedSessionDiagnostics(ctx context.Context, sessionIDs, activeDispatchIDs []string, maps *taskHydrationMaps) error {
	recordActivity := func(sid, ts string) {
		if t := strings.TrimSpace(ts); t != "" && t > maps.sessionLastActivity[sid] {
			maps.sessionLastActivity[sid] = t
		}
	}

	// 1. Batch-load active runs per session and per active dispatch.
	activeStatuses := []string{"waiting_for_user", "running", "waiting_for_peer", "queued"}
	if len(sessionIDs) > 0 {
		var activeRuns []*model.Run
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.Run{}).
			Select("session_id, dispatch_id, status").
			Where("session_id IN ? AND status IN ?", sessionIDs, activeStatuses).
			Order("created_at DESC, id DESC").
			Find(&activeRuns).Error; err != nil {
			return err
		}
		for _, r := range activeRuns {
			prev := maps.activeRunStatus[r.SessionID]
			if ports.ActiveRunStatusPriority(r.Status) > ports.ActiveRunStatusPriority(prev) {
				maps.activeRunStatus[r.SessionID] = r.Status
			}
			if r.DispatchID != nil && strings.TrimSpace(*r.DispatchID) != "" {
				did := strings.TrimSpace(*r.DispatchID)
				prevDisp := maps.dispatchRunStatus[did]
				if ports.ActiveRunStatusPriority(r.Status) > ports.ActiveRunStatusPriority(prevDisp) {
					maps.dispatchRunStatus[did] = r.Status
				}
			}
		}
	}
	if len(activeDispatchIDs) > 0 {
		var dispRuns []*model.Run
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.Run{}).
			Select("dispatch_id, status").
			Where("dispatch_id IN ? AND status IN ?", activeDispatchIDs, activeStatuses).
			Order("created_at DESC, id DESC").
			Find(&dispRuns).Error; err != nil {
			return err
		}
		for _, r := range dispRuns {
			if r.DispatchID != nil && strings.TrimSpace(*r.DispatchID) != "" {
				did := strings.TrimSpace(*r.DispatchID)
				prevDisp := maps.dispatchRunStatus[did]
				if ports.ActiveRunStatusPriority(r.Status) > ports.ActiveRunStatusPriority(prevDisp) {
					maps.dispatchRunStatus[did] = r.Status
				}
			}
		}
	}

	// 1b. Batch-load pending run_queue_items (queued/steering) so tasks waiting
	// behind a busy worker or concurrency cap expose active_run_status="queued".
	queueStatuses := []string{"queued", "steering"}
	if len(sessionIDs) > 0 {
		var queuedRows []*model.RunQueueItem
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.RunQueueItem{}).
			Select("session_id, dispatch_id").
			Where("session_id IN ? AND status IN ?", sessionIDs, queueStatuses).
			Find(&queuedRows).Error; err != nil {
			return err
		}
		for _, qr := range queuedRows {
			maps.queuedSessionIDs[qr.SessionID] = true
			if qr.DispatchID != nil && strings.TrimSpace(*qr.DispatchID) != "" {
				maps.queuedDispatchIDs[strings.TrimSpace(*qr.DispatchID)] = true
			}
		}
	}
	if len(activeDispatchIDs) > 0 {
		var dispQueuedRows []*model.RunQueueItem
		if err := s.db.ReaderDB.WithContext(ctx).
			Model(&model.RunQueueItem{}).
			Select("session_id, dispatch_id").
			Where("dispatch_id IN ? AND status IN ?", activeDispatchIDs, queueStatuses).
			Find(&dispQueuedRows).Error; err != nil {
			return err
		}
		for _, qr := range dispQueuedRows {
			maps.queuedSessionIDs[qr.SessionID] = true
			if qr.DispatchID != nil && strings.TrimSpace(*qr.DispatchID) != "" {
				maps.queuedDispatchIDs[strings.TrimSpace(*qr.DispatchID)] = true
			}
		}
	}

	if len(sessionIDs) == 0 {
		return nil
	}

	// 2. Batch-load pending blocking approval cards per session.
	var pendingInboxes []*model.InboxItem
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Select("id, session_id, kind, title, summary, created_at").
		Where("session_id IN ? AND state = ? AND kind IN ?", sessionIDs, "pending", ports.BlockingApprovalInboxKinds()).
		Order("created_at ASC, id ASC").
		Find(&pendingInboxes).Error; err != nil {
		return err
	}
	for _, item := range pendingInboxes {
		if item.SessionID == nil || *item.SessionID == "" {
			continue
		}
		sid := *item.SessionID
		maps.pendingApprovalCounts[sid]++
		if len(maps.pendingApprovals[sid]) < ports.MaxPendingApprovalSummaries {
			title := item.Title
			if s.redactor != nil {
				title = s.redactor.RedactText(title)
			}
			maps.pendingApprovals[sid] = append(maps.pendingApprovals[sid], PendingApprovalSummary{
				ID:        item.ID,
				Kind:      item.Kind,
				Title:     title,
				Summary:   ports.SanitizePendingApprovalSummary(item.Summary, s.redactor),
				CreatedAt: item.CreatedAt,
			})
		}
		recordActivity(sid, item.CreatedAt)
	}

	// 3. Batch-load latest timestamps from sessions, session_nodes, and runs.
	var sessUpdated []struct {
		ID        string `gorm:"column:id"`
		UpdatedAt string `gorm:"column:updated_at"`
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("sessions").
		Select("id, updated_at").
		Where("id IN ?", sessionIDs).
		Find(&sessUpdated).Error; err != nil {
		return err
	}
	for _, row := range sessUpdated {
		recordActivity(row.ID, row.UpdatedAt)
	}

	type sessionMaxTS struct {
		SessionID string `gorm:"column:session_id"`
		MaxTS     string `gorm:"column:max_ts"`
	}
	var nodeMaxes []sessionMaxTS
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("session_nodes").
		Select("session_id, MAX(created_at) AS max_ts").
		Where("session_id IN ?", sessionIDs).
		Group("session_id").
		Find(&nodeMaxes).Error; err != nil {
		return err
	}
	for _, row := range nodeMaxes {
		recordActivity(row.SessionID, row.MaxTS)
	}

	var runMaxes []sessionMaxTS
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("runs").
		Select("session_id, MAX(COALESCE(ended_at, started_at, created_at)) AS max_ts").
		Where("session_id IN ?", sessionIDs).
		Group("session_id").
		Find(&runMaxes).Error; err != nil {
		return err
	}
	for _, row := range runMaxes {
		recordActivity(row.SessionID, row.MaxTS)
	}

	return nil
}

func (s *Service) hydrateSingleTask(ctx context.Context, row *model.SwarmTask) (TaskView, error) {
	views, err := s.hydrateTasks(ctx, []*model.SwarmTask{row})
	if err != nil {
		return TaskView{}, err
	}
	return views[0], nil
}

func (s *Service) resolveSpawnWorkItem(
	ctx context.Context,
	explicitID *string,
	specJSON json.RawMessage,
	coordinatorBotID, swarmID string,
) (string, error) {
	resolved := ports.CleanOptionalText(explicitID)
	fromSpec := false
	if resolved == nil {
		var specMeta struct {
			WorkItemID string `json:"work_item_id"`
			ItemID     string `json:"item_id"`
		}
		if err := json.Unmarshal(specJSON, &specMeta); err == nil {
			if w := strings.TrimSpace(specMeta.WorkItemID); w != "" {
				resolved = &w
				fromSpec = true
			} else if id := strings.TrimSpace(specMeta.ItemID); strings.HasPrefix(id, constants.PrefixWorkItem) {
				resolved = &id
				fromSpec = true
			}
		}
	}
	if resolved == nil {
		return "", nil
	}
	item, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
		Where(s.db.ReaderQuery.WorkItem.ID.Eq(*resolved)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if fromSpec {
				return "", nil
			}
			return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", *resolved))
		}
		return "", err
	}
	allowed, err := s.coordinatorCanAccessWorkItem(ctx, item, coordinatorBotID, swarmID)
	if err != nil {
		return "", err
	}
	if allowed {
		return *resolved, nil
	}
	if fromSpec {
		return "", nil
	}
	return "", errno.WorkItemScopeForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to bind work item %q.", coordinatorBotID, *resolved),
	)
}

func (s *Service) coordinatorCanAccessWorkItem(ctx context.Context, item *model.WorkItem, botID, swarmID string) (bool, error) {
	if item.OwnerBotID == botID || (item.OriginBotID != nil && *item.OriginBotID == botID) {
		return true, nil
	}
	if item.ParentItemID != nil {
		parent, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItem.ID.Eq(*item.ParentItemID)).
			First()
		if err == nil && (parent.OwnerBotID == botID || (parent.OriginBotID != nil && *parent.OriginBotID == botID)) {
			return true, nil
		}
	}
	if item.SwarmTaskID != nil {
		t, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
			Where(s.db.ReaderQuery.SwarmTask.ID.Eq(*item.SwarmTaskID)).
			First()
		if err == nil && t.SwarmID == swarmID {
			return true, nil
		}
	}
	cnt, err := s.db.ReaderQuery.SwarmTask.WithContext(ctx).
		Where(
			s.db.ReaderQuery.SwarmTask.WorkItemID.Eq(item.ID),
			s.db.ReaderQuery.SwarmTask.SwarmID.Eq(swarmID),
		).
		Count()
	return cnt > 0, err
}

func (s *Service) preflightVerificationWorkspace(
	ctx context.Context,
	coordinatorSID string,
	explicitWT *string,
	mode WorktreeMode,
	policy *VerificationPolicy,
) error {
	if !policyNeedsWorkspace(policy) {
		return nil
	}
	const workspaceHint = "Bind a valid worktree via --worktree-id <wt_id> (or spawn from a project/worktree-bound session with --worktree-mode new_child|existing_exclusive|existing_shared_readonly), or pass --verification-policy '{\"require_clean_git\":false}' without command/expected_outputs for non-workspace tasks."
	if clean := ports.CleanOptionalText(explicitWT); clean != nil {
		return s.validateResolvedWorktreeDir(ctx, clean)
	}
	caller, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(coordinatorSID)).
		First()
	if err != nil {
		return errno.ValidationError.WithMessage(
			"verification_policy requires a valid working directory/worktree, but no worktree is bound to this spawn.",
		).WithDetails(map[string]string{
			"field":      "verification_policy",
			"usage_hint": workspaceHint,
		})
	}
	if mode == WorktreeModeNewChild {
		if caller.ProjectID == nil || strings.TrimSpace(*caller.ProjectID) == "" || s.worktrees == nil {
			return errno.ValidationError.WithMessage(
				"verification_policy requires a valid working directory/worktree, but no --worktree-id was supplied and the caller session has no project for new_child worktree creation.",
			).WithDetails(map[string]string{
				"field":      "verification_policy",
				"usage_hint": workspaceHint,
			})
		}
		return nil
	}
	if caller.WorktreeID == nil || strings.TrimSpace(*caller.WorktreeID) == "" {
		return errno.ValidationError.WithMessage(
			"verification_policy requires a valid working directory/worktree, but neither --worktree-id nor a session worktree is bound.",
		).WithDetails(map[string]string{
			"field":      "verification_policy",
			"usage_hint": workspaceHint,
		})
	}
	return s.validateResolvedWorktreeDir(ctx, caller.WorktreeID)
}

func (s *Service) validateResolvedWorktreeDir(ctx context.Context, wtID *string) error {
	const workspaceHint = "Bind an existing, accessible worktree via --worktree-id <wt_id> or spawn from a project-bound session."
	if wtID == nil || strings.TrimSpace(*wtID) == "" {
		return errno.ValidationError.WithMessage(
			"verification_policy requires a valid working directory/worktree, but no worktree was resolved.",
		).WithDetails(map[string]string{
			"field":      "worktree_id",
			"usage_hint": workspaceHint,
		})
	}
	wtPath := strings.TrimSpace(s.resolveWorktreePath(ctx, wtID))
	if wtPath == "" {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Worktree %q required by verification_policy was not found.", *wtID),
		).WithDetails(map[string]string{
			"field":       "worktree_id",
			"worktree_id": *wtID,
			"usage_hint":  workspaceHint,
		})
	}
	if _, err := safefs.ValidateRootDir(wtPath); err != nil {
		return errno.ValidationError.WithMessage(
			fmt.Sprintf("Worktree %q directory %q is missing or invalid for verification_policy: %v", *wtID, wtPath, err),
		).WithDetails(map[string]string{
			"field":       "worktree_id",
			"worktree_id": *wtID,
			"usage_hint":  workspaceHint,
		})
	}
	return nil
}

func (s *Service) lookupSessionWorktreeID(ctx context.Context, sessionID string) *string {
	if strings.TrimSpace(sessionID) == "" || s.db == nil {
		return nil
	}
	sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.WorktreeID).
		Where(s.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil || sess == nil {
		return nil
	}
	return ports.CleanOptionalText(sess.WorktreeID)
}

func (s *Service) prepareTaskWorktree(
	ctx context.Context,
	coordinatorSID string,
	explicitWT *string,
	mode WorktreeMode,
	title string,
) (string, error) {
	if clean := ports.CleanOptionalText(explicitWT); clean != nil {
		return *clean, nil
	}
	if mode != WorktreeModeNewChild || s.worktrees == nil {
		return "", nil
	}
	caller, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(coordinatorSID)).
		First()
	if err != nil || caller.ProjectID == nil {
		return "", nil
	}
	suffixID, err := constants.NewPrefixedID(constants.PrefixWorktree)
	if err != nil {
		return "", err
	}
	suffix := strings.ToLower(suffixID)
	if len(suffix) > 8 {
		suffix = suffix[len(suffix)-8:]
	}
	branch := fmt.Sprintf("ello/%s-%s", slugifyTitle(title), suffix)
	createdID, err := s.worktrees.CreateChildWorktree(ctx, *caller.ProjectID, caller.WorktreeID, branch, ports.TruncateRunes(title, 60))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(createdID), nil
}

func (s *Service) verifyTaskMutationScope(ctx context.Context, task *model.SwarmTask, callerSID string, expectedSwarm *string) error {
	if expectedSwarm != nil && strings.TrimSpace(*expectedSwarm) != "" && task.SwarmID != strings.TrimSpace(*expectedSwarm) {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Task %q belongs to swarm %q, not %q.", task.ID, task.SwarmID, *expectedSwarm),
		)
	}
	if task.CoordinatorSessionID == callerSID {
		return nil
	}
	bound, err := routing.FindSwarmIDForSession(ctx, s.db, callerSID)
	if err != nil {
		return err
	}
	if bound != task.SwarmID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Session %q does not belong to swarm %q.", callerSID, task.SwarmID),
		)
	}
	return nil
}

func (s *Service) verifyDispatchReportScope(
	ctx context.Context,
	taskID, dispatchID, callerSID, callerBotID string,
	callerDispatchID, expectedSwarmID *string,
) error {
	if callerDispatchID != nil && strings.TrimSpace(*callerDispatchID) != "" && strings.TrimSpace(*callerDispatchID) != dispatchID {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Run token is scoped to dispatch %q, cannot report for %q.", *callerDispatchID, dispatchID),
		)
	}
	taskRow, err := s.getTaskRow(ctx, taskID)
	if err != nil {
		return err
	}
	// Always verify caller Swarm membership BEFORE inspecting dispatch_id so
	// cross-swarm probes receive 403 SWARM_SCOPE_FORBIDDEN and can never learn
	// the task's active_dispatch_id via 409 STALE_DISPATCH.
	if err := s.verifyTaskMutationScope(ctx, taskRow, callerSID, expectedSwarmID); err != nil {
		return err
	}
	dispRow, err := s.db.ReaderQuery.SwarmDispatch.WithContext(ctx).
		Where(s.db.ReaderQuery.SwarmDispatch.ID.Eq(dispatchID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if dispRow.TaskID != taskID {
		return nil
	}
	isOwner := dispRow.BotID == callerBotID && dispRow.SessionID == callerSID
	isCoordinator := taskRow.CoordinatorSessionID == callerSID
	if !isOwner && !isCoordinator {
		return errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Caller session %q is not authorized to report dispatch %q.", callerSID, dispatchID),
		)
	}
	return nil
}

func (s *Service) verifyReviewScope(ctx context.Context, task *model.SwarmTask, callerSID string, expectedSwarm *string) error {
	if expectedSwarm != nil && strings.TrimSpace(*expectedSwarm) != "" {
		if task.SwarmID != strings.TrimSpace(*expectedSwarm) {
			return errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Reviewer swarm %q cannot review task %q in swarm %q.", *expectedSwarm, task.ID, task.SwarmID),
			)
		}
		return nil
	}
	if callerSID != "" {
		bound, err := routing.FindSwarmIDForSession(ctx, s.db, callerSID)
		if err != nil {
			return err
		}
		if bound != "" && bound != task.SwarmID {
			return errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Session %q belongs to swarm %q, not %q.", callerSID, bound, task.SwarmID),
			)
		}
	}
	return nil
}

func (s *Service) resolveWorktreePath(ctx context.Context, wtID *string) string {
	if wtID == nil || strings.TrimSpace(*wtID) == "" {
		return ""
	}
	wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
		Where(s.db.ReaderQuery.Worktree.ID.Eq(*wtID)).
		First()
	if err != nil {
		return ""
	}
	return wt.Path
}

func (s *Service) releaseExternalLeases(ctx context.Context, dispatchID string) {
	if s.worktrees == nil {
		return
	}
	if err := s.worktrees.ReleaseDispatchLeases(ctx, dispatchID); err != nil {
		s.logger.Warn("swarm: failed to release external worktree leases", "dispatch_id", dispatchID, "err", err)
	}
}

func (s *Service) emitSwarmActivity(ctx context.Context, sessionID string, ev sessjournal.SessionActivityEvent) {
	pub := s.activityPublisher()
	if pub == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(ev.TargetID) == "" {
		return
	}
	if _, err := pub.PublishActivity(ctx, sessionID, ev, nil); err != nil {
		s.logger.Warn("swarm: failed to publish session.activity notice",
			"session_id", sessionID, "activity_id", ev.ActivityID, "state", ev.State, "err", err)
	}
}

func (s *Service) emitSwarmSettledActivity(
	ctx context.Context,
	task *model.SwarmTask,
	workerSID, workerBotID string,
	status TaskStatus,
	resultJSON *string,
) {
	if task == nil || strings.TrimSpace(task.CoordinatorSessionID) == "" {
		return
	}
	targetSID := strings.TrimSpace(workerSID)
	if targetSID == "" && task.AssignedSessionID != nil {
		targetSID = strings.TrimSpace(*task.AssignedSessionID)
	}
	botID := strings.TrimSpace(workerBotID)
	if botID == "" && task.AssignedBotID != nil {
		botID = strings.TrimSpace(*task.AssignedBotID)
	}
	workerName := s.lookupBotDisplayName(ctx, botID)
	summaryText := task.Title
	if resultJSON != nil && strings.TrimSpace(*resultJSON) != "" {
		var body struct {
			Summary        string `json:"summary"`
			FailureSummary string `json:"failure_summary"`
		}
		if json.Unmarshal([]byte(*resultJSON), &body) == nil {
			if trimmed := strings.TrimSpace(body.Summary); trimmed != "" {
				summaryText = trimmed
			} else if trimmed := strings.TrimSpace(body.FailureSummary); trimmed != "" {
				summaryText = trimmed
			}
		}
	}
	s.emitSwarmActivity(ctx, task.CoordinatorSessionID, sessjournal.SessionActivityEvent{
		ActivityID:   "swarm:" + task.ID,
		Domain:       sessjournal.ActivityDomainSwarm,
		Verb:         sessjournal.ActivityVerbSpawned,
		EntityID:     task.ID,
		State:        string(status),
		SubjectLabel: workerName,
		Summary:      s.summarizeSwarmText(summaryText, task.Title),
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     targetSID,
	})
}

func (s *Service) lookupBotDisplayName(ctx context.Context, botID string) string {
	if strings.TrimSpace(botID) == "" || s.db == nil {
		return strings.TrimLeft(strings.TrimSpace(botID), "@")
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Select(s.db.ReaderQuery.Bot.Name).
		Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).
		First()
	if err == nil && row != nil && strings.TrimSpace(row.Name) != "" {
		return strings.TrimLeft(strings.TrimSpace(row.Name), "@")
	}
	return strings.TrimLeft(strings.TrimSpace(botID), "@")
}

func (s *Service) summarizeSwarmText(raw, fallback string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		text = fallback
	}
	if s.redactor != nil {
		text = s.redactor.RedactText(text)
	}
	return ports.TruncateRunes(strings.Join(strings.Fields(text), " "), 160)
}
