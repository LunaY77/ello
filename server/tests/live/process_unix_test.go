//go:build live_l1 && !windows

package live_test

import (
	"errors"
	"os"
	"syscall"
)

// terminateProcess requests graceful shutdown of a live binary process via
// SIGTERM using its exact PID handle (never pkill/killall).
func terminateProcess(p *os.Process) error {
	if p == nil {
		return nil
	}
	err := p.Signal(syscall.SIGTERM)
	if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// isProcessAlive reports whether pid still exists in the OS process table.
func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
