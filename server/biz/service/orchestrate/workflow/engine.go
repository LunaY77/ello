package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// DefaultSchedulerPollInterval is the upper sleep bound for the background
// workflow scheduler when no imminent cron/interval/once-wait deadline exists.
const DefaultSchedulerPollInterval = time.Second

// Option customizes optional dependencies on Engine.
type Option func(*Engine)

// WithWorkflowExecutor attaches the WorkflowExecutorPort for executing runs.
func WithWorkflowExecutor(exec ports.WorkflowExecutorPort) Option {
	return func(e *Engine) { e.executor = exec }
}

// WithWorkflowDelivery attaches an outbound DeliveryPort for run summaries.
func WithWorkflowDelivery(deliv ports.DeliveryPort) Option {
	return func(e *Engine) { e.delivery = deliv }
}

// WithWorkflowPrecheck overrides the PrecheckRunner used by Engine.
func WithWorkflowPrecheck(runner PrecheckRunner) Option {
	return func(e *Engine) {
		if runner != nil {
			e.precheck = runner
		}
	}
}

// WithWorkflowAuthResolver attaches an AuthModeResolver for CLI compliance.
func WithWorkflowAuthResolver(resolver ports.AuthModeResolver) Option {
	return func(e *Engine) { e.authResolver = resolver }
}

// WithWorkflowEvents attaches a real-time EventPublisher for workflow SSE events.
func WithWorkflowEvents(pub ports.EventPublisher) Option {
	return func(e *Engine) { e.events = pub }
}

// WithWorkflowInboxRecorder attaches an InboxFailureRecorder for run failures.
func WithWorkflowInboxRecorder(rec ports.InboxFailureRecorder) Option {
	return func(e *Engine) { e.inboxRecorder = rec }
}

// WithWorkflowRedactor overrides the SecretRedactor on Engine.
func WithWorkflowRedactor(r ports.SecretRedactor) Option {
	return func(e *Engine) {
		if r != nil {
			e.redactor = r
		}
	}
}

// WithWorkflowDrainChecker attaches a DrainChecker for graceful shutdown gating.
func WithWorkflowDrainChecker(checker ports.DrainChecker) Option {
	return func(e *Engine) { e.drainChecker = checker }
}

// WithWorkflowPollInterval sets the maximum background scheduler poll interval.
func WithWorkflowPollInterval(d time.Duration) Option {
	return func(e *Engine) {
		if d > 0 {
			e.pollInterval = d
		}
	}
}

// WithWorkflowWorkspaceRoot sets the fallback cwd for precheck commands.
func WithWorkflowWorkspaceRoot(root string) Option {
	return func(e *Engine) { e.defaultWorkspaceRoot = strings.TrimSpace(root) }
}

// WithWorkflowLogger attaches a structured logger to Engine.
func WithWorkflowLogger(l *slog.Logger) Option {
	return func(e *Engine) {
		if l != nil {
			e.logger = l
		}
	}
}

// WithWorkflowSpawner overrides the goroutine launcher (used by testing/synctest
// bubbles that require goroutines to remain inside the bubble).
func WithWorkflowSpawner(spawn func(context.Context, func())) Option {
	return func(e *Engine) {
		if spawn != nil {
			e.spawn = spawn
		}
	}
}

type queuedWorkflowTrigger struct {
	workflowID     string
	workflowRunID  string
	triggerSource  RunSource
	eventName      *string
	eventPayload   json.RawMessage
	eventTrust     *EventTrustContext
	overridePrompt *string
	traceparent    *string
	tracestate     *string
}

// Engine manages workflow CRUD, CLI compliance enforcement, overlap
// control, precheck short-circuiting, one-shot waits, and the gopool-managed
// background scheduler.
//
// Concurrency & fail-closed invariants:
//   - activeRuns and queuedRuns are guarded by mu; overlap_policy="skip"
//     reserves the slot under mu before spawning so concurrent triggers never race.
//   - Executing a run with executor == nil fails closed with ServiceUnavailable
//     instead of faking a completed run.
//   - Scheduled ticks MUST advance NextFireAt in SQLite before firing a run; if
//     persisting NextFireAt fails, the tick aborts rather than looping infinitely.
//   - Close() cancels the scheduler and all in-flight runs and waits on schedWG
//     and wg so shutdown leaves zero leaked goroutines.
type Engine struct {
	db                   *dal.DBPair
	executor             ports.WorkflowExecutorPort
	delivery             ports.DeliveryPort
	precheck             PrecheckRunner
	authResolver         ports.AuthModeResolver
	events               ports.EventPublisher
	inboxRecorder        ports.InboxFailureRecorder
	redactor             ports.SecretRedactor
	drainChecker         ports.DrainChecker
	onceWaits            *OnceWaitService
	defaultWorkspaceRoot string
	pollInterval         time.Duration
	logger               *slog.Logger
	spawn                func(context.Context, func())

	mu          sync.Mutex
	activeRuns  map[string]map[string]struct{}
	queuedRuns  map[string][]queuedWorkflowTrigger
	started     bool
	stopped     atomic.Bool
	wakeCh      chan struct{}
	stopCh      chan struct{}
	schedCancel context.CancelFunc
	runCancels  map[uint64]context.CancelFunc
	nextCancel  uint64
	wg          sync.WaitGroup
	schedWG     sync.WaitGroup
}

// NewWorkflowEngine constructs a Engine backed by db.
func NewWorkflowEngine(db *dal.DBPair, opts ...Option) (*Engine, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	redactor := eventbus.NewSecretRedactor()
	e := &Engine{
		db:           db,
		redactor:     redactor,
		precheck:     NewExecPrecheckRunner(redactor),
		pollInterval: DefaultSchedulerPollInterval,
		logger:       slog.Default(),
		spawn:        gopool.CtxGo,
		activeRuns:   make(map[string]map[string]struct{}),
		queuedRuns:   make(map[string][]queuedWorkflowTrigger),
		runCancels:   make(map[uint64]context.CancelFunc),
		wakeCh:       make(chan struct{}, 1),
		stopCh:       make(chan struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	e.onceWaits = NewOnceWaitService(db, e.handleOnceWaitWake)
	return e, nil
}

// OnceWaits exposes the managed OnceWaitService for one-shot event/deadline waits.
func (e *Engine) OnceWaits() *OnceWaitService {
	return e.onceWaits
}

// IsDraining reports whether the engine is stopped or draining new work.
func (e *Engine) IsDraining() bool {
	if e.stopped.Load() {
		return true
	}
	return e.drainChecker != nil && e.drainChecker.IsDraining()
}

// CreateWorkflow validates references, schedule syntax, precheck pipeline, and
// CLI compliance before persisting a new workflow and atomic Outbox event.
func (e *Engine) CreateWorkflow(ctx context.Context, in CreateWorkflowInput) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	row, enabled, err := e.buildNewWorkflowRow(ctx, in)
	if err != nil {
		return nil, err
	}
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Workflow.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionCreated,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &rev,
			Patch:    workflowCreatedPatch{Name: row.Name, TriggerKind: row.TriggerKind, Enabled: enabled},
		}}, nil
	}); err != nil {
		return nil, err
	}
	view := rowToWorkflowView(row)
	e.wakeScheduler()
	return &view, nil
}

// GetWorkflow retrieves a single workflow definition by ID.
func (e *Engine) GetWorkflow(ctx context.Context, workflowID string) (*View, error) {
	row, err := e.getWorkflowRow(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	v := rowToWorkflowView(row)
	return &v, nil
}

// ListWorkflows returns cursor-paginated workflows ordered by (updated_at DESC, id DESC).
func (e *Engine) ListWorkflows(ctx context.Context, opts ListWorkflowsOptions) (*Page, error) {
	limit := ports.ClampLimit(opts.Limit, 50, 200)
	curTS, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	if opts.TriggerKind != nil && !isValidWorkflowTriggerKind(*opts.TriggerKind) {
		return nil, errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Invalid trigger_kind %q.", *opts.TriggerKind))
	}
	db := e.db.ReaderDB.WithContext(ctx).Model(&model.Workflow{})
	if opts.BotID != nil && strings.TrimSpace(*opts.BotID) != "" {
		db = db.Where("bot_id = ?", strings.TrimSpace(*opts.BotID))
	}
	if opts.EnabledOnly {
		db = db.Where("enabled = 1")
	}
	if opts.TriggerKind != nil {
		db = db.Where("trigger_kind = ?", string(*opts.TriggerKind))
	}
	if hasCursor {
		db = db.Where("(updated_at < ?) OR (updated_at = ? AND id < ?)", curTS, curTS, curID)
	}
	var rows []*model.Workflow
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]View, len(rows))
	for i, r := range rows {
		items[i] = rowToWorkflowView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.UpdatedAt, last.ID)
		nextCursor = &nc
	}
	return &Page{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UpdateWorkflow applies optimistic-locked partial updates using UpdateSimple
// and col.Null() so explicit JSON null clears nullable columns in SQLite.
func (e *Engine) UpdateWorkflow(ctx context.Context, workflowID string, in UpdateWorkflowInput) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	if in.ExpectedRevision < 1 {
		return nil, errno.WorkflowValidationError.WithMessage("expected_revision must be >= 1.")
	}
	existing, err := e.getWorkflowRow(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	botRow, err := e.requireBot(ctx, existing.BotID)
	if err != nil {
		return nil, err
	}

	merged, err := e.mergeAndValidateWorkflowUpdate(ctx, existing, botRow, in)
	if err != nil {
		return nil, err
	}

	now := e.db.NowISO()
	nextRev := in.ExpectedRevision + 1
	var updated *model.Workflow
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		assigns := buildWorkflowUpdateAssigns(tx, merged, nextRev, now)
		upd, uErr := tx.Workflow.WithContext(ctx).
			Where(tx.Workflow.ID.Eq(workflowID), tx.Workflow.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			cur, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).First()
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Workflow %q was not found.", workflowID))
			}
			if qErr != nil {
				return nil, qErr
			}
			return nil, errno.RevisionConflict.WithMessage(
				fmt.Sprintf("Workflow %q revision mismatch: expected %d, current %d.", workflowID, in.ExpectedRevision, cur.Revision),
			)
		}
		row, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).First()
		if qErr != nil {
			return nil, qErr
		}
		updated = row
		en := row.Enabled != 0
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionUpdated,
			EntityID: workflowID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &nextRev,
			Patch: workflowUpdatedPatch{
				WorkflowID:  workflowID,
				Name:        row.Name,
				TriggerKind: row.TriggerKind,
				Enabled:     &en,
				LastStatus:  row.LastStatus,
				NextFireAt:  row.NextFireAt,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}

	view := rowToWorkflowView(updated)
	e.wakeScheduler()
	return &view, nil
}

// DeleteWorkflow removes a workflow definition and clears its pending queue.
func (e *Engine) DeleteWorkflow(ctx context.Context, workflowID string) error {
	if e.IsDraining() {
		return errno.ServerDraining
	}
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Workflow %q was not found.", workflowID))
			}
			return nil, qErr
		}
		if _, dErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).Delete(); dErr != nil {
			return nil, dErr
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionDeleted,
			EntityID: workflowID,
			Scope:    map[string]string{"bot_id": existing.BotID},
			Patch:    workflowDeletedPatch{WorkflowID: workflowID},
		}}, nil
	}); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.queuedRuns, workflowID)
	e.mu.Unlock()
	e.wakeScheduler()
	return nil
}

// ListWorkflowRuns returns cursor-paginated execution history for workflowID
// ordered by (started_at DESC, id DESC).
func (e *Engine) ListWorkflowRuns(ctx context.Context, workflowID string, opts ListWorkflowRunsOptions) (*RunPage, error) {
	if _, err := e.getWorkflowRow(ctx, workflowID); err != nil {
		return nil, err
	}
	limit := ports.ClampLimit(opts.Limit, 50, 200)
	curTS, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	db := e.db.ReaderDB.WithContext(ctx).Model(&model.WorkflowRun{}).Where("workflow_id = ?", workflowID)
	if hasCursor {
		db = db.Where("(started_at < ?) OR (started_at = ? AND id < ?)", curTS, curTS, curID)
	}
	var rows []*model.WorkflowRun
	if err := db.Order("started_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]RunView, len(rows))
	for i, r := range rows {
		items[i] = rowToWorkflowRunView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.StartedAt, last.ID)
		nextCursor = &nc
	}
	return &RunPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// Start launches the gopool-managed background Cron and OnceWait scheduler loop.
// Calling Start on an already-started engine is an idempotent no-op.
func (e *Engine) Start(ctx context.Context) error {
	if e.IsDraining() {
		return errno.ServerDraining
	}
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return nil
	}
	e.started = true
	e.stopped.Store(false)
	e.stopCh = make(chan struct{})
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.schedCancel = cancel
	e.schedWG.Add(1)
	e.mu.Unlock()

	e.spawn(loopCtx, func() {
		defer e.schedWG.Done()
		e.schedulerLoop(loopCtx)
	})
	return nil
}

// Close gracefully stops the background scheduler and waits for all in-flight
// workflow run goroutines to finish, ensuring zero goroutine leaks.
func (e *Engine) Close() {
	e.stopped.Store(true)
	e.mu.Lock()
	wasStarted := e.started
	e.started = false
	schedCancel := e.schedCancel
	e.schedCancel = nil
	stopCh := e.stopCh
	cancels := make([]context.CancelFunc, 0, len(e.runCancels))
	for k, fn := range e.runCancels {
		cancels = append(cancels, fn)
		delete(e.runCancels, k)
	}
	e.mu.Unlock()

	if wasStarted {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
	e.wakeScheduler()
	if schedCancel != nil {
		schedCancel()
	}
	e.schedWG.Wait()
	for _, fn := range cancels {
		fn()
	}
	e.wg.Wait()
}

// WaitIdle blocks until all currently spawned workflow runs finish or ctx ends.
func (e *Engine) WaitIdle(ctx context.Context) error {
	done := make(chan struct{})
	e.spawn(ctx, func() {
		e.wg.Wait()
		close(done)
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TriggerWorkflow persists a queued workflow_runs record and dispatches it
// asynchronously according to overlap_policy (skip, queue, or parallel).
func (e *Engine) TriggerWorkflow(ctx context.Context, workflowID string, in TriggerWorkflowInput) (*TriggerWorkflowResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	wf, err := e.getWorkflowRow(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil {
		return nil, err
	}
	if err := EnforceWorkflowCLICompliance(
		botRow.DefaultHarnessID,
		e.resolveAuthMode(ctx, botRow.DefaultHarnessID),
		TriggerKind(wf.TriggerKind),
		wf.ScheduleExpr,
		OverlapPolicy(wf.OverlapPolicy),
	); err != nil {
		return nil, err
	}
	source := in.Source
	if source == "" {
		source = WorkflowSourceManual
	}
	payloadJSON, err := ports.NormalizeJSONObject(in.EventPayload, false)
	if err != nil {
		return nil, err
	}
	runID, shouldQueue, skippedResp, err := e.reserveWorkflowRunSlot(workflowID, OverlapPolicy(wf.OverlapPolicy))
	if err != nil || skippedResp != nil {
		return skippedResp, err
	}
	runRow, err := e.createWorkflowRunRow(ctx, runID, wf.ID, source)
	if err != nil {
		if !shouldQueue {
			e.releaseActiveSlot(workflowID, runID)
		}
		return nil, err
	}

	trig := queuedWorkflowTrigger{
		workflowID:     wf.ID,
		workflowRunID:  runRow.ID,
		triggerSource:  source,
		eventName:      ports.CleanOptionalText(in.EventName),
		eventPayload:   payloadJSON,
		eventTrust:     in.EventTrust,
		overridePrompt: ports.CleanOptionalText(in.OverridePrompt),
		traceparent:    ports.CleanOptionalText(in.Traceparent),
		tracestate:     ports.CleanOptionalText(in.Tracestate),
	}
	e.dispatchOrQueueTrigger(ctx, workflowID, shouldQueue, trig)

	st := WorkflowRunQueued
	return &TriggerWorkflowResponse{
		WorkflowID:    wf.ID,
		WorkflowRunID: &runRow.ID,
		SessionID:     runRow.SessionID,
		Status:        &st,
		Accepted:      true,
		Disposition:   TriggerDispositionQueued,
	}, nil
}

// TriggerEvent dispatches eventName to armed OnceWaits and all enabled event
// workflows matching eventName. Optional server-verified trust metadata may be
// supplied via trust; untrusted payload fields are never promoted to trust headers.
func (e *Engine) TriggerEvent(ctx context.Context, eventName string, payload json.RawMessage, trust ...*EventTrustContext) (*TriggerEventResponse, error) {
	if e.IsDraining() {
		return nil, errno.ServerDraining
	}
	normalized, err := ValidateEventPattern(eventName)
	if err != nil {
		return nil, err
	}
	normPayload, err := ports.NormalizeJSONObject(payload, false)
	if err != nil {
		return nil, err
	}
	var verifiedTrust *EventTrustContext
	if len(trust) > 0 {
		verifiedTrust = trust[0]
	}
	if _, wErr := e.onceWaits.DispatchEvent(ctx, normalized, normPayload, verifiedTrust); wErr != nil {
		e.logger.Warn("workflow: once_wait event dispatch failed", "event_name", normalized, "err", wErr)
	}

	candidates, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Where(
			e.db.ReaderQuery.Workflow.Enabled.Eq(1),
			e.db.ReaderQuery.Workflow.TriggerKind.Eq(string(WorkflowTriggerEvent)),
		).
		Order(e.db.ReaderQuery.Workflow.CreatedAt.Asc(), e.db.ReaderQuery.Workflow.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	triggered := make([]TriggerWorkflowResponse, 0)
	for _, wf := range candidates {
		if wf.ScheduleExpr == nil || !MatchesEventPattern(*wf.ScheduleExpr, normalized) {
			continue
		}
		if wf.EventFilterJSON != nil && !MatchesEventFilter(ports.ParseStoredJSONObject(*wf.EventFilterJSON), normPayload, normalized) {
			continue
		}
		if wf.Once != 0 {
			claimed, cErr := e.claimOnceWorkflow(ctx, wf)
			if cErr != nil {
				return nil, cErr
			}
			if !claimed {
				continue
			}
		}
		res, tErr := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{
			Source:       WorkflowSourceEvent,
			EventName:    &normalized,
			EventPayload: normPayload,
			EventTrust:   verifiedTrust,
		})
		if tErr != nil {
			return nil, tErr
		}
		triggered = append(triggered, *res)
	}
	return &TriggerEventResponse{
		EventName:    normalized,
		MatchedCount: len(triggered),
		Triggered:    triggered,
	}, nil
}

// TickDue sweeps expired OnceWaits and fires all enabled cron/interval
// workflows whose next_fire_at <= now, advancing next_fire_at atomically.
func (e *Engine) TickDue(ctx context.Context) ([]TriggerWorkflowResponse, error) {
	if e.IsDraining() {
		return []TriggerWorkflowResponse{}, nil
	}
	now := e.db.Now()
	if _, sErr := e.onceWaits.SweepExpired(ctx, now); sErr != nil {
		e.logger.Warn("workflow: once_wait expiry sweep failed", "err", sErr)
	}

	enabledRows, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Where(e.db.ReaderQuery.Workflow.Enabled.Eq(1)).
		Order(e.db.ReaderQuery.Workflow.NextFireAt.Asc(), e.db.ReaderQuery.Workflow.ID.Asc()).
		Find()
	if err != nil {
		return nil, err
	}
	results := make([]TriggerWorkflowResponse, 0)
	for _, wf := range enabledRows {
		if res, fired := e.evaluateDueWorkflow(ctx, wf, now); fired {
			results = append(results, res)
		}
	}
	return results, nil
}

func (e *Engine) evaluateDueWorkflow(ctx context.Context, wf *model.Workflow, now time.Time) (TriggerWorkflowResponse, bool) {
	if wf.Once != 0 && wf.DeadlineAt != nil {
		if dl, pErr := dal.ParseISO(*wf.DeadlineAt); pErr == nil && !dl.After(now) {
			return e.fireOnceDeadlineWorkflow(ctx, wf)
		}
	}
	if wf.NextFireAt == nil {
		return TriggerWorkflowResponse{}, false
	}
	dueAt, pErr := dal.ParseISO(*wf.NextFireAt)
	if pErr != nil || dueAt.After(now) {
		return TriggerWorkflowResponse{}, false
	}
	return e.fireScheduledWorkflow(ctx, wf, now)
}

func (e *Engine) fireOnceDeadlineWorkflow(ctx context.Context, wf *model.Workflow) (TriggerWorkflowResponse, bool) {
	claimed, err := e.claimOnceWorkflow(ctx, wf)
	if err != nil {
		e.logger.Warn("workflow: failed to claim once-deadline workflow", "workflow_id", wf.ID, "err", err)
		return TriggerWorkflowResponse{}, false
	}
	if !claimed {
		return TriggerWorkflowResponse{}, false
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerWorkflowResponse{}, false
	}
	res, err := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{Source: WorkflowSourceSchedule})
	if err != nil {
		e.logger.Warn("workflow: failed to trigger claimed once-deadline workflow", "workflow_id", wf.ID, "err", err)
		return TriggerWorkflowResponse{}, false
	}
	return *res, true
}

func (e *Engine) fireScheduledWorkflow(ctx context.Context, wf *model.Workflow, now time.Time) (TriggerWorkflowResponse, bool) {
	if wf.Once != 0 {
		claimed, err := e.claimOnceWorkflow(ctx, wf)
		if err != nil {
			e.logger.Warn("workflow: failed to claim once scheduled workflow", "workflow_id", wf.ID, "err", err)
			return TriggerWorkflowResponse{}, false
		}
		if !claimed {
			return TriggerWorkflowResponse{}, false
		}
	} else {
		nextFire, hasNext, err := ComputeNextFireAt(TriggerKind(wf.TriggerKind), wf.ScheduleExpr, wf.Timezone, now, wf.Enabled != 0)
		var nextISO *string
		if err != nil {
			e.logger.Error("workflow: failed to compute next_fire_at; skipping trigger to prevent retry storm",
				"workflow_id", wf.ID, "err", err)
			return TriggerWorkflowResponse{}, false
		}
		if hasNext {
			s := dal.FormatISO(nextFire)
			nextISO = &s
		}
		// Advance next_fire_at BEFORE launching the run; if SQLite cannot
		// persist the new timestamp, abort this tick to avoid an infinite
		// fire storm on every scheduler iteration.
		if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, nil, nil, true, nextISO); uErr != nil {
			e.logger.Error("workflow: failed to persist next_fire_at; skipping trigger to prevent fire storm",
				"workflow_id", wf.ID, "err", uErr)
			return TriggerWorkflowResponse{}, false
		}
	}

	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return TriggerWorkflowResponse{}, false
	}
	res, err := e.TriggerWorkflow(ctx, wf.ID, TriggerWorkflowInput{Source: WorkflowSourceSchedule})
	if err != nil {
		if !errors.Is(err, errno.ServerDraining) && e.inboxRecorder != nil {
			appErr := errno.FromError(err)
			if rErr := e.inboxRecorder.RecordFailure(ctx, ports.InboxFailureInput{
				BotID:        wf.BotID,
				RefID:        wf.ID,
				Title:        fmt.Sprintf("Workflow %q blocked at schedule trigger", wf.Name),
				ErrorCode:    appErr.Key,
				ErrorMessage: appErr.Message,
				HarnessID:    &botRow.DefaultHarnessID,
				Retryable:    false,
			}); rErr != nil {
				e.logger.Warn("workflow: failed to record blocked schedule trigger in inbox", "workflow_id", wf.ID, "err", rErr)
			}
		}
		return TriggerWorkflowResponse{}, false
	}
	return *res, true
}

func (e *Engine) executeRun(ctx context.Context, trig queuedWorkflowTrigger) {
	started := e.db.Now()
	wf, err := e.getWorkflowRow(ctx, trig.workflowID)
	if err != nil {
		e.logger.Warn("workflow: failed to load workflow for execution", "workflow_id", trig.workflowID, "err", err)
		return
	}
	botRow, err := e.requireBot(ctx, wf.BotID)
	if err != nil {
		e.markRunFailed(ctx, wf, trig.workflowRunID, "native", "BOT_NOT_FOUND", err.Error(), started, nil, nil, nil, nil)
		return
	}

	var (
		precheckExit *int64
		precheckOut  *string
	)
	if wf.PrecheckCmd != nil && strings.TrimSpace(*wf.PrecheckCmd) != "" {
		passed, pExit, pOut := e.runPrecheckStage(ctx, wf, botRow, trig.workflowRunID, started)
		precheckExit = pExit
		precheckOut = pOut
		if !passed {
			return
		}
	}

	if _, uErr := e.updateWorkflowRunRow(ctx, trig.workflowRunID, workflowRunUpdate{
		status:         WorkflowRunRunning,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
	}); uErr != nil {
		e.logger.Warn("workflow: failed to mark workflow_run running", "workflow_run_id", trig.workflowRunID, "err", uErr)
	}
	lsRun := WorkflowLastRunning
	if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &trig.workflowRunID, &lsRun, false, nil); uErr != nil {
		e.logger.Warn("workflow: failed to update workflow last_status=running", "workflow_id", wf.ID, "err", uErr)
	}

	promptBase := wf.Prompt
	if trig.overridePrompt != nil && *trig.overridePrompt != "" {
		promptBase = *trig.overridePrompt
	}
	rendered := RenderWorkflowPrompt(promptBase, precheckOut, trig.eventName, trig.eventPayload, trig.eventTrust)

	outcome, boundSID, boundRID, execErr := e.invokeWorkflowExecutor(ctx, wf, botRow, trig, rendered, precheckOut)
	if execErr != nil {
		e.markRunFailed(ctx, wf, trig.workflowRunID, botRow.DefaultHarnessID, "WORKFLOW_EXECUTION_ERROR", execErr.Error(), started, boundSID, boundRID, precheckExit, precheckOut)
		return
	}
	finalSID := coalescePtr(outcome.SessionID, boundSID)
	finalRID := coalescePtr(outcome.RunID, boundRID)
	if outcome.Status != "" && outcome.Status != "completed" {
		code := "WORKFLOW_RUN_FAILED"
		if outcome.ErrorCode != nil && *outcome.ErrorCode != "" {
			code = *outcome.ErrorCode
		}
		msg := fmt.Sprintf("Workflow run ended with status %q.", outcome.Status)
		if outcome.ErrorMessage != nil && *outcome.ErrorMessage != "" {
			msg = *outcome.ErrorMessage
		}
		e.markRunFailed(ctx, wf, trig.workflowRunID, botRow.DefaultHarnessID, code, msg, started, finalSID, finalRID, precheckExit, precheckOut)
		return
	}

	delivStatus, delivErr := e.dispatchDelivery(ctx, wf, botRow, trig.workflowRunID, outcome, finalSID, finalRID)
	dur := e.db.Now().Sub(started).Milliseconds()
	if _, uErr := e.updateWorkflowRunRow(ctx, trig.workflowRunID, workflowRunUpdate{
		status:         WorkflowRunCompleted,
		sessionID:      finalSID,
		runID:          finalRID,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &delivStatus,
		durationMS:     &dur,
		errorMessage:   delivErr,
	}); uErr != nil {
		e.logger.Error("workflow: failed to persist completed workflow_run", "workflow_run_id", trig.workflowRunID, "err", uErr)
	}
	lsDone := WorkflowLastCompleted
	if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &trig.workflowRunID, &lsDone, false, nil); uErr != nil {
		e.logger.Error("workflow: failed to persist workflow last_status=completed", "workflow_id", wf.ID, "err", uErr)
	}
}

func (e *Engine) runPrecheckStage(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	wfrID string,
	started time.Time,
) (bool, *int64, *string) {
	if _, uErr := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{status: WorkflowRunPrechecking}); uErr != nil {
		e.logger.Warn("workflow: failed to mark workflow_run prechecking", "workflow_run_id", wfrID, "err", uErr)
	}
	cwd := e.resolvePrecheckCWD(ctx, wf)
	res := e.precheck.Run(ctx, *wf.PrecheckCmd, cwd, time.Duration(wf.PrecheckTimeoutS)*time.Second)
	exit64 := int64(res.ExitCode)
	outCopy := res.Output
	if res.TimedOut || res.Error != "" {
		code := "PRECHECK_ERROR"
		if res.TimedOut {
			code = "PRECHECK_TIMEOUT"
		}
		errMsg := res.Error
		if errMsg == "" {
			errMsg = "Precheck execution failed."
		}
		e.markRunFailed(ctx, wf, wfrID, botRow.DefaultHarnessID, code, errMsg, started, nil, nil, &exit64, &outCopy)
		return false, &exit64, &outCopy
	}
	if res.Skipped() {
		dur := max(res.DurationMS, e.db.Now().Sub(started).Milliseconds())
		deliv := WorkflowDeliveryStatusSkipped
		if _, uErr := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{
			status:         WorkflowRunSkippedPrecheck,
			precheckExit:   &exit64,
			precheckOutput: &outCopy,
			deliveryStatus: &deliv,
			durationMS:     &dur,
		}); uErr != nil {
			e.logger.Warn("workflow: failed to persist skipped_precheck run", "workflow_run_id", wfrID, "err", uErr)
		}
		ls := WorkflowLastSkippedPrecheck
		if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &wfrID, &ls, false, nil); uErr != nil {
			e.logger.Warn("workflow: failed to persist workflow last_status=skipped_precheck", "workflow_id", wf.ID, "err", uErr)
		}
		return false, &exit64, &outCopy
	}
	return true, &exit64, &outCopy
}

// invokeWorkflowExecutor dispatches the rendered prompt to the injected
// WorkflowExecutorPort. Missing executor fails closed with ServiceUnavailable
// instead of fabricating a completed outcome.
func (e *Engine) invokeWorkflowExecutor(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	trig queuedWorkflowTrigger,
	rendered string,
	precheckOut *string,
) (ports.WorkflowExecutionOutcome, *string, *string, error) {
	if e.executor == nil {
		return ports.WorkflowExecutionOutcome{}, nil, nil, errno.ServiceUnavailable.WithMessage("Workflow executor is not configured.")
	}
	var boundSID, boundRID *string
	outcome, err := e.executor.Execute(ctx, ports.WorkflowExecutionRequest{
		WorkflowID:     wf.ID,
		WorkflowRunID:  trig.workflowRunID,
		BotID:          wf.BotID,
		HarnessID:      botRow.DefaultHarnessID,
		Prompt:         rendered,
		TriggerSource:  trig.triggerSource,
		WorkflowName:   wf.Name,
		ProjectID:      wf.ProjectID,
		WorktreeID:     wf.WorktreeID,
		PrecheckOutput: precheckOut,
		EventName:      trig.eventName,
		EventPayload:   trig.eventPayload,
		Traceparent:    trig.traceparent,
		Tracestate:     trig.tracestate,
		OnSessionCreated: func(cbCtx context.Context, sid string, rid *string) error {
			sCopy := sid
			boundSID = &sCopy
			if rid != nil {
				boundRID = rid
			}
			if _, uErr := e.updateWorkflowRunRow(cbCtx, trig.workflowRunID, workflowRunUpdate{
				status:    WorkflowRunRunning,
				sessionID: boundSID,
				runID:     boundRID,
			}); uErr != nil {
				e.logger.Warn("workflow: failed to persist session/run binding", "workflow_run_id", trig.workflowRunID, "err", uErr)
			}
			return nil
		},
	})
	return outcome, boundSID, boundRID, err
}

func (e *Engine) dispatchDelivery(
	ctx context.Context,
	wf *model.Workflow,
	botRow *model.Bot,
	wfrID string,
	outcome ports.WorkflowExecutionOutcome,
	sid, rid *string,
) (DeliveryStatus, *string) {
	if e.delivery == nil || !ShouldDeliverSummary(DeliveryPolicy(wf.DeliveryPolicy), outcome.Summary, outcome.IsAlert, wf.TargetConnectorID, wf.TargetPeerID) {
		return WorkflowDeliveryStatusSkipped, nil
	}
	summary := e.redactText(outcome.Summary)
	res, err := e.delivery.Deliver(ctx, ports.WorkflowDeliveryRequest{
		WorkflowID:    wf.ID,
		WorkflowRunID: wfrID,
		BotID:         wf.BotID,
		ConnectorID:   *wf.TargetConnectorID,
		PeerID:        *wf.TargetPeerID,
		Summary:       summary,
		IdemKey:       "workflow:" + wfrID,
		SessionID:     sid,
		RunID:         rid,
		IsAlert:       outcome.IsAlert,
	})
	if err != nil {
		safeErr := e.redactText(err.Error())
		e.recordInboxFailure(ctx, wf, wfrID, botRow.DefaultHarnessID, "WORKFLOW_DELIVERY_FAILED", safeErr, sid, rid, wf.TargetConnectorID, true)
		return WorkflowDeliveryStatusFailed, &safeErr
	}
	if res.Delivered {
		return WorkflowDeliveryStatusSent, nil
	}
	errMsg := "Workflow summary delivery failed."
	if res.ErrorMessage != nil && *res.ErrorMessage != "" {
		errMsg = *res.ErrorMessage
	}
	code := "WORKFLOW_DELIVERY_FAILED"
	if res.ErrorCode != nil && *res.ErrorCode != "" {
		code = *res.ErrorCode
	}
	safeErr := e.redactText(errMsg)
	e.recordInboxFailure(ctx, wf, wfrID, botRow.DefaultHarnessID, code, safeErr, sid, rid, wf.TargetConnectorID, res.Retryable)
	return WorkflowDeliveryStatusFailed, &safeErr
}

func (e *Engine) markRunFailed(
	ctx context.Context,
	wf *model.Workflow,
	wfrID, harnessID, code, message string,
	started time.Time,
	sid, rid *string,
	precheckExit *int64,
	precheckOut *string,
) {
	safeMsg := strings.TrimSpace(e.redactText(message))
	if safeMsg == "" {
		safeMsg = "Workflow execution failed."
	}
	dur := e.db.Now().Sub(started).Milliseconds()
	deliv := WorkflowDeliveryStatusSkipped
	if _, uErr := e.updateWorkflowRunRow(ctx, wfrID, workflowRunUpdate{
		status:         WorkflowRunFailed,
		sessionID:      sid,
		runID:          rid,
		precheckExit:   precheckExit,
		precheckOutput: precheckOut,
		deliveryStatus: &deliv,
		durationMS:     &dur,
		errorMessage:   &safeMsg,
	}); uErr != nil {
		e.logger.Error("workflow: failed to persist failed workflow_run", "workflow_run_id", wfrID, "err", uErr)
	}
	lsFail := WorkflowLastFailed
	if uErr := e.updateWorkflowRuntimeFields(ctx, wf.ID, wf.BotID, &wfrID, &lsFail, false, nil); uErr != nil {
		e.logger.Error("workflow: failed to persist workflow last_status=failed", "workflow_id", wf.ID, "err", uErr)
	}
	e.recordInboxFailure(ctx, wf, wfrID, harnessID, code, safeMsg, sid, rid, nil, true)
}

func (e *Engine) handleOnceWaitWake(ctx context.Context, wait *model.OnceWait, state OnceWaitState, outcome json.RawMessage, trust ...*EventTrustContext) {
	if strings.TrimSpace(wait.Prompt) == "" || e.IsDraining() {
		return
	}
	if e.executor == nil {
		e.logger.Error("workflow: once_wait wake dropped because workflow executor is not configured", "wait_id", wait.ID)
		return
	}
	botRow, err := e.requireBot(ctx, wait.OwnerBotID)
	if err != nil || botRow.Enabled == 0 || botRow.Paused != 0 || botRow.ArchivedAt != nil {
		return
	}
	var (
		rendered   string
		src        RunSource
		evName     *string
		sessionID  *string
		projectID  *string
		worktreeID *string
	)
	if wait.OwnerSessionID != nil && strings.TrimSpace(*wait.OwnerSessionID) != "" {
		ownerSID := strings.TrimSpace(*wait.OwnerSessionID)
		if sessRow, sErr := e.db.ReaderQuery.Session.WithContext(ctx).
			Where(e.db.ReaderQuery.Session.ID.Eq(ownerSID)).
			First(); sErr == nil && sessRow != nil && sessRow.ArchivedAt == nil {
			sessionID = &sessRow.ID
			projectID = ports.CleanOptionalText(sessRow.ProjectID)
			worktreeID = ports.CleanOptionalText(sessRow.WorktreeID)
		}
	}
	if state == OnceWaitExpired {
		src = WorkflowSourceSchedule
		rendered = fmt.Sprintf(
			"[Ello once-wait deadline reached (%s)]\nNo matching event arrived before the deadline; inspect current state now.\n\n%s",
			wait.DeadlineAt, wait.Prompt,
		)
	} else {
		src = WorkflowSourceEvent
		et := wait.EventType
		evName = &et
		var verifiedTrust *EventTrustContext
		if len(trust) > 0 {
			verifiedTrust = trust[0]
		}
		rendered = RenderWorkflowPrompt(wait.Prompt, nil, evName, outcome, verifiedTrust)
	}
	runCtx, cleanup := e.registerAsyncRun(ctx)
	e.spawn(runCtx, func() {
		defer cleanup()
		execOutcome, execErr := e.executor.Execute(runCtx, ports.WorkflowExecutionRequest{
			WorkflowID:    wait.ID,
			WorkflowRunID: wait.ID,
			BotID:         wait.OwnerBotID,
			HarnessID:     botRow.DefaultHarnessID,
			SessionID:     sessionID,
			ProjectID:     projectID,
			WorktreeID:    worktreeID,
			Prompt:        rendered,
			TriggerSource: src,
			WorkflowName:  "once-wait:" + wait.EventType,
			EventName:     evName,
			EventPayload:  outcome,
		})
		if execErr != nil {
			e.logger.Error("workflow: once_wait wake execution failed", "wait_id", wait.ID, "event_type", wait.EventType, "err", execErr)
			if e.inboxRecorder != nil {
				h := botRow.DefaultHarnessID
				_ = e.inboxRecorder.RecordFailure(context.WithoutCancel(runCtx), ports.InboxFailureInput{
					BotID:        wait.OwnerBotID,
					RefID:        wait.ID,
					Title:        fmt.Sprintf("Once-wait %q execution failed", wait.EventType),
					ErrorCode:    "ONCE_WAIT_EXECUTION_ERROR",
					ErrorMessage: e.redactText(execErr.Error()),
					HarnessID:    &h,
					Retryable:    true,
				})
			}
			return
		}
		if execOutcome.Status != "" && execOutcome.Status != "completed" {
			e.logger.Warn("workflow: once_wait wake ended non-completed", "wait_id", wait.ID, "status", execOutcome.Status)
		}
	})
}

func (e *Engine) reserveWorkflowRunSlot(
	workflowID string,
	policy OverlapPolicy,
) (runID string, shouldQueue bool, skipped *TriggerWorkflowResponse, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	active := e.activeRuns[workflowID]
	if len(active) > 0 && policy == WorkflowOverlapSkip {
		var activeID string
		for id := range active {
			activeID = id
			break
		}
		return "", false, &TriggerWorkflowResponse{
			WorkflowID:          workflowID,
			Accepted:            false,
			Disposition:         TriggerDispositionSkippedOverlap,
			ActiveWorkflowRunID: &activeID,
		}, nil
	}
	runID, err = constants.NewPrefixedID(constants.PrefixWorkflowRun)
	if err != nil {
		return "", false, nil, err
	}
	shouldQueue = len(active) > 0 && policy == WorkflowOverlapQueue
	if !shouldQueue {
		if active == nil {
			active = make(map[string]struct{})
			e.activeRuns[workflowID] = active
		}
		active[runID] = struct{}{}
	}
	return runID, shouldQueue, nil, nil
}

func (e *Engine) dispatchOrQueueTrigger(ctx context.Context, workflowID string, shouldQueue bool, trig queuedWorkflowTrigger) {
	if !shouldQueue {
		e.spawnRun(ctx, trig)
		return
	}
	e.mu.Lock()
	if len(e.activeRuns[workflowID]) == 0 {
		if e.activeRuns[workflowID] == nil {
			e.activeRuns[workflowID] = make(map[string]struct{})
		}
		e.activeRuns[workflowID][trig.workflowRunID] = struct{}{}
		e.mu.Unlock()
		e.spawnRun(ctx, trig)
		return
	}
	e.queuedRuns[workflowID] = append(e.queuedRuns[workflowID], trig)
	e.mu.Unlock()
}

func (e *Engine) schedulerLoop(ctx context.Context) {
	for !e.IsDraining() {
		if _, err := e.TickDue(ctx); err != nil {
			e.logger.Warn("workflow: background TickDue failed", "err", err)
		}
		waitDur := e.computeNextSleepDuration(ctx)
		timer := time.NewTimer(waitDur)
		select {
		case <-e.stopCh:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-e.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (e *Engine) computeNextSleepDuration(ctx context.Context) time.Duration {
	now := e.db.Now()
	best := e.pollInterval

	rows, err := e.db.ReaderQuery.Workflow.WithContext(ctx).
		Select(e.db.ReaderQuery.Workflow.NextFireAt, e.db.ReaderQuery.Workflow.DeadlineAt, e.db.ReaderQuery.Workflow.Once).
		Where(e.db.ReaderQuery.Workflow.Enabled.Eq(1)).
		Find()
	if err == nil {
		for _, r := range rows {
			if r.NextFireAt != nil {
				if t, pErr := dal.ParseISO(*r.NextFireAt); pErr == nil {
					best = minPositiveDuration(best, t.Sub(now))
				}
			}
			if r.Once != 0 && r.DeadlineAt != nil {
				if t, pErr := dal.ParseISO(*r.DeadlineAt); pErr == nil {
					best = minPositiveDuration(best, t.Sub(now))
				}
			}
		}
	}
	if dl, err := e.onceWaits.EarliestDeadline(ctx); err == nil && dl != nil {
		best = minPositiveDuration(best, dl.Sub(now))
	}
	return best
}

func minPositiveDuration(cur, candidate time.Duration) time.Duration {
	if candidate <= 0 {
		return 10 * time.Millisecond
	}
	if candidate < cur {
		return candidate
	}
	return cur
}

func (e *Engine) wakeScheduler() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) registerAsyncRun(parentCtx context.Context) (context.Context, func()) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(parentCtx))
	e.mu.Lock()
	e.nextCancel++
	id := e.nextCancel
	e.runCancels[id] = cancel
	e.wg.Add(1)
	e.mu.Unlock()
	cleanup := func() {
		cancel()
		e.mu.Lock()
		delete(e.runCancels, id)
		e.mu.Unlock()
		e.wg.Done()
	}
	return runCtx, cleanup
}

func (e *Engine) spawnRun(ctx context.Context, trig queuedWorkflowTrigger) {
	runCtx, cleanup := e.registerAsyncRun(ctx)
	e.spawn(runCtx, func() {
		defer cleanup()
		defer e.releaseAndDrainQueue(runCtx, trig.workflowID, trig.workflowRunID)
		e.executeRun(runCtx, trig)
	})
}

func (e *Engine) releaseActiveSlot(workflowID, runID string) {
	e.mu.Lock()
	if set, ok := e.activeRuns[workflowID]; ok {
		delete(set, runID)
		if len(set) == 0 {
			delete(e.activeRuns, workflowID)
		}
	}
	e.mu.Unlock()
}

func (e *Engine) releaseAndDrainQueue(ctx context.Context, workflowID, runID string) {
	e.mu.Lock()
	if set, ok := e.activeRuns[workflowID]; ok {
		delete(set, runID)
		if len(set) == 0 {
			delete(e.activeRuns, workflowID)
		}
	}
	if e.IsDraining() {
		e.mu.Unlock()
		return
	}
	queue := e.queuedRuns[workflowID]
	if len(queue) > 0 && len(e.activeRuns[workflowID]) == 0 {
		next := queue[0]
		if len(queue) == 1 {
			delete(e.queuedRuns, workflowID)
		} else {
			e.queuedRuns[workflowID] = queue[1:]
		}
		e.activeRuns[workflowID] = map[string]struct{}{next.workflowRunID: {}}
		e.mu.Unlock()
		e.spawnRun(ctx, next)
		return
	}
	e.mu.Unlock()
}

func (e *Engine) redactText(s string) string {
	if e.redactor == nil || s == "" {
		return s
	}
	return e.redactor.RedactText(s)
}

func coalescePtr(primary, fallback *string) *string {
	if primary != nil {
		return primary
	}
	return fallback
}
