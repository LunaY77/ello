//go:build windows

package workspacert_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func createNTFSJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %s -> %s failed: %v (%s)", linkPath, targetPath, err, string(out))
	}
}

// TestWindowsNTFSJunctionGuardsAcrossServices verifies path sandbox guards against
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

	// RenamePathAt must reject dangling/escaping junction sources and overwrite=true onto a junction destination.
	if _, err := fileSvc.RenamePathAt(ctx, root, workspacert.RenamePathInput{
		SrcPath: "junc_dangling",
		DstPath: "renamed_dangling",
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("RenamePathAt(junc_dangling -> renamed_dangling) expected HardBlockedL3, got %v", err)
	}
	if _, err := fileSvc.RenamePathAt(ctx, root, workspacert.RenamePathInput{
		SrcPath: "junc_escape",
		DstPath: "renamed_escape",
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("RenamePathAt(junc_escape -> renamed_escape) expected HardBlockedL3, got %v", err)
	}
	if _, err := fileSvc.RenamePathAt(ctx, root, workspacert.RenamePathInput{
		SrcPath:   "safe.txt",
		DstPath:   "junc_escape",
		Overwrite: true,
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("RenamePathAt(safe.txt -> junc_escape, overwrite=true) expected HardBlockedL3, got %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "safe.txt")); err != nil || string(raw) != "SAFE_NEEDLE" {
		t.Fatalf("safe.txt damaged after blocked rename onto junction: (%q, %v)", string(raw), err)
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

func toWindowsShortPath(t *testing.T, p string) string {
	t.Helper()
	src, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatalf("UTF16PtrFromString(%q): %v", p, err)
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(src, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatalf("GetShortPathName(%q): %v", p, err)
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetShortPathName(src, &buf[0], uint32(len(buf)))
		if err != nil {
			t.Fatalf("GetShortPathName retry(%q): %v", p, err)
		}
	}
	return windows.UTF16ToString(buf[:n])
}

// TestWindowsWorkbenchShortPath83AndJunctionGuard verifies P0-1: Windows 8.3
// short paths (e.g. RUNNER~1 / LONGWO~1) are accepted for confined worktree
// files and properly return ValidationError (not 403) for chat-scratch HTML,
// while escaping NTFS junctions accessed via short paths remain fail-closed.
func TestWindowsWorkbenchShortPath83AndJunctionGuard(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	wtRoot := filepath.Join(base, "Long Worktree Directory Name")
	elloHome := filepath.Join(base, "Long Ello Home Directory")
	outside := filepath.Join(base, "Outside Secret Directory")
	for _, dir := range []string{wtRoot, elloHome, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtRoot, "note.txt"), []byte("hello short path\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtRoot, "preview.html"), []byte("<h1>ok</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	createNTFSJunction(t, filepath.Join(wtRoot, "junc_escape"), outside)

	db := openTestDB(t)
	_, wtID, botID, sessID := seedWorktreeAndSession(t, db, wtRoot)
	scratchDir := safefs.ScratchDirFor(elloHome, sessID)
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scratchHTML := filepath.Join(scratchDir, "card.html")
	if err := os.WriteFile(scratchHTML, []byte("<p>scratch</p>"), 0o644); err != nil {
		t.Fatal(err)
	}

	wbSvc := workspacert.NewWorkbenchService(workspacert.WorkbenchServiceConfig{
		DB:       db,
		ElloHome: elloHome,
	})
	caller := workspacert.WorkbenchCallerScope{
		RunID:      "run_short_83",
		SessionID:  sessID,
		BotID:      botID,
		WorktreeID: wtID,
	}

	shortWT := toWindowsShortPath(t, wtRoot)
	shortScratch := toWindowsShortPath(t, scratchDir)

	// FileOpen via 8.3 short worktree path must succeed and normalize display path.
	fRes, err := wbSvc.FileOpen(ctx, caller, workspacert.SpaceFileOpenRequest{
		Path: filepath.Join(shortWT, "note.txt"),
	})
	if err != nil || fRes.TabKind != "file" || fRes.FilePath == nil || *fRes.FilePath != "note.txt" {
		t.Fatalf("FileOpen(shortWT/note.txt): (%+v, %v)", fRes, err)
	}

	// BrowserOpen via 8.3 short worktree HTML path must succeed.
	bRes, err := wbSvc.BrowserOpen(ctx, caller, workspacert.SpaceBrowserOpenRequest{
		URL: filepath.Join(shortWT, "preview.html"),
	})
	if err != nil || !strings.HasPrefix(bRes.URL, "file://") {
		t.Fatalf("BrowserOpen(shortWT/preview.html): (%+v, %v)", bRes, err)
	}

	// BrowserOpen via 8.3 short chat-scratch path must hit ValidationError (422), NOT 403.
	if _, err := wbSvc.BrowserOpen(ctx, caller, workspacert.SpaceBrowserOpenRequest{
		URL: filepath.Join(shortScratch, "card.html"),
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("BrowserOpen(shortScratch/card.html) expected ValidationError, got %v", err)
	}

	// Missing file inside 8.3 short worktree path must return ResourceNotFound (404), NOT 403.
	if _, err := wbSvc.FileOpen(ctx, caller, workspacert.SpaceFileOpenRequest{
		Path: filepath.Join(shortWT, "does_not_exist.txt"),
	}); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("FileOpen(shortWT/does_not_exist.txt) expected ResourceNotFound, got %v", err)
	}

	// Escaping NTFS junction accessed through 8.3 short path must still be blocked with 403.
	if _, err := wbSvc.FileOpen(ctx, caller, workspacert.SpaceFileOpenRequest{
		Path: filepath.Join(shortWT, "junc_escape", "secret.txt"),
	}); !errors.Is(err, errno.WorkbenchPathForbidden) {
		t.Fatalf("FileOpen(shortWT/junc_escape/secret.txt) expected WorkbenchPathForbidden, got %v", err)
	}
}
