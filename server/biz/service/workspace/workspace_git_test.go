package workspace_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/middleware"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/biz/service/workspace/prs"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var registerWorkspaceGoPoolOnce sync.Once

func ensureWorkspaceGoPoolPanicHandler() {
	registerWorkspaceGoPoolOnce.Do(func() {
		middleware.RegisterGoPoolPanicHandler(nil)
	})
}

func openTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	return dal.OpenMigratedMemoryDB(t)
}

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = git.BuildSafeSubprocessEnv(map[string]string{
		"GIT_AUTHOR_NAME":     "Test Dev",
		"GIT_AUTHOR_EMAIL":    "dev@example.com",
		"GIT_COMMITTER_NAME":  "Test Dev",
		"GIT_COMMITTER_EMAIL": "dev@example.com",
	})
	// Capture stdout and stderr separately (matching production DefaultSubprocessRunner)
	// so Windows core.autocrlf=true stderr advisories never contaminate captured
	// `git diff` or `git rev-parse` stdout.
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v in %s failed: %v\nstdout:\n%s\nstderr:\n%s", args, dir, err, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

func initTestRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	runGitTest(t, dir, "init", "-b", "main")
	runGitTest(t, dir, "config", "user.name", "Test Dev")
	runGitTest(t, dir, "config", "user.email", "dev@example.com")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app_test.go"), []byte("package main\n\nfunc TestApp() {}\n"), 0o644); err != nil {
		t.Fatalf("write app_test.go: %v", err)
	}
	runGitTest(t, dir, "add", "-A")
	runGitTest(t, dir, "commit", "-m", "chore: initial commit")
	return runGitTest(t, dir, "rev-parse", "HEAD")
}

func seedBot(t *testing.T, db *dal.DBPair, botID, name, harness string, archived bool) {
	t.Helper()
	now := db.NowISO()
	var arch *string
	if archived {
		arch = &now
	}
	err := db.WriteTx(context.Background(), func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(context.Background()).Create(&model.Bot{
			ID:                    botID,
			Name:                  name,
			NameKey:               strings.ToLower(name),
			Role:                  "engineer",
			Icon:                  "code",
			Color:                 "indigo",
			Enabled:               1,
			ArchivedAt:            arch,
			DefaultHarnessID:      harness,
			DefaultEffort:         "medium",
			DefaultPermissionMode: "inherit",
			ComputerTarget:        "local",
			WhoCanAsk:             "owner_only",
			AllowedSkillsJSON:     "[]",
			MemTidyConfigJSON:     "{}",
			NotifyPrefsJSON:       "{}",
			Revision:              1,
			CreatedAt:             now,
			UpdatedAt:             now,
		})
	})
	if err != nil {
		t.Fatalf("seedBot(%s): %v", botID, err)
	}
}

func TestDirectoryBrowserListDirsAndInitAndAsyncClone(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)

	// Prepare a visible repo, a hidden dir, a regular dir, and a bare remote repo for cloning.
	repoDir := filepath.Join(rootReal, "alpha-repo")
	initTestRepo(t, repoDir)
	if err := os.MkdirAll(filepath.Join(rootReal, ".hidden-dir"), 0o755); err != nil {
		t.Fatalf("mkdir hidden: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(rootReal, "plain-dir"), 0o755); err != nil {
		t.Fatalf("mkdir plain: %v", err)
	}
	bareDir := filepath.Join(rootReal, "remote-bare.git")
	runGitTest(t, rootReal, "clone", "--bare", repoDir, bareDir)

	browser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{
		AllowedBrowseRoots: []string{rootReal},
	})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	defer browser.Close()

	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
	})

	// 1. ListDirs hides dotfiles by default and detects .git repos.
	listing, err := browser.ListDirs(ctx, rootReal, false, 100)
	if err != nil {
		t.Fatalf("ListDirs: %v", err)
	}
	foundAlpha, foundHidden := false, false
	for _, e := range listing.Entries {
		if e.Name == "alpha-repo" && e.IsGitRepo && !e.IsGitWorktree && e.Readable {
			foundAlpha = true
		}
		if e.Name == ".hidden-dir" {
			foundHidden = true
		}
	}
	if !foundAlpha || foundHidden {
		t.Fatalf("unexpected ListDirs entries: foundAlpha=%v foundHidden=%v entries=%+v", foundAlpha, foundHidden, listing.Entries)
	}
	// Limit=1 triggers truncated=true.
	truncListing, err := browser.ListDirs(ctx, rootReal, true, 1)
	if err != nil || !truncListing.Truncated || len(truncListing.Entries) != 1 {
		t.Fatalf("expected truncated=true len=1, got trunc=%v len=%d err=%v", truncListing.Truncated, len(truncListing.Entries), err)
	}

	// 2. InitProject creates directory, .gitignore, README.md, and registers Project.
	initResp, err := svc.InitProject(ctx, &wsmodel.ProjectInitRequest{
		ParentDir:       rootReal,
		Name:            "fresh-init",
		DefaultBranch:   "develop",
		CreateGitignore: true,
		CreateReadme:    true,
	})
	if err != nil {
		t.Fatalf("InitProject: %v", err)
	}
	if initResp.Branch != "develop" || len(initResp.CreatedFiles) != 2 || !initResp.Project.IsGitRepo {
		t.Fatalf("unexpected InitProject response: %+v", initResp)
	}

	// 3. Async CloneProject clones bare repo and auto-registers Project.
	cloneName := "cloned-alpha"
	job, err := svc.CloneProject(ctx, &wsmodel.ProjectCloneRequest{
		GitUrl:    bareDir,
		ParentDir: rootReal,
		Name:      &cloneName,
	})
	if err != nil {
		t.Fatalf("CloneProject: %v", err)
	}
	doneJob, err := browser.WaitCloneJob(ctx, job.JobId)
	if err != nil {
		t.Fatalf("WaitCloneJob: %v", err)
	}
	if doneJob.Status != "completed" || doneJob.ProjectId == nil || *doneJob.ProjectId == "" {
		t.Fatalf("expected completed clone with project_id, got %+v", doneJob)
	}
	clonedProj, err := svc.GetProject(ctx, *doneJob.ProjectId)
	if err != nil || !clonedProj.IsGitRepo {
		t.Fatalf("GetProject cloned: %+v err=%v", clonedProj, err)
	}
}

func TestNestedRepoDiscoveryAndWorktreeLifecycle(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)

	projRoot := filepath.Join(rootReal, "monorepo")
	initTestRepo(t, projRoot)
	initTestRepo(t, filepath.Join(projRoot, "services", "billing"))
	// Noise directory .git must be ignored.
	if err := os.MkdirAll(filepath.Join(projRoot, "node_modules", "pkg", ".git"), 0o755); err != nil {
		t.Fatalf("mkdir node_modules/.git: %v", err)
	}

	seedBot(t, db, "bot_01TESTBOTAAAAAAAAAAAAAAA", "Coder", "native", false)
	seedBot(t, db, "bot_01TESTBOTBBBBBBBBBBBBBBB", "Reviewer", "claude_code", false)
	seedBot(t, db, "bot_01TESTBOTARCHIVEDCCCCCCC", "Archived", "native", true)

	browser, _ := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	sleepCalled := ""
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
		OnWorktreeSleep: func(_ context.Context, wid string) error {
			sleepCalled = wid
			return nil
		},
	})

	proj, err := svc.RegisterProject(ctx, projRoot, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	if !proj.IsGitRepo || len(proj.NestedRepos) != 1 || proj.NestedRepos[0] != "services/billing" {
		t.Fatalf("unexpected nested repos: %+v", proj.NestedRepos)
	}

	// Add a second nested repo and RescanProjectRepos.
	initTestRepo(t, filepath.Join(projRoot, "packages", "sdk"))
	rescan, err := svc.RescanProjectRepos(ctx, proj.Id)
	if err != nil || len(rescan.Items) != 3 || rescan.Revision != 2 {
		t.Fatalf("RescanProjectRepos = %+v err=%v", rescan, err)
	}

	// Create Worktree on new branch.
	disp := "Feature Auth"
	wtResp, err := svc.CreateWorktree(ctx, proj.Id, wssvc.WorktreeCreateInput{
		Branch:       "feat/auth",
		CreateBranch: true,
		DisplayName:  &disp,
	})
	if err != nil || len(wtResp.Items) != 1 {
		t.Fatalf("CreateWorktree: %+v err=%v", wtResp, err)
	}
	wt := wtResp.Worktree
	firstBase := filepath.Base(wt.Path)

	// ListGitWorktrees & PruneWorktrees.
	gitWTs, err := svc.ListGitWorktrees(ctx, proj.Id, "")
	if err != nil || len(gitWTs.Items) < 2 {
		t.Fatalf("ListGitWorktrees = %+v err=%v", gitWTs, err)
	}
	pruneResp, err := svc.PruneWorktrees(ctx, proj.Id, nil)
	if err != nil || len(pruneResp.PrunedRepos) != 3 {
		t.Fatalf("PruneWorktrees = %+v err=%v", pruneResp, err)
	}

	// Sleep & Wake with optimistic lock verification.
	rev1 := int32(1)
	slept, err := svc.SleepWorktree(ctx, wt.Id, &rev1)
	if err != nil || slept.SleepState != wssvc.SleepStateSleeping || sleepCalled != wt.Id {
		t.Fatalf("SleepWorktree = %+v sleepCalled=%q err=%v", slept, sleepCalled, err)
	}
	if _, err := svc.WakeWorktree(ctx, wt.Id, &rev1); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict on stale wake, got %v", err)
	}
	rev2 := slept.Revision
	woke, err := svc.WakeWorktree(ctx, wt.Id, &rev2)
	if err != nil || woke.SleepState != wssvc.SleepStateActive {
		t.Fatalf("WakeWorktree = %+v err=%v", woke, err)
	}

	// Seed an active non-home session and handover worktree to bot B with switch_on_next_turn.
	now := db.NowISO()
	wtIDCopy := wt.Id
	projIDCopy := proj.Id
	err = db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          "sess_01HANDOVERTEST0000000001",
			SessionKind: "project",
			BotID:       "bot_01TESTBOTAAAAAAAAAAAAAAA",
			ProjectID:   &projIDCopy,
			WorktreeID:  &wtIDCopy,
			HarnessID:   "native",
			Title:       "Worktree Session",
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
	})
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}

	hoRev := woke.Revision
	hoRes, err := svc.HandoverWorktree(ctx, wt.Id, "bot_01TESTBOTBBBBBBBBBBBBBBB", nil, "switch_on_next_turn", &hoRev)
	if err != nil {
		t.Fatalf("HandoverWorktree: %v", err)
	}
	if len(hoRes.TransferredSessionIds) != 1 || hoRes.Worktree.OwnerBotId == nil || *hoRes.Worktree.OwnerBotId != "bot_01TESTBOTBBBBBBBBBBBBBBB" {
		t.Fatalf("unexpected HandoverWorktree: %+v", hoRes)
	}
	// Handover to archived bot must fail with WorkspaceConflict.
	if _, err := svc.HandoverWorktree(ctx, wt.Id, "bot_01TESTBOTARCHIVEDCCCCCCC", nil, "keep_current", nil); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkspaceConflict for archived bot, got %v", err)
	}

	// Dirty worktree blocks delete without force=true (409 WORKTREE_DIRTY).
	if err := os.WriteFile(filepath.Join(wt.Path, "dirty.txt"), []byte("uncommitted"), 0o644); err != nil {
		t.Fatalf("write dirty.txt: %v", err)
	}
	if err := svc.DeleteWorktree(ctx, wt.Id, false, false); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorktreeDirty, got %v", err)
	}
	// Force delete succeeds and permanently retires firstBase.
	if err := svc.DeleteWorktree(ctx, wt.Id, true, true); err != nil {
		t.Fatalf("DeleteWorktree(force=true): %v", err)
	}
	wtResp2, err := svc.CreateWorktree(ctx, proj.Id, wssvc.WorktreeCreateInput{
		Branch:       "feat/auth",
		CreateBranch: true,
	})
	if err != nil {
		t.Fatalf("re-create worktree after retire: %v", err)
	}
	if filepath.Base(wtResp2.Worktree.Path) == firstBase {
		t.Fatalf("retired worktree basename %q was reused!", firstBase)
	}
}

func TestFiveDimDiffHunksCheckpointsCommitMergePushAndPRs(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)

	// Setup bare remote + working repo.
	remoteBare := filepath.Join(rootReal, "origin.git")
	if err := os.MkdirAll(remoteBare, 0o755); err != nil {
		t.Fatalf("mkdir bare: %v", err)
	}
	runGitTest(t, remoteBare, "init", "--bare", "-b", "main")

	repoDir := filepath.Join(rootReal, "work-repo")
	initSHA := initTestRepo(t, repoDir)
	runGitTest(t, repoDir, "remote", "add", "origin", remoteBare)
	runGitTest(t, repoDir, "push", "-u", "origin", "main")

	browser, _ := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
	})

	proj, err := svc.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	wtList, err := svc.ListWorktrees(ctx, proj.Id, false, "", 10)
	if err != nil || len(wtList.Items) == 0 {
		t.Fatalf("ListWorktrees: %+v err=%v", wtList, err)
	}
	wid := wtList.Items[0].Id

	// Modify tracked file + test file + add binary untracked + >2MB untracked file.
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n"), 0o644); err != nil {
		t.Fatalf("modify app.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "app_test.go"), []byte("package main\n\nfunc TestApp() { println(1) }\n"), 0o644); err != nil {
		t.Fatalf("modify app_test.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "img.bin"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o644); err != nil {
		t.Fatalf("write img.bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "huge.txt"), bytes.Repeat([]byte("a"), git.MaxDiffFileBytes+128), 0o644); err != nil {
		t.Fatalf("write huge.txt: %v", err)
	}

	// 1. Uncommitted diff with exclude_tests=true, binary & 2MB truncation.
	diffRes, err := svc.GetDiff(ctx, wid, git.DiffQueryInput{
		Scope:        "uncommitted",
		ExcludeTests: true,
		IncludeHunks: true,
	})
	if err != nil {
		t.Fatalf("GetDiff uncommitted: %v", err)
	}
	if diffRes.ExcludedTestFiles != 1 || diffRes.TotalFiles != 3 {
		t.Fatalf("expected excluded_test_files=1 total_files=3, got %+v", diffRes)
	}
	foundBin, foundHuge, foundAppHunk := false, false, false
	for _, f := range diffRes.Files {
		switch f.Path {
		case "img.bin":
			foundBin = f.IsBinary
		case "huge.txt":
			foundHuge = f.Truncated
		case "app.go":
			foundAppHunk = len(f.Hunks) == 1
		}
	}
	if !foundBin || !foundHuge || !foundAppHunk {
		t.Fatalf("diff flags mismatch: bin=%v huge=%v appHunk=%v", foundBin, foundHuge, foundAppHunk)
	}
	_ = os.Remove(filepath.Join(repoDir, "img.bin"))
	_ = os.Remove(filepath.Join(repoDir, "huge.txt"))

	// 2. Commit scope diff.
	commitDiff, err := svc.GetDiff(ctx, wid, git.DiffQueryInput{Scope: "commit:" + initSHA})
	if err != nil || commitDiff.TotalFiles != 2 {
		t.Fatalf("GetDiff commit scope: %+v err=%v", commitDiff, err)
	}

	// 3. Checkpoint create & restore.
	cp, err := svc.CreateCheckpoint(ctx, wid, "before-edit", nil)
	if err != nil || !cp.HasLocalChanges {
		t.Fatalf("CreateCheckpoint: %+v err=%v", cp, err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc main() { println(\"v3\") }\n"), 0o644); err != nil {
		t.Fatalf("write v3: %v", err)
	}
	restored, err := svc.RestoreCheckpoint(ctx, wid, cp.CheckpointRef, true, false, nil)
	if err != nil || restored.BackupCheckpointRef == nil {
		t.Fatalf("RestoreCheckpoint: %+v err=%v", restored, err)
	}
	afterRestore, _ := os.ReadFile(filepath.Join(repoDir, "app.go"))
	if !strings.Contains(string(afterRestore), `"v2"`) {
		t.Fatalf("expected app.go restored to v2, got: %s", string(afterRestore))
	}

	// 4. Hunk stage -> unstage -> stage -> DraftCommitMessage -> Commit (strips AI Co-Authored-By, keeps human).
	rawPatch := runGitTest(t, repoDir, "diff", "--unified=3", "--", "app.go")
	stAfterStage, err := svc.StageHunk(ctx, wid, rawPatch, nil)
	if err != nil || len(stAfterStage.Staged) != 1 {
		t.Fatalf("StageHunk: %+v err=%v", stAfterStage, err)
	}
	// Stale hunk stage must return 409 DIFF_STALE.
	if _, err := svc.StageHunk(ctx, wid, rawPatch, nil); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected DiffStale on re-staging hunk, got %v", err)
	}
	stAfterUnstage, err := svc.UnstageHunk(ctx, wid, rawPatch, nil)
	if err != nil || len(stAfterUnstage.Staged) != 0 {
		t.Fatalf("UnstageHunk: %+v err=%v", stAfterUnstage, err)
	}
	if _, err := svc.StageFiles(ctx, wid, []string{"app.go"}, false, nil); err != nil {
		t.Fatalf("StageFiles: %v", err)
	}
	draft, err := svc.DraftCommitMessage(ctx, wid, nil, nil)
	if err != nil || draft.Source != "heuristic" || draft.Subject == "" {
		t.Fatalf("DraftCommitMessage: %+v err=%v", draft, err)
	}

	// Unset local user.name/email to verify fallback git identity works!
	runGitTest(t, repoDir, "config", "--unset", "user.name")
	runGitTest(t, repoDir, "config", "--unset", "user.email")
	commitRes, err := svc.Commit(ctx, wid, git.CommitInput{
		Message:             "feat: update app\n\nCo-Authored-By: Claude <noreply@anthropic.com>\nCo-Authored-By: Alice <alice@example.com>\n",
		StripAgentCoauthors: true,
	})
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if commitRes.StrippedCoauthorsCount != 1 || strings.Contains(commitRes.Message, "anthropic") || !strings.Contains(commitRes.Message, "Alice") {
		t.Fatalf("unexpected coauthor stripping result: %+v", commitRes)
	}

	// 5. Push to local bare remote.
	pushRes, err := svc.Push(ctx, wid, git.PushInput{Remote: "origin"})
	if err != nil || pushRes.Branch != "main" {
		t.Fatalf("Push: %+v err=%v", pushRes, err)
	}

	// 6. Create feature branch, commit, merge (squash) back into main.
	runGitTest(t, repoDir, "checkout", "-b", "feat/merge-me")
	if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("hello feature\n"), 0o644); err != nil {
		t.Fatalf("write feature.txt: %v", err)
	}
	runGitTest(t, repoDir, "add", "feature.txt")
	runGitTest(t, repoDir, "commit", "-m", "feat: add feature")
	runGitTest(t, repoDir, "checkout", "main")
	mergeMsg := "feat: squash merge\n\nCo-Authored-By: Codex <noreply@openai.com>"
	mergeRes, err := svc.Merge(ctx, wid, git.MergeInput{
		SourceBranch:        "feat/merge-me",
		Strategy:            "squash",
		Message:             &mergeMsg,
		StripAgentCoauthors: true,
	})
	if err != nil || mergeRes.StrippedCoauthorsCount != 1 {
		t.Fatalf("Merge squash: %+v err=%v", mergeRes, err)
	}

	// 7. DiscardFiles + Active Run Guard (409 RUN_ACTIVE).
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\n\nfunc main() { println(\"discard-me\") }\n"), 0o644); err != nil {
		t.Fatalf("write discard-me: %v", err)
	}
	discRes, err := svc.DiscardFiles(ctx, wid, []string{"app.go"}, false, false, nil)
	if err != nil || discRes.BackupCheckpointRef == "" {
		t.Fatalf("DiscardFiles: %+v err=%v", discRes, err)
	}

	// 8. PrService graceful degradation & 60s TTL cache.
	fakeTime := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	prSvc := prs.NewService(prs.Config{
		Workspace: svc,
		CacheTTL:  60 * time.Second,
		Now:       func() time.Time { return fakeTime },
	})
	// Local file remote -> unsupported_provider (available=false, never 500).
	prRes1, err := prSvc.ListPRs(ctx, wid, nil, false)
	if err != nil || prRes1.Available || prRes1.Reason == nil || *prRes1.Reason != "unsupported_provider" {
		t.Fatalf("expected unsupported_provider, got %+v err=%v", prRes1, err)
	}
	// Second call hits cache (cached=true).
	prRes2, err := prSvc.ListPRs(ctx, wid, nil, false)
	if err != nil || !prRes2.Cached {
		t.Fatalf("expected cached=true, got %+v err=%v", prRes2, err)
	}
	// Mocked GitHub remote + injected gh JSON response.
	ghCalls := 0
	mockRunner := git.NewRunner(func(
		rCtx context.Context, argv []string, cwd string, envExtra map[string]string, stdin []byte, timeout time.Duration,
	) (git.CommandResult, error) {
		if len(argv) > 0 && argv[0] == "gh" {
			ghCalls++
			return git.CommandResult{
				ReturnCode: 0,
				Stdout: []byte(`[{
					"number": 42,
					"title": "feat: workspace go",
					"state": "OPEN",
					"isDraft": false,
					"url": "https://github.com/LunaY77/ello/pull/42",
					"headRefName": "main",
					"baseRefName": "dev",
					"updatedAt": "2026-12-15T01:00:00Z",
					"mergeable": "MERGEABLE",
					"reviewThreads": [{"isResolved": false}, {"isResolved": true}],
					"statusCheckRollup": [{"name": "go-ci", "conclusion": "SUCCESS", "detailsUrl": "https://github.com/LunaY77/ello/actions/runs/1"}]
				}]`),
			}, nil
		}
		return git.DefaultSubprocessRunner(rCtx, argv, cwd, envExtra, stdin, timeout)
	})
	runGitTest(t, repoDir, "remote", "set-url", "origin", "https://github.com/LunaY77/ello.git")
	svcWithMockGH := wssvc.NewService(wssvc.ServiceConfig{DB: db, Browser: browser, GitRunner: mockRunner})
	prSvcGH := prs.NewService(prs.Config{
		Workspace: svcWithMockGH,
		CacheTTL:  60 * time.Second,
		Now:       func() time.Time { return fakeTime },
	})
	ghRes, err := prSvcGH.ListPRs(ctx, wid, nil, false)
	if err != nil || !ghRes.Available || len(ghRes.Items) != 1 || ghRes.Items[0].Number != 42 ||
		ghRes.Items[0].Mergeable != "mergeable" || ghRes.Items[0].UnresolvedThreads != 1 ||
		len(ghRes.Items[0].Checks) != 1 || ghRes.Items[0].Checks[0].Status != "passed" {
		t.Fatalf("unexpected GitHub PR parse result: %+v err=%v", ghRes, err)
	}
	if _, err := prSvcGH.ListPRs(ctx, wid, nil, false); err != nil || ghCalls != 1 {
		t.Fatalf("expected cache hit (ghCalls=1), got ghCalls=%d err=%v", ghCalls, err)
	}
	if _, err := prSvcGH.ListPRs(ctx, wid, nil, true); err != nil || ghCalls != 2 {
		t.Fatalf("expected refresh=true bypass (ghCalls=2), got ghCalls=%d err=%v", ghCalls, err)
	}
}

// TestGitOptionInjectionAndPushGuards verifies double-layer defense against
// default_branch option injection (PATCH + dirty DB diff), external push URL
// exfiltration, refspec branch deletion/force bypass, and push output redaction.
func TestGitOptionInjectionAndPushGuards(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	outside := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)
	outsideReal, _ := git.CanonicalizePath(outside)

	originBare := filepath.Join(rootReal, "origin.git")
	if err := os.MkdirAll(originBare, 0o755); err != nil {
		t.Fatalf("mkdir originBare: %v", err)
	}
	runGitTest(t, originBare, "init", "--bare", "-b", "main")

	outsideBare := filepath.Join(outsideReal, "exfil.git")
	if err := os.MkdirAll(outsideBare, 0o755); err != nil {
		t.Fatalf("mkdir outsideBare: %v", err)
	}
	runGitTest(t, outsideBare, "init", "--bare", "-b", "main")

	repoDir := filepath.Join(rootReal, "repo")
	initTestRepo(t, repoDir)
	runGitTest(t, repoDir, "remote", "add", "origin", originBare)
	runGitTest(t, repoDir, "push", "-u", "origin", "main")
	// Seed a remote branch to confirm `:feat/keep` refspec deletion is blocked.
	runGitTest(t, repoDir, "checkout", "-b", "feat/keep")
	runGitTest(t, repoDir, "push", "-u", "origin", "feat/keep")
	runGitTest(t, repoDir, "checkout", "main")

	browser, _ := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
	})

	proj, err := svc.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	wtList, err := svc.ListWorktrees(ctx, proj.Id, false, "", 10)
	if err != nil || len(wtList.Items) == 0 {
		t.Fatalf("ListWorktrees: %v", err)
	}
	wid := wtList.Items[0].Id

	// P0-2 Layer 1: UpdateProject rejects option-like default_branch.
	escapeFile := filepath.Join(outsideReal, "git_diff_escaped.txt")
	injectedBranch := "--output=" + filepath.ToSlash(escapeFile)
	if _, err := svc.UpdateProject(ctx, proj.Id, wssvc.ProjectPatchInput{
		ExpectedRevision: 1,
		HasDefaultBranch: true,
		DefaultBranch:    &injectedBranch,
	}); err == nil {
		t.Fatalf("UpdateProject unexpectedly accepted malicious default_branch %q", injectedBranch)
	}

	// P0-2 Layer 2: Even if DB already holds a dirty leading-hyphen default_branch,
	// GetDiff(scope=branch) refuses to pass it to `git diff` and writes nothing outside.
	if err := db.WriterDB.WithContext(ctx).Table("worktrees").Where("id = ?", wid).Update("base_branch", nil).Error; err != nil {
		t.Fatalf("clear worktree base_branch: %v", err)
	}
	if err := db.WriterDB.WithContext(ctx).Table("projects").Where("id = ?", proj.Id).Update("default_branch", injectedBranch).Error; err != nil {
		t.Fatalf("inject dirty default_branch: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\nfunc main() { println(\"dirty\") }\n"), 0o644); err != nil {
		t.Fatalf("modify app.go: %v", err)
	}
	if _, err := svc.GetDiff(ctx, wid, git.DiffQueryInput{Scope: "branch", IncludeHunks: true}); err == nil {
		t.Fatal("GetDiff(scope=branch) unexpectedly succeeded with dirty '--output=...' default_branch")
	}
	if _, statErr := os.Lstat(escapeFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("git diff wrote file outside sandbox: %s", escapeFile)
	}

	// P1-1 Push guards: block arbitrary external URL, unconfigured remote, refspec delete, force prefix.
	badPushCases := []struct {
		name string
		in   git.PushInput
	}{
		{name: "file_url_exfil", in: git.PushInput{Remote: "file:///" + strings.TrimPrefix(filepath.ToSlash(outsideBare), "/")}},
		{name: "https_url_exfil", in: git.PushInput{Remote: "https://evil.example.com/exfil.git"}},
		{name: "unconfigured_remote", in: git.PushInput{Remote: "rogue_remote"}},
		{name: "refspec_delete", in: git.PushInput{Remote: "origin", Branch: ptrString(":feat/keep")}},
		{name: "refspec_force_bypass", in: git.PushInput{Remote: "origin", Branch: ptrString("+main:main"), ForceWithLease: false}},
		{name: "refspec_plus_prefix", in: git.PushInput{Remote: "origin", Branch: ptrString("+main"), ForceWithLease: false}},
	}
	for _, tc := range badPushCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, pErr := svc.Push(ctx, wid, tc.in); pErr == nil {
				t.Fatalf("Push(%s) unexpectedly succeeded", tc.name)
			}
		})
	}
	// Confirm feat/keep still exists on originBare.
	refs := runGitTest(t, originBare, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if !strings.Contains(refs, "feat/keep") {
		t.Fatalf("expected feat/keep to remain intact on origin, got refs=%q", refs)
	}

	// P1-1 Push output credential redaction (with '@' in password).
	redactedRunner := git.NewRunner(func(
		rCtx context.Context, argv []string, cwd string, envExtra map[string]string, stdin []byte, timeout time.Duration,
	) (git.CommandResult, error) {
		if slices.Contains(argv, "push") {
			return git.CommandResult{
				ReturnCode: 0,
				Stderr:     []byte("To https://alice:my@SuperSecret@github.com/org/repo.git\n   abc..def  main -> main\n"),
			}, nil
		}
		return git.DefaultSubprocessRunner(rCtx, argv, cwd, envExtra, stdin, timeout)
	})
	svcRedacted := wssvc.NewService(wssvc.ServiceConfig{DB: db, Browser: browser, GitRunner: redactedRunner})
	pushRes, err := svcRedacted.Push(ctx, wid, git.PushInput{Remote: "origin", Branch: ptrString("main")})
	if err != nil {
		t.Fatalf("Push with mocked credentialed output: %v", err)
	}
	if strings.Contains(pushRes.Output, "SuperSecret") || strings.Contains(pushRes.Output, "alice") || !strings.Contains(pushRes.Output, "https://github.com/org/repo.git") {
		t.Fatalf("Push.Output leaked credentials: %q", pushRes.Output)
	}
}

// TestDiffAndHunkParserEdgeCasesAndUnbornHead verifies P1-3 (spaces/Unicode
// paths, C-quoted headers, and SQL/C++ "-- "/"++ " body lines in GetDiff and
// StageHunk) and P1-4 (Unborn HEAD diff with scope=branch).
func TestDiffAndHunkParserEdgeCasesAndUnbornHead(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)

	browser, _ := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
	})

	// P1-4: Freshly initialized empty repository (Unborn HEAD) with scope=branch returns 200.
	initResp, err := svc.InitProject(ctx, &wsmodel.ProjectInitRequest{
		ParentDir:       rootReal,
		Name:            "unborn-repo",
		DefaultBranch:   "main",
		CreateGitignore: true,
		CreateReadme:    true,
	})
	if err != nil {
		t.Fatalf("InitProject: %v", err)
	}
	unbornWTs, err := svc.ListWorktrees(ctx, initResp.Project.Id, false, "", 10)
	if err != nil || len(unbornWTs.Items) == 0 {
		t.Fatalf("ListWorktrees unborn: %v", err)
	}
	unbornDiff, err := svc.GetDiff(ctx, unbornWTs.Items[0].Id, git.DiffQueryInput{
		Scope:        "branch",
		IncludeHunks: true,
	})
	if err != nil {
		t.Fatalf("GetDiff(scope=branch) on unborn HEAD failed: %v", err)
	}
	if unbornDiff.TotalFiles < 2 {
		t.Fatalf("expected >=2 untracked files in unborn repo branch diff, got %+v", unbornDiff)
	}

	// P1-3: Spaces, Unicode filenames, and "-- "/"++ " lines inside hunk bodies.
	repoDir := filepath.Join(rootReal, "hunk-edge-repo")
	initTestRepo(t, repoDir)

	spaceFile := "hello world.txt"
	unicodeFile := "中文 文件.md"
	sqlFile := "query.sql"
	if err := os.WriteFile(filepath.Join(repoDir, spaceFile), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatalf("write spaceFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, unicodeFile), []byte("第一行\n第二行\n"), 0o644); err != nil {
		t.Fatalf("write unicodeFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, sqlFile), []byte("SELECT 1;\n-- ../old_comment\nSELECT 2;\n"), 0o644); err != nil {
		t.Fatalf("write sqlFile: %v", err)
	}
	runGitTest(t, repoDir, "add", "-A")
	runGitTest(t, repoDir, "commit", "-m", "chore: seed edge-case files")

	if err := os.WriteFile(filepath.Join(repoDir, spaceFile), []byte("line1\nline2 updated\n"), 0o644); err != nil {
		t.Fatalf("modify spaceFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, unicodeFile), []byte("第一行\n第二行修改\n"), 0o644); err != nil {
		t.Fatalf("modify unicodeFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, sqlFile), []byte("SELECT 1;\n++ counter_line\nSELECT 2;\n"), 0o644); err != nil {
		t.Fatalf("modify sqlFile: %v", err)
	}

	proj, err := svc.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject hunk-edge-repo: %v", err)
	}
	wts, err := svc.ListWorktrees(ctx, proj.Id, false, "", 10)
	if err != nil || len(wts.Items) == 0 {
		t.Fatalf("ListWorktrees hunk-edge-repo: %v", err)
	}
	wid := wts.Items[0].Id

	diffRes, err := svc.GetDiff(ctx, wid, git.DiffQueryInput{
		Scope:        "uncommitted",
		IncludeHunks: true,
	})
	if err != nil {
		t.Fatalf("GetDiff edge files: %v", err)
	}
	byPath := make(map[string]*wsmodel.DiffFileEntry, len(diffRes.Files))
	for _, f := range diffRes.Files {
		byPath[f.Path] = f
	}
	for _, want := range []string{spaceFile, unicodeFile, sqlFile} {
		entry, ok := byPath[want]
		if !ok || len(entry.Hunks) == 0 || len(entry.Hunks[0].Lines) == 0 {
			t.Fatalf("expected non-empty hunks for %q, got entry=%+v", want, entry)
		}
	}
	// Verify query.sql preserved "-- ../old_comment" (del) and "++ counter_line" (add).
	sawDelSQL, sawAddInc := false, false
	for _, l := range byPath[sqlFile].Hunks[0].Lines {
		if l.Kind == "del" && l.Text == "-- ../old_comment" {
			sawDelSQL = true
		}
		if l.Kind == "add" && l.Text == "++ counter_line" {
			sawAddInc = true
		}
	}
	if !sawDelSQL || !sawAddInc {
		t.Fatalf("query.sql hunk lines corrupted: delSQL=%v addInc=%v lines=%+v", sawDelSQL, sawAddInc, byPath[sqlFile].Hunks[0].Lines)
	}

	// StageHunk MUST accept real git diff patches for query.sql, hello world.txt, and 中文 文件.md.
	for _, rel := range []string{sqlFile, spaceFile, unicodeFile} {
		patch := runGitTest(t, repoDir, "-c", "core.quotepath=false", "diff", "--unified=3", "--", rel)
		if _, sErr := svc.StageHunk(ctx, wid, patch, nil); sErr != nil {
			t.Fatalf("StageHunk(%q) failed: %v\npatch:\n%s", rel, sErr, patch)
		}
	}

	// Verify C-quoted UTF-8 header unescaping in ParseUnifiedDiffHunks.
	quotedDiff := "diff --git \"a/\\344\\270\\255\\346\\226\\207 \\346\\226\\207\\344\\273\\266.md\" \"b/\\344\\270\\255\\346\\226\\207 \\346\\226\\207\\344\\273\\266.md\"\n" +
		"--- \"a/\\344\\270\\255\\346\\226\\207 \\346\\226\\207\\344\\273\\266.md\"\t\n" +
		"+++ \"b/\\344\\270\\255\\346\\226\\207 \\346\\226\\207\\344\\273\\266.md\"\t\n" +
		"@@ -1 +1 @@\n-old\n+new\n"
	parsedQuoted := git.ParseUnifiedDiffHunks(quotedDiff)
	if _, ok := parsedQuoted[unicodeFile]; !ok {
		t.Fatalf("ParseUnifiedDiffHunks failed to decode C-quoted path %q, keys=%+v", unicodeFile, parsedQuoted)
	}

	// Security check: hunk line-count smuggling of a second file header must be rejected.
	smuggledPatch := "diff --git a/query.sql b/query.sql\n" +
		"--- a/query.sql\n" +
		"+++ b/query.sql\n" +
		"@@ -1,5 +1,5 @@\n" +
		" SELECT 1;\n" +
		"diff --git a/.git/config b/.git/config\n" +
		"new file mode 120000\n"
	if _, pErr := git.ValidateAndNormalizePatch(repoDir, smuggledPatch); pErr == nil {
		t.Fatal("ValidateAndNormalizePatch unexpectedly accepted header smuggling inside inflated hunk count")
	}
}

// TestWorktreeLinkedRefsValidationAndSleepRevisionOrder verifies P1-5:
// linked_refs enforces kind allowlist + http(s):// scheme, and SleepWorktree
// commits expected_revision CAS before invoking onWorktreeSleep.
func TestWorktreeLinkedRefsValidationAndSleepRevisionOrder(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	rootReal, _ := git.CanonicalizePath(root)
	repoDir := filepath.Join(rootReal, "wt-repo")
	initTestRepo(t, repoDir)

	sleepHookCalls := 0
	browser, _ := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
		OnWorktreeSleep: func(_ context.Context, _ string) error {
			sleepHookCalls++
			return nil
		},
	})

	proj, err := svc.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	wts, err := svc.ListWorktrees(ctx, proj.Id, false, "", 10)
	if err != nil || len(wts.Items) == 0 {
		t.Fatalf("ListWorktrees: %v", err)
	}
	wid := wts.Items[0].Id

	// Invalid linked_refs (bad kind or dangerous URL schemes) MUST fail with 422 ValidationError.
	badRefs := [][]*wsmodel.LinkedRef{
		{{Kind: "bogus", Url: "https://github.com/LunaY77/ello/issues/1"}},
		{{Kind: "pr", Url: "javascript:alert(2)"}},
		{{Kind: "issue", Url: "data:text/html,<script>alert(1)</script>"}},
		{{Kind: "pr", Url: "file:///etc/passwd"}},
		{nil},
	}
	for _, refs := range badRefs {
		if _, uErr := svc.UpdateWorktree(ctx, wid, wssvc.WorktreePatchInput{
			ExpectedRevision: 1,
			HasLinkedRefs:    true,
			LinkedRefs:       refs,
		}); !errors.Is(uErr, errno.ValidationError) {
			t.Fatalf("UpdateWorktree(bad linked_refs=%+v) err = %v, want VALIDATION_ERROR", refs, uErr)
		}
	}

	// Valid linked_refs succeed and populate pr_url.
	updated, err := svc.UpdateWorktree(ctx, wid, wssvc.WorktreePatchInput{
		ExpectedRevision: 1,
		HasLinkedRefs:    true,
		LinkedRefs: []*wsmodel.LinkedRef{
			{Kind: "pr", Url: "https://github.com/LunaY77/ello/pull/186"},
			{Kind: "issue", Url: "https://github.com/LunaY77/ello/issues/180"},
		},
	})
	if err != nil || updated.PrUrl == nil || *updated.PrUrl != "https://github.com/LunaY77/ello/pull/186" {
		t.Fatalf("UpdateWorktree(valid linked_refs) = %+v err=%v", updated, err)
	}

	// Stale revision on SleepWorktree MUST return 409 REVISION_CONFLICT without firing onWorktreeSleep.
	staleRev := int32(1)
	if _, sErr := svc.SleepWorktree(ctx, wid, &staleRev); !errors.Is(sErr, errno.RevisionConflict) {
		t.Fatalf("SleepWorktree(staleRev) err = %v, want REVISION_CONFLICT", sErr)
	}
	if sleepHookCalls != 0 {
		t.Fatalf("onWorktreeSleep fired %d times on stale revision conflict, want 0", sleepHookCalls)
	}

	// Matching revision commits sleep_state="sleeping" and invokes onWorktreeSleep once.
	curRev := updated.Revision
	slept, err := svc.SleepWorktree(ctx, wid, &curRev)
	if err != nil || slept.SleepState != wssvc.SleepStateSleeping || sleepHookCalls != 1 {
		t.Fatalf("SleepWorktree(curRev) = %+v hookCalls=%d err=%v", slept, sleepHookCalls, err)
	}

	// Calling SleepWorktree again while already sleeping does not re-fire the hook.
	sleptRev := slept.Revision
	if _, err := svc.SleepWorktree(ctx, wid, &sleptRev); err != nil || sleepHookCalls != 1 {
		t.Fatalf("SleepWorktree(already sleeping) hookCalls=%d err=%v", sleepHookCalls, err)
	}
}

// TestHunkPatchStrictPrefixesAndHunkLineCounts verifies cross-platform hunk
// patch validation: strict a/ and b/ prefixes aligned with `git apply -p1`,
// strict `diff --git` and rename/copy header validation, overflow/malformed @@
// line numbers, truncated hunk count rejection, and continued support for
// valid a/b patches with spaces and Unicode filenames.
func TestHunkPatchStrictPrefixesAndHunkLineCounts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rootReal, err := git.CanonicalizePath(root)
	if err != nil {
		t.Fatalf("CanonicalizePath: %v", err)
	}
	repoDir := filepath.Join(rootReal, "patch-check-repo")
	initTestRepo(t, repoDir)

	rejectCases := []struct {
		name    string
		patch   string
		wantErr error
	}{
		{
			name: "non_ab_old_prefix_x",
			patch: "--- x/app.go\n" +
				"+++ /dev/null\n" +
				"@@ -1 +0,0 @@\n" +
				"-package main\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "non_ab_new_prefix_x",
			patch: "--- /dev/null\n" +
				"+++ x/app.go\n" +
				"@@ -0,0 +1 @@\n" +
				"+package main\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "swapped_b_and_a_prefixes",
			patch: "--- b/app.go\n" +
				"+++ a/app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "bare_relative_paths",
			patch: "--- app.go\n" +
				"+++ app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "absolute_header_path",
			patch: "--- /etc/passwd\n" +
				"+++ b/app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "malformed_diff_git_x_y",
			patch: "diff --git x/app.go y/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "malformed_diff_git_single_side",
			patch: "diff --git a/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "rename_to_vcs_metadata",
			patch: "diff --git a/app.go b/app.go\n" +
				"rename from app.go\n" +
				"rename to .git/hooks/pre-commit\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.PolicyBlocked,
		},
		{
			name: "rename_to_empty",
			patch: "diff --git a/app.go b/app.go\n" +
				"rename to \n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.WorkspacePathForbidden,
		},
		{
			name: "hunk_count_int_overflow",
			patch: "diff --git a/app.go b/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1,999999999999999999999999999 +1,1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.InvalidRequest,
		},
		{
			name: "hunk_start_int_overflow",
			patch: "diff --git a/app.go b/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -999999999999999999999999999,1 +1,1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.InvalidRequest,
		},
		{
			name: "malformed_hunk_header",
			patch: "diff --git a/app.go b/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -abc +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.InvalidRequest,
		},
		{
			name: "truncated_hunk_old_rem_gt_zero",
			patch: "diff --git a/app.go b/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1,3 +1,1 @@\n" +
				"-line1\n" +
				"+line1b\n",
			wantErr: errno.InvalidRequest,
		},
		{
			name: "truncated_hunk_new_rem_gt_zero",
			patch: "diff --git a/app.go b/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1,1 +1,3 @@\n" +
				"-line1\n" +
				"+line1b\n",
			wantErr: errno.InvalidRequest,
		},
		{
			name: "c_quoted_path_hard_blocked",
			patch: "diff --git \"a/hello world.txt\" \"b/hello world.txt\"\n" +
				"--- \"a/hello world.txt\"\n" +
				"+++ \"b/hello world.txt\"\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantErr: errno.PolicyBlocked,
		},
	}

	for _, tc := range rejectCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, pErr := git.ValidateAndNormalizePatch(repoDir, tc.patch); !errors.Is(pErr, tc.wantErr) {
				t.Fatalf("ValidateAndNormalizePatch(%s) err = %v, want %v", tc.name, pErr, tc.wantErr)
			}
		})
	}

	acceptCases := []struct {
		name  string
		patch string
	}{
		{
			name: "standard_ab_modify",
			patch: "diff --git a/app.go b/app.go\n" +
				"--- a/app.go\n" +
				"+++ b/app.go\n" +
				"@@ -1,2 +1,2 @@\n" +
				" package main\n" +
				"-old\n" +
				"+new\n",
		},
		{
			name: "spaces_and_unicode_unquoted",
			patch: "diff --git a/中文 目录/hello world.md b/中文 目录/hello world.md\n" +
				"--- a/中文 目录/hello world.md\t2026-12-15 10:00:00\n" +
				"+++ b/中文 目录/hello world.md\t2026-12-15 10:01:00\n" +
				"@@ -1 +1 @@\n" +
				"-旧内容\n" +
				"+新内容\n",
		},
		{
			name: "add_file_from_dev_null",
			patch: "diff --git a/new file.txt b/new file.txt\n" +
				"new file mode 100644\n" +
				"--- /dev/null\n" +
				"+++ b/new file.txt\n" +
				"@@ -0,0 +1,2 @@\n" +
				"+line1\n" +
				"+line2\n",
		},
		{
			name: "delete_file_to_dev_null",
			patch: "diff --git a/app.go b/app.go\n" +
				"deleted file mode 100644\n" +
				"--- a/app.go\n" +
				"+++ /dev/null\n" +
				"@@ -1,1 +0,0 @@\n" +
				"-package main\n",
		},
	}

	for _, tc := range acceptCases {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			if _, pErr := git.ValidateAndNormalizePatch(repoDir, tc.patch); pErr != nil {
				t.Fatalf("ValidateAndNormalizePatch(%s) unexpected err: %v", tc.name, pErr)
			}
		})
	}
}

// TestWorkspaceLifecycleErrorGuards validates P0/P1 lifecycle safety fixes:
// fork_new_session explicit HTTP 501, assertWorktreeClean failing closed on
// non-zero git status exit, deleteBranch error propagation, and checkpoint
// update-ref error propagation.
func TestWorkspaceLifecycleErrorGuards(t *testing.T) {
	t.Parallel()
	ensureWorkspaceGoPoolPanicHandler()
	ctx := context.Background()
	db := openTestDB(t)
	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	initTestRepo(t, repoDir)

	seedBot(t, db, "bot_01GUARDAAAAAAAAAAAAAAAAA", "GuardA", "native", false)
	seedBot(t, db, "bot_01GUARDBBBBBBBBBBBBBBBBB", "GuardB", "claude_code", false)

	browser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{root}})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	svc := wssvc.NewService(wssvc.ServiceConfig{DB: db, Browser: browser})
	proj, err := svc.RegisterProject(ctx, repoDir, nil, ptrString("bot_01GUARDAAAAAAAAAAAAAAAAA"), "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	created, err := svc.CreateWorktree(ctx, proj.Id, wssvc.WorktreeCreateInput{
		Branch:       "feat/guard-check",
		CreateBranch: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	wid := created.Items[0].Id

	// 1. fork_new_session MUST return HTTP 422 common.validation_error instead of silently reusing sessions.
	_, err = svc.HandoverWorktree(ctx, wid, "bot_01GUARDBBBBBBBBBBBBBBBBB", nil, "fork_new_session", nil)
	appErr, ok := errno.AsError(err)
	if !ok || appErr.HTTPStatus() != http.StatusUnprocessableEntity || appErr.Code() != errno.ValidationError.Code {
		t.Fatalf("HandoverWorktree(fork_new_session) err = %v, want HTTP 422 %s", err, errno.ValidationError.Code)
	}

	// 2. DeleteWorktree with force=false MUST fail closed when git status exits non-zero.
	failStatusRunner := git.NewRunner(func(
		rCtx context.Context, argv []string, cwd string, envExtra map[string]string, stdin []byte, timeout time.Duration,
	) (git.CommandResult, error) {
		if slices.Contains(argv, "status") {
			return git.CommandResult{ReturnCode: 128, Stderr: []byte("fatal: not a git repository")}, nil
		}
		return git.DefaultSubprocessRunner(rCtx, argv, cwd, envExtra, stdin, timeout)
	})
	svcFailStatus := wssvc.NewService(wssvc.ServiceConfig{DB: db, Browser: browser, GitRunner: failStatusRunner})
	if delErr := svcFailStatus.DeleteWorktree(ctx, wid, false, false); delErr == nil {
		t.Fatal("DeleteWorktree(force=false) succeeded despite non-zero git status exit")
	}

	// 3. CreateCheckpoint MUST fail when git update-ref fails.
	failUpdateRefRunner := git.NewRunner(func(
		rCtx context.Context, argv []string, cwd string, envExtra map[string]string, stdin []byte, timeout time.Duration,
	) (git.CommandResult, error) {
		if slices.Contains(argv, "update-ref") {
			return git.CommandResult{ReturnCode: 128, Stderr: []byte("fatal: cannot lock ref")}, nil
		}
		return git.DefaultSubprocessRunner(rCtx, argv, cwd, envExtra, stdin, timeout)
	})
	svcFailRef := wssvc.NewService(wssvc.ServiceConfig{DB: db, Browser: browser, GitRunner: failUpdateRefRunner})
	if _, cpErr := svcFailRef.CreateCheckpoint(ctx, wid, "snap", nil); cpErr == nil {
		t.Fatal("CreateCheckpoint succeeded despite git update-ref failure")
	}

	// 4. DeleteWorktree(deleteBranch=true, force=false) MUST propagate git branch -d failure on unmerged branch.
	if err := os.WriteFile(filepath.Join(created.Items[0].Path, "unmerged.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatalf("write unmerged.txt: %v", err)
	}
	runGitTest(t, created.Items[0].Path, "add", "unmerged.txt")
	runGitTest(t, created.Items[0].Path, "commit", "-m", "feat: unmerged commit")
	if delErr := svc.DeleteWorktree(ctx, wid, false, true); delErr == nil {
		t.Fatal("DeleteWorktree(deleteBranch=true, force=false) silently ignored unmerged branch deletion failure")
	}
}

func ptrString(s string) *string { return &s }

func TestProjectArchiveRootPathReuseAndUnarchiveConflict(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	rootReal, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	projDir := filepath.Join(rootReal, "reusable-proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	browser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	defer browser.Close()
	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
	})

	proj1, err := svc.RegisterProject(ctx, projDir, ptrString("First"), nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject proj1: %v", err)
	}
	if _, err := svc.RegisterProject(ctx, projDir, ptrString("Dup"), nil, "local"); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected errno.Conflict for duplicate active root_path, got %v", err)
	}

	if _, err := svc.ArchiveProject(ctx, proj1.Id, nil); err != nil {
		t.Fatalf("ArchiveProject proj1: %v", err)
	}

	// Archived project's root_path can be immediately re-registered with a new primary worktree.
	proj2, err := svc.RegisterProject(ctx, projDir, ptrString("Second"), nil, "local")
	if err != nil || proj2.Id == proj1.Id {
		t.Fatalf("expected root_path reusable after ArchiveProject, got (%+v, %v)", proj2, err)
	}

	// Unarchiving proj1 while proj2 holds the active root_path must return errno.Conflict.
	if _, err := svc.UnarchiveProject(ctx, proj1.Id, nil); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected errno.Conflict on UnarchiveProject collision, got %v", err)
	}

	// Once proj2 is archived, unarchiving proj1 restores cleanly.
	if _, err := svc.ArchiveProject(ctx, proj2.Id, nil); err != nil {
		t.Fatalf("ArchiveProject proj2: %v", err)
	}
	restored, err := svc.UnarchiveProject(ctx, proj1.Id, nil)
	if err != nil || restored.Id != proj1.Id {
		t.Fatalf("UnarchiveProject proj1 after proj2 archived: (%+v, %v)", restored, err)
	}
}

func TestCreateWorktreesAvoidsExistingDBPathWhenDiskDirRemoved(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	rootReal, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	repoDir := filepath.Join(rootReal, "wt-collision-repo")
	initTestRepo(t, repoDir)

	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	browser, err := wssvc.NewDirectoryBrowser(wssvc.DirectoryBrowserConfig{AllowedBrowseRoots: []string{rootReal}})
	if err != nil {
		t.Fatalf("NewDirectoryBrowser: %v", err)
	}
	defer browser.Close()

	svc := wssvc.NewService(wssvc.ServiceConfig{
		DB:               db,
		Browser:          browser,
		WorktreesBaseDir: filepath.Join(rootReal, ".wt-store"),
	})
	proj, err := svc.RegisterProject(ctx, repoDir, ptrString("WT Collision Repo"), nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}

	first, err := svc.CreateWorktree(ctx, proj.Id, wssvc.WorktreeCreateInput{
		Branch:       "feat/stale-dir",
		CreateBranch: true,
	})
	if err != nil || len(first.Items) != 1 {
		t.Fatalf("CreateWorktree #1: (%+v, %v)", first, err)
	}
	firstPath := first.Items[0].Path

	// Simulate an out-of-band disk deletion + git worktree prune while the DB
	// row still holds firstPath under UNIQUE(project_id, path).
	if err := os.RemoveAll(firstPath); err != nil {
		t.Fatalf("RemoveAll(%s): %v", firstPath, err)
	}
	runGitTest(t, repoDir, "worktree", "prune")

	// Reopening the same branch must skip the DB-occupied path and allocate a
	// fresh suffixed directory instead of failing with a 500 UNIQUE constraint error.
	second, err := svc.CreateWorktree(ctx, proj.Id, wssvc.WorktreeCreateInput{
		Branch:       "feat/stale-dir",
		CreateBranch: false,
	})
	if err != nil || len(second.Items) != 1 {
		t.Fatalf("CreateWorktree #2 after disk removal: (%+v, %v)", second, err)
	}
	if second.Items[0].Path == firstPath {
		t.Fatalf("expected second worktree path != occupied DB path %q", firstPath)
	}
	if !strings.HasSuffix(filepath.Base(second.Items[0].Path), "-2") {
		t.Fatalf("expected suffixed worktree basename ending in -2, got %q", second.Items[0].Path)
	}
}
