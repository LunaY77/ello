package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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

func findRstripMatches(content, oldStr string) []lineMatch {
	fileLines := splitLines(content)
	oldLines := splitLines(oldStr)
	if len(oldLines) == 0 || len(oldLines) > len(fileLines) {
		return nil
	}
	target := make([]string, len(oldLines))
	for i, l := range oldLines {
		target[i] = strings.TrimRight(l, " \t\r")
	}
	var matches []lineMatch
	for i := 0; i <= len(fileLines)-len(oldLines); {
		ok := true
		for j := range oldLines {
			if strings.TrimRight(fileLines[i+j], " \t\r") != target[j] {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, lineMatch{startLine: i, endLine: i + len(oldLines)})
			i += len(oldLines)
		} else {
			i++
		}
	}
	return matches
}

func findIndentShiftedMatches(content, oldStr string) []lineMatch {
	fileLines := splitLines(content)
	oldLines := splitLines(oldStr)
	if len(oldLines) == 0 || len(oldLines) > len(fileLines) {
		return nil
	}
	hasContent := false
	for _, l := range oldLines {
		if strings.TrimSpace(l) != "" {
			hasContent = true
			break
		}
	}
	if !hasContent {
		return nil
	}
	var matches []lineMatch
	for i := 0; i <= len(fileLines)-len(oldLines); i++ {
		if delta, ok := uniformIndentDelta(oldLines, fileLines[i:i+len(oldLines)]); ok {
			matches = append(matches, lineMatch{startLine: i, endLine: i + len(oldLines), indentDelta: delta})
		}
	}
	return matches
}

func uniformIndentDelta(oldLines, candLines []string) (int, bool) {
	delta := 0
	deltaSet := false
	for i := range oldLines {
		if strings.TrimSpace(oldLines[i]) != strings.TrimSpace(candLines[i]) {
			return 0, false
		}
		if strings.TrimSpace(oldLines[i]) == "" {
			continue
		}
		oldIndent, ok1 := leadingSpaces(oldLines[i])
		candIndent, ok2 := leadingSpaces(candLines[i])
		if !ok1 || !ok2 {
			return 0, false
		}
		d := candIndent - oldIndent
		if !deltaSet {
			delta = d
			deltaSet = true
		} else if d != delta {
			return 0, false
		}
	}
	return delta, deltaSet
}

func leadingSpaces(line string) (int, bool) {
	count := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			count++
		case '\t':
			return 0, false
		default:
			return count, true
		}
	}
	return count, true
}

func shiftIndentation(text string, delta int) string {
	if delta == 0 {
		return text
	}
	rawLines := splitKeepEnds(text)
	var sb strings.Builder
	for _, line := range rawLines {
		if strings.TrimSpace(line) == "" {
			sb.WriteString(line)
			continue
		}
		if delta > 0 {
			sb.WriteString(strings.Repeat(" ", delta))
			sb.WriteString(line)
		} else {
			lead, _ := leadingSpaces(line)
			remove := min(-delta, lead)
			sb.WriteString(line[remove:])
		}
	}
	return sb.String()
}

func replaceLineRanges(content string, matches []lineMatch, newText string) (string, int) {
	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
	}
	rawLines := splitKeepEnds(content)
	newLines := splitLines(newText)
	firstPos := 0
	for i := 0; i < matches[0].startLine && i < len(rawLines); i++ {
		firstPos += len(rawLines[i])
	}
	var sb strings.Builder
	cursor := 0
	for _, m := range matches {
		for _, l := range rawLines[cursor:m.startLine] {
			sb.WriteString(l)
		}
		hasTrailingNL := strings.HasSuffix(rawLines[m.endLine-1], "\n")
		for idx, l := range newLines {
			sb.WriteString(l)
			if idx < len(newLines)-1 || hasTrailingNL {
				sb.WriteString(nl)
			}
		}
		cursor = m.endLine
	}
	for _, l := range rawLines[cursor:] {
		sb.WriteString(l)
	}
	return sb.String(), firstPos
}

func splitKeepEnds(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

type similarCandidate struct {
	score float64
	start int
	seg   []string
}

func closestBlocksHint(content, oldStr string) string {
	fileLines := splitLines(content)
	oldLines := splitLines(oldStr)
	if len(fileLines) == 0 || len(oldLines) == 0 {
		return ""
	}
	win := min(len(oldLines), len(fileLines))
	scored := scoreSimilarWindows(fileLines, oldLines, win)
	selected := pickNonOverlappingCandidates(scored, win, maxSimilarCandidates)
	blocks := make([]string, 0, len(selected))
	for _, s := range selected {
		blocks = append(blocks, fmt.Sprintf(
			"--- lines %d-%d (similarity %.0f%%) ---\n%s",
			s.start, s.start+len(s.seg)-1, s.score*100, formatNumbered(s.seg, s.start),
		))
	}
	return strings.Join(blocks, "\n")
}

func scoreSimilarWindows(fileLines, oldLines []string, win int) []similarCandidate {
	targetSet := lineTokenSet(oldLines)
	step := 1
	if len(fileLines) > 2000 {
		step = len(fileLines) / 2000
	}
	var scored []similarCandidate
	for i := 0; i <= len(fileLines)-win; i += step {
		seg := fileLines[i : i+win]
		score := jaccardScore(targetSet, lineTokenSet(seg))
		if score >= 0.35 {
			scored = append(scored, similarCandidate{score: score, start: i + 1, seg: seg})
		}
	}
	slices.SortFunc(scored, func(a, b similarCandidate) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return a.start - b.start
	})
	return scored
}

func pickNonOverlappingCandidates(scored []similarCandidate, win, limit int) []similarCandidate {
	var selected []similarCandidate
	for _, c := range scored {
		if overlapsSelected(selected, c.start, win) {
			continue
		}
		selected = append(selected, c)
		if len(selected) >= limit {
			break
		}
	}
	return selected
}

func overlapsSelected(selected []similarCandidate, start, win int) bool {
	for _, kept := range selected {
		d := start - kept.start
		if d < 0 {
			d = -d
		}
		if d < win {
			return true
		}
	}
	return false
}

func lineTokenSet(lines []string) map[string]struct{} {
	set := make(map[string]struct{}, len(lines)*4)
	for _, l := range lines {
		for _, tok := range strings.Fields(strings.ToLower(l)) {
			set[tok] = struct{}{}
		}
	}
	return set
}

func jaccardScore(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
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
