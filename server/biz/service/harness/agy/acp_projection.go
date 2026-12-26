package agy

import (
	"encoding/json"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// acpProjectionTarget adapts active turn handles (agyHandle) and idle reactive
// routes (agyIdleSessionRoute) to the single shared ACP session/update
// translation routine without duplicating event-mapping logic.
type acpProjectionTarget struct {
	redactor *eventbus.SecretRedactor
	emit     func(evType sse.EventType, payload any)
	// onDelta records a non-empty text or thinking chunk under the caller's
	// synchronization policy, returning the monotonic item_index and whether
	// an SSE delta frame should be emitted.
	onDelta func(isThinking bool, text string) (itemIdx int, ok bool)
	// onToolStart records a tool_call start event under the caller's
	// synchronization policy and reports whether to emit EventToolStarted.
	onToolStart func(upd ACPUpdate) bool
	// onToolFinish records a completed/failed tool_call_update under the
	// caller's synchronization policy, returning the resolved tool name and
	// whether to emit EventToolFinished.
	onToolFinish func(upd ACPUpdate, outcome string) (toolName string, ok bool)
}

func projectACPUpdate(upd ACPUpdate, dst acpProjectionTarget) {
	switch upd.Kind {
	case "agent_message_chunk", "text_delta", "agent_thought_chunk", "thinking_delta":
		if upd.Text == "" {
			return
		}
		isThinking := upd.Kind == "agent_thought_chunk" || upd.Kind == "thinking_delta"
		itemIdx, ok := dst.onDelta(isThinking, upd.Text)
		if !ok {
			return
		}
		evType := sse.EventTextDelta
		if isThinking {
			evType = sse.EventThinkingDelta
		}
		dst.emit(evType, core.DeltaEventPayload{Delta: upd.Text, ItemIndex: itemIdx})

	case "tool_call":
		if !dst.onToolStart(upd) {
			return
		}
		dst.emit(sse.EventToolStarted, core.ToolStartedEventPayload{
			CallID:       upd.ToolID,
			Name:         upd.ToolName,
			DisplayTitle: upd.ToolName,
			Arguments:    core.RedactRawJSON(dst.redactor, upd.RawInput),
		})

	case "tool_call_update":
		if upd.Status != "completed" && upd.Status != "failed" && upd.Status != "error" {
			return
		}
		outcome := "ok"
		if upd.Status != "completed" {
			outcome = "failed"
		}
		toolName, ok := dst.onToolFinish(upd, outcome)
		if !ok {
			return
		}
		dst.emit(sse.EventToolFinished, core.ToolFinishedEventPayload{
			CallID:  upd.ToolID,
			Name:    toolName,
			Outcome: outcome,
			Output:  core.RedactRawJSON(dst.redactor, upd.RawOutput),
		})
	}
}

func parseACPPermissionCall(
	rawParams json.RawMessage,
	fallbackReqID string,
) (reqID, toolName string, rawArgs json.RawMessage, options []acpPermissionOption) {
	var params acpPermissionRequestParams
	if core.IsJSONObject(rawParams) {
		_ = json.Unmarshal(rawParams, &params)
	}
	var toolCall acpPermissionToolCall
	if core.IsJSONObject(params.ToolCall) {
		_ = json.Unmarshal(params.ToolCall, &toolCall)
	}
	tcID, _ := core.ExtractStrictJSONString(toolCall.ToolCallID)
	reqIDRaw, _ := core.ExtractStrictJSONString(params.RequestID)
	reqID = core.FirstNonEmpty(tcID, reqIDRaw, fallbackReqID)

	name, _ := core.ExtractStrictJSONString(toolCall.Name)
	title, _ := core.ExtractStrictJSONString(toolCall.Title)
	kind, _ := core.ExtractStrictJSONString(toolCall.Kind)
	toolName = core.FirstNonEmpty(name, title, kind, "tool")
	rawArgs = core.NormalizeJSONObjectRaw(toolCall.RawInput)
	return reqID, toolName, rawArgs, params.Options
}
