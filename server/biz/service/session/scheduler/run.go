package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/biz/service/session/visuals"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// ErrNoRecoverableRun is returned (HTTP 409 common.conflict) when
// ResumeSession is invoked on an idle session with no failed/interrupted run,
// no pending queue items, and no fallback_model.
var ErrNoRecoverableRun = errno.Conflict.
	WithMessage("Session has no interrupted or failed run to resume.").
	WithDetails(map[string]string{"reason": "no_recoverable_run"}).
	WithDiagnosis(errno.CategoryConflict, errno.StageService, "no_recoverable_run")

// ErrRunnerUnavailable is recorded when RunScheduler attempts to execute a run
// without a wired RunnerPort implementation.
var ErrRunnerUnavailable = errno.ServiceUnavailable.
	WithMessage("No harness runner is configured for this session scheduler.").
	WithDetails(map[string]string{"reason": "runner_unavailable"}).
	WithDiagnosis(errno.CategoryRuntime, errno.StageHarnessExec, "runner_unavailable")

// ErrStopUnknown is returned (HTTP 503 session.stop_unknown) when StopSession
// cannot confirm that an active run or underlying harness process has exited
// after graceful cancellation and ForceKill escalation.
var ErrStopUnknown = errno.SessionStopUnknown.
	WithMessage("Could not confirm that the underlying run process exited after force kill.").
	WithDiagnosis(errno.CategoryRuntime, errno.StageHarnessExec, "stop_unconfirmed")

// ErrCodeServerRestarted is persisted on runs interrupted by an ello-server restart.
const ErrCodeServerRestarted = "common.service_unavailable"

// IsNoReplyText reports whether an assistant response consists solely of the
// single-turn silence marker NO_REPLY (ignoring surrounding whitespace).
func IsNoReplyText(text string) bool {
	return strings.TrimSpace(text) == "NO_REPLY"
}

// RunStatus represents the persisted lifecycle state of a run.
type RunStatus string

// Canonical RunStatus values enforced by ck_runs_status.
const (
	RunStatusQueued         RunStatus = "queued"
	RunStatusRunning        RunStatus = "running"
	RunStatusWaitingForUser RunStatus = "waiting_for_user"
	RunStatusWaitingForPeer RunStatus = "waiting_for_peer"
	RunStatusCompleted      RunStatus = "completed"
	RunStatusFailed         RunStatus = "failed"
	RunStatusCancelled      RunStatus = "cancelled"
	RunStatusInterrupted    RunStatus = "interrupted"
)

// DeliveryMode controls how mid-run messages are handled.
type DeliveryMode string

// Supported message delivery modes.
const (
	DeliveryAuto      DeliveryMode = "auto"
	DeliverySteer     DeliveryMode = "steer"
	DeliveryQueue     DeliveryMode = "queue"
	DeliveryInterrupt DeliveryMode = "interrupt"
)

// QueueItemStatus represents the lifecycle state of a run_queue_items row.
type QueueItemStatus string

// Canonical QueueItemStatus values enforced by ck_run_queue_status.
const (
	QueueStatusQueued    QueueItemStatus = "queued"
	QueueStatusSteering  QueueItemStatus = "steering"
	QueueStatusInjected  QueueItemStatus = "injected"
	QueueStatusConsumed  QueueItemStatus = "consumed"
	QueueStatusCancelled QueueItemStatus = "cancelled"
)

// SubmissionDisposition describes the outcome of submitting a message.
type SubmissionDisposition string

// Supported message submission dispositions.
const (
	DispositionStarted      SubmissionDisposition = "started"
	DispositionSteered      SubmissionDisposition = "steered"
	DispositionQueued       SubmissionDisposition = "queued"
	DispositionInterrupting SubmissionDisposition = "interrupting"
)

// Priority tiers for run scheduling.
const (
	PriorityInteractive   int64 = 100
	PrioritySwarmCritical int64 = 90
	PriorityDelegation    int64 = 80
	PriorityConnector     int64 = 60
	PriorityBackground    int64 = 20
)

// DefaultPriorityForTrigger returns the canonical scheduling priority for triggerKind.
func DefaultPriorityForTrigger(triggerKind string) int64 {
	switch triggerKind {
	case "user", "approval_resume":
		return PriorityInteractive
	case "swarm_critical_wake":
		return PrioritySwarmCritical
	case "delegation", "mailbox_wake":
		return PriorityDelegation
	case "connector":
		return PriorityConnector
	default:
		return PriorityBackground
	}
}

// IsBackgroundTrigger reports whether triggerKind counts against background quota.
func IsBackgroundTrigger(triggerKind string) bool {
	return triggerKind == "automation" || triggerKind == "memory_tidy"
}

// EffectiveConfig captures resolved runtime configuration for a session.
type EffectiveConfig struct {
	Model          *string `json:"model"`
	FallbackModel  *string `json:"fallback_model"`
	Effort         string  `json:"effort"`
	Fast           bool    `json:"fast"`
	PermissionMode string  `json:"permission_mode"`
	ComputerTarget string  `json:"computer_target"`
}

// ReadGlobalDefaultPermissionMode reads `default_permission_mode` from the
// `"global"` JSON row in `app_settings`, defaulting to `"accept_edits"`.
func ReadGlobalDefaultPermissionMode(ctx context.Context, db *dal.DBPair) string {
	if db == nil {
		return "accept_edits"
	}
	row, err := db.Settings().Get(ctx, "global")
	if err != nil || row == nil || strings.TrimSpace(row.ValueJSON) == "" {
		return "accept_edits"
	}
	var cfg struct {
		DefaultPermissionMode string `json:"default_permission_mode"`
	}
	if err := json.Unmarshal([]byte(row.ValueJSON), &cfg); err != nil {
		return "accept_edits"
	}
	mode := strings.TrimSpace(cfg.DefaultPermissionMode)
	if isValidConcretePermissionMode(mode) {
		return mode
	}
	return "accept_edits"
}

func isValidConcretePermissionMode(mode string) bool {
	switch mode {
	case "ask", "accept_edits", "smart_auto", "full_access":
		return true
	default:
		return false
	}
}

// ResolveEffectiveConfig merges session overrides, bot defaults, and the
// global default permission mode following strict 3-tier precedence:
//
//	session.permission_mode_override > bot.default_permission_mode > global.default_permission_mode ("accept_edits" fallback)
func ResolveEffectiveConfig(row *model.Session, bot *model.Bot, globalDefaultPermMode ...string) EffectiveConfig {
	effModel := sse.CloneStringPtr(row.ModelOverride)
	var fallback *string
	effort := "medium"
	fast := false
	permMode := "accept_edits"
	if len(globalDefaultPermMode) > 0 && isValidConcretePermissionMode(strings.TrimSpace(globalDefaultPermMode[0])) {
		permMode = strings.TrimSpace(globalDefaultPermMode[0])
	}
	compTarget := "local"

	if bot != nil {
		if effModel == nil {
			effModel = sse.CloneStringPtr(bot.DefaultModel)
		}
		fallback = sse.CloneStringPtr(bot.FallbackModel)
		if bot.DefaultEffort != "" {
			effort = bot.DefaultEffort
		}
		fast = bot.DefaultFast != 0
		if isValidConcretePermissionMode(strings.TrimSpace(bot.DefaultPermissionMode)) {
			permMode = strings.TrimSpace(bot.DefaultPermissionMode)
		}
		if bot.ComputerTarget != "" {
			compTarget = bot.ComputerTarget
		}
	}
	if row.EffortOverride != nil && *row.EffortOverride != "" {
		effort = *row.EffortOverride
	}
	if row.FastOverride != nil {
		fast = *row.FastOverride != 0
	}
	if row.PermissionModeOverride != nil && isValidConcretePermissionMode(strings.TrimSpace(*row.PermissionModeOverride)) {
		permMode = strings.TrimSpace(*row.PermissionModeOverride)
	}
	if row.ComputerTargetOverride != nil && *row.ComputerTargetOverride != "" {
		compTarget = *row.ComputerTargetOverride
	}
	return EffectiveConfig{
		Model:          effModel,
		FallbackModel:  fallback,
		Effort:         effort,
		Fast:           fast,
		PermissionMode: permMode,
		ComputerTarget: compTarget,
	}
}

// ResumeSessionRequest defines parameters for POST /v1/sessions/{sid}/resume.
type ResumeSessionRequest struct {
	FallbackModel       *string `json:"fallback_model,omitempty"`
	AllowInPlaceHandoff bool    `json:"allow_in_place_handoff,omitempty"`
}

// QueueItemResponse represents a pending Steer/Queue entry for GET/PATCH/POST queue routes.
type QueueItemResponse struct {
	ID           string            `json:"id"`
	SessionID    string            `json:"session_id"`
	DeliveryMode DeliveryMode      `json:"delivery_mode"`
	Status       QueueItemStatus   `json:"status"`
	InputID      string            `json:"input_id"`
	SourceKind   string            `json:"source_kind"`
	Text         string            `json:"text"`
	Parts        []json.RawMessage `json:"parts"`
	Segments     []json.RawMessage `json:"segments"`
	Position     int64             `json:"position"`
	CreatedAt    string            `json:"created_at"`
	UpdatedAt    string            `json:"updated_at"`
}

// RunInputItem is the normalized turn input passed to RunScheduler and RunnerPort.
type RunInputItem struct {
	InputID           string            `json:"input_id"`
	Text              string            `json:"text"`
	Parts             []json.RawMessage `json:"parts,omitempty"`
	Segments          []json.RawMessage `json:"segments,omitempty"`
	MentionedBotIDs   []string          `json:"mentioned_bot_ids,omitempty"`
	ReplyToNodeID     *string           `json:"reply_to_node_id,omitempty"`
	SourceKind        string            `json:"source_kind,omitempty"`
	SourceConnectorID *string           `json:"source_connector_id,omitempty"`
	Traceparent       string            `json:"traceparent,omitempty"`
	Tracestate        string            `json:"tracestate,omitempty"`
}

// RunSubmissionResult reports how RunScheduler accepted a message submission.
type RunSubmissionResult struct {
	Disposition  SubmissionDisposition
	SessionID    string
	RunID        *string
	NodeID       *string
	QueueItemID  *string
	DeliveryMode DeliveryMode
}

// StartupRecoveryReport summarizes work done by RecoverOnStartup.
type StartupRecoveryReport struct {
	InterruptedRunIDs           []string `json:"interrupted_run_ids"`
	InterruptedSessionIDs       []string `json:"interrupted_session_ids"`
	InterruptedDispatchIDs      []string `json:"interrupted_dispatch_ids"`
	AutoResumedSessionIDs       []string `json:"auto_resumed_session_ids"`
	ContinueThreadsAfterRestart bool     `json:"continue_threads_after_restart"`
	RecoveredDispatchIDs        []string `json:"recovered_dispatch_ids"`
	DrainedQueueSessionIDs      []string `json:"drained_queue_session_ids"`
}

// RunnerCapabilities declares runtime features supported by a harness backend.
type RunnerCapabilities struct {
	LiveSteer           bool
	NativeRewindAnyNode bool
	NativeForkAtHead    bool
	NativeCompact       bool
}

// RunExecRequest provides all context required by RunnerPort to execute a single run.
type RunExecRequest struct {
	RunID                   string
	SessionID               string
	BotID                   string
	BotName                 string
	ProjectID               string
	AllowedSkills           []string
	ScratchDir              string
	HarnessID               sse.HarnessID
	HarnessRef              *string
	RollbackTurns           int
	FallbackHandoffMarkdown string
	Model                   string
	FallbackModel           string
	Effort                  string
	Fast                    bool
	PermissionMode          string
	SystemPrompt            string
	FirstRunPrompt          string
	CWD                     string
	BoundaryRoots           []string
	AllowFullAccess         bool
	Inputs                  []RunInputItem
	HandoffMarkdown         string
	ContextDeltaMarkdown    string
	RefreshSystemPrompt     func(ctx context.Context) (systemPrompt string, contextDelta string, err error)
	EventBus                *sse.EventBus
}

// RunUsage holds token counts and resolved model identity reported by a completed run.
type RunUsage struct {
	Model            string `json:"model,omitempty"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	ReasoningTokens  int64  `json:"reasoning_tokens,omitempty"`
}

// RunOutcome summarizes the terminal result of an executed run.
type RunOutcome struct {
	Status             RunStatus
	AssistantText      string
	AssistantPersisted bool
	Silent             bool
	ContextEmitted     bool
	HarnessRef         *string
	Usage              *RunUsage
	CostUSDEst         float64
	CacheSavingsUSDEst float64
	ContextTokens      int64
	ContextWindow      int64
	ContextBreakdown   *sse.ContextBreakdown
	LastSuggestion     *string
	HasFileChanges     bool
	RollbackCommitted  bool
	ErrorCode          *string
	ErrorMessage       *string
}

// RunHandle controls a live executing run spawned by RunnerPort.
type RunHandle interface {
	RunID() string
	PID() int
	Steer(ctx context.Context, item RunInputItem) (bool, error)
	Cancel(ctx context.Context) error
	ForceKill(ctx context.Context) error
	Wait(ctx context.Context) (RunOutcome, error)
}

// TraceContextProvider is an optional interface implemented by RunHandle
// instances that own an active OpenTelemetry run span, exposing its
// SpanContext so RunScheduler can persist runs.trace_id in SQLite.
type TraceContextProvider interface {
	RunSpanContext() trace.SpanContext
}

// RunnerPort decouples RunScheduler from concrete external/native harness implementations.
type RunnerPort interface {
	Capabilities(harnessID sse.HarnessID) RunnerCapabilities
	StartRun(ctx context.Context, req RunExecRequest) (RunHandle, error)
}

// GitCheckpointPort abstracts worktree checkpoint creation and restoration for Rewind/Restore.
type GitCheckpointPort interface {
	CreateCheckpoint(ctx context.Context, worktreePath, label string) (string, error)
	RestoreCheckpoint(ctx context.Context, worktreePath, checkpointRef string) error
}

// --- Managed run lifecycle ---

func (s *RunScheduler) spawnManagedRunLocked(
	ctx context.Context,
	sessRow *model.Session,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
) error {
	return s.spawnManagedRunWithHandoffLocked(ctx, sessRow, inputs, triggerKind, priority, runID, dispatchID, "")
}

// createQueuedRunRowLocked inserts a queued runs row in SQLite before any
// session_nodes row references runID through session_nodes.run_id FK.
func (s *RunScheduler) createQueuedRunRowLocked(
	ctx context.Context,
	sessRow *model.Session,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
) error {
	now := s.db.NowISO()
	runRow := &model.Run{
		ID:          runID,
		SessionID:   sessRow.ID,
		BotID:       sessRow.BotID,
		HarnessID:   sessRow.HarnessID,
		Status:      string(RunStatusQueued),
		TriggerKind: persistedRunTriggerKind(triggerKind),
		Priority:    priority,
		CreatedAt:   now,
		DispatchID:  sse.CloneStringPtr(dispatchID),
	}
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Run.WithContext(ctx).Create(runRow); cErr != nil {
			return nil, fmt.Errorf("insert run %q: %w", runID, cErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionCreated,
			EntityID: runID,
			Scope:    map[string]string{"bot_id": sessRow.BotID, "session_id": sessRow.ID, "run_id": runID},
			Patch:    runStatusPatch{Status: string(RunStatusQueued)},
		}}, nil
	})
}

// deleteQueuedRunRowLocked rolls back a pre-created queued run row inside
// WriteTx and emits a compensating run deletion change_event so Global SSE
// subscribers never observe a dangling queued run.
func (s *RunScheduler) deleteQueuedRunRowLocked(ctx context.Context, runID string) {
	cleanID := strings.TrimSpace(runID)
	if s == nil || s.db == nil || cleanID == "" {
		return
	}
	cleanupCtx := context.WithoutCancel(ctx)
	if err := s.db.WriteTx(cleanupCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		r := tx.Run
		row, fErr := r.WithContext(cleanupCtx).
			Where(r.ID.Eq(cleanID), r.Status.Eq(string(RunStatusQueued))).
			First()
		if fErr != nil {
			if errors.Is(fErr, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, fErr
		}
		res, dErr := r.WithContext(cleanupCtx).
			Where(r.ID.Eq(cleanID), r.Status.Eq(string(RunStatusQueued))).
			Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			return nil, nil
		}
		return []dal.OutboxEvent{{
			Entity:   "run",
			Action:   dal.ChangeActionDeleted,
			EntityID: row.ID,
			Scope:    map[string]string{"bot_id": row.BotID, "session_id": row.SessionID, "run_id": row.ID},
		}}, nil
	}); err != nil {
		s.logger.WarnContext(cleanupCtx, "scheduler: failed to roll back pre-created queued run",
			"run_id", cleanID, "error", err)
	}
}

func (s *RunScheduler) spawnManagedRunWithHandoffLocked(
	ctx context.Context,
	sessRow *model.Session,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	runID string,
	dispatchID *string,
	handoffContext string,
) error {
	freshSess, switchHandoff, err := s.applyPendingHarnessSwitch(ctx, sessRow, runID)
	if err != nil {
		return err
	}
	sessRow = freshSess
	mergedHandoff := joinNonEmpty("\n\n", switchHandoff, handoffContext)

	existingRun, rErr := s.db.ReaderQuery.Run.WithContext(ctx).
		Where(s.db.ReaderQuery.Run.ID.Eq(runID)).
		First()
	if rErr != nil && !errors.Is(rErr, gorm.ErrRecordNotFound) {
		return fmt.Errorf("check pre-created run %q: %w", runID, rErr)
	}
	if errors.Is(rErr, gorm.ErrRecordNotFound) || existingRun == nil {
		if cErr := s.createQueuedRunRowLocked(ctx, sessRow, triggerKind, priority, runID, dispatchID); cErr != nil {
			return cErr
		}
	} else {
		persistedTrigger := persistedRunTriggerKind(triggerKind)
		if existingRun.HarnessID != sessRow.HarnessID ||
			existingRun.TriggerKind != persistedTrigger ||
			existingRun.Priority != priority ||
			!equalOptionalStringPtr(existingRun.DispatchID, dispatchID) {
			if uErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				r := tx.Run
				assigns := []field.AssignExpr{
					r.HarnessID.Value(sessRow.HarnessID),
					r.TriggerKind.Value(persistedTrigger),
					r.Priority.Value(priority),
				}
				if dispatchID != nil && strings.TrimSpace(*dispatchID) != "" {
					assigns = append(assigns, r.DispatchID.Value(strings.TrimSpace(*dispatchID)))
				} else {
					assigns = append(assigns, r.DispatchID.Null())
				}
				if _, wErr := r.WithContext(ctx).Where(r.ID.Eq(runID)).UpdateSimple(assigns...); wErr != nil {
					return nil, fmt.Errorf("sync pre-created run %q: %w", runID, wErr)
				}
				return nil, nil
			}); uErr != nil {
				return uErr
			}
		}
	}

	harnessID := sse.NormalizeHarnessID(sessRow.HarnessID)
	tp, ts := firstTraceHeadersFromInputs(inputs)
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	active := &activeRunState{
		runID:            runID,
		sessionID:        sessRow.ID,
		botID:            sessRow.BotID,
		harnessID:        harnessID,
		dispatchID:       sse.CloneStringPtr(dispatchID),
		traceparent:      tp,
		tracestate:       ts,
		cancelFunc:       cancel,
		drainQueueOnExit: true,
		done:             make(chan struct{}),
	}
	s.activeMu.Lock()
	if s.closing {
		s.activeMu.Unlock()
		cancel()
		return errno.ServiceUnavailable.WithMessage("Session scheduler is shutting down.")
	}
	peerActive := false
	for _, other := range s.activeByRun {
		if other != nil && other.botID == sessRow.BotID && other.sessionID != sessRow.ID {
			peerActive = true
			break
		}
	}
	s.botRunSeq[sessRow.BotID]++
	active.startBotSeq = s.botRunSeq[sessRow.BotID]
	active.hadPeerBotRunAtStart = peerActive
	s.activeBySession[sessRow.ID] = active
	s.activeByRun[runID] = active
	s.bgWG.Add(1)
	s.activeMu.Unlock()

	if s.activity != nil {
		s.activity.TrackRun(runID, sessRow.BotID, sessRow.ID, sessRow.ParentSessionID, RunStatusQueued)
	}
	s.publishRunState(sessRow.ID, harnessID, runID, RunStatusQueued)
	s.signalOrphanWatcher()

	sessCopy := *sessRow
	gopool.CtxGo(runCtx, func() {
		defer s.bgWG.Done()
		s.executeRun(runCtx, &sessCopy, active, inputs, triggerKind, priority, mergedHandoff)
	})
	return nil
}

func firstTraceHeadersFromInputs(inputs []RunInputItem) (traceparent, tracestate string) {
	for _, inp := range inputs {
		if tp := strings.TrimSpace(inp.Traceparent); tp != "" {
			return tp, strings.TrimSpace(inp.Tracestate)
		}
	}
	return "", ""
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, sep)
}

func (s *RunScheduler) executeRun(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	triggerKind string,
	priority int64,
	handoffMarkdown string,
) {
	defer s.finalizeActiveRun(ctx, active)

	persistCtx := context.WithoutCancel(ctx)
	permit, err := s.gate.Acquire(ctx, active.runID, active.botID, active.harnessID, priority, IsBackgroundTrigger(triggerKind))
	if err != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}
	defer s.gate.Release(permit)

	if _, staggerErr := s.gate.ApplyLaunchStagger(ctx, active.harnessID); staggerErr != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}
	if ctx.Err() != nil {
		s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
		return
	}

	updatedRun, uErr := s.updateRunStatus(ctx, active.runID, sessRow.ID, sessRow.BotID, RunStatusRunning, nil, nil)
	if uErr != nil {
		if ctx.Err() != nil {
			s.persistTerminalOutcome(persistCtx, sessRow, active, RunOutcome{Status: RunStatusCancelled})
			return
		}
		s.logger.WarnContext(ctx, "failed to mark run running", "run_id", active.runID, "error", uErr)
	}
	startedAt := ""
	if updatedRun != nil && updatedRun.StartedAt != nil && *updatedRun.StartedAt != "" {
		startedAt = *updatedRun.StartedAt
	} else {
		startedAt = s.db.NowISO()
	}
	s.appendRunStartedRecord(ctx, sessRow.ID, active.runID, startedAt)
	s.publishRunState(sessRow.ID, active.harnessID, active.runID, RunStatusRunning)

	runCtx := tracer.ExtractTraceContext(ctx, active.traceparent, active.tracestate)
	outcome := s.invokeRunner(runCtx, sessRow, active, inputs, handoffMarkdown)
	s.persistTerminalOutcome(persistCtx, sessRow, active, outcome)
}

func (s *RunScheduler) invokeRunner(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	handoffMarkdown string,
) RunOutcome {
	if ctx.Err() != nil {
		code := errno.SessionRunCancelled.Code
		return RunOutcome{Status: RunStatusCancelled, ErrorCode: &code}
	}
	// Never fabricate a fake completed outcome when no runner is wired: surface
	// an explicit RunStatusFailed with ErrRunnerUnavailable so callers and UI
	// detect missing execution wiring immediately.
	if s.runner == nil {
		code := ErrRunnerUnavailable.Code()
		msg := ErrRunnerUnavailable.Detail()
		s.logger.ErrorContext(ctx, "run cannot execute: scheduler runner is nil",
			"run_id", active.runID,
			"session_id", sessRow.ID,
			"harness_id", string(active.harnessID),
		)
		s.publishError(ctx, sessRow.ID, active.harnessID, &active.runID, ErrRunnerUnavailable)
		return RunOutcome{
			Status:       RunStatusFailed,
			ErrorCode:    &code,
			ErrorMessage: &msg,
		}
	}
	req, syncPlan := s.buildRunExecRequest(ctx, sessRow, active, inputs, handoffMarkdown)
	if ctx.Err() != nil {
		s.rollbackFailedInitialFreeze(ctx, syncPlan)
		code := errno.SessionRunCancelled.Code
		return RunOutcome{Status: RunStatusCancelled, ErrorCode: &code}
	}
	parentSpanID := ""
	if parentSC := trace.SpanContextFromContext(ctx); parentSC.IsValid() {
		parentSpanID = parentSC.SpanID().String()
	}
	handle, err := s.runner.StartRun(ctx, req)
	if err != nil {
		s.rollbackFailedInitialFreeze(ctx, syncPlan)
		if traceID := tracer.ActiveTraceID(ctx); tracer.IsValidTraceID(traceID) {
			active.mu.Lock()
			active.traceID = traceID
			active.mu.Unlock()
			s.recordRunTraceID(ctx, active.runID, traceID, parentSpanID)
		}
		if ctx.Err() != nil {
			code := errno.SessionRunCancelled.Code
			return RunOutcome{Status: RunStatusCancelled, ErrorCode: &code}
		}
		safeErr, code, msg := s.safeErrorForOutcome(err, errno.HarnessExecutionError)
		s.publishError(ctx, sessRow.ID, active.harnessID, &active.runID, safeErr)
		return RunOutcome{Status: RunStatusFailed, ErrorCode: &code, ErrorMessage: &msg}
	}
	s.commitAcceptedPromptDelta(ctx, syncPlan)

	spanCtx := ctx
	if provider, ok := handle.(TraceContextProvider); ok {
		if sc := provider.RunSpanContext(); sc.IsValid() {
			spanCtx = trace.ContextWithSpanContext(ctx, sc)
		}
	}
	if traceID := tracer.ActiveTraceID(spanCtx); tracer.IsValidTraceID(traceID) {
		active.mu.Lock()
		active.traceID = traceID
		active.mu.Unlock()
		s.recordRunTraceID(ctx, active.runID, traceID, parentSpanID)
	}

	active.mu.Lock()
	active.handle = handle
	cancelled := active.cancelRequested
	active.mu.Unlock()
	if cancelled {
		_ = handle.Cancel(context.WithoutCancel(ctx))
	}
	if pid := handle.PID(); pid > 0 {
		s.recordRunPID(ctx, active.runID, int64(pid))
	}

	outcome, waitErr := handle.Wait(ctx)
	if outcome.Usage != nil && strings.TrimSpace(outcome.Usage.Model) == "" && strings.TrimSpace(req.Model) != "" {
		outcome.Usage.Model = strings.TrimSpace(req.Model)
	}
	if waitErr != nil {
		// Preserve partial AssistantText, HarnessRef, Usage, HasFileChanges, and
		// ContextTokens collected before cancellation or failure so terminal
		// persistence writes the interrupted output to the session journal.
		if ctx.Err() != nil {
			outcome.Status = RunStatusCancelled
			if outcome.ErrorCode == nil {
				code := errno.SessionRunCancelled.Code
				outcome.ErrorCode = &code
			}
			return outcome
		}
		outcome.Status = RunStatusFailed
		_, code, msg := s.safeErrorForOutcome(waitErr, errno.HarnessExecutionError)
		if outcome.ErrorCode == nil {
			outcome.ErrorCode = &code
		}
		if outcome.ErrorMessage == nil {
			outcome.ErrorMessage = &msg
		}
		return outcome
	}
	if outcome.Status == "" {
		outcome.Status = RunStatusCompleted
	}
	s.refreshPostRunSelfMemoryBaseline(ctx, active, syncPlan, outcome)
	return outcome
}

func (s *RunScheduler) wasSoloBotRun(active *activeRunState) bool {
	if s == nil || active == nil || active.hadPeerBotRunAtStart {
		return false
	}
	s.activeMu.Lock()
	curSeq := s.botRunSeq[active.botID]
	peerActive := false
	for _, other := range s.activeByRun {
		if other != nil && other != active && other.botID == active.botID && other.sessionID != active.sessionID {
			peerActive = true
			break
		}
	}
	s.activeMu.Unlock()
	return !peerActive && curSeq == active.startBotSeq
}

func (s *RunScheduler) buildRunExecRequest(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	inputs []RunInputItem,
	handoffMarkdown string,
) (RunExecRequest, *runPromptSyncPlan) {
	var botRow *model.Bot
	if b, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(sessRow.BotID)).First(); err == nil {
		botRow = b
	} else if !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, context.Canceled) {
		s.logger.WarnContext(ctx, "failed to load bot config for run", "bot_id", sessRow.BotID, "run_id", active.runID, "error", err)
	}
	globalPerm := ReadGlobalDefaultPermissionMode(ctx, s.db)
	eff := ResolveEffectiveConfig(sessRow, botRow, globalPerm)
	modelName := ""
	if eff.Model != nil {
		modelName = *eff.Model
	}
	fallbackModel := ""
	if eff.FallbackModel != nil {
		fallbackModel = *eff.FallbackModel
	}
	allowedSkills := parseBotAllowedSkills(botRow)

	var (
		cwd           string
		boundaryRoots []string
		wtBranch      string
		wtPath        string
		projID        string
		projName      string
		projRootPath  string
	)
	if sessRow.ProjectID != nil && *sessRow.ProjectID != "" {
		projID = *sessRow.ProjectID
	}
	if sessRow.WorktreeID != nil {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First(); err == nil {
			cwd = wt.Path
			wtBranch = wt.Branch
			wtPath = wt.Path
			if projID == "" && wt.ProjectID != "" {
				projID = wt.ProjectID
			}
			if wt.Path != "" {
				boundaryRoots = appendUniqueRoot(boundaryRoots, wt.Path)
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "failed to load worktree for run", "worktree_id", *sessRow.WorktreeID, "run_id", active.runID, "error", err)
		}
	}
	if projID != "" {
		if p, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(projID)).First(); err == nil {
			projName = p.Name
			projRootPath = p.RootPath
			if p.RootPath != "" {
				if cwd == "" {
					cwd = p.RootPath
				}
				boundaryRoots = appendUniqueRoot(boundaryRoots, p.RootPath)
			}
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "failed to load project for run", "project_id", projID, "run_id", active.runID, "error", err)
		}
	}

	var (
		forkedFromID  string
		forkedAtNode  string
		forkAnchorSeq int64
		originSnippet string
	)
	if sessRow.ForkedFromSessionID != nil {
		forkedFromID = strings.TrimSpace(*sessRow.ForkedFromSessionID)
	}
	if sessRow.ForkedAtNodeID != nil {
		forkedAtNode = strings.TrimSpace(*sessRow.ForkedAtNodeID)
	}
	if sessRow.SessionKind == "btw" && forkedFromID != "" && s.journal != nil {
		anchorMeta := s.journal.ResolveForkAnchorMeta(ctx, forkedFromID, sessRow.ForkedAtNodeID)
		if anchorMeta.AnchorSeq != nil {
			forkAnchorSeq = *anchorMeta.AnchorSeq
		}
		if anchorMeta.OriginSnippet != nil {
			originSnippet = *anchorMeta.OriginSnippet
		}
	}

	if ctx.Err() != nil {
		return RunExecRequest{}, nil
	}

	var harnessRef *string
	if sessRow.HarnessRefStale == 0 {
		harnessRef = sse.CloneStringPtr(sessRow.HarnessRef)
	}

	var (
		systemPrompt   string
		firstRunPrompt string
		contextDeltaMD string
		elloHome       string
		syncPlan       *runPromptSyncPlan
	)
	if asm := s.getPromptAssembler(); asm != nil {
		elloHome = strings.TrimSpace(asm.ElloHome())
		if cwd == "" && elloHome != "" {
			if botWS := ensureUnboundBotWorkspace(elloHome, sessRow.BotID); botWS != "" {
				cwd = botWS
				boundaryRoots = appendUniqueRoot(boundaryRoots, botWS)
			}
		}
		botName := sessRow.BotID
		botRole := ""
		if botRow != nil {
			if strings.TrimSpace(botRow.Name) != "" {
				botName = botRow.Name
			}
			botRole = botRow.Role
		}
		promptIn := sessionprompt.Input{
			BotID:               sessRow.BotID,
			BotName:             botName,
			BotRole:             botRole,
			SessionID:           sessRow.ID,
			SessionKind:         sessRow.SessionKind,
			ForkedFromSessionID: forkedFromID,
			ForkedAtNodeID:      forkedAtNode,
			ForkAnchorSeq:       forkAnchorSeq,
			OriginSnippet:       originSnippet,
			HarnessID:           active.harnessID,
			ProjectID:           projID,
			ProjectName:         projName,
			ProjectRootPath:     projRootPath,
			BoundProjects:       s.LoadBotBoundProjects(ctx, sessRow.BotID),
			WorktreeBranch:      wtBranch,
			WorktreePath:        wtPath,
			PermissionMode:      eff.PermissionMode,
			FirstRun:            s.isFirstRun(ctx, sessRow, active.runID),
		}
		systemPrompt, firstRunPrompt, contextDeltaMD, syncPlan = s.resolvePromptAndDelta(
			ctx,
			asm,
			sessRow,
			active,
			harnessRef,
			promptIn,
		)
	}
	if elloHome == "" {
		elloHome = strings.TrimSpace(os.Getenv("ELLO_HOME"))
	}
	var scratchDir string
	if elloHome != "" {
		if botWS := ensureUnboundBotWorkspace(elloHome, sessRow.BotID); botWS != "" {
			boundaryRoots = appendUniqueRoot(boundaryRoots, botWS)
		}
		for _, itemID := range CollectLinkedWorkItemIDs(ctx, s.db, sessRow.ID) {
			if artDir := ensureLinkedItemArtifactsDir(elloHome, itemID); artDir != "" {
				boundaryRoots = appendUniqueRoot(boundaryRoots, artDir)
			}
		}
		if scratch := safefs.ScratchDirFor(elloHome, sessRow.ID); scratch != "" {
			if ensured, scErr := visuals.NewVisualScratchService(elloHome).EnsureScratchDir(sessRow.ID); scErr == nil && ensured != "" {
				scratch = ensured
			} else if scErr != nil {
				s.logger.WarnContext(ctx, "failed to ensure session scratch directory before run",
					"session_id", sessRow.ID, "run_id", active.runID, "error", scErr)
			}
			scratchDir = scratch
			boundaryRoots = appendUniqueRoot(boundaryRoots, scratch)
		}
	}

	resolvedHandoff, rollbackTurns, fallbackHandoff := s.resolveExternalContextSync(
		ctx,
		sessRow,
		active,
		harnessRef,
		handoffMarkdown,
		forkAnchorSeq,
		originSnippet,
	)
	botName := ""
	if botRow != nil {
		botName = strings.TrimSpace(botRow.Name)
	}
	return RunExecRequest{
		RunID:                   active.runID,
		SessionID:               sessRow.ID,
		BotID:                   sessRow.BotID,
		BotName:                 botName,
		ProjectID:               projID,
		AllowedSkills:           allowedSkills,
		ScratchDir:              scratchDir,
		HarnessID:               active.harnessID,
		HarnessRef:              harnessRef,
		RollbackTurns:           rollbackTurns,
		FallbackHandoffMarkdown: fallbackHandoff,
		Model:                   modelName,
		FallbackModel:           fallbackModel,
		Effort:                  eff.Effort,
		Fast:                    eff.Fast,
		PermissionMode:          eff.PermissionMode,
		SystemPrompt:            systemPrompt,
		FirstRunPrompt:          firstRunPrompt,
		CWD:                     cwd,
		BoundaryRoots:           boundaryRoots,
		AllowFullAccess:         eff.PermissionMode == "full_access",
		HandoffMarkdown:         resolvedHandoff,
		ContextDeltaMarkdown:    contextDeltaMD,
		RefreshSystemPrompt:     s.makePromptRebuildRefresher(syncPlan),
		Inputs:                  inputs,
		EventBus:                s.bus,
	}, syncPlan
}

func appendUniqueRoot(roots []string, candidate string) []string {
	trimmed := strings.TrimSpace(candidate)
	if trimmed == "" || slices.Contains(roots, trimmed) {
		return roots
	}
	return append(roots, trimmed)
}

func parseBotAllowedSkills(botRow *model.Bot) []string {
	if botRow == nil || strings.TrimSpace(botRow.AllowedSkillsJSON) == "" {
		return nil
	}
	var raw []string
	if err := json.Unmarshal([]byte(botRow.AllowedSkillsJSON), &raw); err != nil || len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if trimmed := strings.TrimSpace(s); trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

type journalNoticeMetadataSnapshot struct {
	SourceSessionID string `json:"source_session_id"`
}

type journalNoticeSnapshot struct {
	Code     string                         `json:"code"`
	Text     string                         `json:"text"`
	Metadata *journalNoticeMetadataSnapshot `json:"metadata,omitempty"`
}

type journalCompactionSnapshot struct {
	Summary         string `json:"summary"`
	FirstKeptNodeID string `json:"first_kept_node_id"`
}

type journalRewindAppliedSnapshot struct {
	RewindID           string `json:"rewind_id"`
	DiscardedUserTurns int    `json:"discarded_user_turns"`
}

// resolveExternalContextSync synthesizes handoff context and Codex rollback
// counts for external CLI engines (`Claude`, `Codex`, `AGY`):
//   - When harnessRef is nil (fresh thread after `/compact`, Claude/AGY `Rewind`,
//     or `HandoverSession(fork_new_session)` / `ForkSession`), automatically
//     compiles active pre-turn context (compaction checkpoint + kept tail,
//     persisted `handoff.received`/`handoff.pack`, or recent-turns handoff pack).
//   - When harnessRef is non-nil, injects out-of-band `side_chat.merged` and
//     `session.handover` notices appended strictly after the last synced run
//     node once without invalidating external KV caches, and computes pending
//     Codex `thread/rollback` turns (+ fallback pre-rewind summary).
func (s *RunScheduler) resolveExternalContextSync(
	ctx context.Context,
	sessRow *model.Session,
	active *activeRunState,
	harnessRef *string,
	explicitHandoff string,
	forkAnchorSeq int64,
	originSnippet string,
) (handoffMD string, rollbackTurns int, fallbackHandoff string) {
	if active.harnessID == sse.HarnessNative || s.journal == nil || s.db == nil {
		return explicitHandoff, 0, ""
	}
	preNodes, preRecs, err := s.loadPreTurnActiveRecords(ctx, sessRow.ID, active.runID)
	if err != nil {
		s.logger.WarnContext(ctx, "failed to inspect pre-turn records for external context sync",
			"session_id", sessRow.ID, "run_id", active.runID, "error", err)
		return explicitHandoff, 0, ""
	}

	if harnessRef == nil || strings.TrimSpace(*harnessRef) == "" {
		if strings.TrimSpace(explicitHandoff) != "" {
			return explicitHandoff, 0, ""
		}
		return synthesizePreTurnExternalHandoff(sessRow, preNodes, preRecs, forkAnchorSeq, originSnippet), 0, ""
	}

	lastSyncedIdx := -1
	for i := len(preNodes) - 1; i >= 0; i-- {
		n := preNodes[i]
		if n != nil && n.Kind == daljournal.KindItem && n.RunID != nil && *n.RunID != "" && *n.RunID != active.runID {
			lastSyncedIdx = i
			break
		}
	}
	var deltaBlocks []string
	for i := lastSyncedIdx + 1; i < len(preNodes) && i < len(preRecs); i++ {
		rec := preRecs[i]
		if rec == nil || rec.Kind != daljournal.KindSystemNotice || len(rec.Data) == 0 {
			continue
		}
		var notice journalNoticeSnapshot
		if json.Unmarshal(rec.Data, &notice) != nil {
			continue
		}
		switch strings.TrimSpace(notice.Code) {
		case "side_chat.merged", "session.handover", "handoff.received", "handoff.pack":
			if txt := strings.TrimSpace(notice.Text); txt != "" {
				deltaBlocks = append(deltaBlocks, txt)
			}
		}
	}
	handoffMD = joinNonEmpty("\n\n", explicitHandoff, strings.Join(deltaBlocks, "\n\n"))

	if active.harnessID == sse.HarnessCodex {
		rollbackTurns = s.computeCodexPendingRollbackTurns(ctx, sessRow.ID, active.runID)
		if rollbackTurns > 0 {
			fallbackHandoff = synthesizePreTurnExternalHandoff(sessRow, preNodes, preRecs, forkAnchorSeq, originSnippet)
		}
	}
	return handoffMD, rollbackTurns, fallbackHandoff
}

func synthesizePreTurnExternalHandoff(
	sessRow *model.Session,
	preNodes []*model.SessionNode,
	preRecs []*daljournal.Record,
	forkAnchorSeq int64,
	originSnippet string,
) string {
	if sessRow == nil || len(preNodes) == 0 || len(preRecs) == 0 {
		return ""
	}
	sourceSessionID := sessRow.ID
	if sessRow.ForkedFromSessionID != nil && strings.TrimSpace(*sessRow.ForkedFromSessionID) != "" {
		sourceSessionID = strings.TrimSpace(*sessRow.ForkedFromSessionID)
	}
	if sessRow.SessionKind == "btw" {
		return synthesizeBtwExternalHandoff(sessRow, sourceSessionID, preRecs, forkAnchorSeq, originSnippet)
	}

	latestCompIdx := -1
	for i := len(preNodes) - 1; i >= 0; i-- {
		if preNodes[i] != nil && preNodes[i].Kind == daljournal.KindCompaction {
			latestCompIdx = i
			break
		}
	}
	if latestCompIdx >= 0 && latestCompIdx < len(preRecs) && preRecs[latestCompIdx] != nil {
		var comp journalCompactionSnapshot
		_ = json.Unmarshal(preRecs[latestCompIdx].Data, &comp)
		startIdx := latestCompIdx + 1
		if target := strings.TrimSpace(comp.FirstKeptNodeID); target != "" {
			for i, n := range preNodes {
				if n != nil && n.NodeID == target {
					startIdx = i
					break
				}
			}
		}
		var tailRecs []*daljournal.Record
		for i := startIdx; i < len(preNodes) && i < len(preRecs); i++ {
			if preNodes[i] != nil && preNodes[i].Kind != daljournal.KindCompaction {
				tailRecs = append(tailRecs, preRecs[i])
			}
		}
		var sections []string
		if s := strings.TrimSpace(comp.Summary); s != "" {
			sections = append(sections, "## Compacted Conversation Summary\n"+s)
		}
		if tailMD := renderContextNoticesAndTurns(sourceSessionID, tailRecs); tailMD != "" {
			sections = append(sections, tailMD)
		}
		return strings.Join(sections, "\n\n")
	}

	var handoffNotices []string
	hasDialogue := false
	for _, rec := range preRecs {
		if rec == nil {
			continue
		}
		switch rec.Kind {
		case daljournal.KindItem:
			hasDialogue = true
		case daljournal.KindSystemNotice:
			var notice journalNoticeSnapshot
			if json.Unmarshal(rec.Data, &notice) == nil {
				switch strings.TrimSpace(notice.Code) {
				case "handoff.received", "handoff.pack", "side_chat.merged", "session.handover":
					if t := strings.TrimSpace(notice.Text); t != "" {
						handoffNotices = append(handoffNotices, t)
					}
				}
			}
		}
	}
	if !hasDialogue {
		return strings.Join(handoffNotices, "\n\n")
	}
	pack := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:        sessionjournal.HandoffRecentTurns,
		SourceSessionID: sourceSessionID,
		ForkedAtNodeID:  sessRow.ForkedAtNodeID,
		Records:         preRecs,
	})
	return joinNonEmpty("\n\n", strings.Join(handoffNotices, "\n\n"), pack)
}

// synthesizeBtwExternalHandoff compiles inherited parent dialogue for a /btw
// side-chat with a wider turn window, true parent SourceSessionID, and explicit
// branch boundary divider. If a cross-harness handoff.pack was already
// persisted at fork time, it is reused directly; if prior /btw turns exist
// after the branch boundary (e.g. after harness ref reset), they are placed
// strictly below the boundary marker.
func synthesizeBtwExternalHandoff(
	sessRow *model.Session,
	parentSessionID string,
	preRecs []*daljournal.Record,
	forkAnchorSeq int64,
	originSnippet string,
) string {
	boundaryIdx := -1
	var persistedHandoff string
	for i, rec := range preRecs {
		if rec == nil || rec.Kind != daljournal.KindSystemNotice || len(rec.Data) == 0 {
			continue
		}
		var notice journalNoticeSnapshot
		if json.Unmarshal(rec.Data, &notice) != nil {
			continue
		}
		code := strings.TrimSpace(notice.Code)
		if code == sessionjournal.BtwBranchBoundaryNoticeCode {
			// A copied-history /btw boundary supersedes any earlier handoff notice
			// inherited from the parent session so parent dialogue turns after
			// that earlier handover are still compiled into the /btw context.
			boundaryIdx = i
			persistedHandoff = ""
		} else if (code == "handoff.pack" || code == "handoff.received") &&
			strings.TrimSpace(notice.Text) != "" &&
			notice.Metadata != nil &&
			strings.TrimSpace(notice.Metadata.SourceSessionID) == parentSessionID {
			persistedHandoff = strings.TrimSpace(notice.Text)
			boundaryIdx = i
		}
	}

	parentRecs := preRecs
	var sideRecs []*daljournal.Record
	if boundaryIdx >= 0 {
		parentRecs = preRecs[:boundaryIdx]
		if boundaryIdx+1 < len(preRecs) {
			sideRecs = preRecs[boundaryIdx+1:]
		}
	}

	var parentSection string
	if persistedHandoff != "" {
		parentSection = persistedHandoff
		if !strings.Contains(parentSection, "[Branch Boundary]") {
			parentSection = joinNonEmpty("\n\n", parentSection, sessionjournal.FormatBtwBranchBoundary(parentSessionID, forkAnchorSeq, originSnippet))
		}
	} else {
		parentSection = sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
			Strategy:        sessionjournal.HandoffBtwBranch,
			SourceSessionID: parentSessionID,
			ForkedAtNodeID:  sessRow.ForkedAtNodeID,
			ForkAnchorSeq:   forkAnchorSeq,
			OriginSnippet:   originSnippet,
			Records:         parentRecs,
		})
	}

	hasSideDialogue := false
	for _, rec := range sideRecs {
		if rec != nil && rec.Kind == daljournal.KindItem {
			hasSideDialogue = true
			break
		}
	}
	if !hasSideDialogue {
		return parentSection
	}
	sidePack := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:        sessionjournal.HandoffFullTranscript,
		SourceSessionID: sessRow.ID,
		Records:         sideRecs,
	})
	return joinNonEmpty("\n\n", parentSection, sidePack)
}

func renderContextNoticesAndTurns(sessionID string, recs []*daljournal.Record) string {
	if len(recs) == 0 {
		return ""
	}
	var notices []string
	hasItems := false
	for _, rec := range recs {
		if rec == nil {
			continue
		}
		if rec.Kind == daljournal.KindItem {
			hasItems = true
			continue
		}
		if rec.Kind == daljournal.KindSystemNotice {
			var n journalNoticeSnapshot
			if json.Unmarshal(rec.Data, &n) == nil {
				switch strings.TrimSpace(n.Code) {
				case "side_chat.merged", "session.handover", "handoff.received", "handoff.pack":
					if t := strings.TrimSpace(n.Text); t != "" {
						notices = append(notices, t)
					}
				}
			}
		}
	}
	if !hasItems {
		return strings.Join(notices, "\n\n")
	}
	pack := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:        sessionjournal.HandoffFullTranscript,
		SourceSessionID: sessionID,
		Records:         recs,
	})
	return joinNonEmpty("\n\n", strings.Join(notices, "\n\n"), pack)
}

func (s *RunScheduler) computeCodexPendingRollbackTurns(ctx context.Context, sessionID, currentRunID string) int {
	sn := s.db.ReaderQuery.SessionNode
	var lastSyncedSeq int64
	// Only consume pending Codex rollbacks once a prior run actually completed
	// or explicitly committed thread/rollback (or recreated a fresh thread).
	// Failed/cancelled StartRun attempts that never mutated the underlying Codex
	// thread must leave RollbackTurns intact for the next retry.
	endedNodes, err := sn.WithContext(ctx).
		Where(
			sn.SessionID.Eq(sessionID),
			sn.RunID.IsNotNull(),
			sn.RunID.Neq(currentRunID),
			sn.Kind.Eq(daljournal.KindRunEnded),
		).
		Order(sn.Seq.Desc()).
		Find()
	if err == nil && len(endedNodes) > 0 {
		endedRecs, rErr := s.journal.Store().ReadNodes(ctx, sessionID, endedNodes)
		if rErr == nil {
			for i, rec := range endedRecs {
				if rec == nil || len(rec.Data) == 0 || i >= len(endedNodes) || endedNodes[i] == nil {
					continue
				}
				var ended runEndedRecordData
				if json.Unmarshal(rec.Data, &ended) != nil {
					continue
				}
				if ended.Status == string(RunStatusCompleted) || ended.RollbackCommitted {
					lastSyncedSeq = endedNodes[i].Seq
					break
				}
			}
		}
	}
	rewindNodes, err := sn.WithContext(ctx).
		Where(
			sn.SessionID.Eq(sessionID),
			sn.Kind.Eq(daljournal.KindRewindApplied),
			sn.Seq.Gt(lastSyncedSeq),
		).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil || len(rewindNodes) == 0 {
		return 0
	}
	recs, err := s.journal.Store().ReadNodes(ctx, sessionID, rewindNodes)
	if err != nil {
		return 0
	}
	sr := s.db.ReaderQuery.SessionRewind
	totalTurns := 0
	for _, rec := range recs {
		if rec == nil || len(rec.Data) == 0 {
			continue
		}
		var snap journalRewindAppliedSnapshot
		if json.Unmarshal(rec.Data, &snap) != nil || snap.DiscardedUserTurns <= 0 {
			continue
		}
		if snap.RewindID != "" {
			rwRow, qErr := sr.WithContext(ctx).Where(sr.RewindID.Eq(snap.RewindID)).First()
			if qErr == nil && rwRow != nil && rwRow.RestoredAt != nil {
				continue
			}
		}
		totalTurns += snap.DiscardedUserTurns
	}
	return totalTurns
}

// IsFirstRun reports whether sessRow qualifies for Ello's First Run onboarding
// block: strictly a Bot's Home session with zero persisted assistant messages
// and zero previously completed runs (excluding excludeRunID when non-empty).
func (s *RunScheduler) IsFirstRun(ctx context.Context, sessRow *model.Session, excludeRunID string) bool {
	if sessRow == nil || sessRow.SessionKind != "home" || s.db == nil {
		return false
	}
	sn := s.db.ReaderQuery.SessionNode
	assistantCount, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessRow.ID), sn.Role.Eq("assistant")).
		Count()
	if err != nil {
		s.logger.WarnContext(ctx, "failed to check assistant history for first-run status",
			"session_id", sessRow.ID, "error", err)
		return false
	}
	if assistantCount > 0 {
		return false
	}
	r := s.db.ReaderQuery.Run
	q := r.WithContext(ctx).Where(
		r.SessionID.Eq(sessRow.ID),
		r.Status.Eq(string(RunStatusCompleted)),
	)
	if strings.TrimSpace(excludeRunID) != "" {
		q = q.Where(r.ID.Neq(excludeRunID))
	}
	completedCount, err := q.Count()
	if err != nil {
		s.logger.WarnContext(ctx, "failed to check completed runs for first-run status",
			"session_id", sessRow.ID, "error", err)
		return false
	}
	return completedCount == 0
}

func (s *RunScheduler) isFirstRun(ctx context.Context, sessRow *model.Session, currentRunID string) bool {
	return s.IsFirstRun(ctx, sessRow, currentRunID)
}

func ensureUnboundBotWorkspace(elloHome, botID string) string {
	trimmedHome := strings.TrimSpace(elloHome)
	if trimmedHome == "" {
		return ""
	}
	safeID, err := memory.ValidateSafeSegment(strings.TrimSpace(botID), "bot_id")
	if err != nil {
		return ""
	}
	sb, err := memory.NewRootSandbox(trimmedHome)
	if err != nil {
		return ""
	}
	if err := sb.EnsureDir("bots/" + safeID + "/workspace"); err != nil {
		return ""
	}
	return filepath.Join(filepath.Clean(trimmedHome), "bots", safeID, "workspace")
}

func ensureLinkedItemArtifactsDir(elloHome, itemID string) string {
	trimmedHome := strings.TrimSpace(elloHome)
	if trimmedHome == "" {
		return ""
	}
	safeID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return ""
	}
	sb, err := memory.NewRootSandbox(trimmedHome)
	if err != nil {
		return ""
	}
	if err := sb.EnsureDir("items/" + safeID + "/artifacts"); err != nil {
		return ""
	}
	return filepath.Join(filepath.Clean(trimmedHome), "items", safeID, "artifacts")
}

// CollectLinkedWorkItemIDs returns deduplicated work item IDs bound to
// sessionID directly (work_items.session_id) or via delegation tasks.
func CollectLinkedWorkItemIDs(ctx context.Context, db *dal.DBPair, sessionID string) []string {
	if strings.TrimSpace(sessionID) == "" || db == nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			return
		}
		if _, dup := seen[trimmed]; dup {
			return
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	wi := db.ReaderQuery.WorkItem
	if rows, err := wi.WithContext(ctx).Select(wi.ID).Where(wi.SessionID.Eq(sessionID)).Find(); err == nil {
		for _, r := range rows {
			add(r.ID)
		}
	}
	st := db.ReaderQuery.DelegationTask
	if tasks, err := st.WithContext(ctx).
		Select(st.WorkItemID).
		Where(st.WorkItemID.IsNotNull()).
		Where(st.WithContext(ctx).Where(st.AssignedSessionID.Eq(sessionID)).Or(st.CoordinatorSessionID.Eq(sessionID))).
		Find(); err == nil {
		for _, t := range tasks {
			if t.WorkItemID != nil {
				add(*t.WorkItemID)
			}
		}
	}
	return out
}

func (s *RunScheduler) finalizeActiveRun(ctx context.Context, active *activeRunState) {
	s.activeMu.Lock()
	if s.activeBySession[active.sessionID] == active {
		delete(s.activeBySession, active.sessionID)
	}
	if s.activeByRun[active.runID] == active {
		delete(s.activeByRun, active.runID)
	}
	hasRemainingForBot := false
	for _, other := range s.activeByRun {
		if other != nil && other.botID == active.botID {
			hasRemainingForBot = true
			break
		}
	}
	if !hasRemainingForBot {
		delete(s.botRunSeq, active.botID)
	}
	closing := s.closing
	s.activeMu.Unlock()
	if s.activity != nil {
		s.activity.ClearRun(active.runID, active.sessionID)
	}

	active.mu.Lock()
	shouldDrain := active.drainQueueOnExit
	cancelFn := active.cancelFunc
	active.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	close(active.done)

	if shouldDrain && !closing {
		s.scheduleQueueDrain(ctx, active.sessionID)
	}
}

func (s *RunScheduler) scheduleQueueDrain(ctx context.Context, sessionID string) {
	s.activeMu.Lock()
	if s.closing {
		s.activeMu.Unlock()
		return
	}
	s.bgWG.Add(1)
	s.activeMu.Unlock()

	// Detach any inherited active run or HTTP SpanContext so an independent
	// queued item without its own Traceparent starts a fresh root trace.
	drainCtx := trace.ContextWithSpanContext(context.WithoutCancel(ctx), trace.SpanContext{})
	gopool.CtxGo(drainCtx, func() {
		defer s.bgWG.Done()
		s.drainNextQueuedItem(drainCtx, sessionID)
	})
}

// drainNextQueuedItem pops the next due queued message (or a contiguous front
// batch of due work_item_ask_answered / work_item_comment wake items in
// compareQueueItems order) for an idle session and launches a single managed
// run. If launching the run fails after consuming the batch, every consumed
// queue item is rolled back to QueueStatusQueued and an explicit SSE error
// event is broadcast so queued user messages are never silently lost.
func (s *RunScheduler) drainNextQueuedItem(ctx context.Context, sessionID string) {
	unlock := s.LockSession(sessionID)
	defer unlock()

	s.activeMu.Lock()
	busyOrClosing := s.closing || s.activeBySession[sessionID] != nil
	s.activeMu.Unlock()
	if busyOrClosing {
		return
	}
	sessRow, err := s.RequireSession(ctx, sessionID)
	if err != nil {
		if !errors.Is(err, errno.NotFound) {
			s.logger.ErrorContext(ctx, "failed to load session while draining queue", "session_id", sessionID, "error", err)
		}
		return
	}
	rq := s.db.ReaderQuery.RunQueueItem
	rows, err := rq.WithContext(ctx).
		Where(rq.SessionID.Eq(sessionID), rq.Status.Eq(string(QueueStatusQueued))).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to query queued items for drain", "session_id", sessionID, "error", err)
		s.publishError(ctx, sessionID, sse.NormalizeHarnessID(sessRow.HarnessID), nil,
			errno.InternalError.WithMessage("Failed to load queued messages.").WithCause(err).
				WithDiagnosis(errno.CategoryStorage, errno.StageDALTx, "queue_dispatch_failed"))
		return
	}
	if len(rows) == 0 {
		return
	}
	slices.SortStableFunc(rows, compareQueueItems)

	batchRows, batchInputs := collectLeadingWorkItemWakeBatch(rows)
	consumedRows, consumedNodes, runID, err := s.consumeQueuedBatchLocked(ctx, sessRow, batchRows, batchInputs)
	if err != nil {
		s.logger.ErrorContext(ctx, "failed to consume queued batch for drain", "session_id", sessionID, "queue_item_id", batchRows[0].ID, "batch_size", len(batchRows), "error", err)
		s.publishError(ctx, sessionID, sse.NormalizeHarnessID(sessRow.HarnessID), nil,
			errno.InternalError.WithMessage("Failed to prepare queued message.").WithCause(err).
				WithDiagnosis(errno.CategoryStorage, errno.StageDALTx, "queue_dispatch_failed"))
		return
	}
	leadRow := consumedRows[0]
	if err := s.spawnManagedRunLocked(ctx, sessRow, batchInputs, leadRow.TriggerKind, leadRow.Priority, runID, leadRow.DispatchID); err != nil {
		s.logger.ErrorContext(ctx, "failed to spawn run for drained queue batch; rolling back queue items",
			"session_id", sessionID,
			"queue_item_id", leadRow.ID,
			"batch_size", len(consumedRows),
			"run_id", runID,
			"error", err,
		)
		s.deleteQueuedRunRowLocked(ctx, runID)
		for _, row := range consumedRows {
			s.rollbackConsumedQueueItemLocked(ctx, sessRow, row.ID, err)
		}
		s.publishError(ctx, sessionID, sse.NormalizeHarnessID(sessRow.HarnessID), &runID,
			errno.FromError(err).WithMessage("Failed to start queued run.").WithCause(err))
		return
	}
	s.onQueueItemsDispatched(ctx, sessRow, consumedRows, runID, consumedNodes)
}

// collectLeadingWorkItemWakeBatch selects the front item from a
// compareQueueItems-ordered slice of due queue items. When the front item is a
// work_item_ask_answered or work_item_comment wake, it greedily coalesces all
// immediately following contiguous work item wake items sharing the same
// dispatch scope into a single RunInputItem slice so rapid multi-card answers
// wake the Bot in one combined turn instead of N serial runs.
func collectLeadingWorkItemWakeBatch(dueRows []*model.RunQueueItem) ([]*model.RunQueueItem, []RunInputItem) {
	firstRow := dueRows[0]
	firstInput := deserializeQueueInput(firstRow)
	if !isWorkItemWakeSource(firstInput.SourceKind) {
		return []*model.RunQueueItem{firstRow}, []RunInputItem{firstInput}
	}
	batchRows := make([]*model.RunQueueItem, 0, len(dueRows))
	batchInputs := make([]RunInputItem, 0, len(dueRows))
	batchRows = append(batchRows, firstRow)
	batchInputs = append(batchInputs, firstInput)
	for _, cand := range dueRows[1:] {
		if !equalOptionalStringPtr(cand.DispatchID, firstRow.DispatchID) {
			break
		}
		candInput := deserializeQueueInput(cand)
		if !isWorkItemWakeSource(candInput.SourceKind) {
			break
		}
		batchRows = append(batchRows, cand)
		batchInputs = append(batchInputs, candInput)
	}
	return batchRows, batchInputs
}

func equalOptionalStringPtr(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func (s *RunScheduler) consumeQueuedItemLocked(
	ctx context.Context,
	sessRow *model.Session,
	qRow *model.RunQueueItem,
) (*model.RunQueueItem, *model.SessionNode, string, error) {
	nextInput := deserializeQueueInput(qRow)
	consumed, nodes, runID, err := s.consumeQueuedBatchLocked(ctx, sessRow, []*model.RunQueueItem{qRow}, []RunInputItem{nextInput})
	if err != nil {
		return nil, nil, "", err
	}
	var node *model.SessionNode
	if len(nodes) > 0 {
		node = nodes[0]
	}
	return consumed[0], node, runID, nil
}

// consumeQueuedBatchLocked writes user turn nodes bound to a single fresh runID
// and marks every row in batchRows as QueueStatusConsumed. If any step fails
// partway through the batch, all already-consumed rows are rolled back to
// QueueStatusQueued before returning the error.
func (s *RunScheduler) consumeQueuedBatchLocked(
	ctx context.Context,
	sessRow *model.Session,
	batchRows []*model.RunQueueItem,
	batchInputs []RunInputItem,
) ([]*model.RunQueueItem, []*model.SessionNode, string, error) {
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	leadRow := batchRows[0]
	if err := s.createQueuedRunRowLocked(ctx, sessRow, leadRow.TriggerKind, leadRow.Priority, runID, leadRow.DispatchID); err != nil {
		return nil, nil, "", err
	}
	consumedStatus := string(QueueStatusConsumed)
	consumed := make([]*model.RunQueueItem, 0, len(batchRows))
	nodes := make([]*model.SessionNode, 0, len(batchRows))
	for i, qRow := range batchRows {
		node, err := s.appendUserTurnNode(ctx, sessRow, batchInputs[i], &runID)
		if err != nil {
			s.deleteQueuedRunRowLocked(ctx, runID)
			for _, prev := range consumed {
				s.rollbackConsumedQueueItemLocked(ctx, sessRow, prev.ID, err)
			}
			return nil, nil, "", err
		}
		updated, err := s.applyQueueItemUpdates(ctx, sessRow, qRow.ID, queueItemUpdateSpec{
			status:    &consumedStatus,
			updatedAt: s.db.NowISO(),
		}, dal.ChangeActionStateChanged)
		if err != nil {
			s.deleteQueuedRunRowLocked(ctx, runID)
			for _, prev := range consumed {
				s.rollbackConsumedQueueItemLocked(ctx, sessRow, prev.ID, err)
			}
			return nil, nil, "", err
		}
		s.publishQueueUpdated(sessRow, updated)
		consumed = append(consumed, updated)
		nodes = append(nodes, node)
	}
	return consumed, nodes, runID, nil
}

func (s *RunScheduler) rollbackConsumedQueueItemLocked(
	ctx context.Context,
	sessRow *model.Session,
	queueItemID string,
	cause error,
) {
	queuedStatus := string(QueueStatusQueued)
	reverted, rbErr := s.applyQueueItemUpdates(ctx, sessRow, queueItemID, queueItemUpdateSpec{
		status:    &queuedStatus,
		updatedAt: s.db.NowISO(),
	}, dal.ChangeActionStateChanged)
	if rbErr != nil {
		s.logger.ErrorContext(ctx, "failed to roll back consumed queue item after spawn error",
			"session_id", sessRow.ID,
			"queue_item_id", queueItemID,
			"spawn_error", cause,
			"rollback_error", rbErr,
		)
		return
	}
	s.publishQueueUpdated(sessRow, reverted)
}

// compareQueueItems defines the canonical drain and display ordering shared by
// drainNextQueuedItem and ListQueue. Explicitly promoted items (position <= 0)
// always precede normal queued items (position >= 1) in ascending position
// order; among normal queued items, higher scheduling priority
// (interactive > delegation/mailbox_wake > connector > background) drains first,
// breaking ties in FIFO position and creation-time order.
func compareQueueItems(a, b *model.RunQueueItem) int {
	aPromoted := a.Position <= 0
	bPromoted := b.Position <= 0
	if aPromoted != bPromoted {
		if aPromoted {
			return -1
		}
		return 1
	}
	if aPromoted {
		if a.Position != b.Position {
			if a.Position < b.Position {
				return -1
			}
			return 1
		}
		if a.CreatedAt < b.CreatedAt {
			return -1
		}
		if a.CreatedAt > b.CreatedAt {
			return 1
		}
		return 0
	}
	if a.Priority != b.Priority {
		if a.Priority > b.Priority {
			return -1
		}
		return 1
	}
	if a.Position != b.Position {
		if a.Position < b.Position {
			return -1
		}
		return 1
	}
	if a.CreatedAt < b.CreatedAt {
		return -1
	}
	if a.CreatedAt > b.CreatedAt {
		return 1
	}
	return 0
}
