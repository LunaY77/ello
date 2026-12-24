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

// WithEventWaitSweeper attaches the persistent event_waits timeout sweeper to
// Engine's background scheduler loop so deadline waits share one unified timer.
// When sweeper also implements ports.EventWaitExternalResolver, external_event
// wait resolution is wired automatically.
func WithEventWaitSweeper(sweeper ports.EventWaitTimeoutSweeper) Option {
	return func(e *Engine) {
		e.eventWaits = sweeper
		if r, ok := sweeper.(ports.EventWaitExternalResolver); ok && e.externalEventWaits == nil {
			e.externalEventWaits = r
		}
	}
}

// WithEventWaitExternalResolver attaches an explicit resolver used by
// TriggerEvent to resolve matching active external_event waits.
func WithEventWaitExternalResolver(resolver ports.EventWaitExternalResolver) Option {
	return func(e *Engine) { e.externalEventWaits = resolver }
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

// Engine manages workflow CRUD, CLI safety guardrail enforcement, overlap
// control, precheck short-circuiting, run output observability, one-shot waits,
// and the gopool-managed background scheduler.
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
	eventWaits           ports.EventWaitTimeoutSweeper
	externalEventWaits   ports.EventWaitExternalResolver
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

// NewWorkflowEngine constructs an Engine backed by db.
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

// SetEventWaitSweeper attaches or replaces the persistent event_waits timeout
// sweeper driven by Engine's scheduler loop, synchronizes external_event
// resolution when sweeper implements EventWaitExternalResolver, and wakes the
// loop immediately.
func (e *Engine) SetEventWaitSweeper(sweeper ports.EventWaitTimeoutSweeper) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.eventWaits = sweeper
	if r, ok := sweeper.(ports.EventWaitExternalResolver); ok {
		e.externalEventWaits = r
	} else if sweeper == nil {
		e.externalEventWaits = nil
	}
	e.mu.Unlock()
	e.wakeScheduler()
}

// EventWaitSweeper returns the attached EventWaitTimeoutSweeper, if any.
func (e *Engine) EventWaitSweeper() ports.EventWaitTimeoutSweeper {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	ew := e.eventWaits
	e.mu.Unlock()
	return ew
}

// WakeScheduler nudges the background scheduler loop to recompute its sleep
// duration immediately (used when a new event_waits deadline is armed).
func (e *Engine) WakeScheduler() {
	if e != nil {
		e.wakeScheduler()
	}
}

func (e *Engine) getEventWaitSweeper() ports.EventWaitTimeoutSweeper {
	e.mu.Lock()
	sw := e.eventWaits
	e.mu.Unlock()
	return sw
}

func (e *Engine) getExternalEventWaits() ports.EventWaitExternalResolver {
	e.mu.Lock()
	ew := e.externalEventWaits
	e.mu.Unlock()
	return ew
}

// IsDraining reports whether the engine is stopped or draining new work.
func (e *Engine) IsDraining() bool {
	if e.stopped.Load() {
		return true
	}
	return e.drainChecker != nil && e.drainChecker.IsDraining()
}

// CreateWorkflow validates references, schedule syntax, precheck pipeline, and
// safety guardrails before persisting a new workflow and atomic Outbox event.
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
		return nil, invalidTriggerKindError(*opts.TriggerKind)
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
				LastRunAt:   row.LastRunAt,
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
// ordered by (started_at DESC, id DESC). Each item exposes output_preview
// (first 200 UTF-8 runes) and delivery_reason while omitting full output_summary.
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
		items[i] = rowToWorkflowRunView(r, false)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.StartedAt, last.ID)
		nextCursor = &nc
	}
	return &RunPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// GetWorkflowRun fetches a single workflow run detail strictly scoped to
// workflowID. Missing runs or cross-workflow ID mismatches uniformly return
// 404 RESOURCE_NOT_FOUND.
func (e *Engine) GetWorkflowRun(ctx context.Context, workflowID, workflowRunID string) (*RunView, error) {
	wfID := strings.TrimSpace(workflowID)
	wfrID := strings.TrimSpace(workflowRunID)
	if wfID == "" || wfrID == "" {
		return nil, errno.ResourceNotFound.WithMessage(
			fmt.Sprintf("Workflow run %q was not found for workflow %q.", workflowRunID, workflowID),
		)
	}
	row, err := e.db.ReaderQuery.WorkflowRun.WithContext(ctx).
		Where(
			e.db.ReaderQuery.WorkflowRun.ID.Eq(wfrID),
			e.db.ReaderQuery.WorkflowRun.WorkflowID.Eq(wfID),
		).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(
				fmt.Sprintf("Workflow run %q was not found for workflow %q.", wfrID, wfID),
			)
		}
		return nil, err
	}
	view := rowToWorkflowRunView(row, true)
	return &view, nil
}
