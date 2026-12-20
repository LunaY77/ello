package workbench

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func TestScratchDirForUsesHashedSafefsLayout(t *testing.T) {
	home := t.TempDir()
	svc := NewService(ServiceConfig{ElloHome: home})

	want := safefs.ScratchDirFor(svc.elloHome, "../../etc/passwd")
	got := svc.ScratchDirFor("../../etc/passwd")
	if got != want {
		t.Fatalf("ScratchDirFor = %q, want %q", got, want)
	}
	if strings.Contains(got, "..") || !strings.HasPrefix(got, filepath.Join(svc.elloHome, "chat-scratch")+string(filepath.Separator)) {
		t.Fatalf("ScratchDirFor escaped chat-scratch: %q", got)
	}
	for _, blank := range []string{"", "   ", "\t\n"} {
		if res := svc.ScratchDirFor(blank); res != "" {
			t.Fatalf("default ScratchDirFor(%q) = %q, want empty string", blank, res)
		}
	}

	// Custom ScratchBaseDir must NEVER return the shared parent directory for
	// empty/whitespace session IDs, and must work even when ElloHome is empty.
	customBase := t.TempDir()
	customSvc := NewService(ServiceConfig{ScratchBaseDir: customBase})
	customSvc.elloHome = ""
	for _, blank := range []string{"", "   ", "\t"} {
		if res := customSvc.ScratchDirFor(blank); res != "" {
			t.Fatalf("custom ScratchDirFor(%q) = %q (must not leak shared base %q)", blank, res, customBase)
		}
	}
	validCustom := customSvc.ScratchDirFor("sess_custom_1")
	expectedLeaf := filepath.Base(safefs.ScratchDirFor(customBase, "sess_custom_1"))
	wantCustom := filepath.Join(customBase, expectedLeaf)
	if validCustom != wantCustom {
		t.Fatalf("custom ScratchDirFor(sess_custom_1) = %q, want %q", validCustom, wantCustom)
	}
}

func TestProbeHTTPURLBlocksSSRFAndAllowsLoopback(t *testing.T) {
	blocked := []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1:8080/health",
		"https://example.com/ready",
		"http://user:pass@127.0.0.1:8080/",
		"http://127.0.0.1:8080/#frag",
		"ftp://127.0.0.1/file",
	}
	for _, raw := range blocked {
		if _, err := resolveProbeHTTPURL(raw, nil); err == nil {
			t.Fatalf("resolveProbeHTTPURL(%q) unexpectedly succeeded", raw)
		}
		if err := validateLoopbackProbeURL(raw); err == nil {
			t.Fatalf("validateLoopbackProbeURL(%q) unexpectedly succeeded", raw)
		}
	}

	port := 5173
	for _, allowed := range []string{
		"http://127.0.0.1:5173/health",
		"http://localhost:3000/",
		"http://[::1]:8080/ready",
		"/health",
	} {
		if _, err := resolveProbeHTTPURL(allowed, &port); err != nil {
			t.Fatalf("resolveProbeHTTPURL(%q) unexpected error: %v", allowed, err)
		}
	}
}

func TestBoundedTailBufferAndANSIStrip(t *testing.T) {
	buf := newBoundedTailBuffer(64)
	buf.write(bytes.Repeat([]byte("A"), 50))
	buf.write(bytes.Repeat([]byte("B"), 50))
	if buf.length() != 64 {
		t.Fatalf("boundedTailBuffer len = %d, want 64", buf.length())
	}
	if !bytes.Equal(buf.bytes(), append(bytes.Repeat([]byte("A"), 14), bytes.Repeat([]byte("B"), 50)...)) {
		t.Fatalf("unexpected tail bytes: %q", string(buf.bytes()))
	}

	// Verify charmbracelet/x/ansi strips CSI colors and OSC title sequences cleanly.
	styled := []byte("\x1b]0;dev-server\x07\x1b[32mREADY_OK\x1b[0m on :5173\n")
	if got := matchOutputPattern(styled, regexp.MustCompile(`READY_OK on :5173`)); got != "READY_OK on :5173" {
		t.Fatalf("matchOutputPattern = %q, want READY_OK on :5173", got)
	}
}

func TestLookupCallerScopeRowsPropagatesDBError(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "closed.db")
	db, err := dal.Open(context.Background(), dal.Options{Path: dbPath})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close DB: %v", err)
	}

	svc := NewService(ServiceConfig{DB: db, ElloHome: t.TempDir()})
	_, _, _, scopeErr := svc.lookupCallerScopeRows(context.Background(), CallerScope{
		SessionID: "sess_1",
		BotID:     "bot_1",
	}, "")
	if scopeErr == nil {
		t.Fatal("expected lookupCallerScopeRows to propagate closed-DB error instead of swallowing it")
	}
}

func TestFileOpenErrorsIncludeAllowedRootHints(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "wb-hints.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	projDir := filepath.Join(tmp, "proj-wt")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatalf("mkdir projDir: %v", err)
	}
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_hint", Name: "hint-bot", NameKey: "hint-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Project{
		ID: "proj_hint", Name: "hint-proj", RootPath: projDir, IsGitRepo: 0, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.Create(&model.Worktree{
		ID: "wt_hint", ProjectID: "proj_hint", Path: projDir, Branch: "main", IsPrimary: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: "sess_unbound", SessionKind: "home", BotID: "bot_hint", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed unbound session: %v", err)
	}
	wtID := "wt_hint"
	projID := "proj_hint"
	if err := db.WriterDB.Create(&model.Session{
		ID: "sess_bound", SessionKind: "project", BotID: "bot_hint", ProjectID: &projID, WorktreeID: &wtID, HarnessID: "native", Title: "Bound", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bound session: %v", err)
	}

	redactor := eventbus.NewSecretRedactor()
	svc := NewService(ServiceConfig{DB: db, ElloHome: tmp, Redactor: redactor})

	// 1. Unbound worktree calling FileOpen("AGENTS.md") -> RESOURCE_NOT_FOUND with allowed roots & worktree_bound=false.
	_, err = svc.FileOpen(ctx, CallerScope{
		RunID:     "run_u1",
		SessionID: "sess_unbound",
		BotID:     "bot_hint",
	}, SpaceFileOpenRequest{Path: "AGENTS.md"})
	if !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected ResourceNotFound for unbound AGENTS.md, got %v", err)
	}
	var nfErr errno.ErrNo
	if !errors.As(err, &nfErr) {
		t.Fatalf("expected errno.ErrNo, got %T", err)
	}
	if nfErr.Details["worktree_bound"] != "false" || nfErr.Details["workspace_root"] == "" || nfErr.Details["scratch_dir"] == "" {
		t.Fatalf("missing root hints in ResourceNotFound details: %+v", nfErr.Details)
	}
	if !strings.Contains(nfErr.Message, "worktree_bound=false") || !strings.Contains(nfErr.Message, nfErr.Details["workspace_root"]) {
		t.Fatalf("ResourceNotFound message missing root hints: %q", nfErr.Message)
	}

	// 2. Escaping path -> WORKBENCH_PATH_FORBIDDEN with allowed roots & worktree_bound=true.
	_, err = svc.FileOpen(ctx, CallerScope{
		RunID:      "run_b1",
		SessionID:  "sess_bound",
		BotID:      "bot_hint",
		ProjectID:  "proj_hint",
		WorktreeID: "wt_hint",
	}, SpaceFileOpenRequest{Path: "../outside-secret.txt"})
	if !errors.Is(err, errno.WorkbenchPathForbidden) {
		t.Fatalf("expected WorkbenchPathForbidden for escaping path, got %v", err)
	}
	var fbErr errno.ErrNo
	if !errors.As(err, &fbErr) {
		t.Fatalf("expected errno.ErrNo, got %T", err)
	}
	if fbErr.Details["worktree_bound"] != "true" || fbErr.Details["workspace_root"] == "" || fbErr.Details["scratch_dir"] == "" {
		t.Fatalf("missing root hints in WorkbenchPathForbidden details: %+v", fbErr.Details)
	}
	if !strings.Contains(fbErr.Message, "worktree_bound=true") || !strings.Contains(fbErr.Message, fbErr.Details["workspace_root"]) || !strings.Contains(fbErr.Message, fbErr.Details["scratch_dir"]) {
		t.Fatalf("WorkbenchPathForbidden message missing root hints: %q", fbErr.Message)
	}
}

func TestManagedWorktreeLocalHTMLPreviewSecurity(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	userHome := filepath.Join(tmp, "user-home")
	elloHome := filepath.Join(tmp, "ello-home")
	outsideDir := filepath.Join(tmp, "external-repo")
	outsideEvilDir := filepath.Join(tmp, "outside-secret")
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("ELLO_HOME", elloHome)

	managedWT := filepath.Join(elloHome, "worktrees", "proj_managed", "feat-preview-root")
	otherWT := filepath.Join(elloHome, "worktrees", "proj_managed", "other-branch-root")
	botDir := filepath.Join(elloHome, "bots", "bot_wt")
	botWorkspace := filepath.Join(botDir, "workspace")
	runDir := filepath.Join(elloHome, "run")
	for _, d := range []string{
		userHome,
		filepath.Join(managedWT, "sub"),
		otherWT,
		botWorkspace,
		runDir,
		outsideDir,
		outsideEvilDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	writeTestFile := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	managedHTML := filepath.Join(managedWT, "preview.html")
	managedNestedHTML := filepath.Join(managedWT, "sub", "index.html")
	otherWTHTML := filepath.Join(otherWT, "other.html")
	topWorktreesHTML := filepath.Join(elloHome, "worktrees", "top.html")
	projLevelHTML := filepath.Join(elloHome, "worktrees", "proj_managed", "proj.html")
	botEvilHTML := filepath.Join(botDir, "evil.html")
	botWSHTML := filepath.Join(botWorkspace, "ws-evil.html")
	runEvilHTML := filepath.Join(runDir, "run-evil.html")
	externalHTML := filepath.Join(outsideDir, "preview.html")
	outsideEvilHTML := filepath.Join(outsideEvilDir, "secret.html")
	elloDB := filepath.Join(elloHome, "ello.db")
	elloDBWal := filepath.Join(elloHome, "ello.db-wal")
	apiToken := filepath.Join(elloHome, "api.token")
	serverIdentity := filepath.Join(elloHome, "server_identity.json")

	writeTestFile(managedHTML, "<h1>managed preview</h1>")
	writeTestFile(managedNestedHTML, "<h1>nested preview</h1>")
	writeTestFile(otherWTHTML, "<h1>other worktree</h1>")
	writeTestFile(topWorktreesHTML, "<h1>top worktrees</h1>")
	writeTestFile(projLevelHTML, "<h1>proj level</h1>")
	writeTestFile(botEvilHTML, "<h1>bot evil</h1>")
	writeTestFile(botWSHTML, "<h1>bot ws evil</h1>")
	writeTestFile(runEvilHTML, "<h1>run evil</h1>")
	writeTestFile(externalHTML, "<h1>external preview</h1>")
	writeTestFile(outsideEvilHTML, "<h1>outside evil</h1>")
	writeTestFile(elloDB, "sqlite")
	writeTestFile(elloDBWal, "sqlite-wal")
	writeTestFile(apiToken, "secret-token")
	writeTestFile(serverIdentity, "{}")

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "wb-managed-html.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_wt", Name: "wt-bot", NameKey: "wt-bot", DefaultHarnessID: "native", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Project{
		ID: "proj_managed", Name: "managed-proj", RootPath: outsideDir, IsGitRepo: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	for _, wt := range []model.Worktree{
		{ID: "wt_managed", ProjectID: "proj_managed", Path: managedWT, Branch: "feat/preview", IsPrimary: 0, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "wt_other", ProjectID: "proj_managed", Path: otherWT, Branch: "feat/other", IsPrimary: 0, Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "wt_external", ProjectID: "proj_managed", Path: outsideDir, Branch: "main", IsPrimary: 1, Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&wt).Error; err != nil {
			t.Fatalf("seed worktree %s: %v", wt.ID, err)
		}
	}
	projID := "proj_managed"
	wtManagedID := "wt_managed"
	wtExternalID := "wt_external"
	for _, sess := range []model.Session{
		{ID: "sess_managed", SessionKind: "project", BotID: "bot_wt", ProjectID: &projID, WorktreeID: &wtManagedID, HarnessID: "native", Title: "Managed", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "sess_external", SessionKind: "project", BotID: "bot_wt", ProjectID: &projID, WorktreeID: &wtExternalID, HarnessID: "native", Title: "External", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "sess_unbound_wt", SessionKind: "home", BotID: "bot_wt", HarnessID: "native", Title: "Home", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterDB.Create(&sess).Error; err != nil {
			t.Fatalf("seed session %s: %v", sess.ID, err)
		}
	}

	svc := NewService(ServiceConfig{DB: db, ElloHome: elloHome, Redactor: eventbus.NewSecretRedactor()})

	managedCaller := CallerScope{
		RunID:      "run_m1",
		SessionID:  "sess_managed",
		BotID:      "bot_wt",
		ProjectID:  "proj_managed",
		WorktreeID: "wt_managed",
	}
	externalCaller := CallerScope{
		RunID:      "run_e1",
		SessionID:  "sess_external",
		BotID:      "bot_wt",
		ProjectID:  "proj_managed",
		WorktreeID: "wt_external",
	}
	unboundCaller := CallerScope{
		RunID:     "run_u1",
		SessionID: "sess_unbound_wt",
		BotID:     "bot_wt",
	}

	// Positive cases: managed $ELLO_HOME/worktrees/<proj>/<wt> HTML preview via BrowserOpen and FileOpen.
	for _, target := range []string{"preview.html", "sub/index.html", managedHTML, localPathToFileURI(managedHTML)} {
		res, openErr := svc.BrowserOpen(ctx, managedCaller, SpaceBrowserOpenRequest{URL: target})
		if openErr != nil {
			t.Fatalf("BrowserOpen(%q) in managed worktree failed: %v", target, openErr)
		}
		if !res.OK || res.TabKind != "browser" || !strings.HasPrefix(res.URL, "file://") {
			t.Fatalf("BrowserOpen(%q) unexpected response: %+v", target, res)
		}
	}
	fileRes, err := svc.FileOpen(ctx, managedCaller, SpaceFileOpenRequest{Path: "preview.html"})
	if err != nil {
		t.Fatalf("FileOpen(preview.html) in managed worktree failed: %v", err)
	}
	if !fileRes.OK || fileRes.TabKind != "browser" || fileRes.URL == nil || !strings.HasPrefix(*fileRes.URL, "file://") {
		t.Fatalf("FileOpen(preview.html) unexpected response: %+v", fileRes)
	}

	// Positive case: external project worktree outside ELLO_HOME continues to work.
	extRes, err := svc.BrowserOpen(ctx, externalCaller, SpaceBrowserOpenRequest{URL: "preview.html"})
	if err != nil || !extRes.OK {
		t.Fatalf("BrowserOpen in external worktree failed: (%+v, %v)", extRes, err)
	}

	// Negative case: scratchDir HTML MUST remain rejected with ValidationError.
	scratchDir := svc.ScratchDirFor(managedCaller.SessionID)
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("mkdir scratchDir: %v", err)
	}
	scratchHTML := filepath.Join(scratchDir, "a.html")
	writeTestFile(scratchHTML, "<h1>scratch</h1>")
	if _, err := svc.BrowserOpen(ctx, managedCaller, SpaceBrowserOpenRequest{URL: scratchHTML}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("BrowserOpen(scratchDir/a.html) expected ValidationError, got %v", err)
	}

	// Negative cases: ELLO_HOME sensitive paths, bots/, run/, sibling worktree, and unbound session MUST fail.
	blockedViaManagedCaller := []string{
		botEvilHTML,
		botWSHTML,
		runEvilHTML,
		elloDB,
		elloDBWal,
		apiToken,
		serverIdentity,
		otherWTHTML,
		topWorktreesHTML,
		projLevelHTML,
		outsideEvilHTML,
		"../other-branch-root/other.html",
		"../../../bots/bot_wt/evil.html",
	}
	for _, target := range blockedViaManagedCaller {
		if _, err := svc.BrowserOpen(ctx, managedCaller, SpaceBrowserOpenRequest{URL: target}); err == nil {
			t.Fatalf("BrowserOpen(%q) unexpectedly allowed for managed caller", target)
		}
	}

	// Unbound session cannot preview local HTML inside bot workspace or managed worktree.
	for _, target := range []string{"ws-evil.html", botWSHTML, managedHTML} {
		if _, err := svc.BrowserOpen(ctx, unboundCaller, SpaceBrowserOpenRequest{URL: target}); err == nil {
			t.Fatalf("BrowserOpen(%q) unexpectedly allowed for unbound caller", target)
		}
	}

	// Stale/unknown WorktreeID (falls back to bots/<id>/workspace) MUST NOT bypass ELLO_HOME check.
	staleCaller := CallerScope{
		RunID:      "run_stale",
		SessionID:  "sess_unbound_wt",
		BotID:      "bot_wt",
		WorktreeID: "wt_deleted_missing",
	}
	if _, err := svc.BrowserOpen(ctx, staleCaller, SpaceBrowserOpenRequest{URL: "ws-evil.html"}); err == nil {
		t.Fatal("BrowserOpen unexpectedly allowed stale worktree fallback into bots/<id>/workspace")
	}

	// Direct invariant checks on assertBrowserLocalHTMLAllowed for shallow/misconfigured roots.
	directBlocked := []struct {
		name     string
		resolved string
		wtID     string
		wtRoot   string
	}{
		{name: "elloHome root as wtRoot", resolved: botEvilHTML, wtID: "wt_bad", wtRoot: elloHome},
		{name: "worktrees base as wtRoot", resolved: topWorktreesHTML, wtID: "wt_bad", wtRoot: filepath.Join(elloHome, "worktrees")},
		{name: "project dir without wt segment", resolved: projLevelHTML, wtID: "wt_bad", wtRoot: filepath.Join(elloHome, "worktrees", "proj_managed")},
		{name: "bots dir as wtRoot", resolved: botEvilHTML, wtID: "wt_bad", wtRoot: botDir},
		{name: "run dir as wtRoot", resolved: runEvilHTML, wtID: "wt_bad", wtRoot: runDir},
		{name: "unbound wtID with managed wtRoot", resolved: managedHTML, wtID: "", wtRoot: managedWT},
		{name: "sibling worktree escapes bound wtRoot", resolved: otherWTHTML, wtID: "wt_managed", wtRoot: managedWT},
		{name: "ello.db rejected", resolved: elloDB, wtID: "wt_managed", wtRoot: managedWT},
		{name: "api.token rejected", resolved: apiToken, wtID: "wt_managed", wtRoot: managedWT},
		{name: "server_identity.json rejected", resolved: serverIdentity, wtID: "wt_managed", wtRoot: managedWT},
	}
	for _, tc := range directBlocked {
		if err := svc.assertBrowserLocalHTMLAllowed(tc.resolved, scratchDir, tc.wtID, tc.wtRoot); err == nil {
			t.Fatalf("assertBrowserLocalHTMLAllowed(%s) unexpectedly succeeded", tc.name)
		}
	}

	// Symlink escape checks (skip cleanly only if OS denies symlink creation).
	symToBot := filepath.Join(managedWT, "escape_bot.html")
	if symErr := os.Symlink(botEvilHTML, symToBot); symErr == nil {
		symToOutside := filepath.Join(managedWT, "escape_outside.html")
		if err := os.Symlink(outsideEvilHTML, symToOutside); err != nil {
			t.Fatalf("symlink outside: %v", err)
		}
		symDirToRun := filepath.Join(managedWT, "escape_run_dir")
		if err := os.Symlink(runDir, symDirToRun); err != nil {
			t.Fatalf("symlink run dir: %v", err)
		}
		for _, escapeTarget := range []string{"escape_bot.html", "escape_outside.html", "escape_run_dir/run-evil.html"} {
			if _, err := svc.BrowserOpen(ctx, managedCaller, SpaceBrowserOpenRequest{URL: escapeTarget}); err == nil {
				t.Fatalf("BrowserOpen(%q) unexpectedly allowed symlink escape", escapeTarget)
			}
		}
		for _, directEscape := range []string{symToBot, symToOutside, filepath.Join(symDirToRun, "run-evil.html")} {
			if err := svc.assertBrowserLocalHTMLAllowed(directEscape, scratchDir, "wt_managed", managedWT); err == nil {
				t.Fatalf("assertBrowserLocalHTMLAllowed(%q) unexpectedly allowed symlink escape", directEscape)
			}
		}
	}
}

type recordingSessionPub struct {
	events []workbenchCommandPayload
}

func (r *recordingSessionPub) SubscriberCount(string) int { return 0 }

func (r *recordingSessionPub) PublishSessionEvent(_, _, _, _ string, payload any) {
	if p, ok := payload.(workbenchCommandPayload); ok {
		r.events = append(r.events, p)
	}
}

type recordingGlobalPub struct {
	events []workbenchCommandPayload
}

func (r *recordingGlobalPub) PublishNamed(eventName, _, _, _ string, _ *int64, payload any, _ map[string]string, _ int64) {
	if eventName != "workbench.command" {
		return
	}
	if p, ok := payload.(workbenchCommandPayload); ok {
		r.events = append(r.events, p)
	}
}

func TestWorkbenchGlobalBroadcastAndFourTierLeaseCleanupEvents(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	sessPub := &recordingSessionPub{}
	globPub := &recordingGlobalPub{}
	svc := NewService(ServiceConfig{
		ElloHome:         tmp,
		SessionPublisher: sessPub,
		GlobalPublisher:  globPub,
		Redactor:         eventbus.NewSecretRedactor(),
	})

	caller := CallerScope{
		RunID:     "run_wb_1",
		SessionID: "sess_wb_1",
		BotID:     "bot_wb_1",
	}
	ownerScope := workbenchOwnerScope(caller.BotID, caller.SessionID)

	// BrowserOpen must broadcast onto BOTH Session SSE and Global SSE.
	if _, err := svc.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL: "http://127.0.0.1:5173/",
	}); err != nil {
		t.Fatalf("BrowserOpen: %v", err)
	}
	if len(sessPub.events) != 1 || len(globPub.events) != 1 {
		t.Fatalf("expected 1 session + 1 global open_tab event, got (%d, %d)", len(sessPub.events), len(globPub.events))
	}
	if globPub.events[0].Action != "open_tab" || globPub.events[0].BotID != "bot_wb_1" || globPub.events[0].SessionID != "sess_wb_1" {
		t.Fatalf("unexpected global open_tab payload: %+v", globPub.events[0])
	}

	// Verify 4-tier ReclaimRun, ReclaimItem, ReclaimSession, and Cleanup emit cleanup_lease on both buses.
	runLease, err := svc.LeaseManager().CreateOrReuse(proc.LeaseSpec{
		Level:      proc.LeaseLevelRun,
		OwnerScope: ownerScope,
		SessionID:  caller.SessionID,
		RunID:      caller.RunID,
	})
	if err != nil {
		t.Fatalf("create run lease: %v", err)
	}
	itemLease, err := svc.LeaseManager().CreateOrReuse(proc.LeaseSpec{
		Level:      proc.LeaseLevelAcceptance,
		OwnerScope: ownerScope,
		SessionID:  caller.SessionID,
		RunID:      caller.RunID,
		ItemID:     "witem_wb_1",
	})
	if err != nil {
		t.Fatalf("create item lease: %v", err)
	}
	sessLease, err := svc.LeaseManager().CreateOrReuse(proc.LeaseSpec{
		Level:      proc.LeaseLevelSession,
		OwnerScope: ownerScope,
		SessionID:  caller.SessionID,
		RunID:      caller.RunID,
	})
	if err != nil {
		t.Fatalf("create session lease: %v", err)
	}
	manualLease, err := svc.LeaseManager().CreateOrReuse(proc.LeaseSpec{
		Level:      proc.LeaseLevelManual,
		OwnerScope: ownerScope,
		SessionID:  caller.SessionID,
		RunID:      caller.RunID,
	})
	if err != nil {
		t.Fatalf("create manual lease: %v", err)
	}

	svc.ReclaimRun(ctx, caller.RunID)
	svc.ReclaimItem(ctx, "witem_wb_1", "item_closed")
	svc.ReclaimSession(ctx, caller.SessionID, "session_closed")
	if _, err := svc.Cleanup(ctx, caller, SpaceCleanupRequest{LeaseID: manualLease.LeaseID}); err != nil {
		t.Fatalf("Cleanup manual lease: %v", err)
	}

	reclaimedOnGlobal := make(map[string]bool)
	for _, ev := range globPub.events {
		if ev.Action == "cleanup_lease" && ev.BotID == caller.BotID {
			reclaimedOnGlobal[ev.LeaseID] = true
		}
	}
	for _, wantID := range []string{runLease.LeaseID, itemLease.LeaseID, sessLease.LeaseID, manualLease.LeaseID} {
		if !reclaimedOnGlobal[wantID] {
			t.Fatalf("missing global cleanup_lease broadcast for %q (got %v)", wantID, reclaimedOnGlobal)
		}
	}
}
