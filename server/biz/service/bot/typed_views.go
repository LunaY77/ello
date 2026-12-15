package bot

import (
	"context"
	"encoding/json"
)

// FolderListView wraps sidebar Bot folders for GET /v1/bot-folders and reorder.
type FolderListView struct {
	Items []FolderView `json:"items"`
}

// ProjectGrantListView wraps Bot-Project access grants for GET /v1/bots/:bot_id/projects.
type ProjectGrantListView struct {
	Items []ProjectGrant `json:"items"`
}

// MemoryTidyTriggerView is returned with HTTP 202 Accepted when starting a memory tidy run.
type MemoryTidyTriggerView struct {
	TidyRunID string           `json:"tidy_run_id"`
	BotID     string           `json:"bot_id"`
	Status    MemoryTidyStatus `json:"status"`
}

// InboxResolveView is the HTTP response for POST /v1/inbox/:item_id/resolve.
type InboxResolveView struct {
	InboxResolutionResult
	ResumedVia string `json:"resumed_via"`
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

// ChoiceInboxInput captures strongly typed parameters for creating a choice Inbox card.
type ChoiceInboxInput struct {
	ID          string
	BotID       string
	SessionID   *string
	RunID       *string
	Title       string
	Summary     string
	Question    string
	MultiSelect bool
	Options     []ChoiceOption
	AllowNote   bool
}

// CreateChoiceItem creates a validated "choice" Inbox item from strongly typed fields.
func (s *InboxService) CreateChoiceItem(ctx context.Context, in ChoiceInboxInput) (*InboxItemView, error) {
	allowNote := in.AllowNote
	payload, err := structToCanonicalMap(choiceInboxPayload{
		Question:    in.Question,
		MultiSelect: in.MultiSelect,
		Options:     in.Options,
		AllowNote:   &allowNote,
	})
	if err != nil {
		return nil, err
	}
	return s.CreateItem(ctx, CreateInboxItemInput{
		ID:        in.ID,
		Kind:      InboxKindChoice,
		BotID:     in.BotID,
		SessionID: in.SessionID,
		RunID:     in.RunID,
		Title:     in.Title,
		Summary:   in.Summary,
		Payload:   payload,
	})
}

// AskUserResult is the response returned by POST /internal/v1/ask.
type AskUserResult struct {
	OK          bool    `json:"ok"`
	InboxItemID string  `json:"inbox_item_id"`
	Status      string  `json:"status"`
	Approved    *bool   `json:"approved"`
	Choice      *string `json:"choice"`
	Note        *string `json:"note"`
}

type decodedChoiceResolution struct {
	SelectedOptionIDs []string `json:"selected_option_ids"`
	Note              string   `json:"note"`
}

// ExtractChoiceOutcome reads the resolved approval state, human-readable choice
// label, and optional note from a resolved "choice" InboxResolutionResult.
func ExtractChoiceOutcome(res *InboxResolutionResult) (approved bool, choice, note string) {
	if res == nil {
		return false, "", ""
	}
	approved = res.Item.State == InboxStateResolved
	var dec decodedChoiceResolution
	if raw, err := json.Marshal(res.Resolution); err == nil {
		_ = json.Unmarshal(raw, &dec)
	}
	note = dec.Note
	if len(dec.SelectedOptionIDs) > 0 && dec.SelectedOptionIDs[0] != "" {
		optID := dec.SelectedOptionIDs[0]
		choice = optID
		var stored choiceInboxPayload
		if raw, err := json.Marshal(res.Item.Payload); err == nil && json.Unmarshal(raw, &stored) == nil {
			for _, opt := range stored.Options {
				if opt.ID == optID && opt.Label != "" {
					choice = opt.Label
					break
				}
			}
		}
	}
	return approved, choice, note
}

// Redact scrubs string values in Data using fn without mutating non-string entries.
func (r *InternalMemoryReadResult) Redact(fn func(string) string) {
	if r == nil || fn == nil || r.Data == nil {
		return
	}
	for k, v := range r.Data {
		if str, ok := v.(string); ok {
			r.Data[k] = fn(str)
		}
	}
}

// Redact scrubs string values in Data using fn without mutating non-string entries.
func (r *InternalMemoryWriteResult) Redact(fn func(string) string) {
	if r == nil || fn == nil || r.Data == nil {
		return
	}
	for k, v := range r.Data {
		if str, ok := v.(string); ok {
			r.Data[k] = fn(str)
		}
	}
}
