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
//   - Enqueued operations are persisted serially by a single lazily-started
//     background worker goroutine so real-time SSE broadcasting never blocks on
//     disk/SQLite writes while intra-run persistence stays strictly FIFO.
//   - FlushTerminal waits for all in-flight streaming ops to drain, then
//     flushes remaining reasoning and final assistant text using
//     context.WithoutCancel(ctx) with a bounded timeout (default 5s) so
//     cancelled runs still persist partial thinking and output.
//   - Every reasoning summary, assistant text, tool name, tool argument JSON,
//     tool output, and metadata payload is scrubbed via SecretRedactor before
//     persisting.
//   - Every persistence error is logged via slog.ErrorContext, recorded in the
//     returned error, and surfaced as EventError (JOURNAL_PERSISTENCE_FAILED)
//     when EventSink is configured. AssistantPersisted is true only when the
//     run's final assistant output (or sole persisted commentary when no final
//     post-tool text was produced) was durably committed.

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
	"github.com/LunaY77/ello/server/pkg/eventbus"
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
	workerStarted       bool
	workerDone          chan struct{}
	notify              chan struct{}
	terminalDone        bool
	terminalDoneCh      chan struct{}
	commentaryPersisted bool
	commentaryFailed    bool
	assistantPersisted  bool
	firstErr            error
}

// NewProcessJournalRecorder constructs a per-run ProcessJournalRecorder.
// When a journal writer is configured, a single background drain goroutine is
// bound to context.WithoutCancel(ctx) so trace context propagates into journal
// writes while run cancellation cannot abort in-flight commits. Callers must
// invoke FlushTerminal or Discard when the run ends.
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
	rec := &ProcessJournalRecorder{
		writer:           writer,
		sessionID:        sessionID,
		runID:            strings.TrimSpace(cfg.RunID),
		model:            strings.TrimSpace(cfg.Model),
		redactor:         DefaultRedactor(cfg.Redactor),
		eventSink:        cfg.EventSink,
		harnessID:        cfg.HarnessID,
		flushTimeout:     timeout,
		toolNamesByID:    make(map[string]string),
		toolMutatingByID: make(map[string]bool),
		notify:           make(chan struct{}, 1),
		terminalDoneCh:   make(chan struct{}),
	}
	if writer != nil {
		baseCtx := context.WithoutCancel(ctx)
		rec.workerStarted = true
		rec.workerDone = make(chan struct{})
		gopool.CtxGo(baseCtx, func() {
			rec.drainLoop(baseCtx)
		})
	}
	return rec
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
	r.mu.Unlock()
	r.signalWorker()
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
	r.mu.Unlock()
	r.signalWorker()
}

// Discard stops any background writer goroutine without flushing remaining
// buffered text. Intended for startup/bootstrap failure cleanup before a run
// produces durable output.
func (r *ProcessJournalRecorder) Discard() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.flushed {
		done := r.workerDone
		r.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	r.flushed = true
	r.discarded = true
	r.thinkingBuf.Reset()
	r.textBuf.Reset()
	r.queue = nil
	workerStarted := r.workerStarted
	workerDone := r.workerDone
	r.terminalDone = true
	close(r.terminalDoneCh)
	r.mu.Unlock()

	if workerStarted {
		r.signalWorker()
		<-workerDone
	}
}

// FlushTerminal waits for all queued streaming journal operations to finish
// committing in order, then flushes any remaining reasoning summary and final
// assistant text using context.WithoutCancel(ctx) with a bounded timeout.
// Calling FlushTerminal multiple times is safe and returns the committed result.
func (r *ProcessJournalRecorder) FlushTerminal(
	ctx context.Context,
	usage *scheduler.RunUsage,
	fallbackText string,
) (ProcessJournalResult, error) {
	if r == nil {
		return ProcessJournalResult{}, nil
	}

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
		<-termDoneCh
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
	remainingThinking := r.thinkingBuf.String()
	r.thinkingBuf.Reset()
	remainingText := r.textBuf.String()
	r.textBuf.Reset()
	sawAnyText := r.sawAnyText
	hasChanges := r.hasFileChanges
	workerStarted := r.workerStarted
	workerDone := r.workerDone
	r.mu.Unlock()

	if workerStarted {
		r.signalWorker()
		<-workerDone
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

	flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.flushTimeout)
	defer cancel()

	var termErr error
	if reasoning := strings.TrimSpace(r.redactor.RedactText(remainingThinking)); reasoning != "" {
		if err := r.executeOp(flushCtx, journalOp{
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

	assistantPersisted := false
	if strings.TrimSpace(finalText) != "" {
		err := r.executeOp(flushCtx, journalOp{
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
		r.eventSink.Emit(r.sessionID, sse.EventError, r.harnessID, runIDPtr, ErrorEventPayload{
			Code:    "JOURNAL_PERSISTENCE_FAILED",
			Message: "Failed to persist one or more run process journal items.",
		})
	}

	return ProcessJournalResult{
		AssistantPersisted: assistantPersisted,
		HasFileChanges:     hasChanges,
	}, finalErr
}

func (r *ProcessJournalRecorder) signalWorker() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

func (r *ProcessJournalRecorder) drainLoop(baseCtx context.Context) {
	defer close(r.workerDone)
	for {
		r.mu.Lock()
		if r.discarded {
			r.queue = nil
			r.mu.Unlock()
			return
		}
		if len(r.queue) == 0 {
			if r.flushed {
				r.mu.Unlock()
				return
			}
			r.mu.Unlock()
			<-r.notify
			continue
		}
		op := r.queue[0]
		r.queue = r.queue[1:]
		if len(r.queue) == 0 {
			r.queue = nil
		}
		r.mu.Unlock()

		opCtx, cancel := context.WithTimeout(baseCtx, r.flushTimeout)
		err := r.executeOp(opCtx, op)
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
