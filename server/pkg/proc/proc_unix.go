//go:build !windows

package proc

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
)

type unixPGIDGuard struct {
	mu     sync.Mutex
	pgids  map[int]struct{}
	closed bool
}

// NewTreeGuard creates a POSIX process-group guard that kills every tracked
// process group via SIGKILL on Close.
func NewTreeGuard() (TreeGuard, error) {
	return &unixPGIDGuard{
		pgids: make(map[int]struct{}, 4),
	}, nil
}

// ConfigureCmd places cmd in its own process group so negative-PID signaling
// reaches all descendant processes.
func (g *unixPGIDGuard) ConfigureCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// Attach records the process group ID for pid. Duplicate calls are safe no-ops.
// It rejects pgid <= 1 and the caller's own process group so Close can never
// signal init or terminate ello-server's own process group if ConfigureCmd was
// omitted.
func (g *unixPGIDGuard) Attach(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid pid %d", pid)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errors.New("process group guard is already closed")
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		return fmt.Errorf("resolve pgid for pid %d: %w", pid, err)
	}
	if pgid <= 1 || pgid == syscall.Getpgrp() {
		return fmt.Errorf("refusing to attach unsafe pgid %d for pid %d (caller pgid=%d)", pgid, pid, syscall.Getpgrp())
	}
	g.pgids[pgid] = struct{}{}
	return nil
}

// Close sends SIGKILL to every tracked process group.
func (g *unixPGIDGuard) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	targets := make([]int, 0, len(g.pgids))
	for pgid := range g.pgids {
		targets = append(targets, pgid)
	}
	g.mu.Unlock()

	var firstErr error
	for _, pgid := range targets {
		if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// IsProcessAlive reports whether pid currently exists and is not yet reaped.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
