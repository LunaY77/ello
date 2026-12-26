package automation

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
// automation scheduler when no imminent cron/interval/once-wait deadline exists.
const DefaultSchedulerPollInterval = time.Second

// Option customizes optional dependencies on Engine.
type Option func(*Engine)

// WithAutomationExecutor attaches the AutomationExecutorPort for executing runs.
func WithAutomationExecutor(exec ports.AutomationExecutorPort) Option {
	return func(e *Engine) { e.executor = exec }
}

// WithAutomationDelivery attaches an outbound DeliveryPort for run summaries.
func WithAutomationDelivery(deliv ports.DeliveryPort) Option {
	return func(e *Engine) { e.delivery = deliv }
}

// WithAutomationPrecheck overrides the PrecheckRunner used by Engine.
func WithAutomationPrecheck(runner PrecheckRunner) Option {
	return func(e *Engine) {
		if runner != nil {
			e.precheck = runner
		}
	}
}

// WithAutomationAuthResolver attaches an AuthModeResolver for CLI compliance.
func WithAutomationAuthResolver(resolver ports.AuthModeResolver) Option {
	return func(e *Engine) { e.authResolver = resolver }
}

// WithAutomationEvents attaches a real-time EventPublisher for automation SSE events.
func WithAutomationEvents(pub ports.EventPublisher) Option {
	return func(e *Engine) { e.events = pub }
}

// WithAutomationInboxRecorder attaches an InboxFailureRecorder for run failures.
func WithAutomationInboxRecorder(rec ports.InboxFailureRecorder) Option {
	return func(e *Engine) { e.inboxRecorder = rec }
}

// WithAutomationRedactor overrides the SecretRedactor on Engine.
func WithAutomationRedactor(r ports.SecretRedactor) Option {
	return func(e *Engine) {
		if r != nil {
			e.redactor = r
		}
	}
}

// WithAutomationDrainChecker attaches a DrainChecker for graceful shutdown gating.
func WithAutomationDrainChecker(checker ports.DrainChecker) Option {
	return func(e *Engine) { e.drainChecker = checker }
}

// WithAutomationPollInterval sets the maximum background scheduler poll interval.
func WithAutomationPollInterval(d time.Duration) Option {
	return func(e *Engine) {
		if d > 0 {
			e.pollInterval = d
		}
	}
}

// WithAutomationWorkspaceRoot sets the fallback cwd for precheck commands.
func WithAutomationWorkspaceRoot(root string) Option {
	return func(e *Engine) { e.defaultWorkspaceRoot = strings.TrimSpace(root) }
}

// WithAutomationLogger attaches a structured logger to Engine.
func WithAutomationLogger(l *slog.Logger) Option {
	return func(e *Engine) {
		if l != nil {
			e.logger = l
		}
	}
}

// WithAutomationSpawner overrides the goroutine launcher (used by testing/synctest
// bubbles that require goroutines to remain inside the bubble).
func WithAutomationSpawner(spawn func(context.Context, func())) Option {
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

type queuedAutomationTrigger struct {
	automationID    string
	automationRunID string
	triggerSource   RunSource
	eventName       *string
	eventPayload    json.RawMessage
	eventTrust      *EventTrustContext
	overridePrompt  *string
	traceparent     *string
	tracestate      *string
}

// Engine manages automation CRUD, CLI safety guardrail enforcement, overlap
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
	executor             ports.AutomationExecutorPort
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
	queuedRuns  map[string][]queuedAutomationTrigger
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

// NewAutomationEngine constructs an Engine backed by db.
func NewAutomationEngine(db *dal.DBPair, opts ...Option) (*Engine, error) {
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
		queuedRuns:   make(map[string][]queuedAutomationTrigger),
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

// CreateAutomation validates references, schedule syntax, precheck pipeline, and
// safety guardrails before persisting a new automation and atomic Outbox event.
func (e *Engine) CreateAutomation(ctx context.Context, in CreateAutomationInput) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
	}
	row, enabled, err := e.buildNewAutomationRow(ctx, in)
	if err != nil {
		return nil, err
	}
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Automation.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionCreated,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &rev,
			Patch:    automationCreatedPatch{Name: row.Name, TriggerKind: row.TriggerKind, Enabled: enabled},
		}}, nil
	}); err != nil {
		return nil, err
	}
	view := rowToAutomationView(row)
	e.wakeScheduler()
	return &view, nil
}

// GetAutomation retrieves a single automation definition by ID.
func (e *Engine) GetAutomation(ctx context.Context, automationID string) (*View, error) {
	row, err := e.getAutomationRow(ctx, automationID)
	if err != nil {
		return nil, err
	}
	v := rowToAutomationView(row)
	return &v, nil
}

// ListAutomations returns cursor-paginated automations ordered by (updated_at DESC, id DESC).
func (e *Engine) ListAutomations(ctx context.Context, opts ListAutomationsOptions) (*Page, error) {
	limit := ports.ClampLimit(opts.Limit, 50, 200)
	curTS, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	if opts.TriggerKind != nil && !isValidTriggerKind(*opts.TriggerKind) {
		return nil, invalidTriggerKindError(*opts.TriggerKind)
	}
	db := e.db.ReaderDB.WithContext(ctx).Model(&model.Automation{})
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
	var rows []*model.Automation
	if err := db.Order("updated_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]View, len(rows))
	for i, r := range rows {
		items[i] = rowToAutomationView(r)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.UpdatedAt, last.ID)
		nextCursor = &nc
	}
	return &Page{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// UpdateAutomation applies optimistic-locked partial updates using UpdateSimple
// and col.Null() so explicit JSON null clears nullable columns in SQLite.
func (e *Engine) UpdateAutomation(ctx context.Context, automationID string, in UpdateAutomationInput) (*View, error) {
	if e.IsDraining() {
		return nil, errno.ServiceUnavailable
	}
	if in.ExpectedRevision < 1 {
		return nil, errno.ValidationError.WithMessage("expected_revision must be >= 1.")
	}
	existing, err := e.getAutomationRow(ctx, automationID)
	if err != nil {
		return nil, err
	}
	botRow, err := e.requireBot(ctx, existing.BotID)
	if err != nil {
		return nil, err
	}

	merged, err := e.mergeAndValidateAutomationUpdate(ctx, existing, botRow, in)
	if err != nil {
		return nil, err
	}

	now := e.db.NowISO()
	nextRev := in.ExpectedRevision + 1
	var updated *model.Automation
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		assigns := buildAutomationUpdateAssigns(tx, merged, nextRev, now)
		upd, uErr := tx.Automation.WithContext(ctx).
			Where(tx.Automation.ID.Eq(automationID), tx.Automation.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			cur, qErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(automationID)).First()
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, automationNotFoundErr(automationID)
			}
			if qErr != nil {
				return nil, qErr
			}
			return nil, automationRevisionConflictErr(automationID, in.ExpectedRevision, cur.Revision)
		}
		row, qErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(automationID)).First()
		if qErr != nil {
			return nil, qErr
		}
		updated = row
		en := row.Enabled != 0
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionUpdated,
			EntityID: automationID,
			Scope:    map[string]string{"bot_id": row.BotID},
			Revision: &nextRev,
			Patch: automationUpdatedPatch{
				AutomationID: automationID,
				Name:         row.Name,
				TriggerKind:  row.TriggerKind,
				Enabled:      &en,
				LastStatus:   row.LastStatus,
				LastRunAt:    row.LastRunAt,
				NextFireAt:   row.NextFireAt,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}

	view := rowToAutomationView(updated)
	e.wakeScheduler()
	return &view, nil
}

// SetAutomationEnabled enables or disables an automation definition, auto-reading
// the current revision when expectedRev is nil.
func (e *Engine) SetAutomationEnabled(ctx context.Context, automationID string, enabled bool, expectedRev *int64) (*View, error) {
	rev := int64(0)
	if expectedRev != nil {
		rev = *expectedRev
	} else {
		row, err := e.getAutomationRow(ctx, automationID)
		if err != nil {
			return nil, err
		}
		rev = row.Revision
	}
	en := enabled
	return e.UpdateAutomation(ctx, automationID, UpdateAutomationInput{
		ExpectedRevision: rev,
		Enabled:          &en,
	})
}

// DeleteAutomation removes an automation definition and clears its pending queue.
func (e *Engine) DeleteAutomation(ctx context.Context, automationID string) error {
	if e.IsDraining() {
		return errno.ServiceUnavailable
	}
	if err := e.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, qErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(automationID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, automationNotFoundErr(automationID)
			}
			return nil, qErr
		}
		if _, dErr := tx.Automation.WithContext(ctx).Where(tx.Automation.ID.Eq(automationID)).Delete(); dErr != nil {
			return nil, dErr
		}
		return []dal.OutboxEvent{{
			Entity:   "automation",
			Action:   dal.ChangeActionDeleted,
			EntityID: automationID,
			Scope:    map[string]string{"bot_id": existing.BotID},
			Patch:    automationDeletedPatch{AutomationID: automationID},
		}}, nil
	}); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.queuedRuns, automationID)
	e.mu.Unlock()
	e.wakeScheduler()
	return nil
}

// ListAutomationRuns returns cursor-paginated execution history for automationID
// ordered by (started_at DESC, id DESC). Each item exposes output_preview
// (first 200 UTF-8 runes) and delivery_reason while omitting full output_summary.
func (e *Engine) ListAutomationRuns(ctx context.Context, automationID string, opts ListAutomationRunsOptions) (*RunPage, error) {
	if _, err := e.getAutomationRow(ctx, automationID); err != nil {
		return nil, err
	}
	limit := ports.ClampLimit(opts.Limit, 50, 200)
	curTS, curID, hasCursor, err := DecodePairCursor(opts.Cursor)
	if err != nil {
		return nil, err
	}
	db := e.db.ReaderDB.WithContext(ctx).Model(&model.AutomationRun{}).Where("automation_id = ?", automationID)
	if hasCursor {
		db = db.Where("(started_at < ?) OR (started_at = ? AND id < ?)", curTS, curTS, curID)
	}
	var rows []*model.AutomationRun
	if err := db.Order("started_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	traceByRunID := e.loadRunTraceIDs(ctx, rows)
	items := make([]RunView, len(rows))
	for i, r := range rows {
		tid := ""
		if r.RunID != nil {
			tid = traceByRunID[*r.RunID]
		}
		items[i] = rowToAutomationRunView(r, false, tid)
	}
	var nextCursor *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		nc := EncodePairCursor(last.StartedAt, last.ID)
		nextCursor = &nc
	}
	return &RunPage{Items: items, NextCursor: nextCursor, HasMore: hasMore}, nil
}

// GetAutomationRun fetches a single automation run detail strictly scoped to
// automationID. Missing runs or cross-automation ID mismatches uniformly return
// 404 common.not_found.
func (e *Engine) GetAutomationRun(ctx context.Context, automationID, automationRunID string) (*RunView, error) {
	autoID := strings.TrimSpace(automationID)
	runID := strings.TrimSpace(automationRunID)
	if autoID == "" || runID == "" {
		return nil, errno.NotFound.WithMessage(
			fmt.Sprintf("Automation run %q was not found for automation %q.", automationRunID, automationID),
		)
	}
	row, err := e.db.ReaderQuery.AutomationRun.WithContext(ctx).
		Where(
			e.db.ReaderQuery.AutomationRun.ID.Eq(runID),
			e.db.ReaderQuery.AutomationRun.AutomationID.Eq(autoID),
		).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(
				fmt.Sprintf("Automation run %q was not found for automation %q.", runID, autoID),
			)
		}
		return nil, err
	}
	traceByRunID := e.loadRunTraceIDs(ctx, []*model.AutomationRun{row})
	tid := ""
	if row.RunID != nil {
		tid = traceByRunID[*row.RunID]
	}
	view := rowToAutomationRunView(row, true, tid)
	return &view, nil
}

func (e *Engine) loadRunTraceIDs(ctx context.Context, rows []*model.AutomationRun) map[string]string {
	if e.db == nil || len(rows) == 0 {
		return nil
	}
	runIDs := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row == nil || row.RunID == nil {
			continue
		}
		id := strings.TrimSpace(*row.RunID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			runIDs = append(runIDs, id)
		}
	}
	if len(runIDs) == 0 {
		return nil
	}
	r := e.db.ReaderQuery.Run
	runRows, err := r.WithContext(ctx).
		Select(r.ID, r.TraceID).
		Where(r.ID.In(runIDs...)).
		Find()
	if err != nil {
		return nil
	}
	out := make(map[string]string, len(runRows))
	for _, rr := range runRows {
		if rr != nil && rr.TraceID != nil && strings.TrimSpace(*rr.TraceID) != "" {
			out[rr.ID] = strings.TrimSpace(*rr.TraceID)
		}
	}
	return out
}
