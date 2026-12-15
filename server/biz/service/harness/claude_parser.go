package harness

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// MinClaudeVersion is the recommended minimum Claude Code CLI version.
const MinClaudeVersion = "1.0.0"

var claudeEfforts = map[string]struct{}{
	"low": {}, "medium": {}, "high": {}, "xhigh": {}, "max": {},
}

// DefaultClaudeCommands lists the canonical slash commands exposed by Claude Code.
var DefaultClaudeCommands = []SlashCommandSpec{
	{Name: "/compact", Description: "Compress Claude Code session context", Source: "provider"},
	{Name: "/clear", Description: "Clear current context and start fresh", Source: "provider"},
	{Name: "/cost", Description: "Show session token and estimated cost", Source: "provider"},
	{Name: "/review", Description: "Review current workspace changes", Source: "provider"},
	{Name: "/init", Description: "Initialize project CLAUDE.md instructions", Source: "provider"},
	{Name: "/mcp", Description: "Inspect mounted MCP servers and tools", Source: "provider"},
	{Name: "/permissions", Description: "Inspect active Claude Code permission mode", Source: "provider"},
}

// DefaultClaudeModels lists the default Claude model schemas when local settings are absent.
var DefaultClaudeModels = []ModelCapabilitySchema{
	{
		ModelID:          "claude-opus-4-6",
		DisplayName:      "Claude Opus 4.6",
		RoutingGroup:     strPtr("Opus"),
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
		RoutingGroup:     strPtr("Sonnet"),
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

// ClaudePermissionFlags maps unified 4-level permission modes to Claude CLI flags.
func ClaudePermissionFlags(mode permission.Mode) []string {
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

// ClaudeControlRequest represents an interactive permission prompt emitted by Claude CLI.
type ClaudeControlRequest struct {
	RequestID string
	ToolName  string
	Arguments map[string]any
}

// ExtractClaudeControlRequest extracts an interactive tool approval request frame.
func ExtractClaudeControlRequest(frame map[string]any) *ClaudeControlRequest {
	fType, _ := frame["type"].(string)
	switch fType {
	case "control_request":
		reqID := asString(frame["request_id"])
		inner, ok := frame["request"].(map[string]any)
		if reqID == "" || !ok {
			return nil
		}
		subtype := asString(inner["subtype"])
		if subtype != "can_use_tool" && subtype != "permission_request" && subtype != "tool_approval" {
			return nil
		}
		toolName := firstNonEmpty(asString(inner["tool_name"]), asString(inner["name"]), "unknown")
		args, _ := inner["input"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		return &ClaudeControlRequest{RequestID: reqID, ToolName: toolName, Arguments: args}
	case "permission_request":
		reqID := asString(frame["request_id"])
		if reqID == "" {
			return nil
		}
		toolName := firstNonEmpty(asString(frame["tool_name"]), asString(frame["name"]), "unknown")
		args, _ := frame["input"].(map[string]any)
		if args == nil {
			args, _ = frame["arguments"].(map[string]any)
		}
		if args == nil {
			args = map[string]any{}
		}
		return &ClaudeControlRequest{RequestID: reqID, ToolName: toolName, Arguments: args}
	default:
		return nil
	}
}

// ClassifyClaudeErrorText maps Claude CLI error messages to canonical errno codes.
func ClassifyClaudeErrorText(text string) *errno.ErrNo {
	lower := strings.ToLower(text)
	authMarkers := []string{"401", "unauthorized", "authentication required", "not logged in", "please run /login", "claude login"}
	for _, m := range authMarkers {
		if strings.Contains(lower, m) {
			e := errno.HarnessAuthRequired.WithMessage("Claude Code authentication required; run 'claude auth login' in terminal.")
			return &e
		}
	}
	quotaMarkers := []string{"429", "rate limit", "overloaded", "quota exceeded"}
	for _, m := range quotaMarkers {
		if strings.Contains(lower, m) {
			e := errno.HarnessQuotaExceeded.WithMessage("Claude Code rate limit or quota exceeded.")
			return &e
		}
	}
	return nil
}

type claudeStreamState struct {
	harnessRef        string
	textChunks        []string
	thinkingChunks    []string
	streamedText      bool
	streamedThinking  bool
	toolCalls         int
	toolNamesByID     map[string]string
	requests          int64
	inputTokens       int64
	outputTokens      int64
	cacheReadTokens   int64
	cacheWriteTokens  int64
	contextTokens     int64
	contextWindow     int64
	suggestion        string
	turnCompleted     bool
	terminalErr       error
	defaultWindow     int64
}

func newClaudeStreamState(defaultWindow int64) *claudeStreamState {
	if defaultWindow <= 0 {
		defaultWindow = 1_000_000
	}
	return &claudeStreamState{
		toolNamesByID: make(map[string]string),
		defaultWindow: defaultWindow,
		contextWindow: defaultWindow,
	}
}

func (st *claudeStreamState) translateFrame(
	frame map[string]any,
	req RunRequest,
	redactor *eventbus.SecretRedactor,
) {
	if sid := strings.TrimSpace(asString(frame["session_id"])); sid != "" {
		st.harnessRef = sid
	}
	fType := asString(frame["type"])
	switch fType {
	case "stream_event", "content_block_delta":
		st.handleStreamDelta(frame, req)
	case "assistant":
		st.handleAssistantFrame(frame, req, redactor)
	case "tool_result", "user":
		st.handleToolResultFrame(frame, req, redactor)
	case "prompt_suggestion", "suggestion":
		if text := strings.TrimSpace(firstNonEmpty(asString(frame["suggestion"]), asString(frame["text"]))); text != "" {
			st.suggestion = text
			emitEvent(req, session.EventSuggestionGenerated, map[string]any{"suggestion": text})
		}
	case "result":
		st.handleResultFrame(frame, req, redactor)
	}
}

func (st *claudeStreamState) handleStreamDelta(frame map[string]any, req RunRequest) {
	evMap := frame
	if nested, ok := frame["event"].(map[string]any); ok {
		evMap = nested
	}
	delta, ok := evMap["delta"].(map[string]any)
	if !ok {
		return
	}
	switch asString(delta["type"]) {
	case "text_delta":
		if txt := asString(delta["text"]); txt != "" {
			st.textChunks = append(st.textChunks, txt)
			st.streamedText = true
			emitEvent(req, session.EventTextDelta, map[string]any{"delta": txt})
		}
	case "thinking_delta":
		if th := firstNonEmpty(asString(delta["thinking"]), asString(delta["text"])); th != "" {
			st.thinkingChunks = append(st.thinkingChunks, th)
			st.streamedThinking = true
			emitEvent(req, session.EventThinkingDelta, map[string]any{"delta": th})
		}
	}
}

func (st *claudeStreamState) handleAssistantFrame(frame map[string]any, req RunRequest, redactor *eventbus.SecretRedactor) {
	msg, ok := frame["message"].(map[string]any)
	if !ok {
		return
	}
	if blocks, ok := msg["content"].([]any); ok {
		for _, raw := range blocks {
			if block, ok := raw.(map[string]any); ok {
				st.handleAssistantBlock(block, req, redactor)
			}
		}
	}
	if usageMap, ok := msg["usage"].(map[string]any); ok {
		inp, out, cr, cw := extractClaudeUsageCounts(usageMap)
		if inp+out+cr+cw > 0 {
			st.recordUsage(req, inp, out, cr, cw, st.defaultWindow)
		}
	}
}

func (st *claudeStreamState) handleAssistantBlock(block map[string]any, req RunRequest, redactor *eventbus.SecretRedactor) {
	switch asString(block["type"]) {
	case "thinking":
		if !st.streamedThinking {
			if th := firstNonEmpty(asString(block["thinking"]), asString(block["text"])); th != "" {
				st.thinkingChunks = append(st.thinkingChunks, th)
				emitEvent(req, session.EventThinkingDelta, map[string]any{"delta": th})
			}
		}
	case "text":
		if !st.streamedText {
			if txt := asString(block["text"]); txt != "" {
				st.textChunks = append(st.textChunks, txt)
				emitEvent(req, session.EventTextDelta, map[string]any{"delta": txt})
			}
		}
	case "tool_use":
		st.toolCalls++
		toolName := firstNonEmpty(asString(block["name"]), "tool")
		callID := firstNonEmpty(asString(block["id"]), fmt.Sprintf("call_%d", st.toolCalls))
		st.toolNamesByID[callID] = toolName
		payload := map[string]any{"call_id": callID, "name": toolName, "display_title": toolName}
		if rawIn := block["input"]; rawIn != nil {
			payload["arguments"] = redactor.RedactToolOutput(toolName, rawIn, eventbus.ToolRedactionMeta{})
		}
		emitEvent(req, session.EventToolStarted, payload)
	}
}

func (st *claudeStreamState) handleToolResultFrame(frame map[string]any, req RunRequest, redactor *eventbus.SecretRedactor) {
	if asString(frame["type"]) == "tool_result" {
		st.emitToolResultBlock(frame, req, redactor)
		return
	}
	msg, ok := frame["message"].(map[string]any)
	if !ok {
		return
	}
	blocks, ok := msg["content"].([]any)
	if !ok {
		return
	}
	for _, raw := range blocks {
		if block, ok := raw.(map[string]any); ok && asString(block["type"]) == "tool_result" {
			st.emitToolResultBlock(block, req, redactor)
		}
	}
}

func (st *claudeStreamState) emitToolResultBlock(block map[string]any, req RunRequest, redactor *eventbus.SecretRedactor) {
	callID := firstNonEmpty(asString(block["tool_use_id"]), asString(block["call_id"]))
	toolName := firstNonEmpty(asString(block["name"]), st.toolNamesByID[callID], "tool")
	safeOut := redactor.RedactToolOutput(toolName, block["content"], eventbus.ToolRedactionMeta{})
	outcome := "ok"
	if isErr, _ := block["is_error"].(bool); isErr {
		outcome = "failed"
	}
	emitEvent(req, session.EventToolFinished, map[string]any{
		"call_id": callID,
		"name":    toolName,
		"outcome": outcome,
		"output":  safeOut,
	})
}

func (st *claudeStreamState) handleResultFrame(frame map[string]any, req RunRequest, redactor *eventbus.SecretRedactor) {
	st.turnCompleted = true
	st.reconcileResultUsage(frame, req)
	if isErr, _ := frame["is_error"].(bool); isErr {
		errMsg := redactor.RedactText(firstNonEmpty(asString(frame["result"]), asString(frame["error"]), "Claude run failed"))
		if classified := ClassifyClaudeErrorText(errMsg); classified != nil {
			st.terminalErr = *classified
		} else {
			st.terminalErr = errno.HarnessProcessError.WithMessage(errMsg)
		}
		emitEvent(req, session.EventError, map[string]any{"code": mapErrCode(st.terminalErr), "message": errMsg})
		return
	}
	if finalText := asString(frame["result"]); finalText != "" && len(st.textChunks) == 0 {
		st.textChunks = append(st.textChunks, finalText)
		emitEvent(req, session.EventTextDelta, map[string]any{"delta": finalText})
	}
	if suggestion := strings.TrimSpace(asString(frame["prompt_suggestion"])); suggestion != "" {
		st.suggestion = suggestion
		emitEvent(req, session.EventSuggestionGenerated, map[string]any{"suggestion": suggestion})
	}
}

func (st *claudeStreamState) reconcileResultUsage(frame map[string]any, req RunRequest) {
	var inp, out, cr, cw int64
	if usageMap, ok := frame["usage"].(map[string]any); ok {
		inp, out, cr, cw = extractClaudeUsageCounts(usageMap)
	}
	window := st.defaultWindow
	if inp+out+cr+cw == 0 {
		if muInp, muOut, muCR, muCW, muWin := extractClaudeModelUsage(frame); muInp+muOut+muCR+muCW > 0 {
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

func (st *claudeStreamState) recordUsage(req RunRequest, inp, out, cr, cw, window int64) {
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
	emitEvent(req, session.EventContextUpdated, map[string]any{
		"tokens":      total,
		"prev_tokens": prev,
		"window":      window,
		"breakdown": map[string]any{
			"precision":          "estimated",
			"messages":           total,
			"autocompact_buffer": autocompact,
			"free_space":         free,
		},
	})
}

func extractClaudeUsageCounts(m map[string]any) (inp, out, cr, cw int64) {
	inp = firstPositiveInt64(m, "input_tokens", "inputTokens")
	out = firstPositiveInt64(m, "output_tokens", "outputTokens")
	cr = firstPositiveInt64(m, "cache_read_input_tokens", "cache_read_tokens", "cacheReadInputTokens")
	cw = firstPositiveInt64(m, "cache_creation_input_tokens", "cache_write_tokens", "cacheCreationInputTokens")
	return inp, out, cr, cw
}

func extractClaudeModelUsage(frame map[string]any) (inp, out, cr, cw, window int64) {
	mu, ok := frame["modelUsage"].(map[string]any)
	if !ok {
		return 0, 0, 0, 0, 0
	}
	for _, raw := range mu {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		i, o, r, w := extractClaudeUsageCounts(entry)
		inp += i
		out += o
		cr += r
		cw += w
		if cwVal := firstPositiveInt64(entry, "contextWindow", "context_window"); cwVal > window {
			window = cwVal
		}
	}
	return inp, out, cr, cw, window
}

func emitEvent(req RunRequest, evType session.SSEEventType, payload map[string]any) {
	if req.EventSink == nil {
		return
	}
	rid := req.RunID
	req.EventSink.Emit(req.SessionID, evType, req.HarnessID, &rid, payload)
}

func decodeJSONObject(line []byte) (map[string]any, bool) {
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstPositiveInt64(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			if v > 0 {
				return int64(v)
			}
		case int64:
			if v > 0 {
				return v
			}
		case int:
			if v > 0 {
				return int64(v)
			}
		}
	}
	return 0
}
