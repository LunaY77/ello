package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
)

// ItemUsage records per-item token counts persisted in Records v4 item metadata.
type ItemUsage struct {
	InputTokens     int64 `json:"input_tokens,omitempty"`
	OutputTokens    int64 `json:"output_tokens,omitempty"`
	CachedTokens    int64 `json:"cached_tokens,omitempty"`
	ReasoningTokens int64 `json:"reasoning_tokens,omitempty"`
}

// OutputContentPart represents one structured content fragment inside an
// assistant message item ("output_text" or "refusal").
type OutputContentPart struct {
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type inputTextContentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type reasoningSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type messageJournalItem struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	ID      string `json:"id,omitempty"`
	Content any    `json:"content"`
}

type reasoningJournalItem struct {
	Type             string                 `json:"type"`
	ID               string                 `json:"id,omitempty"`
	Summary          []reasoningSummaryPart `json:"summary"`
	EncryptedContent *string                `json:"encrypted_content,omitempty"`
}

type functionCallJournalItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type functionCallOutputJournalItem struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output any    `json:"output"`
}

type journalItemMeta struct {
	At         string          `json:"at"`
	RunID      string          `json:"run_id,omitempty"`
	InputID    string          `json:"input_id,omitempty"`
	Event      json.RawMessage `json:"event,omitempty"`
	ResponseID string          `json:"response_id,omitempty"`
	Model      string          `json:"model,omitempty"`
	Usage      *ItemUsage      `json:"usage,omitempty"`
	Outcome    string          `json:"outcome,omitempty"`
	Metadata   any             `json:"metadata,omitempty"`
}

type journalItemRecordData struct {
	Item any             `json:"item"`
	Meta journalItemMeta `json:"meta"`
}

// AppendItemParams specifies fields for appending a dialogue message item record.
type AppendItemParams struct {
	SessionID         string
	Role              string
	ItemID            string
	Content           any
	Refusal           string
	Event             json.RawMessage
	ResponseID        string
	Model             string
	Usage             *ItemUsage
	Metadata          any
	ReplyToNodeID     *string
	RunID             *string
	InputID           *string
	SourceKind        *string
	SourceConnectorID *string
	GitCheckpointRef  *string
	HasFileChanges    bool
	HasImages         bool
}

// AppendReasoningParams specifies fields for appending a reasoning summary item.
type AppendReasoningParams struct {
	SessionID        string
	ItemID           string
	SummaryText      string
	EncryptedContent *string
	RunID            *string
	ResponseID       string
	Model            string
	Metadata         any
}

// AppendFunctionCallParams specifies fields for appending a function_call item.
type AppendFunctionCallParams struct {
	SessionID  string
	CallID     string
	Name       string
	Arguments  string
	RunID      *string
	ResponseID string
	Model      string
	Metadata   any
}

// AppendFunctionCallOutputParams specifies fields for appending a function_call_output item.
type AppendFunctionCallOutputParams struct {
	SessionID      string
	CallID         string
	Output         any
	Outcome        string
	RunID          *string
	ResponseID     string
	Metadata       any
	HasFileChanges bool
}

// AppendItem appends a Records v4 KindItem dialogue message record to the
// session journal and atomically updates session_nodes and session head/seq.
// Both user and assistant messages always persist with item.type = "message"
// and structured content arrays matching the transcript replay protocol.
func (j *JournalCoordinator) AppendItem(ctx context.Context, p AppendItemParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	meta := buildJournalItemMeta(now, p.RunID, p.InputID, p.Event, p.ResponseID, p.Model, p.Usage, "", p.Metadata)

	var content any
	switch p.Role {
	case "user":
		content = normalizeUserItemContent(p.Content)
	case "assistant":
		content = normalizeAssistantItemContent(p.Content, p.Refusal)
	default:
		content = p.Content
	}

	nested := journalItemRecordData{
		Item: messageJournalItem{
			Type:    "message",
			Role:    p.Role,
			ID:      p.ItemID,
			Content: content,
		},
		Meta: meta,
	}
	raw, err := marshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal item record data: %w", err)
	}
	role := p.Role
	tokEst := int64((len(raw) + 3) / 4)
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:         p.SessionID,
		Kind:              journal.KindItem,
		Role:              &role,
		ReplyToNodeID:     p.ReplyToNodeID,
		RunID:             p.RunID,
		InputID:           p.InputID,
		SourceKind:        p.SourceKind,
		SourceConnectorID: p.SourceConnectorID,
		GitCheckpointRef:  p.GitCheckpointRef,
		HasFileChanges:    p.HasFileChanges,
		HasImages:         p.HasImages,
		TokenEstimate:     tokEst,
		OnActiveBranch:    true,
		AdvanceHead:       true,
		CreatedAt:         now,
		Data:              json.RawMessage(raw),
	})
}

// AppendReasoning appends a Records v4 reasoning summary item on the active branch.
func (j *JournalCoordinator) AppendReasoning(ctx context.Context, p AppendReasoningParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	summary := make([]reasoningSummaryPart, 0, 1)
	if strings.TrimSpace(p.SummaryText) != "" {
		summary = append(summary, reasoningSummaryPart{
			Type: "summary_text",
			Text: p.SummaryText,
		})
	}
	nested := journalItemRecordData{
		Item: reasoningJournalItem{
			Type:             "reasoning",
			ID:               p.ItemID,
			Summary:          summary,
			EncryptedContent: p.EncryptedContent,
		},
		Meta: buildJournalItemMeta(now, p.RunID, nil, nil, p.ResponseID, p.Model, nil, "", p.Metadata),
	}
	raw, err := marshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal reasoning record data: %w", err)
	}
	role := "assistant"
	tokEst := int64((len(raw) + 3) / 4)
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      p.SessionID,
		Kind:           journal.KindItem,
		Role:           &role,
		RunID:          p.RunID,
		TokenEstimate:  tokEst,
		OnActiveBranch: true,
		AdvanceHead:    true,
		CreatedAt:      now,
		Data:           json.RawMessage(raw),
	})
}

// AppendFunctionCall appends a Records v4 function_call item on the active branch.
func (j *JournalCoordinator) AppendFunctionCall(ctx context.Context, p AppendFunctionCallParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	args := p.Arguments
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	nested := journalItemRecordData{
		Item: functionCallJournalItem{
			Type:      "function_call",
			CallID:    p.CallID,
			Name:      p.Name,
			Arguments: args,
		},
		Meta: buildJournalItemMeta(now, p.RunID, nil, nil, p.ResponseID, p.Model, nil, "", p.Metadata),
	}
	raw, err := marshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal function_call record data: %w", err)
	}
	role := "assistant"
	tokEst := int64((len(raw) + 3) / 4)
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      p.SessionID,
		Kind:           journal.KindItem,
		Role:           &role,
		RunID:          p.RunID,
		TokenEstimate:  tokEst,
		OnActiveBranch: true,
		AdvanceHead:    true,
		CreatedAt:      now,
		Data:           json.RawMessage(raw),
	})
}

// AppendFunctionCallOutput appends a Records v4 function_call_output item on the
// active branch, indexing it in session_nodes with monotonic seq.
func (j *JournalCoordinator) AppendFunctionCallOutput(ctx context.Context, p AppendFunctionCallOutputParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	outVal := p.Output
	if outVal == nil {
		outVal = ""
	}
	outcome := normalizeJournalToolOutcome(p.Outcome)
	nested := journalItemRecordData{
		Item: functionCallOutputJournalItem{
			Type:   "function_call_output",
			CallID: p.CallID,
			Output: outVal,
		},
		Meta: buildJournalItemMeta(now, p.RunID, nil, nil, p.ResponseID, "", nil, outcome, p.Metadata),
	}
	raw, err := marshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal function_call_output record data: %w", err)
	}
	role := "tool"
	tokEst := int64((len(raw) + 3) / 4)
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      p.SessionID,
		Kind:           journal.KindItem,
		Role:           &role,
		RunID:          p.RunID,
		HasFileChanges: p.HasFileChanges,
		TokenEstimate:  tokEst,
		OnActiveBranch: true,
		AdvanceHead:    true,
		CreatedAt:      now,
		Data:           json.RawMessage(raw),
	})
}

func buildJournalItemMeta(
	at string,
	runID, inputID *string,
	event json.RawMessage,
	responseID, modelName string,
	usage *ItemUsage,
	outcome string,
	metadata any,
) journalItemMeta {
	meta := journalItemMeta{
		At:         at,
		ResponseID: responseID,
		Model:      modelName,
		Usage:      usage,
		Outcome:    outcome,
		Metadata:   metadata,
	}
	if runID != nil && *runID != "" {
		meta.RunID = *runID
	}
	if inputID != nil && *inputID != "" {
		meta.InputID = *inputID
	}
	if len(event) > 0 && json.Valid(event) {
		meta.Event = cloneRawJSON(event)
	}
	return meta
}

func normalizeUserItemContent(content any) any {
	switch v := content.(type) {
	case nil:
		return []inputTextContentPart{}
	case string:
		if v == "" {
			return []inputTextContentPart{}
		}
		return []inputTextContentPart{{Type: "input_text", Text: v}}
	case []json.RawMessage:
		if len(v) == 0 {
			return []inputTextContentPart{}
		}
		return v
	case []inputTextContentPart:
		if len(v) == 0 {
			return []inputTextContentPart{}
		}
		return v
	default:
		return content
	}
}

func normalizeAssistantItemContent(content any, refusal string) []OutputContentPart {
	if strings.TrimSpace(refusal) != "" {
		return []OutputContentPart{{Type: "refusal", Refusal: refusal}}
	}
	switch v := content.(type) {
	case nil:
		return []OutputContentPart{}
	case []OutputContentPart:
		if v == nil {
			return []OutputContentPart{}
		}
		return v
	case string:
		if v == "" {
			return []OutputContentPart{}
		}
		return []OutputContentPart{{Type: "output_text", Text: v}}
	default:
		if raw, err := json.Marshal(v); err == nil {
			var parts []OutputContentPart
			if err := json.Unmarshal(raw, &parts); err == nil && len(parts) > 0 {
				return parts
			}
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && s != "" {
				return []OutputContentPart{{Type: "output_text", Text: s}}
			}
		}
		return []OutputContentPart{}
	}
}

func normalizeJournalToolOutcome(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error", "denied", "cancelled", "canceled":
		return "failed"
	case "retry":
		return "retry"
	default:
		return "success"
	}
}
