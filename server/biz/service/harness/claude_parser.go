package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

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

type claudeStreamState struct {
	harnessRef       string
	textChunks       []string
	thinkingChunks   []string
	streamedText     bool
	streamedThinking bool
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
	raw json.RawMessage,
	req RunRequest,
	redactor *eventbus.SecretRedactor,
) {
	if !isJSONObject(raw) {
		return
	}
	var frame claudeStreamFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return
	}
	if sid, ok := extractStrictJSONString(frame.SessionID); ok {
		if trimmed := strings.TrimSpace(sid); trimmed != "" {
			st.harnessRef = trimmed
		}
	}
	fType, _ := extractStrictJSONString(frame.Type)
	switch fType {
	case "stream_event", "content_block_delta":
		st.handleStreamDelta(frame, req)
	case "assistant":
		st.handleAssistantFrame(frame, req, redactor)
	case "tool_result", "user":
		st.handleToolResultFrame(fType, frame, req, redactor)
	case "prompt_suggestion", "suggestion":
		s1, _ := extractStrictJSONString(frame.Suggestion)
		s2, _ := extractStrictJSONString(frame.Text)
		if text := strings.TrimSpace(firstNonEmpty(s1, s2)); text != "" {
			st.suggestion = text
			emitEvent(req, session.EventSuggestionGenerated, suggestionEventPayload{Suggestion: text})
		}
	case "result":
		st.handleResultFrame(frame, req, redactor)
	}
}

func (st *claudeStreamState) handleStreamDelta(frame claudeStreamFrame, req RunRequest) {
	rawDelta := frame.Delta
	if isJSONObject(frame.Event) {
		var env claudeDeltaEnvelope
		if err := json.Unmarshal(frame.Event, &env); err == nil && isJSONObject(env.Delta) {
			rawDelta = env.Delta
		}
	}
	if !isJSONObject(rawDelta) {
		return
	}
	var delta claudeDeltaPayload
	if err := json.Unmarshal(rawDelta, &delta); err != nil {
		return
	}
	dType, _ := extractStrictJSONString(delta.Type)
	switch dType {
	case "text_delta":
		if txt, ok := extractStrictJSONString(delta.Text); ok && txt != "" {
			st.textChunks = append(st.textChunks, txt)
			st.streamedText = true
			emitEvent(req, session.EventTextDelta, deltaEventPayload{Delta: txt})
		}
	case "thinking_delta":
		t1, _ := extractStrictJSONString(delta.Thinking)
		t2, _ := extractStrictJSONString(delta.Text)
		if th := firstNonEmpty(t1, t2); th != "" {
			st.thinkingChunks = append(st.thinkingChunks, th)
			st.streamedThinking = true
			emitEvent(req, session.EventThinkingDelta, deltaEventPayload{Delta: th})
		}
	}
}

func (st *claudeStreamState) handleAssistantFrame(frame claudeStreamFrame, req RunRequest, redactor *eventbus.SecretRedactor) {
	if !isJSONObject(frame.Message) {
		return
	}
	var msg claudeMessageEnvelope
	if err := json.Unmarshal(frame.Message, &msg); err != nil {
		return
	}
	for _, block := range decodeClaudeContentBlocks(msg.Content) {
		st.handleAssistantBlock(block, req, redactor)
	}
	if isJSONObject(msg.Usage) {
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
		if !isJSONObject(item) {
			continue
		}
		var block claudeContentBlock
		if err := json.Unmarshal(item, &block); err == nil {
			out = append(out, block)
		}
	}
	return out
}

func (st *claudeStreamState) handleAssistantBlock(block claudeContentBlock, req RunRequest, redactor *eventbus.SecretRedactor) {
	bType, _ := extractStrictJSONString(block.Type)
	switch bType {
	case "thinking":
		if !st.streamedThinking {
			t1, _ := extractStrictJSONString(block.Thinking)
			t2, _ := extractStrictJSONString(block.Text)
			if th := firstNonEmpty(t1, t2); th != "" {
				st.thinkingChunks = append(st.thinkingChunks, th)
				emitEvent(req, session.EventThinkingDelta, deltaEventPayload{Delta: th})
			}
		}
	case "text":
		if !st.streamedText {
			if txt, ok := extractStrictJSONString(block.Text); ok && txt != "" {
				st.textChunks = append(st.textChunks, txt)
				emitEvent(req, session.EventTextDelta, deltaEventPayload{Delta: txt})
			}
		}
	case "tool_use":
		st.toolCalls++
		bName, _ := extractStrictJSONString(block.Name)
		bID, _ := extractStrictJSONString(block.ID)
		toolName := firstNonEmpty(bName, "tool")
		callID := firstNonEmpty(bID, fmt.Sprintf("call_%d", st.toolCalls))
		st.toolNamesByID[callID] = toolName
		payload := toolStartedEventPayload{
			CallID:       callID,
			Name:         toolName,
			DisplayTitle: toolName,
			Arguments:    redactRawJSON(redactor, block.Input),
		}
		emitEvent(req, session.EventToolStarted, payload)
	}
}

func (st *claudeStreamState) handleToolResultFrame(fType string, frame claudeStreamFrame, req RunRequest, redactor *eventbus.SecretRedactor) {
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
	if !isJSONObject(frame.Message) {
		return
	}
	var msg claudeMessageEnvelope
	if err := json.Unmarshal(frame.Message, &msg); err != nil {
		return
	}
	for _, block := range decodeClaudeContentBlocks(msg.Content) {
		if bType, _ := extractStrictJSONString(block.Type); bType == "tool_result" {
			st.emitToolResultBlock(block, req, redactor)
		}
	}
}

func (st *claudeStreamState) emitToolResultBlock(block claudeContentBlock, req RunRequest, redactor *eventbus.SecretRedactor) {
	tuID, _ := extractStrictJSONString(block.ToolUseID)
	cID, _ := extractStrictJSONString(block.CallID)
	callID := firstNonEmpty(tuID, cID)
	bName, _ := extractStrictJSONString(block.Name)
	toolName := firstNonEmpty(bName, st.toolNamesByID[callID], "tool")
	outcome := "ok"
	if isErr, ok := parseStrictJSONBool(block.IsError); ok && isErr {
		outcome = "failed"
	}
	emitEvent(req, session.EventToolFinished, toolFinishedEventPayload{
		CallID:  callID,
		Name:    toolName,
		Outcome: outcome,
		Output:  redactRawJSON(redactor, block.Content),
	})
}

func (st *claudeStreamState) handleResultFrame(frame claudeStreamFrame, req RunRequest, redactor *eventbus.SecretRedactor) {
	st.turnCompleted = true
	st.reconcileResultUsage(frame, req)
	if isErr, ok := parseStrictJSONBool(frame.IsError); ok && isErr {
		r1, _ := extractStrictJSONString(frame.Result)
		r2, _ := extractStrictJSONString(frame.Error)
		errMsg := redactor.RedactText(firstNonEmpty(r1, r2, "Claude run failed"))
		if classified := ClassifyClaudeErrorText(errMsg); classified != nil {
			st.terminalErr = *classified
		} else {
			st.terminalErr = errno.HarnessProcessError.WithMessage(errMsg)
		}
		emitEvent(req, session.EventError, errorEventPayload{
			Code:    mapErrCode(st.terminalErr),
			Message: errMsg,
		})
		return
	}
	if finalText, ok := extractStrictJSONString(frame.Result); ok && finalText != "" && len(st.textChunks) == 0 {
		st.textChunks = append(st.textChunks, finalText)
		emitEvent(req, session.EventTextDelta, deltaEventPayload{Delta: finalText})
	}
	if suggestion, ok := extractStrictJSONString(frame.PromptSuggestion); ok {
		if trimmed := strings.TrimSpace(suggestion); trimmed != "" {
			st.suggestion = trimmed
			emitEvent(req, session.EventSuggestionGenerated, suggestionEventPayload{Suggestion: trimmed})
		}
	}
}

func (st *claudeStreamState) reconcileResultUsage(frame claudeStreamFrame, req RunRequest) {
	var inp, out, cr, cw int64
	if isJSONObject(frame.Usage) {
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
	emitEvent(req, session.EventContextUpdated, contextUpdatedEventPayload{
		Tokens:     total,
		PrevTokens: &prev,
		Window:     window,
		Breakdown: &contextBreakdownPayload{
			Precision:         "estimated",
			Messages:          total,
			AutocompactBuffer: autocompact,
			FreeSpace:         free,
		},
	})
}

func extractClaudeUsageCounts(rec claudeUsageRecord) (inp, out, cr, cw int64) {
	inp = parsePositiveJSONInt64(rec.InputTokens, rec.InputTokensCamel)
	out = parsePositiveJSONInt64(rec.OutputTokens, rec.OutputTokensCamel)
	cr = parsePositiveJSONInt64(rec.CacheReadInput, rec.CacheRead, rec.CacheReadInputCamel)
	cw = parsePositiveJSONInt64(rec.CacheCreateInput, rec.CacheWrite, rec.CacheCreateCamel)
	return inp, out, cr, cw
}

func extractClaudeModelUsage(raw json.RawMessage) (inp, out, cr, cw, window int64) {
	if !isJSONObject(raw) {
		return 0, 0, 0, 0, 0
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return 0, 0, 0, 0, 0
	}
	for _, entryRaw := range entries {
		if !isJSONObject(entryRaw) {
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
		if cwVal := parsePositiveJSONInt64(rec.ContextWindowCamel, rec.ContextWindowSnake); cwVal > window {
			window = cwVal
		}
	}
	return inp, out, cr, cw, window
}
