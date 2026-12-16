package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// SSEEventType enumerates all canonical single-session SSE event types.
type SSEEventType string

// Canonical single-session SSE event types emitted on the session event stream.
const (
	EventRunState               SSEEventType = "run.state"
	EventTextDelta              SSEEventType = "text.delta"
	EventThinkingDelta          SSEEventType = "thinking.delta"
	EventToolStarted            SSEEventType = "tool.started"
	EventToolDelta              SSEEventType = "tool.delta"
	EventToolFinished           SSEEventType = "tool.finished"
	EventApprovalRequested      SSEEventType = "approval.requested"
	EventApprovalResolved       SSEEventType = "approval.resolved"
	EventContextUpdated         SSEEventType = "context.updated"
	EventSubagentStarted        SSEEventType = "subagent.started"
	EventSubagentProgress       SSEEventType = "subagent.progress"
	EventSubagentCompleted      SSEEventType = "subagent.completed"
	EventQueueUpdated           SSEEventType = "queue.updated"
	EventBrowserAgentCursor     SSEEventType = "browser.agent_cursor"
	EventBrowserHandoffRequired SSEEventType = "browser.handoff_required"
	EventWorkbenchCommand       SSEEventType = "workbench.command"
	EventSuggestionGenerated    SSEEventType = "suggestion.generated"
	EventSystemNotice           SSEEventType = "system.notice"
	EventError                  SSEEventType = "error"
	EventResyncRequired         SSEEventType = "resync_required"
)

// ResyncReason explains why a session SSE stream requires client resync.
type ResyncReason string

// Supported resync_required reasons emitted on cursor mismatch.
const (
	ResyncCursorEvicted ResyncReason = "cursor_evicted"
	ResyncCursorAhead   ResyncReason = "cursor_ahead"
	ResyncInvalidCursor ResyncReason = "invalid_cursor"
)

// Default session SSE bus capacities and heartbeat frame.
const (
	DefaultSessionReplayCapacity = 512
	DefaultMaxTrackedSessions    = 1024
	DefaultSubscriberQueueSize   = 256
	SSEHeartbeatFrame            = ": ping\n\n"
	maxRedactJSONDepth           = 32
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

var validSessionEventTypes = map[SSEEventType]struct{}{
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
type StreamEvent struct {
	Seq       int64           `json:"seq"`
	Event     SSEEventType    `json:"event"`
	SessionID string          `json:"session_id"`
	Harness   HarnessID       `json:"harness"`
	RunID     *string         `json:"run_id"`
	Payload   json.RawMessage `json:"payload"`
	At        string          `json:"at"`
}

// ResyncEvent is emitted when a Last-Event-ID cursor is invalid, ahead, or evicted.
type ResyncEvent struct {
	Event              SSEEventType `json:"event"`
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

type botOfferNoticeEventPayload struct {
	Code    string `json:"code"`
	OfferID string `json:"offer_id"`
	NodeID  string `json:"node_id"`
	Seq     int64  `json:"seq"`
}

type botOfferResolvedEventPayload struct {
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

func validateBrowserEventPayload(ev SSEEventType, payload json.RawMessage) error {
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
	tabID, ok := extractStrictJSONString(fields["browser_tab_id"])
	if !ok || strings.TrimSpace(tabID) == "" {
		return errno.ValidationError.WithMessage(fmt.Sprintf("%s payload requires non-empty browser_tab_id", ev))
	}
	if ev == EventBrowserHandoffRequired {
		reason, hasReason := extractStrictJSONString(fields["reason"])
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
	encoded, err := marshalCanonicalJSONBytes(payload)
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
		if encoded, err := marshalCanonicalJSONBytes(r.Replacement()); err == nil {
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
	encoded, err := marshalCanonicalJSONBytes(cleaned)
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
		safeKey, keySensitive := inspectRedactedKey(r, k)
		cleaned[safeKey] = redactJSONValue(r, v, keySensitive, depth+1)
	}
	encoded, err := marshalCanonicalJSONBytes(cleaned)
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
	encoded, err := marshalCanonicalJSONBytes(cleaned)
	if err != nil {
		return trimmed
	}
	return encoded
}

func inspectRedactedKey(r *eventbus.SecretRedactor, key string) (safeKey string, sensitive bool) {
	// Probe with a single-character non-secret sentinel so only key-name
	// sensitivity (not value-pattern or dynamic-secret matching) triggers masking.
	sentinel := "x"
	if r.RedactText(sentinel) != sentinel {
		sentinel = "z"
	}
	res := r.RedactValue(map[string]string{key: sentinel}, nil, nil)
	rv := reflect.ValueOf(res)
	if !rv.IsValid() || rv.Kind() != reflect.Map {
		return r.RedactText(key), false
	}
	iter := rv.MapRange()
	if iter.Next() {
		safeKey = iter.Key().String()
		val, _ := iter.Value().Interface().(string)
		return safeKey, val == r.Replacement()
	}
	return r.RedactText(key), false
}

// FormatSSE encodes a StreamItem into wire SSE format (`id:`, `event:`, `data:`)
// with JSON-safe SecretRedactor scrubbing and canonical non-HTML-escaped JSON.
func (it StreamItem) FormatSSE(redactor *eventbus.SecretRedactor) (string, error) {
	if it.Resync != nil {
		resyncCopy := *it.Resync
		if redactor != nil {
			resyncCopy.SessionID = redactor.RedactText(resyncCopy.SessionID)
		}
		raw, err := marshalCanonicalJSON(&resyncCopy)
		if err != nil {
			return "", fmt.Errorf("marshal resync event: %w", err)
		}
		return fmt.Sprintf("event: %s\ndata: %s\n\n", resyncCopy.Event, raw), nil
	}
	if it.Event == nil {
		return "", errno.InternalError.WithMessage("empty session stream item")
	}
	evCopy := *it.Event
	if redactor != nil {
		evCopy.SessionID = redactor.RedactText(evCopy.SessionID)
		if evCopy.RunID != nil {
			cleanedRun := redactor.RedactText(*evCopy.RunID)
			evCopy.RunID = &cleanedRun
		}
	}
	evCopy.Payload = RedactEventPayload(redactor, evCopy.Payload)
	raw, err := marshalCanonicalJSON(&evCopy)
	if err != nil {
		return "", fmt.Errorf("marshal session stream event: %w", err)
	}
	return fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", evCopy.Seq, evCopy.Event, raw), nil
}

func marshalCanonicalJSONBytes(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func marshalCanonicalJSON(v any) (string, error) {
	raw, err := marshalCanonicalJSONBytes(v)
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

func extractStrictJSONString(raw json.RawMessage) (string, bool) {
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
