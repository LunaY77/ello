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
)

const diffContextLines = 3

// DiffHunk represents one unified-diff hunk with 1-based line numbers.
type DiffHunk struct {
	OldStart int      `json:"old_start"`
	OldLines int      `json:"old_lines"`
	NewStart int      `json:"new_start"`
	NewLines int      `json:"new_lines"`
	Lines    []string `json:"lines"`
}

// ComputeDiffHunks builds unified-diff hunks comparing oldText and newText.
func ComputeDiffHunks(oldText, newText string) []DiffHunk {
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)
	ops := computeLineDiff(oldLines, newLines)
	if len(ops) == 0 {
		return nil
	}
	return groupDiffHunks(ops)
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

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
	oldN int
	newN int
}

func computeLineDiff(a, b []string) []diffOp {
	// Trim common prefix and suffix so LCS stays small and fast on large files.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	aEnd, bEnd := len(a), len(b)
	for aEnd > prefix && bEnd > prefix && a[aEnd-1] == b[bEnd-1] {
		aEnd--
		bEnd--
	}
	if prefix == aEnd && prefix == bEnd {
		return nil
	}

	var ops []diffOp
	for i := range prefix {
		ops = append(ops, diffOp{kind: ' ', text: a[i], oldN: i + 1, newN: i + 1})
	}
	midA, midB := a[prefix:aEnd], b[prefix:bEnd]
	if len(midA)*len(midB) > 250000 {
		// Linear fallback for massive dissimilar edits to avoid quadratic memory.
		for i, l := range midA {
			ops = append(ops, diffOp{kind: '-', text: l, oldN: prefix + i + 1, newN: prefix + 1})
		}
		for j, l := range midB {
			ops = append(ops, diffOp{kind: '+', text: l, oldN: aEnd + 1, newN: prefix + j + 1})
		}
	} else {
		ops = append(ops, lcsDiff(midA, midB, prefix+1, prefix+1)...)
	}
	for i := 0; i < len(a)-aEnd; i++ {
		ops = append(ops, diffOp{kind: ' ', text: a[aEnd+i], oldN: aEnd + i + 1, newN: bEnd + i + 1})
	}
	return ops
}

func lcsDiff(a, b []string, oldBase, newBase int) []diffOp {
	m, n := len(a), len(b)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < m && j < n {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', text: a[i], oldN: oldBase + i, newN: newBase + j})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{kind: '-', text: a[i], oldN: oldBase + i, newN: newBase + j})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', text: b[j], oldN: oldBase + i, newN: newBase + j})
			j++
		}
	}
	for ; i < m; i++ {
		ops = append(ops, diffOp{kind: '-', text: a[i], oldN: oldBase + i, newN: newBase + j})
	}
	for ; j < n; j++ {
		ops = append(ops, diffOp{kind: '+', text: b[j], oldN: oldBase + i, newN: newBase + j})
	}
	return ops
}

func groupDiffHunks(ops []diffOp) []DiffHunk {
	var changedIdx []int
	for i, op := range ops {
		if op.kind != ' ' {
			changedIdx = append(changedIdx, i)
		}
	}
	if len(changedIdx) == 0 {
		return nil
	}

	var hunks []DiffHunk
	start := max(0, changedIdx[0]-diffContextLines)
	end := min(len(ops), changedIdx[0]+diffContextLines+1)
	for _, idx := range changedIdx[1:] {
		nextStart := max(0, idx-diffContextLines)
		nextEnd := min(len(ops), idx+diffContextLines+1)
		if nextStart <= end {
			end = nextEnd
			continue
		}
		hunks = append(hunks, buildHunk(ops[start:end]))
		start, end = nextStart, nextEnd
	}
	hunks = append(hunks, buildHunk(ops[start:end]))
	return hunks
}

func buildHunk(slice []diffOp) DiffHunk {
	h := DiffHunk{
		OldStart: slice[0].oldN,
		NewStart: slice[0].newN,
		Lines:    make([]string, 0, len(slice)),
	}
	for _, op := range slice {
		h.Lines = append(h.Lines, string(op.kind)+op.text)
		if op.kind != '+' {
			h.OldLines++
		}
		if op.kind != '-' {
			h.NewLines++
		}
	}
	if h.OldLines == 0 && h.OldStart > 0 {
		h.OldStart--
	}
	if h.NewLines == 0 && h.NewStart > 0 {
		h.NewStart--
	}
	return h
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	return strings.Split(norm, "\n")
}
