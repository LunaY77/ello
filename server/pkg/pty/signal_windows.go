//go:build windows

package pty

import (
	"context"
	"time"
)

// sendProcessGroupSignal maps SIGTERM/SIGHUP on Windows (which lacks POSIX
// job signals) to terminating the session's Job Object guard.
func (s *Session) sendProcessGroupSignal(_ SignalName) error {
	if s.guard != nil {
		_, err := s.guard.Terminate(context.Background(), 400*time.Millisecond)
		return err
	}
	return nil
}
