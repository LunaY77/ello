// Package sse implements the single-session multiplexed Server-Sent Events bus,
// typed session event schemas, JSON-safe secret redaction, 512-frame ring
// replay, Last-Event-ID resync detection, and 15-second keep-alive heartbeats.
package sse

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// HarnessID identifies one of the four canonical Ello execution harnesses.
type HarnessID string

// Canonical HarnessID values aligned across Session, Run, Usage, Harness, and SSE.
const (
	HarnessNative HarnessID = "native"
	HarnessClaude HarnessID = "claude"
	HarnessCodex  HarnessID = "codex"
	HarnessAgy    HarnessID = "agy"
)

// CanonicalHarnessOrder defines deterministic display and aggregation ordering.
var CanonicalHarnessOrder = []HarnessID{
	HarnessNative,
	HarnessClaude,
	HarnessCodex,
	HarnessAgy,
}

// NormalizeHarnessID returns a valid HarnessID, defaulting to HarnessNative.
func NormalizeHarnessID(raw string) HarnessID {
	switch HarnessID(raw) {
	case HarnessNative, HarnessClaude, HarnessCodex, HarnessAgy:
		return HarnessID(raw)
	default:
		return HarnessNative
	}
}

// IsValidHarnessID reports whether raw is one of the four canonical harnesses.
func IsValidHarnessID(raw string) bool {
	switch HarnessID(raw) {
	case HarnessNative, HarnessClaude, HarnessCodex, HarnessAgy:
		return true
	default:
		return false
	}
}

// ContextBreakdown stores the 7-row exact/estimated context window breakdown
// shared by session hydration and context.updated SSE payloads.
type ContextBreakdown struct {
	Precision         string `json:"precision"`
	SystemPrompt      int64  `json:"system_prompt"`
	SystemTools       int64  `json:"system_tools"`
	Skills            int64  `json:"skills"`
	MemoryFiles       int64  `json:"memory_files"`
	Messages          int64  `json:"messages"`
	AutocompactBuffer int64  `json:"autocompact_buffer"`
	FreeSpace         int64  `json:"free_space"`
}

// EventType enumerates all canonical single-session SSE event types.
type EventType string

// Canonical single-session SSE event types emitted on the session event stream.
const (
	EventRunState               EventType = "run.state"
	EventTextDelta              EventType = "text.delta"
	EventThinkingDelta          EventType = "thinking.delta"
	EventToolStarted            EventType = "tool.started"
	EventToolDelta              EventType = "tool.delta"
	EventToolFinished           EventType = "tool.finished"
	EventApprovalRequested      EventType = "approval.requested"
	EventApprovalResolved       EventType = "approval.resolved"
	EventContextUpdated         EventType = "context.updated"
	EventSubagentStarted        EventType = "subagent.started"
	EventSubagentProgress       EventType = "subagent.progress"
	EventSubagentCompleted      EventType = "subagent.completed"
	EventQueueUpdated           EventType = "queue.updated"
	EventBrowserAgentCursor     EventType = "browser.agent_cursor"
	EventBrowserHandoffRequired EventType = "browser.handoff_required"
	EventWorkbenchCommand       EventType = "workbench.command"
	EventSuggestionGenerated    EventType = "suggestion.generated"
	EventSystemNotice           EventType = "system.notice"
	EventError                  EventType = "error"
	EventResyncRequired         EventType = "resync_required"
)

// ResyncReason explains why a session SSE stream requires client resync.
type ResyncReason string

// Supported resync_required reasons emitted on cursor mismatch or slow-consumer eviction.
const (
	ResyncCursorEvicted ResyncReason = "cursor_evicted"
	ResyncCursorAhead   ResyncReason = "cursor_ahead"
	ResyncInvalidCursor ResyncReason = "invalid_cursor"
	ResyncSlowConsumer  ResyncReason = "slow_consumer"
)

// Default session SSE bus capacities and wire frames.
const (
	DefaultSessionReplayCapacity = 512
	DefaultMaxTrackedSessions    = 1024
	DefaultSubscriberQueueSize   = 256
	// SSEConnectedFrame is emitted immediately after subscribing to flush HTTP
	// response headers before waiting for backlog or periodic keep-alive heartbeats.
	SSEConnectedFrame  = ": connected\n\n"
	SSEHeartbeatFrame  = ": ping\n\n"
	maxRedactJSONDepth = 32
)

// ErrSessionBusClosed indicates an operation against a closed EventBus.
var ErrSessionBusClosed = errors.New("session event bus is closed")

var validHandoffReasons = map[string]struct{}{
	"passkey":    {},
	"captcha":    {},
	"login":      {},
	"payment":    {},
	"permission": {},
	"other":      {},
}

var validSessionEventTypes = map[EventType]struct{}{
	EventRunState:               {},
	EventTextDelta:              {},
	EventThinkingDelta:          {},
	EventToolStarted:            {},
	EventToolDelta:              {},
	EventToolFinished:           {},
	EventApprovalRequested:      {},
	EventApprovalResolved:       {},
	EventContextUpdated:         {},
	EventSubagentStarted:        {},
	EventSubagentProgress:       {},
	EventSubagentCompleted:      {},
	EventQueueUpdated:           {},
	EventBrowserAgentCursor:     {},
	EventBrowserHandoffRequired: {},
	EventWorkbenchCommand:       {},
	EventSuggestionGenerated:    {},
	EventSystemNotice:           {},
	EventError:                  {},
}

// StreamEvent is the strongly-typed envelope emitted on the single-session SSE
// channel. Payload is always a canonical, valid JSON object (`{...}`).
// Events produced by EventBus.Publish carry pre-encoded wireData already
// scrubbed at publish time so fan-out across N subscribers performs zero
// per-subscriber JSON re-encoding or duplicate redaction.
type StreamEvent struct {
	Seq       int64           `json:"seq"`
	Event     EventType       `json:"event"`
	SessionID string          `json:"session_id"`
	Harness   HarnessID       `json:"harness"`
	RunID     *string         `json:"run_id"`
	Payload   json.RawMessage `json:"payload"`
	At        string          `json:"at"`

	wireData []byte
	redacted bool
}

// WireFrame represents a structured SSE frame ready to be written directly via
// Hertz pkg/protocol/sse.Writer without intermediate string assembly/splitting.
// When Comment is non-empty, callers write a comment frame (e.g. "connected" or
// "ping"); otherwise callers write an event frame with ID, Event, and Data.
type WireFrame struct {
	Comment string
	ID      string
	Event   string
	Data    []byte
}

// FormatWire renders f into standard text/event-stream wire framing.
func (f WireFrame) FormatWire() string {
	if f.Comment != "" {
		return ": " + f.Comment + "\n\n"
	}
	if f.ID != "" {
		return fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", f.ID, f.Event, f.Data)
	}
	return fmt.Sprintf("event: %s\ndata: %s\n\n", f.Event, f.Data)
}

// ResyncEvent is emitted when a Last-Event-ID cursor is invalid, ahead, or evicted.
type ResyncEvent struct {
	Event              EventType    `json:"event"`
	SessionID          string       `json:"session_id"`
	Reason             ResyncReason `json:"reason"`
	RequestedSeq       *int64       `json:"requested_seq"`
	OldestAvailableSeq *int64       `json:"oldest_available_seq"`
	LatestSeq          int64        `json:"latest_seq"`
	At                 string       `json:"at"`
}

// StreamItem holds either a normal StreamEvent or a ResyncEvent.
type StreamItem struct {
	Event  *StreamEvent
	Resync *ResyncEvent
}

// RunStateEventPayload is the typed SSE payload for run.state events.
type RunStateEventPayload struct {
	Status string `json:"status"`
}

// QueueUpdatedEventPayload is the typed SSE payload for queue.updated events.
type QueueUpdatedEventPayload struct {
	QueueItemID  string `json:"queue_item_id"`
	Status       string `json:"status"`
	DeliveryMode string `json:"delivery_mode"`
	Position     int64  `json:"position"`
}

// ContextUpdatedEventPayload is the typed SSE payload for context.updated events.
// It carries both canonical tokens/window fields and context_tokens/context_window
// aliases alongside the structured breakdown so clients can refresh the context
// indicator immediately without reloading the session.
type ContextUpdatedEventPayload struct {
	Tokens        int64             `json:"tokens"`
	PrevTokens    *int64            `json:"prev_tokens,omitempty"`
	Window        int64             `json:"window"`
	ContextTokens int64             `json:"context_tokens"`
	ContextWindow int64             `json:"context_window"`
	Breakdown     *ContextBreakdown `json:"breakdown,omitempty"`
	Kind          string            `json:"kind,omitempty"`
	Trigger       string            `json:"trigger,omitempty"`
	TokensBefore  int64             `json:"tokens_before,omitempty"`
	TokensAfter   int64             `json:"tokens_after,omitempty"`
	Pruned        int               `json:"pruned,omitempty"`
}

// ErrorEventPayload is the flat RFC 9457 error payload emitted on Session SSE
// event: error frames, sharing the exact same schema as HTTP error responses.
type ErrorEventPayload = errno.ProblemDetail

// BotOfferNoticeEventPayload is the typed SSE payload for bot.create_offer notices.
type BotOfferNoticeEventPayload struct {
	Code    string `json:"code"`
	OfferID string `json:"offer_id"`
	NodeID  string `json:"node_id"`
	Seq     int64  `json:"seq"`
}

// BotOfferResolvedEventPayload is the typed SSE payload for bot.create_offer.resolved notices.
type BotOfferResolvedEventPayload struct {
	Code         string  `json:"code"`
	OfferID      string  `json:"offer_id"`
	Status       string  `json:"status"`
	CreatedBotID *string `json:"created_bot_id"`
	NodeID       string  `json:"node_id"`
	Seq          int64   `json:"seq"`
}

// Validate checks StreamEvent invariants, including JSON object payload
// structure and the browser_tab_id contract.
func (e *StreamEvent) Validate() error {
	if e == nil {
		return errno.ValidationError.WithMessage("session stream event must not be nil")
	}
	if strings.TrimSpace(e.SessionID) == "" {
		return errno.ValidationError.WithMessage("session_id must not be empty")
	}
	if _, ok := validSessionEventTypes[e.Event]; !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("unsupported session event type %q", e.Event))
	}
	if !IsValidHarnessID(string(e.Harness)) {
		return errno.ValidationError.WithMessage(fmt.Sprintf("unsupported harness %q", e.Harness))
	}
	return validateBrowserEventPayload(e.Event, e.Payload)
}

func validateBrowserEventPayload(ev EventType, payload json.RawMessage) error {
	if ev != EventBrowserAgentCursor && ev != EventBrowserHandoffRequired {
		return nil
	}
	fields, ok := decodeJSONObjectFields(payload)
	if !ok {
		return errno.ValidationError.WithMessage(fmt.Sprintf("%s payload requires non-empty browser_tab_id", ev))
	}
	for k := range fields {
		if strings.EqualFold(k, "browser_page_id") {
			return errno.ValidationError.WithMessage("use 'browser_tab_id' instead of forbidden 'browser_page_id'")
		}
		if k != "browser_tab_id" && strings.EqualFold(k, "browser_tab_id") {
			return errno.ValidationError.WithMessage("browser_tab_id key must use exact lowercase spelling")
		}
		if ev == EventBrowserHandoffRequired && k != "reason" && strings.EqualFold(k, "reason") {
			return errno.ValidationError.WithMessage("reason key must use exact lowercase spelling")
		}
	}
	tabID, ok := ExtractStrictJSONString(fields["browser_tab_id"])
	if !ok || strings.TrimSpace(tabID) == "" {
		return errno.ValidationError.WithMessage(fmt.Sprintf("%s payload requires non-empty browser_tab_id", ev))
	}
	if ev == EventBrowserHandoffRequired {
		reason, hasReason := ExtractStrictJSONString(fields["reason"])
		if !hasReason {
			return errno.ValidationError.WithMessage("invalid browser handoff reason \"\"")
		}
		if _, allowed := validHandoffReasons[reason]; !allowed {
			return errno.ValidationError.WithMessage(fmt.Sprintf("invalid browser handoff reason %q", reason))
		}
	}
	return nil
}

// NormalizeEventPayload encodes payload once using SetEscapeHTML(false) and
// guarantees a non-empty valid JSON object (`{}` fallback for nil/empty/null).
func NormalizeEventPayload(payload any) (json.RawMessage, error) {
	if payload == nil {
		return json.RawMessage(`{}`), nil
	}
	if raw, ok := payload.(json.RawMessage); ok {
		return normalizeRawObject(raw)
	}
	encoded, err := MarshalCanonicalJSONBytes(payload)
	if err != nil {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("encode session event payload: %v", err))
	}
	return normalizeRawObject(encoded)
}

func normalizeRawObject(raw []byte) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, errno.ValidationError.WithMessage("session event payload must be a valid JSON object")
	}
	cp := make([]byte, len(trimmed))
	copy(cp, trimmed)
	return json.RawMessage(cp), nil
}

// RedactEventPayload applies SecretRedactor recursively to JSON string values
// and object keys while re-encoding every modified string with canonical JSON
// escaping so serialized SSE payloads remain guaranteed valid JSON.
func RedactEventPayload(redactor *eventbus.SecretRedactor, payload json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`)
	}
	if redactor == nil {
		cp := make([]byte, len(trimmed))
		copy(cp, trimmed)
		return json.RawMessage(cp)
	}
	return redactJSONValue(redactor, trimmed, false, 0)
}

func redactJSONValue(r *eventbus.SecretRedactor, raw json.RawMessage, sensitive bool, depth int) json.RawMessage {
	if depth > maxRedactJSONDepth {
		if encoded, err := MarshalCanonicalJSONBytes(r.Replacement()); err == nil {
			return encoded
		}
		return json.RawMessage(`"[REDACTED]"`)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`null`)
	}
	switch trimmed[0] {
	case '"':
		return redactJSONStringToken(r, trimmed, sensitive)
	case '{':
		return redactJSONObjectToken(r, trimmed, depth)
	case '[':
		return redactJSONArrayToken(r, trimmed, sensitive, depth)
	default:
		cp := make([]byte, len(trimmed))
		copy(cp, trimmed)
		return json.RawMessage(cp)
	}
}

func redactJSONStringToken(r *eventbus.SecretRedactor, trimmed json.RawMessage, sensitive bool) json.RawMessage {
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return trimmed
	}
	var cleaned string
	if sensitive {
		if s != "" {
			cleaned = r.Replacement()
		}
	} else {
		cleaned = r.RedactText(s)
	}
	encoded, err := MarshalCanonicalJSONBytes(cleaned)
	if err != nil {
		return trimmed
	}
	return encoded
}

func redactJSONObjectToken(r *eventbus.SecretRedactor, trimmed json.RawMessage, depth int) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return trimmed
	}
	cleaned := make(map[string]json.RawMessage, len(fields))
	for k, v := range fields {
		safeKey := r.RedactText(k)
		cleaned[safeKey] = redactJSONValue(r, v, r.IsSensitiveKey(k), depth+1)
	}
	encoded, err := MarshalCanonicalJSONBytes(cleaned)
	if err != nil {
		return trimmed
	}
	return encoded
}

func redactJSONArrayToken(r *eventbus.SecretRedactor, trimmed json.RawMessage, sensitive bool, depth int) json.RawMessage {
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return trimmed
	}
	cleaned := make([]json.RawMessage, len(items))
	for i, item := range items {
		cleaned[i] = redactJSONValue(r, item, sensitive, depth+1)
	}
	encoded, err := MarshalCanonicalJSONBytes(cleaned)
	if err != nil {
		return trimmed
	}
	return encoded
}

// EncodeWireFrame converts a StreamItem into a structured WireFrame. Events
// pre-encoded by EventBus.Publish reuse their cached wireData directly when
// either the caller passed no redactor or the event was already scrubbed at
// publish time; when an event arrived from an unredacted bus and the caller
// provides a non-nil redactor, Payload is scrubbed and re-encoded before emit.
func (it StreamItem) EncodeWireFrame(redactor *eventbus.SecretRedactor) (WireFrame, error) {
	if it.Resync != nil {
		raw, err := MarshalCanonicalJSONBytes(it.Resync)
		if err != nil {
			return WireFrame{}, fmt.Errorf("marshal resync event: %w", err)
		}
		return WireFrame{
			Event: string(it.Resync.Event),
			Data:  raw,
		}, nil
	}
	if it.Event == nil {
		return WireFrame{}, errno.InternalError.WithMessage("empty session stream item")
	}
	if len(it.Event.wireData) > 0 && (redactor == nil || it.Event.redacted) {
		return WireFrame{
			ID:    strconv.FormatInt(it.Event.Seq, 10),
			Event: string(it.Event.Event),
			Data:  it.Event.wireData,
		}, nil
	}
	evCopy := *it.Event
	if redactor != nil && !evCopy.redacted {
		evCopy.Payload = RedactEventPayload(redactor, evCopy.Payload)
	}
	raw, err := MarshalCanonicalJSONBytes(&evCopy)
	if err != nil {
		return WireFrame{}, fmt.Errorf("marshal session stream event: %w", err)
	}
	return WireFrame{
		ID:    strconv.FormatInt(evCopy.Seq, 10),
		Event: string(evCopy.Event),
		Data:  raw,
	}, nil
}

// FormatSSE encodes a StreamItem into wire SSE format (`id:`, `event:`, `data:`)
// with canonical non-HTML-escaped JSON.
func (it StreamItem) FormatSSE(redactor *eventbus.SecretRedactor) (string, error) {
	frame, err := it.EncodeWireFrame(redactor)
	if err != nil {
		return "", err
	}
	return frame.FormatWire(), nil
}

// MarshalCanonicalJSONBytes encodes v into JSON without HTML escaping (`<`, `>`, `&` stay literal).
func MarshalCanonicalJSONBytes(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// MarshalCanonicalJSON encodes v into a canonical non-HTML-escaped JSON string.
func MarshalCanonicalJSON(v any) (string, error) {
	raw, err := MarshalCanonicalJSONBytes(v)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeJSONObjectFields(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
		return nil, false
	}
	return fields, true
}

// ExtractStrictJSONString decodes raw strictly when it is a JSON string token.
func ExtractStrictJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

// PartTypeOfRaw extracts the strict JSON string `"type"` field from a
// structured message content part object, or "" when absent or malformed.
func PartTypeOfRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var hdr struct {
		Type json.RawMessage `json:"type"`
	}
	if err := json.Unmarshal(trimmed, &hdr); err != nil {
		return ""
	}
	t, _ := ExtractStrictJSONString(hdr.Type)
	return t
}

// CloneStringPtr returns a defensive copy of a nullable string pointer.
func CloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// CloneRawJSON returns a defensive byte copy of a JSON raw slice.
func CloneRawJSON(raw []byte) json.RawMessage {
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return json.RawMessage(cp)
}
