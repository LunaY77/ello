package orchestrate

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// SwarmOption customizes optional dependencies on SwarmService.
type SwarmOption func(*SwarmService)

// WithSwarmScheduler attaches a RunSchedulerPort for waking assigned workers.
func WithSwarmScheduler(sched RunSchedulerPort) SwarmOption {
	return func(s *SwarmService) { s.scheduler = sched }
}

// WithSwarmWorktreePort attaches a WorktreePort for child worktrees and leases.
func WithSwarmWorktreePort(wt WorktreePort) SwarmOption {
	return func(s *SwarmService) { s.worktrees = wt }
}

// WithSwarmEvents attaches a real-time EventPublisher for domain SSE broadcasts.
func WithSwarmEvents(pub EventPublisher) SwarmOption {
	return func(s *SwarmService) { s.events = pub }
}

// WithSwarmRedactor overrides the default SecretRedactor on SwarmService.
func WithSwarmRedactor(r SecretRedactor) SwarmOption {
	return func(s *SwarmService) {
		if r != nil {
			s.redactor = r
		}
	}
}

// WithSwarmVerifier overrides the default SwarmVerifierGate.
func WithSwarmVerifier(v *SwarmVerifierGate) SwarmOption {
	return func(s *SwarmService) {
		if v != nil {
			s.verifier = v
		}
	}
}

// WithSwarmRouter shares an existing ScopedBotRouter across Swarm and Mailbox.
func WithSwarmRouter(r *ScopedBotRouter) SwarmOption {
	return func(s *SwarmService) {
		if r != nil {
			s.router = r
		}
	}
}

// WithSwarmLogger attaches a structured logger to SwarmService.
func WithSwarmLogger(l *slog.Logger) SwarmOption {
	return func(s *SwarmService) {
		if l != nil {
			s.logger = l
		}
	}
}

// SwarmService manages multi-bot Swarm task lifecycle, atomic active_dispatch_id
// fencing, verifier gating, circuit breaking, and Outbox broadcasting.
type SwarmService struct {
	db        *dal.DBPair
	router    *ScopedBotRouter
	verifier  *SwarmVerifierGate
	scheduler RunSchedulerPort
	worktrees WorktreePort
	events    EventPublisher
	redactor  SecretRedactor
	logger    *slog.Logger
}

// NewSwarmService constructs a SwarmService backed by db.
func NewSwarmService(db *dal.DBPair, opts ...SwarmOption) (*SwarmService, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	s := &SwarmService{
		db:       db,
		router:   NewScopedBotRouter(db),
		verifier: NewSwarmVerifierGate(db),
		redactor: eventbus.NewSecretRedactor(),
		logger:   slog.Default(),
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
func (s *SwarmService) Spawn(ctx context.Context, in SpawnTaskInput) (*SwarmSpawnResult, error) {
	params, target, err := s.prepareSpawnParams(ctx, in)
	if err != nil {
		return nil, err
	}
	taskRow, dispatchRow, msgRow, err := s.persistSpawnedTask(ctx, params)
	if err != nil {
		return nil, err
	}
	taskView, err := s.hydrateAndPublishTask(ctx, taskRow, dal.ChangeActionCreated)
	if err != nil {
		return nil, err
	}
	s.publishDispatchEvent(dispatchRow, params.swarmID, dal.ChangeActionCreated)
	publishBotMessageEvent(s.events, s.redactor, msgRow, true)

	shouldDispatch := in.DispatchRun && taskRow.Status == string(SwarmTaskRunning)
	wokeRunID, disposition, dispatchRow := s.dispatchToScheduler(ctx, taskRow, dispatchRow, shouldDispatch, msgRow.ID)

	return &SwarmSpawnResult{
		Task:                taskView,
		Dispatch:            rowToSwarmDispatchView(dispatchRow),
		Target:              target,
		WokeRunID:           wokeRunID,
		DeliveryDisposition: disposition,
	}, nil
}

func (s *SwarmService) prepareSpawnParams(ctx context.Context, in SpawnTaskInput) (spawnPersistParams, ResolvedPeerTarget, error) {
	if strings.TrimSpace(in.Spec.To) == "" || strings.TrimSpace(in.Spec.Title) == "" {
		return spawnPersistParams{}, ResolvedPeerTarget{}, errno.ValidationError.WithMessage("Swarm spawn requires non-empty 'to' and 'title'.")
	}
	parentDepth, err := s.getParentDepthForSession(ctx, in.CoordinatorSessionID)
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	effectiveDepth := max(int64(1), max(in.Depth, parentDepth+1))
	if effectiveDepth > NestedWorkerMaxDepth {
		return spawnPersistParams{}, ResolvedPeerTarget{}, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Nested worker depth %d exceeds hard limit %d.", effectiveDepth, NestedWorkerMaxDepth),
		).WithDetails(map[string]string{
			"depth":     strconv.FormatInt(effectiveDepth, 10),
			"max_depth": strconv.Itoa(NestedWorkerMaxDepth),
		})
	}
	policyStr, err := validateSpawnPolicyJSON(in.Spec.VerificationPolicy)
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	policyJSON := cleanOptionalText(&policyStr)
	specJSON, err := normalizeJSONObject(in.Spec.Spec, false)
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	resolvedSwarm, err := ResolveCallerSwarmID(ctx, s.db, in.CoordinatorSessionID, in.SwarmID, true)
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	workItemID, canTransferOwner, err := s.resolveSpawnWorkItem(ctx, in.Spec.WorkItemID, specJSON, in.CoordinatorBotID, resolvedSwarm)
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	worktreeMode := in.Spec.WorktreeMode
	if worktreeMode == "" {
		worktreeMode = WorktreeModeNewChild
	}
	effWorktreeStr, err := s.prepareTaskWorktree(ctx, in.CoordinatorSessionID, in.Spec.WorktreeID, worktreeMode, in.Spec.Title)
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	effWorktree := cleanOptionalText(&effWorktreeStr)
	target, err := s.router.Resolve(ctx, ResolvePeerOptions{
		SwarmID:               resolvedSwarm,
		Target:                in.Spec.To,
		CallerSessionID:       in.CoordinatorSessionID,
		WorktreeID:            effWorktree,
		DedicatedSession:      true,
		TaskTitle:             in.Spec.Title,
		InheritCallerWorktree: worktreeMode != WorktreeModeNewChild,
	})
	if err != nil {
		return spawnPersistParams{}, ResolvedPeerTarget{}, err
	}
	maxAttempts := in.Spec.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	if maxAttempts > MaxTaskAttempts {
		return spawnPersistParams{}, ResolvedPeerTarget{}, errno.ValidationError.WithMessage("max_attempts must be between 1 and 10.")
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
		transferOwner:    canTransferOwner,
		dependsOnIDs:     cleanStringSlice(in.Spec.DependsOnTaskIDs),
		policyJSON:       policyJSON,
		maxAttempts:      maxAttempts,
		depth:            effectiveDepth,
		traceparent:      cleanOptionalText(in.Traceparent),
		tracestate:       cleanOptionalText(in.Tracestate),
	}, target, nil
}

// SpawnBatch fans out multiple Swarm task specs sharing one resolved Swarm ID.
func (s *SwarmService) SpawnBatch(ctx context.Context, in SpawnBatchInput) ([]SwarmSpawnResult, error) {
	if len(in.Items) == 0 {
		return []SwarmSpawnResult{}, nil
	}
	if len(in.Items) > 100 {
		return nil, errno.ValidationError.WithMessage("Batch spawn supports at most 100 items.")
	}
	resolvedSwarm, err := ResolveCallerSwarmID(ctx, s.db, in.CoordinatorSessionID, in.SwarmID, true)
	if err != nil {
		return nil, err
	}
	results := make([]SwarmSpawnResult, 0, len(in.Items))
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

// Status returns a hydrated snapshot of tasks, dispatches, and status counts
// for the resolved Swarm, enforcing caller scope isolation.
func (s *SwarmService) Status(ctx context.Context, in SwarmStatusInput) (*SwarmStatusSnapshot, error) {
	limit := clampLimit(in.Limit, 100, 200)
	resolvedSwarm := ""
	if in.SwarmID != nil {
		resolvedSwarm = strings.TrimSpace(*in.SwarmID)
	}
	if in.CallerSessionID != "" {
		bound, err := FindSwarmIDForSession(ctx, s.db, in.CallerSessionID)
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
		return &SwarmStatusSnapshot{
			SwarmID:        "",
			Tasks:          []SwarmTaskView{},
			Dispatches:     []SwarmDispatchView{},
			CountsByStatus: map[string]int{},
		}, nil
	}

	taskRows, err := s.queryTasksBySwarm(ctx, resolvedSwarm, in.Status, limit, 0)
	if err != nil {
		return nil, err
	}
	dispatchRows, err := s.queryDispatchesBySwarm(ctx, resolvedSwarm, limit)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int)
	for _, row := range taskRows {
		counts[row.Status]++
	}
	views, err := s.hydrateTasks(ctx, taskRows)
	if err != nil {
		return nil, err
	}
	dispViews := make([]SwarmDispatchView, len(dispatchRows))
	for i, d := range dispatchRows {
		dispViews[i] = rowToSwarmDispatchView(d)
	}
	return &SwarmStatusSnapshot{
		SwarmID:        resolvedSwarm,
		Tasks:          views,
		Dispatches:     dispViews,
		CountsByStatus: counts,
	}, nil
}

// ListTasks returns an offset-paginated, redacted, hydrated list of tasks for
// GET /v1/swarms/:swarm_id/tasks.
func (s *SwarmService) ListTasks(ctx context.Context, in ListSwarmTasksInput) (*SwarmTaskListResponse, error) {
	swarmID := strings.TrimSpace(in.SwarmID)
	if swarmID == "" {
		return nil, errno.InvalidRequest.WithMessage("swarm_id must not be empty.")
	}
	offset, err := parseOffsetCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	limit := clampLimit(in.Limit, 50, 200)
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
	return &SwarmTaskListResponse{
		Items:      views,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// Reassign atomically marks the previous dispatch stale, increments attempt,
// switches active_dispatch_id, updates leases, and dispatches the new worker.
func (s *SwarmService) Reassign(ctx context.Context, in ReassignTaskInput) (*SwarmSpawnResult, error) {
	existing, err := s.getTaskRow(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if err := s.verifyTaskMutationScope(ctx, existing, in.CallerSessionID, in.ExpectedSwarmID); err != nil {
		return nil, err
	}
	if isTerminalSwarmTaskStatus(SwarmTaskStatus(existing.Status)) {
		return nil, errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("Task %q is already in terminal status %q and cannot be reassigned.", existing.ID, existing.Status),
		)
	}

	effWorktree := existing.WorktreeID
	if in.WorktreeID != nil {
		effWorktree = cleanOptionalText(in.WorktreeID)
	}
	target, err := s.router.Resolve(ctx, ResolvePeerOptions{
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
	if prevDispatch != nil {
		s.releaseExternalLeases(ctx, prevDispatch.ID)
		s.publishDispatchEvent(prevDispatch, taskRow.SwarmID, dal.ChangeActionUpdated)
	}
	if taskRow.WorktreeID != nil && s.worktrees != nil {
		if err := s.worktrees.AcquireLease(ctx, *taskRow.WorktreeID, newDispatch.ID, target.SessionID, "exclusive"); err != nil {
			return nil, err
		}
	}
	s.publishDispatchEvent(newDispatch, taskRow.SwarmID, dal.ChangeActionCreated)
	taskView, err := s.hydrateAndPublishTask(ctx, taskRow, dal.ChangeActionUpdated)
	if err != nil {
		return nil, err
	}
	publishBotMessageEvent(s.events, s.redactor, msgRow, true)

	wokeRunID, disposition, newDispatch := s.dispatchToScheduler(ctx, taskRow, newDispatch, in.DispatchRun, msgRow.ID)
	return &SwarmSpawnResult{
		Task:                taskView,
		Dispatch:            rowToSwarmDispatchView(newDispatch),
		Target:              target,
		WokeRunID:           wokeRunID,
		DeliveryDisposition: disposition,
	}, nil
}
