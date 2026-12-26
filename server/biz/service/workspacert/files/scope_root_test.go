package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func seedScopeTestEnv(t *testing.T) (*dal.DBPair, string, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "home")
	elloHome := filepath.Join(tmp, "ello-home")
	wtDir := filepath.Join(elloHome, "worktrees", "proj_scope", "wt_main")
	if err := os.MkdirAll(userHome, 0o755); err != nil {
		t.Fatalf("mkdir userHome: %v", err)
	}
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("mkdir wtDir: %v", err)
	}
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("ELLO_HOME", elloHome)

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "scope.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	for _, bot := range []model.Bot{
		{ID: "bot_alpha", Name: "alpha", NameKey: "alpha", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "bot_beta", Name: "beta", NameKey: "beta", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&bot).Error; err != nil {
			t.Fatalf("seed bot %s: %v", bot.ID, err)
		}
	}
	if err := db.WriterDB.Create(&model.Project{
		ID: "proj_scope", Name: "scope-proj", RootPath: wtDir, IsGitRepo: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.Create(&model.Worktree{
		ID: "wt_scope_1", ProjectID: "proj_scope", Path: wtDir, Branch: "main", IsPrimary: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: "sess_scope_1", SessionKind: "home", BotID: "bot_alpha", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := db.WriterDB.Create(&model.WorkItem{
		ID: "wi_scope_1", OwnerBotID: "bot_alpha", Title: "Shared Item", Status: "planned", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed work_item: %v", err)
	}
	return db, elloHome, wtDir
}

func TestFileServiceExplicitFourScopeRootsAndReadOnlyEnforcement(t *testing.T) {
	ctx := context.Background()
	db, elloHome, wtDir := seedScopeTestEnv(t)

	writeFile := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	writeFile(filepath.Join(wtDir, "src", "main.go"), "package main\n// wt_marker\n")
	writeFile(filepath.Join(elloHome, "bots", "bot_alpha", "workspace", "notes.md"), "# Alpha Workspace\n")
	writeFile(filepath.Join(elloHome, "bots", "bot_beta", "workspace", "reports", "peer.md"), "# Peer Report\n")
	writeFile(filepath.Join(elloHome, "items", "wi_scope_1", "artifacts", "spec.md"), "# Shared Artifact\n")
	writeFile(filepath.Join(elloHome, "attachments", "wi_scope_1", "attachment_only.md"), "# Attachment Fallback\n")
	scratchDir := safefs.ScratchDirFor(elloHome, "sess_scope_1")
	writeFile(filepath.Join(scratchDir, "scratch_note.md"), "# Scratch Note\n")

	svc := NewFileService(db, FileServiceConfig{ElloHome: elloHome})
	searchSvc := NewSearchService(db, SearchServiceConfig{ElloHome: elloHome, DisableRG: true})

	// 1. Worktree root (both bare ID and explicit "worktree:<id>" prefix).
	for _, scopeID := range []string{"wt_scope_1", "worktree:wt_scope_1"} {
		res, err := svc.ReadFile(ctx, scopeID, ReadFileInput{Path: "src/main.go"})
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", scopeID, err)
		}
		if res.Content == nil || *res.Content != "package main\n// wt_marker\n" || res.RootKind != string(FileScopeRootWorktree) {
			t.Fatalf("unexpected worktree read response: %+v", res)
		}
	}

	// 2. Bot workspace root (both botws_<id> and bot_workspace:<id>, including cross-Bot peer workspace).
	for _, tc := range []struct {
		scopeID string
		path    string
		want    string
		wantID  string
	}{
		{scopeID: "botws_bot_alpha", path: "notes.md", want: "# Alpha Workspace\n", wantID: "bot_alpha"},
		{scopeID: "bot_workspace:bot_beta", path: "reports/peer.md", want: "# Peer Report\n", wantID: "bot_beta"},
		{scopeID: "wt_scope_1", path: "bot_workspace:bot_beta/reports/peer.md", want: "# Peer Report\n", wantID: "bot_beta"},
	} {
		res, err := svc.ReadFile(ctx, tc.scopeID, ReadFileInput{Path: tc.path})
		if err != nil {
			t.Fatalf("ReadFile(%q, %q): %v", tc.scopeID, tc.path, err)
		}
		if res.Content == nil || *res.Content != tc.want || res.RootKind != string(FileScopeRootBotWorkspace) || res.RootID != tc.wantID {
			t.Fatalf("unexpected bot workspace response for (%q, %q): %+v", tc.scopeID, tc.path, res)
		}
	}

	// 3. Item artifacts root (primary items/<id>/artifacts + compatible attachments/<id> fallback).
	artRes, err := svc.ReadFile(ctx, "item_wi_scope_1", ReadFileInput{Path: "spec.md"})
	if err != nil || artRes.Content == nil || *artRes.Content != "# Shared Artifact\n" {
		t.Fatalf("ReadFile(item_wi_scope_1, spec.md) = (%+v, %v)", artRes, err)
	}
	attRes, err := svc.ReadFile(ctx, "item_artifacts:wi_scope_1", ReadFileInput{Path: "attachment_only.md"})
	if err != nil || attRes.Content == nil || *attRes.Content != "# Attachment Fallback\n" {
		t.Fatalf("ReadFile(item_artifacts:wi_scope_1, attachment_only.md) = (%+v, %v)", attRes, err)
	}
	treeRes, err := svc.GetTree(ctx, "item_wi_scope_1", GetTreeInput{Depth: 2})
	if err != nil || len(treeRes.Entries) != 2 {
		t.Fatalf("GetTree(item_wi_scope_1) = (%+v, %v), want 2 merged entries", treeRes, err)
	}
	searchRes, err := searchSvc.Search(ctx, "item_wi_scope_1", SearchInput{Mode: SearchModeContents, Query: "Fallback"})
	if err != nil || len(searchRes.Items) != 1 || searchRes.Items[0].Path != "attachment_only.md" {
		t.Fatalf("Search(item_wi_scope_1) = (%+v, %v)", searchRes, err)
	}

	// 4. Session scratch root (both scratch_<id> and session_scratch:<id>).
	for _, scopeID := range []string{"scratch_sess_scope_1", "session_scratch:sess_scope_1"} {
		res, sErr := svc.ReadFile(ctx, scopeID, ReadFileInput{Path: "scratch_note.md"})
		if sErr != nil || res.Content == nil || *res.Content != "# Scratch Note\n" || res.RootKind != string(FileScopeRootSessionScratch) {
			t.Fatalf("ReadFile(%q, scratch_note.md) = (%+v, %v)", scopeID, res, sErr)
		}
	}

	// 5. Virtual scope roots are strictly read-only on worktree mutation routes.
	for _, roScope := range []string{"botws_bot_alpha", "item_wi_scope_1", "scratch_sess_scope_1"} {
		if _, wErr := svc.WriteFile(ctx, roScope, WriteFileInput{Path: "x.md", Content: "no"}); !errors.Is(wErr, errno.AuthForbidden) {
			t.Fatalf("WriteFile(%q) expected Forbidden, got %v", roScope, wErr)
		}
		if _, cErr := svc.CreateFile(ctx, roScope, CreateFileInput{Path: "new.md", Content: "no"}); !errors.Is(cErr, errno.AuthForbidden) {
			t.Fatalf("CreateFile(%q) expected Forbidden, got %v", roScope, cErr)
		}
		if _, dErr := svc.CreateDir(ctx, roScope, CreateDirInput{Path: "dir"}); !errors.Is(dErr, errno.AuthForbidden) {
			t.Fatalf("CreateDir(%q) expected Forbidden, got %v", roScope, dErr)
		}
		if _, rErr := svc.RenamePath(ctx, roScope, RenamePathInput{SrcPath: "a", DstPath: "b"}); !errors.Is(rErr, errno.AuthForbidden) {
			t.Fatalf("RenamePath(%q) expected Forbidden, got %v", roScope, rErr)
		}
		if delErr := svc.DeletePath(ctx, roScope, DeletePathInput{Path: "a"}); !errors.Is(delErr, errno.AuthForbidden) {
			t.Fatalf("DeletePath(%q) expected Forbidden, got %v", roScope, delErr)
		}
	}
}

func TestFileServiceSensitiveBlacklistAndSymlinkEscapeBlocked(t *testing.T) {
	ctx := context.Background()
	db, elloHome, _ := seedScopeTestEnv(t)

	botWS := filepath.Join(elloHome, "bots", "bot_alpha", "workspace")
	writeFile := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	sensitiveCases := []string{
		".ssh/id_rsa",
		".gnupg/secring.gpg",
		".aws/credentials",
		".kube/config",
		".docker/config.json",
		"Keychain/login.keychain-db",
		".env",
		".env.local",
		"tls.pem",
		"private.key",
		"ello.db",
		"ello.db-wal",
		"api.token",
		"connector.key",
		"server_identity.json",
	}
	for _, rel := range sensitiveCases {
		writeFile(filepath.Join(botWS, filepath.FromSlash(rel)), "SECRET_DATA")
	}
	writeFile(filepath.Join(botWS, "public.md"), "# Safe Content\n")
	writeFile(filepath.Join(elloHome, "api.token"), "root-secret-token")
	writeFile(filepath.Join(elloHome, "run", "server.json"), `{"pid":1}`)

	svc := NewFileService(db, FileServiceConfig{ElloHome: elloHome})
	for _, rel := range sensitiveCases {
		if _, err := svc.ReadFile(ctx, "botws_bot_alpha", ReadFileInput{Path: rel}); !errors.Is(err, errno.PolicyBlocked) {
			t.Fatalf("ReadFile(botws_bot_alpha, %q) expected HardBlockedL3, got %v", rel, err)
		}
	}

	// Sensitive entries must also be hidden from GetTree.
	tree, err := svc.GetTree(ctx, "botws_bot_alpha", GetTreeInput{Depth: 3, IncludeIgnored: true})
	if err != nil {
		t.Fatalf("GetTree(botws_bot_alpha): %v", err)
	}
	if len(tree.Entries) != 1 || tree.Entries[0].Path != "public.md" {
		t.Fatalf("expected only public.md in tree, got %+v", tree.Entries)
	}

	// Symlink pointing outside workspace to ELLO_HOME/api.token or run/server.json must be blocked.
	if runtime.GOOS != "windows" {
		symToken := filepath.Join(botWS, "innocent.txt")
		if err := os.Symlink(filepath.Join(elloHome, "api.token"), symToken); err == nil {
			if _, rErr := svc.ReadFile(ctx, "botws_bot_alpha", ReadFileInput{Path: "innocent.txt"}); !errors.Is(rErr, errno.PolicyBlocked) {
				t.Fatalf("ReadFile symlink to api.token expected HardBlockedL3, got %v", rErr)
			}
		}
		symRun := filepath.Join(botWS, "run-link.json")
		if err := os.Symlink(filepath.Join(elloHome, "run", "server.json"), symRun); err == nil {
			if _, rErr := svc.ReadFile(ctx, "botws_bot_alpha", ReadFileInput{Path: "run-link.json"}); !errors.Is(rErr, errno.PolicyBlocked) {
				t.Fatalf("ReadFile symlink to run/server.json expected HardBlockedL3, got %v", rErr)
			}
		}
	}

	// Verify ELLO_HOME/run/ is rejected by IsSensitivePath directly.
	elloHomes := CollectSensitiveElloHomes(elloHome)
	if !IsSensitivePath(filepath.Join(elloHome, "run", "server.json"), elloHomes) {
		t.Fatal("expected ELLO_HOME/run/server.json to be flagged as sensitive")
	}
}

func TestFileServiceCustomElloHomeBlocksRunSubtreeWithoutEnvVars(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	customHome := filepath.Join(parentDir, "custom-ello-data")
	t.Setenv("ELLO_HOME", "")
	t.Setenv("ELLO_DATA_DIR", "")

	runDir := filepath.Join(customHome, "run")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatalf("mkdir runDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "server.json"), []byte(`{"pid":12345}`), 0o600); err != nil {
		t.Fatalf("write server.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "README.md"), []byte("# ok\n"), 0o644); err != nil {
		t.Fatalf("write README.md: %v", err)
	}

	svc := NewFileService(nil, FileServiceConfig{ElloHome: customHome})
	if _, err := svc.ReadFileAt(ctx, parentDir, ReadFileInput{Path: "custom-ello-data/run/server.json"}); !errors.Is(err, errno.PolicyBlocked) {
		t.Fatalf("expected HardBlockedL3 for custom --data-dir run/server.json, got %v", err)
	}
	tree, err := svc.GetTreeAt(ctx, parentDir, GetTreeInput{Depth: 3, IncludeIgnored: true})
	if err != nil {
		t.Fatalf("GetTreeAt(parentDir): %v", err)
	}
	var walk func(nodes []*TreeNode)
	walk = func(nodes []*TreeNode) {
		for _, entry := range nodes {
			if strings.Contains(entry.Path, "run/server.json") || entry.Path == "custom-ello-data/run" || entry.Path == "custom-ello-data" {
				t.Fatalf("expected custom --data-dir control-plane subtree hidden from GetTreeAt, got %q", entry.Path)
			}
			walk(entry.Children)
		}
	}
	walk(tree.Entries)
}
