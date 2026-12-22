//go:build !windows

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

type unixPGIDGuard struct {
	mu     sync.Mutex
	pgids  map[int]struct{}
	closed bool
}

// NewTreeGuard creates a POSIX process-group guard that isolates spawned
// commands in dedicated process groups and terminates them cleanly on Close or
// Terminate.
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
// It rejects pgid <= 1 and the caller's own process group so Close/Terminate
// can never signal init or terminate ello-server's own process group if
// ConfigureCmd was omitted.
func (g *unixPGIDGuard) Attach(pid int) error {
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("%w: pid %d", ErrInvalidPID, pid)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return ErrGuardClosed
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			// On macOS/XNU, getpgid returns ESRCH once a fast child enters zombie
			// state before Wait() reaps it. If ConfigureCmd placed it in PGID==pid
			// and any descendant in that process group is still alive, continue
			// tracking that PGID; otherwise report ErrProcessExited so callers can
			// distinguish clean instant exit from real attach failures.
			if !isProtectedPGID(pid) && anyPGIDAlive([]int{pid}) {
				g.pgids[pid] = struct{}{}
				return nil
			}
			return fmt.Errorf("%w: resolve pgid for pid %d: %w", ErrProcessExited, pid, err)
		}
		return fmt.Errorf("resolve pgid for pid %d: %w", pid, err)
	}
	if isProtectedPGID(pgid) {
		return fmt.Errorf("%w: refusing unsafe pgid %d for pid %d (caller pgid=%d)", ErrInvalidPID, pgid, pid, syscall.Getpgrp())
	}
	g.pgids[pgid] = struct{}{}
	return nil
}

// AssignedPIDs returns a sorted snapshot of tracked PGIDs.
func (g *unixPGIDGuard) AssignedPIDs() []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]int, 0, len(g.pgids))
	for pgid := range g.pgids {
		out = append(out, pgid)
	}
	slices.Sort(out)
	return out
}

// IsOpen reports whether the guard is still open and accepting attachments.
func (g *unixPGIDGuard) IsOpen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.closed
}

// CloseWithoutKill marks the guard closed and clears tracked PGIDs without
// sending any signal to live process groups.
func (g *unixPGIDGuard) CloseWithoutKill() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	clear(g.pgids)
	return nil
}

// Terminate sends SIGTERM to all tracked process groups, waits up to grace for
// them to exit, and escalates to SIGKILL for any surviving groups. It releases
// all internal locks before issuing syscalls.
func (g *unixPGIDGuard) Terminate(ctx context.Context, grace time.Duration) (StopSignal, error) {
	targets := g.takeTargetsLocked()
	if len(targets) == 0 {
		return StopSignalNone, nil
	}

	signalUsed := StopSignalNone
	var firstErr error

	if grace > 0 {
		sentTerm, err := signalPGIDs(targets, syscall.SIGTERM)
		if err != nil {
			firstErr = err
		}
		if sentTerm {
			signalUsed = StopSignalTerm
			if waitPGIDsGone(ctx, targets, grace) {
				return signalUsed, firstErr
			}
		}
	}

	sentKill, err := signalPGIDs(targets, syscall.SIGKILL)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	if sentKill {
		signalUsed = StopSignalKill
		waitPGIDsGone(ctx, targets, 250*time.Millisecond)
	}
	return signalUsed, firstErr
}

// Close immediately sends SIGKILL to every tracked process group.
func (g *unixPGIDGuard) Close() error {
	targets := g.takeTargetsLocked()
	if len(targets) == 0 {
		return nil
	}
	_, err := signalPGIDs(targets, syscall.SIGKILL)
	return err
}

func (g *unixPGIDGuard) takeTargetsLocked() []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	g.closed = true
	targets := make([]int, 0, len(g.pgids))
	for pgid := range g.pgids {
		targets = append(targets, pgid)
	}
	clear(g.pgids)
	return targets
}

func isProtectedPGID(pgid int) bool {
	return pgid <= 1 || pgid == syscall.Getpgrp() || pgid == os.Getpid()
}

func signalPGIDs(targets []int, sig syscall.Signal) (bool, error) {
	sent := false
	var firstErr error
	for _, pgid := range targets {
		if isProtectedPGID(pgid) {
			continue
		}
		err := syscall.Kill(-pgid, sig)
		if err == nil {
			sent = true
			continue
		}
		if errors.Is(err, syscall.ESRCH) {
			continue
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("signal pgid %d with %v: %w", pgid, sig, err)
		}
	}
	return sent, firstErr
}

func anyPGIDAlive(targets []int) bool {
	for _, pgid := range targets {
		if isProtectedPGID(pgid) {
			continue
		}
		err := syscall.Kill(-pgid, 0)
		if err == nil || errors.Is(err, syscall.EPERM) {
			return true
		}
	}
	return false
}

func waitPGIDsGone(ctx context.Context, targets []int, limit time.Duration) bool {
	if !anyPGIDAlive(targets) {
		return true
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return !anyPGIDAlive(targets)
		case <-timer.C:
			return !anyPGIDAlive(targets)
		case <-ticker.C:
			if !anyPGIDAlive(targets) {
				return true
			}
		}
	}
}

// IsProcessAlive reports whether pid currently exists and is not yet reaped.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitSinglePIDGone(ctx context.Context, pid int, limit time.Duration) bool {
	if !IsProcessAlive(pid) {
		return true
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return !IsProcessAlive(pid)
		case <-timer.C:
			return !IsProcessAlive(pid)
		case <-ticker.C:
			if !IsProcessAlive(pid) {
				return true
			}
		}
	}
}

// terminatePIDFallback terminates a live POSIX process (signaling its isolated
// process group when distinct from the caller's own PGID, or falling back to
// direct PID SIGTERM -> SIGKILL) when a lease is reclaimed before a terminal's
// TreeGuard has been committed.
func terminatePIDFallback(ctx context.Context, pid int, grace time.Duration) (StopSignal, error) {
	if pid <= 1 || pid == os.Getpid() {
		return StopSignalNone, fmt.Errorf("%w: pid %d", ErrInvalidPID, pid)
	}
	if !IsProcessAlive(pid) {
		return StopSignalNone, nil
	}

	if pgid, err := syscall.Getpgid(pid); err == nil && !isProtectedPGID(pgid) {
		g := &unixPGIDGuard{pgids: map[int]struct{}{pgid: {}}}
		sig, tErr := g.Terminate(ctx, grace)
		if !IsProcessAlive(pid) {
			return sig, tErr
		}
	}

	sigUsed := StopSignalNone
	var firstErr error
	if grace > 0 {
		if err := syscall.Kill(pid, syscall.SIGTERM); err == nil {
			sigUsed = StopSignalTerm
			if waitSinglePIDGone(ctx, pid, grace) {
				return sigUsed, nil
			}
		} else if !errors.Is(err, syscall.ESRCH) {
			firstErr = fmt.Errorf("signal pid %d with SIGTERM: %w", pid, err)
		}
	}
	if !IsProcessAlive(pid) {
		return sigUsed, firstErr
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err == nil {
		sigUsed = StopSignalKill
		waitSinglePIDGone(ctx, pid, 250*time.Millisecond)
	} else if !errors.Is(err, syscall.ESRCH) && firstErr == nil {
		firstErr = fmt.Errorf("signal pid %d with SIGKILL: %w", pid, err)
	}
	return sigUsed, firstErr
}
