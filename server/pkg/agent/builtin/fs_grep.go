package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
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

func isExitErr(err error, target **exec.ExitError) bool {
	return errors.As(err, target)
}
