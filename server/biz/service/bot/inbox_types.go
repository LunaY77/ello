package bot

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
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
	Payload   json.RawMessage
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
// Decision may be a strongly typed resolution struct, a json.RawMessage JSON
// object, or a shorthand string (such as "allow", "deny", "completed",
// "cancel", "retry", "ignore", "accept", "reject", "dismiss").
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
	Payload    json.RawMessage         `json:"payload"`
	ArgsHash   *string                 `json:"args_hash,omitempty"`
	Resolution json.RawMessage         `json:"resolution,omitempty"`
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
	Resolution json.RawMessage        `json:"resolution"`
}

type canonicalKV struct {
	key string
	val []byte
}

func encodeJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

// canonicalizeJSON normalizes a single JSON value into compact UTF-8 JSON with
// lexicographically sorted object keys at every nesting level and without HTML
// escaping (so shell operators such as &&, ||, <, > remain literal).
func canonicalizeJSON(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	out, err := canonicalizeToken(dec)
	if err != nil {
		return nil, err
	}
	if _, trailingErr := dec.Token(); !errors.Is(trailingErr, io.EOF) {
		return nil, errors.New("trailing JSON data")
	}
	return out, nil
}

func canonicalizeToken(dec *json.Decoder) ([]byte, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			return canonicalizeObject(dec)
		case '[':
			return canonicalizeArray(dec)
		default:
			return nil, fmt.Errorf("unexpected JSON delimiter %q", v)
		}
	case string:
		return encodeJSONNoEscape(v)
	case json.Number:
		return canonicalizeJSONNumber(v)
	case bool:
		if v {
			return []byte("true"), nil
		}
		return []byte("false"), nil
	case nil:
		return []byte("null"), nil
	default:
		return encodeJSONNoEscape(v)
	}
}

func canonicalizeJSONNumber(n json.Number) ([]byte, error) {
	s := n.String()
	if !strings.ContainsAny(s, ".eE") {
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return []byte(strconv.FormatInt(i, 10)), nil
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return []byte(strconv.FormatUint(u, 10)), nil
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, fmt.Errorf("invalid JSON number %q", s)
	}
	if f == 0 {
		f = 0
	}
	return json.Marshal(f)
}

func canonicalizeObject(dec *json.Decoder) ([]byte, error) {
	var pairs []canonicalKV
	indexByKey := make(map[string]int)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected object key string, got %T", keyTok)
		}
		valBytes, err := canonicalizeToken(dec)
		if err != nil {
			return nil, err
		}
		if idx, exists := indexByKey[key]; exists {
			pairs[idx].val = valBytes
		} else {
			indexByKey[key] = len(pairs)
			pairs = append(pairs, canonicalKV{key: key, val: valBytes})
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return nil, fmt.Errorf("expected closing '}', got %v", endTok)
	}
	slices.SortFunc(pairs, func(a, b canonicalKV) int {
		return strings.Compare(a.key, b.key)
	})
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, kv := range pairs {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := encodeJSONNoEscape(kv.key)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(kv.val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func canonicalizeArray(dec *json.Decoder) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('[')
	first := true
	for dec.More() {
		elemBytes, err := canonicalizeToken(dec)
		if err != nil {
			return nil, err
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		buf.Write(elemBytes)
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := endTok.(json.Delim); !ok || d != ']' {
		return nil, fmt.Errorf("expected closing ']', got %v", endTok)
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

// marshalCanonicalJSON encodes v into compact UTF-8 JSON with recursively
// sorted object keys and SetEscapeHTML(false), matching Python's
// json.dumps(..., sort_keys=True, separators=(",", ":"), ensure_ascii=False).
func marshalCanonicalJSON(v any) ([]byte, error) {
	raw, err := encodeJSONNoEscape(v)
	if err != nil {
		return nil, err
	}
	return canonicalizeJSON(raw)
}

// ComputeArgsHash computes the deterministic SHA-256 hex digest over
// canonical key-sorted JSON {"kind": kind, "payload": payload} without HTML
// escaping (so shell operators like &&, ||, <, > hash identically across runtimes).
func ComputeArgsHash(kind InboxKind, payload json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	canonicalPayload, err := canonicalizeJSON(trimmed)
	if err != nil {
		return "", fmt.Errorf("canonicalize inbox payload: %w", err)
	}
	envelope := struct {
		Kind    InboxKind       `json:"kind"`
		Payload json.RawMessage `json:"payload"`
	}{
		Kind:    kind,
		Payload: json.RawMessage(canonicalPayload),
	}
	raw, err := encodeJSONNoEscape(envelope)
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

type cmdResolutionNormalized struct {
	Kind          string                 `json:"kind"`
	Decision      string                 `json:"decision"`
	RememberScope string                 `json:"remember_scope,omitempty"`
	Note          *string                `json:"note,omitempty"`
	Outcome       InboxResolutionOutcome `json:"outcome"`
}

type allowDenyResolutionNormalized struct {
	Kind     string                 `json:"kind"`
	Decision string                 `json:"decision"`
	Note     *string                `json:"note,omitempty"`
	Outcome  InboxResolutionOutcome `json:"outcome"`
}

type choiceResolutionNormalized struct {
	Kind              string                 `json:"kind"`
	Decision          string                 `json:"decision,omitempty"`
	SelectedOptionIDs []string               `json:"selected_option_ids"`
	Note              *string                `json:"note,omitempty"`
	Outcome           InboxResolutionOutcome `json:"outcome"`
}

type failResolutionNormalized struct {
	Kind    string                 `json:"kind"`
	Action  string                 `json:"action"`
	Note    *string                `json:"note,omitempty"`
	Outcome InboxResolutionOutcome `json:"outcome"`
}

type memoryCandidateResolutionNormalized struct {
	Kind       string                 `json:"kind"`
	Action     string                 `json:"action"`
	EditedBody *string                `json:"edited_body,omitempty"`
	Note       *string                `json:"note,omitempty"`
	Outcome    InboxResolutionOutcome `json:"outcome"`
}

type browserHandoffResolutionNormalized struct {
	Kind    string                 `json:"kind"`
	Action  string                 `json:"action"`
	Note    *string                `json:"note,omitempty"`
	Outcome InboxResolutionOutcome `json:"outcome"`
}
