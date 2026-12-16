package compaction

import (
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// SummaryPreamble introduces a compacted checkpoint summary inside the model view.
const SummaryPreamble = "This session continues from an earlier conversation. The earlier history was compacted into the summary below; the messages after it are the recent history, verbatim."

// Checkpoint records one compaction milestone: history[:FirstKept] is replaced
// by Summary plus deterministic workspace facts in the rendered context view.
type Checkpoint struct {
	Summary         string
	FirstKept       int
	FirstKeptNodeID string
	ReadFiles       []string
	ModifiedFiles   []string
	TokensBefore    int
	Usage           agent.UsageTotals
	GitHeadSHA      string
	LedgerSnapshot  string
}

// Render builds the user-role text replacing earlier history in the prompt view.
func (c Checkpoint) Render() string {
	sections := []string{SummaryPreamble, c.Summary}
	if c.LedgerSnapshot != "" {
		sections = append(sections, c.LedgerSnapshot)
	} else if len(c.ReadFiles) > 0 || len(c.ModifiedFiles) > 0 {
		var sb strings.Builder
		sb.WriteString("## Files")
		if len(c.ReadFiles) > 0 {
			sb.WriteString("\nRead:")
			for _, p := range c.ReadFiles {
				sb.WriteString("\n- ")
				sb.WriteString(p)
			}
		}
		if len(c.ModifiedFiles) > 0 {
			sb.WriteString("\nModified:")
			for _, p := range c.ModifiedFiles {
				sb.WriteString("\n- ")
				sb.WriteString(p)
			}
		}
		sections = append(sections, sb.String())
	}
	return strings.Join(sections, "\n\n")
}
