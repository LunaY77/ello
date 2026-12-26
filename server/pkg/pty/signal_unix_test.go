//go:build !windows

package pty_test

import (
	"bytes"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/pty"
)

const ptySignalHelperEnv = "GO_WANT_PTY_SIGNAL_HELPER"

// TestPTYSendSignalHelperProcess acts as a deterministic Go subprocess for
// TestPTYSendSignalTERMAndHUPDoNotForceKillOrDestroyGuard. Installing explicit
// signal.Notify handlers overrides any inherited SIG_IGN disposition (such as
// SIGHUP ignored by background runners/daemons), unlike non-interactive /bin/sh
// trap builtins which POSIX forbids from overriding SIG_IGN.
func TestPTYSendSignalHelperProcess(t *testing.T) {
	if os.Getenv(ptySignalHelperEnv) != "1" {
		return
	}
	sigCh := make(chan os.Signal, 8)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGHUP)
	fmt.Println("READY")
	for sig := range sigCh {
		switch sig {
		case syscall.SIGTERM:
			fmt.Println("GOT_TERM")
		case syscall.SIGHUP:
			fmt.Println("GOT_HUP")
		}
	}
}

// TestPTYSendSignalTERMAndHUPDoNotForceKillOrDestroyGuard verifies that
// SendSignal(SIGTERM/SIGHUP) delivers the exact POSIX signal to the process
// group without escalating to SIGKILL or destroying the underlying TreeGuard.
func TestPTYSendSignalTERMAndHUPDoNotForceKillOrDestroyGuard(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv(ptySignalHelperEnv, "1")

	sess, err := pty.Start(80, 24, exe, "-test.run=^TestPTYSendSignalHelperProcess$")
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
