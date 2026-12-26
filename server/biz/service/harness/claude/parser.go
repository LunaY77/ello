package claude

// Stream-JSON protocol state machine and frame parser for `claude -p
// --output-format stream-json --include-partial-messages`.
//
// Protocol invariants:
//   - Claude CLI emits incremental `stream_event`/`content_block_delta` frames
//     followed by a complete `assistant` message frame containing the same text
//     or thinking blocks. `streamedText` and `streamedThinking` suppress
//     duplicate emissions while still allowing fallback emission when partial
//     streaming was absent.
//   - Tool results can arrive either as top-level `tool_result` frames or
//     embedded inside `user` frames; `toolNamesByID` correlates `tool_use_id`
//     back to the originating tool name.
//   - Token usage in the final `result` frame is cumulative across the turn, so
//     `reconcileResultUsage` computes non-negative deltas against usage already
//     recorded from intermediate `assistant` frames without double-counting.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// MinClaudeVersion is the recommended minimum Claude Code CLI version.
const MinClaudeVersion = "1.0.0"

var claudeEfforts = map[string]struct{}{
	"low": {}, "medium": {}, "high": {}, "xhigh": {}, "max": {},
}

// DefaultClaudeCommands lists the canonical slash commands exposed by Claude Code.
var DefaultClaudeCommands = []core.SlashCommandSpec{
	{Name: "/compact", Description: "Compress Claude Code session context", Source: "provider"},
	{Name: "/clear", Description: "Clear current context and start fresh", Source: "provider"},
	{Name: "/cost", Description: "Show session token and estimated cost", Source: "provider"},
	{Name: "/review", Description: "Review current workspace changes", Source: "provider"},
	{Name: "/init", Description: "Initialize project CLAUDE.md instructions", Source: "provider"},
	{Name: "/mcp", Description: "Inspect mounted MCP servers and tools", Source: "provider"},
	{Name: "/permissions", Description: "Inspect active Claude Code permission mode", Source: "provider"},
}

// DefaultClaudeModels lists the default Claude model schemas when local settings are absent.
var DefaultClaudeModels = []core.ModelCapabilitySchema{
	{
		ModelID:          "claude-opus-4-6",
		DisplayName:      "Claude Opus 4.6",
		RoutingGroup:     core.StrPtr("Opus"),
		ContextWindow:    1_000_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh", "max"},
		Fast:             true,
		Ultracode:        true,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 15.0, "output": 75.0, "cache_read": 1.5, "cache_write": 18.75},
		ProviderCommands: DefaultClaudeCommands,
	},
	{
		ModelID:          "claude-sonnet-4-6",
		DisplayName:      "Claude Sonnet 4.6",
		RoutingGroup:     core.StrPtr("Sonnet"),
		ContextWindow:    1_000_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75},
		ProviderCommands: DefaultClaudeCommands,
	},
}

// PermissionFlags maps unified 4-level permission modes to Claude CLI flags.
func PermissionFlags(mode permission.Mode) []string {
	switch mode {
	case permission.ModeAsk:
		return []string{"--permission-mode", "manual", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	case permission.ModeAcceptEdits:
		return []string{"--permission-mode", "acceptEdits", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	case permission.ModeSmartAuto:
		return []string{"--permission-mode", "auto", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	case permission.ModeFullAccess:
		return []string{"--permission-mode", "bypassPermissions"}
	default:
		return []string{"--permission-mode", "acceptEdits", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"}
	}
}

// ControlRequest represents an interactive permission prompt emitted by Claude CLI.
type ControlRequest struct {
	RequestID    string
	ToolName     string
	Arguments    permission.ToolInput
	RawArguments json.RawMessage
}

type claudeControlFrame struct {
	Type      json.RawMessage `json:"type"`
	RequestID json.RawMessage `json:"request_id"`
	ToolName  json.RawMessage `json:"tool_name"`
	Name      json.RawMessage `json:"name"`
	Input     json.RawMessage `json:"input"`
	Arguments json.RawMessage `json:"arguments"`
	Request   json.RawMessage `json:"request"`
}

type claudeControlInner struct {
	Subtype  json.RawMessage `json:"subtype"`
	ToolName json.RawMessage `json:"tool_name"`
	Name     json.RawMessage `json:"name"`
	Input    json.RawMessage `json:"input"`
}

// ExtractControlRequest extracts an interactive tool approval request frame
// from raw NDJSON bytes while rejecting JSON null smuggling.
func ExtractControlRequest(raw json.RawMessage) *ControlRequest {
	if !core.IsJSONObject(raw) {
		return nil
	}
	var frame claudeControlFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return nil
	}
	fType, ok := core.ExtractStrictJSONString(frame.Type)
	if !ok {
		return nil
	}
	switch fType {
	case "control_request":
		reqID, _ := core.ExtractStrictJSONString(frame.RequestID)
		if reqID == "" || !core.IsJSONObject(frame.Request) {
			return nil
		}
		var inner claudeControlInner
		if err := json.Unmarshal(frame.Request, &inner); err != nil {
			return nil
		}
		subtype, _ := core.ExtractStrictJSONString(inner.Subtype)
		if subtype != "can_use_tool" && subtype != "permission_request" && subtype != "tool_approval" {
			return nil
		}
		t1, _ := core.ExtractStrictJSONString(inner.ToolName)
		t2, _ := core.ExtractStrictJSONString(inner.Name)
		toolName := core.FirstNonEmpty(t1, t2, "unknown")
		rawArgs := core.NormalizeJSONObjectRaw(inner.Input)
		return &ControlRequest{
			RequestID:    reqID,
			ToolName:     toolName,
			Arguments:    permission.ToolInputFromJSON(rawArgs),
			RawArguments: rawArgs,
		}
	case "permission_request":
		reqID, _ := core.ExtractStrictJSONString(frame.RequestID)
		if reqID == "" {
			return nil
		}
		t1, _ := core.ExtractStrictJSONString(frame.ToolName)
		t2, _ := core.ExtractStrictJSONString(frame.Name)
		toolName := core.FirstNonEmpty(t1, t2, "unknown")
		rawArgs := frame.Input
		if !core.IsJSONObject(rawArgs) {
			rawArgs = frame.Arguments
		}
		rawArgs = core.NormalizeJSONObjectRaw(rawArgs)
		return &ControlRequest{
			RequestID:    reqID,
			ToolName:     toolName,
			Arguments:    permission.ToolInputFromJSON(rawArgs),
			RawArguments: rawArgs,
		}
	default:
		return nil
	}
}

// ClassifyErrorText maps Claude CLI error messages to canonical *errno.Error values.
func ClassifyErrorText(text string) *errno.Error {
	lower := strings.ToLower(text)
	authMarkers := []string{"401", "unauthorized", "authentication required", "not logged in", "please run /login", "claude login"}
	for _, m := range authMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessAuthRequired.
				WithMessage("Claude Code authentication required; run 'claude auth login' in terminal.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "claude_auth_required",
					Provider: "claude",
				})
		}
	}
	quotaMarkers := []string{"429", "rate limit", "overloaded", "quota exceeded"}
	for _, m := range quotaMarkers {
		if strings.Contains(lower, m) {
			return errno.UpstreamRateLimited.
				WithMessage("Claude Code rate limit or quota exceeded.").
				WithDetails(map[string]string{"provider": "claude"}).
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "claude_rate_limited",
					Provider: "claude",
				})
		}
	}
	policyMarkers := []string{"terms of service", "usage policy", "safety policy", "content policy", "account suspended"}
	for _, m := range policyMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessPolicyViolation.
				WithMessage("Claude Code request was blocked by provider policy.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryPolicy,
					Stage:    errno.StageHarnessExec,
					Reason:   "claude_policy_violation",
					Provider: "claude",
				})
		}
	}
	overflowMarkers := []string{"context length", "prompt is too long", "context window", "maximum context", "token limit"}
	for _, m := range overflowMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessContextOverflow.
				WithMessage("Claude Code conversation context exceeds the model window.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryValidation,
					Stage:    errno.StageHarnessExec,
					Reason:   "claude_context_overflow",
					Provider: "claude",
				})
		}
	}
	return nil
}

type claudeStreamFrame struct {
	SessionID        json.RawMessage `json:"session_id"`
	Type             json.RawMessage `json:"type"`
	Event            json.RawMessage `json:"event"`
	Delta            json.RawMessage `json:"delta"`
	Message          json.RawMessage `json:"message"`
	Suggestion       json.RawMessage `json:"suggestion"`
	Text             json.RawMessage `json:"text"`
	PromptSuggestion json.RawMessage `json:"prompt_suggestion"`
	Result           json.RawMessage `json:"result"`
	Error            json.RawMessage `json:"error"`
	IsError          json.RawMessage `json:"is_error"`
	Usage            json.RawMessage `json:"usage"`
	ModelUsage       json.RawMessage `json:"modelUsage"`
	ToolUseID        json.RawMessage `json:"tool_use_id"`
	CallID           json.RawMessage `json:"call_id"`
	Name             json.RawMessage `json:"name"`
	Content          json.RawMessage `json:"content"`
}

type claudeDeltaEnvelope struct {
	Delta json.RawMessage `json:"delta"`
}

type claudeDeltaPayload struct {
	Type     json.RawMessage `json:"type"`
	Text     json.RawMessage `json:"text"`
	Thinking json.RawMessage `json:"thinking"`
}

type claudeMessageEnvelope struct {
	Content json.RawMessage `json:"content"`
	Usage   json.RawMessage `json:"usage"`
}

type claudeContentBlock struct {
	Type      json.RawMessage `json:"type"`
	Text      json.RawMessage `json:"text"`
	Thinking  json.RawMessage `json:"thinking"`
	ID        json.RawMessage `json:"id"`
	Name      json.RawMessage `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID json.RawMessage `json:"tool_use_id"`
	CallID    json.RawMessage `json:"call_id"`
	Content   json.RawMessage `json:"content"`
	IsError   json.RawMessage `json:"is_error"`
}

type claudeUsageRecord struct {
	InputTokens         json.RawMessage `json:"input_tokens"`
	InputTokensCamel    json.RawMessage `json:"inputTokens"`
	OutputTokens        json.RawMessage `json:"output_tokens"`
	OutputTokensCamel   json.RawMessage `json:"outputTokens"`
	CacheReadInput      json.RawMessage `json:"cache_read_input_tokens"`
	CacheRead           json.RawMessage `json:"cache_read_tokens"`
	CacheReadInputCamel json.RawMessage `json:"cacheReadInputTokens"`
	CacheCreateInput    json.RawMessage `json:"cache_creation_input_tokens"`
	CacheWrite          json.RawMessage `json:"cache_write_tokens"`
	CacheCreateCamel    json.RawMessage `json:"cacheCreationInputTokens"`
	ContextWindowCamel  json.RawMessage `json:"contextWindow"`
	ContextWindowSnake  json.RawMessage `json:"context_window"`
}

// StreamState tracks per-run Claude stream-json framing, usage accounting, and
// deduplication between partial deltas and final message snapshots.
type StreamState struct {
	harnessRef       string
	textChunks       []string
	thinkingChunks   []string
	streamedText     bool
	streamedThinking bool
	deltaPhase       core.DeltaPhaseTracker
	recorder         *core.ProcessJournalRecorder
	toolCalls        int
	toolNamesByID    map[string]string
	requests         int64
	inputTokens      int64
	outputTokens     int64
	cacheReadTokens  int64
	cacheWriteTokens int64
	contextTokens    int64
	contextWindow    int64
	suggestion       string
	turnCompleted    bool
	terminalErr      error
	defaultWindow    int64
}

// NewStreamState constructs a StreamState with defaultWindow fallback.
func NewStreamState(defaultWindow int64) *StreamState {
	if defaultWindow <= 0 {
		defaultWindow = 1_000_000
	}
	return &StreamState{
		toolNamesByID: make(map[string]string),
		defaultWindow: defaultWindow,
		contextWindow: defaultWindow,
	}
}

// SetRecorder attaches a per-run ProcessJournalRecorder for chronological
// persistence of reasoning, commentary, and tool events.
func (st *StreamState) SetRecorder(r *core.ProcessJournalRecorder) {
	st.recorder = r
}

// InputTokens returns accumulated input tokens for the run.
func (st *StreamState) InputTokens() int64 { return st.inputTokens }

// OutputTokens returns accumulated output tokens for the run.
func (st *StreamState) OutputTokens() int64 { return st.outputTokens }

// CacheReadTokens returns accumulated cache-read input tokens for the run.
func (st *StreamState) CacheReadTokens() int64 { return st.cacheReadTokens }

// CacheWriteTokens returns accumulated cache-write input tokens for the run.
func (st *StreamState) CacheWriteTokens() int64 { return st.cacheWriteTokens }

// TranslateFrame decodes one Claude NDJSON frame, updates state, and emits
// corresponding Session SSE events into req.EventSink.
func (st *StreamState) TranslateFrame(
	raw json.RawMessage,
	req core.RunRequest,
	redactor *eventbus.SecretRedactor,
) {
	if !core.IsJSONObject(raw) {
		return
	}
	var frame claudeStreamFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return
	}
	if sid, ok := core.ExtractStrictJSONString(frame.SessionID); ok {
		if trimmed := strings.TrimSpace(sid); trimmed != "" {
			st.harnessRef = trimmed
		}
	}
	fType, _ := core.ExtractStrictJSONString(frame.Type)
	switch fType {
	case "stream_event", "content_block_delta":
		st.handleStreamDelta(frame, req)
	case "assistant":
		st.handleAssistantFrame(frame, req, redactor)
	case "tool_result", "user":
		st.handleToolResultFrame(fType, frame, req, redactor)
	case "prompt_suggestion", "suggestion":
		s1, _ := core.ExtractStrictJSONString(frame.Suggestion)
		s2, _ := core.ExtractStrictJSONString(frame.Text)
		if text := strings.TrimSpace(core.FirstNonEmpty(s1, s2)); text != "" {
			st.suggestion = text
			core.EmitEvent(req, sse.EventSuggestionGenerated, core.SuggestionEventPayload{Suggestion: text})
		}
	case "result":
		st.handleResultFrame(frame, req, redactor)
	}
}

func (st *StreamState) handleStreamDelta(frame claudeStreamFrame, req core.RunRequest) {
	rawDelta := frame.Delta
	if core.IsJSONObject(frame.Event) {
		var env claudeDeltaEnvelope
		if err := json.Unmarshal(frame.Event, &env); err == nil && core.IsJSONObject(env.Delta) {
			rawDelta = env.Delta
		}
	}
	if !core.IsJSONObject(rawDelta) {
		return
	}
	var delta claudeDeltaPayload
	if err := json.Unmarshal(rawDelta, &delta); err != nil {
		return
	}
	dType, _ := core.ExtractStrictJSONString(delta.Type)
	switch dType {
	case "text_delta":
		if txt, ok := core.ExtractStrictJSONString(delta.Text); ok && txt != "" {
			st.textChunks = append(st.textChunks, txt)
			st.streamedText = true
			core.EmitEvent(req, sse.EventTextDelta, core.DeltaEventPayload{
				Delta:     txt,
				ItemIndex: st.deltaPhase.CurrentItemIndex(),
			})
			st.recorder.RecordText(txt)
		}
	case "thinking_delta":
		t1, _ := core.ExtractStrictJSONString(delta.Thinking)
		t2, _ := core.ExtractStrictJSONString(delta.Text)
		if th := core.FirstNonEmpty(t1, t2); th != "" {
			st.thinkingChunks = append(st.thinkingChunks, th)
			st.streamedThinking = true
			core.EmitEvent(req, sse.EventThinkingDelta, core.DeltaEventPayload{
				Delta:     th,
				ItemIndex: st.deltaPhase.CurrentItemIndex(),
			})
			st.recorder.RecordThinking(th)
		}
	}
}

func (st *StreamState) handleAssistantFrame(frame claudeStreamFrame, req core.RunRequest, redactor *eventbus.SecretRedactor) {
	if !core.IsJSONObject(frame.Message) {
		return
	}
	var msg claudeMessageEnvelope
	if err := json.Unmarshal(frame.Message, &msg); err != nil {
		return
	}
	for _, block := range decodeClaudeContentBlocks(msg.Content) {
		st.handleAssistantBlock(block, req, redactor)
	}
	if core.IsJSONObject(msg.Usage) {
		var usage claudeUsageRecord
		if err := json.Unmarshal(msg.Usage, &usage); err == nil {
			inp, out, cr, cw := extractClaudeUsageCounts(usage)
			if inp+out+cr+cw > 0 {
				st.recordUsage(req, inp, out, cr, cw, st.defaultWindow)
			}
		}
	}
}

func decodeClaudeContentBlocks(raw json.RawMessage) []claudeContentBlock {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil
	}
	out := make([]claudeContentBlock, 0, len(items))
	for _, item := range items {
		if !core.IsJSONObject(item) {
			continue
		}
		var block claudeContentBlock
		if err := json.Unmarshal(item, &block); err == nil {
			out = append(out, block)
		}
	}
	return out
}

func (st *StreamState) handleAssistantBlock(block claudeContentBlock, req core.RunRequest, redactor *eventbus.SecretRedactor) {
	bType, _ := core.ExtractStrictJSONString(block.Type)
	switch bType {
	case "thinking":
		if !st.streamedThinking {
			t1, _ := core.ExtractStrictJSONString(block.Thinking)
			t2, _ := core.ExtractStrictJSONString(block.Text)
			if th := core.FirstNonEmpty(t1, t2); th != "" {
				st.thinkingChunks = append(st.thinkingChunks, th)
				core.EmitEvent(req, sse.EventThinkingDelta, core.DeltaEventPayload{
					Delta:     th,
					ItemIndex: st.deltaPhase.CurrentItemIndex(),
				})
				st.recorder.RecordThinking(th)
			}
		}
	case "text":
		if !st.streamedText {
			if txt, ok := core.ExtractStrictJSONString(block.Text); ok && txt != "" {
				st.textChunks = append(st.textChunks, txt)
				core.EmitEvent(req, sse.EventTextDelta, core.DeltaEventPayload{
					Delta:     txt,
					ItemIndex: st.deltaPhase.CurrentItemIndex(),
				})
				st.recorder.RecordText(txt)
			}
		}
	case "tool_use":
		st.toolCalls++
		st.deltaPhase.MarkToolPhase()
		bName, _ := core.ExtractStrictJSONString(block.Name)
		bID, _ := core.ExtractStrictJSONString(block.ID)
		toolName := core.FirstNonEmpty(bName, "tool")
		callID := core.FirstNonEmpty(bID, fmt.Sprintf("call_%d", st.toolCalls))
		st.toolNamesByID[callID] = toolName
		core.EmitEvent(req, sse.EventToolStarted, core.ToolStartedEventPayload{
			CallID:       callID,
			Name:         toolName,
			DisplayTitle: toolName,
			Arguments:    core.RedactRawJSON(redactor, block.Input),
		})
		st.recorder.RecordToolStarted(callID, toolName, block.Input)
	}
}

func (st *StreamState) handleToolResultFrame(fType string, frame claudeStreamFrame, req core.RunRequest, redactor *eventbus.SecretRedactor) {
	if fType == "tool_result" {
		st.emitToolResultBlock(claudeContentBlock{
			ToolUseID: frame.ToolUseID,
			CallID:    frame.CallID,
			Name:      frame.Name,
			Content:   frame.Content,
			IsError:   frame.IsError,
		}, req, redactor)
		return
	}
	if !core.IsJSONObject(frame.Message) {
		return
	}
	var msg claudeMessageEnvelope
	if err := json.Unmarshal(frame.Message, &msg); err != nil {
		return
	}
	for _, block := range decodeClaudeContentBlocks(msg.Content) {
		if bType, _ := core.ExtractStrictJSONString(block.Type); bType == "tool_result" {
			st.emitToolResultBlock(block, req, redactor)
		}
	}
}

func (st *StreamState) emitToolResultBlock(block claudeContentBlock, req core.RunRequest, redactor *eventbus.SecretRedactor) {
	tuID, _ := core.ExtractStrictJSONString(block.ToolUseID)
	cID, _ := core.ExtractStrictJSONString(block.CallID)
	callID := core.FirstNonEmpty(tuID, cID)
	bName, _ := core.ExtractStrictJSONString(block.Name)
	toolName := core.FirstNonEmpty(bName, st.toolNamesByID[callID], "tool")
	outcome := "ok"
	if isErr, ok := core.ParseStrictJSONBool(block.IsError); ok && isErr {
		outcome = "failed"
	}
	st.deltaPhase.MarkToolPhase()
	core.EmitEvent(req, sse.EventToolFinished, core.ToolFinishedEventPayload{
		CallID:  callID,
		Name:    toolName,
		Outcome: outcome,
		Output:  core.RedactRawJSON(redactor, block.Content),
	})
	st.recorder.RecordToolFinished(callID, toolName, outcome, block.Content)
}

func (st *StreamState) handleResultFrame(frame claudeStreamFrame, req core.RunRequest, redactor *eventbus.SecretRedactor) {
	st.turnCompleted = true
	st.reconcileResultUsage(frame, req)
	if isErr, ok := core.ParseStrictJSONBool(frame.IsError); ok && isErr {
		r1, _ := core.ExtractStrictJSONString(frame.Result)
		r2, _ := core.ExtractStrictJSONString(frame.Error)
		errMsg := redactor.RedactText(core.FirstNonEmpty(r1, r2, "Claude run failed"))
		if classified := ClassifyErrorText(errMsg); classified != nil {
			st.terminalErr = classified
		} else {
			st.terminalErr = errno.HarnessExecutionError.
				WithMessage(errMsg).
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "claude_run_failed",
					Provider: "claude",
				})
		}
		core.EmitErrorEvent(req, st.terminalErr)
		return
	}
	if finalText, ok := core.ExtractStrictJSONString(frame.Result); ok && finalText != "" && len(st.textChunks) == 0 {
		st.textChunks = append(st.textChunks, finalText)
		core.EmitEvent(req, sse.EventTextDelta, core.DeltaEventPayload{
			Delta:     finalText,
			ItemIndex: st.deltaPhase.CurrentItemIndex(),
		})
		st.recorder.RecordText(finalText)
	}
	if suggestion, ok := core.ExtractStrictJSONString(frame.PromptSuggestion); ok {
		if trimmed := strings.TrimSpace(suggestion); trimmed != "" {
			st.suggestion = trimmed
			core.EmitEvent(req, sse.EventSuggestionGenerated, core.SuggestionEventPayload{Suggestion: trimmed})
		}
	}
}

func (st *StreamState) reconcileResultUsage(frame claudeStreamFrame, req core.RunRequest) {
	var inp, out, cr, cw int64
	if core.IsJSONObject(frame.Usage) {
		var usage claudeUsageRecord
		if err := json.Unmarshal(frame.Usage, &usage); err == nil {
			inp, out, cr, cw = extractClaudeUsageCounts(usage)
		}
	}
	window := st.defaultWindow
	if inp+out+cr+cw == 0 {
		if muInp, muOut, muCR, muCW, muWin := extractClaudeModelUsage(frame.ModelUsage); muInp+muOut+muCR+muCW > 0 {
			inp, out, cr, cw = muInp, muOut, muCR, muCW
			if muWin > 0 {
				window = muWin
			}
		}
	}
	if inp+out+cr+cw == 0 {
		return
	}
	dInp := max(int64(0), inp-st.inputTokens)
	dOut := max(int64(0), out-st.outputTokens)
	dCR := max(int64(0), cr-st.cacheReadTokens)
	dCW := max(int64(0), cw-st.cacheWriteTokens)
	if dInp+dOut+dCR+dCW > 0 || st.requests == 0 {
		st.recordUsage(req, dInp, dOut, dCR, dCW, window)
	}
}

func (st *StreamState) recordUsage(req core.RunRequest, inp, out, cr, cw, window int64) {
	st.requests++
	st.inputTokens += inp
	st.outputTokens += out
	st.cacheReadTokens += cr
	st.cacheWriteTokens += cw
	prev := st.contextTokens
	total := inp + out + cr + cw
	if window > 0 && total > window {
		total = window
	}
	st.contextTokens = total
	st.contextWindow = window
	autocompact := int64(0)
	if window > 0 {
		autocompact = min(int64(48_000), window/10)
	}
	free := max(int64(0), window-total-autocompact)
	core.EmitEvent(req, sse.EventContextUpdated, core.ContextUpdatedEventPayload{
		Tokens:     total,
		PrevTokens: &prev,
		Window:     window,
		Breakdown: &core.ContextBreakdownPayload{
			Precision:         "estimated",
			Messages:          total,
			AutocompactBuffer: autocompact,
			FreeSpace:         free,
		},
	})
}

func extractClaudeUsageCounts(rec claudeUsageRecord) (inp, out, cr, cw int64) {
	inp = core.ParsePositiveJSONInt64(rec.InputTokens, rec.InputTokensCamel)
	out = core.ParsePositiveJSONInt64(rec.OutputTokens, rec.OutputTokensCamel)
	cr = core.ParsePositiveJSONInt64(rec.CacheReadInput, rec.CacheRead, rec.CacheReadInputCamel)
	cw = core.ParsePositiveJSONInt64(rec.CacheCreateInput, rec.CacheWrite, rec.CacheCreateCamel)
	return inp, out, cr, cw
}

func extractClaudeModelUsage(raw json.RawMessage) (inp, out, cr, cw, window int64) {
	if !core.IsJSONObject(raw) {
		return 0, 0, 0, 0, 0
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return 0, 0, 0, 0, 0
	}
	for _, entryRaw := range entries {
		if !core.IsJSONObject(entryRaw) {
			continue
		}
		var rec claudeUsageRecord
		if err := json.Unmarshal(entryRaw, &rec); err != nil {
			continue
		}
		i, o, r, w := extractClaudeUsageCounts(rec)
		inp += i
		out += o
		cr += r
		cw += w
		if cwVal := core.ParsePositiveJSONInt64(rec.ContextWindowCamel, rec.ContextWindowSnake); cwVal > window {
			window = cwVal
		}
	}
	return inp, out, cr, cw, window
}
