//go:build windows

package workspacert_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/workspacert"
)

func createNTFSJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %s -> %s failed: %v (%s)", linkPath, targetPath, err, string(out))
	}
}

// TestWindowsNTFSJunctionGuardsAcrossServices verifies SEC-001/SEC-002 against
// real Windows NTFS Directory Junctions (escaping, chained, and dangling) across
// FileService, SearchService, CodeCommentService, ValidateTerminalCwd, and WorkbenchService.
func TestWindowsNTFSJunctionGuardsAcrossServices(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("TOP_SECRET_NEEDLE"), 0o644); err != nil {
		t.Fatal(err)
	}
	secretHTML := filepath.Join(outside, "evil.html")
	if err := os.WriteFile(secretHTML, []byte("<html>evil</html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "safe.txt"), []byte("SAFE_NEEDLE"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Direct escaping NTFS junction: root/junc_escape -> outside
	juncEscape := filepath.Join(root, "junc_escape")
	createNTFSJunction(t, juncEscape, outside)

	// 2. Chained NTFS junction: root/junc_chain -> root/junc_escape -> outside
	juncChain := filepath.Join(root, "junc_chain")
	createNTFSJunction(t, juncChain, juncEscape)

	// 3. Dangling NTFS junction: target removed after junction creation
	tempTarget := t.TempDir()
	juncDangling := filepath.Join(root, "junc_dangling")
	createNTFSJunction(t, juncDangling, tempTarget)
	if err := os.RemoveAll(tempTarget); err != nil {
		t.Fatalf("remove dangling target: %v", err)
	}

	fileSvc := workspacert.NewFileService(nil, workspacert.FileServiceConfig{})

	// Tree must exclude escaping, chained, and dangling junctions.
	tree, err := fileSvc.GetTreeAt(ctx, root, workspacert.GetTreeInput{Depth: 2, IncludeIgnored: true})
	if err != nil {
		t.Fatalf("GetTreeAt: %v", err)
	}
	for _, n := range tree.Entries {
		if n.Name == "junc_escape" || n.Name == "junc_chain" || n.Name == "junc_dangling" {
			t.Fatalf("junction %q leaked into tree response", n.Name)
		}
	}

	// FileService read/write/create must fail-closed on all three junctions.
	for _, rel := range []string{"junc_escape/secret.txt", "junc_chain/secret.txt", "junc_dangling/new.txt"} {
		if _, err := fileSvc.ReadFileAt(ctx, root, workspacert.ReadFileInput{Path: rel}); err == nil {
			t.Errorf("ReadFileAt(%q) unexpectedly bypassed NTFS junction guard", rel)
		}
		if _, err := fileSvc.WriteFileAt(ctx, root, workspacert.WriteFileInput{Path: rel, Content: "pwn"}); err == nil {
			t.Errorf("WriteFileAt(%q) unexpectedly bypassed NTFS junction guard", rel)
		}
		if _, err := fileSvc.CreateFileAt(ctx, root, workspacert.CreateFileInput{Path: rel, Content: "pwn"}); err == nil {
			t.Errorf("CreateFileAt(%q) unexpectedly bypassed NTFS junction guard", rel)
		}
	}

	// SearchService (both rg and Go fallback) must never return secret from outside.
	for _, disableRG := range []bool{false, true} {
		searchSvc := workspacert.NewSearchService(nil, workspacert.SearchServiceConfig{DisableRG: disableRG})
		res, err := searchSvc.SearchAt(ctx, root, workspacert.SearchInput{
			Mode:  workspacert.SearchModeContents,
			Query: "TOP_SECRET_NEEDLE",
		})
		if err != nil {
			t.Fatalf("SearchAt(disableRG=%v): %v", disableRG, err)
		}
		if len(res.Items) != 0 {
			t.Fatalf("SearchAt leaked outside junction content (disableRG=%v): %+v", disableRG, res.Items)
		}
	}

	// ValidateTerminalCwd must reject escaping, chained, and dangling junctions.
	for _, cwd := range []string{"junc_escape", "junc_chain", "junc_dangling"} {
		if _, err := workspacert.ValidateTerminalCwd(root, cwd); err == nil {
			t.Errorf("ValidateTerminalCwd(%q) unexpectedly allowed NTFS junction escape", cwd)
		}
	}

	// Workbench FileOpen / BrowserOpen must reject escaping junctions.
	db := openTestDB(t)
	_, wtID, botID, sessID := seedWorktreeAndSession(t, db, root)
	wbSvc := workspacert.NewWorkbenchService(workspacert.WorkbenchServiceConfig{
		DB:       db,
		ElloHome: t.TempDir(),
	})
	caller := workspacert.WorkbenchCallerScope{RunID: "run_1", SessionID: sessID, BotID: botID, WorktreeID: wtID}
	if _, err := wbSvc.FileOpen(ctx, caller, workspacert.SpaceFileOpenRequest{Path: "junc_escape/secret.txt"}); err == nil {
		t.Fatal("Workbench FileOpen unexpectedly allowed escaping junction")
	}
	if _, err := wbSvc.BrowserOpen(ctx, caller, workspacert.SpaceBrowserOpenRequest{URL: "junc_escape/evil.html"}); err == nil {
		t.Fatal("Workbench BrowserOpen unexpectedly allowed escaping junction")
	}

	// DeletePathAt on a junction must unlink ONLY the junction, preserving outside/secret.txt!
	if err := fileSvc.DeletePathAt(ctx, root, workspacert.DeletePathInput{Path: "junc_escape"}); err != nil {
		t.Fatalf("DeletePathAt(junc_escape): %v", err)
	}
	if _, err := os.Lstat(juncEscape); !os.IsNotExist(err) {
		t.Fatalf("expected junc_escape to be removed, stat err=%v", err)
	}
	if raw, err := os.ReadFile(secretFile); err != nil || string(raw) != "TOP_SECRET_NEEDLE" {
		t.Fatalf("deleting NTFS junction damaged external target file: (%q, %v)", string(raw), err)
	}
}
