//go:build !windows

package pty_test

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/pty"
)

// TestPTYSendSignalTERMAndHUPDoNotForceKillOrDestroyGuard verifies that
// SendSignal(SIGTERM/SIGHUP) delivers the exact POSIX signal to the process
// group without escalating to SIGKILL or destroying the underlying TreeGuard.
func TestPTYSendSignalTERMAndHUPDoNotForceKillOrDestroyGuard(t *testing.T) {
	script := `trap 'echo GOT_TERM' TERM; trap 'echo GOT_HUP' HUP; echo READY; while :; do sleep 0.05; done`
	sess, err := pty.Start(80, 24, "sh", "-c", script)
	if err != nil {
		t.Fatalf("pty.Start: %v", err)
	}
	defer func() {
		_ = sess.Close()
	}()

	var (
		mu       sync.Mutex
		buf      bytes.Buffer
		notifyCh = make(chan struct{}, 16)
	)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		tmp := make([]byte, 1024)
		for {
			n, rErr := sess.Read(tmp)
			if n > 0 {
				mu.Lock()
				buf.Write(tmp[:n])
				mu.Unlock()
				select {
				case notifyCh <- struct{}{}:
				default:
				}
			}
			if rErr != nil {
				return
			}
		}
	}()

	waitFor := func(substr string) {
		t.Helper()
		deadline := time.NewTimer(8 * time.Second)
		defer deadline.Stop()
		for {
			mu.Lock()
			found := strings.Contains(buf.String(), substr)
			mu.Unlock()
			if found {
				return
			}
			select {
			case <-notifyCh:
			case <-deadline.C:
				mu.Lock()
				snap := buf.String()
				mu.Unlock()
				t.Fatalf("timed out waiting for %q in PTY output: %q", substr, snap)
			}
		}
	}

	waitFor("READY")

	if err := sess.SendSignal(pty.SignalTERM); err != nil {
		t.Fatalf("SendSignal(SIGTERM): %v", err)
	}
	waitFor("GOT_TERM")

	if !proc.IsProcessAlive(sess.PID()) {
		t.Fatalf("expected process %d to remain alive after trapped SIGTERM", sess.PID())
	}

	// Sending SIGHUP after SIGTERM proves TreeGuard stayed open and usable.
	if err := sess.SendSignal(pty.SignalHUP); err != nil {
		t.Fatalf("SendSignal(SIGHUP): %v", err)
	}
	waitFor("GOT_HUP")

	if !proc.IsProcessAlive(sess.PID()) {
		t.Fatalf("expected process %d to remain alive after trapped SIGHUP", sess.PID())
	}

	// SIGKILL retains hard process-tree termination semantics.
	if err := sess.SendSignal(pty.SignalKILL); err != nil {
		t.Fatalf("SendSignal(SIGKILL): %v", err)
	}
	_ = sess.Wait()
	<-readDone
}
