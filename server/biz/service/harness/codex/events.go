package codex

// Codex app-server JSON-RPC 2.0 protocol definitions, permission-policy
// mapping, server-initiated tool approval handlers, and notification translation.
//
// Concurrency invariant: inbound notifications run on the JSON-RPC reader
// goroutine while server-initiated approval RPCs run concurrently on gopool
// worker goroutines. Mutable turn state on codexHandle (textChunks,
// thinkingChunks, token counters, terminalErr, turnCompleted) is guarded by
// h.mu, and turnDone is closed at most once via h.turnOnce.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MinCodexVersion is the recommended minimum Codex CLI version.
const MinCodexVersion = "0.20.0"

// DefaultCodexCommands lists canonical Codex slash commands.
var DefaultCodexCommands = []core.SlashCommandSpec{
	{Name: "/compact", Description: "Compact active Codex thread context", Source: "provider"},
	{Name: "/diff", Description: "Inspect workspace git diff", Source: "provider"},
	{Name: "/review", Description: "Run Codex code review on changes", Source: "provider"},
	{Name: "/model", Description: "Switch Codex model", Source: "provider"},
}

// DefaultCodexModels lists default Codex models when live model/list is unavailable.
var DefaultCodexModels = []core.ModelCapabilitySchema{
	{
		ModelID:          "gpt-5.4",
		DisplayName:      "GPT-5.4",
		RoutingGroup:     core.StrPtr("Codex"),
		ContextWindow:    400_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 2.5, "output": 10.0, "cache_read": 0.25},
		ProviderCommands: DefaultCodexCommands,
	},
	{
		ModelID:          "gpt-5.3-codex",
		DisplayName:      "GPT-5.3 Codex",
		RoutingGroup:     core.StrPtr("Codex"),
		ContextWindow:    272_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high", "xhigh"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		PricingPerMTok:   map[string]float64{"input": 1.5, "output": 6.0, "cache_read": 0.15},
		ProviderCommands: DefaultCodexCommands,
	},
}

// ApprovalPolicy maps unified Ello permission modes to Codex app-server
// approvalPolicy and sandbox values.
func ApprovalPolicy(mode permission.Mode) (approvalPolicy, sandbox string) {
	switch mode {
	case permission.ModeAsk:
		return "untrusted", "workspace-write"
	case permission.ModeAcceptEdits:
		return "on-request", "workspace-write"
	case permission.ModeSmartAuto:
		return "on-failure", "workspace-write"
	case permission.ModeFullAccess:
		return "never", "danger-full-access"
	default:
		return "on-request", "workspace-write"
	}
}

type codexClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type codexInitializeParams struct {
	ClientInfo codexClientInfo `json:"clientInfo"`
}

type codexEmptyParams struct{}

type codexModelListParams struct {
	Cursor string `json:"cursor,omitempty"`
}

type codexModelListResult struct {
	Data          []json.RawMessage `json:"data"`
	Models        []json.RawMessage `json:"models"`
	NextCursor    json.RawMessage   `json:"nextCursor"`
	NextCursorSnk json.RawMessage   `json:"next_cursor"`
}

type codexTextInput struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codexLocalImageInput struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

type codexImageURLInput struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type codexThreadResumeParams struct {
	ThreadID       string `json:"threadId"`
	CWD            string `json:"cwd"`
	ApprovalPolicy string `json:"approvalPolicy"`
	Sandbox        string `json:"sandbox"`
}

type codexThreadRollbackParams struct {
	ThreadID string `json:"threadId"`
	NumTurns int    `json:"numTurns"`
}

type codexThreadStartParams struct {
	CWD                   string `json:"cwd"`
	ApprovalPolicy        string `json:"approvalPolicy"`
	Sandbox               string `json:"sandbox"`
	Model                 string `json:"model,omitempty"`
	DeveloperInstructions string `json:"developerInstructions,omitempty"`
}

type codexTurnStartParams struct {
	ThreadID string `json:"threadId"`
	Input    []any  `json:"input"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

type codexTurnSteerParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	Input    []any  `json:"input"`
}

type codexTurnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type codexNestedID struct {
	ID json.RawMessage `json:"id"`
}

type codexTurnStartResult struct {
	TurnID json.RawMessage `json:"turnId"`
	Turn   json.RawMessage `json:"turn"`
}

type codexThreadResult struct {
	ThreadID json.RawMessage `json:"threadId"`
	ID       json.RawMessage `json:"id"`
	Thread   json.RawMessage `json:"thread"`
}

func extractCodexThreadID(raw json.RawMessage) string {
	if !core.IsJSONObject(raw) {
		return ""
	}
	var res codexThreadResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	t1, _ := core.ExtractStrictJSONString(res.ThreadID)
	t2 := extractNestedJSONID(res.Thread)
	t3, _ := core.ExtractStrictJSONString(res.ID)
	return core.FirstNonEmpty(t1, t2, t3)
}

func extractCodexTurnID(raw json.RawMessage) string {
	if !core.IsJSONObject(raw) {
		return ""
	}
	var res codexTurnStartResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ""
	}
	t1, _ := core.ExtractStrictJSONString(res.TurnID)
	t2 := extractNestedJSONID(res.Turn)
	return core.FirstNonEmpty(t1, t2)
}

func extractNestedJSONID(raw json.RawMessage) string {
	if !core.IsJSONObject(raw) {
		return ""
	}
	var nested codexNestedID
	if err := json.Unmarshal(raw, &nested); err != nil {
		return ""
	}
	id, _ := core.ExtractStrictJSONString(nested.ID)
	return id
}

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

func (h *codexHandle) handleServerRPC(ctx context.Context, method string, params json.RawMessage) (any, *core.JSONRPCError) {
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
	normParams := core.NormalizeJSONObjectRaw(rawParams)
	var meta codexApprovalParams
	_ = json.Unmarshal(normParams, &meta)
	itemID, _ := core.ExtractStrictJSONString(meta.ItemID)
	callID, _ := core.ExtractStrictJSONString(meta.CallID)
	reqID := core.FirstNonEmpty(itemID, callID, method)

	decision := core.DecideApprovalWithEvents(
		ctx,
		h.req,
		h.redactor, sse.HarnessCodex, reqID,
		toolName,
		permission.ToolInputFromJSON(normParams),
		normParams,
	)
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
			itemIdx := h.deltaPhase.CurrentItemIndex()
			h.mu.Unlock()
			core.EmitEvent(h.req, sse.EventTextDelta, core.DeltaEventPayload{Delta: delta, ItemIndex: itemIdx})
			h.recorder.RecordText(delta)
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if delta := extractCodexDelta(params); delta != "" {
			h.mu.Lock()
			h.thinkingChunks = append(h.thinkingChunks, delta)
			itemIdx := h.deltaPhase.CurrentItemIndex()
			h.mu.Unlock()
			core.EmitEvent(h.req, sse.EventThinkingDelta, core.DeltaEventPayload{Delta: delta, ItemIndex: itemIdx})
			h.recorder.RecordThinking(delta)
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
	if !core.IsJSONObject(raw) {
		return ""
	}
	var p codexDeltaParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	delta, _ := core.ExtractStrictJSONString(p.Delta)
	return delta
}

func (h *codexHandle) handleItemStarted(params json.RawMessage) {
	var env codexItemNotificationParams
	if err := json.Unmarshal(params, &env); err != nil || !core.IsJSONObject(env.Item) {
		return
	}
	var item codexItemRecord
	if err := json.Unmarshal(env.Item, &item); err != nil {
		return
	}
	itemType, _ := core.ExtractStrictJSONString(item.Type)
	if itemType == "agentMessage" || itemType == "userMessage" || itemType == "reasoning" {
		return
	}
	id, _ := core.ExtractStrictJSONString(item.ID)
	callID := core.FirstNonEmpty(id, itemType)
	h.mu.Lock()
	h.deltaPhase.MarkToolPhase()
	h.mu.Unlock()
	core.EmitEvent(h.req, sse.EventToolStarted, core.ToolStartedEventPayload{
		CallID:       callID,
		Name:         itemType,
		DisplayTitle: itemType,
		Arguments:    core.RedactRawJSON(h.redactor, env.Item),
	})
	h.recorder.RecordToolStarted(callID, itemType, env.Item)
}

func (h *codexHandle) handleItemCompleted(params json.RawMessage) {
	var env codexItemNotificationParams
	if err := json.Unmarshal(params, &env); err != nil || !core.IsJSONObject(env.Item) {
		return
	}
	var item codexItemRecord
	if err := json.Unmarshal(env.Item, &item); err != nil {
		return
	}
	itemType, _ := core.ExtractStrictJSONString(item.Type)
	if itemType == "agentMessage" {
		if text, ok := core.ExtractStrictJSONString(item.Text); ok && text != "" {
			h.mu.Lock()
			empty := len(h.textChunks) == 0
			var itemIdx int
			if empty {
				h.textChunks = append(h.textChunks, text)
				itemIdx = h.deltaPhase.CurrentItemIndex()
			}
			h.mu.Unlock()
			if empty {
				core.EmitEvent(h.req, sse.EventTextDelta, core.DeltaEventPayload{Delta: text, ItemIndex: itemIdx})
				h.recorder.RecordText(text)
			}
		}
		return
	}
	if itemType == "userMessage" || itemType == "reasoning" {
		return
	}
	id, _ := core.ExtractStrictJSONString(item.ID)
	callID := core.FirstNonEmpty(id, itemType)
	outcome := "ok"
	if status, _ := core.ExtractStrictJSONString(item.Status); status == "failed" || status == "declined" {
		outcome = "failed"
	}
	h.mu.Lock()
	h.deltaPhase.MarkToolPhase()
	h.mu.Unlock()
	core.EmitEvent(h.req, sse.EventToolFinished, core.ToolFinishedEventPayload{
		CallID:  callID,
		Name:    itemType,
		Outcome: outcome,
		Output:  core.RedactRawJSON(h.redactor, item.AggregatedOutput),
	})
	h.recorder.RecordToolFinished(callID, itemType, outcome, item.AggregatedOutput)
}

func (h *codexHandle) handleTokenUsage(params json.RawMessage) {
	if !core.IsJSONObject(params) {
		return
	}
	var root codexTokenUsageParams
	if err := json.Unmarshal(params, &root); err != nil {
		return
	}
	usage := root
	if core.IsJSONObject(root.TokenUsage) {
		var nested codexTokenUsageParams
		if err := json.Unmarshal(root.TokenUsage, &nested); err == nil {
			usage = nested
		}
	}
	total := usage
	if core.IsJSONObject(usage.Total) {
		var nestedTotal codexTokenUsageParams
		if err := json.Unmarshal(usage.Total, &nestedTotal); err == nil {
			total = nestedTotal
		}
	}
	inp := core.ParsePositiveJSONInt64(total.InputTokens, total.InputTokensSnake)
	out := core.ParsePositiveJSONInt64(total.OutputTokens, total.OutputTokensSnake)
	cr := core.ParsePositiveJSONInt64(total.CachedInputTokens, total.CacheReadTokens)
	win := core.ParsePositiveJSONInt64(usage.ModelContextWindow, usage.ContextWindow)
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
	core.EmitEvent(h.req, sse.EventContextUpdated, core.ContextUpdatedEventPayload{
		Tokens:     inp + out,
		PrevTokens: &prev,
		Window:     win,
	})
}

func (h *codexHandle) handleTurnCompleted(params json.RawMessage) {
	if core.IsJSONObject(params) {
		var env codexTurnCompletedParams
		if err := json.Unmarshal(params, &env); err == nil && core.IsJSONObject(env.Turn) {
			var turn codexTurnStatusPayload
			if err := json.Unmarshal(env.Turn, &turn); err == nil {
				if status, _ := core.ExtractStrictJSONString(turn.Status); status == "failed" {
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

// ClassifyError maps Codex CLI/app-server error text into a canonical
// *errno.Error with structured Diagnosis metadata.
func ClassifyError(text string) *errno.Error {
	lower := strings.ToLower(text)
	authMarkers := []string{
		"401", "unauthorized", "invalid api key", "incorrect api key",
		"authentication required", "not logged in", "codex login", "expired token",
	}
	for _, m := range authMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessAuthRequired.
				WithMessage("Codex authentication required; sign in via 'codex login' or check API key.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "codex_auth_required",
					Provider: "codex",
				})
		}
	}
	quotaMarkers := []string{"429", "rate limit", "too many requests", "quota exceeded", "insufficient_quota"}
	for _, m := range quotaMarkers {
		if strings.Contains(lower, m) {
			return errno.UpstreamRateLimited.
				WithMessage("Codex rate limit or quota exceeded.").
				WithDetails(map[string]string{"provider": "codex"}).
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "codex_rate_limited",
					Provider: "codex",
				})
		}
	}
	policyMarkers := []string{
		"terms of service", "policy violation", "usage policy",
		"content policy", "safety system", "account suspended", "account deactivated",
	}
	for _, m := range policyMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessPolicyViolation.
				WithMessage("Codex request was blocked by provider terms of service or safety policy.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryPolicy,
					Stage:    errno.StageHarnessExec,
					Reason:   "codex_policy_violation",
					Provider: "codex",
				})
		}
	}
	overflowMarkers := []string{
		"context_length_exceeded", "context length", "maximum context",
		"context window", "too many tokens", "prompt is too long",
	}
	for _, m := range overflowMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessContextOverflow.
				WithMessage("Codex conversation context exceeds the model window.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryValidation,
					Stage:    errno.StageHarnessExec,
					Reason:   "codex_context_overflow",
					Provider: "codex",
				})
		}
	}
	msg := strings.TrimSpace(text)
	if msg == "" {
		msg = "Codex turn failed."
	}
	return errno.HarnessExecutionError.
		WithMessage(msg).
		WithDiag(errno.Diagnosis{
			Category: errno.CategoryUpstream,
			Stage:    errno.StageHarnessExec,
			Reason:   "codex_turn_failed",
			Provider: "codex",
		})
}

func (h *codexHandle) handleTurnError(raw json.RawMessage) {
	var payload codexTurnStatusPayload
	if core.IsJSONObject(raw) {
		_ = json.Unmarshal(raw, &payload)
	}
	nestedErrMsg := ""
	if core.IsJSONObject(payload.Error) {
		var errObj codexErrorMessageEnvelope
		if err := json.Unmarshal(payload.Error, &errObj); err == nil {
			nestedErrMsg, _ = core.ExtractStrictJSONString(errObj.Message)
		}
	}
	topMsg, _ := core.ExtractStrictJSONString(payload.Message)
	msg := h.redactor.RedactText(core.FirstNonEmpty(nestedErrMsg, topMsg, "Codex turn failed"))
	classified := ClassifyError(msg)
	h.mu.Lock()
	h.terminalErr = classified
	h.mu.Unlock()
	core.EmitErrorEvent(h.req, classified)
	h.turnOnce.Do(func() { close(h.turnDone) })
}
