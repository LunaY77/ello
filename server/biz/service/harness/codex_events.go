package harness

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type codexApprovalParams struct {
	ItemID json.RawMessage `json:"itemId"`
	CallID json.RawMessage `json:"callId"`
}

type codexApprovalDecisionResult struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

type codexDeltaParams struct {
	Delta json.RawMessage `json:"delta"`
}

type codexItemNotificationParams struct {
	Item json.RawMessage `json:"item"`
}

type codexItemRecord struct {
	Type             json.RawMessage `json:"type"`
	ID               json.RawMessage `json:"id"`
	Text             json.RawMessage `json:"text"`
	Status           json.RawMessage `json:"status"`
	AggregatedOutput json.RawMessage `json:"aggregatedOutput"`
}

type codexTokenUsageParams struct {
	TokenUsage         json.RawMessage `json:"tokenUsage"`
	Total              json.RawMessage `json:"total"`
	ModelContextWindow json.RawMessage `json:"modelContextWindow"`
	ContextWindow      json.RawMessage `json:"context_window"`
	InputTokens        json.RawMessage `json:"inputTokens"`
	InputTokensSnake   json.RawMessage `json:"input_tokens"`
	OutputTokens       json.RawMessage `json:"outputTokens"`
	OutputTokensSnake  json.RawMessage `json:"output_tokens"`
	CachedInputTokens  json.RawMessage `json:"cachedInputTokens"`
	CacheReadTokens    json.RawMessage `json:"cache_read_tokens"`
}

type codexTurnCompletedParams struct {
	Turn json.RawMessage `json:"turn"`
}

type codexTurnStatusPayload struct {
	Status  json.RawMessage `json:"status"`
	Error   json.RawMessage `json:"error"`
	Message json.RawMessage `json:"message"`
}

type codexErrorMessageEnvelope struct {
	Message json.RawMessage `json:"message"`
}

func (h *codexHandle) handleServerRPC(ctx context.Context, method string, params json.RawMessage) (any, *JSONRPCError) {
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "execCommandApproval", "applyPatchApproval":
		return h.decideApprovalRPC(ctx, method, params), nil
	default:
		return codexApprovalDecisionResult{Decision: "decline"}, nil
	}
}

func (h *codexHandle) decideApprovalRPC(ctx context.Context, method string, rawParams json.RawMessage) codexApprovalDecisionResult {
	toolName := "bash"
	lowerMethod := strings.ToLower(method)
	if strings.Contains(lowerMethod, "file") || strings.Contains(lowerMethod, "patch") {
		toolName = "file_edit"
	}
	normParams := normalizeJSONObjectRaw(rawParams)
	var meta codexApprovalParams
	_ = json.Unmarshal(normParams, &meta)
	itemID, _ := extractStrictJSONString(meta.ItemID)
	callID, _ := extractStrictJSONString(meta.CallID)
	reqID := firstNonEmpty(itemID, callID, method)

	emitEvent(h.req, session.EventApprovalRequested, approvalRequestedEventPayload{
		RequestID: reqID,
		ToolName:  toolName,
		Arguments: normalizeJSONObjectRaw(redactRawJSON(h.redactor, normParams)),
	})
	decision := ApprovalDecision{Approved: false, Reason: "No approval bridge configured."}
	if h.req.Approval != nil {
		if dec, err := h.req.Approval.Decide(ctx, ApprovalRequest{
			RequestID:      reqID,
			RunID:          h.req.RunID,
			SessionID:      h.req.SessionID,
			BotID:          h.req.BotID,
			HarnessID:      session.HarnessCodex,
			ToolName:       toolName,
			Arguments:      permission.ToolInputFromJSON(normParams),
			RawArguments:   normParams,
			PermissionMode: h.req.PermissionMode,
			CWD:            h.req.Boundary.CWD,
		}); err == nil {
			decision = dec
		}
	}
	emitEvent(h.req, session.EventApprovalResolved, approvalResolvedEventPayload{
		RequestID: reqID,
		Approved:  decision.Approved,
		Reason:    decision.Reason,
	})
	if decision.Approved {
		return codexApprovalDecisionResult{Decision: "accept"}
	}
	return codexApprovalDecisionResult{Decision: "decline", Reason: decision.Reason}
}

func (h *codexHandle) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "item/agentMessage/delta":
		if delta := extractCodexDelta(params); delta != "" {
			h.mu.Lock()
			h.textChunks = append(h.textChunks, delta)
			h.mu.Unlock()
			emitEvent(h.req, session.EventTextDelta, deltaEventPayload{Delta: delta})
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if delta := extractCodexDelta(params); delta != "" {
			h.mu.Lock()
			h.thinkingChunks = append(h.thinkingChunks, delta)
			h.mu.Unlock()
			emitEvent(h.req, session.EventThinkingDelta, deltaEventPayload{Delta: delta})
		}
	case "item/started":
		h.handleItemStarted(params)
	case "item/completed":
		h.handleItemCompleted(params)
	case "thread/tokenUsage/updated":
		h.handleTokenUsage(params)
	case "turn/completed":
		h.handleTurnCompleted(params)
	case "turn/failed", "error":
		h.handleTurnError(params)
	}
}

func extractCodexDelta(raw json.RawMessage) string {
	if !isJSONObject(raw) {
		return ""
	}
	var p codexDeltaParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	delta, _ := extractStrictJSONString(p.Delta)
	return delta
}

func (h *codexHandle) handleItemStarted(params json.RawMessage) {
	var env codexItemNotificationParams
	if err := json.Unmarshal(params, &env); err != nil || !isJSONObject(env.Item) {
		return
	}
	var item codexItemRecord
	if err := json.Unmarshal(env.Item, &item); err != nil {
		return
	}
	itemType, _ := extractStrictJSONString(item.Type)
	if itemType == "agentMessage" || itemType == "userMessage" || itemType == "reasoning" {
		return
	}
	id, _ := extractStrictJSONString(item.ID)
	callID := firstNonEmpty(id, itemType)
	emitEvent(h.req, session.EventToolStarted, toolStartedEventPayload{
		CallID:       callID,
		Name:         itemType,
		DisplayTitle: itemType,
		Arguments:    redactRawJSON(h.redactor, env.Item),
	})
}

func (h *codexHandle) handleItemCompleted(params json.RawMessage) {
	var env codexItemNotificationParams
	if err := json.Unmarshal(params, &env); err != nil || !isJSONObject(env.Item) {
		return
	}
	var item codexItemRecord
	if err := json.Unmarshal(env.Item, &item); err != nil {
		return
	}
	itemType, _ := extractStrictJSONString(item.Type)
	if itemType == "agentMessage" {
		if text, ok := extractStrictJSONString(item.Text); ok && text != "" {
			h.mu.Lock()
			empty := len(h.textChunks) == 0
			if empty {
				h.textChunks = append(h.textChunks, text)
			}
			h.mu.Unlock()
			if empty {
				emitEvent(h.req, session.EventTextDelta, deltaEventPayload{Delta: text})
			}
		}
		return
	}
	if itemType == "userMessage" || itemType == "reasoning" {
		return
	}
	id, _ := extractStrictJSONString(item.ID)
	callID := firstNonEmpty(id, itemType)
	outcome := "ok"
	if status, _ := extractStrictJSONString(item.Status); status == "failed" || status == "declined" {
		outcome = "failed"
	}
	emitEvent(h.req, session.EventToolFinished, toolFinishedEventPayload{
		CallID:  callID,
		Name:    itemType,
		Outcome: outcome,
		Output:  redactRawJSON(h.redactor, item.AggregatedOutput),
	})
}

func (h *codexHandle) handleTokenUsage(params json.RawMessage) {
	if !isJSONObject(params) {
		return
	}
	var root codexTokenUsageParams
	if err := json.Unmarshal(params, &root); err != nil {
		return
	}
	usage := root
	if isJSONObject(root.TokenUsage) {
		var nested codexTokenUsageParams
		if err := json.Unmarshal(root.TokenUsage, &nested); err == nil {
			usage = nested
		}
	}
	total := usage
	if isJSONObject(usage.Total) {
		var nestedTotal codexTokenUsageParams
		if err := json.Unmarshal(usage.Total, &nestedTotal); err == nil {
			total = nestedTotal
		}
	}
	inp := parsePositiveJSONInt64(total.InputTokens, total.InputTokensSnake)
	out := parsePositiveJSONInt64(total.OutputTokens, total.OutputTokensSnake)
	cr := parsePositiveJSONInt64(total.CachedInputTokens, total.CacheReadTokens)
	win := parsePositiveJSONInt64(usage.ModelContextWindow, usage.ContextWindow)
	if win <= 0 {
		win = h.contextWindow
	}
	h.mu.Lock()
	prev := h.contextTokens
	h.inputTokens = inp
	h.outputTokens = out
	h.cacheRead = cr
	h.contextTokens = inp + out
	h.contextWindow = win
	h.mu.Unlock()
	emitEvent(h.req, session.EventContextUpdated, contextUpdatedEventPayload{
		Tokens:     inp + out,
		PrevTokens: &prev,
		Window:     win,
	})
}

func (h *codexHandle) handleTurnCompleted(params json.RawMessage) {
	if isJSONObject(params) {
		var env codexTurnCompletedParams
		if err := json.Unmarshal(params, &env); err == nil && isJSONObject(env.Turn) {
			var turn codexTurnStatusPayload
			if err := json.Unmarshal(env.Turn, &turn); err == nil {
				if status, _ := extractStrictJSONString(turn.Status); status == "failed" {
					h.handleTurnError(env.Turn)
					return
				}
			}
		}
	}
	h.mu.Lock()
	h.turnCompleted = true
	h.mu.Unlock()
	h.turnOnce.Do(func() { close(h.turnDone) })
}

func (h *codexHandle) handleTurnError(raw json.RawMessage) {
	var payload codexTurnStatusPayload
	if isJSONObject(raw) {
		_ = json.Unmarshal(raw, &payload)
	}
	nestedErrMsg := ""
	if isJSONObject(payload.Error) {
		var errObj codexErrorMessageEnvelope
		if err := json.Unmarshal(payload.Error, &errObj); err == nil {
			nestedErrMsg, _ = extractStrictJSONString(errObj.Message)
		}
	}
	topMsg, _ := extractStrictJSONString(payload.Message)
	msg := h.redactor.RedactText(firstNonEmpty(nestedErrMsg, topMsg, "Codex turn failed"))
	h.mu.Lock()
	h.terminalErr = errno.HarnessProcessError.WithMessage(msg)
	h.mu.Unlock()
	emitEvent(h.req, session.EventError, errorEventPayload{
		Code:    errno.HarnessProcessError.Key,
		Message: msg,
	})
	h.turnOnce.Do(func() { close(h.turnDone) })
}
