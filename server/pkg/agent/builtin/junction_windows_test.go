//go:build windows

package builtin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

func TestWindowsNTFSJunctionAndDanglingJunctionBlocked(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	junctionPath := filepath.Join(workspace, "junc_escape")
	cmd := exec.Command("cmd.exe", "/C", "mklink", "/J", junctionPath, outside)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J failed: %v (%s)", err, out)
	}

	readT := NewReadTool(workspace, tool.NewFileState())
	writeT := NewWriteTool(workspace, tool.NewFileState())
	globT := NewGlobTool(workspace)
	grepT := NewPureGoGrepTool(workspace)

	// 1. Live NTFS Junction escape must be rejected across read/write/glob/grep.
	if _, err := readT.Execute(context.Background(), json.RawMessage(`{"file_path":"junc_escape/secret.txt"}`)); err == nil {
		t.Fatal("read must reject path traversing Windows NTFS Junction")
	}
	if _, err := writeT.Execute(context.Background(), json.RawMessage(`{"file_path":"junc_escape/pwned.txt","content":"x"}`)); err == nil {
		t.Fatal("write must reject path traversing Windows NTFS Junction")
	}
	gRes, err := globT.Execute(context.Background(), json.RawMessage(`{"pattern":"**/*.txt"}`))
	if err != nil {
		t.Fatalf("glob failed: %v", err)
	}
	if gRes.Content != "No files found" {
		t.Fatalf("glob must not traverse NTFS Junction, got: %s", gRes.Content)
	}
	grRes, err := grepT.Execute(context.Background(), json.RawMessage(`{"pattern":"top-secret"}`))
	if err != nil {
		t.Fatalf("grep failed: %v", err)
	}
	if grRes.Content != "No matches found" {
		t.Fatalf("grep must not traverse NTFS Junction, got: %s", grRes.Content)
	}

	// 2. Dangling NTFS Junction (target deleted) must still fail closed.
	if err := os.RemoveAll(outside); err != nil {
		t.Fatalf("remove outside dir: %v", err)
	}
	if _, err := readT.Execute(context.Background(), json.RawMessage(`{"file_path":"junc_escape/secret.txt"}`)); err == nil {
		t.Fatal("read must fail closed on dangling Windows NTFS Junction")
	}
	if _, err := writeT.Execute(context.Background(), json.RawMessage(`{"file_path":"junc_escape/new.txt","content":"x"}`)); err == nil {
		t.Fatal("write must fail closed on dangling Windows NTFS Junction")
	}
}

func TestWindowsNativeShellReapsGrandchildViaJobObject(t *testing.T) {
	t.Parallel()
	shells := NewShellManager()
	defer func() { _ = shells.Close(context.Background()) }()

	// Spawn a grandchild PowerShell process inside the background shell, print
	// its PID immediately, and wait so the parent stays alive until Cancel.
	psCmd := `$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 60' -PassThru -WindowStyle Hidden; Write-Output ("GC_PID=" + $p.Id); Start-Sleep -Seconds 60`
	taskID, err := shells.Start(context.Background(), t.TempDir(), psCmd)
	if err != nil {
		t.Fatalf("ShellManager.Start failed: %v", err)
	}

	var gcPID int
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		out, _, rErr := shells.ReadNew(context.Background(), taskID, nil, false, 5*time.Second)
		if rErr != nil {
			t.Fatalf("ReadNew failed: %v", rErr)
		}
		for _, line := range strings.Split(out, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "GC_PID=") {
				gcPID, _ = strconv.Atoi(strings.TrimPrefix(trimmed, "GC_PID="))
				break
			}
		}
		if gcPID > 0 {
			break
		}
	}
	if gcPID <= 0 {
		t.Fatal("failed to observe grandchild PID from Windows native shell")
	}
	if !isWindowsProcessAlive(gcPID) {
		t.Fatalf("expected grandchild PID %d alive before Cancel", gcPID)
	}

	if err := shells.Cancel(context.Background(), taskID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}

	// Wait on the OS process handle directly (zero polling sleep).
	waitWindowsProcessExit(t, gcPID, 5*time.Second)
	if isWindowsProcessAlive(gcPID) {
		t.Fatalf("grandchild PID %d survived Windows Job Object TreeGuard termination", gcPID)
	}
}

func isWindowsProcessAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func waitWindowsProcessExit(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(h) }()
	_, _ = windows.WaitForSingleObject(h, uint32(timeout.Milliseconds()))
}
