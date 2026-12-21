package proc_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
)

func startSleepProcess(t *testing.T, guard proc.TreeGuard) (*exec.Cmd, chan struct{}) {
	t.Helper()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-Command", "Start-Sleep -Seconds 30")
	} else {
		cmd = exec.Command("sh", "-c", "sleep 30")
	}
	if guard != nil {
		guard.ConfigureCmd(cmd)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child process: %v", err)
	}
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_ = cmd.Wait()
	}()
	return cmd, waitDone
}

// TestTreeGuardDuplicateAttachSafety verifies that attaching the same running
// PID more than once is idempotent and never terminates a live process.
func TestTreeGuardDuplicateAttachSafety(t *testing.T) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard: %v", err)
	}
	defer func() {
		_ = guard.Close()
	}()

	cmd, waitDone := startSleepProcess(t, guard)
	pid := cmd.Process.Pid

	if err := guard.Attach(pid); err != nil {
		t.Fatalf("first Attach(%d): %v", pid, err)
	}
	if err := guard.Attach(pid); err != nil {
		t.Fatalf("duplicate Attach(%d): %v", pid, err)
	}
	if !proc.IsProcessAlive(pid) {
		t.Fatalf("process %d died unexpectedly after duplicate Attach", pid)
	}
	if assigned := guard.AssignedPIDs(); len(assigned) != 1 {
		t.Fatalf("expected 1 assigned pid/pgid, got %v", assigned)
	}

	if err := guard.Close(); err != nil {
		t.Fatalf("guard.Close: %v", err)
	}
	if guard.IsOpen() {
		t.Fatal("expected guard.IsOpen() == false after Close")
	}
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("process %d did not exit after guard.Close", pid)
	}
	if proc.IsProcessAlive(pid) {
		t.Fatalf("process %d still alive after guard.Close", pid)
	}
}

// TestTreeGuardCloseWithoutKillPreservesLiveProcess verifies that releasing
// a duplicate or superseded Windows Job Object (or POSIX guard) via
// CloseWithoutKill clears LimitFlags first and never terminates live processes.
func TestTreeGuardCloseWithoutKillPreservesLiveProcess(t *testing.T) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard: %v", err)
	}

	cmd, waitDone := startSleepProcess(t, guard)
	pid := cmd.Process.Pid
	defer func() {
		_ = cmd.Process.Kill()
		<-waitDone
	}()

	if err := guard.Attach(pid); err != nil {
		t.Fatalf("Attach(%d): %v", pid, err)
	}
	if err := guard.CloseWithoutKill(); err != nil {
		t.Fatalf("CloseWithoutKill: %v", err)
	}
	// Idempotent second call must succeed cleanly.
	if err := guard.CloseWithoutKill(); err != nil {
		t.Fatalf("second CloseWithoutKill: %v", err)
	}
	if guard.IsOpen() {
		t.Fatal("expected guard to report closed after CloseWithoutKill")
	}
	// Ensure waitDone did not fire (process stayed alive).
	select {
	case <-waitDone:
		t.Fatalf("process %d exited unexpectedly after CloseWithoutKill", pid)
	default:
	}
	if !proc.IsProcessAlive(pid) {
		t.Fatalf("process %d died after CloseWithoutKill", pid)
	}
}

// TestTreeGuardTerminateStagedCleanup verifies that Terminate stops a live
// process tree and releases OS handles idempotently.
func TestTreeGuardTerminateStagedCleanup(t *testing.T) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard: %v", err)
	}
	defer func() {
		_ = guard.Close()
	}()

	cmd, waitDone := startSleepProcess(t, guard)
	pid := cmd.Process.Pid
	if err := guard.Attach(pid); err != nil {
		t.Fatalf("Attach(%d): %v", pid, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sig, err := guard.Terminate(ctx, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("Terminate: %v", err)
	}
	if sig == proc.StopSignalNone {
		t.Fatalf("expected non-empty StopSignal for live process, got %q", sig)
	}
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("process %d did not exit after Terminate", pid)
	}
	if proc.IsProcessAlive(pid) {
		t.Fatalf("process %d still alive after Terminate", pid)
	}
}

// TestTreeGuardRejectsProtectedPIDs verifies host PID and <=1 PIDs are refused.
func TestTreeGuardRejectsProtectedPIDs(t *testing.T) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard: %v", err)
	}
	defer func() {
		_ = guard.Close()
	}()

	for _, badPID := range []int{-1, 0, 1, os.Getpid()} {
		if err := guard.Attach(badPID); !errors.Is(err, proc.ErrInvalidPID) {
			t.Fatalf("Attach(%d) error = %v, want ErrInvalidPID", badPID, err)
		}
	}
}

// TestTreeGuardAttachExitedProcessReturnsErrProcessExited verifies that
// attaching a child process that has already exited reports ErrProcessExited
// cleanly rather than failing with an opaque OS error.
func TestTreeGuardAttachExitedProcessReturnsErrProcessExited(t *testing.T) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard: %v", err)
	}
	defer func() {
		_ = guard.Close()
	}()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd.exe", "/c", "exit", "0")
	} else {
		cmd = exec.Command("true")
	}
	guard.ConfigureCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fast child: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait fast child: %v", err)
	}

	if err := guard.Attach(pid); !errors.Is(err, proc.ErrProcessExited) {
		t.Fatalf("Attach(%d) on exited child = %v, want ErrProcessExited", pid, err)
	}
}
