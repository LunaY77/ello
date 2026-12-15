package proc_test

import (
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
)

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

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-Command", "Start-Sleep -Seconds 30")
	} else {
		cmd = exec.Command("sh", "-c", "sleep 30")
	}
	guard.ConfigureCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child process: %v", err)
	}
	pid := cmd.Process.Pid
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_ = cmd.Wait()
	}()

	if err := guard.Attach(pid); err != nil {
		t.Fatalf("first Attach(%d): %v", pid, err)
	}
	if err := guard.Attach(pid); err != nil {
		t.Fatalf("duplicate Attach(%d): %v", pid, err)
	}
	if !proc.IsProcessAlive(pid) {
		t.Fatalf("process %d died unexpectedly after duplicate Attach", pid)
	}

	if err := guard.Close(); err != nil {
		t.Fatalf("guard.Close: %v", err)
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
