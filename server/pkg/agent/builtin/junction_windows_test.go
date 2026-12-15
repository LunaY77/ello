//go:build windows

package builtin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
