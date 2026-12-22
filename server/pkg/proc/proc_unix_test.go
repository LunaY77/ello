//go:build !windows

package proc_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/LunaY77/ello/server/pkg/proc"
)

// TestUnixPGIDGuardRejectsCallerProcessGroup verifies that Attach refuses to
// record the caller's own process group (e.g. when ConfigureCmd was omitted)
// so Close can never terminate ello-server itself.
func TestUnixPGIDGuardRejectsCallerProcessGroup(t *testing.T) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		t.Fatalf("NewTreeGuard: %v", err)
	}
	defer func() {
		_ = guard.Close()
	}()

	if err := guard.Attach(os.Getpid()); err == nil {
		t.Fatal("expected Attach(os.Getpid()) to fail due to self-PGID guard")
	}

	// Start a child without ConfigureCmd so it inherits the caller's PGID.
	cmd := exec.Command("sh", "-c", "sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start unconfigured child: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	if err := guard.Attach(cmd.Process.Pid); err == nil {
		t.Fatalf("expected Attach(%d) to fail when child shares caller PGID", cmd.Process.Pid)
	}
}
