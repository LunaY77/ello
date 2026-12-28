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
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/page"
)

// Option customizes optional dependencies on Service.
type Option func(*Service)

// WithSwarmScheduler attaches a RunSchedulerPort for waking assigned workers.
func WithSwarmScheduler(sched ports.RunSchedulerPort) Option {
	return func(s *Service) { s.scheduler = sched }
}

// WithSwarmRunCanceller attaches an explicit RunCancelPort for stopping active
// or queued worker runs on Cancel.
func WithSwarmRunCanceller(c ports.RunCancelPort) Option {
	return func(s *Service) { s.canceller = c }
}

// WithSwarmWorktreePort attaches a WorktreePort for optional child worktrees and leases.
func WithSwarmWorktreePort(wt ports.WorktreePort) Option {
	return func(s *Service) { s.worktrees = wt }
}

// WithSwarmEvents is a compatibility no-op option; domain SSE broadcasts are
// emitted solely via DBPair's post-commit Outbox listener.
func WithSwarmEvents(_ ports.EventPublisher) Option {
	return func(*Service) {}
}

// WithSwarmRedactor overrides the default SecretRedactor on Service.
func WithSwarmRedactor(r ports.SecretRedactor) Option {
	return func(s *Service) {
		if r != nil {
			s.redactor = r
		}
	}
}

// WithSwarmRouter shares an existing ScopedBotRouter across Delegate and Mailbox.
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

// WithSwarmActivityPublisher attaches an optional session.activity publisher.
func WithSwarmActivityPublisher(pub sessjournal.ActivityPublisher) Option {
	return func(s *Service) { s.activity = pub }
}

// WithSwarmModelValidator attaches a ModelPoolValidator used to validate
// session-level model overrides against the owner's configured model pool.
func WithSwarmModelValidator(v ports.ModelPoolValidator) Option {
	return func(s *Service) { s.modelValidator = v }
}

// WithSwarmEventWaits attaches a persistent EventWaitResolver so delegations
// can arm one-shot timeout waits and resolve them atomically on settlement.
func WithSwarmEventWaits(ew ports.EventWaitResolver) Option {
	return func(s *Service) { s.eventWaits = ew }
}

// PeerTaskSyncHook atomically records reverse peer_outbox updates inside
// fencedUpdateTask's WriteTx whenever an inbound federated task updates status
// or progress, and triggers asynchronous outbox draining after commit.
type PeerTaskSyncHook interface {
	NotifyTaskUpdatedInTx(ctx context.Context, tx *query.Query, task *model.DelegationTask, disp *model.DelegationDispatch, nowISO string) (peerID string, err error)
	TriggerOutboxDrain(ctx context.Context, peerID string)
}

// Service manages multi-bot delegation lifecycle, active_dispatch_id fencing,
// optional worktree leases, session-level runtime overrides, 3-tier Followup
// continuation, strong cancel, and atomic event_waits settlement.
type Service struct {
	db             *dal.DBPair
	router         *routing.ScopedBotRouter
	scheduler      ports.RunSchedulerPort
	canceller      ports.RunCancelPort
	worktrees      ports.WorktreePort
	redactor       ports.SecretRedactor
	logger         *slog.Logger
	modelValidator ports.ModelPoolValidator
	eventWaits     ports.EventWaitResolver

	activityMu sync.RWMutex
	activity   sessjournal.ActivityPublisher

	peerSyncMu sync.RWMutex
	peerSync   PeerTaskSyncHook

	taskWaiters *swarmTaskWaiterRegistry
}

// SetPeerSyncHook registers the cross-peer reverse synchronization hook.
func (s *Service) SetPeerSyncHook(hook PeerTaskSyncHook) {
	if s == nil {
		return
	}
	s.peerSyncMu.Lock()
	s.peerSync = hook
	s.peerSyncMu.Unlock()
}

func (s *Service) peerSyncHook() PeerTaskSyncHook {
	if s == nil {
		return nil
	}
	s.peerSyncMu.RLock()
	h := s.peerSync
	s.peerSyncMu.RUnlock()
	return h
}

// NotifyExternalTaskState wakes in-process `ello delegate wait` waiters and, on
// terminal settlement, delivers the coordinator notification for an outbound
// cross-peer shadow delegation task updated by an inbound peer.delegate.event.
func (s *Service) NotifyExternalTaskState(
	ctx context.Context,
	task *model.DelegationTask,
	dispatchID, remoteBotLabel string,
	status TaskStatus,
	resultJSON *string,
) {
	if s == nil || task == nil {
		return
	}
	if status == SwarmTaskCompleted || status == SwarmTaskFailed {
		if err := s.notifyCoordinatorSettled(ctx, task, dispatchID, "", remoteBotLabel, status, resultJSON); err != nil {
			s.logger.Warn("swarm: notify coordinator settled on external peer event failed", "task_id", task.ID, "err", err)
		}
		return
	}
	_, _ = s.wakeTaskWaiters(task, status, "")
}

// HydrateSingleTask converts a persisted DelegationTask row into a hydrated TaskView.
func (s *Service) HydrateSingleTask(ctx context.Context, row *model.DelegationTask) (TaskView, error) {
	return s.hydrateSingleTask(ctx, row)
}

// SetActivityPublisher attaches or replaces the session.activity publisher.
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
		db:          db,
		router:      routing.NewScopedBotRouter(db),
		redactor:    eventbus.NewSecretRedactor(),
		logger:      slog.Default(),
		taskWaiters: newSwarmTaskWaiterRegistry(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Spawn starts a new delegation task addressed to a Bot (`--to bot:<name>`),
// optionally locking a Git worktree, applying session-level harness/model/
// thinking overrides, arming a persistent event_wait when WaitTimeout > 0, and
// waking the worker session.
func (s *Service) Spawn(ctx context.Context, in SpawnTaskInput) (*SpawnResult, error) {
	params, target, err := s.prepareSpawnParams(ctx, in)
	if err != nil {
		return nil, err
	}
	taskRow, dispatchRow, msgRow, eventWaitID, err := s.persistSpawnedTask(ctx, params)
	if err != nil {
		return nil, err
	}
	if eventWaitID != nil && s.eventWaits != nil {
		s.eventWaits.NotifyDeadlineScheduled()
	}
	taskView, err := s.hydrateSingleTask(ctx, taskRow)
	if err != nil {
		return nil, err
	}

	shouldDispatch := in.DispatchRun && taskRow.Status == string(SwarmTaskRunning)
	wokeRunID, disposition, dispatchRow := s.dispatchToScheduler(ctx, taskRow, dispatchRow, shouldDispatch, msgRow, "")

	s.emitSwarmActivity(ctx, in.CoordinatorSessionID, sessjournal.SessionActivityEvent{
		ActivityID:   "swarm:" + taskRow.ID,
		Domain:       sessjournal.ActivityDomainSwarm,
		Verb:         sessjournal.ActivityVerbSpawned,
		EntityID:     taskRow.ID,
		State:        string(taskView.Status),
		SubjectLabel: target.BotName,
		Summary:      s.summarizeSwarmText(taskRow.Title, "Delegated task"),
		TargetKind:   sessjournal.ActivityTargetSession,
		TargetID:     target.SessionID,
	})

	return &SpawnResult{
		Task:                taskView,
		Dispatch:            rowToSwarmDispatchView(dispatchRow, s.redactor, TaskStatus(taskRow.Status)),
		Target:              target,
		WokeRunID:           wokeRunID,
		DeliveryDisposition: disposition,
		SessionReuseMode:    SessionReuseFreshBlank,
		EventWaitID:         eventWaitID,
	}, nil
}

// SpawnBatch starts multiple delegation tasks sharing one coordination scope.
func (s *Service) SpawnBatch(ctx context.Context, in SpawnBatchInput) ([]SpawnResult, error) {
	if len(in.Items) == 0 {
		return []SpawnResult{}, nil
	}
	if len(in.Items) > 100 {
		return nil, errno.ValidationError.WithMessage("Batch delegation supports at most 100 items.")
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
			WaitTimeout:          in.WaitTimeout,
			WaitNote:             in.WaitNote,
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

// Followup continues an existing delegation with 3-tier session resolution:
//  1. Live reuse (`live_reuse`): same Bot, `!Fresh`, existing session has an active run.
//  2. Dormant resume (`resumed`): same Bot, `!Fresh`, existing session is resumable
//     (native harness or non-stale external harness_ref).
//  3. Fresh with handoff (`fresh_with_handoff`): same Bot, `!Fresh`, engine cannot
//     resume the prior session — opens a fresh session and injects the previous
//     delivery summary + artifacts + new instruction at the top.
//  4. Fresh blank (`fresh_blank`): `Fresh == true` or target Bot changed.
//
// Previous dispatches are atomically marked stale (`active_dispatch_id` fencing),
// and optional session-level harness/model/thinking overrides are applied only
// to `sessions` without mutating the target Bot's global defaults.
//
// Session-switch & lease handoff invariants:
//   - When Followup switches to a new session (fresh_blank, target Bot change,
//     or Tier-3 fresh_with_handoff), any still-running prior dispatch MUST be
//     terminated via RunCancelPort BEFORE releasing its worktree lease or
//     starting the replacement worker. Failure to confirm exit fails closed
//     with session.stop_unknown so two workers never mutate the same worktree.
//   - The replacement dispatch inherits the prior dispatch's worktree lease mode
//     (preserving shared_readonly on concurrent review tasks instead of forcing
//     an exclusive lock).
func (s *Service) Followup(ctx context.Context, in FollowupTaskInput) (*SpawnResult, error) {
	existing, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := verifyTaskCoordinatorCaller(existing, in.CallerSessionID, in.CallerBotID, nil, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if existing.Status == string(SwarmTaskCancelled) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Task %q is cancelled and cannot be followed up.", existing.ID),
		)
	}

	targetRef := strings.TrimSpace(in.To)
	if targetRef == "" {
		if existing.AssignedBotID == nil || strings.TrimSpace(*existing.AssignedBotID) == "" {
			return nil, errno.ValidationError.WithMessage("Target bot (--to) is required when task has no assigned bot.")
		}
		targetRef = strings.TrimSpace(*existing.AssignedBotID)
	}
	targetBot, err := s.router.LookupTargetBot(ctx, targetRef)
	if err != nil {
		return nil, err
	}

	overrides := buildSessionOverrides(in.HarnessID, in.Model, in.ThinkingEffort)
	effWorktree := existing.WorktreeID
	if in.WorktreeID != nil {
		effWorktree = ports.CleanOptionalText(in.WorktreeID)
	}
	leaseWorktreeMode := s.lookupTaskLeaseMode(ctx, existing)

	// Validate overrides and stop any still-running prior dispatch BEFORE
	// opening a replacement session or transferring worktree leases.
	reusable, canReuse, err := s.checkFollowupSessionReuse(ctx, existing, targetBot, overrides, in)
	if err != nil {
		return nil, err
	}
	var reusableSess *followupReusableSession
	if canReuse {
		reusableSess = &reusable
	} else {
		if err := s.cancelPriorDispatchBeforeSessionSwitch(ctx, existing); err != nil {
			return nil, err
		}
	}

	target, reuseMode, extraPrompt, err := s.resolveFollowupSession(ctx, existing, targetBot, effWorktree, overrides, in, reusableSess)
	if err != nil {
		return nil, err
	}

	taskRow, newDispatch, prevDispatch, msgRow, eventWaitID, err := s.persistFollowup(ctx, existing, target, effWorktree, leaseWorktreeMode, in)
	if err != nil {
		return nil, err
	}
	if taskRow.WorktreeID != nil && s.worktrees != nil {
		if err := s.worktrees.AcquireLease(ctx, *taskRow.WorktreeID, newDispatch.ID, target.SessionID, worktreeModeToLeaseMode(leaseWorktreeMode)); err != nil {
			s.compensateFailedReassignLease(ctx, existing, newDispatch.ID, prevDispatch, msgRow.ID, eventWaitID, leaseWorktreeMode)
			return nil, err
		}
	}
	if prevDispatch != nil && prevDispatch.ID != newDispatch.ID {
		s.releaseExternalLeases(ctx, prevDispatch.ID)
	}
	if eventWaitID != nil && s.eventWaits != nil {
		s.eventWaits.NotifyDeadlineScheduled()
	}

	taskView, err := s.hydrateSingleTask(ctx, taskRow)
	if err != nil {
		return nil, err
	}
	wokeRunID, disposition, newDispatch := s.dispatchToScheduler(ctx, taskRow, newDispatch, in.DispatchRun, msgRow, extraPrompt)
	return &SpawnResult{
		Task:                taskView,
		Dispatch:            rowToSwarmDispatchView(newDispatch, s.redactor, TaskStatus(taskRow.Status)),
		Target:              target,
		WokeRunID:           wokeRunID,
		DeliveryDisposition: disposition,
		SessionReuseMode:    reuseMode,
		EventWaitID:         eventWaitID,
	}, nil
}

// Reassign is a thin compatibility wrapper around Followup that preserves
// rejection of already-completed tasks.
func (s *Service) Reassign(ctx context.Context, in ReassignTaskInput) (*SpawnResult, error) {
	existing, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if existing.Status == string(SwarmTaskCompleted) || existing.Status == string(SwarmTaskCancelled) {
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Task %q is already in terminal status %q and cannot be reassigned.", existing.ID, existing.Status),
		)
	}
	return s.Followup(ctx, FollowupTaskInput{
		TaskID:          in.TaskID,
		To:              in.To,
		CallerSessionID: in.CallerSessionID,
		CallerBotID:     in.CallerBotID,
		ExpectedSwarmID: in.ExpectedSwarmID,
		Instruction:     in.Reason,
		Fresh:           in.Fresh,
		WorktreeID:      in.WorktreeID,
		HarnessID:       in.HarnessID,
		Model:           in.Model,
		ThinkingEffort:  in.ThinkingEffort,
		WaitTimeout:     in.WaitTimeout,
		WaitNote:        in.WaitNote,
		Traceparent:     in.Traceparent,
		Tracestate:      in.Tracestate,
		DispatchRun:     in.DispatchRun,
	})
}

// Complete applies a fenced worker progress or terminal status update,
// merging free-form summary and optional artifact handles into result_json,
// rejecting stale dispatch_id tokens with 409 STALE_DISPATCH, and atomically
// resolving matching event_waits inside the same WriteTx.
func (s *Service) Complete(ctx context.Context, in CompleteTaskInput) (*CompleteTaskResult, error) {
	status := in.Status
	if status == "" {
		status = SwarmTaskCompleted
	}
	if status == SwarmTaskCancelled {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Worker %q cannot self-cancel assigned task %q.", in.CallerBotID, in.TaskID),
		)
	}
	dispatchID := strings.TrimSpace(in.DispatchID)
	if dispatchID == "" && in.CallerDispatchID != nil {
		dispatchID = strings.TrimSpace(*in.CallerDispatchID)
	}
	if err := s.verifyDispatchReportCaller(ctx, in.TaskID, dispatchID, in.CallerSessionID, in.CallerBotID, in.CallerDispatchID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}

	mergedResultStr, hasResult, err := mergeResultSummaryAndArtifacts(in.Result, in.Summary, in.Artifacts)
	if err != nil {
		return nil, err
	}
	var mergedResult *string
	if hasResult {
		mergedResult = &mergedResultStr
	}
	progressNote := ports.CleanOptionalText(in.Summary)

	outcome, err := s.fencedUpdateTask(ctx, fencedUpdateParams{
		taskID:       in.TaskID,
		dispatchID:   dispatchID,
		newStatus:    status,
		resultJSON:   mergedResult,
		progressNote: progressNote,
	})
	if err != nil {
		return nil, err
	}
	if !outcome.applied || outcome.dispatch == nil {
		return nil, staleDispatchErr(in.TaskID, dispatchID, outcome.activeDispatchID)
	}

	taskView, err := s.hydrateSingleTask(ctx, outcome.task)
	if err != nil {
		return nil, err
	}

	if status == SwarmTaskCompleted || status == SwarmTaskFailed {
		s.releaseExternalLeases(ctx, outcome.dispatch.ID)
		coordNotified := false
		if !outcome.fromPeer {
			if nErr := s.notifyCoordinatorSettled(ctx, outcome.task, outcome.dispatch.ID, in.CallerSessionID, in.CallerBotID, status, mergedResult); nErr != nil {
				s.logger.Warn("swarm: notify coordinator settled failed", "task_id", outcome.task.ID, "err", nErr)
			} else if strings.TrimSpace(outcome.task.CoordinatorSessionID) != "" && outcome.task.CoordinatorSessionID != in.CallerSessionID {
				coordNotified = true
			}
		}
		// Wake any non-coordinator event_wait watchers without double-waking the
		// coordinator session already notified above.
		s.dispatchNonDuplicateEventWaits(ctx, outcome.resolvedWaits, outcome.task.CoordinatorSessionID, coordNotified,
			fmt.Sprintf("Delegation %q (%s) finished with status=%s.", outcome.task.Title, outcome.task.ID, status))
	}
	return &CompleteTaskResult{
		Task:     taskView,
		Dispatch: rowToSwarmDispatchView(outcome.dispatch, s.redactor, TaskStatus(outcome.task.Status)),
	}, nil
}

// Status returns a hydrated snapshot of tasks, dispatches, and status counts
// scoped to an explicit task_id, swarm_id, or caller session.
func (s *Service) Status(ctx context.Context, in StatusInput) (*StatusSnapshot, error) {
	limit := page.ClampLimit(in.Limit, 100, 200)
	if taskID := ports.CleanOptionalText(in.TaskID); taskID != nil {
		row, err := s.getTaskRow(ctx, *taskID)
		if err != nil {
			return nil, err
		}
		if err := s.verifyTaskParticipantOrSwarmScope(ctx, row, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
			return nil, err
		}
		if _, recErr := s.reconcileOrphanRunningTasksForSwarm(ctx, row.SwarmID); recErr != nil {
			s.logger.Warn("swarm: runtime orphan task reconciliation failed", "swarm_id", row.SwarmID, "err", recErr)
		}
		row, err = s.getTaskRow(ctx, *taskID)
		if err != nil {
			return nil, err
		}
		return s.buildStatusSnapshot(ctx, row.SwarmID, []*model.DelegationTask{row}, limit)
	}

	resolvedSwarm := ""
	if in.SwarmID != nil {
		resolvedSwarm = strings.TrimSpace(*in.SwarmID)
	}
	if resolvedSwarm == "" && strings.TrimSpace(in.CallerSessionID) != "" {
		bound, err := routing.FindSwarmIDForSession(ctx, s.db, in.CallerSessionID)
		if err != nil {
			return nil, err
		}
		resolvedSwarm = bound
	}
	if resolvedSwarm == "" {
		return &StatusSnapshot{
			SwarmID:        "",
			Tasks:          []TaskView{},
			Dispatches:     []DispatchView{},
			CountsByStatus: map[string]int{},
		}, nil
	}
	if err := s.verifySwarmReadCaller(ctx, resolvedSwarm, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}

	if _, recErr := s.reconcileOrphanRunningTasksForSwarm(ctx, resolvedSwarm); recErr != nil {
		s.logger.Warn("swarm: runtime orphan task reconciliation failed", "swarm_id", resolvedSwarm, "err", recErr)
	}
	taskRows, err := s.queryTasksBySwarm(ctx, resolvedSwarm, in.Status, limit, 0)
	if err != nil {
		return nil, err
	}
	return s.buildStatusSnapshot(ctx, resolvedSwarm, taskRows, limit)
}

// ListTasks returns an offset-paginated, redacted, hydrated list of tasks for
// GET /v1/swarms/:swarm_id/tasks.
func (s *Service) ListTasks(ctx context.Context, in ListSwarmTasksInput) (*TaskListResponse, error) {
	swarmID := strings.TrimSpace(in.SwarmID)
	if swarmID == "" {
		return nil, errno.InvalidRequest.WithMessage("swarm_id must not be empty.")
	}
	offset, err := page.ParseOffsetCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	limit := page.ClampLimit(in.Limit, 50, 200)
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

func (s *Service) prepareSpawnParams(ctx context.Context, in SpawnTaskInput) (spawnPersistParams, routing.ResolvedPeerTarget, error) {
	if strings.TrimSpace(in.Spec.To) == "" || strings.TrimSpace(in.Spec.Title) == "" {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.ValidationError.WithMessage("Delegation requires non-empty 'to' and 'title'.")
	}
	if !isValidWorktreeMode(in.Spec.WorktreeMode) {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid worktree_mode %q (allowed: none|new_child|existing_exclusive|existing_shared_readonly).", in.Spec.WorktreeMode),
		)
	}
	// Validate scalar bounds before creating child worktrees or sessions so
	// rejected requests never leak orphan Git worktrees or empty session rows.
	maxAttempts := in.Spec.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	if maxAttempts > MaxTaskAttempts {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.ValidationError.WithMessage("max_attempts must be between 1 and 10.")
	}
	parentDepth, err := s.getParentDepthForSession(ctx, in.CoordinatorSessionID)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	effectiveDepth := max(int64(1), max(in.Depth, parentDepth+1))
	if effectiveDepth > NestedWorkerMaxDepth {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Nested delegation depth %d exceeds limit %d.", effectiveDepth, NestedWorkerMaxDepth),
		)
	}
	specJSON, err := ports.NormalizeJSONObject(in.Spec.Spec, false)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	targetBot, err := s.router.LookupTargetBot(ctx, in.Spec.To)
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
	}
	overrides := buildSessionOverrides(in.Spec.HarnessID, in.Spec.Model, in.Spec.ThinkingEffort)
	if err := s.validateSessionOverrides(ctx, targetBot.DefaultHarnessID, overrides); err != nil {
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

	// Worktree isolation is 100% optional: default to WorktreeModeNone when no
	// worktree_mode or worktree_id is supplied so non-Git tasks run cleanly.
	worktreeMode := in.Spec.WorktreeMode
	explicitWT := ports.CleanOptionalText(in.Spec.WorktreeID)
	if worktreeMode == "" {
		if explicitWT != nil {
			worktreeMode = WorktreeModeExistingExclusive
		} else {
			worktreeMode = WorktreeModeNone
		}
	}
	var effWorktree *string
	if worktreeMode != WorktreeModeNone {
		effWTStr, wtErr := s.prepareTaskWorktree(ctx, in.CoordinatorSessionID, explicitWT, worktreeMode, in.Spec.Title)
		if wtErr != nil {
			return spawnPersistParams{}, routing.ResolvedPeerTarget{}, wtErr
		}
		effWorktree = ports.CleanOptionalText(&effWTStr)
		if effWorktree == nil && worktreeMode != WorktreeModeNewChild {
			effWorktree = s.lookupSessionWorktreeID(ctx, in.CoordinatorSessionID)
		}
	}

	target, err := s.router.Resolve(ctx, routing.ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.Spec.To,
		CallerSessionID:       in.CoordinatorSessionID,
		WorktreeID:            effWorktree,
		DedicatedSession:      true,
		TaskTitle:             in.Spec.Title,
		InheritCallerWorktree: worktreeMode != WorktreeModeNone && worktreeMode != WorktreeModeNewChild,
		Overrides:             overrides,
	})
	if err != nil {
		return spawnPersistParams{}, routing.ResolvedPeerTarget{}, err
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
		maxAttempts:      maxAttempts,
		depth:            effectiveDepth,
		dispatchRun:      in.DispatchRun,
		waitTimeout:      in.WaitTimeout,
		waitNote:         ports.CleanOptionalText(in.WaitNote),
		traceparent:      ports.CleanOptionalText(in.Traceparent),
		tracestate:       ports.CleanOptionalText(in.Tracestate),
		onPersistedTx:    in.OnPersistedTx,
	}, target, nil
}

// lookupTaskLeaseMode inspects the existing active dispatch's persisted
// worktree lease so Followup preserves shared_readonly leases instead of
// forcing an exclusive lock that conflicts with sibling read-only reviewers.
func (s *Service) lookupTaskLeaseMode(ctx context.Context, task *model.DelegationTask) WorktreeMode {
	if task == nil || task.ActiveDispatchID == nil || strings.TrimSpace(*task.ActiveDispatchID) == "" {
		return WorktreeModeExistingExclusive
	}
	dispID := strings.TrimSpace(*task.ActiveDispatchID)
	row, err := s.db.ReaderQuery.WorktreeLease.WithContext(ctx).
		Select(s.db.ReaderQuery.WorktreeLease.Mode).
		Where(s.db.ReaderQuery.WorktreeLease.HolderDispatchID.Eq(dispID)).
		First()
	if err == nil && row != nil && strings.EqualFold(strings.TrimSpace(row.Mode), "shared_readonly") {
		return WorktreeModeExistingSharedReadonly
	}
	return WorktreeModeExistingExclusive
}

type followupReusableSession struct {
	sess   *model.Session
	isLive bool
}

// checkFollowupSessionReuse validates session overrides and determines whether
// Followup can reuse existing.AssignedSessionID in-place (returning ok=true)
// or must spin up a replacement session (returning ok=false).
func (s *Service) checkFollowupSessionReuse(
	ctx context.Context,
	existing *model.DelegationTask,
	targetBot *model.Bot,
	overrides *routing.SessionOverrides,
	in FollowupTaskInput,
) (followupReusableSession, bool, error) {
	sameBot := existing.AssignedBotID != nil && *existing.AssignedBotID == targetBot.ID
	if !in.Fresh && sameBot && existing.AssignedSessionID != nil && strings.TrimSpace(*existing.AssignedSessionID) != "" {
		prevSID := strings.TrimSpace(*existing.AssignedSessionID)
		sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Where(s.db.ReaderQuery.Session.ID.Eq(prevSID)).
			First()
		if err == nil && sess != nil && sess.ArchivedAt == nil && sess.BotID == targetBot.ID {
			if err := s.validateSessionOverrides(ctx, sess.HarnessID, overrides); err != nil {
				return followupReusableSession{}, false, err
			}
			isLive := s.scheduler != nil && strings.TrimSpace(s.scheduler.ActiveRunID(sess.ID)) != ""
			if isLive || isSessionResumable(sess) {
				return followupReusableSession{sess: sess, isLive: isLive}, true, nil
			}
			// Tier 3 (fresh_with_handoff): overrides validated above; replacement session required.
			return followupReusableSession{}, false, nil
		}
	}
	if err := s.validateSessionOverrides(ctx, targetBot.DefaultHarnessID, overrides); err != nil {
		return followupReusableSession{}, false, err
	}
	return followupReusableSession{}, false, nil
}

// cancelPriorDispatchBeforeSessionSwitch terminates an active or pending prior
// worker run before Followup creates a replacement session and transfers the
// worktree lease. Mirrors Cancel's fail-closed STOP_UNKNOWN contract.
func (s *Service) cancelPriorDispatchBeforeSessionSwitch(ctx context.Context, existing *model.DelegationTask) error {
	if existing == nil || existing.ActiveDispatchID == nil || strings.TrimSpace(*existing.ActiveDispatchID) == "" {
		return nil
	}
	canceller := s.runCanceller()
	if canceller == nil {
		return nil
	}
	prevDispID := strings.TrimSpace(*existing.ActiveDispatchID)
	prevDisp, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(prevDispID)).
		First()
	if err != nil || prevDisp == nil {
		return nil
	}
	if prevDisp.Status != string(SwarmDispatchRunning) && prevDisp.Status != string(SwarmDispatchPending) {
		return nil
	}
	prevSID := strings.TrimSpace(prevDisp.SessionID)
	if prevSID == "" && existing.AssignedSessionID != nil {
		prevSID = strings.TrimSpace(*existing.AssignedSessionID)
	}
	if prevSID == "" {
		return nil
	}
	prevRunID := ""
	if prevDisp.RunID != nil {
		prevRunID = strings.TrimSpace(*prevDisp.RunID)
	}
	if _, cErr := canceller.CancelDispatchRun(ctx, prevSID, prevDisp.ID, prevRunID); cErr != nil {
		s.logger.Warn("swarm: prior worker run did not confirm exit during followup session switch; retaining worktree lease",
			"task_id", existing.ID, "dispatch_id", prevDisp.ID, "session_id", prevSID, "err", cErr)
		if errors.Is(cErr, scheduler.ErrStopUnknown) {
			return cErr
		}
		return scheduler.ErrStopUnknown.WithMessage(
			fmt.Sprintf("Unable to confirm prior worker exit before followup session switch for task %q: %v", existing.ID, cErr),
		)
	}
	return nil
}

func (s *Service) resolveFollowupSession(
	ctx context.Context,
	existing *model.DelegationTask,
	targetBot *model.Bot,
	effWorktree *string,
	overrides *routing.SessionOverrides,
	in FollowupTaskInput,
	reusable *followupReusableSession,
) (routing.ResolvedPeerTarget, SessionReuseMode, string, error) {
	if reusable != nil && reusable.sess != nil {
		if err := routing.ApplySessionOverrides(ctx, s.db, reusable.sess.ID, overrides); err != nil {
			return routing.ResolvedPeerTarget{}, "", "", err
		}
		mode := SessionReuseResumed
		if reusable.isLive {
			mode = SessionReuseLive
		}
		return routing.ResolvedPeerTarget{
			BotID:           targetBot.ID,
			BotName:         targetBot.Name,
			SessionID:       reusable.sess.ID,
			SwarmID:         existing.SwarmID,
			CreatedSession:  false,
			ResolutionScope: routing.PeerScopeSwarmExisting,
		}, mode, formatFollowupInstruction(in.Instruction), nil
	}

	sameBot := existing.AssignedBotID != nil && *existing.AssignedBotID == targetBot.ID
	if !in.Fresh && sameBot && existing.AssignedSessionID != nil && strings.TrimSpace(*existing.AssignedSessionID) != "" {
		prevSID := strings.TrimSpace(*existing.AssignedSessionID)
		sess, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Where(s.db.ReaderQuery.Session.ID.Eq(prevSID)).
			First()
		if err == nil && sess != nil && sess.ArchivedAt == nil && sess.BotID == targetBot.ID {
			// Tier 3 fallback: engine cannot resume the dormant external session,
			// so open a fresh session with previous summary + artifacts prepended.
			freshTarget, rErr := s.router.Resolve(ctx, routing.ResolvePeerOptions{
				SwarmID:               existing.SwarmID,
				Target:                targetBot.ID,
				CallerSessionID:       in.CallerSessionID,
				WorktreeID:            effWorktree,
				DedicatedSession:      true,
				TaskTitle:             existing.Title,
				InheritCallerWorktree: effWorktree != nil,
				Overrides:             overrides,
			})
			if rErr != nil {
				return routing.ResolvedPeerTarget{}, "", "", rErr
			}
			return freshTarget, SessionReuseFreshWithHandoff, formatPriorDeliveryHandoff(existing, in.Instruction), nil
		}
	}

	target, err := s.router.Resolve(ctx, routing.ResolvePeerOptions{
		SwarmID:               existing.SwarmID,
		Target:                targetBot.ID,
		CallerSessionID:       in.CallerSessionID,
		WorktreeID:            effWorktree,
		DedicatedSession:      true,
		TaskTitle:             existing.Title,
		InheritCallerWorktree: effWorktree != nil,
		Overrides:             overrides,
	})
	if err != nil {
		return routing.ResolvedPeerTarget{}, "", "", err
	}
	return target, SessionReuseFreshBlank, formatFollowupInstruction(in.Instruction), nil
}

func (s *Service) validateSessionOverrides(ctx context.Context, baseHarnessID string, overrides *routing.SessionOverrides) error {
	if overrides == nil {
		return nil
	}
	if err := routing.ValidateSessionOverrides(overrides); err != nil {
		return err
	}
	if s.modelValidator == nil {
		return nil
	}
	modelOpt := ports.CleanOptionalText(overrides.Model)
	if modelOpt == nil {
		return nil
	}
	effHarness := strings.TrimSpace(baseHarnessID)
	if h := ports.CleanOptionalText(overrides.HarnessID); h != nil {
		effHarness = *h
	}
	return s.modelValidator.ValidateSessionModel(ctx, effHarness, *modelOpt)
}

func buildSessionOverrides(harnessID, modelName, thinkingEffort *string) *routing.SessionOverrides {
	h := ports.CleanOptionalText(harnessID)
	m := ports.CleanOptionalText(modelName)
	e := ports.CleanOptionalText(thinkingEffort)
	if h == nil && m == nil && e == nil {
		return nil
	}
	return &routing.SessionOverrides{HarnessID: h, Model: m, Effort: e}
}

func isSessionResumable(sess *model.Session) bool {
	if sess == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(sess.HarnessID), "native") {
		return true
	}
	return sess.HarnessRef != nil && strings.TrimSpace(*sess.HarnessRef) != "" && sess.HarnessRefStale == 0
}

func formatFollowupInstruction(instruction *string) string {
	clean := ports.CleanOptionalText(instruction)
	if clean == nil {
		return ""
	}
	return "Follow-up Instruction:\n" + *clean
}

func formatPriorDeliveryHandoff(task *model.DelegationTask, instruction *string) string {
	var b strings.Builder
	b.WriteString("Prior Delivery Handoff (fresh session fallback):")
	if task != nil && task.ResultJSON != nil && strings.TrimSpace(*task.ResultJSON) != "" {
		var res struct {
			Summary   string           `json:"summary"`
			Artifacts []ArtifactHandle `json:"artifacts"`
		}
		if json.Unmarshal([]byte(*task.ResultJSON), &res) == nil {
			if s := strings.TrimSpace(res.Summary); s != "" {
				fmt.Fprintf(&b, "\n- Previous summary: %s", s)
			}
			for _, a := range res.Artifacts {
				fmt.Fprintf(&b, "\n- Artifact (%s): %s", a.Kind, a.Ref)
				if strings.TrimSpace(a.Label) != "" {
					fmt.Fprintf(&b, " [%s]", strings.TrimSpace(a.Label))
				}
			}
		}
	}
	if clean := ports.CleanOptionalText(instruction); clean != nil {
		fmt.Fprintf(&b, "\nNew Instruction:\n%s", *clean)
	}
	return b.String()
}

func (s *Service) dispatchNonDuplicateEventWaits(
	ctx context.Context,
	resolved []ports.ResolvedEventWait,
	skipSessionID string,
	skipActive bool,
	summary string,
) {
	if s.eventWaits == nil || len(resolved) == 0 {
		return
	}
	filtered := make([]ports.ResolvedEventWait, 0, len(resolved))
	for _, w := range resolved {
		if skipActive && strings.TrimSpace(skipSessionID) != "" && w.TargetSessionID == strings.TrimSpace(skipSessionID) {
			continue
		}
		filtered = append(filtered, w)
	}
	if len(filtered) > 0 {
		s.eventWaits.DispatchResolvedWakes(ctx, filtered, summary)
	}
}

func (s *Service) verifyDispatchReportCaller(
	ctx context.Context,
	taskID, dispatchID, callerSID, callerBotID string,
	callerDispatchID, expectedSwarmID *string,
) error {
	if callerDispatchID != nil && strings.TrimSpace(*callerDispatchID) != "" && strings.TrimSpace(*callerDispatchID) != dispatchID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Run token is scoped to dispatch %q, cannot report for %q.", *callerDispatchID, dispatchID),
		)
	}
	taskRow, err := s.getTaskRow(ctx, taskID)
	if err != nil {
		return err
	}
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" &&
		strings.TrimSpace(*expectedSwarmID) != taskRow.SwarmID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Task %q belongs to swarm %q, outside expected swarm %q.", taskRow.ID, taskRow.SwarmID, strings.TrimSpace(*expectedSwarmID)),
		)
	}
	dispRow, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationDispatch.ID.Eq(dispatchID)).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Reject unknown dispatches before fencedUpdateTask so unauthenticated
		// or peer probes never learn the task's real active_dispatch_id.
		return errno.NotFound.WithMessage(
			fmt.Sprintf("Delegation dispatch %q was not found.", dispatchID),
		)
	}
	if err != nil {
		return err
	}
	if dispRow.TaskID != taskID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Dispatch %q does not belong to task %q.", dispatchID, taskID),
		)
	}
	isOwner := dispRow.BotID == callerBotID && dispRow.SessionID == callerSID
	isCoordinator := taskRow.CoordinatorSessionID == callerSID
	if callerSID != "" && !isOwner && !isCoordinator {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Caller session %q is not authorized to report dispatch %q.", callerSID, dispatchID),
		)
	}
	return nil
}

func (s *Service) buildStatusSnapshot(ctx context.Context, swarmID string, taskRows []*model.DelegationTask, limit int) (*StatusSnapshot, error) {
	dispatchRows, err := s.queryDispatchesBySwarm(ctx, swarmID, limit)
	if err != nil {
		return nil, err
	}
	views, err := s.hydrateTasks(ctx, taskRows)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(views))
	taskStatusByID := make(map[string]TaskStatus, len(taskRows))
	for i, v := range views {
		counts[string(v.Status)]++
		taskStatusByID[taskRows[i].ID] = TaskStatus(taskRows[i].Status)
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
		SwarmID:        swarmID,
		Tasks:          views,
		Dispatches:     dispViews,
		CountsByStatus: counts,
	}, nil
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
			return "", errno.NotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", *resolved))
		}
		return "", err
	}
	if item.OwnerBotID == coordinatorBotID || (item.OriginBotID != nil && *item.OriginBotID == coordinatorBotID) {
		return *resolved, nil
	}
	cnt, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(
			s.db.ReaderQuery.DelegationTask.WorkItemID.Eq(item.ID),
			s.db.ReaderQuery.DelegationTask.SwarmID.Eq(swarmID),
		).
		Count()
	if err != nil {
		return "", err
	}
	if cnt > 0 {
		return *resolved, nil
	}
	if fromSpec {
		return "", nil
	}
	return "", errno.AuthForbidden.WithMessage(
		fmt.Sprintf("Bot %q is not authorized to bind work item %q.", coordinatorBotID, *resolved),
	)
}
