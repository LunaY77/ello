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
