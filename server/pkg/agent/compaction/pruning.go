package compaction

import (
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	// PruneResultChars is the threshold above which older tool outputs are pruned.
	PruneResultChars = 2000
	// PruneHeadChars is the leading rune count preserved when pruning a tool output.
	PruneHeadChars = 300
	// PruneTailChars is the trailing rune count preserved when pruning a tool output.
	PruneTailChars = 1200
	// PrunedImageNotice replaces pruned image blocks in older tool messages.
	PrunedImageNotice = "[Earlier image pruned. Read the file again if you need to see it.]"
)

// Prunable reports whether PruneMessage would shrink msg (snapshots, tool images,
// or tool outputs exceeding PruneResultChars).
func Prunable(msg agent.Message) bool {
	if (msg.Role == agent.RoleTool || msg.Role == agent.RoleUser) && hasSnapshotPart(msg.Parts) {
		return true
	}
	if msg.Role != agent.RoleTool {
		return false
	}
	if hasImagePart(msg.Parts) {
		return true
	}
	return len([]rune(msg.Text())) > PruneResultChars
}

// PruneMessage returns a deterministic, byte-stable pruned view of msg so KV
// cache prefixes remain identical across subsequent model turns.
func PruneMessage(msg agent.Message) agent.Message {
	if !Prunable(msg) {
		return msg
	}
	folded := pruneSnapshots(msg)
	if folded.Role != agent.RoleTool {
		return folded
	}
	text := folded.Text()
	pruned := pruneText(text, folded.Outcome, folded.Metadata)
	if len(folded.Parts) == 0 {
		return folded.WithContent(pruned)
	}
	images := countImageParts(folded.Parts)
	if pruned != text {
		parts := make([]agent.ContentPart, 0, 1+images)
		parts = append(parts, agent.ContentPart{Type: agent.PartTypeText, Text: pruned})
		for range images {
			parts = append(parts, agent.ContentPart{Type: agent.PartTypeText, Text: PrunedImageNotice})
		}
		return folded.WithParts(parts)
	}
	parts := make([]agent.ContentPart, 0, len(folded.Parts))
	for _, p := range folded.Parts {
		if p.Type == agent.PartTypeImage {
			parts = append(parts, agent.ContentPart{Type: agent.PartTypeText, Text: PrunedImageNotice})
		} else {
			parts = append(parts, p)
		}
	}
	return folded.WithParts(parts)
}

// ChoosePruneMark scans backwards from the end of history to preserve at least
// keepRecentTokens of recent unpruned history, never retreating past start.
func ChoosePruneMark(history []agent.Message, start, keepRecentTokens int) int {
	if start < 0 {
		start = 0
	}
	if start >= len(history) {
		return len(history)
	}
	idx := len(history)
	kept := 0
	for idx > start && kept < keepRecentTokens {
		idx--
		kept += EstimateMessages(history[idx:idx+1], nil, 1.0)
	}
	if kept >= keepRecentTokens {
		return idx
	}
	return start
}

// PruneSavings estimates tokens saved by advancing the prune watermark from oldMark to newMark.
func PruneSavings(history []agent.Message, start, oldMark, newMark int) int {
	from := max(start, oldMark)
	if newMark <= from || from >= len(history) {
		return 0
	}
	to := min(newMark, len(history))
	window := history[from:to]
	pruned := make([]agent.Message, len(window))
	for i, m := range window {
		pruned[i] = PruneMessage(m)
	}
	return max(0, EstimateMessages(window, nil, 1.0)-EstimateMessages(pruned, nil, 1.0))
}

// NewlyPruned counts how many messages in history[max(start, oldMark):newMark] are prunable.
func NewlyPruned(history []agent.Message, start, oldMark, newMark int) int {
	from := max(start, oldMark)
	if newMark <= from || from >= len(history) {
		return 0
	}
	to := min(newMark, len(history))
	count := 0
	for _, m := range history[from:to] {
		if Prunable(m) {
			count++
		}
	}
	return count
}

func pruneSnapshots(msg agent.Message) agent.Message {
	if !hasSnapshotPart(msg.Parts) {
		return msg
	}
	parts := make([]agent.ContentPart, 0, len(msg.Parts))
	for _, p := range msg.Parts {
		if p.Type == agent.PartTypeSnapshot {
			summary := p.Summary
			if summary == "" {
				summary = "[Snapshot pruned]"
			}
			parts = append(parts, agent.ContentPart{Type: agent.PartTypeText, Text: summary})
			continue
		}
		parts = append(parts, p)
	}
	return msg.WithParts(parts)
}

func pruneText(text string, outcome agent.ToolOutcome, meta map[string]any) string {
	runes := []rune(text)
	if len(runes) <= PruneResultChars {
		return text
	}
	lines := strings.Count(text, "\n") + 1
	outcomeStr := string(outcome)
	if outcomeStr == "" {
		outcomeStr = "unknown"
	}
	parts := []string{
		fmt.Sprintf("outcome=%s", outcomeStr),
		fmt.Sprintf("lines=%d", lines),
		fmt.Sprintf("chars=%d", len(runes)),
	}
	if p, ok := meta["path"].(string); ok && p != "" {
		parts = append(parts, "path="+p)
	}
	if code, ok := extractInt(meta, "exit_code"); ok {
		parts = append(parts, fmt.Sprintf("exit_code=%d", code))
	}
	header := fmt.Sprintf("[Pruned tool output: %s]", strings.Join(parts, ", "))
	omitted := len(runes) - PruneHeadChars - PruneTailChars
	return fmt.Sprintf(
		"%s\n%s\n[... %d middle chars omitted; kept first %d and last %d chars ...]\n%s",
		header,
		string(runes[:PruneHeadChars]),
		omitted,
		PruneHeadChars,
		PruneTailChars,
		string(runes[len(runes)-PruneTailChars:]),
	)
}

func hasSnapshotPart(parts []agent.ContentPart) bool {
	for _, p := range parts {
		if p.Type == agent.PartTypeSnapshot {
			return true
		}
	}
	return false
}

func hasImagePart(parts []agent.ContentPart) bool {
	for _, p := range parts {
		if p.Type == agent.PartTypeImage {
			return true
		}
	}
	return false
}

func countImageParts(parts []agent.ContentPart) int {
	n := 0
	for _, p := range parts {
		if p.Type == agent.PartTypeImage {
			n++
		}
	}
	return n
}

func extractInt(meta map[string]any, key string) (int, bool) {
	if meta == nil {
		return 0, false
	}
	switch v := meta[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}
