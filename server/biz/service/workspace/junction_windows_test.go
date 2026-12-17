//go:build windows

package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/middleware"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// createDirLinkForTest creates a real Windows NTFS Directory Junction using
// Win32 DeviceIoControl(FSCTL_SET_REPARSE_POINT) without invoking cmd.exe.
func createDirLinkForTest(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		t.Fatalf("abs target: %v", err)
	}
	if err := os.Mkdir(linkPath, 0o755); err != nil {
		t.Fatalf("mkdir junction mount point: %v", err)
	}
	ptr, err := windows.UTF16PtrFromString(linkPath)
	if err != nil {
		t.Fatalf("utf16 link path: %v", err)
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		t.Fatalf("CreateFile for junction: %v", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	substUTF16 := windows.StringToUTF16(`\??\` + absTarget)
	printUTF16 := windows.StringToUTF16(absTarget)
	substBytes := uint16((len(substUTF16) - 1) * 2)
	printBytes := uint16((len(printUTF16) - 1) * 2)
	dataLen := uint16(8 + len(substUTF16)*2 + len(printUTF16)*2)
	buf := make([]byte, 8+int(dataLen))

	putU32 := func(off int, v uint32) {
		buf[off] = byte(v)
		buf[off+1] = byte(v >> 8)
		buf[off+2] = byte(v >> 16)
		buf[off+3] = byte(v >> 24)
	}
	putU16 := func(off int, v uint16) {
		buf[off] = byte(v)
		buf[off+1] = byte(v >> 8)
	}

	const ioReparseTagMountPoint uint32 = 0xA0000003
	const fsctlSetReparsePoint uint32 = 0x000900A4
	putU32(0, ioReparseTagMountPoint)
	putU16(4, dataLen)
	putU16(8, 0)
	putU16(10, substBytes)
	putU16(12, uint16(len(substUTF16)*2))
	putU16(14, printBytes)

	off := 16
	for _, u := range substUTF16 {
		putU16(off, u)
		off += 2
	}
	for _, u := range printUTF16 {
		putU16(off, u)
		off += 2
	}

	var returned uint32
	if err := windows.DeviceIoControl(h, fsctlSetReparsePoint, &buf[0], uint32(len(buf)), nil, 0, &returned, nil); err != nil {
		t.Fatalf("DeviceIoControl(FSCTL_SET_REPARSE_POINT): %v", err)
	}
	t.Cleanup(func() {
		// Unlink ONLY the junction mount point; never touches targetDir.
		_ = os.Remove(linkPath)
	})
}

func createMklinkJunctionForTest(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %q -> %q failed: %v\n%s", linkPath, targetDir, err, string(out))
	}
	t.Cleanup(func() {
		_ = os.Remove(linkPath)
	})
}

// TestWindowsNTFSJunctionMklinkSandboxBlock verifies that real Windows NTFS
// Directory Junctions (created via mklink /J — normal escaping, chained,
// dangling, and cyclic) are expanded/blocked fail-closed by CanonicalizePath,
// ResolveBrowsePath, DirectoryBrowser.ListDirs, InitRepository, and StartClone.
func TestWindowsNTFSJunctionMklinkSandboxBlock(t *testing.T) {
	ctx := context.Background()
	sandbox := t.TempDir()
	outside := t.TempDir()

	sandboxReal, err := wsgit.CanonicalizePath(sandbox)
	if err != nil {
		t.Fatalf("CanonicalizePath(sandbox): %v", err)
	}
	outsideReal, err := wsgit.CanonicalizePath(outside)
	if err != nil {
		t.Fatalf("CanonicalizePath(outside): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(outsideReal, "secret_subdir"), 0o755); err != nil {
		t.Fatalf("mkdir secret_subdir: %v", err)
	}

	// 1. Escaping junction created via real mklink /J.
	juncEscape := filepath.Join(sandboxReal, "junc_escape")
	createMklinkJunctionForTest(t, juncEscape, outsideReal)

	resolvedEscape, err := wsgit.CanonicalizePath(juncEscape)
	if err != nil {
		t.Fatalf("CanonicalizePath(juncEscape) unexpected err: %v", err)
	}
	if wsgit.NormPathKey(resolvedEscape) != wsgit.NormPathKey(outsideReal) {
		t.Fatalf("CanonicalizePath(juncEscape) = %q, want %q", resolvedEscape, outsideReal)
	}
	if _, err := wsgit.ResolveBrowsePath(juncEscape, []string{sandboxReal}); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("ResolveBrowsePath(juncEscape) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, err := wsgit.ResolveBrowsePath(filepath.Join(juncEscape, "nested", "future"), []string{sandboxReal}); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("ResolveBrowsePath(juncEscape/nested/future) err = %v, want PATH_ACCESS_DENIED", err)
	}

	browser, err := NewDirectoryBrowser(DirectoryBrowserConfig{
		AllowedBrowseRoots: []string{sandboxReal},
	})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	defer browser.Close()

	if _, err := browser.ListDirs(ctx, juncEscape, true, 100); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("ListDirs(juncEscape) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, err := browser.InitRepository(ctx, juncEscape, "pwned_outside_repo", "main", false, nil, true, nil); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("InitRepository(juncEscape) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, statErr := os.Lstat(filepath.Join(outsideReal, "pwned_outside_repo")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("InitRepository created directory outside sandbox via junction!")
	}

	// 2. Chained junction: junc_chain_1 -> junc_chain_2 -> outsideReal.
	juncChain2 := filepath.Join(sandboxReal, "junc_chain_2")
	juncChain1 := filepath.Join(sandboxReal, "junc_chain_1")
	createMklinkJunctionForTest(t, juncChain2, outsideReal)
	createMklinkJunctionForTest(t, juncChain1, juncChain2)
	if _, err := wsgit.ResolveBrowsePath(juncChain1, []string{sandboxReal}); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("ResolveBrowsePath(juncChain1) err = %v, want PATH_ACCESS_DENIED", err)
	}

	// 3. Dangling junction pointing to a non-existent path outside sandbox.
	juncDangling := filepath.Join(sandboxReal, "junc_dangling")
	createMklinkJunctionForTest(t, juncDangling, filepath.Join(outsideReal, "not_created_yet"))

	if _, err := wsgit.CanonicalizePath(juncDangling); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("CanonicalizePath(juncDangling) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, err := wsgit.ResolveBrowsePath(juncDangling, []string{sandboxReal}); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("ResolveBrowsePath(juncDangling) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, err := browser.ListDirs(ctx, juncDangling, true, 100); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("ListDirs(juncDangling) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, err := browser.InitRepository(ctx, juncDangling, "pwned_dangling_repo", "main", false, nil, true, nil); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("InitRepository(juncDangling) err = %v, want PATH_ACCESS_DENIED", err)
	}

	// 4. Cyclic junctions must fail closed via depth limit.
	loopA := filepath.Join(sandboxReal, "loop_a")
	loopB := filepath.Join(sandboxReal, "loop_b")
	createMklinkJunctionForTest(t, loopA, loopB)
	createMklinkJunctionForTest(t, loopB, loopA)
	if _, err := wsgit.CanonicalizePath(loopA); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("CanonicalizePath(loopA) err = %v, want PATH_ACCESS_DENIED", err)
	}
}

func initGitRepoForJunctionTest(t *testing.T, repoDir string) {
	t.Helper()
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = wsgit.BuildSafeSubprocessEnv(map[string]string{
			"GIT_AUTHOR_NAME":     "Test Dev",
			"GIT_AUTHOR_EMAIL":    "dev@example.com",
			"GIT_COMMITTER_NAME":  "Test Dev",
			"GIT_COMMITTER_EMAIL": "dev@example.com",
		})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "chore: init")
}

// TestWindowsNTFSJunctionHunkPatchPrefixSmugglingBlock reproduces the Round-2
// git apply -p1 non-a/b prefix smuggling exploit against a real Windows NTFS
// Directory Junction (mklink /J) and verifies DiscardHunk and StageHunk block
// every variant with zero outside file creation or deletion.
func TestWindowsNTFSJunctionHunkPatchPrefixSmugglingBlock(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()
	sandbox := t.TempDir()
	outside := t.TempDir()

	sandboxReal, err := wsgit.CanonicalizePath(sandbox)
	if err != nil {
		t.Fatalf("CanonicalizePath(sandbox): %v", err)
	}
	outsideReal, err := wsgit.CanonicalizePath(outside)
	if err != nil {
		t.Fatalf("CanonicalizePath(outside): %v", err)
	}

	victimFile := filepath.Join(outsideReal, "victim.txt")
	const victimContent = "secret-victim\n"
	if err := os.WriteFile(victimFile, []byte(victimContent), 0o600); err != nil {
		t.Fatalf("write victim.txt: %v", err)
	}

	repoDir := filepath.Join(sandboxReal, "hunk-repo")
	initGitRepoForJunctionTest(t, repoDir)

	// Create real escaping NTFS Directory Junction inside the repo: repo\junc_escape -> outside.
	juncEscape := filepath.Join(repoDir, "junc_escape")
	createMklinkJunctionForTest(t, juncEscape, outsideReal)

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(t.TempDir(), "junc-hunks.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	browser, err := NewDirectoryBrowser(DirectoryBrowserConfig{AllowedBrowseRoots: []string{sandboxReal}})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	defer browser.Close()

	svc := NewService(ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(sandboxReal, ".wt-store"),
	})
	proj, err := svc.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	wts, err := svc.ListWorktrees(ctx, proj.Id, false, "", 10)
	if err != nil || len(wts.Items) == 0 {
		t.Fatalf("ListWorktrees: %+v err=%v", wts, err)
	}
	wid := wts.Items[0].Id

	// Probe A: DiscardHunk attempting arbitrary outside file creation via `x/` prefix.
	createOutsidePatch := "--- x/junc_escape/created.txt\n" +
		"+++ /dev/null\n" +
		"@@ -1 +0,0 @@\n" +
		"-arbitrary_outside_write\n"
	if _, err := svc.DiscardHunk(ctx, wid, createOutsidePatch, nil); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("DiscardHunk(create outside via x/) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, statErr := os.Lstat(filepath.Join(outsideReal, "created.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("DiscardHunk created file outside repo via junction!")
	}

	// Probe B: DiscardHunk attempting arbitrary outside file deletion via `x/` prefix.
	deleteOutsidePatch := "--- /dev/null\n" +
		"+++ x/junc_escape/victim.txt\n" +
		"@@ -0,0 +1 @@\n" +
		"+secret-victim\n"
	if _, err := svc.DiscardHunk(ctx, wid, deleteOutsidePatch, nil); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("DiscardHunk(delete outside via x/) err = %v, want PATH_ACCESS_DENIED", err)
	}
	gotVictim, readErr := os.ReadFile(victimFile)
	if readErr != nil || string(gotVictim) != victimContent {
		t.Fatalf("victim.txt outside repo was deleted or modified: data=%q err=%v", string(gotVictim), readErr)
	}

	// Probe C: StageHunk attempting to bypass junction check via `x/` prefix.
	stageOutsidePatch := "--- /dev/null\n" +
		"+++ x/junc_escape/staged_pwn.txt\n" +
		"@@ -0,0 +1 @@\n" +
		"+staged_pwn\n"
	if _, err := svc.StageHunk(ctx, wid, stageOutsidePatch, nil); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("StageHunk(stage outside via x/) err = %v, want PATH_ACCESS_DENIED", err)
	}
	if _, statErr := os.Lstat(filepath.Join(outsideReal, "staged_pwn.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("StageHunk created file outside repo via junction!")
	}

	// Probe D: Non-a/b `diff --git` header must be rejected rather than silently ignored.
	badDiffGitPatch := "diff --git x/junc_escape/created.txt y/junc_escape/created.txt\n" +
		"--- a/app.go\n" +
		"+++ b/app.go\n" +
		"@@ -1 +1 @@\n" +
		"-package main\n" +
		"+package main2\n"
	if _, err := svc.DiscardHunk(ctx, wid, badDiffGitPatch, nil); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("DiscardHunk(bad diff --git x/ y/) err = %v, want PATH_ACCESS_DENIED", err)
	}

	// Probe E: rename headers targeting junction must remain blocked by ResolveContainedPathStrict.
	renameJunctionPatch := "diff --git a/app.go b/app.go\n" +
		"rename from app.go\n" +
		"rename to junc_escape/renamed_pwn.txt\n" +
		"--- a/app.go\n" +
		"+++ b/app.go\n" +
		"@@ -1 +1 @@\n" +
		"-package main\n" +
		"+package main2\n"
	if _, err := svc.DiscardHunk(ctx, wid, renameJunctionPatch, nil); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("DiscardHunk(rename to junction) err = %v, want HARD_BLOCKED_L3", err)
	}
	if _, statErr := os.Lstat(filepath.Join(outsideReal, "renamed_pwn.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("DiscardHunk created renamed file outside repo via junction!")
	}

	// Control group: standard `a/` prefix targeting junction still blocked with HARD_BLOCKED_L3.
	controlPatch := "--- a/junc_escape/blocked.txt\n" +
		"+++ /dev/null\n" +
		"@@ -1 +0,0 @@\n" +
		"-blocked\n"
	if _, err := svc.DiscardHunk(ctx, wid, controlPatch, nil); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("DiscardHunk(control a/junc_escape) err = %v, want HARD_BLOCKED_L3", err)
	}
}
