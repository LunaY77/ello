package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/loop"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type storedRecordItemEnvelope struct {
	Item *storedRecordItemBody `json:"item"`
	Meta *storedRecordItemMeta `json:"meta"`
}

type storedRecordItemBody struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Output    json.RawMessage `json:"output"`
}

type storedRecordItemMeta struct {
	Outcome string `json:"outcome"`
}

type storedRecordPart struct {
	Text    json.RawMessage `json:"text"`
	Refusal json.RawMessage `json:"refusal"`
}

// loadSessionHistory reads active-branch Records v4 items via session_nodes and
// reconstructs portable agent.Message turns for the next Native ReAct run.
func (a *NativeAdapter) loadSessionHistory(ctx context.Context, req RunRequest) []agent.Message {
	if a.db == nil || a.journal == nil || strings.TrimSpace(req.SessionID) == "" {
		return nil
	}
	sn := a.db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(req.SessionID), sn.IsOnActiveBranch.Eq(1), sn.Kind.Eq(journal.KindItem)).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil || len(nodes) == 0 {
		return nil
	}
	currentInputIDs := make(map[string]struct{}, len(req.Inputs))
	for _, inp := range req.Inputs {
		if inp.InputID != "" {
			currentInputIDs[inp.InputID] = struct{}{}
		}
	}
	for len(nodes) > 0 {
		last := nodes[len(nodes)-1]
		if last.InputID == nil {
			break
		}
		if _, dup := currentInputIDs[*last.InputID]; !dup {
			break
		}
		nodes = nodes[:len(nodes)-1]
	}
	locs := make([]journal.Location, 0, len(nodes))
	for _, n := range nodes {
		locs = append(locs, journal.LocationFromNode(n))
	}
	records, err := a.journal.ReadBatch(ctx, req.SessionID, locs)
	if err != nil {
		return nil
	}
	return recordsToAgentMessages(records)
}

// persistRunJournalItems atomically persists reasoning summaries, intermediate
// and final assistant messages, function_call invocations, and
// function_call_output results through JournalCoordinator so every item gets a
// monotonic seq, SQLite session_nodes index, and SecretRedactor scrubbing.
// It returns true when the final assistant message was already persisted.
func (a *NativeAdapter) persistRunJournalItems(
	ctx context.Context,
	req RunRequest,
	state *loop.RunState,
	defaultModel string,
	hasFileChanges bool,
	redactor *eventbus.SecretRedactor,
) bool {
	if a.journalCoord == nil || strings.TrimSpace(req.SessionID) == "" || state == nil {
		return false
	}
	rid := req.RunID
	assistantPersisted := false
	for _, msg := range state.History {
		if msg.RunID != req.RunID {
			continue
		}
		switch msg.Role {
		case agent.RoleAssistant:
			if a.persistAssistantTurn(ctx, req.SessionID, &rid, msg, defaultModel, hasFileChanges, redactor) {
				assistantPersisted = true
			}
		case agent.RoleTool:
			a.persistToolOutputTurn(ctx, req.SessionID, &rid, msg, redactor)
		}
	}
	return assistantPersisted
}

func (a *NativeAdapter) persistAssistantTurn(
	ctx context.Context,
	sessionID string,
	runID *string,
	msg agent.Message,
	defaultModel string,
	hasFileChanges bool,
	redactor *eventbus.SecretRedactor,
) bool {
	modelName := strings.TrimSpace(msg.Model)
	if modelName == "" {
		modelName = defaultModel
	}
	if reasoning := strings.TrimSpace(redactor.RedactText(msg.Reasoning)); reasoning != "" {
		_, _ = a.journalCoord.AppendReasoning(ctx, session.AppendReasoningParams{
			SessionID:   sessionID,
			SummaryText: reasoning,
			RunID:       runID,
			ResponseID:  msg.ResponseID,
			Model:       modelName,
		})
	}

	finalPersisted := false
	if text := redactor.RedactText(msg.Text()); strings.TrimSpace(text) != "" {
		_, err := a.journalCoord.AppendItem(ctx, session.AppendItemParams{
			SessionID:      sessionID,
			Role:           "assistant",
			Content:        []session.OutputContentPart{{Type: "output_text", Text: text}},
			RunID:          runID,
			ResponseID:     msg.ResponseID,
			Model:          modelName,
			Usage:          toJournalItemUsage(msg.Usage),
			HasFileChanges: hasFileChanges && len(msg.ToolCalls) == 0,
		})
		if err == nil && len(msg.ToolCalls) == 0 {
			finalPersisted = true
		}
	}

	for _, tc := range msg.ToolCalls {
		_, _ = a.journalCoord.AppendFunctionCall(ctx, session.AppendFunctionCallParams{
			SessionID:  sessionID,
			CallID:     tc.ID,
			Name:       tc.Name,
			Arguments:  redactToolArgumentsJSON(redactor, tc.Arguments),
			RunID:      runID,
			ResponseID: msg.ResponseID,
			Model:      modelName,
		})
	}
	return finalPersisted
}

func (a *NativeAdapter) persistToolOutputTurn(
	ctx context.Context,
	sessionID string,
	runID *string,
	msg agent.Message,
	redactor *eventbus.SecretRedactor,
) {
	safeOutput := redactJSONOrText(redactor, msg.Text())
	var safeMeta json.RawMessage
	if len(msg.Metadata) > 0 {
		if raw, err := json.Marshal(msg.Metadata); err == nil {
			safeMeta = session.RedactEventPayload(redactor, json.RawMessage(raw))
		}
	}
	changedFiles := msg.Outcome == agent.OutcomeSuccess && (msg.ToolName == "write" || msg.ToolName == "edit")
	_, _ = a.journalCoord.AppendFunctionCallOutput(ctx, session.AppendFunctionCallOutputParams{
		SessionID:      sessionID,
		CallID:         msg.ToolCallID,
		Output:         safeOutput,
		Outcome:        string(msg.Outcome),
		RunID:          runID,
		Metadata:       safeMeta,
		HasFileChanges: changedFiles,
	})
}

func redactToolArgumentsJSON(redactor *eventbus.SecretRedactor, rawArgs string) string {
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return "{}"
	}
	return redactJSONOrText(redactor, trimmed)
}

func redactJSONOrText(redactor *eventbus.SecretRedactor, raw string) string {
	if raw == "" || redactor == nil {
		return raw
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	if (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed)) {
		return string(session.RedactEventPayload(redactor, json.RawMessage(trimmed)))
	}
	return redactor.RedactText(raw)
}

func toJournalItemUsage(u *agent.Usage) *session.ItemUsage {
	if u == nil {
		return nil
	}
	return &session.ItemUsage{
		InputTokens:     int64(u.InputTokens),
		OutputTokens:    int64(u.OutputTokens),
		CachedTokens:    int64(u.CachedTokens),
		ReasoningTokens: int64(u.ReasoningTokens),
	}
}

func recordsToAgentMessages(records []*journal.Record) []agent.Message {
	history := make([]agent.Message, 0, len(records))
	knownCalls := make(map[string]string, 8)
	for _, rec := range records {
		history = appendStoredRecordToHistory(history, knownCalls, rec)
	}
	return history
}

func appendStoredRecordToHistory(
	history []agent.Message,
	knownCalls map[string]string,
	rec *journal.Record,
) []agent.Message {
	if rec == nil || rec.Kind != journal.KindItem || len(rec.Data) == 0 {
		return history
	}
	var env storedRecordItemEnvelope
	if err := json.Unmarshal(rec.Data, &env); err != nil || env.Item == nil {
		return history
	}
	switch env.Item.Type {
	case "message", "user_message", "assistant_message":
		return appendStoredDialogueMessage(history, env.Item)
	case "function_call":
		return appendStoredFunctionCall(history, knownCalls, env.Item)
	case "function_call_output":
		return appendStoredFunctionOutput(history, knownCalls, env.Item, env.Meta)
	default:
		return history
	}
}

func appendStoredDialogueMessage(history []agent.Message, item *storedRecordItemBody) []agent.Message {
	text := extractStoredRecordText(item.Content)
	if text == "" {
		return history
	}
	if item.Role == "user" || item.Type == "user_message" {
		return append(history, agent.NewUserMessage(text))
	}
	if item.Role == "assistant" || item.Type == "assistant_message" {
		return append(history, agent.NewAssistantMessage(text))
	}
	return history
}

func appendStoredFunctionCall(
	history []agent.Message,
	knownCalls map[string]string,
	item *storedRecordItemBody,
) []agent.Message {
	if item.CallID == "" || item.Name == "" {
		return history
	}
	call := agent.ToolCall{ID: item.CallID, Name: item.Name, Arguments: item.Arguments}
	knownCalls[item.CallID] = item.Name
	if n := len(history); n > 0 && history[n-1].Role == agent.RoleAssistant {
		history[n-1].ToolCalls = append(history[n-1].ToolCalls, call)
		return history
	}
	return append(history, agent.NewAssistantMessage("", call))
}

func appendStoredFunctionOutput(
	history []agent.Message,
	knownCalls map[string]string,
	item *storedRecordItemBody,
	meta *storedRecordItemMeta,
) []agent.Message {
	if item.CallID == "" {
		return history
	}
	toolName, ok := knownCalls[item.CallID]
	if !ok {
		return history
	}
	outcome := agent.OutcomeSuccess
	if meta != nil && meta.Outcome != "" {
		outcome = agent.ToolOutcome(meta.Outcome)
	}
	return append(history, agent.NewToolMessage(item.CallID, toolName, extractStoredRecordText(item.Output), outcome, nil))
}

func extractStoredRecordText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
		return ""
	case '[':
		var elems []json.RawMessage
		if err := json.Unmarshal(trimmed, &elems); err != nil {
			return ""
		}
		parts := make([]string, 0, len(elems))
		for _, elem := range elems {
			var p storedRecordPart
			if err := json.Unmarshal(elem, &p); err != nil {
				continue
			}
			var txt string
			if err := json.Unmarshal(p.Text, &txt); err == nil && txt != "" {
				parts = append(parts, txt)
			} else if err := json.Unmarshal(p.Refusal, &txt); err == nil && txt != "" {
				parts = append(parts, txt)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}
