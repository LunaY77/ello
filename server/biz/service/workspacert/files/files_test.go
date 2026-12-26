package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/LunaY77/ello/server/pkg/safefs"
)

func TestGitignoreExcludeNestedNegationAndDirOnly(t *testing.T) {
	root := t.TempDir()
	// Simulate .git/info/exclude + root .gitignore + nested sub/.gitignore negation.
	if err := os.MkdirAll(filepath.Join(root, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("*.secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\nbuild/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", ".gitignore"), []byte("!keep.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ignored := MatchLocalGitignore(root, []IgnoreCandidate{
		{RelPosix: "api.secret", IsDir: false},
		{RelPosix: "root.log", IsDir: false},
		{RelPosix: "sub/drop.log", IsDir: false},
		{RelPosix: "sub/keep.log", IsDir: false},
		{RelPosix: "build", IsDir: true},
		{RelPosix: "build", IsDir: false},
		{RelPosix: "main.go", IsDir: false},
	})

	for _, wantIgnored := range []string{"api.secret", "root.log", "sub/drop.log"} {
		if _, ok := ignored[wantIgnored]; !ok {
			t.Fatalf("expected %q to be ignored, got %v", wantIgnored, ignored)
		}
	}
	if _, ok := ignored["sub/keep.log"]; ok {
		t.Fatalf("expected nested negation sub/keep.log to be un-ignored, got %v", ignored)
	}
	if _, ok := ignored["main.go"]; ok {
		t.Fatalf("expected main.go not to be ignored, got %v", ignored)
	}

	// Verify dir-only pattern `build/` ignores directory but NOT regular file named `build`.
	eval := newIgnoreEvaluator(root)
	defer eval.close()
	if !eval.IsIgnored("build", true) {
		t.Fatal("expected build/ directory to be ignored")
	}
	if eval.IsIgnored("build", false) {
		t.Fatal("expected regular file named 'build' NOT to be ignored by 'build/'")
	}
}

func TestSearchServiceWorktreeSemaphoreReclaimedAndGoEngine(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.go"), []byte("package main\n// needle_token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := NewSearchService(nil, SearchServiceConfig{DisableRG: true})
	res, err := svc.SearchAt(context.Background(), root, SearchInput{
		Mode:  SearchModeContents,
		Query: "needle_token",
	})
	if err != nil {
		t.Fatalf("SearchAt: %v", err)
	}
	if res.Engine != SearchEngineGo || string(res.Engine) != "go" {
		t.Fatalf("Engine = %q, want %q", res.Engine, "go")
	}
	if len(res.Items) != 1 {
		t.Fatalf("expected 1 match, got %d", len(res.Items))
	}
	svc.wtMu.Lock()
	remaining := len(svc.wtSems)
	svc.wtMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected wtSems map to be empty after search release, got %d entries", remaining)
	}
}

func TestSearchServiceFallsBackToGoOnRGExit2(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "alpha.go"), []byte("package main\n// unique_needle_exit2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeRGDir := t.TempDir()
	var fakeRGPath string
	if runtime.GOOS == "windows" {
		fakeRGPath = filepath.Join(fakeRGDir, "fake-rg.cmd")
		if err := os.WriteFile(fakeRGPath, []byte("@echo off\r\nexit /b 2\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	} else {
		fakeRGPath = filepath.Join(fakeRGDir, "fake-rg.sh")
		if err := os.WriteFile(fakeRGPath, []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	svc := NewSearchService(nil, SearchServiceConfig{RGExecutable: fakeRGPath})

	// Both content search and filename search MUST propagate rg exit code 2,
	// log a warning, and fall back to SearchEngineGo with real matches.
	contentRes, err := svc.SearchAt(context.Background(), root, SearchInput{
		Mode:  SearchModeContents,
		Query: "unique_needle_exit2",
	})
	if err != nil {
		t.Fatalf("SearchAt(contents) err = %v", err)
	}
	if contentRes.Engine != SearchEngineGo || len(contentRes.Items) != 1 || contentRes.Items[0].Path != "alpha.go" {
		t.Fatalf("contents fallback failed: engine=%q items=%+v", contentRes.Engine, contentRes.Items)
	}

	namesRes, err := svc.SearchAt(context.Background(), root, SearchInput{
		Mode:  SearchModeNames,
		Query: "alpha",
	})
	if err != nil {
		t.Fatalf("SearchAt(names) err = %v", err)
	}
	if namesRes.Engine != SearchEngineGo || len(namesRes.Items) != 1 || namesRes.Items[0].Path != "alpha.go" {
		t.Fatalf("names fallback failed: engine=%q items=%+v", namesRes.Engine, namesRes.Items)
	}
}

func TestRootPathVerifierCachesParentDirsAndEnforcesSandbox(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	customHome := filepath.Join(root, "custom-ello-home")

	nestedDir := filepath.Join(root, "pkg", "sub", "deep")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(customHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[core]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customHome, "api.token"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "leak.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("TOKEN=1"), 0o600); err != nil {
		t.Fatal(err)
	}

	const fileCount = 25
	for i := range fileCount {
		p := filepath.Join(nestedDir, fmt.Sprintf("f_%02d.go", i))
		if err := os.WriteFile(p, []byte("package deep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	verifier, err := newRootPathVerifier(root, customHome)
	if err != nil {
		t.Fatalf("newRootPathVerifier: %v", err)
	}
	lstatCalls := 0
	verifier.isSymlinkOrReparse = func(path string) (bool, error) {
		lstatCalls++
		return safefs.IsSymlinkOrReparsePoint(path)
	}

	for i := range fileCount {
		rel := fmt.Sprintf("pkg/sub/deep/f_%02d.go", i)
		if !verifier.containsRel(rel) {
			t.Fatalf("expected %q to be contained", rel)
		}
	}
	// 3 shared ancestor directories (pkg, pkg/sub, pkg/sub/deep) should each be
	// Lstat-checked once, plus 1 leaf check per file = 3 + 25 = 28 calls
	// instead of 4 * 25 = 100 calls.
	if want := 3 + fileCount; lstatCalls != want {
		t.Fatalf("lstatCalls = %d, want %d (parent directory memoization miss)", lstatCalls, want)
	}

	// Sensitive & VCS paths must be rejected.
	for _, blocked := range []string{".git/config", ".env", "custom-ello-home/api.token", "../outside/leak.txt"} {
		if verifier.containsRel(blocked) {
			t.Fatalf("expected %q to be rejected by sandbox", blocked)
		}
	}

	// Escaping symlink and symlink into .git must be rejected when symlinks are supported.
	if err := os.Symlink(filepath.Join(outside, "leak.txt"), filepath.Join(root, "escape.txt")); err == nil {
		if verifier.containsRel("escape.txt") {
			t.Fatal("expected escaping symlink to be rejected")
		}
	}
	if err := os.Symlink(filepath.Join(root, ".git", "config"), filepath.Join(root, "git-link.txt")); err == nil {
		if verifier.containsRel("git-link.txt") {
			t.Fatal("expected symlink pointing into .git to be rejected")
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-dir")); err == nil {
		before := lstatCalls
		if verifier.containsRel("escape-dir/a.txt") {
			t.Fatal("expected file under escaping dir symlink to be rejected")
		}
		afterFirst := lstatCalls
		if verifier.containsRel("escape-dir/b.txt") {
			t.Fatal("expected second file under escaping dir symlink to be rejected")
		}
		// Negative cache for unsafeDirs avoids re-statting escape-dir on subsequent candidates.
		if lstatCalls != afterFirst || afterFirst <= before {
			t.Fatalf("expected unsafeDirs cache hit: before=%d afterFirst=%d afterSecond=%d", before, afterFirst, lstatCalls)
		}
	}
}
