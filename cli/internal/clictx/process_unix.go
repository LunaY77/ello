//go:build !windows

package clictx

import (
	"errors"
	"os"
	"syscall"
)

// IsProcessAlive reports whether a process with the given PID currently exists.
func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil || p == nil {
		return false
	}
	defer func() {
		_ = p.Release()
	}()
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
