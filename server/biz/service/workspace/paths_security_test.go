package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// TestPathSandboxAndExtendedPrefix validates path sandbox guardrails:
// extended Windows prefixes, drive-relative / root-relative paths, NUL bytes,
// traversal, and os.Root containment.
func TestPathSandboxAndExtendedPrefix(t *testing.T) {
	root := t.TempDir()
	rootReal, err := git.CanonicalizePath(root)
	if err != nil {
		t.Fatalf("CanonicalizePath: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootReal, "hello.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}

	if got := git.StripWindowsExtendedPrefix(`\\?\C:\Users\demo`); got != `C:\Users\demo` {
		t.Fatalf("StripWindowsExtendedPrefix(\\?\\) = %q", got)
	}
	if got := git.StripWindowsExtendedPrefix(`\\?\UNC\server\share\dir`); got != `\\server\share\dir` {
		t.Fatalf("StripWindowsExtendedPrefix(\\?\\UNC\\) = %q", got)
	}
	if got := git.StripWindowsExtendedPrefix(`\\.\C:\repo`); got != `C:\repo` {
		t.Fatalf("StripWindowsExtendedPrefix(\\.\\) = %q", got)
	}

	// Verify Go 1.25 os.Root sandbox blocks escape while allowing in-root read.
	osRoot, err := git.OpenDirRoot(rootReal)
	if err != nil {
		t.Fatalf("OpenDirRoot: %v", err)
	}
	defer func() { _ = osRoot.Close() }()
	if f, oErr := osRoot.Open("hello.txt"); oErr != nil {
		t.Fatalf("os.Root.Open(hello.txt): %v", oErr)
	} else {
		_ = f.Close()
	}
	if _, oErr := osRoot.Open("../escape.txt"); oErr == nil {
		t.Fatal("expected os.Root.Open(../escape.txt) to fail")
	}

	forbiddenBrowse := []string{
		`\\?\C:\Windows`,
		`\\.\PhysicalDrive0`,
		`\\?\UNC\evil\share`,
		`\\./pipe/foo`,
		`\\?/UNC/127.0.0.1/c$`,
		`\??\C:\Windows`,
		`/??/C:/Windows`,
		`\\127.0.0.1\c$\Windows`,
		`//127.0.0.1/c$/Windows`,
		`C:relative.txt`,
		`C:`,
		filepath.Join(rootReal, "bad\x00name"),
		"relative/not-abs",
	}
	if runtime.GOOS == "windows" {
		forbiddenBrowse = append(forbiddenBrowse, `/root-relative`, `\root-relative`)
	}
	for _, raw := range forbiddenBrowse {
		if _, rErr := git.ResolveBrowsePath(raw, []string{rootReal}); rErr == nil {
			t.Fatalf("ResolveBrowsePath(%q) unexpectedly succeeded", raw)
		}
	}

	forbiddenRel := []string{
		"../outside",
		"sub/../../outside",
		`C:foo`,
		`\\?\C:\foo`,
		"/etc/passwd",
		"file\x00.txt",
	}
	for _, rel := range forbiddenRel {
		if _, cErr := git.ResolveContainedPath(rootReal, rel, "path"); cErr == nil {
			t.Fatalf("ResolveContainedPath(%q) unexpectedly succeeded", rel)
		}
	}
}

// TestNTFSADSReservedNamesAndTrailingDotSpace validates Windows path guards:
// NTFS ADS streams, trailing dots/spaces, and Windows reserved device names.
func TestNTFSADSReservedNamesAndTrailingDotSpace(t *testing.T) {
	root := t.TempDir()
	rootReal, err := git.CanonicalizePath(root)
	if err != nil {
		t.Fatalf("CanonicalizePath: %v", err)
	}

	cases := []struct {
		name string
		rel  string
	}{
		{name: "ntfs_ads_data", rel: "secret.txt::$DATA"},
		{name: "ntfs_ads_stream", rel: "dir/file.txt:hidden"},
		{name: "trailing_dot", rel: "key.pem."},
		{name: "trailing_space", rel: "key.pem "},
		{name: "reserved_con", rel: "CON"},
		{name: "reserved_nul_ext", rel: "sub/nul.txt"},
		{name: "reserved_aux", rel: "AUX.log"},
		{name: "reserved_prn", rel: "prn"},
		{name: "reserved_com1", rel: "COM1.dat"},
		{name: "reserved_lpt9", rel: "LPT9"},
		{name: "reserved_con_space_ext", rel: "CON .txt"},
		{name: "reserved_nul_space_ext", rel: "sub/NUL .log"},
		{name: "reserved_prn_space_ext", rel: "PRN   .md"},
		{name: "reserved_lpt1_space_ext", rel: "LPT1 .md"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, rErr := git.ResolveContainedPath(rootReal, tc.rel, "path"); rErr == nil {
				t.Fatalf("ResolveContainedPath(%q) should have been rejected", tc.rel)
			}
			if _, sErr := git.ResolveContainedPathStrict(rootReal, tc.rel); sErr == nil {
				t.Fatalf("ResolveContainedPathStrict(%q) should have been rejected", tc.rel)
			}
			if _, gErr := git.ValidateGitPathspec(tc.rel, "path"); gErr == nil {
				t.Fatalf("ValidateGitPathspec(%q) should have been rejected", tc.rel)
			}
		})
	}
}

// TestSEC002NTFSJunctionAndSymlinkEscape verifies that DirectoryBrowser,
// DiscoverGitDirs, ResolveContainedPath, and ValidateAndNormalizePatch detect
// and block escaping symlinks / Windows NTFS Directory Junctions via os.Lstat
// + Reparse Point attributes without deleting or following outside targets.
func TestSEC002NTFSJunctionAndSymlinkEscape(t *testing.T) {
	sandbox := t.TempDir()
	outside := t.TempDir()

	// Place a real git marker inside outside so nested repo discovery would
	// pick it up if it ever followed the escaping junction/symlink.
	if err := os.MkdirAll(filepath.Join(outside, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir outside/.git: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("top-secret\n"), 0o600); err != nil {
		t.Fatalf("write outside/secret.txt: %v", err)
	}

	escapeLink := filepath.Join(sandbox, "escape_dir")
	createDirLinkForTest(t, escapeLink, outside)

	isLink, err := safefs.IsSymlinkOrReparsePoint(escapeLink)
	if err != nil || !isLink {
		t.Fatalf("IsSymlinkOrReparsePoint(%q) = (%v, %v), want (true, nil)", escapeLink, isLink, err)
	}

	sandboxReal, _ := git.CanonicalizePath(sandbox)
	// 1. ResolveContainedPath & ResolveContainedPathStrict MUST reject escape.
	if _, cErr := git.ResolveContainedPath(sandboxReal, "escape_dir/secret.txt", "path"); cErr == nil {
		t.Fatal("ResolveContainedPath allowed escape through junction/symlink")
	}
	if _, sErr := git.ResolveContainedPathStrict(sandboxReal, "escape_dir/secret.txt"); !errors.Is(sErr, errno.PolicyBlocked) {
		t.Fatalf("ResolveContainedPathStrict err = %v, want HARD_BLOCKED_L3", sErr)
	}

	// 2. GET /v1/fs/dirs (DirectoryBrowser.ListDirs) MUST filter out escaping link.
	browser, err := NewDirectoryBrowser(DirectoryBrowserConfig{AllowedBrowseRoots: []string{sandboxReal}})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	listing, err := browser.ListDirs(context.Background(), sandboxReal, true, 100)
	if err != nil {
		t.Fatalf("ListDirs: %v", err)
	}
	for _, entry := range listing.Entries {
		if entry.Name == "escape_dir" {
			t.Fatalf("ListDirs leaked escaping junction/symlink entry: %+v", entry)
		}
	}

	// 3. Nested Git repo discovery MUST NOT follow escaping junction/symlink.
	discovered := DiscoverGitDirs(sandboxReal, 8, 200)
	for _, d := range discovered {
		if d.relPath == "escape_dir" {
			t.Fatalf("DiscoverGitDirs escaped via junction/symlink: %+v", d)
		}
	}

	// 4. Hunk patch targeting file inside junction/symlink MUST be blocked with HARD_BLOCKED_L3.
	maliciousPatch := "diff --git a/escape_dir/secret.txt b/escape_dir/secret.txt\n" +
		"--- a/escape_dir/secret.txt\n" +
		"+++ b/escape_dir/secret.txt\n" +
		"@@ -1 +1 @@\n" +
		"-top-secret\n" +
		"+pwned\n"
	if _, pErr := git.ValidateAndNormalizePatch(sandboxReal, maliciousPatch); !errors.Is(pErr, errno.PolicyBlocked) {
		t.Fatalf("ValidateAndNormalizePatch through junction err = %v, want HARD_BLOCKED_L3", pErr)
	}
}

// TestGitInjectionAndCloneURLSecurity verifies zero-injection validation on
// Git refs, pathspecs, clone URLs, file:// single-decode, and hunk patches.
func TestGitInjectionAndCloneURLSecurity(t *testing.T) {
	sandbox := t.TempDir()
	sandboxReal, _ := git.CanonicalizePath(sandbox)

	badRefs := []string{
		"",
		"   ",
		"-c",
		"--upload-pack=evil",
		"-b",
		"main..other",
		"HEAD@{1}",
		"bad branch",
		"refs/heads/",
		"branch.lock",
		"bad\x00ref",
	}
	for _, ref := range badRefs {
		if _, err := git.ValidateGitRefArg(ref, "branch"); err == nil {
			t.Fatalf("ValidateGitRefArg(%q) unexpectedly accepted", ref)
		}
	}

	badPathspecs := []string{
		"",
		"--upload-pack=evil",
		"-A",
		"/abs/path.go",
		"../secret.txt",
		"a/../../b",
		"file\x00.go",
	}
	for _, ps := range badPathspecs {
		if _, err := git.ValidateGitPathspec(ps, "path"); err == nil {
			t.Fatalf("ValidateGitPathspec(%q) unexpectedly accepted", ps)
		}
	}

	badCloneURLs := []string{
		"--upload-pack=touch /tmp/pwn",
		"-u",
		"ext::sh -c id",
		"EXT::sh -c id",
		"fd::0/repo",
		"file://evil.example.com/share/repo.git",
		"file:///%252e%252e/%252e%252e/etc/passwd",
		"file://localhost//127.0.0.1/share/repo",
		"file:////127.0.0.1/share/repo",
		"file://localhost/%5c%5c127.0.0.1/share/repo",
		"ssh://-oProxyCommand=calc/org/repo.git",
		"ssh://git@-oProxyCommand=calc/org/repo.git",
		"ssh://-u@github.com/org/repo.git",
		"git@-oProxyCommand:org/repo.git",
		"-git@github.com:org/repo.git",
		"ftp://example.com/repo.git",
		"https://",
		"https://example.com/repo with spaces.git",
	}
	for _, rawURL := range badCloneURLs {
		if _, _, err := ValidateCloneURL(rawURL, []string{sandboxReal}); err == nil {
			t.Fatalf("ValidateCloneURL(%q) unexpectedly accepted", rawURL)
		}
	}

	// Credential redaction on valid HTTPS clone URL.
	execURL, redactedURL, err := ValidateCloneURL("https://alice:supersecret@github.com/org/repo.git", []string{sandboxReal})
	if err != nil {
		t.Fatalf("ValidateCloneURL valid https: %v", err)
	}
	if execURL != "https://alice:supersecret@github.com/org/repo.git" {
		t.Fatalf("unexpected execURL: %q", execURL)
	}
	if redactedURL != "https://github.com/org/repo.git" {
		t.Fatalf("expected redacted credentials, got %q", redactedURL)
	}

	// Credential redaction when password contains '@' (ClassifyCloneError, buildClassifiedGitErr, RedactURLCredentials).
	_, cloneSummary := ClassifyCloneError("fatal: repository 'https://alice:my@SuperSecret@github.com/org/repo.git/' not found")
	if strings.Contains(cloneSummary, "SuperSecret") || strings.Contains(cloneSummary, "alice") || !strings.Contains(cloneSummary, "https://github.com/org/repo.git/") {
		t.Fatalf("ClassifyCloneError leaked password with '@': %q", cloneSummary)
	}
	gitErr := git.BuildClassifiedGitErr("remote: Invalid credentials for https://bob:p@ss@word@github.com/org/repo.git", []string{"push"}, 128)
	if strings.Contains(gitErr.Detail(), "p@ss") || strings.Contains(gitErr.Detail(), "word") || strings.Contains(gitErr.Details()["stderr"], "word") {
		t.Fatalf("buildClassifiedGitErr leaked embedded credentials: detail=%q details=%+v", gitErr.Detail(), gitErr.Details())
	}
	if got := git.RedactURLCredentialsInText("keep https://github.com/org/@scope/pkg.git intact"); got != "keep https://github.com/org/@scope/pkg.git intact" {
		t.Fatalf("RedactURLCredentialsInText corrupted '@' in URL path: %q", got)
	}

	// FileCloneURLToLocalPath MUST reject UNC paths before CanonicalizePath.
	for _, uncURL := range []string{
		"file://localhost//127.0.0.1/share/repo",
		"file:////127.0.0.1/share/repo",
		"file://localhost/%5c%5c127.0.0.1/share/repo",
	} {
		if p, fErr := FileCloneURLToLocalPath(uncURL); fErr == nil {
			t.Fatalf("FileCloneURLToLocalPath(%q) unexpectedly returned %q", uncURL, p)
		}
	}

	// Hunk patch hard L3 blocks: symlink mode 120000, C-quoting, .git/config, binary patch.
	badPatches := []struct {
		name  string
		patch string
	}{
		{
			name:  "symlink_mode_120000",
			patch: "diff --git a/link b/link\nnew file mode 120000\n--- /dev/null\n+++ b/link\n@@ -0,0 +1 @@\n+/etc/passwd\n",
		},
		{
			name:  "c_quoted_path",
			patch: "diff --git \"a/foo.txt\" \"b/foo.txt\"\n--- \"a/foo.txt\"\n+++ \"b/foo.txt\"\n@@ -1 +1 @@\n-a\n+b\n",
		},
		{
			name:  "vcs_git_config",
			patch: "diff --git a/.git/config b/.git/config\n--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-a\n+b\n",
		},
		{
			name:  "binary_patch",
			patch: "diff --git a/a.bin b/a.bin\nGIT binary patch\n--- a/a.bin\n+++ b/a.bin\n@@ -1 +1 @@\n",
		},
	}
	for _, tc := range badPatches {
		t.Run(tc.name, func(t *testing.T) {
			if _, pErr := git.ValidateAndNormalizePatch(sandboxReal, tc.patch); pErr == nil {
				t.Fatalf("ValidateAndNormalizePatch(%s) unexpectedly succeeded", tc.name)
			}
		})
	}
}

// TestCloneJobEvictionSkipsActiveHeadOfLine verifies that an active running
// CloneJob at jobOrder[0] does not block eviction of completed jobs behind it.
func TestCloneJobEvictionSkipsActiveHeadOfLine(t *testing.T) {
	root := t.TempDir()
	browser, err := NewDirectoryBrowser(DirectoryBrowserConfig{
		AllowedBrowseRoots: []string{root},
		MaxRetainedJobs:    2,
	})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}

	browser.mu.Lock()
	browser.activeCancels["clone_active"] = func() {}
	browser.storeJobLocked(&wsmodel.CloneJob{JobId: "clone_active", Status: "running", Stage: "cloning"})
	for i := range 10 {
		browser.storeJobLocked(&wsmodel.CloneJob{
			JobId:  fmt.Sprintf("clone_done_%02d", i),
			Status: "completed",
			Stage:  "completed",
		})
	}
	retainedCount := len(browser.jobs)
	_, hasActive := browser.jobs["clone_active"]
	_, hasNewest := browser.jobs["clone_done_09"]
	_, hasOldest := browser.jobs["clone_done_00"]
	browser.mu.Unlock()

	if retainedCount != 2 || !hasActive || !hasNewest || hasOldest {
		t.Fatalf("unexpected eviction state: count=%d active=%v newest=%v oldest=%v",
			retainedCount, hasActive, hasNewest, hasOldest)
	}
}
