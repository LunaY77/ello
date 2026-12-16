package workspacert

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/pty"
)

// RootPIDEntry associates an optional terminal ID with a running root PID.
type RootPIDEntry struct {
	TerminalID *string
	PID        int
}

// ManagedTerminal wraps a pkg/pty.ManagedSession with Ello terminal metadata,
// attached-client reference counting, and foreground process inspection.
type ManagedTerminal struct {
	id         string
	worktreeID string
	cwd        string
	shell      string
	title      string
	createdAt  string
	managed    *pty.ManagedSession

	attached atomic.Int64

	mu       sync.Mutex
	exitedAt *string
}

// ID returns the unique terminal identifier (prefixed with "term_").
func (t *ManagedTerminal) ID() string { return t.id }

// WorktreeID returns the owning worktree identifier.
func (t *ManagedTerminal) WorktreeID() string { return t.worktreeID }

// PID returns the root shell OS process identifier.
func (t *ManagedTerminal) PID() int { return t.managed.Session.PID() }

// Size returns the current terminal (cols, rows).
func (t *ManagedTerminal) Size() (int, int) { return t.managed.Session.Size() }

// Status returns "running" or "exited".
func (t *ManagedTerminal) Status() string {
	if _, exited := t.managed.Session.ExitCode(); exited || t.managed.Session.IsClosed() {
		return "exited"
	}
	return "running"
}

// ExitCode returns (code, true) once the PTY process has exited.
func (t *ManagedTerminal) ExitCode() (int, bool) {
	return t.managed.Session.ExitCode()
}

// Write forwards input bytes to the underlying PTY session.
func (t *ManagedTerminal) Write(p []byte) (int, error) {
	if t.Status() == "exited" {
		return 0, errno.Conflict.WithMessage("Terminal process has already exited.")
	}
	return t.managed.Session.Write(p)
}

// Resize updates the PTY window dimensions.
func (t *ManagedTerminal) Resize(cols, rows int) error {
	if t.Status() == "exited" {
		return errno.Conflict.WithMessage("Terminal process has already exited.")
	}
	if err := t.managed.Session.Resize(cols, rows); err != nil {
		if errors.Is(err, pty.ErrInvalidDimensions) {
			return errno.InvalidParameter.WithMessage(err.Error())
		}
		if errors.Is(err, pty.ErrSessionClosed) {
			return errno.Conflict.WithMessage("Terminal process has already exited.")
		}
		return err
	}
	return nil
}

// SendSignal delivers a portable terminal signal to the PTY session.
func (t *ManagedTerminal) SendSignal(sig pty.SignalName) error {
	if t.Status() == "exited" {
		return errno.Conflict.WithMessage("Terminal process has already exited.")
	}
	var signaler interface {
		SendSignal(pty.SignalName) error
	} = t.managed.Session
	if err := signaler.SendSignal(sig); err != nil {
		if errors.Is(err, pty.ErrUnsupportedSignal) {
			return errno.InvalidParameter.WithMessage(err.Error())
		}
		if errors.Is(err, pty.ErrSessionClosed) {
			return errno.Conflict.WithMessage("Terminal process has already exited.")
		}
		return err
	}
	return nil
}

// Subscribe atomically snapshots the UTF-8-aligned ring buffer and subscribes
// to live PTY output/exit events.
func (t *ManagedTerminal) Subscribe() *pty.Subscription {
	return t.managed.Subscribe()
}

// RingBuffer returns the terminal's bounded scrollback ring buffer.
func (t *ManagedTerminal) RingBuffer() *pty.ByteRingBuffer {
	return t.managed.RingBuffer()
}

// AttachClient increments the active WebSocket client counter and returns an
// idempotent detach function.
func (t *ManagedTerminal) AttachClient() func() {
	t.attached.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			t.attached.Add(-1)
		})
	}
}

// ForegroundProcessState reports whether an active child process is running
// under the shell and its human-readable label.
func (t *ManagedTerminal) ForegroundProcessState(ctx context.Context) (bool, string) {
	if t.Status() != "running" {
		return false, ""
	}
	meta := collectProcessMetadata(ctx, t.PID())
	if !meta.HasActiveForegroundProcess {
		return false, ""
	}
	if meta.ForegroundProcess != nil {
		if meta.ForegroundProcess.Name != "" {
			return true, meta.ForegroundProcess.Name
		}
		return true, meta.ForegroundProcess.Cmdline
	}
	return true, ""
}

// Snapshot captures a read-only TerminalSnapshot including live foreground process metadata.
func (t *ManagedTerminal) Snapshot(ctx context.Context) *TerminalSnapshot {
	cols, rows := t.Size()
	status := t.Status()
	var exitCode *int
	if code, exited := t.ExitCode(); exited {
		c := code
		exitCode = &c
	}
	t.mu.Lock()
	exitedAt := t.exitedAt
	t.mu.Unlock()

	var meta TerminalProcessMetadata
	if status == "running" {
		meta = collectProcessMetadata(ctx, t.PID())
	} else {
		meta.ShellPID = t.PID()
		meta.PGID = t.PID()
	}
	pgid := meta.PGID
	if pgid <= 0 {
		pgid = t.PID()
	}
	if pgid <= 0 {
		pgid = 1
	}
	pid := t.PID()
	if pid <= 0 {
		pid = 1
	}
	return &TerminalSnapshot{
		ID:                         t.id,
		WorktreeID:                 t.worktreeID,
		Cwd:                        t.cwd,
		Shell:                      t.shell,
		Title:                      t.title,
		Cols:                       cols,
		Rows:                       rows,
		Status:                     status,
		PID:                        pid,
		PGID:                       pgid,
		ExitCode:                   exitCode,
		HasActiveForegroundProcess: meta.HasActiveForegroundProcess,
		ForegroundProcess:          meta.ForegroundProcess,
		ActiveProcessCount:         meta.ActiveProcessCount,
		AttachedClients:            int(max(0, t.attached.Load())),
		CreatedAt:                  t.createdAt,
		ExitedAt:                   exitedAt,
	}
}
