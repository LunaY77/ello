package bot

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// InboxKind identifies one of the 7 canonical approval/intervention card kinds.
type InboxKind string

// Canonical Inbox approval card kinds enforced by ck_inbox_items_kind.
const (
	InboxKindCmd                InboxKind = "cmd"
	InboxKindChoice             InboxKind = "choice"
	InboxKindFail               InboxKind = "fail"
	InboxKindMemoryCandidate    InboxKind = "memory_candidate"
	InboxKindBrowserHandoff     InboxKind = "browser_handoff"
	InboxKindBrowserWrite       InboxKind = "browser_write"
	InboxKindComputerForeground InboxKind = "computer_foreground"
)

// InboxState represents the lifecycle state of an inbox_items row.
type InboxState string

// Canonical Inbox item states enforced by ck_inbox_items_state.
const (
	InboxStatePending  InboxState = "pending"
	InboxStateResolved InboxState = "resolved"
	InboxStateRejected InboxState = "rejected"
	InboxStateIgnored  InboxState = "ignored"
	InboxStateExpired  InboxState = "expired"
)

// InboxResolutionOutcome normalizes heterogeneous kind resolutions into 4 outcomes.
type InboxResolutionOutcome string

// Canonical normalized resolution outcomes.
const (
	InboxOutcomeApproved  InboxResolutionOutcome = "approved"
	InboxOutcomeDenied    InboxResolutionOutcome = "denied"
	InboxOutcomeSelected  InboxResolutionOutcome = "selected"
	InboxOutcomeDismissed InboxResolutionOutcome = "dismissed"
)

var highRiskInboxKinds = map[InboxKind]struct{}{
	InboxKindCmd:                {},
	InboxKindBrowserWrite:       {},
	InboxKindComputerForeground: {},
}

// IsHighRiskInboxKind reports whether kind requires anti-tamper hash confirmation
// when RequireHighRiskHash is enabled.
func IsHighRiskInboxKind(kind InboxKind) bool {
	_, ok := highRiskInboxKinds[kind]
	return ok
}

// ChoiceOption describes a single selectable option inside a "choice" card.
type ChoiceOption struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Description *string `json:"description,omitempty"`
	Recommended bool    `json:"recommended"`
}

// CreateInboxItemInput captures parameters for creating a pending Inbox card.
type CreateInboxItemInput struct {
	ID        string
	Kind      InboxKind
	BotID     string
	SessionID *string
	RunID     *string
	CallID    *string
	Title     string
	Summary   string
	Payload   map[string]any
	ExpiresAt *string
}

// ListInboxOptions configures filtered, keyset-paginated Inbox queries.
type ListInboxOptions struct {
	State     *InboxState
	Kind      *InboxKind
	BotID     *string
	SessionID *string
	Cursor    string
	Limit     int
}

// ResolveInboxInput captures a resolution request for a pending Inbox item.
// Decision may be a map[string]any (structured resolution) or shorthand string
// (such as "allow", "deny", "completed", "cancel", "retry", "ignore", "accept", "reject", "dismiss").
type ResolveInboxInput struct {
	Decision            any
	ExpectedArgsHash    *string
	ExpectedRevision    *int64
	DecidedVia          string
	Note                *string
	RequireHighRiskHash bool
}

// InboxItemView is the read-only projection of an inbox_items record.
type InboxItemView struct {
	ID         string                  `json:"id"`
	Kind       InboxKind               `json:"kind"`
	State      InboxState              `json:"state"`
	Outcome    *InboxResolutionOutcome `json:"outcome,omitempty"`
	BotID      string                  `json:"bot_id"`
	SessionID  *string                 `json:"session_id,omitempty"`
	RunID      *string                 `json:"run_id,omitempty"`
	CallID     *string                 `json:"call_id,omitempty"`
	Title      string                  `json:"title"`
	Summary    string                  `json:"summary"`
	Payload    map[string]any          `json:"payload"`
	ArgsHash   *string                 `json:"args_hash,omitempty"`
	Resolution map[string]any          `json:"resolution,omitempty"`
	DecidedVia *string                 `json:"decided_via,omitempty"`
	ExpiresAt  *string                 `json:"expires_at,omitempty"`
	Revision   int64                   `json:"revision"`
	CreatedAt  string                  `json:"created_at"`
	ResolvedAt *string                 `json:"resolved_at,omitempty"`
}

// InboxPage holds a keyset-paginated slice of InboxItemView items.
type InboxPage struct {
	Items      []InboxItemView `json:"items"`
	NextCursor *string         `json:"next_cursor,omitempty"`
	HasMore    bool            `json:"has_more"`
}

// InboxResolutionResult summarizes the committed resolution of an Inbox item.
type InboxResolutionResult struct {
	Item       InboxItemView          `json:"item"`
	Outcome    InboxResolutionOutcome `json:"outcome"`
	Resolution map[string]any         `json:"resolution"`
}

// marshalCanonicalJSON emits compact UTF-8 JSON with sorted map keys and
// SetEscapeHTML(false), matching Python's json.dumps(..., sort_keys=True,
// separators=(",", ":"), ensure_ascii=False) byte-for-byte.
func marshalCanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

// ComputeArgsHash computes the deterministic SHA-256 hex digest over
// canonical key-sorted JSON {"kind": kind, "payload": payload} without HTML
// escaping (so shell operators like &&, ||, <, > hash identically to Python).
func ComputeArgsHash(kind InboxKind, payload map[string]any) (string, error) {
	p := payload
	if p == nil {
		p = map[string]any{}
	}
	envelope := struct {
		Kind    InboxKind      `json:"kind"`
		Payload map[string]any `json:"payload"`
	}{
		Kind:    kind,
		Payload: p,
	}
	raw, err := marshalCanonicalJSON(envelope)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// VerifyArgsHash compares expected and actual args_hash digests in constant time.
func VerifyArgsHash(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return hmac.Equal([]byte(expected), []byte(actual))
}
