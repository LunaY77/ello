package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/LunaY77/ello/server/pkg/watcher"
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

func TestWatcherBridgeDoublestarGlobs(t *testing.T) {
	bridge := NewWatcherBridge(WatcherBridgeConfig{})
	defer func() { _ = bridge.Close() }()

	var received []string
	_, err := bridge.RegisterCallback(func(batch FsChangeBatch) {
		for _, ch := range batch.Changes {
			received = append(received, ch.Path)
		}
	}, "wt_glob", []string{"src/**/*.go", "*.toml"})
	if err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}

	bridge.HandleBatch("wt_glob", "wt_glob", "proj_1", false, watcher.Batch{
		Root: "/tmp/wt",
		Events: []watcher.Event{
			{Path: "src/a/b/main.go", Op: watcher.OpWrite},
			{Path: "docs/readme.md", Op: watcher.OpWrite},
			{Path: "config.toml", Op: watcher.OpCreate},
		},
		TotalCount: 3,
	})

	if len(received) != 2 || received[0] != "src/a/b/main.go" || received[1] != "config.toml" {
		t.Fatalf("unexpected doublestar callback matches: %v", received)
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
