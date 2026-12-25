package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// OpenTelemetry attribute keys following Langfuse OTel property mapping and
// GenAI semantic conventions.
const (
	AttrLangfuseSessionID           = "langfuse.session.id"
	AttrLangfuseUserID              = "langfuse.user.id"
	AttrLangfuseObservationType     = "langfuse.observation.type"
	AttrLangfuseObservationInput    = "langfuse.observation.input"
	AttrLangfuseObservationOutput   = "langfuse.observation.output"
	AttrLangfuseCompletionStartTime = "langfuse.observation.completion_start_time"
	AttrLangfuseUsageDetails        = "langfuse.observation.usage_details"
	AttrLangfuseCostDetails         = "langfuse.observation.cost_details"
	AttrLangfuseMetaRunID           = "langfuse.observation.metadata.ello_run_id"
	AttrLangfuseMetaBotID           = "langfuse.observation.metadata.ello_bot_id"
	AttrLangfuseMetaBotName         = "langfuse.observation.metadata.ello_bot_name"
	AttrLangfuseMetaHarness         = "langfuse.observation.metadata.ello_harness"

	AttrGenAIRequestModel      = "gen_ai.request.model"
	AttrGenAIUsageInputTokens  = "gen_ai.usage.input_tokens"
	AttrGenAIUsageOutputTokens = "gen_ai.usage.output_tokens"
	AttrGenAIToolName          = "gen_ai.tool.name"
	AttrGenAIToolCallID        = "gen_ai.tool.call.id"
	AttrGenAIToolCallArguments = "gen_ai.tool.call.arguments"
	AttrGenAIToolCallResult    = "gen_ai.tool.call.result"
)

const maxToolErrorDescBytes = 512

// CommonLangfuseAttrs builds the attribution attributes propagated to every
// parent and child observation span (session ID, user/bot ID, observation type).
func CommonLangfuseAttrs(sessionID, botID, observationType string) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 3)
	if sid := strings.TrimSpace(sessionID); sid != "" {
		attrs = append(attrs, attribute.String(AttrLangfuseSessionID, sid))
	}
	if bid := strings.TrimSpace(botID); bid != "" {
		attrs = append(attrs, attribute.String(AttrLangfuseUserID, bid))
	}
	if ot := strings.TrimSpace(observationType); ot != "" {
		attrs = append(attrs, attribute.String(AttrLangfuseObservationType, ot))
	}
	return attrs
}

// MarshalUsageDetailsJSON encodes non-nil token counts into the JSON object
// expected by Langfuse's `langfuse.observation.usage_details` attribute.
func MarshalUsageDetailsJSON(u *scheduler.RunUsage) string {
	if u == nil {
		return ""
	}
	details := make(map[string]int64, 5)
	details["input"] = max(int64(0), u.InputTokens)
	details["output"] = max(int64(0), u.OutputTokens)
	if u.CacheReadTokens > 0 {
		details["cache_read"] = u.CacheReadTokens
	}
	if u.CacheWriteTokens > 0 {
		details["cache_write"] = u.CacheWriteTokens
	}
	if u.ReasoningTokens > 0 {
		details["reasoning"] = u.ReasoningTokens
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return ""
	}
	return string(raw)
}

// MarshalCostDetailsJSON encodes a positive USD cost estimate into the JSON
// object expected by Langfuse's `langfuse.observation.cost_details` attribute.
func MarshalCostDetailsJSON(totalUSD float64) string {
	if totalUSD <= 0 {
		return ""
	}
	raw, err := json.Marshal(struct {
		Total float64 `json:"total"`
	}{Total: totalUSD})
	if err != nil {
		return ""
	}
	return string(raw)
}

type activeToolSpan struct {
	span trace.Span
	name string
}

// OTelEventSink decorates a core.EventSink to uniformly emit OpenTelemetry
// TTFT timestamps and child tool spans (`ello.tool.<name>`) across all four
// harness adapters (Claude, Codex, AGY, and Native).
//
// Concurrency & lifecycle invariants:
//   - inner.Emit is always invoked outside mu so downstream EventBus hooks can
//     never deadlock against span tracking.
//   - activeTools is guarded by mu; every created tool span is ended at most
//     once either on matching `tool.finished` or via CloseOpenTools when the
//     run terminates.
//   - Late `tool.started` events arriving after CloseOpenTools immediately end
//     any newly created span rather than leaking it.
type OTelEventSink struct {
	inner     EventSink
	parentSC  trace.SpanContext
	runSpan   trace.Span
	sessionID string
	botID     string
	policy    tracer.ContentPolicy
	clock     func() time.Time

	mu           sync.Mutex
	closed       bool
	ttftRecorded bool
	anonSeq      int
	activeTools  map[string]activeToolSpan
}

// NewOTelEventSink wraps inner with OpenTelemetry run/tool observation
// tracking parented to runSpanCtx. Passing a nil inner sink is safe and still
// records TTFT and tool child spans.
func NewOTelEventSink(
	runSpanCtx context.Context,
	inner EventSink,
	runSpan trace.Span,
	sessionID, botID string,
	policy tracer.ContentPolicy,
) *OTelEventSink {
	if policy == "" {
		policy = tracer.CurrentContentPolicy()
	}
	return &OTelEventSink{
		inner:       inner,
		parentSC:    trace.SpanContextFromContext(runSpanCtx),
		runSpan:     runSpan,
		sessionID:   strings.TrimSpace(sessionID),
		botID:       strings.TrimSpace(botID),
		policy:      policy,
		clock:       func() time.Time { return time.Now().UTC() },
		activeTools: make(map[string]activeToolSpan, 4),
	}
}

// Emit forwards the event to the wrapped EventSink and records OTel TTFT or
// child tool span transitions when tracing is active.
func (s *OTelEventSink) Emit(
	sessionID string,
	eventType sse.EventType,
	harnessID sse.HarnessID,
	runID *string,
	payload any,
) {
	if s == nil {
		return
	}
	if s.inner != nil {
		s.inner.Emit(sessionID, eventType, harnessID, runID, payload)
	}
	if s.runSpan == nil || !s.runSpan.IsRecording() || !s.parentSC.IsValid() {
		return
	}
	switch eventType {
	case sse.EventTextDelta:
		s.onTextDelta(payload)
	case sse.EventToolStarted:
		s.onToolStarted(payload)
	case sse.EventToolFinished:
		s.onToolFinished(payload)
	}
}

// CloseOpenTools ends every active tool span that did not receive a matching
// `tool.finished` event before the parent run ended. Safe to call multiple times.
func (s *OTelEventSink) CloseOpenTools(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	if len(s.activeTools) == 0 {
		s.mu.Unlock()
		return
	}
	dangling := make([]activeToolSpan, 0, len(s.activeTools))
	for k, entry := range s.activeTools {
		dangling = append(dangling, entry)
		delete(s.activeTools, k)
	}
	s.mu.Unlock()

	desc := strings.TrimSpace(reason)
	if desc == "" {
		desc = "tool span closed when run ended"
	}
	safeDesc := tracer.RedactSpanText(desc, maxToolErrorDescBytes)
	for _, entry := range dangling {
		if entry.span == nil {
			continue
		}
		entry.span.SetStatus(codes.Error, safeDesc)
		entry.span.End()
	}
}

func (s *OTelEventSink) onTextDelta(payload any) {
	if extractDeltaText(payload) == "" {
		return
	}
	s.mu.Lock()
	if s.closed || s.ttftRecorded {
		s.mu.Unlock()
		return
	}
	s.ttftRecorded = true
	ts := s.clock().UTC().Format(time.RFC3339Nano)
	s.mu.Unlock()

	if s.policy != tracer.ContentPolicyNone {
		s.runSpan.SetAttributes(attribute.String(AttrLangfuseCompletionStartTime, ts))
	}
}

func (s *OTelEventSink) onToolStarted(payload any) {
	callID, toolName, rawArgs := extractToolStartedFields(payload)
	if toolName == "" {
		toolName = "unknown"
	}
	attrs := CommonLangfuseAttrs(s.sessionID, s.botID, "tool")
	if s.policy != tracer.ContentPolicyNone {
		attrs = append(attrs, attribute.String(AttrGenAIToolName, toolName))
		if callID != "" {
			attrs = append(attrs, attribute.String(AttrGenAIToolCallID, callID))
		}
	}
	if s.policy == tracer.ContentPolicyFull && len(rawArgs) > 0 {
		if scrubbed := tracer.RedactToolArguments(string(rawArgs)); scrubbed != "" {
			attrs = append(attrs,
				attribute.String(AttrGenAIToolCallArguments, scrubbed),
				attribute.String(AttrLangfuseObservationInput, scrubbed),
			)
		}
	}
	parentCtx := trace.ContextWithSpanContext(context.Background(), s.parentSC)
	_, toolSpan := tracer.StartSpan(parentCtx, "ello.tool."+toolName, attrs...)

	var replaced trace.Span
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		toolSpan.SetStatus(codes.Error, "tool started after run closed")
		toolSpan.End()
		return
	}
	key := callID
	if key == "" {
		s.anonSeq++
		key = fmt.Sprintf("__anon_%d", s.anonSeq)
	}
	if prev, exists := s.activeTools[key]; exists {
		replaced = prev.span
	}
	s.activeTools[key] = activeToolSpan{span: toolSpan, name: toolName}
	s.mu.Unlock()

	if replaced != nil {
		replaced.SetStatus(codes.Error, "superseded by duplicate tool call id")
		replaced.End()
	}
}

func (s *OTelEventSink) onToolFinished(payload any) {
	callID, toolName, outcome, rawOutput := extractToolFinishedFields(payload)

	var (
		entry activeToolSpan
		found bool
	)
	s.mu.Lock()
	if callID != "" {
		entry, found = s.activeTools[callID]
		if found {
			delete(s.activeTools, callID)
		}
	} else {
		for k, cand := range s.activeTools {
			if strings.HasPrefix(k, "__anon_") && (toolName == "" || cand.name == toolName) {
				entry = cand
				found = true
				delete(s.activeTools, k)
				break
			}
		}
	}
	s.mu.Unlock()

	if !found || entry.span == nil {
		return
	}
	effToolName := toolName
	if effToolName == "" {
		effToolName = entry.name
	}
	if isToolFailureOutcome(outcome) {
		summary := buildToolErrorSummary(outcome, rawOutput)
		entry.span.SetStatus(codes.Error, tracer.RedactSpanText(summary, maxToolErrorDescBytes))
	}
	if s.policy == tracer.ContentPolicyFull && len(rawOutput) > 0 {
		if scrubbed := tracer.RedactToolResult(effToolName, rawOutput); scrubbed != "" {
			entry.span.SetAttributes(
				attribute.String(AttrGenAIToolCallResult, scrubbed),
				attribute.String(AttrLangfuseObservationOutput, scrubbed),
			)
		}
	}
	entry.span.End()
}

func extractDeltaText(payload any) string {
	switch p := payload.(type) {
	case DeltaEventPayload:
		return p.Delta
	case *DeltaEventPayload:
		if p != nil {
			return p.Delta
		}
		return ""
	case json.RawMessage:
		var parsed struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(p, &parsed) == nil {
			return parsed.Delta
		}
		return ""
	default:
		raw, err := json.Marshal(payload)
		if err != nil {
			return ""
		}
		var parsed struct {
			Delta string `json:"delta"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			return parsed.Delta
		}
		return ""
	}
}

func extractToolStartedFields(payload any) (callID, name string, args json.RawMessage) {
	switch p := payload.(type) {
	case ToolStartedEventPayload:
		return strings.TrimSpace(p.CallID), strings.TrimSpace(p.Name), p.Arguments
	case *ToolStartedEventPayload:
		if p != nil {
			return strings.TrimSpace(p.CallID), strings.TrimSpace(p.Name), p.Arguments
		}
		return "", "", nil
	default:
		raw, ok := toRawJSONBytes(payload)
		if !ok {
			return "", "", nil
		}
		var parsed struct {
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(raw, &parsed) != nil {
			return "", "", nil
		}
		return strings.TrimSpace(parsed.CallID), strings.TrimSpace(parsed.Name), parsed.Arguments
	}
}

func extractToolFinishedFields(payload any) (callID, name, outcome string, output json.RawMessage) {
	switch p := payload.(type) {
	case ToolFinishedEventPayload:
		return strings.TrimSpace(p.CallID), strings.TrimSpace(p.Name), strings.TrimSpace(p.Outcome), p.Output
	case *ToolFinishedEventPayload:
		if p != nil {
			return strings.TrimSpace(p.CallID), strings.TrimSpace(p.Name), strings.TrimSpace(p.Outcome), p.Output
		}
		return "", "", "", nil
	default:
		raw, ok := toRawJSONBytes(payload)
		if !ok {
			return "", "", "", nil
		}
		var parsed struct {
			CallID  string          `json:"call_id"`
			Name    string          `json:"name"`
			Outcome string          `json:"outcome"`
			Output  json.RawMessage `json:"output"`
		}
		if json.Unmarshal(raw, &parsed) != nil {
			return "", "", "", nil
		}
		return strings.TrimSpace(parsed.CallID), strings.TrimSpace(parsed.Name), strings.TrimSpace(parsed.Outcome), parsed.Output
	}
}

func toRawJSONBytes(payload any) ([]byte, bool) {
	switch v := payload.(type) {
	case json.RawMessage:
		return v, len(v) > 0
	case []byte:
		return v, len(v) > 0
	default:
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, false
		}
		return raw, len(raw) > 0
	}
}

func isToolFailureOutcome(outcome string) bool {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "", "ok", "success", "completed", "succeeded":
		return false
	default:
		return true
	}
}

func buildToolErrorSummary(outcome string, rawOutput json.RawMessage) string {
	trimmedOut := strings.TrimSpace(string(rawOutput))
	if trimmedOut != "" && trimmedOut != "null" && trimmedOut != `""` {
		var strOut string
		if json.Unmarshal(rawOutput, &strOut) == nil && strings.TrimSpace(strOut) != "" {
			return fmt.Sprintf("tool %s: %s", outcome, strings.TrimSpace(strOut))
		}
		return fmt.Sprintf("tool %s: %s", outcome, trimmedOut)
	}
	return fmt.Sprintf("tool finished with outcome %q", outcome)
}
