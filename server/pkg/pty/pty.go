// Package pty wraps aymanbagabas/go-pty with cross-platform process-tree
// cleanup (Windows Job Object / POSIX PGID) and lock-safe teardown.
package pty

import (
	"errors"
	"fmt"
	"io"
	"sync"

	gopty "github.com/aymanbagabas/go-pty"

	"github.com/LunaY77/ello/server/pkg/proc"
)

// Session owns a running pseudo-terminal, its command handle, and its process
// tree guard so closing the session terminates both parent and descendants
// without holding write-backpressure locks.
type Session struct {
	pty   gopty.Pty
	cmd   *gopty.Cmd
	guard proc.TreeGuard

	writeMu   sync.Mutex
	closeOnce sync.Once
	pid       int
}

// Start launches name with args attached to a new pseudo-terminal sized to
// cols x rows and guarded by a platform TreeGuard.
func Start(cols, rows int, name string, args ...string) (*Session, error) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 30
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

	cmd := pt.Command(name, args...)
	if err := cmd.Start(); err != nil {
		_ = guard.Close()
		_ = pt.Close()
		return nil, fmt.Errorf("start pty command %q: %w", name, err)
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
		pid:   pid,
	}, nil
}

// PID returns the OS process identifier of the PTY root command.
func (s *Session) PID() int {
	return s.pid
}

// Read reads terminal output bytes from the PTY master.
func (s *Session) Read(p []byte) (int, error) {
	return s.pty.Read(p)
}

// Write sends input bytes to the PTY master serialized by writeMu.
func (s *Session) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.pty.Write(p)
}

// Resize updates the PTY terminal grid dimensions.
func (s *Session) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return errors.New("pty dimensions must be positive")
	}
	return s.pty.Resize(cols, rows)
}

// Wait waits for the root PTY command to exit.
func (s *Session) Wait() error {
	return s.cmd.Wait()
}

// Close terminates the process tree first (without holding writeMu to avoid
// backpressure deadlock) and then closes the PTY descriptor.
func (s *Session) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		if s.guard != nil {
			if err := s.guard.Close(); err != nil {
				closeErr = err
			}
		}
		if s.pty != nil {
			if err := s.pty.Close(); err != nil && closeErr == nil && !errors.Is(err, io.ErrClosedPipe) {
				closeErr = err
			}
		}
	})
	return closeErr
}
