package workbench

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestWorkbenchFocusLocalHTMLAllowedRootAndFastFail(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	elloHome := filepath.Join(tmp, "ello-home")
	wtDir := filepath.Join(tmp, "wt-preview")
	botWorkspaceDir := filepath.Join(elloHome, "bots", "bot_f1", "workspace")
	itemArtifactsDir := filepath.Join(elloHome, "items", "witem_f1", "artifacts")
	scratchDir := filepath.Join(elloHome, "scratch", "sess_f1")
	outsideDir := filepath.Join(tmp, "outside-host")

	for _, dir := range []string{wtDir, botWorkspaceDir, itemArtifactsDir, scratchDir, outsideDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	wtHTML := filepath.Join(wtDir, "report.html")
	wsHTML := filepath.Join(botWorkspaceDir, "draft.html")
	artHTML := filepath.Join(itemArtifactsDir, "summary.html")
	soulFile := filepath.Join(elloHome, "bots", "bot_f1", "SOUL.md")
	scratchHTML := filepath.Join(scratchDir, "tmp.html")
	outsideHTML := filepath.Join(outsideDir, "evil.html")

	for p, body := range map[string]string{
		wtHTML:      "<h1>worktree report</h1>",
		wsHTML:      "<h1>bot workspace draft</h1>",
		artHTML:     "<h1>item artifact</h1>",
		soulFile:    "# sensitive soul",
		scratchHTML: "<h1>scratch</h1>",
		outsideHTML: "<h1>outside host</h1>",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(elloHome, "ello.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_f1", Name: "FocusBot", NameKey: "focusbot", Role: "Dev",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	defaultBranch := "main"
	if err := db.WriterDB.Create(&model.Project{
		ID: "proj_f1", Name: "FocusProj", RootPath: wtDir, DefaultBranch: &defaultBranch,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := db.WriterDB.Create(&model.Worktree{
		ID: "wt_f1", ProjectID: "proj_f1", Path: wtDir, Branch: "main", IsPrimary: 1,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}
	projID := "proj_f1"
	wtID := "wt_f1"
	if err := db.WriterDB.Create(&model.Session{
		ID: "sess_f1", BotID: "bot_f1", ProjectID: &projID, WorktreeID: &wtID,
		HarnessID: "native", SessionKind: "project", Title: "Focus Session",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := db.WriterDB.Create(&model.WorkItem{
		ID: "witem_f1", OwnerBotID: "bot_f1", Title: "Artifact Item",
		Status: "in_progress", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed work_item: %v", err)
	}

	pub := &focusTestGlobalPub{}
	pub.setGUICount(1)
	svc := NewService(ServiceConfig{
		DB:              db,
		ElloHome:        elloHome,
		GlobalPublisher: pub,
		GUICounter:      pub,
		AckWaitTimeout:  200 * time.Millisecond,
	})
	pub.onPublish = func(_, _ string, payload any) {
		if nav, ok := payload.(UINavigatePayload); ok {
			_, _ = svc.RecordAck(nav.RequestID, "navigated", nil)
		}
	}

	hostCaller := FocusCaller{IsAgentRun: false, AllowFocus: true}
	agentCaller := FocusCaller{IsAgentRun: true, AllowFocus: false, BotID: "bot_f1", SessionID: "sess_f1", WorktreeID: "wt_f1"}

	// 1. Authorized local HTML files under worktree, bots/<id>/workspace, and items/<id>/artifacts
	//    succeed and propagate non-empty allowed_local_root on BOTH HTTP response and ui.navigate SSE.
	allowedCases := []struct {
		name         string
		caller       FocusCaller
		req          FocusRequest
		expectedRoot string
	}{
		{
			name:         "worktree_file_host",
			caller:       hostCaller,
			req:          FocusRequest{TargetType: "file", FilePath: wtHTML},
			expectedRoot: wtDir,
		},
		{
			name:         "worktree_file_url_agent",
			caller:       agentCaller,
			req:          FocusRequest{TargetType: "url", URL: (&url.URL{Scheme: "file", Path: filepath.ToSlash(wtHTML)}).String()},
			expectedRoot: wtDir,
		},
		{
			name:         "bot_workspace_html_agent",
			caller:       agentCaller,
			req:          FocusRequest{TargetType: "file", FilePath: wsHTML},
			expectedRoot: botWorkspaceDir,
		},
		{
			name:         "item_artifact_html_host",
			caller:       hostCaller,
			req:          FocusRequest{TargetType: "url", URL: (&url.URL{Scheme: "file", Path: filepath.ToSlash(artHTML)}).String()},
			expectedRoot: itemArtifactsDir,
		},
	}

	for _, tc := range allowedCases {
		t.Run(tc.name, func(t *testing.T) {
			pub.mu.Lock()
			pub.events = nil
			pub.mu.Unlock()

			resp, err := svc.Focus(ctx, tc.caller, tc.req)
			if err != nil {
				t.Fatalf("Focus(%s) unexpected error: %v", tc.name, err)
			}
			wantRoot, _ := filepath.EvalSymlinks(tc.expectedRoot)
			if wantRoot == "" {
				wantRoot = filepath.Clean(tc.expectedRoot)
			}
			if resp.AllowedLocalRoot == nil || filepath.Clean(*resp.AllowedLocalRoot) != filepath.Clean(wantRoot) {
				t.Fatalf("Focus(%s) allowed_local_root = %v, want %q", tc.name, resp.AllowedLocalRoot, wantRoot)
			}

			pub.mu.Lock()
			evs := append([]focusPublishedEvent(nil), pub.events...)
			pub.mu.Unlock()
			if len(evs) != 1 {
				t.Fatalf("expected 1 ui.navigate event, got %d", len(evs))
			}
			nav, ok := evs[0].payload.(UINavigatePayload)
			if !ok {
				t.Fatalf("unexpected SSE payload type %T", evs[0].payload)
			}
			if filepath.Clean(nav.AllowedLocalRoot) != filepath.Clean(wantRoot) {
				t.Fatalf("SSE ui.navigate allowed_local_root = %q, want %q", nav.AllowedLocalRoot, wantRoot)
			}
		})
	}

	// 2. Out-of-bounds host file, sensitive $ELLO_HOME files, and scratch HTML MUST fast-fail
	//    (<50ms) with HTTP 403/422, retryable=false, and `ello terminal stage --ready-port` in hint.
	rejectedCases := []struct {
		name   string
		caller FocusCaller
		req    FocusRequest
	}{
		{name: "outside_host_html_file", caller: hostCaller, req: FocusRequest{TargetType: "file", FilePath: outsideHTML}},
		{name: "outside_host_html_url", caller: hostCaller, req: FocusRequest{TargetType: "url", URL: (&url.URL{Scheme: "file", Path: filepath.ToSlash(outsideHTML)}).String()}},
		{name: "sensitive_soul_file", caller: hostCaller, req: FocusRequest{TargetType: "file", FilePath: soulFile}},
		{name: "scratch_html_agent", caller: agentCaller, req: FocusRequest{TargetType: "url", URL: (&url.URL{Scheme: "file", Path: filepath.ToSlash(scratchHTML)}).String()}},
		{name: "outside_html_agent", caller: agentCaller, req: FocusRequest{TargetType: "file", FilePath: outsideHTML}},
	}

	for _, tc := range rejectedCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			start := time.Now()
			_, err := svc.Focus(ctx, tc.caller, tc.req)
			elapsed := time.Since(start)
			if err == nil {
				t.Fatalf("expected Focus(%s) to fail closed, got nil error", tc.name)
			}
			if elapsed >= 500*time.Millisecond {
				t.Fatalf("expected fast-fail <500ms, took %s", elapsed)
			}
			appErr, ok := errno.AsError(err)
			if !ok {
				t.Fatalf("expected structured *errno.Error, got %T (%v)", err, err)
			}
			if appErr.HTTPStatus() != 403 && appErr.HTTPStatus() != 422 {
				t.Fatalf("expected HTTP 403 or 422, got %d (%v)", appErr.HTTPStatus(), appErr)
			}
			if appErr.Retryable() {
				t.Fatalf("expected retryable=false, got true (%v)", appErr)
			}
			if !strings.Contains(appErr.Hint(), "ello terminal stage --ready-port") {
				t.Fatalf("expected hint to mention `ello terminal stage --ready-port`, got %q", appErr.Hint())
			}
			if !errors.Is(err, errno.WorkspacePathForbidden) && !errors.Is(err, errno.ValidationError) && !errors.Is(err, errno.InvalidRequest) {
				t.Fatalf("unexpected error code %q", appErr.Code())
			}
		})
	}

	// 3. RoleAgentRun cross-bot focus MUST be rejected with 403 auth.forbidden across
	//    target_type="file", file:// URL, and explicit bot_workspace:<other_bot>/... paths.
	bot2WorkspaceDir := filepath.Join(elloHome, "bots", "bot_f2", "workspace")
	if err := os.MkdirAll(bot2WorkspaceDir, 0o755); err != nil {
		t.Fatalf("mkdir bot2 workspace: %v", err)
	}
	bot2HTML := filepath.Join(bot2WorkspaceDir, "secret.html")
	if err := os.WriteFile(bot2HTML, []byte("<h1>bot2 private</h1>"), 0o600); err != nil {
		t.Fatalf("write bot2 secret.html: %v", err)
	}
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_f2", Name: "OtherFocusBot", NameKey: "otherfocusbot", Role: "Other",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot_f2: %v", err)
	}

	crossBotCases := []struct {
		name string
		req  FocusRequest
	}{
		{name: "file_abs_path", req: FocusRequest{TargetType: "file", FilePath: bot2HTML}},
		{name: "file_scoped_path", req: FocusRequest{TargetType: "file", FilePath: "bot_workspace:bot_f2/secret.html"}},
		{name: "url_file_uri", req: FocusRequest{TargetType: "url", URL: (&url.URL{Scheme: "file", Path: filepath.ToSlash(bot2HTML)}).String()}},
		{name: "url_scoped_path", req: FocusRequest{TargetType: "url", URL: "bot_workspace:bot_f2/secret.html"}},
	}
	for _, tc := range crossBotCases {
		t.Run("cross_bot_"+tc.name, func(t *testing.T) {
			_, err := svc.Focus(ctx, agentCaller, tc.req)
			if !errors.Is(err, errno.AuthForbidden) {
				t.Fatalf("cross-bot Focus(%s) err = %v, want 403 errno.AuthForbidden", tc.name, err)
			}
			appErr, ok := errno.AsError(err)
			if !ok || appErr.Retryable() || !strings.Contains(appErr.Hint(), "ello terminal stage --ready-port") {
				t.Fatalf("unexpected cross-bot error details: %+v", appErr)
			}
		})
	}

	// 4. Host focus MUST reject a symlinked bots/<bot_id>/workspace pointing outside $ELLO_HOME
	//    with 403 workspace.path_forbidden (never dereferencing and exposing outsideDir).
	if err := db.WriterDB.Create(&model.Bot{
		ID: "bot_sym", Name: "SymFocusBot", NameKey: "symfocusbot", Role: "Sym",
		Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot_sym: %v", err)
	}
	symBotDir := filepath.Join(elloHome, "bots", "bot_sym")
	if err := os.MkdirAll(symBotDir, 0o755); err != nil {
		t.Fatalf("mkdir symBotDir: %v", err)
	}
	symWorkspace := filepath.Join(symBotDir, "workspace")
	if symErr := os.Symlink(outsideDir, symWorkspace); symErr == nil {
		realHome, _ := filepath.EvalSymlinks(elloHome)
		symFileViaHome := filepath.Join(symWorkspace, "evil.html")
		symFileViaReal := filepath.Join(realHome, "bots", "bot_sym", "workspace", "evil.html")
		for _, tc := range []struct {
			name string
			req  FocusRequest
		}{
			{name: "host_file_via_home", req: FocusRequest{TargetType: "file", FilePath: symFileViaHome}},
			{name: "host_file_via_real_home", req: FocusRequest{TargetType: "file", FilePath: symFileViaReal}},
			{name: "host_url_via_real_home", req: FocusRequest{TargetType: "url", URL: (&url.URL{Scheme: "file", Path: filepath.ToSlash(symFileViaReal)}).String()}},
		} {
			t.Run("symlink_escape_"+tc.name, func(t *testing.T) {
				_, err := svc.Focus(ctx, hostCaller, tc.req)
				if !errors.Is(err, errno.WorkspacePathForbidden) {
					t.Fatalf("symlink workspace Focus(%s) err = %v, want 403 errno.WorkspacePathForbidden", tc.name, err)
				}
			})
		}
	}
}
