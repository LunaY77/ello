// Package ports defines the leaf domain contracts, port interfaces, and shared
// JSON/redaction/pagination utilities consumed by the orchestrate subpackages
// (routing, swarm, mailbox, and automation).
//
// Architectural invariant: ports MUST NEVER import any sibling orchestrate
// subpackage so the dependency DAG remains strictly acyclic:
//
//	ports <- routing <- {swarm, mailbox}
//	ports <- automation
package ports

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// AuthMode describes the authentication mode of a Bot harness.
type AuthMode string

// Supported harness authentication modes for automation compliance enforcement.
const (
	AuthModeAPIKey        AuthMode = "api_key"
	AuthModeEnterpriseADC AuthMode = "enterprise_adc"
	AuthModeSubscription  AuthMode = "subscription"
	AuthModeUnknown       AuthMode = "unknown"
)

// AutomationRunSource identifies what initiated an automation_runs row.
type AutomationRunSource string

// Canonical automation run trigger sources.
const (
	AutomationSourceSchedule AutomationRunSource = "schedule"
	AutomationSourceManual   AutomationRunSource = "manual"
	AutomationSourceEvent    AutomationRunSource = "event"
)

// PendingApprovalSummary describes a pending user approval blocking a Bot session.
type PendingApprovalSummary struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Summary   string `json:"summary,omitempty"`
	CreatedAt string `json:"created_at"`
}

// MaxPendingApprovalSummaries caps the number of pending approval summaries
// embedded in a single Swarm task or Mailbox ask diagnostic projection.
const MaxPendingApprovalSummaries = 20

// MaxPendingApprovalSummaryRunes caps the redacted summary length embedded in
// PendingApprovalSummary projections to prevent response bloat.
const MaxPendingApprovalSummaryRunes = 240

// SanitizePendingApprovalSummary redacts secrets from an inbox item's summary
// text, collapses multiline whitespace into single spaces, and bounds it to
// MaxPendingApprovalSummaryRunes Unicode code points (appending "..." when
// truncated) so approval diagnostics stay compact and safe for coordinators.
func SanitizePendingApprovalSummary(raw string, redactor SecretRedactor) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if redactor != nil {
		text = strings.TrimSpace(redactor.RedactText(text))
	}
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= MaxPendingApprovalSummaryRunes {
		return text
	}
	return strings.TrimRight(string(runes[:MaxPendingApprovalSummaryRunes-3]), " ") + "..."
}

// BlockingApprovalInboxKinds returns the canonical inbox_items.kind values
// that block an active Bot session awaiting explicit user action.
func BlockingApprovalInboxKinds() []string {
	return []string{
		"cmd",
		"choice",
		"browser_handoff",
		"browser_write",
		"computer_foreground",
	}
}

// ActiveRunStatusPriority orders active run statuses by diagnostic severity
// (waiting_for_user > running > waiting_for_peer > queued).
func ActiveRunStatusPriority(status string) int {
	switch status {
	case "waiting_for_user":
		return 4
	case "running":
		return 3
	case "waiting_for_peer":
		return 2
	case "queued":
		return 1
	default:
		return 0
	}
}

// CallerScope carries the authenticated internal run token scope across
// Swarm and Mailbox operations.
type CallerScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  *string
	SwarmID    *string
	DispatchID *string
}

// RunSubmissionRequest describes an inbound message submitted to a target
// session via RunSchedulerPort.
type RunSubmissionRequest struct {
	SessionID    string
	InputID      string
	Text         string
	SourceKind   string
	TriggerKind  string
	DeliveryMode string
	SwarmID      *string
	DispatchID   *string
	Traceparent  *string
	Tracestate   *string
	EventPayload json.RawMessage
}

// RunSubmissionResult reports how RunSchedulerPort accepted a submission.
type RunSubmissionResult struct {
	RunID       *string
	QueueItemID *string
	Disposition string
}

// RunSchedulerPort is the narrow seam used by Delegate, Mailbox, and EventWait
// services to wake target Bot sessions, observe run exit, and manage LLM slots.
type RunSchedulerPort interface {
	SubmitMessage(ctx context.Context, req RunSubmissionRequest) (RunSubmissionResult, error)
	IsRunActive(runID string) bool
	ActiveRunID(sessionID string) string
	RunDoneChannel(runID string) <-chan struct{}
	ReleaseLLMSlot(ctx context.Context, runID, status, eventID, sender string) error
	ReacquireLLMSlot(ctx context.Context, runID, eventID string, messageCount int) error
}

// ModelPoolValidator verifies that a requested session-level model override
// belongs to the owner's configured model pool for the target harness without
// modifying Bot global defaults.
type ModelPoolValidator interface {
	ValidateSessionModel(ctx context.Context, harnessID, model string) error
}

// WorkItemStatusRecorder appends a Bot-to-Bot status update as a timeline
// comment on a work item so `--kind status` messages never wake peer Bots.
type WorkItemStatusRecorder interface {
	RecordBotStatusComment(ctx context.Context, itemID, authorBotID, callerSessionID, body string) (string, error)
}

// ResolvedEventWait carries a committed event_waits row resolved by an early
// event match so the caller can wake TargetSessionID after WriteTx commits.
type ResolvedEventWait struct {
	ID              string
	TargetBotID     string
	TargetSessionID string
	WorkItemID      *string
	WaitKind        string
	MatchRefID      string
	PromptNote      string
	Traceparent     string
	Tracestate      string
}

// ArmEventWaitParams describes a persistent event_wait row to create inside an
// existing SQLite WriteTx (for example, atomically when starting a delegation).
type ArmEventWaitParams struct {
	TargetBotID     string
	TargetSessionID string
	WorkItemID      *string
	WaitKind        string
	MatchRefID      string
	DeadlineISO     *string
	PromptNote      string
	Traceparent     *string
	Tracestate      *string
}

// EventWaitResolver atomically arms and resolves matching active event_waits
// inside a caller's WriteTx (voiding deadline alarms with zero double-wake) and
// dispatches structured wakes after commit.
type EventWaitResolver interface {
	ArmInTx(
		ctx context.Context,
		tx *query.Query,
		p ArmEventWaitParams,
		now string,
	) (string, []dal.OutboxEvent, error)
	NotifyDeadlineScheduled()
	ResolveMatchingInTx(
		ctx context.Context,
		tx *query.Query,
		waitKind string,
		matchRefIDs []string,
		now string,
	) ([]ResolvedEventWait, []dal.OutboxEvent, error)
	DispatchResolvedWakes(ctx context.Context, resolved []ResolvedEventWait, outcomeSummary string)
}

// EventWaitTimeoutSweeper is the narrow seam used by automation.Engine's
// scheduler loop to drive SQLite-persisted event_waits deadline timeouts.
type EventWaitTimeoutSweeper interface {
	SweepDueTimeouts(ctx context.Context, now time.Time) (int, error)
	EarliestDeadline(ctx context.Context) (time.Time, bool, error)
}

// EventWaitExternalResolver resolves active external_event waits when a
// matching event is dispatched through automation.Engine.TriggerEvent.
type EventWaitExternalResolver interface {
	ResolveExternalEvent(ctx context.Context, matchRefIDs []string, outcomeSummary string) ([]ResolvedEventWait, error)
}

// RunCancelPort is an optional narrow seam implemented by RunSchedulerPort
// adapters to terminate an active worker run or remove a pending queued item
// for a Swarm dispatch, freeing occupied execution slots immediately.
type RunCancelPort interface {
	CancelDispatchRun(ctx context.Context, sessionID, dispatchID, runID string) (bool, error)
}

// QueueCancelPort is an optional narrow seam implemented by RunSchedulerPort
// adapters so `ello mail inbox --mark-consumed` cancels pending queued wakeup
// items for messages already consumed inline during a turn.
type QueueCancelPort interface {
	CancelQueueItem(ctx context.Context, sessionID, queueItemID string) error
}

// WorktreePort is the optional seam for creating isolated child worktrees and
// managing exclusive or shared-readonly worktree leases.
type WorktreePort interface {
	CreateChildWorktree(ctx context.Context, projectID string, parentWorktreeID *string, branch, displayName string) (string, error)
	AcquireLease(ctx context.Context, worktreeID, holderDispatchID, holderSessionID, mode string) error
	ReleaseDispatchLeases(ctx context.Context, dispatchID string) error
}

// EventPublisher publishes strongly-typed real-time events onto the global
// event bus after SQLite commits.
type EventPublisher interface {
	PublishNamed(
		eventName string,
		entity string,
		entityID string,
		op string,
		revision *int64,
		payload any,
		scope map[string]string,
		explicitSeq int64,
	)
}

// SecretRedactor masks sensitive tokens and credentials in outgoing views and
// error messages.
type SecretRedactor interface {
	RedactText(text string, extraSecrets ...string) string
}

// DrainChecker reports whether the server is draining and refusing new work.
type DrainChecker interface {
	IsDraining() bool
}

// AuthModeResolver resolves the authentication mode of a harness identifier.
type AuthModeResolver interface {
	ResolveAuthMode(ctx context.Context, harnessID string) (AuthMode, error)
}

// AutomationExecutionRequest carries parameters for running an automation turn.
// IsOnceWait explicitly marks one-shot once_wait wake executions so session
// creation and notice dispatch do not rely on automation ID string prefixes.
type AutomationExecutionRequest struct {
	AutomationID     string
	AutomationRunID  string
	BotID            string
	HarnessID        string
	SessionID        *string
	Prompt           string
	TriggerSource    AutomationRunSource
	AutomationName   string
	IsOnceWait       bool
	ProjectID        *string
	WorktreeID       *string
	PrecheckOutput   *string
	EventName        *string
	EventPayload     json.RawMessage
	Traceparent      *string
	Tracestate       *string
	OnSessionCreated func(ctx context.Context, sessionID string, runID *string) error
}

// AutomationExecutionOutcome summarizes the completion of an automation run turn.
type AutomationExecutionOutcome struct {
	Status       string
	SessionID    *string
	RunID        *string
	Summary      string
	IsAlert      bool
	ErrorCode    *string
	ErrorMessage *string
}

// AutomationExecutorPort executes the agent turn for a triggered automation run.
type AutomationExecutorPort interface {
	Execute(ctx context.Context, req AutomationExecutionRequest) (AutomationExecutionOutcome, error)
}

// AutomationDeliveryRequest carries a completed automation summary to an outbound
// connector destination.
type AutomationDeliveryRequest struct {
	AutomationID    string
	AutomationRunID string
	BotID           string
	ConnectorID     string
	PeerID          string
	Summary         string
	IdemKey         string
	SessionID       *string
	RunID           *string
	IsAlert         bool
}

// AutomationDeliveryResult reports whether outbound connector delivery succeeded.
type AutomationDeliveryResult struct {
	Delivered    bool
	ErrorCode    *string
	ErrorMessage *string
	Retryable    bool
}

// DeliveryPort delivers automation summaries to external messaging connectors.
type DeliveryPort interface {
	Deliver(ctx context.Context, req AutomationDeliveryRequest) (AutomationDeliveryResult, error)
}

// InboxFailureInput describes an automation failure alert recorded in the Inbox.
type InboxFailureInput struct {
	BotID        string
	RefID        string
	Title        string
	ErrorCode    string
	ErrorMessage string
	SessionID    *string
	RunID        *string
	ConnectorID  *string
	HarnessID    *string
	Retryable    bool
}

// InboxFailureRecorder records automation execution or delivery failures in Inbox.
type InboxFailureRecorder interface {
	RecordFailure(ctx context.Context, in InboxFailureInput) error
}

// NullableStringAssign converts a nullable *string pointer into a GORM Gen
// assignment that explicitly writes SQL NULL when val is nil.
func NullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

// CleanOptionalText trims whitespace and normalizes empty strings to nil.
func CleanOptionalText(val *string) *string {
	if val == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*val)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// NormalizeJSONObject validates and compacts raw into a JSON object, returning
// "{}" (or nil when allowNil is true) for empty or JSON null inputs.
func NormalizeJSONObject(raw json.RawMessage, allowNil bool) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if allowNil {
			return nil, nil
		}
		return json.RawMessage("{}"), nil
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, errno.ValidationError.WithMessage("JSON payload must be a valid JSON object.")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, errno.ValidationError.WithMessage("JSON payload must be a valid JSON object.")
	}
	return json.RawMessage(compact.Bytes()), nil
}

// ParseStoredJSONObject returns raw if it is a valid JSON object, falling back
// to "{}" for empty or malformed stored metadata intended purely for display.
func ParseStoredJSONObject(raw string) json.RawMessage {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(trimmed)
}

// ParseOptionalStoredJSONObject parses a nullable stored JSON object column.
func ParseOptionalStoredJSONObject(raw *string) json.RawMessage {
	if raw == nil {
		return nil
	}
	return ParseStoredJSONObject(*raw)
}

// RedactJSONObject recursively scrubs sensitive string values and secret-named
// keys inside a JSON object while preserving numeric/boolean/null JSON types.
func RedactJSONObject(raw json.RawMessage, redactor SecretRedactor) json.RawMessage {
	if redactor == nil || len(bytes.TrimSpace(raw)) == 0 {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	out, err := redactJSONToken(dec, redactor, 0)
	if err != nil {
		return raw
	}
	if _, err := dec.Token(); err != io.EOF {
		return raw
	}
	return json.RawMessage(out)
}

func redactJSONToken(dec *json.Decoder, redactor SecretRedactor, depth int) ([]byte, error) {
	if depth > 32 {
		return json.Marshal("[REDACTED]")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		if v == '{' {
			return redactJSONMap(dec, redactor, depth+1)
		}
		if v == '[' {
			return redactJSONArray(dec, redactor, depth+1)
		}
		return json.Marshal("[REDACTED]")
	case string:
		return MarshalJSONNoEscape(redactor.RedactText(v))
	case json.Number:
		return []byte(v.String()), nil
	case bool:
		if v {
			return []byte("true"), nil
		}
		return []byte("false"), nil
	case nil:
		return []byte("null"), nil
	default:
		return MarshalJSONNoEscape(v)
	}
}

func redactJSONMap(dec *json.Decoder, redactor SecretRedactor, depth int) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	first := true
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errno.ValidationError.WithMessage("invalid JSON object key")
		}
		valBytes, err := redactJSONToken(dec, redactor, depth)
		if err != nil {
			return nil, err
		}
		if isSensitiveFieldName(key) && len(valBytes) > 0 && valBytes[0] == '"' && string(valBytes) != `""` {
			valBytes = []byte(`"[REDACTED]"`)
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		kb, err := MarshalJSONNoEscape(redactor.RedactText(key))
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(valBytes)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func redactJSONArray(dec *json.Decoder, redactor SecretRedactor, depth int) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	first := true
	for dec.More() {
		item, err := redactJSONToken(dec, redactor, depth)
		if err != nil {
			return nil, err
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		buf.Write(item)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

func isSensitiveFieldName(key string) bool {
	norm := strings.ToLower(strings.TrimSpace(key))
	switch norm {
	case "password", "passwd", "secret", "token", "api_key", "apikey",
		"access_token", "refresh_token", "private_key", "authorization", "cookie":
		return true
	default:
		return false
	}
}

// MarshalJSONNoEscape encodes v as compact JSON without HTML-escaping '<', '>',
// or '&', matching Ello's canonical wire and storage encoding.
func MarshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

// TruncateRunes truncates s to at most maxLen Unicode code points.
func TruncateRunes(s string, maxLen int) string {
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen])
}

// ClampLimit normalizes a page limit into [1, maxVal] using defaultVal when raw <= 0.
func ClampLimit(raw, defaultVal, maxVal int) int {
	if raw <= 0 {
		return defaultVal
	}
	if raw > maxVal {
		return maxVal
	}
	return raw
}

// ParseOffsetCursor parses a non-negative integer offset pagination cursor.
func ParseOffsetCursor(cursor string) (int, error) {
	trimmed := strings.TrimSpace(cursor)
	if trimmed == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(trimmed)
	if err != nil || offset < 0 {
		return 0, errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid pagination cursor: %q.", cursor))
	}
	return offset, nil
}

// BoolToInt64 encodes a Go boolean into SQLite's 0/1 integer convention.
func BoolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
