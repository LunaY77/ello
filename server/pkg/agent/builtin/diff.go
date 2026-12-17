// Package builtin provides the domain-agnostic built-in Agent tools (read,
// write, edit, glob, grep, bash, bash_output, memory_read/write/delete,
// plan_update, skill, spawn_subagent, task_status/wait/cancel, and web_search)
// hardened with Go 1.25 os.OpenRoot sandboxing, Windows NTFS Junction guards,
// proc.TreeGuard process-tree cleanup, SecretRedactor scrubbing, and
// netguard.ValidateOutboundURL SSRF protection.
package builtin

import (
	"fmt"
	"strings"

	"github.com/aymanbagabas/go-udiff"
)

const diffContextLines = udiff.DefaultContextLines

// DiffHunk represents one unified-diff hunk with 1-based line numbers.
type DiffHunk struct {
	OldStart int      `json:"old_start"`
	OldLines int      `json:"old_lines"`
	NewStart int      `json:"new_start"`
	NewLines int      `json:"new_lines"`
	Lines    []string `json:"lines"`
}

// ComputeDiffHunks builds unified-diff hunks comparing oldText and newText
// using github.com/aymanbagabas/go-udiff (Myers O(ND) diff with context grouping).
func ComputeDiffHunks(oldText, newText string) []DiffHunk {
	oldNorm := normalizeDiffText(oldText)
	newNorm := normalizeDiffText(newText)
	if oldNorm == newNorm {
		return nil
	}

	edits := udiff.Lines(oldNorm, newNorm)
	if len(edits) == 0 {
		return nil
	}
	unified, err := udiff.ToUnifiedDiff("a", "b", oldNorm, edits, diffContextLines)
	if err != nil || len(unified.Hunks) == 0 {
		return nil
	}

	hunks := make([]DiffHunk, 0, len(unified.Hunks))
	for _, uh := range unified.Hunks {
		h := DiffHunk{
			OldStart: uh.FromLine,
			NewStart: uh.ToLine,
			Lines:    make([]string, 0, len(uh.Lines)),
		}
		for _, line := range uh.Lines {
			text := strings.TrimSuffix(line.Content, "\n")
			switch line.Kind {
			case udiff.Delete:
				h.Lines = append(h.Lines, "-"+text)
				h.OldLines++
			case udiff.Insert:
				h.Lines = append(h.Lines, "+"+text)
				h.NewLines++
			default:
				h.Lines = append(h.Lines, " "+text)
				h.OldLines++
				h.NewLines++
			}
		}
		if h.OldLines == 0 && h.OldStart > 0 {
			h.OldStart--
		}
		if h.NewLines == 0 && h.NewStart > 0 {
			h.NewStart--
		}
		hunks = append(hunks, h)
	}
	return hunks
}

// ChangedLineCounts returns the total added and removed lines across hunks.
func ChangedLineCounts(hunks []DiffHunk) (added, removed int) {
	for _, h := range hunks {
		for _, line := range h.Lines {
			if strings.HasPrefix(line, "+") {
				added++
			} else if strings.HasPrefix(line, "-") {
				removed++
			}
		}
	}
	return added, removed
}

// FormatUnifiedDiff renders hunks in standard unified diff notation.
func FormatUnifiedDiff(path string, hunks []DiffHunk) string {
	if len(hunks) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n", path, path)
	for _, h := range hunks {
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, l := range h.Lines {
			sb.WriteString(l)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// normalizeDiffText normalizes CRLF to LF and ensures non-empty text ends with
// a trailing newline so udiff.Lines compares whole lines consistently.
func normalizeDiffText(s string) string {
	if s == "" {
		return ""
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasSuffix(norm, "\n") {
		norm += "\n"
	}
	return norm
}

// splitLines splits text into normalized LF-separated lines without a trailing
// empty element caused by a final newline.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	return strings.Split(norm, "\n")
}
