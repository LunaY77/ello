package inbox

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Kind identifies one of the 7 canonical approval/intervention card kinds.
type Kind string

// Canonical Inbox approval card kinds enforced by ck_inbox_items_kind.
const (
	KindCmd                Kind = "cmd"
	KindChoice             Kind = "choice"
	KindFail               Kind = "fail"
	KindMemoryCandidate    Kind = "memory_candidate"
	KindBrowserHandoff     Kind = "browser_handoff"
	KindBrowserWrite       Kind = "browser_write"
	KindComputerForeground Kind = "computer_foreground"
)

// State represents the lifecycle state of an inbox_items row.
type State string

// Canonical Inbox item states enforced by ck_inbox_items_state.
const (
	StatePending  State = "pending"
	StateResolved State = "resolved"
	StateRejected State = "rejected"
	StateIgnored  State = "ignored"
	StateExpired  State = "expired"
)

// ResolutionOutcome normalizes heterogeneous kind resolutions into 4 outcomes.
type ResolutionOutcome string

// Canonical normalized resolution outcomes.
const (
	OutcomeApproved  ResolutionOutcome = "approved"
	OutcomeDenied    ResolutionOutcome = "denied"
	OutcomeSelected  ResolutionOutcome = "selected"
	OutcomeDismissed ResolutionOutcome = "dismissed"
)

var highRiskKinds = map[Kind]struct{}{
	KindCmd:                {},
	KindBrowserWrite:       {},
	KindComputerForeground: {},
}

// IsHighRiskKind reports whether kind requires anti-tamper hash confirmation
// when RequireHighRiskHash is enabled.
func IsHighRiskKind(kind Kind) bool {
	_, ok := highRiskKinds[kind]
	return ok
}

// ChoiceOption describes a single selectable option inside a "choice" card.
type ChoiceOption struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Description *string `json:"description,omitempty"`
	Recommended bool    `json:"recommended"`
}

// CreateItemInput captures parameters for creating a pending Inbox card.
type CreateItemInput struct {
	ID        string
	Kind      Kind
	BotID     string
	SessionID *string
	RunID     *string
	CallID    *string
	Title     string
	Summary   string
	Payload   json.RawMessage
	ExpiresAt *string
}

// ChoiceInboxInput captures strongly typed parameters for creating a choice Inbox card.
type ChoiceInboxInput struct {
	ID          string
	BotID       string
	SessionID   *string
	RunID       *string
	ItemID      *string
	WorkItemID  *string
	CommentID   *string
	Title       string
	Summary     string
	Question    string
	Context     *string
	Recommended *string
	MultiSelect bool
	Options     []ChoiceOption
	AllowNote   bool
}

// ListOptions configures filtered, keyset-paginated Inbox queries.
type ListOptions struct {
	State     *State
	Kind      *Kind
	BotID     *string
	SessionID *string
	Cursor    string
	Limit     int
}

// ResolveInput captures a resolution request for a pending Inbox item.
// Decision may be a strongly typed resolution struct, a json.RawMessage JSON
// object, or a shorthand string (such as "allow", "deny", "completed",
// "cancel", "retry", "ignore", "accept", "reject", "dismiss").
type ResolveInput struct {
	Decision            any
	ExpectedArgsHash    *string
	ExpectedRevision    *int64
	DecidedVia          string
	Note                *string
	RequireHighRiskHash bool
}

// ItemView is the read-only projection of an inbox_items record.
type ItemView struct {
	ID         string             `json:"id"`
	Kind       Kind               `json:"kind"`
	State      State              `json:"state"`
	Outcome    *ResolutionOutcome `json:"outcome,omitempty"`
	BotID      string             `json:"bot_id"`
	SessionID  *string            `json:"session_id,omitempty"`
	RunID      *string            `json:"run_id,omitempty"`
	CallID     *string            `json:"call_id,omitempty"`
	Title      string             `json:"title"`
	Summary    string             `json:"summary"`
	Payload    json.RawMessage    `json:"payload"`
	ArgsHash   *string            `json:"args_hash,omitempty"`
	Resolution json.RawMessage    `json:"resolution,omitempty"`
	DecidedVia *string            `json:"decided_via,omitempty"`
	ExpiresAt  *string            `json:"expires_at,omitempty"`
	Revision   int64              `json:"revision"`
	CreatedAt  string             `json:"created_at"`
	ResolvedAt *string            `json:"resolved_at,omitempty"`
}

// Page holds a keyset-paginated slice of ItemView items.
type Page struct {
	Items      []ItemView `json:"items"`
	NextCursor *string    `json:"next_cursor,omitempty"`
	HasMore    bool       `json:"has_more"`
}

// ResolutionResult summarizes the committed resolution of an Inbox item.
type ResolutionResult struct {
	Item       ItemView          `json:"item"`
	Outcome    ResolutionOutcome `json:"outcome"`
	Resolution json.RawMessage   `json:"resolution"`
}

// ResolveView is the HTTP response for POST /v1/inbox/:item_id/resolve.
type ResolveView struct {
	ResolutionResult
	ResumedVia string `json:"resumed_via"`
}

// AskUserResult is the response returned by POST /internal/v1/ask.
type AskUserResult struct {
	OK               bool     `json:"ok"`
	InboxItemID      string   `json:"inbox_item_id"`
	WorkItemID       string   `json:"work_item_id,omitempty"`
	CommentID        string   `json:"comment_id,omitempty"`
	Status           string   `json:"status"`
	Approved         *bool    `json:"approved"`
	Choice           *string  `json:"choice"`
	Note             *string  `json:"note"`
	SelectedOptionID *string  `json:"selected_option_id,omitempty"`
	SelectedLabel    *string  `json:"selected_label,omitempty"`
	ReplyText        *string  `json:"reply_text,omitempty"`
	Attachments      []string `json:"attachments,omitempty"`
}

// CmdResolutionDecision is the typed decision payload for a "cmd" inbox card.
type CmdResolutionDecision struct {
	Kind          string  `json:"kind"`
	Decision      string  `json:"decision"`
	RememberScope *string `json:"remember_scope,omitempty"`
}

// ChoiceResolutionDecision is the typed decision payload for a "choice" inbox card.
type ChoiceResolutionDecision struct {
	Kind              string   `json:"kind"`
	Decision          *string  `json:"decision,omitempty"`
	SelectedOptionIDs []string `json:"selected_option_ids,omitempty"`
	Attachments       []string `json:"attachments,omitempty"`
}

// FailResolutionDecision is the typed decision payload for a "fail" inbox card.
type FailResolutionDecision struct {
	Kind   string `json:"kind"`
	Action string `json:"action"`
}

// MemoryCandidateResolutionDecision is the typed decision payload for a "memory_candidate" card.
type MemoryCandidateResolutionDecision struct {
	Kind       string  `json:"kind"`
	Action     string  `json:"action"`
	EditedBody *string `json:"edited_body,omitempty"`
}

// BrowserHandoffResolutionDecision is the typed decision payload for a "browser_handoff" card.
type BrowserHandoffResolutionDecision struct {
	Kind   string `json:"kind"`
	Action string `json:"action"`
}

// AllowDenyResolutionDecision is the typed decision payload for browser_write and computer_foreground cards.
type AllowDenyResolutionDecision struct {
	Kind     string `json:"kind"`
	Decision string `json:"decision"`
}

// SystemDismissedResolution is the canonical resolution payload stored when the
// system dismisses a pending Inbox card (e.g. during home session reset).
type SystemDismissedResolution struct {
	Outcome ResolutionOutcome `json:"outcome"`
	Reason  string            `json:"reason"`
}

// CreatedPatch is the Outbox patch emitted when an Inbox card is created.
type CreatedPatch struct {
	Kind  Kind   `json:"kind"`
	State State  `json:"state"`
	Title string `json:"title"`
}

// StatePatch is the Outbox patch emitted when an Inbox card transitions state.
type StatePatch struct {
	State      State             `json:"state"`
	Outcome    ResolutionOutcome `json:"outcome,omitempty"`
	DecidedVia string            `json:"decided_via,omitempty"`
	Reason     string            `json:"reason,omitempty"`
}

// ChoiceOutcomeDetail holds the parsed answer components extracted from a
// resolved "choice" ResolutionResult, supporting both preset option selection
// and open-ended free-form text/attachment replies.
type ChoiceOutcomeDetail struct {
	Approved         bool
	Choice           string
	Note             string
	SelectedOptionID string
	SelectedLabel    string
	ReplyText        string
	Attachments      []string
}

// ExtractChoiceOutcomeDetail extracts full structured answer details from a
// resolved "choice" ResolutionResult.
func ExtractChoiceOutcomeDetail(res *ResolutionResult) ChoiceOutcomeDetail {
	if res == nil {
		return ChoiceOutcomeDetail{}
	}
	out := ChoiceOutcomeDetail{
		Approved: res.Item.State == StateResolved,
	}
	var dec struct {
		SelectedOptionIDs []string `json:"selected_option_ids"`
		Note              string   `json:"note"`
		Attachments       []string `json:"attachments"`
	}
	if len(res.Resolution) > 0 {
		if err := json.Unmarshal(res.Resolution, &dec); err != nil {
			slog.Warn("inbox: failed to decode choice resolution", "item_id", res.Item.ID, "error", err)
		}
	}
	out.Note = dec.Note
	out.ReplyText = dec.Note
	if len(dec.Attachments) > 0 {
		out.Attachments = append([]string(nil), dec.Attachments...)
	}
	if len(dec.SelectedOptionIDs) > 0 && dec.SelectedOptionIDs[0] != "" {
		optID := dec.SelectedOptionIDs[0]
		out.SelectedOptionID = optID
		out.SelectedLabel = optID
		out.Choice = optID
		var stored choicePayload
		if len(res.Item.Payload) > 0 {
			if err := json.Unmarshal(res.Item.Payload, &stored); err != nil {
				slog.Warn("inbox: failed to decode stored choice payload", "item_id", res.Item.ID, "error", err)
			} else {
				for _, opt := range stored.Options {
					if opt.ID == optID && opt.Label != "" {
						out.SelectedLabel = opt.Label
						out.Choice = opt.Label
						break
					}
				}
			}
		}
	} else if strings.TrimSpace(dec.Note) != "" {
		out.Choice = strings.TrimSpace(dec.Note)
	}
	return out
}

// ExtractChoiceOutcome reads the resolved approval state, human-readable choice
// label, and optional note from a resolved "choice" ResolutionResult.
func ExtractChoiceOutcome(res *ResolutionResult) (approved bool, choice, note string) {
	detail := ExtractChoiceOutcomeDetail(res)
	return detail.Approved, detail.Choice, detail.Note
}

type canonicalKV struct {
	key string
	val []byte
}

// EncodeJSONNoEscape marshals v to compact UTF-8 JSON without escaping <, >, &.
func EncodeJSONNoEscape(v any) ([]byte, error) {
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
		return EncodeJSONNoEscape(v)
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
		return EncodeJSONNoEscape(v)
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
		kb, err := EncodeJSONNoEscape(kv.key)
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

// MarshalCanonicalJSON encodes v into compact UTF-8 JSON with recursively
// sorted object keys and SetEscapeHTML(false).
func MarshalCanonicalJSON(v any) ([]byte, error) {
	raw, err := EncodeJSONNoEscape(v)
	if err != nil {
		return nil, err
	}
	return canonicalizeJSON(raw)
}

// ComputeArgsHash computes the deterministic SHA-256 hex digest over
// canonical key-sorted JSON {"kind": kind, "payload": payload} without HTML
// escaping (so shell operators like &&, ||, <, > hash identically across runtimes).
func ComputeArgsHash(kind Kind, payload json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	canonicalPayload, err := canonicalizeJSON(trimmed)
	if err != nil {
		return "", fmt.Errorf("canonicalize inbox payload: %w", err)
	}
	envelope := struct {
		Kind    Kind            `json:"kind"`
		Payload json.RawMessage `json:"payload"`
	}{
		Kind:    kind,
		Payload: json.RawMessage(canonicalPayload),
	}
	raw, err := EncodeJSONNoEscape(envelope)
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
	Kind          string            `json:"kind"`
	Decision      string            `json:"decision"`
	RememberScope string            `json:"remember_scope,omitempty"`
	Note          *string           `json:"note,omitempty"`
	Outcome       ResolutionOutcome `json:"outcome"`
}

type allowDenyResolutionNormalized struct {
	Kind     string            `json:"kind"`
	Decision string            `json:"decision"`
	Note     *string           `json:"note,omitempty"`
	Outcome  ResolutionOutcome `json:"outcome"`
}

type choiceResolutionNormalized struct {
	Kind              string            `json:"kind"`
	Decision          string            `json:"decision,omitempty"`
	SelectedOptionIDs []string          `json:"selected_option_ids"`
	Attachments       []string          `json:"attachments,omitempty"`
	Note              *string           `json:"note,omitempty"`
	Outcome           ResolutionOutcome `json:"outcome"`
}

type failResolutionNormalized struct {
	Kind    string            `json:"kind"`
	Action  string            `json:"action"`
	Note    *string           `json:"note,omitempty"`
	Outcome ResolutionOutcome `json:"outcome"`
}

type memoryCandidateResolutionNormalized struct {
	Kind       string            `json:"kind"`
	Action     string            `json:"action"`
	EditedBody *string           `json:"edited_body,omitempty"`
	Note       *string           `json:"note,omitempty"`
	Outcome    ResolutionOutcome `json:"outcome"`
}

type browserHandoffResolutionNormalized struct {
	Kind    string            `json:"kind"`
	Action  string            `json:"action"`
	Note    *string           `json:"note,omitempty"`
	Outcome ResolutionOutcome `json:"outcome"`
}
