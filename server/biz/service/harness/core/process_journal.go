package core

// Shared chronological Records v4 process-journal recorder for external harness
// adapters (Claude, Codex, AGY).
//
// Ordering, concurrency, and durability invariants:
//   - All streaming events (thinking deltas, text deltas, tool_call start,
//     tool_call finish) are buffered under mu without holding any lock across
//     SQLite or file I/O.
//   - On RecordToolStarted, any accumulated non-empty reasoning and commentary
//     text for the current phase are enqueued before function_call so .v4.jsonl
//     seq numbers strictly mirror chronological occurrence order.
//   - Enqueued operations are persisted serially by an on-demand, drain-to-exit
//     single background worker goroutine: zero goroutines are spawned when a
//     run has no queued tool ops, and the worker exits atomically under mu once
//     r.queue drains empty so unflushed or aborted recorders never leak
//     goroutines.
//   - Every writer call runs inside executeOpSafe with panic recovery so a
//     writer panic is logged via slog.ErrorContext, recorded in firstErr, and
//     surfaced via JOURNAL_PERSISTENCE_FAILED without silently dropping queued
//     steps.
//   - FlushTerminal enforces a single shared flushTimeout budget across queue
//     drain and terminal reasoning/assistant writes using a cancellation-
//     detached context so cancelled runs still persist partial output without
//     unbounded stalls.
//   - Every reasoning summary, assistant text, tool name, tool argument JSON,
//     tool output, and metadata payload is scrubbed via SecretRedactor before
//     persisting.
//   - AssistantPersisted is true only when the run's final assistant output
//     (or sole persisted commentary when no final post-tool text was produced)
//     was durably committed.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal/model"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

const defaultProcessJournalFlushTimeout = 5 * time.Second

// ProcessJournalWriter is the minimal Records v4 session journal append
// contract consumed by ProcessJournalRecorder. *sessjournal.Coordinator
// satisfies it directly; unit tests may inject a fault-injecting fake.
type ProcessJournalWriter interface {
	AppendReasoning(ctx context.Context, p sessjournal.AppendReasoningParams) (*model.SessionNode, error)
	AppendItem(ctx context.Context, p sessjournal.AppendItemParams) (*model.SessionNode, error)
	AppendFunctionCall(ctx context.Context, p sessjournal.AppendFunctionCallParams) (*model.SessionNode, error)
	AppendFunctionCallOutput(ctx context.Context, p sessjournal.AppendFunctionCallOutputParams) (*model.SessionNode, error)
}

// ProcessJournalConfig configures a per-run ProcessJournalRecorder.
// When both Writer and Coordinator are nil (or SessionID is empty), the
// recorder gracefully degrades to a no-op while still tracking HasFileChanges.
type ProcessJournalConfig struct {
	Coordinator  *sessjournal.Coordinator
	Writer       ProcessJournalWriter
	SessionID    string
	RunID        string
	Model        string
	Redactor     *eventbus.SecretRedactor
	EventSink    EventSink
	HarnessID    sse.HarnessID
	FlushTimeout time.Duration
}

// ProcessJournalResult summarizes the terminal durability state reported back
// to RunOutcome after FlushTerminal completes.
type ProcessJournalResult struct {
	AssistantPersisted bool
	HasFileChanges     bool
}

type journalOpKind uint8

const (
	opReasoning journalOpKind = iota + 1
	opCommentary
	opFunctionCall
	opFunctionCallOutput
	opFinalAssistant
)

type journalOp struct {
	kind           journalOpKind
	text           string
	callID         string
	toolName       string
	arguments      string
	output         any
	outcome        string
	metadata       json.RawMessage
	usage          *sessjournal.ItemUsage
	hasFileChanges bool
}

var fileMutatingToolNames = map[string]struct{}{
	"write":                      {},
	"edit":                       {},
	"multiedit":                  {},
	"multi_edit":                 {},
	"notebookedit":               {},
	"notebook_edit":              {},
	"apply_patch":                {},
	"applypatch":                 {},
	"filechange":                 {},
	"file_change":                {},
	"file_edit":                  {},
	"write_file":                 {},
	"write_to_file":              {},
	"edit_file":                  {},
	"replace_file_content":       {},
	"multi_replace_file_content": {},
	"create_file":                {},
	"delete_file":                {},
}

// IsFileMutatingTool reports whether toolName identifies a file-writing or
// file-editing tool across Native, Claude, Codex, and AGY harnesses.
func IsFileMutatingTool(toolName string) bool {
	norm := strings.ToLower(strings.TrimSpace(toolName))
	if norm == "" {
		return false
	}
	_, ok := fileMutatingToolNames[norm]
	return ok
}

// ProcessJournalRecorder records chronological reasoning, commentary, tool
// calls, tool outputs, and final assistant text into Records v4 `.v4.jsonl`
// without blocking SSE streaming or holding locks across I/O.
type ProcessJournalRecorder struct {
	writer       ProcessJournalWriter
	sessionID    string
	runID        string
	model        string
	redactor     *eventbus.SecretRedactor
	eventSink    EventSink
	harnessID    sse.HarnessID
	flushTimeout time.Duration
	spawnWorker  func(fn func(context.Context))

	mu                  sync.Mutex
	thinkingBuf         strings.Builder
	textBuf             strings.Builder
	sawAnyText          bool
	hasFileChanges      bool
	toolSeq             int
	toolNamesByID       map[string]string
	toolMutatingByID    map[string]bool
	queue               []journalOp
	flushed             bool
	discarded           bool
	flushDeadline       time.Time
	workerRunning       bool
	workerDone          chan struct{}
	terminalDone        bool
	terminalDoneCh      chan struct{}
	commentaryPersisted bool
	commentaryFailed    bool
	assistantPersisted  bool
	firstErr            error
}

// NewProcessJournalRecorder constructs a per-run ProcessJournalRecorder.
// No background goroutine is spawned during construction; a single drain-to-exit
// worker is launched lazily only when tool operations are queued, inheriting
// trace values from a cancellation-detached copy of ctx.
func NewProcessJournalRecorder(ctx context.Context, cfg ProcessJournalConfig) *ProcessJournalRecorder {
	var writer ProcessJournalWriter
	switch {
	case cfg.Writer != nil:
		writer = cfg.Writer
	case cfg.Coordinator != nil:
		writer = cfg.Coordinator
	}
	sessionID := strings.TrimSpace(cfg.SessionID)
	if sessionID == "" {
		writer = nil
	}
	timeout := cfg.FlushTimeout
	if timeout <= 0 {
		timeout = defaultProcessJournalFlushTimeout
	}
	baseCtx := detachContext(ctx)
	return &ProcessJournalRecorder{
		writer:       writer,
		sessionID:    sessionID,
		runID:        strings.TrimSpace(cfg.RunID),
		model:        strings.TrimSpace(cfg.Model),
		redactor:     DefaultRedactor(cfg.Redactor),
		eventSink:    cfg.EventSink,
		harnessID:    cfg.HarnessID,
		flushTimeout: timeout,
		spawnWorker: func(fn func(context.Context)) {
			gopool.CtxGo(baseCtx, func() {
				fn(baseCtx)
			})
		},
		toolNamesByID:    make(map[string]string),
		toolMutatingByID: make(map[string]bool),
		terminalDoneCh:   make(chan struct{}),
	}
}

// RecordThinking appends an incremental reasoning delta to the active phase.
func (r *ProcessJournalRecorder) RecordThinking(delta string) {
	if r == nil || delta == "" {
		return
	}
	r.mu.Lock()
	if !r.flushed {
		_, _ = r.thinkingBuf.WriteString(delta)
	}
	r.mu.Unlock()
}

// RecordText appends an incremental assistant text delta to the active phase.
func (r *ProcessJournalRecorder) RecordText(delta string) {
	if r == nil || delta == "" {
		return
	}
	r.mu.Lock()
	if !r.flushed {
		_, _ = r.textBuf.WriteString(delta)
		if strings.TrimSpace(delta) != "" {
			r.sawAnyText = true
		}
	}
	r.mu.Unlock()
}

// RecordToolStarted flushes accumulated reasoning and commentary text for the
// current phase, then enqueues the redacted function_call record in FIFO order.
func (r *ProcessJournalRecorder) RecordToolStarted(callID, name string, rawArgs json.RawMessage) {
	r.RecordToolStartedWithHint(callID, name, rawArgs, false)
}

// RecordToolStartedWithHint is identical to RecordToolStarted while allowing
// callers to attach a protocol-level file-mutation hint (such as ACP tool kind
// "edit") that carries forward to RecordToolFinished.
func (r *ProcessJournalRecorder) RecordToolStartedWithHint(
	callID, name string,
	rawArgs json.RawMessage,
	fileMutating bool,
) {
	if r == nil {
		return
	}
	safeName := strings.TrimSpace(r.redactor.RedactText(name))
	if safeName == "" {
		safeName = "tool"
	}
	safeArgs := redactToolArgumentsRaw(r.redactor, rawArgs)
	mutating := fileMutating || IsFileMutatingTool(name) || IsFileMutatingTool(safeName)

	r.mu.Lock()
	if r.flushed {
		r.mu.Unlock()
		return
	}
	r.toolSeq++
	effectiveID := strings.TrimSpace(callID)
	if effectiveID == "" {
		effectiveID = fmt.Sprintf("call_%d", r.toolSeq)
	}
	r.toolNamesByID[effectiveID] = safeName
	if mutating {
		r.toolMutatingByID[effectiveID] = true
	}

	if r.writer == nil {
		r.thinkingBuf.Reset()
		r.textBuf.Reset()
		r.mu.Unlock()
		return
	}

	if thinking := strings.TrimSpace(r.redactor.RedactText(r.thinkingBuf.String())); thinking != "" {
		r.queue = append(r.queue, journalOp{
			kind: opReasoning,
			text: thinking,
		})
	}
	r.thinkingBuf.Reset()

	if commentary := r.redactor.RedactText(r.textBuf.String()); strings.TrimSpace(commentary) != "" {
		r.queue = append(r.queue, journalOp{
			kind: opCommentary,
			text: commentary,
		})
	}
	r.textBuf.Reset()

	r.queue = append(r.queue, journalOp{
		kind:      opFunctionCall,
		callID:    effectiveID,
		toolName:  safeName,
		arguments: safeArgs,
	})
	startCh := r.claimWorkerLocked()
	r.mu.Unlock()

	if startCh != nil {
		r.launchWorker(startCh)
	}
}

// RecordToolFinished enqueues a redacted function_call_output record and marks
// HasFileChanges when a file-mutating tool completes successfully.
func (r *ProcessJournalRecorder) RecordToolFinished(callID, name, outcome string, rawOutput json.RawMessage) {
	r.RecordToolFinishedWithMeta(callID, name, outcome, rawOutput, nil, false)
}

// RecordToolFinishedWithMeta enqueues a redacted function_call_output record
// with optional structured metadata and a protocol-level file-mutation hint.
func (r *ProcessJournalRecorder) RecordToolFinishedWithMeta(
	callID, name, outcome string,
	rawOutput, metadata json.RawMessage,
	fileMutating bool,
) {
	if r == nil {
		return
	}
	safeOutput := redactToolOutputValue(r.redactor, rawOutput)
	safeMeta := RedactRawJSON(r.redactor, metadata)
	trimmedID := strings.TrimSpace(callID)
	trimmedName := strings.TrimSpace(name)

	r.mu.Lock()
	if r.flushed {
		r.mu.Unlock()
		return
	}
	resolvedName := trimmedName
	if (resolvedName == "" || resolvedName == "tool") && trimmedID != "" {
		if known := r.toolNamesByID[trimmedID]; known != "" {
			resolvedName = known
		}
	}
	changedFiles := isSuccessToolOutcome(outcome) &&
		(fileMutating || r.toolMutatingByID[trimmedID] || IsFileMutatingTool(trimmedName) || IsFileMutatingTool(resolvedName))
	if changedFiles {
		r.hasFileChanges = true
	}

	if r.writer == nil {
		r.mu.Unlock()
		return
	}

	r.queue = append(r.queue, journalOp{
		kind:           opFunctionCallOutput,
		callID:         trimmedID,
		toolName:       resolvedName,
		output:         safeOutput,
		outcome:        outcome,
		metadata:       safeMeta,
		hasFileChanges: changedFiles,
	})
	startCh := r.claimWorkerLocked()
	r.mu.Unlock()

	if startCh != nil {
		r.launchWorker(startCh)
	}
}

// FlushPhase synchronously flushes any currently buffered reasoning and
// assistant commentary text (along with queued tool ops) into the session
// journal without marking the recorder terminally flushed. Used before a
// live-steered user turn node is appended so journal records remain strictly
// ordered across concurrent prompt steers.
func (r *ProcessJournalRecorder) FlushPhase(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.flushed || r.writer == nil {
		r.mu.Unlock()
		return
	}
	enqueued := false
	if thinking := strings.TrimSpace(r.redactor.RedactText(r.thinkingBuf.String())); thinking != "" {
		r.queue = append(r.queue, journalOp{
			kind: opReasoning,
			text: thinking,
		})
		enqueued = true
	}
	r.thinkingBuf.Reset()
	if commentary := r.redactor.RedactText(r.textBuf.String()); strings.TrimSpace(commentary) != "" {
		r.queue = append(r.queue, journalOp{
			kind: opCommentary,
			text: commentary,
		})
		enqueued = true
	}
	r.textBuf.Reset()
	var startCh chan struct{}
	if enqueued {
		startCh = r.claimWorkerLocked()
	}
	doneCh := r.workerDone
	r.mu.Unlock()

	if startCh != nil {
		r.launchWorker(startCh)
	}
	if doneCh == nil {
		return
	}
	flushCtx, cancel := context.WithTimeout(detachContext(ctx), r.flushTimeout)
	defer cancel()
	select {
	case <-doneCh:
	case <-flushCtx.Done():
	}
}

// Discard stops any active background writer goroutine without flushing
// remaining buffered text. Safe to call after FlushTerminal (no-op) or from
// deferred cleanup paths on startup/execution failure.
func (r *ProcessJournalRecorder) Discard() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.flushed {
		doneCh := r.workerDone
		r.mu.Unlock()
		if doneCh != nil {
			<-doneCh
		}
		return
	}
	r.flushed = true
	r.discarded = true
	r.thinkingBuf.Reset()
	r.textBuf.Reset()
	clear(r.queue)
	r.queue = nil
	doneCh := r.workerDone
	r.terminalDone = true
	close(r.terminalDoneCh)
	r.mu.Unlock()

	if doneCh != nil {
		<-doneCh
	}
}

// FlushTerminal waits for any active streaming worker to drain queued records,
// then flushes remaining reasoning summary and final assistant text under a
// single shared flushTimeout budget using a cancellation-detached context.
// Calling FlushTerminal multiple times is safe and returns the committed result.
func (r *ProcessJournalRecorder) FlushTerminal(
	ctx context.Context,
	usage *scheduler.RunUsage,
	fallbackText string,
) (ProcessJournalResult, error) {
	if r == nil {
		return ProcessJournalResult{}, nil
	}

	flushCtx, cancel := context.WithTimeout(detachContext(ctx), r.flushTimeout)
	defer cancel()
	deadline, _ := flushCtx.Deadline()

	r.mu.Lock()
	if r.terminalDone {
		res := ProcessJournalResult{
			AssistantPersisted: r.assistantPersisted,
			HasFileChanges:     r.hasFileChanges,
		}
		err := r.firstErr
		r.mu.Unlock()
		return res, err
	}
	if r.flushed {
		termDoneCh := r.terminalDoneCh
		r.mu.Unlock()
		select {
		case <-termDoneCh:
		case <-flushCtx.Done():
			return ProcessJournalResult{}, flushCtx.Err()
		}
		r.mu.Lock()
		res := ProcessJournalResult{
			AssistantPersisted: r.assistantPersisted,
			HasFileChanges:     r.hasFileChanges,
		}
		err := r.firstErr
		r.mu.Unlock()
		return res, err
	}

	r.flushed = true
	r.flushDeadline = deadline
	remainingThinking := r.thinkingBuf.String()
	r.thinkingBuf.Reset()
	remainingText := r.textBuf.String()
	r.textBuf.Reset()
	sawAnyText := r.sawAnyText
	hasChanges := r.hasFileChanges
	doneCh := r.workerDone
	r.mu.Unlock()

	var termErr error
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-flushCtx.Done():
			termErr = fmt.Errorf("timed out waiting for process journal worker drain: %w", flushCtx.Err())
			r.mu.Lock()
			r.discarded = true
			clear(r.queue)
			r.queue = nil
			r.mu.Unlock()
			slog.ErrorContext(flushCtx, "timed out waiting for process journal worker drain",
				"session_id", r.sessionID,
				"run_id", r.runID,
				"harness_id", string(r.harnessID),
				"error", termErr,
			)
		}
	}

	if r.writer == nil {
		r.mu.Lock()
		r.terminalDone = true
		close(r.terminalDoneCh)
		r.mu.Unlock()
		return ProcessJournalResult{
			AssistantPersisted: false,
			HasFileChanges:     hasChanges,
		}, nil
	}

	// Safeguard against any path that left queued operations undrained.
	r.mu.Lock()
	undrained := len(r.queue)
	r.mu.Unlock()
	if undrained > 0 && termErr == nil {
		termErr = fmt.Errorf("process journal stopped with %d undrained queued operations", undrained)
		slog.ErrorContext(flushCtx, "process journal queue non-empty after worker drain",
			"session_id", r.sessionID,
			"run_id", r.runID,
			"harness_id", string(r.harnessID),
			"undrained_ops", undrained,
			"error", termErr,
		)
	}

	assistantPersisted := false
	if flushCtx.Err() == nil && undrained == 0 {
		if reasoning := strings.TrimSpace(r.redactor.RedactText(remainingThinking)); reasoning != "" {
			if err := r.executeOpSafe(flushCtx, journalOp{
				kind: opReasoning,
				text: reasoning,
			}); err != nil && termErr == nil {
				termErr = err
			}
		}

		finalRaw := remainingText
		if strings.TrimSpace(finalRaw) == "" && !sawAnyText && strings.TrimSpace(fallbackText) != "" {
			finalRaw = fallbackText
		}
		finalText := r.redactor.RedactText(finalRaw)

		if scheduler.IsNoReplyText(finalText) {
			// Exact single-turn NO_REPLY marker suppresses persisting a visible
			// terminal assistant item; preserve assistantPersisted only when
			// earlier tool commentary was already committed.
			r.mu.Lock()
			assistantPersisted = r.commentaryPersisted && !r.commentaryFailed
			r.mu.Unlock()
		} else if strings.TrimSpace(finalText) != "" {
			err := r.executeOpSafe(flushCtx, journalOp{
				kind:           opFinalAssistant,
				text:           finalText,
				usage:          toJournalItemUsage(usage),
				hasFileChanges: hasChanges,
			})
			if err != nil {
				if termErr == nil {
					termErr = err
				}
			} else {
				assistantPersisted = true
			}
		} else {
			// No post-tool assistant text was produced; if earlier commentary was
			// persisted cleanly without any commentary write error, mark the
			// assistant text as persisted so scheduler/persist.go does not append
			// a duplicate assistant message containing the same commentary.
			r.mu.Lock()
			assistantPersisted = r.commentaryPersisted && !r.commentaryFailed
			r.mu.Unlock()
		}
	}

	r.mu.Lock()
	if termErr != nil && r.firstErr == nil {
		r.firstErr = termErr
	}
	finalErr := r.firstErr
	r.assistantPersisted = assistantPersisted
	r.terminalDone = true
	close(r.terminalDoneCh)
	r.mu.Unlock()

	if finalErr != nil && r.eventSink != nil {
		rid := r.runID
		var runIDPtr *string
		if rid != "" {
			runIDPtr = &rid
		}
		persistErr := errno.InternalError.
			WithMessage("Failed to persist one or more run process journal items.").
			WithCause(finalErr).
			WithDiagnosis(errno.CategoryStorage, errno.StageDALTx, "journal_persistence_failed")
		r.eventSink.Emit(r.sessionID, sse.EventError, r.harnessID, runIDPtr,
			persistErr.ToProblemDetail("", "", tracer.ActiveTraceID(ctx)))
	}

	return ProcessJournalResult{
		AssistantPersisted: assistantPersisted,
		HasFileChanges:     hasChanges,
	}, finalErr
}

// claimWorkerLocked reserves the single active worker epoch when no worker is
// currently running, returning the new done channel to launch outside r.mu.
func (r *ProcessJournalRecorder) claimWorkerLocked() chan struct{} {
	if r.workerRunning || r.writer == nil {
		return nil
	}
	r.workerRunning = true
	doneCh := make(chan struct{})
	r.workerDone = doneCh
	return doneCh
}

func (r *ProcessJournalRecorder) launchWorker(doneCh chan struct{}) {
	r.spawnWorker(func(workerCtx context.Context) {
		r.drainLoop(workerCtx, doneCh)
	})
}

func (r *ProcessJournalRecorder) drainLoop(workerCtx context.Context, doneCh chan struct{}) {
	closedDone := false
	defer func() {
		if closedDone {
			return
		}
		// Safety net if drainLoop ever exits abnormally outside executeOpSafe.
		r.mu.Lock()
		if r.workerDone == doneCh {
			r.workerRunning = false
			r.workerDone = nil
		}
		if !r.discarded && len(r.queue) > 0 && r.firstErr == nil {
			r.firstErr = fmt.Errorf("process journal worker exited abnormally with %d queued operations", len(r.queue))
		}
		close(doneCh)
		r.mu.Unlock()
	}()

	for {
		r.mu.Lock()
		if r.discarded {
			clear(r.queue)
			r.queue = nil
			if r.workerDone == doneCh {
				r.workerRunning = false
				r.workerDone = nil
			}
			closedDone = true
			close(doneCh)
			r.mu.Unlock()
			return
		}
		if len(r.queue) == 0 {
			// Atomically mark idle and close doneCh while holding r.mu so no
			// concurrent enqueue can observe workerRunning=true and strand an op.
			if r.workerDone == doneCh {
				r.workerRunning = false
				r.workerDone = nil
			}
			closedDone = true
			close(doneCh)
			r.mu.Unlock()
			return
		}
		op := r.queue[0]
		r.queue[0] = journalOp{}
		r.queue = r.queue[1:]
		if len(r.queue) == 0 {
			r.queue = nil
		}
		deadline := r.flushDeadline
		r.mu.Unlock()

		opCtx, cancel := r.opContext(workerCtx, deadline)
		err := r.executeOpSafe(opCtx, op)
		cancel()

		r.mu.Lock()
		if err != nil {
			if r.firstErr == nil {
				r.firstErr = err
			}
			if op.kind == opCommentary {
				r.commentaryFailed = true
			}
		} else if op.kind == opCommentary {
			r.commentaryPersisted = true
		}
		r.mu.Unlock()
	}
}

func (r *ProcessJournalRecorder) opContext(baseCtx context.Context, deadline time.Time) (context.Context, context.CancelFunc) {
	if !deadline.IsZero() {
		return context.WithDeadline(baseCtx, deadline)
	}
	return context.WithTimeout(baseCtx, r.flushTimeout)
}

func (r *ProcessJournalRecorder) executeOpSafe(ctx context.Context, op journalOp) (err error) {
	defer func() {
		if rv := recover(); rv != nil {
			err = fmt.Errorf("panic persisting process journal op (kind=%d): %v", op.kind, rv)
			slog.ErrorContext(ctx, "panic recovered while persisting process journal item",
				"session_id", r.sessionID,
				"run_id", r.runID,
				"harness_id", string(r.harnessID),
				"op_kind", op.kind,
				"call_id", op.callID,
				"tool_name", op.toolName,
				"panic", fmt.Sprint(rv),
			)
		}
	}()
	return r.executeOp(ctx, op)
}

func (r *ProcessJournalRecorder) executeOp(ctx context.Context, op journalOp) error {
	var runIDPtr *string
	if r.runID != "" {
		rid := r.runID
		runIDPtr = &rid
	}
	switch op.kind {
	case opReasoning:
		_, err := r.writer.AppendReasoning(ctx, sessjournal.AppendReasoningParams{
			SessionID:   r.sessionID,
			SummaryText: op.text,
			RunID:       runIDPtr,
			Model:       r.model,
		})
		if err != nil {
			slog.ErrorContext(ctx, "failed to persist process reasoning item",
				"session_id", r.sessionID,
				"run_id", r.runID,
				"harness_id", string(r.harnessID),
				"error", err,
			)
		}
		return err

	case opCommentary, opFinalAssistant:
		_, err := r.writer.AppendItem(ctx, sessjournal.AppendItemParams{
			SessionID:      r.sessionID,
			Role:           "assistant",
			Content:        []sessjournal.OutputContentPart{{Type: "output_text", Text: op.text}},
			RunID:          runIDPtr,
			Model:          r.model,
			Usage:          op.usage,
			HasFileChanges: op.hasFileChanges,
		})
		if err != nil {
			slog.ErrorContext(ctx, "failed to persist process assistant message item",
				"session_id", r.sessionID,
				"run_id", r.runID,
				"harness_id", string(r.harnessID),
				"is_final", op.kind == opFinalAssistant,
				"error", err,
			)
		}
		return err

	case opFunctionCall:
		_, err := r.writer.AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
			SessionID: r.sessionID,
			CallID:    op.callID,
			Name:      op.toolName,
			Arguments: op.arguments,
			RunID:     runIDPtr,
			Model:     r.model,
		})
		if err != nil {
			slog.ErrorContext(ctx, "failed to persist process function_call item",
				"session_id", r.sessionID,
				"run_id", r.runID,
				"harness_id", string(r.harnessID),
				"call_id", op.callID,
				"tool_name", op.toolName,
				"error", err,
			)
		}
		return err

	case opFunctionCallOutput:
		var meta any
		if len(op.metadata) > 0 {
			meta = op.metadata
		}
		_, err := r.writer.AppendFunctionCallOutput(ctx, sessjournal.AppendFunctionCallOutputParams{
			SessionID:      r.sessionID,
			CallID:         op.callID,
			Output:         op.output,
			Outcome:        op.outcome,
			RunID:          runIDPtr,
			Metadata:       meta,
			HasFileChanges: op.hasFileChanges,
		})
		if err != nil {
			slog.ErrorContext(ctx, "failed to persist process function_call_output item",
				"session_id", r.sessionID,
				"run_id", r.runID,
				"harness_id", string(r.harnessID),
				"call_id", op.callID,
				"tool_name", op.toolName,
				"error", err,
			)
		}
		return err

	default:
		return nil
	}
}

func detachContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

func redactToolArgumentsRaw(redactor *eventbus.SecretRedactor, raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "{}"
	}
	if json.Valid(trimmed) {
		redacted := sse.RedactEventPayload(redactor, trimmed)
		if len(redacted) == 0 {
			return "{}"
		}
		return string(redacted)
	}
	return redactor.RedactText(string(trimmed))
}

func redactToolOutputValue(redactor *eventbus.SecretRedactor, raw json.RawMessage) any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if !json.Valid(trimmed) {
		return redactor.RedactText(string(trimmed))
	}
	if s, ok := ExtractStrictJSONString(trimmed); ok {
		return redactor.RedactText(s)
	}
	redacted := sse.RedactEventPayload(redactor, trimmed)
	if len(redacted) == 0 {
		return ""
	}
	return redacted
}

func toJournalItemUsage(u *scheduler.RunUsage) *sessjournal.ItemUsage {
	if u == nil {
		return nil
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 && u.ReasoningTokens == 0 {
		return nil
	}
	return &sessjournal.ItemUsage{
		InputTokens:     u.InputTokens,
		OutputTokens:    u.OutputTokens,
		CachedTokens:    u.CacheReadTokens,
		ReasoningTokens: u.ReasoningTokens,
	}
}

func isSuccessToolOutcome(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error", "denied", "cancelled", "canceled", "retry":
		return false
	default:
		return true
	}
}
