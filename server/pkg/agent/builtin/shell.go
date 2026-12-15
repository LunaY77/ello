package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/envguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	// MaxShellOutputBytes caps combined stdout/stderr retention per stream at 30 KB.
	MaxShellOutputBytes      = 30000
	defaultBashTimeoutS      = 120
	maxBashTimeoutS          = 600
	shellTerminateGrace      = 2 * time.Second
	shellHeadKeepBytes       = 15000
	shellTailKeepBytes       = 15000
	maxBackgroundUnreadBytes = MaxShellOutputBytes * 2
)

var nonInteractiveEnv = []string{
	"PAGER=cat",
	"GIT_PAGER=cat",
	"CI=true",
	"GIT_TERMINAL_PROMPT=0",
	"GIT_EDITOR=true",
	"EDITOR=true",
	"DEBIAN_FRONTEND=noninteractive",
	"NO_COLOR=1",
	"TERM=dumb",
	"PIP_NO_INPUT=1",
}

var bashSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "minLength": 1, "description": "Shell command to execute in the workspace directory"},
    "timeout": {"type": "integer", "minimum": 1, "maximum": 600, "description": "Timeout in seconds (default 120)"},
    "run_in_background": {"type": "boolean", "description": "Start in background and return a task_id for bash_output"}
  },
  "required": ["command"],
  "additionalProperties": false
}`)

var bashOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "task_id": {"type": "string", "minLength": 1, "description": "Background shell task_id returned by bash"},
    "stdin": {"type": "string", "description": "Optional text to write to stdin before reading"},
    "close_stdin": {"type": "boolean", "description": "Close stdin after writing"},
    "timeout": {"type": "integer", "minimum": 0, "maximum": 600, "description": "Seconds to wait for new output"}
  },
  "required": ["task_id"],
  "additionalProperties": false
}`)

type bashArgs struct {
	Command         string `json:"command"`
	Timeout         int    `json:"timeout"`
	RunInBackground bool   `json:"run_in_background"`
}

type bashOutputArgs struct {
	TaskID     string  `json:"task_id"`
	Stdin      *string `json:"stdin"`
	CloseStdin bool    `json:"close_stdin"`
	Timeout    int     `json:"timeout"`
}

type backgroundShell struct {
	mu           sync.Mutex
	cmd          *exec.Cmd
	guard        proc.TreeGuard
	stdin        io.WriteCloser
	unread       []byte
	droppedBytes int64
	done         chan struct{}
	notify       chan struct{}
	exitCode     *int
}

// ShellManager owns background shell subprocesses bound to proc.TreeGuard so
// every spawned command tree is deterministically reaped on cancel or Close.
type ShellManager struct {
	mu     sync.RWMutex
	shells map[string]*backgroundShell
}

// NewShellManager creates an empty ShellManager.
func NewShellManager() *ShellManager {
	return &ShellManager{shells: make(map[string]*backgroundShell, 4)}
}

// Start launches command in the background under proc.TreeGuard and returns its task_id.
func (m *ShellManager) Start(ctx context.Context, workDir, command string) (string, error) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return "", agent.WrapError(agent.ErrKindTool, "create process tree guard", err)
	}
	cmd := buildShellCommand(context.WithoutCancel(ctx), workDir, command)
	guard.ConfigureCmd(cmd)

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		_ = guard.Close()
		return "", agent.WrapError(agent.ErrKindTool, "open shell stdin pipe", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = guard.Close()
		return "", agent.WrapError(agent.ErrKindTool, "open shell stdout pipe", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = guard.Close()
		return "", agent.WrapError(agent.ErrKindTool, "open shell stderr pipe", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		_ = guard.Close()
		return "", agent.WrapError(agent.ErrKindTool, "start background shell", err)
	}
	if err := guard.Attach(cmd.Process.Pid); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		_, _ = guard.Terminate(context.WithoutCancel(ctx), shellTerminateGrace)
		_ = cmd.Wait()
		return "", agent.WrapError(agent.ErrKindTool, "attach background shell to TreeGuard", err)
	}

	taskID := constants.MustNewPrefixedID(constants.PrefixRun)
	sh := &backgroundShell{
		cmd:    cmd,
		guard:  guard,
		stdin:  stdinPipe,
		done:   make(chan struct{}),
		notify: make(chan struct{}, 1),
	}
	m.mu.Lock()
	m.shells[taskID] = sh
	m.mu.Unlock()

	var readWG sync.WaitGroup
	readWG.Add(2)
	gopool.CtxGo(ctx, func() {
		defer readWG.Done()
		sh.drainPipe(stdoutPipe)
	})
	gopool.CtxGo(ctx, func() {
		defer readWG.Done()
		sh.drainPipe(stderrPipe)
	})
	gopool.CtxGo(ctx, func() {
		readWG.Wait()
		waitErr := cmd.Wait()
		code := extractExitCode(waitErr)
		sh.mu.Lock()
		sh.exitCode = &code
		sh.mu.Unlock()
		_ = guard.Close()
		close(sh.done)
		sh.signal()
	})
	return taskID, nil
}

// ReadNew optionally writes/closes stdin and returns new output since the last read.
func (m *ShellManager) ReadNew(ctx context.Context, taskID string, stdinText *string, closeStdin bool, wait time.Duration) (string, *int, error) {
	sh, ok := m.get(taskID)
	if !ok {
		return "", nil, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Task %s is not a background bash command", taskID))
	}
	if stdinText != nil {
		if err := sh.writeStdin(*stdinText); err != nil {
			return "", nil, err
		}
	}
	if closeStdin {
		sh.closeStdin()
	}
	if wait > 0 && !sh.hasUnreadOrDone() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-sh.done:
		case <-sh.notify:
		case <-timer.C:
		}
	}
	return sh.consumeUnread()
}

// Cancel terminates a background shell's entire process tree.
func (m *ShellManager) Cancel(ctx context.Context, taskID string) error {
	sh, ok := m.get(taskID)
	if !ok {
		return agent.NewError(agent.ErrKindTool, fmt.Sprintf("Task %s not found", taskID))
	}
	sh.closeStdin()
	_, err := sh.guard.Terminate(ctx, shellTerminateGrace)
	return err
}

// Close terminates all tracked background shells cleanly.
func (m *ShellManager) Close(ctx context.Context) error {
	m.mu.Lock()
	list := make([]*backgroundShell, 0, len(m.shells))
	for _, sh := range m.shells {
		list = append(list, sh)
	}
	clear(m.shells)
	m.mu.Unlock()

	var errs []error
	for _, sh := range list {
		sh.closeStdin()
		if _, err := sh.guard.Terminate(ctx, shellTerminateGrace); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *ShellManager) get(taskID string) (*backgroundShell, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sh, ok := m.shells[taskID]
	return sh, ok
}

func (s *backgroundShell) drainPipe(r io.Reader) {
	chunk := make([]byte, 4096)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			s.mu.Lock()
			s.appendUnreadLocked(chunk[:n])
			s.mu.Unlock()
			s.signal()
		}
		if err != nil {
			return
		}
	}
}

func (s *backgroundShell) appendUnreadLocked(data []byte) {
	if len(data) == 0 {
		return
	}
	if len(data) >= maxBackgroundUnreadBytes {
		s.droppedBytes += int64(len(s.unread) + len(data) - maxBackgroundUnreadBytes)
		s.unread = append(s.unread[:0], data[len(data)-maxBackgroundUnreadBytes:]...)
		return
	}
	total := len(s.unread) + len(data)
	if total <= maxBackgroundUnreadBytes {
		s.unread = append(s.unread, data...)
		return
	}
	drop := total - maxBackgroundUnreadBytes
	s.droppedBytes += int64(drop)
	if drop >= len(s.unread) {
		keepFromData := len(data) - maxBackgroundUnreadBytes
		if keepFromData < 0 {
			keepFromData = 0
		}
		s.unread = append(s.unread[:0], data[keepFromData:]...)
		return
	}
	remaining := copy(s.unread, s.unread[drop:])
	s.unread = append(s.unread[:remaining], data...)
}

func (s *backgroundShell) writeStdin(data string) error {
	s.mu.Lock()
	w := s.stdin
	s.mu.Unlock()
	if w == nil {
		return agent.NewError(agent.ErrKindTool, "stdin of background shell is closed")
	}
	if _, err := io.WriteString(w, data); err != nil {
		return agent.WrapError(agent.ErrKindTool, "failed writing to background shell stdin", err)
	}
	return nil
}

func (s *backgroundShell) closeStdin() {
	s.mu.Lock()
	w := s.stdin
	s.stdin = nil
	s.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
}

func (s *backgroundShell) hasUnreadOrDone() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.unread) > 0 || s.droppedBytes > 0 || s.exitCode != nil
}

func (s *backgroundShell) consumeUnread() (string, *int, error) {
	s.mu.Lock()
	raw := s.unread
	dropped := s.droppedBytes
	// Reclaim consumed unread memory immediately on every read.
	s.unread = nil
	s.droppedBytes = 0
	var code *int
	if s.exitCode != nil {
		c := *s.exitCode
		code = &c
	}
	s.mu.Unlock()

	return truncateTailBytesUTF8(raw, dropped, MaxShellOutputBytes), code, nil
}

func (s *backgroundShell) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// BashTool executes shell commands inside workDir protected by proc.TreeGuard,
// output caps, timeout reaping, and SecretRedactor scrubbing.
type BashTool struct {
	workDir  string
	shells   *ShellManager
	redactor agent.SecretRedactor
}

// NewBashTool constructs a BashTool bound to workDir, optional ShellManager, and optional SecretRedactor.
func NewBashTool(workDir string, shells *ShellManager, redactor agent.SecretRedactor) *BashTool {
	if shells == nil {
		shells = NewShellManager()
	}
	return &BashTool{workDir: workDir, shells: shells, redactor: redactor}
}

// Name returns "bash".
func (t *BashTool) Name() string { return "bash" }

// Description describes the bash tool contract.
func (t *BashTool) Description() string {
	return "Run a shell command in the workspace directory with non-interactive defaults, process-tree cleanup on timeout, 30KB stream caps, and secret redaction. Supports run_in_background."
}

// Schema returns the JSON Schema for bash arguments.
func (t *BashTool) Schema() json.RawMessage { return bashSchema }

// ReadOnly returns false.
func (t *BashTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *BashTool) ConcurrentSafe() bool { return false }

// Timeout returns 0 (managed per-call by args.Timeout).
func (t *BashTool) Timeout() time.Duration { return 0 }

// Display formats a compact label for bash calls.
func (t *BashTool) Display(rawArgs json.RawMessage) tool.Display {
	var a bashArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Bash"}
	}
	summary := strings.Join(strings.Fields(a.Command), " ")
	if a.RunInBackground {
		summary += " · background"
	}
	return tool.Display{Title: "Bash", Summary: summary}
}

// Execute runs the command in foreground (or spawns a managed background shell).
func (t *BashTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args bashArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid bash arguments", err)
	}
	if args.RunInBackground {
		taskID, err := t.shells.Start(ctx, t.workDir, args.Command)
		if err != nil {
			return tool.Result{}, err
		}
		payload, _ := json.Marshal(map[string]any{"status": "accepted", "task_id": taskID})
		return tool.Result{
			Content:  string(payload),
			Metadata: map[string]any{"status": "accepted", "task_id": taskID},
			Summary:  fmt.Sprintf("Running in background (task %s)", taskID),
		}, nil
	}
	timeoutSec := args.Timeout
	if timeoutSec <= 0 {
		timeoutSec = defaultBashTimeoutS
	}
	if timeoutSec > maxBashTimeoutS {
		timeoutSec = maxBashTimeoutS
	}
	return t.runForeground(ctx, args.Command, time.Duration(timeoutSec)*time.Second)
}

func (t *BashTool) runForeground(ctx context.Context, command string, timeout time.Duration) (tool.Result, error) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "create process tree guard", err)
	}
	defer func() { _ = guard.Close() }()

	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := buildShellCommand(cmdCtx, t.workDir, command)
	guard.ConfigureCmd(cmd)

	stdoutCap := newHeadTailCapture(shellHeadKeepBytes, shellTailKeepBytes)
	stderrCap := newHeadTailCapture(shellHeadKeepBytes, shellTailKeepBytes)
	cmd.Stdout = stdoutCap
	cmd.Stderr = stderrCap

	if err := cmd.Start(); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "cannot start shell", err)
	}
	_ = guard.Attach(cmd.Process.Pid)

	waitCh := make(chan error, 1)
	gopool.CtxGo(ctx, func() {
		waitCh <- cmd.Wait()
	})

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitCh:
	case <-cmdCtx.Done():
		timedOut = ctx.Err() == nil
		_, _ = guard.Terminate(context.WithoutCancel(ctx), shellTerminateGrace)
		waitErr = <-waitCh
	}

	stdout := t.scrub(stdoutCap.String())
	stderr := t.scrub(stderrCap.String())
	if timedOut {
		return tool.Result{}, agent.NewError(agent.ErrKindToolTimeout, formatTimeoutOutput(timeout, stdout, stderr))
	}
	if ctx.Err() != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindCancelled, "shell command cancelled", ctx.Err())
	}

	exitCode := extractExitCode(waitErr)
	content := formatBashContent(stdout, stderr, exitCode)
	return tool.Result{
		Content: content,
		Metadata: map[string]any{
			"stdout":    stdout,
			"stderr":    stderr,
			"exit_code": exitCode,
		},
		Summary: fmt.Sprintf("exit code %d", exitCode),
	}, nil
}

func (t *BashTool) scrub(text string) string {
	if t.redactor == nil || text == "" {
		return text
	}
	return t.redactor.RedactText(text)
}

// BashOutputTool reads incremental output (and optionally writes stdin) for a
// background shell started by BashTool.
type BashOutputTool struct {
	shells   *ShellManager
	redactor agent.SecretRedactor
}

// NewBashOutputTool constructs a BashOutputTool sharing shells with BashTool.
func NewBashOutputTool(shells *ShellManager, redactor agent.SecretRedactor) *BashOutputTool {
	if shells == nil {
		shells = NewShellManager()
	}
	return &BashOutputTool{shells: shells, redactor: redactor}
}

// Name returns "bash_output".
func (t *BashOutputTool) Name() string { return "bash_output" }

// Description describes the bash_output tool contract.
func (t *BashOutputTool) Description() string {
	return "Read new output of a background bash command since the last read, optionally writing/closing stdin first."
}

// Schema returns the JSON Schema for bash_output arguments.
func (t *BashOutputTool) Schema() json.RawMessage { return bashOutputSchema }

// ReadOnly returns false.
func (t *BashOutputTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *BashOutputTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *BashOutputTool) Timeout() time.Duration { return 0 }

// Execute reads incremental background shell output and redacts secrets.
func (t *BashOutputTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args bashOutputArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid bash_output arguments", err)
	}
	out, exitCode, err := t.shells.ReadNew(ctx, args.TaskID, args.Stdin, args.CloseStdin, time.Duration(args.Timeout)*time.Second)
	if err != nil {
		return tool.Result{}, err
	}
	if t.redactor != nil && out != "" {
		out = t.redactor.RedactText(out)
	}
	statusLine := "[running]"
	summary := "running"
	if exitCode != nil {
		statusLine = fmt.Sprintf("[exit code: %d]", *exitCode)
		summary = fmt.Sprintf("exit code %d", *exitCode)
	}
	body := strings.TrimRight(out, "\r\n")
	if body == "" {
		body = "(no new output)"
	}
	return tool.Result{
		Content: body + "\n" + statusLine,
		Metadata: map[string]any{
			"task_id":   args.TaskID,
			"output":    out,
			"exit_code": exitCode,
		},
		Summary: summary,
	}, nil
}

func buildShellCommand(ctx context.Context, workDir, command string) *exec.Cmd {
	shellBin, shellArgs := resolveShellBinary(command)
	cmd := exec.CommandContext(ctx, shellBin, shellArgs...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = envguard.SanitizeEnv(os.Environ(), nonInteractiveEnv)
	return cmd
}

// resolveShellBinary selects the native OS shell binary and arguments.
// On Windows, it follows pwsh -> powershell.exe -> cmd.exe and never selects
// WSL stub bash.exe binaries (System32\bash.exe / WindowsApps\bash.exe).
func resolveShellBinary(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		if pwsh, err := exec.LookPath("pwsh"); err == nil && !isForbiddenWindowsWSLStub(pwsh) {
			return pwsh, []string{"-NoProfile", "-NonInteractive", "-Command", command}
		}
		if ps, err := exec.LookPath("powershell.exe"); err == nil && !isForbiddenWindowsWSLStub(ps) {
			return ps, []string{"-NoProfile", "-NonInteractive", "-Command", command}
		}
		if cmdExe, err := exec.LookPath("cmd.exe"); err == nil {
			return cmdExe, []string{"/c", command}
		}
		return "cmd.exe", []string{"/c", command}
	}
	shellBin := "/bin/bash"
	if _, err := os.Stat(shellBin); err != nil {
		shellBin = "/bin/sh"
	}
	return shellBin, []string{"-c", command}
}

// isForbiddenWindowsWSLStub reports whether shellPath points to a Windows WSL
// bash.exe stub (e.g. C:\Windows\System32\bash.exe or WindowsApps\bash.exe)
// that would escape Windows Job Object TreeGuard isolation.
func isForbiddenWindowsWSLStub(shellPath string) bool {
	norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(shellPath)))
	return strings.HasSuffix(norm, "/system32/bash.exe") ||
		strings.HasSuffix(norm, "/syswow64/bash.exe") ||
		strings.HasSuffix(norm, "/windowsapps/bash.exe")
}

// ValidateWindowsShellPath rejects WSL bash.exe stub paths if a caller supplies
// an explicit shell executable on Windows.
func ValidateWindowsShellPath(shellPath string) error {
	if isForbiddenWindowsWSLStub(shellPath) {
		return agent.NewError(agent.ErrKindSecurity, fmt.Sprintf("WSL stub shell %q is forbidden on Windows", shellPath))
	}
	return nil
}

func extractExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

// headTailCapture is a streaming bounded io.Writer that retains at most
// headLimit leading bytes and tailLimit trailing bytes in memory, never
// allocating unbounded buffers regardless of child stdout/stderr volume.
type headTailCapture struct {
	headLimit  int
	tailLimit  int
	head       []byte
	tail       []byte
	tailWrite  int
	tailCount  int
	totalBytes int64
}

func newHeadTailCapture(headLimit, tailLimit int) *headTailCapture {
	if headLimit < 0 {
		headLimit = 0
	}
	if tailLimit < 0 {
		tailLimit = 0
	}
	return &headTailCapture{
		headLimit: headLimit,
		tailLimit: tailLimit,
	}
}

func (c *headTailCapture) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	c.totalBytes += int64(n)
	rest := p

	if len(c.head) < c.headLimit {
		need := min(c.headLimit-len(c.head), len(rest))
		c.head = append(c.head, rest[:need]...)
		rest = rest[need:]
	}
	if len(rest) == 0 || c.tailLimit == 0 {
		return n, nil
	}
	if c.tail == nil {
		c.tail = make([]byte, c.tailLimit)
	}
	if len(rest) >= c.tailLimit {
		copy(c.tail, rest[len(rest)-c.tailLimit:])
		c.tailWrite = 0
		c.tailCount = c.tailLimit
		return n, nil
	}
	first := min(len(rest), c.tailLimit-c.tailWrite)
	copy(c.tail[c.tailWrite:], rest[:first])
	if first < len(rest) {
		copy(c.tail[0:], rest[first:])
	}
	c.tailWrite = (c.tailWrite + len(rest)) % c.tailLimit
	c.tailCount = min(c.tailCount+len(rest), c.tailLimit)
	return n, nil
}

func (c *headTailCapture) orderedTail() []byte {
	if c.tailCount == 0 {
		return nil
	}
	out := make([]byte, c.tailCount)
	if c.tailCount < c.tailLimit {
		copy(out, c.tail[:c.tailCount])
		return out
	}
	first := copy(out, c.tail[c.tailWrite:])
	copy(out[first:], c.tail[:c.tailWrite])
	return out
}

func (c *headTailCapture) String() string {
	tail := c.orderedTail()
	if c.totalBytes <= int64(len(c.head)+len(tail)) {
		if len(tail) == 0 {
			return string(c.head)
		}
		combined := make([]byte, 0, len(c.head)+len(tail))
		combined = append(combined, c.head...)
		combined = append(combined, tail...)
		return string(combined)
	}
	headValid := trimRightIncompleteUTF8(c.head)
	tailValid := trimLeftIncompleteUTF8(tail)
	omitted := c.totalBytes - int64(len(headValid)) - int64(len(tailValid))
	if omitted < 0 {
		omitted = 0
	}
	return fmt.Sprintf("%s\n[... %d bytes omitted ...]\n%s", string(headValid), omitted, string(tailValid))
}

func truncateTailBytesUTF8(raw []byte, preDropped int64, limit int) string {
	if preDropped == 0 && len(raw) <= limit {
		return string(raw)
	}
	kept := raw
	omitted := preDropped
	if len(kept) > limit {
		omitted += int64(len(kept) - limit)
		kept = kept[len(kept)-limit:]
	}
	valid := trimLeftIncompleteUTF8(kept)
	omitted += int64(len(kept) - len(valid))
	if omitted <= 0 {
		return string(valid)
	}
	return fmt.Sprintf("[... %d leading bytes omitted ...]\n%s", omitted, string(valid))
}

// trimRightIncompleteUTF8 removes a trailing partial UTF-8 rune (up to 3 bytes)
// so truncating at an arbitrary byte offset never splits a multi-byte character.
func trimRightIncompleteUTF8(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	start := max(0, len(b)-4)
	for i := len(b) - 1; i >= start; i-- {
		if utf8.RuneStart(b[i]) {
			if utf8.FullRune(b[i:]) {
				return b
			}
			return b[:i]
		}
	}
	return b
}

// trimLeftIncompleteUTF8 skips leading UTF-8 continuation bytes left over after
// slicing from the tail of a byte stream.
func trimLeftIncompleteUTF8(b []byte) []byte {
	limit := min(len(b), 3)
	i := 0
	for i < limit && !utf8.RuneStart(b[i]) {
		i++
	}
	return b[i:]
}

func formatTimeoutOutput(timeout time.Duration, stdout, stderr string) string {
	parts := []string{fmt.Sprintf("Command timed out after %ds", int(timeout.Seconds()))}
	if s := strings.TrimSpace(stdout); s != "" {
		parts = append(parts, "[stdout before timeout]\n"+s)
	}
	if s := strings.TrimSpace(stderr); s != "" {
		parts = append(parts, "[stderr before timeout]\n"+s)
	}
	return strings.Join(parts, "\n")
}

func formatBashContent(stdout, stderr string, exitCode int) string {
	var sections []string
	if s := strings.TrimRight(stdout, "\r\n"); s != "" {
		sections = append(sections, s)
	}
	if s := strings.TrimRight(stderr, "\r\n"); s != "" {
		sections = append(sections, "[stderr]\n"+s)
	}
	if exitCode != 0 {
		sections = append(sections, fmt.Sprintf("[exit code: %d]", exitCode))
	}
	if len(sections) == 0 {
		return "(no output)"
	}
	return strings.Join(sections, "\n")
}
