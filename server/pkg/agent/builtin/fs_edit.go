package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

const (
	snippetContextLines  = 4
	maxSimilarCandidates = 3
)

var editSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "file_path": {"type": "string", "minLength": 1, "description": "Path of the file, absolute or relative to workspace root"},
    "old_string": {"type": "string", "minLength": 1, "description": "Exact text to replace"},
    "new_string": {"type": "string", "description": "Replacement text; must differ from old_string"},
    "replace_all": {"type": "boolean", "description": "Replace every occurrence instead of requiring uniqueness"}
  },
  "required": ["file_path", "old_string", "new_string"],
  "additionalProperties": false
}`)

type editArgs struct {
	FilePath   string `json:"file_path"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	ReplaceAll bool   `json:"replace_all"`
}

type lineMatch struct {
	startLine   int
	endLine     int
	indentDelta int
}

// EditTool performs 4-level deterministic string replacement inside an
// os.OpenRoot sandbox with FileState protection and unified diff previews.
type EditTool struct {
	rootDir   string
	fileState *tool.FileState
}

// NewEditTool constructs an EditTool confined to rootDir.
func NewEditTool(rootDir string, fileState *tool.FileState) *EditTool {
	return &EditTool{rootDir: rootDir, fileState: fileState}
}

// Name returns "edit".
func (t *EditTool) Name() string { return "edit" }

// Description describes the edit tool contract.
func (t *EditTool) Description() string {
	return "Replace text in a previously read file with deterministic fallback for trailing whitespace or unique uniform indentation offset, returning unified diff metadata and a numbered snippet."
}

// Schema returns the JSON Schema for edit arguments.
func (t *EditTool) Schema() json.RawMessage { return editSchema }

// ReadOnly returns false.
func (t *EditTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *EditTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *EditTool) Timeout() time.Duration { return 0 }

// TargetPath exposes the target file path for per-path Scheduler locking.
func (t *EditTool) TargetPath(rawArgs json.RawMessage) string {
	var a editArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return ""
	}
	return a.FilePath
}

// Display formats a concise label for edit calls.
func (t *EditTool) Display(rawArgs json.RawMessage) tool.Display {
	var a editArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Edit"}
	}
	return tool.Display{Title: "Edit", Summary: a.FilePath}
}

// Execute validates FileState, applies 4-level replacement, writes back, and returns diff + snippet.
func (t *EditTool) Execute(_ context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args editArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid edit arguments", err)
	}
	if args.OldString == "" {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "old_string must not be empty. Use write to create a file.")
	}
	if args.OldString == args.NewString {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, "new_string must differ from old_string")
	}

	sb, err := pathguard.Open(t.rootDir)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, "invalid workspace root", err)
	}
	defer func() { _ = sb.Close() }()

	relSlash, absPath, err := sb.Resolve(args.FilePath, false)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, err.Error(), err)
	}
	rawBytes, info, err := sb.ReadFile(relSlash)
	if err != nil {
		return tool.Result{}, mapFileError(relSlash, err)
	}
	if err := t.fileState.Check(absPath, relSlash, info.ModTime(), rawBytes); err != nil {
		return tool.Result{}, err
	}

	content := string(rawBytes)
	edited, replacements, firstPos, appliedNew, err := applyEdit(content, args.OldString, args.NewString, args.ReplaceAll, relSlash)
	if err != nil {
		return tool.Result{}, err
	}
	editedBytes := []byte(edited)
	newInfo, err := sb.WriteFile(relSlash, editedBytes, 0o644)
	if err != nil {
		return tool.Result{}, mapFileError(relSlash, err)
	}
	t.fileState.Record(absPath, newInfo.ModTime(), editedBytes)

	hunks := ComputeDiffHunks(content, edited)
	added, removed := ChangedLineCounts(hunks)
	plural := ""
	if replacements > 1 {
		plural = "s"
	}
	snippet := renderSnippet(edited, firstPos, appliedNew)
	diffPreview := FormatUnifiedDiff(relSlash, hunks)
	return tool.Result{
		Content: fmt.Sprintf("Edited %s: replaced %d occurrence%s.\n%s", relSlash, replacements, plural, snippet),
		Metadata: map[string]any{
			"path":         relSlash,
			"replacements": replacements,
			"patch":        hunks,
			"diff":         diffPreview,
		},
		Summary: fmt.Sprintf("+%d -%d", added, removed),
	}, nil
}

func applyEdit(content, oldStr, newStr string, replaceAll bool, display string) (string, int, int, string, error) {
	oldNorm, newNorm := matchNewlines(content, oldStr, newStr)

	// Level 1: exact substring match.
	if positions := findAllPositions(content, oldNorm); len(positions) > 0 {
		if len(positions) > 1 && !replaceAll {
			return "", 0, 0, "", multiMatchError(display, positionsToLines(content, positions))
		}
		if replaceAll {
			return strings.ReplaceAll(content, oldNorm, newNorm), len(positions), positions[0], newNorm, nil
		}
		return strings.Replace(content, oldNorm, newNorm, 1), 1, positions[0], newNorm, nil
	}

	// Level 2: trailing-whitespace normalized line match.
	if matches := findRstripMatches(content, oldNorm); len(matches) > 0 {
		if len(matches) > 1 && !replaceAll {
			return "", 0, 0, "", multiMatchError(display, matchStartLines(matches))
		}
		targets := matches
		if !replaceAll {
			targets = matches[:1]
		}
		edited, firstPos := replaceLineRanges(content, targets, newNorm)
		return edited, len(targets), firstPos, newNorm, nil
	}

	// Level 3: unique uniform space-indentation offset match.
	indentMatches := findIndentShiftedMatches(content, oldNorm)
	if len(indentMatches) == 1 {
		m := indentMatches[0]
		shifted := shiftIndentation(newNorm, m.indentDelta)
		edited, firstPos := replaceLineRanges(content, []lineMatch{m}, shifted)
		return edited, 1, firstPos, shifted, nil
	}
	if len(indentMatches) > 1 {
		return "", 0, 0, "", agent.NewError(agent.ErrKindTool, fmt.Sprintf(
			"old_string matches %d indentation-shifted blocks in %s (lines: %s). Add surrounding context to make it unique.",
			len(indentMatches), display, strings.Join(matchStartLines(indentMatches), ", "),
		))
	}

	// Level 4: closest-block self-correction diagnostics.
	hint := closestBlocksHint(content, oldNorm)
	if hint != "" {
		hint = "\nClosest matching sections:\n" + hint
	}
	return "", 0, 0, "", agent.NewError(agent.ErrKindTool, fmt.Sprintf(
		"old_string not found in %s. Read the file again and copy the exact text, including whitespace.%s",
		display, hint,
	))
}

func multiMatchError(display string, lineNums []string) error {
	return agent.NewError(agent.ErrKindTool, fmt.Sprintf(
		"old_string appears %d times in %s (lines: %s). Add surrounding context to make it unique, or set replace_all.",
		len(lineNums), display, strings.Join(lineNums, ", "),
	))
}

func matchNewlines(content, oldStr, newStr string) (string, string) {
	if !strings.Contains(content, "\r\n") {
		return oldStr, newStr
	}
	normOld := oldStr
	if !strings.Contains(normOld, "\r\n") {
		normOld = strings.ReplaceAll(normOld, "\n", "\r\n")
	}
	normNew := newStr
	if !strings.Contains(normNew, "\r\n") {
		normNew = strings.ReplaceAll(normNew, "\n", "\r\n")
	}
	return normOld, normNew
}

func findAllPositions(content, needle string) []int {
	var pos []int
	start := 0
	for {
		idx := strings.Index(content[start:], needle)
		if idx < 0 {
			break
		}
		abs := start + idx
		pos = append(pos, abs)
		start = abs + len(needle)
	}
	return pos
}

func positionsToLines(content string, positions []int) []string {
	out := make([]string, len(positions))
	for i, p := range positions {
		out[i] = strconv.Itoa(strings.Count(content[:p], "\n") + 1)
	}
	return out
}

func matchStartLines(matches []lineMatch) []string {
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = strconv.Itoa(m.startLine + 1)
	}
	return out
}

func renderSnippet(edited string, position int, newStr string) string {
	lines := splitLines(edited)
	if len(lines) == 0 {
		return ""
	}
	first := strings.Count(edited[:min(position, len(edited))], "\n")
	newCount := max(1, len(splitLines(newStr)))
	last := min(len(lines)-1, first+newCount-1)
	start := max(0, first-snippetContextLines)
	end := min(len(lines), last+snippetContextLines+1)
	return formatNumbered(lines[start:end], start+1)
}
