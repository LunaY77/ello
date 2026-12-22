package compaction

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	maxRecentFailures = 3
	failureTailLines  = 20
	gitCmdTimeout     = 3 * time.Second
	maxDiffStatChars  = 1500
	maxRenderedReads  = 30
)

// PlanStatus represents the lifecycle state of one step in WorkingLedger.
type PlanStatus string

// Supported plan step states.
const (
	PlanPending    PlanStatus = "pending"
	PlanInProgress PlanStatus = "in_progress"
	PlanDone       PlanStatus = "done"
	PlanBlocked    PlanStatus = "blocked"
)

// PlanStep is one ordered item in the agent's working checklist.
type PlanStep struct {
	Title  string     `json:"title"`
	Status PlanStatus `json:"status"`
}

// FailedCommandRecord captures a recent failed shell invocation for checkpoint preservation.
type FailedCommandRecord struct {
	Command  string
	ExitCode *int
	Tail     string
}

// WorkingLedger maintains deterministic, code-verified workspace facts (read
// files, modified files, plan steps, recent command failures, and git status)
// that are injected into every Checkpoint to prevent telephone-game drift.
type WorkingLedger struct {
	mu             sync.RWMutex
	readFiles      []string
	modifiedFiles  []string
	recentFailures []FailedCommandRecord
	plan           []PlanStep
	gitDiffStat    string
	gitHeadSHA     string
}

// NewWorkingLedger creates an empty WorkingLedger optionally seeded with paths.
func NewWorkingLedger(readFiles, modifiedFiles []string) *WorkingLedger {
	return &WorkingLedger{
		readFiles:     dedupStrings(readFiles),
		modifiedFiles: dedupStrings(modifiedFiles),
	}
}

// ReadFiles returns read paths excluding files that have also been modified.
func (l *WorkingLedger) ReadFiles() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	modSet := make(map[string]struct{}, len(l.modifiedFiles))
	for _, p := range l.modifiedFiles {
		modSet[p] = struct{}{}
	}
	out := make([]string, 0, len(l.readFiles))
	for _, p := range l.readFiles {
		if _, modified := modSet[p]; !modified {
			out = append(out, p)
		}
	}
	return out
}

// ModifiedFiles returns a snapshot of tracked modified file paths.
func (l *WorkingLedger) ModifiedFiles() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return slices.Clone(l.modifiedFiles)
}

// Plan returns a copy of the current structured checklist.
func (l *WorkingLedger) Plan() []PlanStep {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return slices.Clone(l.plan)
}

// UpdatePlan replaces the current checklist atomically.
func (l *WorkingLedger) UpdatePlan(steps []PlanStep) {
	l.mu.Lock()
	l.plan = slices.Clone(steps)
	l.mu.Unlock()
}

// GitHeadSHA returns the most recently observed short git HEAD hash.
func (l *WorkingLedger) GitHeadSHA() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.gitHeadSHA
}

// RecentFailures returns up to the last 3 recorded command failures.
func (l *WorkingLedger) RecentFailures() []FailedCommandRecord {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return slices.Clone(l.recentFailures)
}

// RecordToolResults updates the ledger from paired tool calls and results.
func (l *WorkingLedger) RecordToolResults(calls []agent.ToolCall, results []agent.Message, cwd string) {
	if l == nil {
		return
	}
	resByID := make(map[string]agent.Message, len(results))
	for _, r := range results {
		resByID[r.ToolCallID] = r
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, call := range calls {
		res, ok := resByID[call.ID]
		if !ok {
			continue
		}
		l.recordSingleLocked(call, res, cwd)
	}
}

func (l *WorkingLedger) recordSingleLocked(call agent.ToolCall, res agent.Message, cwd string) {
	args := parseArgsMap(call.Arguments)
	switch call.Name {
	case "edit", "write":
		l.recordFileTouchLocked(args, res, cwd, &l.modifiedFiles)
	case "read":
		l.recordFileTouchLocked(args, res, cwd, &l.readFiles)
	case "bash":
		l.recordBashFailureLocked(args, res)
	}
}

func (l *WorkingLedger) recordFileTouchLocked(args map[string]any, res agent.Message, cwd string, dst *[]string) {
	if res.Outcome != agent.OutcomeSuccess {
		return
	}
	p, ok := args["file_path"].(string)
	if !ok || p == "" {
		return
	}
	shown := displayRelPath(p, cwd)
	if !slices.Contains(*dst, shown) {
		*dst = append(*dst, shown)
	}
}

func (l *WorkingLedger) recordBashFailureLocked(args map[string]any, res agent.Message) {
	code, hasCode := extractInt(res.Metadata, "exit_code")
	failed := res.Outcome == agent.OutcomeFailed || (hasCode && code != 0)
	if !failed {
		return
	}
	cmdStr, _ := args["command"].(string)
	var codePtr *int
	if hasCode {
		c := code
		codePtr = &c
	}
	rec := FailedCommandRecord{
		Command:  strings.TrimSpace(cmdStr),
		ExitCode: codePtr,
		Tail:     tailLines(res.Text(), failureTailLines),
	}
	l.recentFailures = append(l.recentFailures, rec)
	if len(l.recentFailures) > maxRecentFailures {
		l.recentFailures = l.recentFailures[len(l.recentFailures)-maxRecentFailures:]
	}
}

// RefreshGit queries git status, diff stat, and short HEAD inside cwd with a
// tight timeout so non-git directories fail softly without blocking compaction.
func (l *WorkingLedger) RefreshGit(ctx context.Context, cwd string) {
	if l == nil || strings.TrimSpace(cwd) == "" {
		return
	}
	fi, err := os.Stat(cwd)
	if err != nil || !fi.IsDir() {
		return
	}
	statusOut, ok := runGit(ctx, cwd, "status", "--porcelain")
	if !ok {
		return
	}
	modified := parseGitPorcelain(statusOut)
	diffStat, _ := runGit(ctx, cwd, "diff", "--stat")
	headSHA, _ := runGit(ctx, cwd, "rev-parse", "--short", "HEAD")

	l.mu.Lock()
	l.modifiedFiles = modified
	trimmedDiff := strings.TrimSpace(diffStat)
	if len(trimmedDiff) > maxDiffStatChars {
		trimmedDiff = trimmedDiff[:maxDiffStatChars]
	}
	l.gitDiffStat = trimmedDiff
	if sha := strings.TrimSpace(headSHA); sha != "" {
		l.gitHeadSHA = sha
	}
	l.mu.Unlock()
}

// Render formats the deterministic ledger section injected into Checkpoints.
func (l *WorkingLedger) Render() string {
	l.mu.RLock()
	defer l.mu.RUnlock()

	sections := []string{"## Working Ledger (Deterministic Workspace State)"}
	if l.gitHeadSHA != "" {
		sections = append(sections, fmt.Sprintf("Git HEAD: `%s`", l.gitHeadSHA))
	}
	if len(l.plan) > 0 {
		var sb strings.Builder
		sb.WriteString("### Current Plan")
		for _, s := range l.plan {
			fmt.Fprintf(&sb, "\n- [%s] %s", s.Status, s.Title)
		}
		sections = append(sections, sb.String())
	}
	if len(l.modifiedFiles) > 0 {
		sections = append(sections, renderPathList("### Modified Files", l.modifiedFiles, 0))
	}
	if l.gitDiffStat != "" {
		sections = append(sections, fmt.Sprintf("### Git Diff Stat\n```\n%s\n```", l.gitDiffStat))
	}
	if len(l.recentFailures) > 0 {
		sections = append(sections, renderFailures(l.recentFailures))
	}
	readOnly := l.readOnlyUnlocked()
	if len(readOnly) > 0 {
		sections = append(sections, renderPathList("### Read Files", readOnly, maxRenderedReads))
	}
	return strings.Join(sections, "\n\n")
}

func (l *WorkingLedger) readOnlyUnlocked() []string {
	modSet := make(map[string]struct{}, len(l.modifiedFiles))
	for _, p := range l.modifiedFiles {
		modSet[p] = struct{}{}
	}
	out := make([]string, 0, len(l.readFiles))
	for _, p := range l.readFiles {
		if _, ok := modSet[p]; !ok {
			out = append(out, p)
		}
	}
	return out
}

func renderPathList(title string, paths []string, capN int) string {
	var sb strings.Builder
	sb.WriteString(title)
	limit := len(paths)
	if capN > 0 && limit > capN {
		limit = capN
	}
	for _, p := range paths[:limit] {
		sb.WriteString("\n- ")
		sb.WriteString(p)
	}
	if capN > 0 && len(paths) > capN {
		fmt.Fprintf(&sb, "\n- ... (+%d more)", len(paths)-capN)
	}
	return sb.String()
}

func renderFailures(failures []FailedCommandRecord) string {
	var sb strings.Builder
	sb.WriteString("### Recent Failed Commands")
	for _, f := range failures {
		codeStr := "failed"
		if f.ExitCode != nil {
			codeStr = fmt.Sprintf("exit=%d", *f.ExitCode)
		}
		fmt.Fprintf(&sb, "\n- `%s` (%s):", f.Command, codeStr)
		if f.Tail != "" {
			fmt.Fprintf(&sb, "\n```\n%s\n```", f.Tail)
		}
	}
	return sb.String()
}

func runGit(ctx context.Context, cwd string, args ...string) (string, bool) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return "", false
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, gitBin, args...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

func parseGitPorcelain(output string) []string {
	var files []string
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		entry := strings.TrimSpace(line[3:])
		if idx := strings.Index(entry, " -> "); idx >= 0 {
			entry = strings.TrimSpace(entry[idx+4:])
		}
		entry = strings.Trim(entry, `"`)
		if entry != "" && !slices.Contains(files, entry) {
			files = append(files, entry)
		}
	}
	return files
}

func parseArgsMap(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

func displayRelPath(p, cwd string) string {
	if cwd == "" {
		return filepath.ToSlash(p)
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, abs)
	}
	if rel, err := filepath.Rel(cwd, filepath.Clean(abs)); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(filepath.Clean(abs))
}

func tailLines(text string, n int) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

func dedupStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
