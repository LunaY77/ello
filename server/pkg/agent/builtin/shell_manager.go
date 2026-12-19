package builtin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	// defaultExitedShellTTL bounds how long completed background shells remain
	// readable before automatic eviction.
	defaultExitedShellTTL = 10 * time.Minute
	// maxRetainedExitedShells caps retained completed background shells in memory.
	maxRetainedExitedShells = 64
)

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
	exitedAt     time.Time
	extraSecrets []string
}

// ShellManagerOption customizes a ShellManager instance.
type ShellManagerOption func(*ShellManager)

// WithShellExtraEnv configures default domain-agnostic subprocess environment
// overrides and sensitive-key allowlist entries applied to background shells
// launched by this ShellManager. Maps are defensively cloned.
func WithShellExtraEnv(extraEnv map[string]string, extraPass map[string]struct{}) ShellManagerOption {
	return func(m *ShellManager) {
		m.extraEnv = maps.Clone(extraEnv)
		m.extraEnvPass = maps.Clone(extraPass)
	}
}

// ShellManager owns background shell subprocesses bound to proc.TreeGuard so
// every spawned command tree is deterministically reaped on cancel or Close,
// while completed entries are bounded by TTL and capacity limits.
type ShellManager struct {
	mu              sync.RWMutex
	shells          map[string]*backgroundShell
	exitedTTL       time.Duration
	maxRetainedExit int
	extraEnv        map[string]string
	extraEnvPass    map[string]struct{}
}

// NewShellManager creates an empty ShellManager with bounded exited-shell retention.
func NewShellManager(opts ...ShellManagerOption) *ShellManager {
	m := &ShellManager{
		shells:          make(map[string]*backgroundShell, 4),
		exitedTTL:       defaultExitedShellTTL,
		maxRetainedExit: maxRetainedExitedShells,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Start launches command in the background under proc.TreeGuard using the
// ShellManager's configured ExtraEnv/ExtraEnvPass and returns its task_id.
func (m *ShellManager) Start(ctx context.Context, workDir, command string) (string, error) {
	return m.StartWithEnv(ctx, workDir, command, nil, nil)
}

// StartWithEnv launches command in the background under proc.TreeGuard with
// optional per-call environment overrides and allowlist entries (falling back
// to the manager's configured defaults when both maps are nil) and returns its
// task_id.
func (m *ShellManager) StartWithEnv(
	ctx context.Context,
	workDir, command string,
	extraEnv map[string]string,
	extraPass map[string]struct{},
) (string, error) {
	if extraEnv == nil && extraPass == nil {
		extraEnv = m.extraEnv
		extraPass = m.extraEnvPass
	}
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return "", agent.WrapError(agent.ErrKindTool, "create process tree guard", err)
	}
	cmd := buildShellCommand(context.WithoutCancel(ctx), workDir, command, extraEnv, extraPass)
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
		cmd:          cmd,
		guard:        guard,
		stdin:        stdinPipe,
		done:         make(chan struct{}),
		notify:       make(chan struct{}, 1),
		extraSecrets: envguard.CollectAllowlistedSensitiveValues(extraEnv, extraPass),
	}
	m.mu.Lock()
	m.pruneExitedLocked(time.Now())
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
		sh.exitedAt = time.Now()
		sh.mu.Unlock()
		_ = guard.Close()
		close(sh.done)
		sh.signal()
		m.pruneExited()
	})
	return taskID, nil
}

// ReadNew optionally writes/closes stdin and returns new output since the last read.
func (m *ShellManager) ReadNew(ctx context.Context, taskID string, stdinText *string, closeStdin bool, wait time.Duration) (string, *int, error) {
	out, exitCode, _, err := m.ReadNewWithSecrets(ctx, taskID, stdinText, closeStdin, wait)
	return out, exitCode, err
}

// ReadNewWithSecrets atomically reads new output since the last read alongside
// a defensive snapshot of any allowlisted sensitive env values injected into
// taskID. Capturing extraSecrets before pruneExited runs guarantees that exited
// background shells evicted upon read still have their output redacted.
func (m *ShellManager) ReadNewWithSecrets(
	ctx context.Context,
	taskID string,
	stdinText *string,
	closeStdin bool,
	wait time.Duration,
) (string, *int, []string, error) {
	sh, ok := m.get(taskID)
	if !ok {
		return "", nil, nil, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Task %s is not a background bash command", taskID))
	}
	secrets := slices.Clone(sh.extraSecrets)
	if stdinText != nil {
		if err := sh.writeStdin(*stdinText); err != nil {
			return "", nil, secrets, err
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
			return "", nil, secrets, ctx.Err()
		case <-sh.done:
		case <-sh.notify:
		case <-timer.C:
		}
	}
	out, exitCode, err := sh.consumeUnread()
	if exitCode != nil {
		m.pruneExited()
	}
	return out, exitCode, secrets, err
}

// PruneExited removes completed background shells older than maxAge (or all
// completed shells when maxAge <= 0) and returns the number of removed entries.
func (m *ShellManager) PruneExited(maxAge time.Duration) int {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	removed := 0
	for id, sh := range m.shells {
		exited, exitedAt := sh.exitState()
		if !exited {
			continue
		}
		if maxAge <= 0 || now.Sub(exitedAt) >= maxAge {
			delete(m.shells, id)
			removed++
		}
	}
	return removed
}

func (m *ShellManager) pruneExited() {
	m.mu.Lock()
	m.pruneExitedLocked(time.Now())
	m.mu.Unlock()
}

func (m *ShellManager) pruneExitedLocked(now time.Time) {
	ttl := m.exitedTTL
	if ttl <= 0 {
		ttl = defaultExitedShellTTL
	}
	capLimit := m.maxRetainedExit
	if capLimit <= 0 {
		capLimit = maxRetainedExitedShells
	}

	type exitedEntry struct {
		id       string
		exitedAt time.Time
	}
	var retained []exitedEntry
	for id, sh := range m.shells {
		exited, exitedAt := sh.exitState()
		if !exited {
			continue
		}
		if now.Sub(exitedAt) >= ttl {
			delete(m.shells, id)
			continue
		}
		retained = append(retained, exitedEntry{id: id, exitedAt: exitedAt})
	}
	if len(retained) <= capLimit {
		return
	}
	// Evict oldest exited shells until within capacity limit.
	for len(retained) > capLimit {
		oldestIdx := 0
		for i := 1; i < len(retained); i++ {
			if retained[i].exitedAt.Before(retained[oldestIdx].exitedAt) {
				oldestIdx = i
			}
		}
		delete(m.shells, retained[oldestIdx].id)
		retained = append(retained[:oldestIdx], retained[oldestIdx+1:]...)
	}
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

// ExtraSecrets returns a defensive copy of any allowlisted sensitive env values
// injected into taskID so output readers can scrub them via SecretRedactor.
func (m *ShellManager) ExtraSecrets(taskID string) []string {
	sh, ok := m.get(taskID)
	if !ok || len(sh.extraSecrets) == 0 {
		return nil
	}
	return slices.Clone(sh.extraSecrets)
}

func (m *ShellManager) defaultExtraEnv() (map[string]string, map[string]struct{}) {
	return maps.Clone(m.extraEnv), maps.Clone(m.extraEnvPass)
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

func (s *backgroundShell) exitState() (bool, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exitCode == nil {
		return false, time.Time{}
	}
	return true, s.exitedAt
}

func (s *backgroundShell) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}
