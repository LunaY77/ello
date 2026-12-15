package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	maxGrepMatchChars = 500
	maxGrepChars      = 30000
	maxGrepHeadLimit  = 200
	grepTimeout       = 20 * time.Second
)

var grepSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "minLength": 1, "description": "Regular expression pattern"},
    "path": {"type": "string", "description": "Optional file or directory relative to workspace root"},
    "glob": {"type": "string", "description": "Optional comma-separated file glob filter, e.g. *.go,*.ts"},
    "output_mode": {"type": "string", "enum": ["files_with_matches", "content", "count"]},
    "-A": {"type": "integer", "minimum": 0},
    "-B": {"type": "integer", "minimum": 0},
    "-C": {"type": "integer", "minimum": 0},
    "-i": {"type": "boolean"},
    "multiline": {"type": "boolean"},
    "head_limit": {"type": "integer", "minimum": 1, "maximum": 200},
    "offset": {"type": "integer", "minimum": 0}
  },
  "required": ["pattern"],
  "additionalProperties": false
}`)

type grepArgs struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path"`
	Glob       string `json:"glob"`
	OutputMode string `json:"output_mode"`
	After      int    `json:"-A"`
	Before     int    `json:"-B"`
	Context    int    `json:"-C"`
	IgnoreCase bool   `json:"-i"`
	Multiline  bool   `json:"multiline"`
	HeadLimit  int    `json:"head_limit"`
	Offset     int    `json:"offset"`
}

type grepLine struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	IsMatch bool   `json:"is_match"`
}

type grepCount struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

// GrepTool searches file contents inside an os.OpenRoot sandbox, using ripgrep
// (`rg --end-of-options` + proc.TreeGuard) when available and falling back to
// pure-Go sandbox-confined regex search automatically.
type GrepTool struct {
	rootDir  string
	preferRG bool
}

// NewGrepTool constructs a GrepTool confined to rootDir.
func NewGrepTool(rootDir string) *GrepTool {
	return &GrepTool{rootDir: rootDir, preferRG: true}
}

// NewPureGoGrepTool constructs a GrepTool forced to use pure-Go fallback (useful in tests).
func NewPureGoGrepTool(rootDir string) *GrepTool {
	return &GrepTool{rootDir: rootDir, preferRG: false}
}

// Name returns "grep".
func (t *GrepTool) Name() string { return "grep" }

// Description describes the grep tool contract.
func (t *GrepTool) Description() string {
	return "Search file contents inside the workspace with regex. Supports output_mode `files_with_matches` (default), `content` (with -A/-B/-C context), and `count`, with pure-Go fallback."
}

// Schema returns the JSON Schema for grep arguments.
func (t *GrepTool) Schema() json.RawMessage { return grepSchema }

// ReadOnly returns true.
func (t *GrepTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *GrepTool) ConcurrentSafe() bool { return true }

// Timeout returns 20s.
func (t *GrepTool) Timeout() time.Duration { return grepTimeout }

// Display formats a concise label for grep calls.
func (t *GrepTool) Display(rawArgs json.RawMessage) tool.Display {
	var a grepArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Grep"}
	}
	return tool.Display{Title: "Grep", Summary: fmt.Sprintf("%q", a.Pattern)}
}

// Execute validates target path confinement and searches via rg (when safe) or pure Go.
func (t *GrepTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	args, err := parseGrepArgs(rawArgs)
	if err != nil {
		return tool.Result{}, err
	}
	sb, err := pathguard.Open(t.rootDir)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, "invalid workspace root", err)
	}
	defer func() { _ = sb.Close() }()

	targetRel, err := resolveGrepTarget(sb, args.Path)
	if err != nil {
		return tool.Result{}, err
	}
	if t.preferRG {
		if rgPath, lookErr := exec.LookPath("rg"); lookErr == nil {
			if res, ok, rgErr := t.runWithRipgrep(ctx, sb, rgPath, targetRel, args); ok {
				return res, rgErr
			}
		}
	}
	return t.runPureGo(ctx, sb, targetRel, args)
}

func parseGrepArgs(rawArgs json.RawMessage) (grepArgs, error) {
	var args grepArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return grepArgs{}, agent.WrapError(agent.ErrKindTool, "invalid grep arguments", err)
	}
	if args.OutputMode == "" {
		args.OutputMode = "files_with_matches"
	}
	if args.HeadLimit <= 0 || args.HeadLimit > maxGrepHeadLimit {
		args.HeadLimit = 100
	}
	if args.Context > 0 {
		if args.Before == 0 {
			args.Before = args.Context
		}
		if args.After == 0 {
			args.After = args.Context
		}
	}
	return args, nil
}

func resolveGrepTarget(sb *pathguard.Sandbox, rawPath string) (string, error) {
	if strings.TrimSpace(rawPath) == "" {
		return ".", nil
	}
	rel, _, err := sb.Resolve(rawPath, true)
	if err != nil {
		return "", agent.WrapError(agent.ErrKindSecurity, err.Error(), err)
	}
	if _, sErr := sb.OSRoot().Stat(rel); sErr != nil {
		return "", mapFileError(rel, sErr)
	}
	return rel, nil
}

func (t *GrepTool) runWithRipgrep(
	ctx context.Context,
	sb *pathguard.Sandbox,
	rgPath, targetRel string,
	args grepArgs,
) (tool.Result, bool, error) {
	rgArgs := buildRGArgs(args, targetRel)
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return tool.Result{}, false, nil
	}
	defer func() { _ = guard.Close() }()

	cmdCtx, cancel := context.WithTimeout(ctx, grepTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, rgPath, rgArgs...)
	cmd.Dir = sb.RootDir()
	guard.ConfigureCmd(cmd)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return tool.Result{}, false, nil
	}
	_ = guard.Attach(cmd.Process.Pid)
	waitErr := cmd.Wait()
	if cmdCtx.Err() != nil && ctx.Err() == nil {
		return tool.Result{}, true, agent.NewError(agent.ErrKindToolTimeout, "Search timed out after 20s.")
	}
	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !isExitErr(waitErr, &exitErr) {
			return tool.Result{}, false, nil
		}
		exitCode = exitErr.ExitCode()
	}
	if exitCode == 2 && stdout.Len() == 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "ripgrep search failed"
		}
		return tool.Result{}, true, agent.NewError(agent.ErrKindTool, msg)
	}
	if exitCode > 2 {
		return tool.Result{}, false, nil
	}
	res, err := parseRGOutput(sb, args, stdout.String())
	return res, true, err
}

func buildRGArgs(args grepArgs, targetRel string) []string {
	opts := []string{
		"--hidden",
		"--no-follow",
		"--no-require-git",
		"--glob=!.git",
		"--glob=!node_modules/**",
		"--glob=!.venv/**",
		"--glob=!dist/**",
		"--glob=!build/**",
	}
	if args.IgnoreCase {
		opts = append(opts, "-i")
	}
	if args.Multiline {
		opts = append(opts, "-U", "--multiline-dotall")
	}
	for _, g := range splitCommaGlobs(args.Glob) {
		opts = append(opts, "--glob="+g)
	}
	switch args.OutputMode {
	case "count":
		opts = append(opts, "--count", "--with-filename")
	case "content":
		opts = append(opts, "--json")
		if args.After > 0 {
			opts = append(opts, "-A", strconv.Itoa(args.After))
		}
		if args.Before > 0 {
			opts = append(opts, "-B", strconv.Itoa(args.Before))
		}
	default:
		opts = append(opts, "--files-with-matches")
	}
	// Always place `--` (end-of-options) before pattern/target so `-`-prefixed
	// inputs can never be parsed as flags.
	opts = append(opts, "-e", args.Pattern, "--", targetRel)
	return opts
}

func parseRGOutput(sb *pathguard.Sandbox, args grepArgs, stdout string) (tool.Result, error) {
	rawLines := splitLines(stdout)
	switch args.OutputMode {
	case "count":
		return formatGrepCounts(sb, rawLines, args)
	case "content":
		return formatRGContent(sb, rawLines, args)
	default:
		return formatGrepFiles(sb, rawLines, args)
	}
}

func formatGrepFiles(sb *pathguard.Sandbox, rawLines []string, args grepArgs) (tool.Result, error) {
	var safePaths []string
	for _, line := range rawLines {
		clean := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(line), "./"))
		if clean == "" {
			continue
		}
		if _, _, err := sb.Resolve(clean, false); err != nil {
			continue
		}
		safePaths = append(safePaths, clean)
	}
	return paginateFiles(safePaths, args)
}

func formatGrepCounts(sb *pathguard.Sandbox, rawLines []string, args grepArgs) (tool.Result, error) {
	var counts []grepCount
	totalMatches := 0
	for _, line := range rawLines {
		idx := strings.LastIndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		clean := filepath.ToSlash(strings.TrimPrefix(line[:idx], "./"))
		n, err := strconv.Atoi(strings.TrimSpace(line[idx+1:]))
		if err != nil {
			continue
		}
		if _, _, rErr := sb.Resolve(clean, false); rErr != nil {
			continue
		}
		counts = append(counts, grepCount{Path: clean, Count: n})
		totalMatches += n
	}
	slices.SortFunc(counts, func(a, b grepCount) int { return strings.Compare(a.Path, b.Path) })
	return paginateCounts(counts, totalMatches, args)
}

type rgJSONMessage struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type rgJSONLineData struct {
	Path struct {
		Text string `json:"text"`
	} `json:"path"`
	Lines struct {
		Text string `json:"text"`
	} `json:"lines"`
	LineNumber int `json:"line_number"`
}

func formatRGContent(sb *pathguard.Sandbox, rawLines []string, args grepArgs) (tool.Result, error) {
	items := parseRGJSONLines(sb, rawLines)
	return paginateContent(items, args)
}

func parseRGJSONLines(sb *pathguard.Sandbox, rawLines []string) []grepLine {
	var items []grepLine
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var env rgJSONMessage
		if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
			continue
		}
		if env.Type != "match" && env.Type != "context" {
			continue
		}
		var data rgJSONLineData
		if err := json.Unmarshal(env.Data, &data); err != nil {
			continue
		}
		cleanPath := filepath.ToSlash(strings.TrimPrefix(data.Path.Text, "./"))
		if cleanPath == "" {
			continue
		}
		if sb != nil {
			if _, _, err := sb.Resolve(cleanPath, false); err != nil {
				continue
			}
		}
		isMatch := env.Type == "match"
		text := strings.TrimRight(data.Lines.Text, "\r\n")
		subLines := strings.Split(text, "\n")
		for i, sub := range subLines {
			items = append(items, grepLine{
				Path:    cleanPath,
				Line:    data.LineNumber + i,
				Text:    clipLine(strings.TrimSuffix(sub, "\r"), maxGrepMatchChars),
				IsMatch: isMatch,
			})
		}
	}
	return items
}

func (t *GrepTool) runPureGo(ctx context.Context, sb *pathguard.Sandbox, targetRel string, args grepArgs) (tool.Result, error) {
	re, err := compileGrepRegex(args)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid regex pattern", err)
	}
	files, err := collectGrepFiles(ctx, sb, targetRel, args.Glob)
	if err != nil {
		return tool.Result{}, err
	}
	switch args.OutputMode {
	case "count":
		var counts []grepCount
		totalMatches := 0
		for _, f := range files {
			if n := countFileMatches(sb, f, re, args.Multiline); n > 0 {
				counts = append(counts, grepCount{Path: f, Count: n})
				totalMatches += n
			}
		}
		slices.SortFunc(counts, func(a, b grepCount) int { return strings.Compare(a.Path, b.Path) })
		return paginateCounts(counts, totalMatches, args)
	case "content":
		var lines []grepLine
		for _, f := range files {
			lines = append(lines, searchFileLines(sb, f, re, args.Before, args.After, args.Multiline)...)
		}
		return paginateContent(lines, args)
	default:
		var matched []string
		for _, f := range files {
			if countFileMatches(sb, f, re, args.Multiline) > 0 {
				matched = append(matched, f)
			}
		}
		return paginateFiles(matched, args)
	}
}

func compileGrepRegex(args grepArgs) (*regexp.Regexp, error) {
	prefix := ""
	if args.IgnoreCase {
		prefix += "i"
	}
	if args.Multiline {
		prefix += "ms"
	}
	expr := args.Pattern
	if prefix != "" {
		expr = "(?" + prefix + ")" + expr
	}
	return regexp.Compile(expr)
}

func collectGrepFiles(ctx context.Context, sb *pathguard.Sandbox, targetRel, globFilter string) ([]string, error) {
	fi, err := sb.OSRoot().Stat(targetRel)
	if err != nil {
		return nil, mapFileError(targetRel, err)
	}
	if !fi.IsDir() {
		return []string{targetRel}, nil
	}
	globs := splitCommaGlobs(globFilter)
	var files []string
	err = fs.WalkDir(sb.OSRoot().FS(), targetRel, func(p string, d fs.DirEntry, wErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if wErr != nil || p == "." {
			return nil
		}
		skip, skipErr := inspectWalkEntry(sb.RootDir(), p, d)
		if skip {
			return skipErr
		}
		if len(globs) > 0 && !matchesAnyGlob(globs, p) {
			return nil
		}
		files = append(files, p)
		return nil
	})
	return files, err
}

func countFileMatches(sb *pathguard.Sandbox, relPath string, re *regexp.Regexp, multiline bool) int {
	data, err := sb.OSRoot().ReadFile(relPath)
	if err != nil || bytes.IndexByte(data[:min(len(data), binaryProbeSize)], 0) >= 0 {
		return 0
	}
	if multiline {
		normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
		return len(re.FindAllStringIndex(normalized, -1))
	}
	n := 0
	for _, line := range splitLines(string(data)) {
		if re.MatchString(line) {
			n++
		}
	}
	return n
}

func searchFileLines(sb *pathguard.Sandbox, relPath string, re *regexp.Regexp, before, after int, multiline bool) []grepLine {
	data, err := sb.OSRoot().ReadFile(relPath)
	if err != nil || bytes.IndexByte(data[:min(len(data), binaryProbeSize)], 0) >= 0 {
		return nil
	}
	if multiline {
		return searchFileMultiline(relPath, string(data), re, before, after)
	}
	lines := splitLines(string(data))
	matched := make([]bool, len(lines))
	included := make([]bool, len(lines))
	anyHit := false
	for i, l := range lines {
		if re.MatchString(l) {
			matched[i] = true
			anyHit = true
			lo := max(0, i-before)
			hi := min(len(lines)-1, i+after)
			for j := lo; j <= hi; j++ {
				included[j] = true
			}
		}
	}
	if !anyHit {
		return nil
	}
	return buildGrepLines(relPath, lines, matched, included)
}

func searchFileMultiline(relPath, raw string, re *regexp.Regexp, before, after int) []grepLine {
	content := strings.ReplaceAll(raw, "\r\n", "\n")
	locs := re.FindAllStringIndex(content, -1)
	if len(locs) == 0 {
		return nil
	}
	lines := splitLines(content)
	if len(lines) == 0 {
		return nil
	}
	starts := computeLineStarts(content, len(lines))
	matched := make([]bool, len(lines))
	included := make([]bool, len(lines))
	for _, loc := range locs {
		startOff := loc[0]
		endOff := loc[1]
		if endOff > startOff {
			endOff--
		}
		if endOff > startOff && content[endOff] == '\n' {
			endOff--
		}
		startLine := offsetToLine(starts, startOff)
		endLine := offsetToLine(starts, endOff)
		for l := startLine; l <= endLine && l < len(lines); l++ {
			matched[l] = true
		}
		lo := max(0, startLine-before)
		hi := min(len(lines)-1, endLine+after)
		for j := lo; j <= hi; j++ {
			included[j] = true
		}
	}
	return buildGrepLines(relPath, lines, matched, included)
}

func computeLineStarts(content string, lineCount int) []int {
	starts := make([]int, 0, lineCount)
	starts = append(starts, 0)
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' && len(starts) < lineCount {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func offsetToLine(starts []int, off int) int {
	lo, hi := 0, len(starts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if starts[mid] <= off {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func buildGrepLines(relPath string, lines []string, matched, included []bool) []grepLine {
	var out []grepLine
	for i, inc := range included {
		if inc {
			out = append(out, grepLine{
				Path:    relPath,
				Line:    i + 1,
				Text:    clipLine(lines[i], maxGrepMatchChars),
				IsMatch: matched[i],
			})
		}
	}
	return out
}

func paginateFiles(paths []string, args grepArgs) (tool.Result, error) {
	total := len(paths)
	if total == 0 {
		return tool.Result{Content: "No matches found", Metadata: map[string]any{"mode": "files_with_matches", "total": 0}, Summary: "0 files"}, nil
	}
	if args.Offset >= total {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond the %d results", args.Offset, total))
	}
	end := min(total, args.Offset+args.HeadLimit)
	page := paths[args.Offset:end]
	content := capRenderedGrep(page, args.Offset, total)
	return tool.Result{
		Content:  content,
		Metadata: map[string]any{"mode": "files_with_matches", "paths": page, "total": total, "offset": args.Offset},
		Summary:  fmt.Sprintf("%d files", total),
	}, nil
}

func paginateCounts(counts []grepCount, totalMatches int, args grepArgs) (tool.Result, error) {
	total := len(counts)
	if total == 0 {
		return tool.Result{Content: "No matches found", Metadata: map[string]any{"mode": "count", "total": 0, "total_matches": 0}, Summary: "0 matches"}, nil
	}
	if args.Offset >= total {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond the %d results", args.Offset, total))
	}
	end := min(total, args.Offset+args.HeadLimit)
	page := counts[args.Offset:end]
	lines := make([]string, 0, len(page)+1)
	for _, c := range page {
		lines = append(lines, fmt.Sprintf("%s:%d", c.Path, c.Count))
	}
	lines = append(lines, fmt.Sprintf("Found %d matches across %d files", totalMatches, total))
	return tool.Result{
		Content:  capRenderedGrep(lines, args.Offset, total),
		Metadata: map[string]any{"mode": "count", "counts": page, "total": total, "total_matches": totalMatches, "offset": args.Offset},
		Summary:  fmt.Sprintf("%d matches in %d files", totalMatches, total),
	}, nil
}

func paginateContent(items []grepLine, args grepArgs) (tool.Result, error) {
	total := len(items)
	if total == 0 {
		return tool.Result{Content: "No matches found", Metadata: map[string]any{"mode": "content", "total": 0}, Summary: "0 lines"}, nil
	}
	if args.Offset >= total {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond the %d results", args.Offset, total))
	}
	end := min(total, args.Offset+args.HeadLimit)
	page := items[args.Offset:end]
	lines := make([]string, 0, len(page))
	for i, item := range page {
		if i > 0 && (page[i-1].Path != item.Path || page[i-1].Line+1 != item.Line) {
			lines = append(lines, "--")
		}
		sep := "-"
		if item.IsMatch {
			sep = ":"
		}
		lines = append(lines, fmt.Sprintf("%s%s%d%s%s", item.Path, sep, item.Line, sep, item.Text))
	}
	return tool.Result{
		Content:  capRenderedGrep(lines, args.Offset, total),
		Metadata: map[string]any{"mode": "content", "lines": page, "total": total, "offset": args.Offset},
		Summary:  fmt.Sprintf("%d lines", total),
	}, nil
}

func capRenderedGrep(lines []string, offset, total int) string {
	var kept []string
	used := 0
	capped := false
	for _, l := range lines {
		cost := len(l) + 1
		if len(kept) > 0 && used+cost > maxGrepChars {
			capped = true
			break
		}
		kept = append(kept, l)
		used += cost
	}
	end := offset + len(kept)
	if capped || end < total {
		kept = append(kept, fmt.Sprintf("[Showing results %d-%d of %d. Narrow your search or use offset=%d.]", offset+1, end, total, end))
	}
	return strings.Join(kept, "\n")
}

func splitCommaGlobs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	depth := 0
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch {
		case ch == '{':
			depth++
			cur.WriteByte(ch)
		case ch == '}' && depth > 0:
			depth--
			cur.WriteByte(ch)
		case depth == 0 && (ch == ',' || ch == ' ' || ch == '\t'):
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func matchesAnyGlob(globs []string, relPath string) bool {
	hasInclude := false
	matchedInclude := false
	for _, g := range globs {
		if strings.HasPrefix(g, "!") {
			excl := strings.TrimPrefix(g, "!")
			if excl != "" && matchGlobPattern(excl, relPath) {
				return false
			}
			continue
		}
		hasInclude = true
		if matchGlobPattern(g, relPath) {
			matchedInclude = true
		}
	}
	if !hasInclude {
		return true
	}
	return matchedInclude
}

func isExitErr(err error, target **exec.ExitError) bool {
	return errors.As(err, target)
}
