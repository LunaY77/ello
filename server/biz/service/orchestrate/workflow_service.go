package orchestrate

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
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// DefaultSchedulerPollInterval is the upper sleep bound for the background
// workflow scheduler when no imminent cron/interval/once-wait deadline exists.
const DefaultSchedulerPollInterval = time.Second

// WorkflowOption customizes optional dependencies on WorkflowEngine.
type WorkflowOption func(*WorkflowEngine)

// WithWorkflowExecutor attaches the WorkflowExecutorPort for executing runs.
func WithWorkflowExecutor(exec WorkflowExecutorPort) WorkflowOption {
	return func(e *WorkflowEngine) { e.executor = exec }
}

// WithWorkflowDelivery attaches an outbound DeliveryPort for run summaries.
func WithWorkflowDelivery(deliv DeliveryPort) WorkflowOption {
	return func(e *WorkflowEngine) { e.delivery = deliv }
}

// WithWorkflowPrecheck overrides the PrecheckRunner used by WorkflowEngine.
func WithWorkflowPrecheck(runner PrecheckRunner) WorkflowOption {
	return func(e *WorkflowEngine) {
		if runner != nil {
			e.precheck = runner
		}
	}
}

// WithWorkflowAuthResolver attaches an AuthModeResolver for CLI compliance.
func WithWorkflowAuthResolver(resolver AuthModeResolver) WorkflowOption {
	return func(e *WorkflowEngine) { e.authResolver = resolver }
}

// WithWorkflowEvents attaches a real-time EventPublisher for workflow SSE events.
func WithWorkflowEvents(pub EventPublisher) WorkflowOption {
	return func(e *WorkflowEngine) { e.events = pub }
}

// WithWorkflowInboxRecorder attaches an InboxFailureRecorder for run failures.
func WithWorkflowInboxRecorder(rec InboxFailureRecorder) WorkflowOption {
	return func(e *WorkflowEngine) { e.inboxRecorder = rec }
}

// WithWorkflowRedactor overrides the SecretRedactor on WorkflowEngine.
func WithWorkflowRedactor(r SecretRedactor) WorkflowOption {
	return func(e *WorkflowEngine) {
		if r != nil {
			e.redactor = r
		}
	}
}

// WithWorkflowDrainChecker attaches a DrainChecker for graceful shutdown gating.
func WithWorkflowDrainChecker(checker DrainChecker) WorkflowOption {
	return func(e *WorkflowEngine) { e.drainChecker = checker }
}

// WithWorkflowPollInterval sets the maximum background scheduler poll interval.
func WithWorkflowPollInterval(d time.Duration) WorkflowOption {
	return func(e *WorkflowEngine) {
		if d > 0 {
			e.pollInterval = d
		}
	}
}

// WithWorkflowWorkspaceRoot sets the fallback cwd for precheck commands.
func WithWorkflowWorkspaceRoot(root string) WorkflowOption {
	return func(e *WorkflowEngine) { e.defaultWorkspaceRoot = strings.TrimSpace(root) }
}

// WithWorkflowLogger attaches a structured logger to WorkflowEngine.
func WithWorkflowLogger(l *slog.Logger) WorkflowOption {
	return func(e *WorkflowEngine) {
		if l != nil {
			e.logger = l
		}
	}
}

type queuedWorkflowTrigger struct {
	workflowID     string
	workflowRunID  string
	triggerSource  WorkflowRunSource
	eventName      *string
	eventPayload   json.RawMessage
	overridePrompt *string
	traceparent    *string
	tracestate     *string
}

// WorkflowEngine manages workflow CRUD, CLI compliance enforcement, overlap
// control, precheck short-circuiting, one-shot waits, and the gopool-managed
// background scheduler.
type WorkflowEngine struct {
	db                   *dal.DBPair
	executor             WorkflowExecutorPort
	delivery             DeliveryPort
	precheck             PrecheckRunner
	authResolver         AuthModeResolver
	events               EventPublisher
	inboxRecorder        InboxFailureRecorder
	redactor             SecretRedactor
	drainChecker         DrainChecker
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

// NewWorkflowEngine constructs a WorkflowEngine backed by db.
func NewWorkflowEngine(db *dal.DBPair, opts ...WorkflowOption) (*WorkflowEngine, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	redactor := eventbus.NewSecretRedactor()
	e := &WorkflowEngine{
		db:           db,
		redactor:     redactor,
		precheck:     &execPrecheckRunner{redactor: redactor},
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
func (e *WorkflowEngine) OnceWaits() *OnceWaitService {
	return e.onceWaits
}

// IsDraining reports whether the engine is stopped or draining new work.
func (e *WorkflowEngine) IsDraining() bool {
	if e.stopped.Load() {
		return true
	}
	return e.drainChecker != nil && e.drainChecker.IsDraining()
}

// CreateWorkflow validates references, schedule syntax, precheck pipeline, and
// CLI compliance before persisting a new workflow and atomic Outbox event.
func (e *WorkflowEngine) CreateWorkflow(ctx context.Context, in CreateWorkflowInput) (*WorkflowView, error) {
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
	e.emitWorkflowEvent(view, dal.ChangeActionCreated)
	e.wakeScheduler()
	return &view, nil
}

// GetWorkflow retrieves a single workflow definition by ID.
func (e *WorkflowEngine) GetWorkflow(ctx context.Context, workflowID string) (*WorkflowView, error) {
	row, err := e.getWorkflowRow(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	v := rowToWorkflowView(row)
	return &v, nil
}

// ListWorkflows returns cursor-paginated workflows ordered by (updated_at DESC, id DESC).
func (e *WorkflowEngine) ListWorkflows(ctx context.Context, opts ListWorkflowsOptions) (*WorkflowPage, error) {
	limit := clampLimit(opts.Limit, 50, 200)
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
	items := make([]WorkflowView, len(rows))
	for i, r := range rows {
		items[i] = rowToWorkflowView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.UpdatedAt, last.ID)
		nextCursor = &nc
	}
	return &WorkflowPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UpdateWorkflow applies optimistic-locked partial updates using UpdateSimple
// and col.Null() so explicit JSON null clears nullable columns in SQLite.
func (e *WorkflowEngine) UpdateWorkflow(ctx context.Context, workflowID string, in UpdateWorkflowInput) (*WorkflowView, error) {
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
	e.emitWorkflowEvent(view, dal.ChangeActionUpdated)
	e.wakeScheduler()
	return &view, nil
}

// DeleteWorkflow removes a workflow definition and clears its pending queue.
func (e *WorkflowEngine) DeleteWorkflow(ctx context.Context, workflowID string) error {
	if e.IsDraining() {
		return errno.ServerDraining
	}
	var botID string
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, qErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Workflow %q was not found.", workflowID))
			}
			return nil, qErr
		}
		botID = existing.BotID
		if _, dErr := tx.Workflow.WithContext(ctx).Where(tx.Workflow.ID.Eq(workflowID)).Delete(); dErr != nil {
			return nil, dErr
		}
		return []dal.OutboxEvent{{
			Entity:   "workflow",
			Action:   dal.ChangeActionDeleted,
			EntityID: workflowID,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    workflowDeletedPatch{WorkflowID: workflowID},
		}}, nil
	}); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.queuedRuns, workflowID)
	e.mu.Unlock()
	if e.events != nil {
		e.events.PublishNamed("entity.changed", "workflow", workflowID, dal.ChangeActionDeleted, nil, workflowDeletedPatch{WorkflowID: workflowID}, map[string]string{"bot_id": botID}, 0)
	}
	e.wakeScheduler()
	return nil
}

// ListWorkflowRuns returns cursor-paginated execution history for workflowID
// ordered by (started_at DESC, id DESC).
func (e *WorkflowEngine) ListWorkflowRuns(ctx context.Context, workflowID string, opts ListWorkflowRunsOptions) (*WorkflowRunPage, error) {
	if _, err := e.getWorkflowRow(ctx, workflowID); err != nil {
		return nil, err
	}
	limit := clampLimit(opts.Limit, 50, 200)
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
	items := make([]WorkflowRunView, len(rows))
	for i, r := range rows {
		items[i] = rowToWorkflowRunView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.StartedAt, last.ID)
		nextCursor = &nc
	}
	return &WorkflowRunPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}
