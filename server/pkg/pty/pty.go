// Package pty wraps aymanbagabas/go-pty with 4 production-grade ConPTY/PTY
// safety guardrails: UTF-8 encoding safety, write-backpressure lock decoupled
// from Close/Kill, reliable exit-code & process-tree cleanup (Windows Job
// Object / POSIX PGID), and race-free concurrent Resize + Close.
package pty

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	gopty "github.com/aymanbagabas/go-pty"

	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// Dimension bounds enforced across all PTY sessions.
const (
	DefaultCols = 120
	DefaultRows = 30
	MinCols     = 1
	MaxCols     = 1000
	MinRows     = 1
	MaxRows     = 500
)

// Sentinel errors returned by PTY sessions and Manager.
var (
	// ErrInvalidDimensions indicates cols or rows fell outside [Min, Max].
	ErrInvalidDimensions = errors.New("pty dimensions out of valid range")
	// ErrSessionClosed indicates the PTY session has already been closed.
	ErrSessionClosed = errors.New("pty session is closed")
	// ErrSessionNotFound indicates the requested terminal ID is not registered.
	ErrSessionNotFound = errors.New("pty session not found")
	// ErrSessionLimitReached indicates per-worktree or global terminal quota is full.
	ErrSessionLimitReached = errors.New("pty session limit reached")
	// ErrUnsupportedSignal indicates an unrecognized terminal signal name.
	ErrUnsupportedSignal = errors.New("unsupported terminal signal")
)

// SignalName identifies a portable terminal signal supported by Session.SendSignal.
type SignalName string

// Supported portable terminal signals.
const (
	SignalINT   SignalName = "SIGINT"
	SignalQUIT  SignalName = "SIGQUIT"
	SignalTSTP  SignalName = "SIGTSTP"
	SignalTERM  SignalName = "SIGTERM"
	SignalHUP   SignalName = "SIGHUP"
	SignalKILL  SignalName = "SIGKILL"
	SignalWINCH SignalName = "SIGWINCH"
)

// StartOptions configures a new PTY Session launched by StartWithOptions.
type StartOptions struct {
	Cols    int
	Rows    int
	Dir     string
	Env     []string
	Command string
	Args    []string
}

// Session owns a running pseudo-terminal, its command handle, and its process
// tree guard so closing the session terminates both parent and descendants
// without ever acquiring writeMu (eliminating write-backpressure deadlocks).
type Session struct {
	pty   gopty.Pty
	cmd   *gopty.Cmd
	guard proc.TreeGuard

	// writeMu serializes Write and WriteControl calls exclusively.
	// Close and Kill MUST NEVER acquire writeMu so a blocked Write cannot
	// deadlock teardown.
	writeMu sync.Mutex
	decoder utf8ChunkDecoder

	// stateMu serializes Resize and pty.Close against each other (separate
	// from writeMu) so concurrent Resize + Close is race-free under -race.
	stateMu sync.Mutex
	cols    int
	rows    int
	closed  bool

	closing   atomic.Bool
	closeOnce sync.Once
	pid       int

	waitOnce sync.Once
	waitErr  error
	exitCode int
	exited   atomic.Bool
}

// Start launches name with args attached to a new pseudo-terminal sized to
// cols x rows and guarded by a platform TreeGuard. Zero cols/rows default to
// 120x30; negative or oversized dimensions return ErrInvalidDimensions.
func Start(cols, rows int, name string, args ...string) (*Session, error) {
	return StartWithOptions(StartOptions{
		Cols:    cols,
		Rows:    rows,
		Command: name,
		Args:    args,
	})
}

// StartWithOptions launches a command inside a new pseudo-terminal with
// explicit working directory, environment, and dimensions.
func StartWithOptions(opts StartOptions) (*Session, error) {
	if strings.TrimSpace(opts.Command) == "" {
		return nil, errors.New("pty command must not be empty")
	}
	cols, rows, err := resolveInitialDimensions(opts.Cols, opts.Rows)
	if err != nil {
		return nil, err
	}

	pt, err := gopty.New()
	if err != nil {
		return nil, fmt.Errorf("create pty: %w", err)
	}
	if err := pt.Resize(cols, rows); err != nil {
		_ = pt.Close()
		return nil, fmt.Errorf("resize pty: %w", err)
	}

	guard, err := proc.NewTreeGuard()
	if err != nil {
		_ = pt.Close()
		return nil, fmt.Errorf("create process tree guard: %w", err)
	}

	cmd := pt.Command(opts.Command, opts.Args...)
	if opts.Dir != "" {
		cmd.Dir = opts.Dir
	}
	if len(opts.Env) > 0 {
		cmd.Env = opts.Env
	} else {
		// Strip sensitive host credentials by default when no curated Env is provided.
		cmd.Env = envguard.SanitizeEnv(os.Environ())
	}
	if err := cmd.Start(); err != nil {
		_ = guard.Close()
		_ = pt.Close()
		return nil, fmt.Errorf("start pty command %q: %w", opts.Command, err)
	}

	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		if err := guard.Attach(pid); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = guard.Close()
			_ = pt.Close()
			return nil, fmt.Errorf("attach pty pid %d to tree guard: %w", pid, err)
		}
	}

	return &Session{
		pty:   pt,
		cmd:   cmd,
		guard: guard,
		cols:  cols,
		rows:  rows,
		pid:   pid,
	}, nil
}

func resolveInitialDimensions(cols, rows int) (int, int, error) {
	if cols == 0 {
		cols = DefaultCols
	}
	if rows == 0 {
		rows = DefaultRows
	}
	if err := validateDimensions(cols, rows); err != nil {
		return 0, 0, err
	}
	return cols, rows, nil
}

func validateDimensions(cols, rows int) error {
	if cols < MinCols || cols > MaxCols || rows < MinRows || rows > MaxRows {
		return fmt.Errorf("%w: cols=%d rows=%d (allowed cols %d..%d, rows %d..%d)",
			ErrInvalidDimensions, cols, rows, MinCols, MaxCols, MinRows, MaxRows)
	}
	return nil
}

// PID returns the OS process identifier of the PTY root command.
func (s *Session) PID() int {
	return s.pid
}

// Size returns the current terminal width (cols) and height (rows).
func (s *Session) Size() (int, int) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.cols, s.rows
}

// IsClosed reports whether Close or Kill has been initiated on this session.
func (s *Session) IsClosed() bool {
	return s.closing.Load()
}

// Read reads terminal output bytes from the PTY master.
func (s *Session) Read(p []byte) (int, error) {
	if s.closing.Load() {
		return 0, io.EOF
	}
	return s.pty.Read(p)
}

// Write sends UTF-8 input bytes to the PTY master serialized by writeMu.
// Split multi-byte UTF-8 sequences across consecutive Write calls are safely
// reassembled so Windows ConPTY never observes half-decoded runes.
func (s *Session) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.closing.Load() {
		return 0, ErrSessionClosed
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if s.closing.Load() {
		return 0, ErrSessionClosed
	}
	encoded := s.decoder.Decode(p)
	if len(encoded) == 0 {
		return len(p), nil
	}
	if err := writeAll(s.pty, encoded); err != nil {
		if s.closing.Load() {
			return 0, ErrSessionClosed
		}
		return 0, err
	}
	return len(p), nil
}

// WriteControl writes a single raw ASCII control byte (such as 0x03 for Ctrl+C)
// serialized by writeMu without disturbing any buffered incomplete UTF-8 rune.
func (s *Session) WriteControl(ctrl byte) error {
	if s.closing.Load() {
		return ErrSessionClosed
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closing.Load() {
		return ErrSessionClosed
	}
	return writeAll(s.pty, []byte{ctrl})
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// Resize validates and updates the PTY terminal grid dimensions safely under
// stateMu so concurrent Resize and Close calls never race.
func (s *Session) Resize(cols, rows int) error {
	if err := validateDimensions(cols, rows); err != nil {
		return err
	}
	if s.closing.Load() {
		return ErrSessionClosed
	}

	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.closed || s.closing.Load() {
		return ErrSessionClosed
	}
	if err := s.pty.Resize(cols, rows); err != nil {
		if s.closing.Load() {
			return ErrSessionClosed
		}
		return fmt.Errorf("resize pty to %dx%d: %w", cols, rows, err)
	}
	s.cols = cols
	s.rows = rows
	return nil
}

// SendSignal delivers a portable terminal signal to the running session:
//   - SIGINT/SIGQUIT/SIGTSTP are written as ASCII control bytes (0x03/0x1C/0x1A)
//     so only the foreground job is signaled across POSIX PTY and Windows ConPTY.
//   - SIGWINCH re-applies the current grid size.
//   - SIGTERM/SIGHUP deliver the corresponding POSIX process-group signal
//     directly without SIGKILL escalation or closing TreeGuard (on Windows,
//     where POSIX signals do not exist, they terminate the Job Object).
//   - SIGKILL immediately hard-terminates the process tree and closes the PTY.
func (s *Session) SendSignal(raw SignalName) error {
	if s.closing.Load() {
		return ErrSessionClosed
	}
	sig := SignalName(strings.ToUpper(strings.TrimSpace(string(raw))))
	switch sig {
	case SignalINT:
		return s.WriteControl(0x03)
	case SignalQUIT:
		return s.WriteControl(0x1c)
	case SignalTSTP:
		return s.WriteControl(0x1a)
	case SignalWINCH:
		cols, rows := s.Size()
		return s.Resize(cols, rows)
	case SignalTERM, SignalHUP:
		return s.sendProcessGroupSignal(sig)
	case SignalKILL:
		return s.Close()
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedSignal, raw)
	}
}

// Wait waits for the root PTY command to exit and caches its exit code.
// Calling Wait more than once is idempotent and returns the same outcome.
func (s *Session) Wait() error {
	s.waitOnce.Do(func() {
		err := s.cmd.Wait()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		s.waitErr = err
		s.exitCode = code
		s.exited.Store(true)
	})
	return s.waitErr
}

// ExitCode returns the cached process exit code and whether Wait has observed
// process termination.
func (s *Session) ExitCode() (int, bool) {
	if !s.exited.Load() {
		return 0, false
	}
	return s.exitCode, true
}

// Kill immediately terminates the process tree and closes the PTY descriptor.
func (s *Session) Kill() error {
	return s.Close()
}

// Close terminates the process tree first (without holding writeMu or stateMu
// to avoid backpressure deadlock) and then closes the PTY descriptor under
// stateMu so concurrent Resize calls never race with handle closure.
func (s *Session) Close() error {
	var closeErr error
	s.closing.Store(true)
	s.closeOnce.Do(func() {
		if s.guard != nil {
			if err := s.guard.Close(); err != nil {
				closeErr = err
			}
		}
		s.stateMu.Lock()
		s.closed = true
		pt := s.pty
		s.stateMu.Unlock()

		if pt != nil {
			if err := pt.Close(); err != nil && closeErr == nil && !errors.Is(err, io.ErrClosedPipe) {
				closeErr = err
			}
		}
	})
	return closeErr
}
