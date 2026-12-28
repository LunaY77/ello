package inbox

import (
	"bytes"
	"context"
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

// Kind identifies one of the 10 canonical approval/intervention card kinds.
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
	KindSoulEdit           Kind = "soul_edit"
	KindBotOffer           Kind = "bot_offer"
	KindPeerAsk            Kind = "peer_ask"
)

// SoulProposalNoticeCode is the session system.notice code emitted when a Bot
// proposes a SOUL.md diff edit for owner approval.
const SoulProposalNoticeCode = "bot.soul_proposal"

// SoulProposalResolvedNoticeCode is the session system.notice code emitted when
// the owner approves or rejects a pending SOUL.md diff proposal.
const SoulProposalResolvedNoticeCode = "bot.soul_proposal.resolved"

// NoticeEmitter appends a system.notice record to a session journal and
// broadcasts the matching SSE event without coupling package inbox to session.
type NoticeEmitter func(ctx context.Context, sessionID, code, text string, metadata any, runID *string) (nodeID string, seq int64, err error)

// State represents the lifecycle state of an inbox_items row.
type State string

// Canonical Inbox item states enforced by ck_inbox_items_state.
const (
	StatePending    State = "pending"
	StateResolved   State = "resolved"
	StateApproved   State = "approved"
	StateRejected   State = "rejected"
	StateCancelled  State = "cancelled"
	StateSuperseded State = "superseded"
	StateIgnored    State = "ignored"
	StateExpired    State = "expired"
)

// IsTerminalState reports whether state is a finalized non-pending state.
func IsTerminalState(state State) bool {
	return state != "" && state != StatePending
}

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

// AskUserResult is the response returned by POST /v1/ask.
type AskUserResult struct {
	OK                bool     `json:"ok"`
	InboxItemID       string   `json:"inbox_item_id"`
	WorkItemID        string   `json:"work_item_id,omitempty"`
	CommentID         string   `json:"comment_id,omitempty"`
	Status            string   `json:"status"`
	Cancelled         bool     `json:"cancelled,omitempty"`
	Approved          *bool    `json:"approved,omitempty"`
	Choice            *string  `json:"choice,omitempty"`
	Note              *string  `json:"note,omitempty"`
	SelectedOptionID  *string  `json:"selected_option_id,omitempty"`
	SelectedOptionIDs []string `json:"selected_option_ids,omitempty"`
	SelectedLabel     *string  `json:"selected_label,omitempty"`
	ReplyText         *string  `json:"reply_text,omitempty"`
	Attachments       []string `json:"attachments,omitempty"`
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

// SoulEditPayload is the canonical payload persisted on kind="soul_edit" inbox cards.
type SoulEditPayload struct {
	BotID           string  `json:"bot_id"`
	BotName         string  `json:"bot_name"`
	BaseRevision    string  `json:"base_revision,omitempty"`
	BaseSHA256      string  `json:"base_sha256"`
	ProposedSHA256  string  `json:"proposed_sha256"`
	OldContent      string  `json:"old_content"`
	ProposedContent string  `json:"proposed_content"`
	UnifiedDiff     string  `json:"unified_diff"`
	AddedLines      int     `json:"added_lines"`
	RemovedLines    int     `json:"removed_lines"`
	Reason          *string `json:"reason,omitempty"`
}

// SoulEditResolutionDecision is the typed decision payload for a "soul_edit" inbox card.
type SoulEditResolutionDecision struct {
	Kind     string  `json:"kind"`
	Decision string  `json:"decision,omitempty"`
	Action   string  `json:"action,omitempty"`
	Force    bool    `json:"force,omitempty"`
	Note     *string `json:"note,omitempty"`
}

// SoulEditCancelResult confirms cancellation of a pending kind="soul_edit" card.
type SoulEditCancelResult struct {
	InboxItemID string  `json:"inbox_item_id"`
	State       State   `json:"state"`
	BotID       string  `json:"bot_id"`
	Reason      *string `json:"reason,omitempty"`
	ResolvedAt  *string `json:"resolved_at,omitempty"`
}

// BotOfferProposalPayload is the normalized Bot configuration embedded inside a
// kind="bot_offer" Inbox card payload.
type BotOfferProposalPayload struct {
	Name                  string   `json:"name"`
	Role                  string   `json:"role"`
	AvatarRef             *string  `json:"avatar_ref,omitempty"`
	InitialSoul           string   `json:"initial_soul"`
	DefaultHarnessID      string   `json:"default_harness_id"`
	DefaultModel          *string  `json:"default_model,omitempty"`
	DefaultEffort         string   `json:"default_effort"`
	DefaultFast           bool     `json:"default_fast"`
	DefaultPermissionMode string   `json:"default_permission_mode"`
	ProjectIDs            []string `json:"project_ids"`
	ConnectorIDs          []string `json:"connector_ids"`
}

// BotOfferPayload is the canonical payload persisted on kind="bot_offer" inbox cards.
type BotOfferPayload struct {
	OfferID         string                  `json:"offer_id"`
	ProposerBotID   string                  `json:"proposer_bot_id"`
	ProposerBotName string                  `json:"proposer_bot_name"`
	Proposal        BotOfferProposalPayload `json:"proposal"`
	OfferedAt       string                  `json:"offered_at"`
}

// BotOfferResolutionDecision is the typed decision payload for a "bot_offer" inbox card.
type BotOfferResolutionDecision struct {
	Kind     string  `json:"kind"`
	Decision string  `json:"decision,omitempty"`
	Action   string  `json:"action,omitempty"`
	Note     *string `json:"note,omitempty"`
}

// BotOfferResolutionMeta decodes the stored resolution JSON for a resolved
// kind="bot_offer" inbox item.
type BotOfferResolutionMeta struct {
	Kind                string            `json:"kind,omitempty"`
	Decision            string            `json:"decision,omitempty"`
	Status              string            `json:"status,omitempty"`
	CreatedBotID        *string           `json:"created_bot_id,omitempty"`
	CreatedBotName      *string           `json:"created_bot_name,omitempty"`
	CreatedBotAvatarRef *string           `json:"created_bot_avatar_ref,omitempty"`
	Reason              *string           `json:"reason,omitempty"`
	Note                *string           `json:"note,omitempty"`
	Outcome             ResolutionOutcome `json:"outcome,omitempty"`
}

// PeerAskPayload is the sanitized plain-text payload persisted on kind="peer_ask"
// inbox cards when an untrusted remote peer sends an inbound question or delegation.
type PeerAskPayload struct {
	PeerLinkID      string `json:"peer_link_id"`
	PeerID          string `json:"peer_id"`
	PeerServerID    string `json:"peer_server_id"`
	PeerName        string `json:"peer_name"`
	PeerFingerprint string `json:"peer_fingerprint"`
	RemoteBotName   string `json:"remote_bot_name"`
	RequestKind     string `json:"request_kind"`
	TargetBotID     string `json:"target_bot_id"`
	TargetBotName   string `json:"target_bot_name"`
	Subject         string `json:"subject"`
	Preview         string `json:"preview"`
}

// PeerAskResolutionDecision is the typed decision payload for a "peer_ask" inbox card.
type PeerAskResolutionDecision struct {
	Kind          string  `json:"kind"`
	Decision      string  `json:"decision"`
	RememberScope *string `json:"remember_scope,omitempty"`
}

// SoulProposalNoticeMeta is the metadata payload attached to bot.soul_proposal
// session system.notice entries.
type SoulProposalNoticeMeta struct {
	InboxItemID    string  `json:"inbox_item_id"`
	BotID          string  `json:"bot_id"`
	BotName        string  `json:"bot_name"`
	BaseSHA256     string  `json:"base_sha256"`
	ProposedSHA256 string  `json:"proposed_sha256"`
	AddedLines     int     `json:"added_lines"`
	RemovedLines   int     `json:"removed_lines"`
	Reason         *string `json:"reason,omitempty"`
}

// SoulEditResolutionMeta decodes the stored resolution JSON for a resolved
// kind="soul_edit" inbox item.
type SoulEditResolutionMeta struct {
	NewSHA256 *string `json:"new_sha256,omitempty"`
	Note      *string `json:"note,omitempty"`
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
// resolved "choice" ResolutionResult, supporting single-select, multi-select,
// and open-ended free-form text/attachment replies.
type ChoiceOutcomeDetail struct {
	Approved           bool
	HasBooleanApproval bool
	BooleanApproved    bool
	Choice             string
	Note               string
	SelectedOptionID   string
	SelectedOptionIDs  []string
	SelectedLabel      string
	SelectedLabels     []string
	ReplyText          string
	Attachments        []string
}

var (
	affirmativeOptionLabels = map[string]struct{}{
		"yes": {}, "approve": {}, "approved": {}, "allow": {}, "confirm": {}, "ok": {}, "true": {},
		"同意": {}, "批准": {}, "确认": {}, "是": {}, "允许": {},
	}
	negativeOptionLabels = map[string]struct{}{
		"no": {}, "reject": {}, "rejected": {}, "deny": {}, "denied": {}, "cancel": {}, "false": {},
		"拒绝": {}, "否": {}, "取消": {}, "不允许": {},
	}
)

func classifyBooleanChoiceOptions(opts []ChoiceOption, selectedLabel string) (isBoolean, approved bool) {
	if len(opts) != 2 {
		return false, false
	}
	var hasYes, hasNo bool
	for _, opt := range opts {
		norm := strings.ToLower(strings.TrimSpace(opt.Label))
		if _, ok := affirmativeOptionLabels[norm]; ok {
			hasYes = true
		}
		if _, ok := negativeOptionLabels[norm]; ok {
			hasNo = true
		}
	}
	if !hasYes || !hasNo {
		return false, false
	}
	selNorm := strings.ToLower(strings.TrimSpace(selectedLabel))
	_, selYes := affirmativeOptionLabels[selNorm]
	return true, selYes
}

// ExtractChoiceOutcomeDetail extracts full structured answer details from a
// resolved "choice" ResolutionResult. For free-form text replies without a
// selected preset option, Choice remains empty and the reply is stored solely
// in ReplyText (avoiding duplicate copies across Choice, Note, and ReplyText).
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
	trimmedNote := strings.TrimSpace(dec.Note)
	out.ReplyText = trimmedNote
	if len(dec.Attachments) > 0 {
		out.Attachments = append([]string(nil), dec.Attachments...)
	}
	var stored choicePayload
	if len(res.Item.Payload) > 0 {
		if err := json.Unmarshal(res.Item.Payload, &stored); err != nil {
			slog.Warn("inbox: failed to decode stored choice payload", "item_id", res.Item.ID, "error", err)
		}
	}
	if len(dec.SelectedOptionIDs) > 0 {
		selectedSet := make(map[string]struct{}, len(dec.SelectedOptionIDs))
		for _, rawID := range dec.SelectedOptionIDs {
			trimmedID := strings.TrimSpace(rawID)
			if trimmedID != "" {
				selectedSet[trimmedID] = struct{}{}
			}
		}
		if len(selectedSet) > 0 {
			orderedIDs := make([]string, 0, len(selectedSet))
			orderedLabels := make([]string, 0, len(selectedSet))
			emitted := make(map[string]struct{}, len(selectedSet))
			// Emit matched options in their canonical option-definition order.
			for _, opt := range stored.Options {
				if _, picked := selectedSet[opt.ID]; !picked {
					continue
				}
				if _, dup := emitted[opt.ID]; dup {
					continue
				}
				emitted[opt.ID] = struct{}{}
				orderedIDs = append(orderedIDs, opt.ID)
				if opt.Label != "" {
					orderedLabels = append(orderedLabels, opt.Label)
				} else {
					orderedLabels = append(orderedLabels, opt.ID)
				}
			}
			// Preserve any non-cataloged option IDs verbatim as fallback.
			for _, rawID := range dec.SelectedOptionIDs {
				trimmedID := strings.TrimSpace(rawID)
				if trimmedID == "" {
					continue
				}
				if _, dup := emitted[trimmedID]; dup {
					continue
				}
				emitted[trimmedID] = struct{}{}
				orderedIDs = append(orderedIDs, trimmedID)
				orderedLabels = append(orderedLabels, trimmedID)
			}
			out.SelectedOptionIDs = orderedIDs
			out.SelectedLabels = orderedLabels
			out.SelectedOptionID = orderedIDs[0]
			joinedLabels := strings.Join(orderedLabels, ", ")
			out.SelectedLabel = joinedLabels
			out.Choice = joinedLabels
			// Keep Note only when it supplements an option selection without matching the label.
			if trimmedNote != "" && !strings.EqualFold(trimmedNote, strings.TrimSpace(out.SelectedLabel)) {
				out.Note = trimmedNote
			}
			if res.Item.State == StateResolved && !stored.MultiSelect && len(orderedIDs) == 1 {
				isBool, boolVal := classifyBooleanChoiceOptions(stored.Options, out.SelectedLabel)
				out.HasBooleanApproval = isBool
				out.BooleanApproved = boolVal
			}
		}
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

type soulEditResolutionNormalized struct {
	Kind      string            `json:"kind"`
	Decision  string            `json:"decision"`
	Force     bool              `json:"force,omitempty"`
	NewSHA256 *string           `json:"new_sha256,omitempty"`
	Note      *string           `json:"note,omitempty"`
	Outcome   ResolutionOutcome `json:"outcome"`
}

type botOfferResolutionNormalized struct {
	Kind                string            `json:"kind"`
	Decision            string            `json:"decision"`
	Status              string            `json:"status,omitempty"`
	CreatedBotID        *string           `json:"created_bot_id,omitempty"`
	CreatedBotName      *string           `json:"created_bot_name,omitempty"`
	CreatedBotAvatarRef *string           `json:"created_bot_avatar_ref,omitempty"`
	Reason              *string           `json:"reason,omitempty"`
	Note                *string           `json:"note,omitempty"`
	Outcome             ResolutionOutcome `json:"outcome"`
}

type peerAskResolutionNormalized struct {
	Kind          string            `json:"kind"`
	Decision      string            `json:"decision"`
	RememberScope string            `json:"remember_scope,omitempty"`
	Note          *string           `json:"note,omitempty"`
	Outcome       ResolutionOutcome `json:"outcome"`
}
