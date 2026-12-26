//go:build !windows

package pty

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// sendProcessGroupSignal delivers SIGTERM or SIGHUP directly to the tracked
// POSIX process group(s) without escalating to SIGKILL or closing s.guard.
func (s *Session) sendProcessGroupSignal(sig SignalName) error {
	var osSig syscall.Signal
	switch sig {
	case SignalTERM:
		osSig = syscall.SIGTERM
	case SignalHUP:
		osSig = syscall.SIGHUP
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedSignal, sig)
	}

	var targets []int
	if s.guard != nil {
		targets = s.guard.AssignedPIDs()
	}

	callerPgrp := syscall.Getpgrp()
	callerPID := os.Getpid()
	var firstErr error
	sent := false
	for _, pgid := range targets {
		if pgid <= 1 || pgid == callerPgrp || pgid == callerPID {
			continue
		}
		if err := syscall.Kill(-pgid, osSig); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				continue
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("signal pty process group %d with %s: %w", pgid, sig, err)
			}
			continue
		}
		sent = true
	}
	if !sent && firstErr == nil && s.pid > 1 && s.pid != callerPID {
		if pgid, err := syscall.Getpgid(s.pid); err == nil && pgid > 1 && pgid != callerPgrp && pgid != callerPID {
			if kErr := syscall.Kill(-pgid, osSig); kErr != nil && !errors.Is(kErr, syscall.ESRCH) {
				return fmt.Errorf("signal pty process group %d with %s: %w", pgid, sig, kErr)
			}
			return nil
		}
		if kErr := syscall.Kill(s.pid, osSig); kErr != nil && !errors.Is(kErr, syscall.ESRCH) {
			return fmt.Errorf("signal pty pid %d with %s: %w", s.pid, sig, kErr)
		}
	}
	return firstErr
}
