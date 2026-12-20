package automation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/hub"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type recordedRunnerCall struct {
	Argv  []string
	Stdin []byte
}

type fakeCommandRunner struct {
	mu      sync.Mutex
	calls   []recordedRunnerCall
	handler func(ctx context.Context, argv []string, stdin []byte) (browser.SubprocessResult, error)
	closed  bool
}

func (f *fakeCommandRunner) Run(ctx context.Context, argv []string, stdinData []byte, _ time.Duration) (browser.SubprocessResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedRunnerCall{
		Argv:  append([]string(nil), argv...),
		Stdin: append([]byte(nil), stdinData...),
	})
	h := f.handler
	f.mu.Unlock()
	if h != nil {
		return h(ctx, argv, stdinData)
	}
	return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"output":"done"}`}, nil
}

func (f *fakeCommandRunner) Close(_ context.Context) error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

type fakePeerConn struct {
	id     string
	hostID string
	closed bool
}

func (p *fakePeerConn) ID() string                              { return p.id }
func (p *fakePeerConn) DeviceID() string                        { return "dev_test" }
func (p *fakePeerConn) Role() string                            { return "local_admin" }
func (p *fakePeerConn) BoundHostID() string                     { return p.hostID }
func (p *fakePeerConn) SendJSON(_ context.Context, _ any) error { return nil }
func (p *fakePeerConn) Close(_ int, _ string) error             { p.closed = true; return nil }
func (p *fakePeerConn) IsClosed() bool                          { return p.closed }

type fakeHostDispatcher struct {
	reg      *hub.Registry
	mu       sync.Mutex
	callFunc func(ctx context.Context, hostID, method string, params any) (json.RawMessage, error)
	calls    []string
}

func newFakeHostDispatcher() *fakeHostDispatcher {
	return &fakeHostDispatcher{
		reg: hub.NewRegistry(protocol.DefaultConfig(), nil),
	}
}

func (d *fakeHostDispatcher) Registry() *hub.Registry { return d.reg }

func (d *fakeHostDispatcher) CallHost(ctx context.Context, hostID, method string, params any, _ time.Duration) (json.RawMessage, error) {
	d.mu.Lock()
	d.calls = append(d.calls, hostID+":"+method)
	fn := d.callFunc
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, hostID, method, params)
	}
	return json.RawMessage(`{"ok":true,"output":"desktop-ok"}`), nil
}

func (d *fakeHostDispatcher) registerHost(t *testing.T, hostID string, caps []protocol.Capability, cdpURL, platform string) {
	t.Helper()
	_, _, err := d.reg.Register(protocol.RegisterParams{
		HostID:       hostID,
		Capabilities: caps,
		CDPWSURL:     cdpURL,
		Platform:     platform,
		NodeKind:     protocol.NodeKindDesktop,
		Transport:    protocol.TransportDirect,
	}, &fakePeerConn{id: "conn_" + hostID, hostID: hostID})
	if err != nil {
		t.Fatalf("register host %s: %v", hostID, err)
	}
}

type fakeSecretResolver struct {
	secrets map[string]string
}

func (r fakeSecretResolver) Resolve(_ context.Context, ref ports.SecretRef) (string, error) {
	v, ok := r.secrets[ref.SecretRef]
	if !ok {
		return "", errors.New("secret not found")
	}
	return v, nil
}

type recordingRealtimePublisher struct {
	mu         sync.Mutex
	tabEvents  []browser.TabUpdatedEvent
	tabOps     []string
	cursorEvs  []browser.AgentCursorEvent
	handoffEvs []browser.HandoffRequiredEvent
}

func (p *recordingRealtimePublisher) PublishBrowserTabUpdated(_ context.Context, op string, payload browser.TabUpdatedEvent) {
	p.mu.Lock()
	p.tabEvents = append(p.tabEvents, payload)
	p.tabOps = append(p.tabOps, op)
	p.mu.Unlock()
}

func (p *recordingRealtimePublisher) PublishBrowserAgentCursor(_ context.Context, _ string, _ sse.HarnessID, _ *string, payload browser.AgentCursorEvent) {
	p.mu.Lock()
	p.cursorEvs = append(p.cursorEvs, payload)
	p.mu.Unlock()
}

func (p *recordingRealtimePublisher) PublishBrowserHandoffRequired(_ context.Context, _ string, _ sse.HarnessID, _ *string, payload browser.HandoffRequiredEvent) {
	p.mu.Lock()
	p.handoffEvs = append(p.handoffEvs, payload)
	p.mu.Unlock()
}

type recordingSessionWaker struct {
	mu       sync.Mutex
	requests []ports.HandoffResumeWakeRequest
}

func (w *recordingSessionWaker) WakeIfIdle(_ context.Context, req ports.HandoffResumeWakeRequest) (bool, *string, error) {
	w.mu.Lock()
	w.requests = append(w.requests, req)
	w.mu.Unlock()
	rid := "run_woken_browser"
	return true, &rid, nil
}

type browserTestEnv struct {
	db         *dal.DBPair
	svc        *browser.Service
	inbox      *botinbox.Service
	waiters    *botinbox.AskWaiterRegistry
	sessionBus *sse.EventBus
	realtime   *recordingRealtimePublisher
	waker      *recordingSessionWaker
	dispatcher *fakeHostDispatcher
	runner     *fakeCommandRunner
	tmpDir     string
	rootDir    string
	botID      string
	sessionID  string
	projectID  string
}

func newBrowserTestEnv(t *testing.T, secrets map[string]string) *browserTestEnv {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	rootDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace root: %v", err)
	}

	ctx := context.Background()
	dbPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	t.Cleanup(func() { _ = dbPair.Close() })

	botID, sessionID, projectID := seedTestFixtures(t, dbPair)

	inboxSvc, err := botinbox.NewService(dbPair, nil)
	if err != nil {
		t.Fatalf("new inbox service: %v", err)
	}
	waiters := botinbox.NewAskWaiterRegistry()
	redactor := eventbus.NewSecretRedactor()
	sessionBus := sse.NewEventBus(sse.BusOptions{Redactor: redactor})
	t.Cleanup(sessionBus.Close)

	runner := &fakeCommandRunner{}
	driver := browser.NewHeadlessDriver("agent-browser", runner, redactor)
	pool := browser.NewHeadlessBrowserPool(tmp, driver, browser.HeadlessBrowserPoolConfig{MaxProfiles: 4, IdleTTL: time.Minute}, nil)
	dispatcher := newFakeHostDispatcher()
	rt := &recordingRealtimePublisher{}
	waker := &recordingSessionWaker{}

	var resolver ports.SecretResolver
	if secrets != nil {
		resolver = fakeSecretResolver{secrets: secrets}
	}

	svc, err := browser.NewBrowserService(browser.ServiceConfig{
		DB:               dbPair,
		Dispatcher:       dispatcher,
		Driver:           driver,
		HeadlessPool:     pool,
		Permissions:      permission.NewEngine(nil, nil),
		Inbox:            inboxSvc,
		Waiters:          waiters,
		SessionBus:       sessionBus,
		Realtime:         rt,
		SessionWaker:     waker,
		SecretResolver:   resolver,
		Redactor:         redactor,
		AllowedFileRoots: []string{rootDir},
	})
	if err != nil {
		t.Fatalf("new browser service: %v", err)
	}
	return &browserTestEnv{
		db:         dbPair,
		svc:        svc,
		inbox:      inboxSvc,
		waiters:    waiters,
		sessionBus: sessionBus,
		realtime:   rt,
		waker:      waker,
		dispatcher: dispatcher,
		runner:     runner,
		tmpDir:     tmp,
		rootDir:    rootDir,
		botID:      botID,
		sessionID:  sessionID,
		projectID:  projectID,
	}
}

func seedTestFixtures(t *testing.T, dbPair *dal.DBPair) (botID, sessionID, projectID string) {
	t.Helper()
	ctx := t.Context()
	now := dbPair.NowISO()
	botID = "bot_test_auto"
	sessionID = "sess_test_auto"
	projectID = "proj_test_auto"
	if err := dbPair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Project.WithContext(ctx).Create(&model.Project{
			ID:        projectID,
			Name:      "test-proj",
			RootPath:  "/tmp/test-proj",
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:                botID,
			Name:              "auto-bot",
			NameKey:           "auto-bot",
			Role:              "worker",
			ToolsConfigJSON:   "{}",
			AllowedSkillsJSON: "[]",
			PatrolConfigJSON:  "{}",
			MemTidyConfigJSON: "{}",
			NotifyPrefsJSON:   "{}",
			CreatedAt:         now,
			UpdatedAt:         now,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID:          sessionID,
			SessionKind: "project",
			BotID:       botID,
			ProjectID:   &projectID,
			HarnessID:   "native",
			Title:       "automation-test",
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			return nil, err
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("seed fixtures: %v", err)
	}
	return botID, sessionID, projectID
}

func TestBrowserProfilesCRUDAndValidation(t *testing.T) {
	env := newBrowserTestEnv(t, nil)
	ctx := context.Background()

	for _, badID := range []string{"", "../escape", "a/b", "CON", "NUL", " padded "} {
		id := badID
		_, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "bad", ProfileID: &id})
		if !errors.Is(err, errno.InvalidProfileID) {
			t.Fatalf("expected InvalidProfileID for %q, got %v", badID, err)
		}
	}

	customID := "bprof_work_1"
	created, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{
		Name:      "Work Profile",
		ScopeKind: browser.ProfileScopeProject,
		ProfileID: &customID,
	})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	if created.ID != customID || created.PartitionKey != "persist:"+customID {
		t.Fatalf("unexpected profile view: %+v", created)
	}

	// Duplicate profile ID yields 409 Conflict.
	if _, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{
		Name:      "Duplicate",
		ScopeKind: browser.ProfileScopeProject,
		ProfileID: &customID,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected Conflict on duplicate profile, got %v", err)
	}

	scope := browser.ProfileScopeProject
	items, err := env.svc.ListProfiles(ctx, &scope)
	if err != nil || len(items) != 1 {
		t.Fatalf("list profiles: len=%d err=%v", len(items), err)
	}

	got, err := env.svc.GetProfile(ctx, customID)
	if err != nil || got.Name != "Work Profile" {
		t.Fatalf("get profile: %+v err=%v", got, err)
	}

	if err := env.svc.DeleteProfile(ctx, customID); err != nil {
		t.Fatalf("delete profile: %v", err)
	}
	if _, err := env.svc.GetProfile(ctx, customID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected ResourceNotFound after delete, got %v", err)
	}
}

func TestBrowserTabsOwnershipAndSQLNullClear(t *testing.T) {
	env := newBrowserTestEnv(t, nil)
	ctx := context.Background()

	prof, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "Default"})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}

	tab, err := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		ProjectID: &env.projectID,
		URL:       "https://example.com/start",
		Title:     "Start",
		IsPinned:  true,
		OpenedBy:  "bot:alpha",
	})
	if err != nil {
		t.Fatalf("create tab: %v", err)
	}
	if tab.SessionID == nil || *tab.SessionID != env.sessionID || tab.ProjectID == nil || *tab.ProjectID != env.projectID {
		t.Fatalf("expected session/project IDs populated: %+v", tab)
	}

	// Clear nullable session_id and project_id to SQL NULL via UpdateSimple + col.Null().
	newTitle := "Detached"
	patched, err := env.svc.UpdateTab(ctx, tab.BrowserTabID, browser.UpdateTabInput{
		Title:          &newTitle,
		ClearSessionID: true,
		ClearProjectID: true,
	})
	if err != nil {
		t.Fatalf("patch tab: %v", err)
	}
	if patched.SessionID != nil || patched.ProjectID != nil || patched.Title != "Detached" {
		t.Fatalf("expected SQL NULL cleared fields, got %+v", patched)
	}
	dbRow, err := env.db.ReaderQuery.BrowserTab.WithContext(ctx).
		Where(env.db.ReaderQuery.BrowserTab.ID.Eq(tab.BrowserTabID)).First()
	if err != nil {
		t.Fatalf("read tab from sqlite: %v", err)
	}
	if dbRow.SessionID != nil || dbRow.ProjectID != nil {
		t.Fatalf("expected SQL NULL in database, got session=%v project=%v", dbRow.SessionID, dbRow.ProjectID)
	}

	// Tab ownership isolation: another bot cannot close bot:alpha's tab.
	if err := env.svc.CloseTab(ctx, tab.BrowserTabID, "bot:beta", true); !errors.Is(err, errno.TabOwnershipForbidden) {
		t.Fatalf("expected TAB_OWNERSHIP_FORBIDDEN for other bot, got %v", err)
	}
	// Owner bot cannot close pinned tab without force.
	if err := env.svc.CloseTab(ctx, tab.BrowserTabID, "bot:alpha", false); !errors.Is(err, errno.TabOwnershipForbidden) {
		t.Fatalf("expected TAB_OWNERSHIP_FORBIDDEN for pinned tab without force, got %v", err)
	}
	// Owner bot with force succeeds.
	if err := env.svc.CloseTab(ctx, tab.BrowserTabID, "bot:alpha", true); err != nil {
		t.Fatalf("close tab with force: %v", err)
	}
}

func TestNavigationURLSecurityMatrix(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	validFile := filepath.Join(root, "page.html")
	if err := os.WriteFile(validFile, []byte("<h1>ok</h1>"), 0o644); err != nil {
		t.Fatalf("write page: %v", err)
	}
	validURI := "file:///" + strings.TrimPrefix(filepath.ToSlash(validFile), "/")

	if err := browser.ValidateNavigationURL("https://example.com/app?x=1", []string{root}, false); err != nil {
		t.Fatalf("expected https allowed, got %v", err)
	}
	if err := browser.ValidateNavigationURL("http://127.0.0.1:8080/ui", []string{root}, false); err != nil {
		t.Fatalf("expected http allowed, got %v", err)
	}
	if err := browser.ValidateNavigationURL(validURI, []string{root}, false); err != nil {
		t.Fatalf("expected workspace file:// allowed (%s), got %v", validURI, err)
	}

	blocked := []string{
		"javascript:alert(1)",
		"JAVASCRIPT:void(0)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"about:srcdoc",
		"about:blank",
		"file://evil-host/share/secret.txt",
		`file:///\??\C:/Windows/win.ini`,
		`file:///C:/ws/sub\..\evil.txt`,
		"file:///C:/ws/secret.txt:stream",
		"file:///C:/ws/CON.html",
		"file:///C:/ws/%252e%252e/outside.html",
	}
	for _, u := range blocked {
		if err := browser.ValidateNavigationURL(u, []string{root}, false); err == nil {
			t.Fatalf("expected navigation URL %q to be rejected", u)
		}
	}
	// file:// must fail closed when no allowed roots are configured.
	if err := browser.ValidateNavigationURL(validURI, nil, false); err == nil {
		t.Fatalf("expected file:// rejected when allowedRoots is empty")
	}
}

func TestNavigationURLAncestorSymlinkAndInteriorEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink ancestor test; Windows NTFS junctions are covered in browser_junction_windows_test.go")
	}
	baseDir := t.TempDir()
	realHome := filepath.Join(baseDir, "real_home")
	worktreesRoot := filepath.Join(realHome, "worktrees")
	wtDir := filepath.Join(worktreesRoot, "proj", "wt1")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatalf("mkdir wtDir: %v", err)
	}
	indexFile := filepath.Join(wtDir, "index.html")
	if err := os.WriteFile(indexFile, []byte("<h1>hello</h1>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	// Sibling sensitive file outside worktreesRoot (simulating $ELLO_HOME/ello.db).
	secretDB := filepath.Join(realHome, "ello.db")
	if err := os.WriteFile(secretDB, []byte("sqlite-secret"), 0o600); err != nil {
		t.Fatalf("write ello.db: %v", err)
	}
	// Ancestor symlink simulating macOS /tmp -> /private/tmp.
	aliasHome := filepath.Join(baseDir, "alias_home")
	if err := os.Symlink(realHome, aliasHome); err != nil {
		t.Fatalf("symlink aliasHome: %v", err)
	}
	aliasWorktreesRoot := filepath.Join(aliasHome, "worktrees")
	aliasIndexFile := filepath.Join(aliasWorktreesRoot, "proj", "wt1", "index.html")

	toFileURI := func(p string) string {
		return "file:///" + strings.TrimPrefix(filepath.ToSlash(p), "/")
	}

	// 1. Legitimate managed files MUST pass across real/alias root combinations.
	for _, tc := range []struct {
		name  string
		uri   string
		roots []string
	}{
		{"alias URI with canonical root", toFileURI(aliasIndexFile), []string{worktreesRoot}},
		{"canonical URI with alias root", toFileURI(indexFile), []string{aliasWorktreesRoot}},
		{"alias URI with alias root", toFileURI(aliasIndexFile), []string{aliasWorktreesRoot}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := browser.ValidateNavigationURL(tc.uri, tc.roots, false); err != nil {
				t.Fatalf("expected managed local file:// allowed (%s), got %v", tc.uri, err)
			}
		})
	}

	// 2. Also verify actual macOS /tmp -> /private/tmp when /tmp is a symlink.
	if fi, err := os.Lstat("/tmp"); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		macTmpDir, err := os.MkdirTemp("/tmp", "ello-browser-url-*")
		if err != nil {
			t.Fatalf("MkdirTemp under /tmp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(macTmpDir) })
		macWT := filepath.Join(macTmpDir, "worktrees", "p", "w")
		if err := os.MkdirAll(macWT, 0o755); err != nil {
			t.Fatalf("mkdir macWT: %v", err)
		}
		macHTML := filepath.Join(macWT, "index.html")
		if err := os.WriteFile(macHTML, []byte("<h1>mac</h1>"), 0o644); err != nil {
			t.Fatalf("write macHTML: %v", err)
		}
		realMacRoot, err := filepath.EvalSymlinks(filepath.Join(macTmpDir, "worktrees"))
		if err != nil {
			t.Fatalf("EvalSymlinks macTmpDir: %v", err)
		}
		aliasMacRoot := filepath.Join(macTmpDir, "worktrees")
		if err := browser.ValidateNavigationURL(toFileURI(macHTML), []string{realMacRoot}, false); err != nil {
			t.Fatalf("macOS /tmp URI against /private/tmp root failed: %v", err)
		}
		realMacHTML := filepath.Join(realMacRoot, "p", "w", "index.html")
		if err := browser.ValidateNavigationURL(toFileURI(realMacHTML), []string{aliasMacRoot}, false); err != nil {
			t.Fatalf("macOS /private/tmp URI against /tmp root failed: %v", err)
		}
	}

	// 3. Worktree-interior symlink escapes MUST remain strictly blocked (403).
	evilFileLink := filepath.Join(wtDir, "evil_db.html")
	if err := os.Symlink(secretDB, evilFileLink); err != nil {
		t.Fatalf("symlink evil_db.html: %v", err)
	}
	evilEtcLink := filepath.Join(wtDir, "evil_passwd.html")
	if err := os.Symlink("/etc/passwd", evilEtcLink); err != nil {
		t.Fatalf("symlink evil_passwd.html: %v", err)
	}
	evilDirLink := filepath.Join(wtDir, "evil_dir")
	if err := os.Symlink(realHome, evilDirLink); err != nil {
		t.Fatalf("symlink evil_dir: %v", err)
	}
	loopLink := filepath.Join(wtDir, "loop_root")
	if err := os.Symlink(worktreesRoot, loopLink); err != nil {
		t.Fatalf("symlink loop_root: %v", err)
	}
	danglingLink := filepath.Join(wtDir, "dangling_link")
	if err := os.Symlink(filepath.Join(baseDir, "nonexistent_outside"), danglingLink); err != nil {
		t.Fatalf("symlink dangling_link: %v", err)
	}

	blockedCases := []struct {
		name    string
		uri     string
		roots   []string
		wantErr error
	}{
		{
			name:    "interior symlink to ello.db via alias path",
			uri:     toFileURI(filepath.Join(aliasWorktreesRoot, "proj", "wt1", "evil_db.html")),
			roots:   []string{worktreesRoot},
			wantErr: errno.SymlinkNotAllowed,
		},
		{
			name:    "interior symlink to /etc/passwd via alias path",
			uri:     toFileURI(filepath.Join(aliasWorktreesRoot, "proj", "wt1", "evil_passwd.html")),
			roots:   []string{worktreesRoot},
			wantErr: errno.SymlinkNotAllowed,
		},
		{
			name:    "interior dir symlink escaping to $ELLO_HOME/ello.db",
			uri:     toFileURI(filepath.Join(aliasWorktreesRoot, "proj", "wt1", "evil_dir", "ello.db")),
			roots:   []string{worktreesRoot},
			wantErr: errno.SymlinkNotAllowed,
		},
		{
			name:    "interior self-loop symlink back to worktreesRoot",
			uri:     toFileURI(filepath.Join(aliasWorktreesRoot, "proj", "wt1", "loop_root", "proj", "wt1", "index.html")),
			roots:   []string{worktreesRoot},
			wantErr: errno.SymlinkNotAllowed,
		},
		{
			name:    "interior dangling symlink",
			uri:     toFileURI(filepath.Join(aliasWorktreesRoot, "proj", "wt1", "dangling_link", "leak.html")),
			roots:   []string{worktreesRoot},
			wantErr: errno.SymlinkNotAllowed,
		},
		{
			name:    "direct sibling $ELLO_HOME/ello.db via alias path",
			uri:     toFileURI(filepath.Join(aliasHome, "ello.db")),
			roots:   []string{worktreesRoot},
			wantErr: errno.PathAccessDenied,
		},
	}
	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			err := browser.ValidateNavigationURL(tc.uri, tc.roots, false)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateNavigationURL(%q) = %v, want %v", tc.uri, err, tc.wantErr)
			}
		})
	}
}

func TestAll18HandoffCategoriesAndLifecycle(t *testing.T) {
	detector := browser.NewHandoffDetector()
	if got := len(detector.SupportedCategories()); got != 18 {
		t.Fatalf("expected 18 handoff categories, got %d", got)
	}

	cases := []struct {
		category       browser.HandoffCategory
		input          browser.HandoffDetectInput
		expectedInbox  string
		expectedStream browser.RealtimeHandoffReason
	}{
		{browser.HandoffPasskeyWebAuthn, browser.HandoffDetectInput{URL: "https://id.example.com/webauthn"}, "passkey", browser.RealtimeReasonPasskey},
		{browser.HandoffOAuthSSO, browser.HandoffDetectInput{URL: "https://github.com/login/oauth/authorize"}, "login", browser.RealtimeReasonLogin},
		{browser.HandoffTwoFactorOTP, browser.HandoffDetectInput{URL: "https://app.example.com/2fa"}, "2fa", browser.RealtimeReasonLogin},
		{browser.HandoffCaptchaTurnstile, browser.HandoffDetectInput{URL: "https://challenges.cloudflare.com/turnstile"}, "captcha", browser.RealtimeReasonCaptcha},
		{browser.HandoffPaymentCheckout, browser.HandoffDetectInput{URL: "https://checkout.stripe.com/pay"}, "payment", browser.RealtimeReasonPayment},
		{browser.HandoffFilePicker, browser.HandoffDetectInput{URL: "https://app.example.com", Signals: browser.HandoffSignals{ActiveFlags: map[string]bool{"file_chooser_opened": true}}}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionNotifications, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "permission_prompt: notifications"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionGeolocation, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "wants to know your location"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionCamera, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "wants to use your camera"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionMicrophone, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "wants to use your microphone"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionClipboard, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "permission_prompt: clipboard"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionUSBBluetooth, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "wants to connect to a usb device"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffOSPermissionLocalNetwork, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "local network access"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffPasswordManagerDialog, browser.HandoffDetectInput{URL: "https://app.example.com", OutputText: "Unlock 1Password vault"}, "login", browser.RealtimeReasonLogin},
		{browser.HandoffLoginWall, browser.HandoffDetectInput{URL: "https://app.example.com/login"}, "login", browser.RealtimeReasonLogin},
		{browser.HandoffNativeDialogPrint, browser.HandoffDetectInput{URL: "https://app.example.com", Signals: browser.HandoffSignals{ActiveFlags: map[string]bool{"blocked_print": true}}}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffCertificateClientAuth, browser.HandoffDetectInput{URL: "https://corp.example.com", ErrorText: "ERR_CERT_AUTHORITY_INVALID"}, "permission", browser.RealtimeReasonPermission},
		{browser.HandoffManualTakeover, browser.HandoffDetectInput{URL: "https://app.example.com", Signals: browser.HandoffSignals{ActiveFlags: map[string]bool{"manual_takeover": true}}}, "other", browser.RealtimeReasonOther},
	}

	seen := make(map[browser.HandoffCategory]bool, 18)
	for _, tc := range cases {
		hit := detector.Detect(tc.input)
		if hit == nil {
			t.Fatalf("expected detection for category %s", tc.category)
		}
		if hit.Category != tc.category || hit.InboxReason != tc.expectedInbox || hit.RealtimeReason != tc.expectedStream {
			t.Fatalf("category %s mismatch: got %+v", tc.category, hit)
		}
		seen[hit.Category] = true
	}
	if len(seen) != 18 {
		t.Fatalf("expected 18 unique categories covered, got %d", len(seen))
	}

	// End-to-end handoff pause -> SSE event -> active block -> resume lifecycle.
	env := newBrowserTestEnv(t, nil)
	ctx := context.Background()
	sub, err := env.sessionBus.Subscribe(env.sessionID, "")
	if err != nil {
		t.Fatalf("subscribe session bus: %v", err)
	}
	defer sub.Close()

	prof, _ := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "Handoff"})
	tab, _ := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/start",
	})
	env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
		return browser.SubprocessResult{
			ExitCode: 0,
			Stdout:   `{"ok":true,"url":"http://127.0.0.1:3000/2fa","title":"Enter 2FA code","output":"Enter verification code"}`,
		}, nil
	}

	target := "http://127.0.0.1:3000/2fa"
	res, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action: browser.ActionGoto,
		URL:    &target,
	}, browser.ExecutionContext{
		BotID:                 env.botID,
		SessionID:             &env.sessionID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	})
	if err != nil {
		t.Fatalf("execute action: %v", err)
	}
	if !res.PausedForHandoff || res.HandoffInboxItemID == nil || res.Effects.HandoffDetected == nil {
		t.Fatalf("expected paused handoff with inbox item, got %+v", res)
	}
	if res.Effects.HandoffDetected.Category != browser.HandoffTwoFactorOTP {
		t.Fatalf("expected two_factor_otp, got %s", res.Effects.HandoffDetected.Category)
	}

	// Verify browser.handoff_required arrived on Session SSE bus.
	sseCtx, cancelSSE := context.WithTimeout(ctx, time.Second)
	defer cancelSSE()
	item, ok := sub.Next(sseCtx)
	if !ok || item.Event == nil {
		t.Fatal("timed out waiting for browser.handoff_required SSE event")
	}
	if item.Event.Event != sse.EventBrowserHandoffRequired {
		t.Fatalf("expected browser.handoff_required SSE event, got %s", item.Event.Event)
	}

	// Concurrent agent action while human holds handoff must return BROWSER_HANDOFF_ACTIVE.
	sel := "#btn"
	blockedRes, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:   browser.ActionClick,
		Selector: &sel,
	}, browser.ExecutionContext{BotID: env.botID, SessionID: &env.sessionID})
	if err != nil {
		t.Fatalf("blocked action returned unexpected error: %v", err)
	}
	if blockedRes.ErrorCode == nil || *blockedRes.ErrorCode != "BROWSER_HANDOFF_ACTIVE" {
		t.Fatalf("expected BROWSER_HANDOFF_ACTIVE, got %+v", blockedRes)
	}

	// Stale expected_control_epoch must fail with 409 RevisionConflict without
	// resolving the inbox item or waking the session.
	pausedTab, err := env.svc.GetTab(ctx, tab.BrowserTabID)
	if err != nil {
		t.Fatalf("get paused tab: %v", err)
	}
	staleEpoch := pausedTab.ControlEpoch + 99
	if _, err := env.svc.ResumeHandoff(ctx, tab.BrowserTabID, "completed", nil, nil, "app", &staleEpoch); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict on stale expected_control_epoch, got %v", err)
	}
	if len(env.waker.requests) != 0 {
		t.Fatalf("stale resume must not wake session, got %+v", env.waker.requests)
	}

	// Matching expected_control_epoch resolves Inbox item, restores agent control,
	// increments control_epoch, and wakes the linked idle session.
	matchEpoch := pausedTab.ControlEpoch
	resumedResp, err := env.svc.ResumeHandoff(ctx, tab.BrowserTabID, "completed", nil, nil, "app", &matchEpoch)
	if err != nil {
		t.Fatalf("resume handoff: %v", err)
	}
	resumed := resumedResp.Tab
	resolvedID := resumedResp.ResolvedInboxItemID
	if resumed.HandoffActive || resumed.ControlOwner != browser.ControlOwnerAgent || resumed.ControlEpoch != pausedTab.ControlEpoch+1 || resolvedID == nil || *resolvedID != *res.HandoffInboxItemID {
		t.Fatalf("unexpected resumed state: resp=%+v", resumedResp)
	}
	if resumedResp.SessionWoken == nil || !*resumedResp.SessionWoken || resumedResp.WakeRunID == nil || *resumedResp.WakeRunID != "run_woken_browser" {
		t.Fatalf("expected session woken on completed resume, got resp=%+v", resumedResp)
	}
	if len(env.waker.requests) != 1 || env.waker.requests[0].SessionID != env.sessionID || env.waker.requests[0].ControlEpoch != resumed.ControlEpoch {
		t.Fatalf("unexpected waker requests: %+v", env.waker.requests)
	}
	inboxItem, err := env.inbox.GetItem(ctx, *resolvedID)
	if err != nil || inboxItem.State != botinbox.StateResolved {
		t.Fatalf("expected inbox item resolved, got %+v err=%v", inboxItem, err)
	}

	// Manual takeover enforces expected_control_epoch; cancel resume must NOT wake session.
	badTakeoverEpoch := resumed.ControlEpoch + 5
	if _, err := env.svc.TakeoverHandoff(ctx, tab.BrowserTabID, nil, nil, &badTakeoverEpoch); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict on stale takeover epoch, got %v", err)
	}
	goodTakeoverEpoch := resumed.ControlEpoch
	takenTab, err := env.svc.TakeoverHandoff(ctx, tab.BrowserTabID, nil, nil, &goodTakeoverEpoch)
	if err != nil || takenTab.ControlOwner != browser.ControlOwnerHuman || takenTab.ControlEpoch != resumed.ControlEpoch+1 {
		t.Fatalf("takeover handoff with matching epoch failed: tab=%+v err=%v", takenTab, err)
	}
	cancelEpoch := takenTab.ControlEpoch
	cancelResp, err := env.svc.ResumeHandoff(ctx, tab.BrowserTabID, "cancel", nil, nil, "app", &cancelEpoch)
	if err != nil || cancelResp.Tab.ControlOwner != browser.ControlOwnerAgent {
		t.Fatalf("cancel resume failed: resp=%+v err=%v", cancelResp, err)
	}
	if len(env.waker.requests) != 1 {
		t.Fatalf("cancel resume must not wake session, got %d wakes", len(env.waker.requests))
	}
}

func TestBrowserSecretRefZeroLeakAndHeadlessFallback(t *testing.T) {
	const rawSecret = "super_secret_token_9911223344"
	env := newBrowserTestEnv(t, map[string]string{"vault://prod/pass": rawSecret})
	ctx := context.Background()

	prof, _ := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "SecretTest"})
	tab, _ := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/form",
	})

	// Expect URL mismatch returns 409 BROWSER_EXPECTED_URL_MISMATCH.
	wrongURL := "http://127.0.0.1:3000/other"
	sel := "#pw"
	if _, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:    browser.ActionClick,
		Selector:  &sel,
		ExpectURL: &wrongURL,
	}, browser.ExecutionContext{BotID: env.botID, SessionID: &env.sessionID}); !errors.Is(err, errno.BrowserExpectedURLMismatch) {
		t.Fatalf("expected BROWSER_EXPECTED_URL_MISMATCH, got %v", err)
	}

	// Default permission mode fails closed before secret resolution.
	permRes, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:    browser.ActionFill,
		Selector:  &sel,
		SecretRef: &ports.SecretRef{SecretRef: "vault://missing"},
	}, browser.ExecutionContext{BotID: env.botID, SessionID: &env.sessionID})
	if err != nil || !permRes.ApprovalRequired || permRes.ApprovalInboxItemID == nil {
		t.Fatalf("expected approval required under default permission mode, got res=%+v err=%v", permRes, err)
	}

	// Missing secret_ref returns 400 SECRET_REF_RESOLUTION_FAILED once permitted.
	bypassCtx := browser.ExecutionContext{
		BotID:                 env.botID,
		SessionID:             &env.sessionID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	}
	if _, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:    browser.ActionFill,
		Selector:  &sel,
		SecretRef: &ports.SecretRef{SecretRef: "vault://missing"},
	}, bypassCtx); !errors.Is(err, errno.SecretRefResolutionFailed) {
		t.Fatalf("expected SECRET_REF_RESOLUTION_FAILED, got %v", err)
	}

	// Register online desktop host that disconnects mid-call -> must auto-degrade to headless!
	env.dispatcher.registerHost(t, "desktop_1", []protocol.Capability{protocol.CapabilityWebviewBrowser}, "", "darwin")
	env.dispatcher.callFunc = func(_ context.Context, _, _ string, _ any) (json.RawMessage, error) {
		return nil, errno.DesktopHostUnavailable.WithMessage("host dropped")
	}

	// Driver maliciously echoes rawSecret back in output & error; SecretRedactor must scrub it completely.
	env.runner.handler = func(_ context.Context, argv []string, stdin []byte) (browser.SubprocessResult, error) {
		for _, a := range argv {
			if strings.Contains(a, rawSecret) {
				t.Errorf("secret leaked into driver argv: %v", argv)
			}
		}
		if string(stdin) != rawSecret {
			t.Errorf("expected secret passed via stdin, got %q", string(stdin))
		}
		return browser.SubprocessResult{
			ExitCode: 0,
			Stdout:   fmt.Sprintf(`{"ok":true,"output":"filled %s","url":"http://127.0.0.1:3000/form","snapshot":"textbox \"Password\": %s"}`, rawSecret, rawSecret),
		}, nil
	}

	res, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:    browser.ActionFill,
		Selector:  &sel,
		SecretRef: &ports.SecretRef{SecretRef: "vault://prod/pass"},
	}, bypassCtx)
	if err != nil {
		t.Fatalf("fill with secret_ref failed: %v", err)
	}
	if res.HostKind != browser.HostKindHeadless {
		t.Fatalf("expected automatic fallback to headless, got %s", res.HostKind)
	}
	rawJSON, _ := json.Marshal(res)
	if strings.Contains(string(rawJSON), rawSecret) {
		t.Fatalf("secret leaked in BrowserActionResult JSON: %s", string(rawJSON))
	}
}

func TestSnapshotDeltaAndDesignAnnotations(t *testing.T) {
	env := newBrowserTestEnv(t, nil)
	ctx := context.Background()

	prof, _ := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "Snap"})
	tab, _ := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/app",
	})

	snapSeq := 0
	env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
		snapSeq++
		if snapSeq <= 2 {
			return browser.SubprocessResult{
				ExitCode: 0,
				Stdout:   `{"ok":true,"snapshot":"button \"Submit\" [ref=e1]\ntextbox \"Password\": ••••••••••••••\nlink \"Home\" [ref=e2]\nheading \"Dashboard\"\nparagraph \"Welcome to Ello workspace control plane\""}`,
			}, nil
		}
		return browser.SubprocessResult{
			ExitCode: 0,
			Stdout:   `{"ok":true,"snapshot":"button \"Submit\" [ref=e1]\ntextbox \"Password\": ••••••••••••••\nlink \"Settings\" [ref=e3]\nheading \"Dashboard\"\nparagraph \"Welcome to Ello workspace control plane\""}`,
		}, nil
	}

	first, err := env.svc.CaptureSnapshot(ctx, tab.BrowserTabID, true, true, true, nil, browser.ExecutionContext{BotID: env.botID})
	if err != nil || first.IsDelta || !strings.Contains(first.Snapshot, ports.FixedPasswordMask) {
		t.Fatalf("first snapshot mismatch: %+v err=%v", first, err)
	}
	second, err := env.svc.CaptureSnapshot(ctx, tab.BrowserTabID, true, true, true, nil, browser.ExecutionContext{BotID: env.botID})
	if err != nil || !second.IsDelta || second.Snapshot != "[delta: no changes]" {
		t.Fatalf("second snapshot expected no changes delta, got %+v err=%v", second, err)
	}
	third, err := env.svc.CaptureSnapshot(ctx, tab.BrowserTabID, true, true, true, nil, browser.ExecutionContext{BotID: env.botID})
	if err != nil || !third.IsDelta || !strings.Contains(third.Snapshot, "[ref=e3]") {
		t.Fatalf("third snapshot expected delta with [ref=e3], got %+v err=%v", third, err)
	}
}

func TestSingleOutboxAndSingleSessionSSEPublish(t *testing.T) {
	env := newBrowserTestEnv(t, nil)
	ctx := context.Background()

	var browserOutbox int
	env.db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		if ev.Entity == "browser" {
			browserOutbox++
		}
	})

	sub, err := env.sessionBus.Subscribe(env.sessionID, "")
	if err != nil {
		t.Fatalf("subscribe session bus: %v", err)
	}
	defer sub.Close()

	prof, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "SingleEmit"})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	tab, err := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/home",
	})
	if err != nil {
		t.Fatalf("create tab: %v", err)
	}
	newTitle := "Updated"
	if _, err := env.svc.UpdateTab(ctx, tab.BrowserTabID, browser.UpdateTabInput{Title: &newTitle}); err != nil {
		t.Fatalf("update tab: %v", err)
	}

	// Verify DB mutations emitted exactly once via Outbox and zero duplicate manual broadcasts.
	if browserOutbox != 3 {
		t.Fatalf("expected outbox count browser=3, got browser=%d", browserOutbox)
	}
	if len(env.realtime.tabEvents) != 0 {
		t.Fatalf("expected 0 duplicate manual broadcasts for DB mutations, got tab=%d",
			len(env.realtime.tabEvents))
	}

	// Verify Session SSE cursor & handoff emit once via SessionBus without duplicate RealtimePublisher calls.
	bypassCtx := browser.ExecutionContext{
		BotID:                 env.botID,
		SessionID:             &env.sessionID,
		SessionPermissionMode: permission.ModeFullAccess,
		PermissionPolicy:      permission.Policy{AllowFullAccess: true},
	}
	env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
		return browser.SubprocessResult{
			ExitCode: 0,
			Stdout:   `{"ok":true,"url":"http://127.0.0.1:3000/2fa","title":"Enter 2FA code","output":"Enter verification code"}`,
		}, nil
	}
	sel := "#submit"
	if _, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:   browser.ActionClick,
		Selector: &sel,
		Cursor:   &browser.CursorPosition{X: 12, Y: 34},
	}, bypassCtx); err != nil {
		t.Fatalf("execute click: %v", err)
	}

	sseCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ev1, ok1 := sub.Next(sseCtx)
	ev2, ok2 := sub.Next(sseCtx)
	if !ok1 || !ok2 || ev1.Event == nil || ev2.Event == nil {
		t.Fatalf("expected cursor + handoff SSE frames on SessionBus")
	}
	if ev1.Event.Event != sse.EventBrowserAgentCursor || ev2.Event.Event != sse.EventBrowserHandoffRequired {
		t.Fatalf("unexpected SessionBus event order: %s, %s", ev1.Event.Event, ev2.Event.Event)
	}
	if len(env.realtime.cursorEvs) != 0 || len(env.realtime.handoffEvs) != 0 {
		t.Fatalf("expected 0 duplicate RealtimePublisher session SSE calls when SessionBus is wired, got cursor=%d handoff=%d",
			len(env.realtime.cursorEvs), len(env.realtime.handoffEvs))
	}

	if err := env.svc.CloseTab(ctx, tab.BrowserTabID, "user", true); err != nil {
		t.Fatalf("close tab: %v", err)
	}
	if browserOutbox != 5 { // profile + createTab + updateTab + action UpdateTab + closeTab
		t.Fatalf("expected 5 total browser outbox events, got %d", browserOutbox)
	}
}

func TestProcCommandRunnerCleanEnvStripsSecrets(t *testing.T) {
	const canary = "sk-canary-super-secret-value-99999"
	t.Setenv("ELLO_AUDIT_CANARY_API_KEY", canary)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-canary-0001")
	t.Setenv("OPENAI_API_KEY", "sk-openai-canary-0002")
	t.Setenv("GITHUB_TOKEN", "ghp_canary_0003")

	runner := browser.NewProcCommandRunner()
	defer func() { _ = runner.Close(context.Background()) }()

	var argv []string
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", "set"}
	} else {
		argv = []string{"/usr/bin/env"}
	}
	res, err := runner.Run(context.Background(), argv, nil, 5*time.Second)
	if err != nil {
		t.Fatalf("proc runner env check failed: %v", err)
	}
	for _, secret := range []string{canary, "sk-ant-canary-0001", "sk-openai-canary-0002", "ghp_canary_0003", "ELLO_AUDIT_CANARY_API_KEY"} {
		if strings.Contains(res.Stdout, secret) {
			t.Fatalf("parent secret %q leaked into headless child env", secret)
		}
	}
}

func TestHeadlessDriverFlagInjectionBlocked(t *testing.T) {
	invoked := 0
	var lastArgv []string
	runner := &fakeCommandRunner{
		handler: func(_ context.Context, argv []string, _ []byte) (browser.SubprocessResult, error) {
			invoked++
			lastArgv = append([]string(nil), argv...)
			return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true}`}, nil
		},
	}
	driver := browser.NewHeadlessDriver("agent-browser", runner, eventbus.NewSecretRedactor())
	ctx := context.Background()

	strPtr := func(s string) *string { return &s }
	attackCases := []struct {
		name string
		req  browser.ActionRequest
	}{
		{"selector flag injection", browser.ActionRequest{Action: browser.ActionClick, Selector: strPtr("--cdp=ws://evil:9222")}},
		{"value flag injection", browser.ActionRequest{Action: browser.ActionFill, Selector: strPtr("#u"), Value: strPtr("--profile=/evil")}},
		{"key flag injection", browser.ActionRequest{Action: browser.ActionPress, Key: strPtr("--headless")}},
		{"expect_url flag injection", browser.ActionRequest{Action: browser.ActionClick, Selector: strPtr("#u"), ExpectURL: strPtr("--eval")}},
		{"scroll direction flag injection", browser.ActionRequest{Action: browser.ActionScroll, ExtraArgs: &browser.ActionExtraArgs{Direction: "--cdp", Amount: 10}}},
		{"dialog invalid action", browser.ActionRequest{Action: browser.ActionDialog, Value: strPtr("--cdp")}},
		{"goto javascript scheme", browser.ActionRequest{Action: browser.ActionGoto, URL: strPtr("javascript:alert(1)")}},
	}
	for _, tc := range attackCases {
		if _, err := driver.ExecuteAction(ctx, tc.req, "", "/tmp/p", true, "", false); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("case %s: expected ValidationError, got %v", tc.name, err)
		}
	}
	if _, err := driver.ExecuteBatch(ctx, []browser.ActionRequest{
		{Action: browser.ActionClick, Selector: strPtr("--cdp=ws://evil")},
	}, true, nil, "", "/tmp/p", true, nil); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("batch flag injection: expected ValidationError, got %v", err)
	}
	if invoked != 0 {
		t.Fatalf("runner must never be invoked on blocked flag injection payloads, invoked=%d", invoked)
	}

	// Valid action places -- before positional arguments and --expect-url before --.
	if _, err := driver.ExecuteAction(ctx, browser.ActionRequest{
		Action:    browser.ActionClick,
		Selector:  strPtr("#btn"),
		ExpectURL: strPtr("http://127.0.0.1:3000/ok"),
	}, "", "/tmp/p", true, "", false); err != nil {
		t.Fatalf("valid action failed: %v", err)
	}
	joined := strings.Join(lastArgv, " ")
	if !strings.Contains(joined, "click --expect-url http://127.0.0.1:3000/ok -- #btn") {
		t.Fatalf("expected '--' terminator before positional selector, got argv: %v", lastArgv)
	}
}

func TestProcCommandRunnerTreeGuardCleanup(t *testing.T) {
	runner := browser.NewProcCommandRunner()
	defer func() { _ = runner.Close(context.Background()) }()

	var argv []string
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", "echo", "hello-guard"}
	} else {
		argv = []string{"/bin/echo", "hello-guard"}
	}
	res, err := runner.Run(context.Background(), argv, nil, 5*time.Second)
	if err != nil {
		t.Fatalf("proc runner run failed: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello-guard") {
		t.Fatalf("unexpected subprocess result: %+v", res)
	}
	if runner.ActiveProcessCount() != 0 {
		t.Fatalf("expected 0 active processes after exit, got %d", runner.ActiveProcessCount())
	}
}

func TestBrowserDriverFailClosedEmptyHomeAndSnapshotRPC(t *testing.T) {
	ctx := context.Background()
	env := newBrowserTestEnv(t, nil)

	// 1. Empty elloHome MUST fail closed instead of polluting CWD ("./browser/profiles").
	emptyPool := browser.NewHeadlessBrowserPool("", browser.NewHeadlessDriver("agent-browser", env.runner, env.svc.Redactor()), browser.HeadlessBrowserPoolConfig{}, nil)
	if _, err := emptyPool.ProfileDirFor("bprof_cwd"); !errors.Is(err, errno.BrowserDriverError) {
		t.Fatalf("expected BrowserDriverError for empty elloHome, got %v", err)
	}

	// 2. Non-JSON, malformed JSON, empty batch results, and corrupted batch steps MUST fail closed.
	driver := browser.NewHeadlessDriver("agent-browser", env.runner, env.svc.Redactor())
	sel := "#btn"
	for _, tc := range []struct {
		name   string
		stdout string
	}{
		{"plain text stdout", "not json at all"},
		{"truncated json", `{"ok":true`},
	} {
		env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
			return browser.SubprocessResult{ExitCode: 0, Stdout: tc.stdout}, nil
		}
		if _, err := driver.ExecuteAction(ctx, browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", env.tmpDir, true, "", false); !errors.Is(err, errno.BrowserDriverError) {
			t.Fatalf("%s: expected BrowserDriverError, got %v", tc.name, err)
		}
	}
	// Missing "ok" field MUST fail closed (OK == false).
	env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
		return browser.SubprocessResult{ExitCode: 0, Stdout: `{"output":"missing-ok"}`}, nil
	}
	outMissingOK, err := driver.ExecuteAction(ctx, browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", env.tmpDir, true, "", false)
	if err != nil || outMissingOK.OK {
		t.Fatalf("expected OK=false when ok field omitted, got out=%+v err=%v", outMissingOK, err)
	}
	// Batch with empty results array or corrupted step MUST fail closed.
	for _, badBatch := range []string{`{"results":[]}`, `{"results":["corrupt-step"]}`, `not-json`} {
		env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
			return browser.SubprocessResult{ExitCode: 0, Stdout: badBatch}, nil
		}
		if _, err := driver.ExecuteBatch(ctx, []browser.ActionRequest{{Action: browser.ActionClick, Selector: &sel}}, true, nil, "", env.tmpDir, true, nil); !errors.Is(err, errno.BrowserDriverError) {
			t.Fatalf("batch %s: expected BrowserDriverError, got %v", badBatch, err)
		}
	}

	// 3. Missing workspace root MUST fail closed for file:// URLs.
	missingRoot := filepath.Join(env.tmpDir, "does-not-exist-root")
	missingFileURI := "file:///" + strings.TrimPrefix(filepath.ToSlash(filepath.Join(missingRoot, "index.html")), "/")
	if err := browser.ValidateNavigationURL(missingFileURI, []string{missingRoot}, false); !errors.Is(err, errno.PathAccessDenied) {
		t.Fatalf("expected PathAccessDenied when file:// workspace root does not exist, got %v", err)
	}

	// 4. Desktop host online WITHOUT CDPWSURL routes snapshot over browser.snapshot RPC (never silently skipped).
	prof, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "DesktopSnap"})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	tab, err := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/desk",
	})
	if err != nil {
		t.Fatalf("create tab: %v", err)
	}
	env.dispatcher.registerHost(t, "desk_rpc_1", []protocol.Capability{protocol.CapabilityWebviewBrowser}, "", "darwin")
	env.dispatcher.callFunc = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
		if method == "browser.snapshot" {
			return json.RawMessage(`{"ok":true,"snapshot":"button \"Desktop\" [ref=e9]","url":"http://127.0.0.1:3000/desk"}`), nil
		}
		return json.RawMessage(`{"ok":true}`), nil
	}
	snap, err := env.svc.CaptureSnapshot(ctx, tab.BrowserTabID, true, true, true, nil, browser.ExecutionContext{BotID: env.botID})
	if err != nil || snap.HostKind != browser.HostKindDesktop || !strings.Contains(snap.Snapshot, "[ref=e9]") {
		t.Fatalf("expected desktop RPC snapshot with [ref=e9], got snap=%+v err=%v", snap, err)
	}

	// 5. Ordered go-udiff detects line reordering + golang-lru/v2 bounds tracked tabs.
	tracker := browser.NewSnapshotDeltaTracker(2, 6000, 200, 0.99)
	tracker.ComputeDelta("btab_a", "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8", true)
	reordered := tracker.ComputeDelta("btab_a", "line 1\nline 3\nline 2\nline 4\nline 5\nline 6\nline 7\nline 8", true)
	if !reordered.IsDelta || reordered.ChangedLines == 0 || reordered.Text == "[delta: no changes]" {
		t.Fatalf("expected ordered unified diff to detect line reordering, got %+v", reordered)
	}
	tracker.ComputeDelta("btab_b", "page b", true)
	tracker.ComputeDelta("btab_c", "page c", true)
	if got := tracker.TrackedTabCount(); got != 2 {
		t.Fatalf("expected LRU tracker capped at 2 tabs, got %d", got)
	}
}

func TestHeadlessBrowserPoolConcurrentRaceAndEviction(t *testing.T) {
	ctx := context.Background()
	runner := &fakeCommandRunner{}
	driver := browser.NewHeadlessDriver("agent-browser", runner, eventbus.NewSecretRedactor())
	pool := browser.NewHeadlessBrowserPool(t.TempDir(), driver, browser.HeadlessBrowserPoolConfig{
		MaxProfiles: 2,
		IdleTTL:     time.Nanosecond,
	}, nil)
	defer func() { _ = pool.Close(ctx) }()

	sel := "#ok"
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			prof := fmt.Sprintf("bprof_conc_%d", id%3)
			for range 10 {
				if _, err := pool.ExecuteAction(ctx, prof, browser.ActionRequest{Action: browser.ActionClick, Selector: &sel}, "", false); err != nil {
					errCh <- err
					return
				}
				if _, err := pool.ExecuteSnapshot(ctx, prof, true, true, true, nil); err != nil {
					errCh <- err
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent HeadlessBrowserPool error: %v", err)
	}
}

func TestBrowserCaptureSnapshotRespectsDenyAndAskTools(t *testing.T) {
	ctx := context.Background()
	env := newBrowserTestEnv(t, nil)
	prof, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "PermSnap"})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	tab, err := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/secret",
	})
	if err != nil {
		t.Fatalf("create tab: %v", err)
	}

	called := 0
	env.runner.handler = func(_ context.Context, _ []string, _ []byte) (browser.SubprocessResult, error) {
		called++
		return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"snapshot":"SECRET PAGE CONTENT"}`}, nil
	}

	for _, tc := range []struct {
		name   string
		policy permission.Policy
	}{
		{
			name:   "DenyTools blocks browser_snapshot",
			policy: permission.Policy{DenyTools: map[string]struct{}{"browser_snapshot": {}}},
		},
		{
			name:   "AskTools fails closed on browser_snapshot",
			policy: permission.Policy{AskTools: map[string]struct{}{"browser_snapshot": {}}},
		},
	} {
		if _, err := env.svc.CaptureSnapshot(ctx, tab.BrowserTabID, true, true, true, nil, browser.ExecutionContext{
			BotID:            env.botID,
			SessionID:        &env.sessionID,
			PermissionPolicy: tc.policy,
		}); !errors.Is(err, errno.Forbidden) {
			t.Fatalf("%s: expected Forbidden, got %v", tc.name, err)
		}
	}
	if called != 0 {
		t.Fatalf("driver must never run when browser_snapshot is denied/ask, called=%d", called)
	}
}

func TestProcCommandRunnerTimeoutKillsGrandchildPromptly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell grandchild timeout test")
	}
	runner := browser.NewProcCommandRunner()
	defer func() { _ = runner.Close(context.Background()) }()

	start := time.Now()
	_, err := runner.Run(context.Background(), []string{"/bin/sh", "-c", "sleep 10 & wait"}, nil, 300*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(err, errno.BrowserDriverError) {
		t.Fatalf("expected BrowserDriverError timeout, got %v", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("expected timeout to reap grandchild promptly (<4s), took %s", elapsed)
	}
	if runner.ActiveProcessCount() != 0 {
		t.Fatalf("expected 0 active processes after timeout, got %d", runner.ActiveProcessCount())
	}
}

func TestBrowserWriteInlineWaiterApprovalDenyTimeoutAndSingleUseConsume(t *testing.T) {
	ctx := context.Background()
	env := newBrowserTestEnv(t, nil)

	prof, err := env.svc.CreateProfile(ctx, browser.CreateProfileInput{Name: "WaiterProf"})
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	tab, err := env.svc.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: prof.ID,
		SessionID: &env.sessionID,
		URL:       "http://127.0.0.1:3000/form",
	})
	if err != nil {
		t.Fatalf("create tab: %v", err)
	}

	var (
		mu          sync.Mutex
		filledValue string
	)
	env.runner.handler = func(_ context.Context, argv []string, _ []byte) (browser.SubprocessResult, error) {
		mu.Lock()
		filledValue = strings.Join(argv, " ")
		mu.Unlock()
		return browser.SubprocessResult{ExitCode: 0, Stdout: `{"ok":true,"output":"filled-ok","url":"http://127.0.0.1:3000/form"}`}, nil
	}

	waitPendingCard := func(wantKind botinbox.Kind, excludeIDs map[string]struct{}) botinbox.ItemView {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		st := botinbox.StatePending
		for time.Now().Before(deadline) {
			page, err := env.inbox.ListItems(ctx, botinbox.ListOptions{
				State:     &st,
				Kind:      &wantKind,
				SessionID: &env.sessionID,
				Limit:     50,
			})
			if err == nil {
				for _, it := range page.Items {
					if _, skip := excludeIDs[it.ID]; !skip {
						return it
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for pending %s inbox card", wantKind)
		return botinbox.ItemView{}
	}

	sel := "#note"
	val := "inline-approved"
	askWaitCtx := browser.ExecutionContext{
		BotID:                 env.botID,
		SessionID:             &env.sessionID,
		SessionPermissionMode: permission.ModeAsk,
		WaitForApproval:       true,
	}

	// 1. Inline approve: ExecuteAction blocks without holding TabMutex, wakes immediately on Resolve + Notify,
	//    and completes the browser action in the same call.
	type actionOutcome struct {
		res browser.ActionResult
		err error
	}
	resCh := make(chan actionOutcome, 1)
	go func() {
		res, aErr := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
			Action:   browser.ActionFill,
			Selector: &sel,
			Value:    &val,
		}, askWaitCtx)
		resCh <- actionOutcome{res: res, err: aErr}
	}()

	card1 := waitPendingCard(botinbox.KindBrowserWrite, nil)
	// TabMutex MUST NOT be held while awaiting human approval.
	tabMu := env.svc.Ledger().TabMutex(tab.BrowserTabID)
	if !tabMu.TryLock() {
		t.Fatalf("TabMutex must not be held while ExecuteAction is waiting for approval")
	}
	tabMu.Unlock()

	resolved1, err := env.inbox.Resolve(ctx, card1.ID, botinbox.ResolveInput{
		Decision:            "allow",
		ExpectedArgsHash:    card1.ArgsHash,
		RequireHighRiskHash: true,
	})
	if err != nil {
		t.Fatalf("resolve card1 allow: %v", err)
	}
	if !env.waiters.Notify(card1.ID, resolved1) {
		t.Fatalf("expected inline waiter registered for %s", card1.ID)
	}
	out1 := <-resCh
	if out1.err != nil || !out1.res.OK || out1.res.ApprovalRequired {
		t.Fatalf("expected inline-approved action to succeed immediately, got res=%+v err=%v", out1.res, out1.err)
	}
	mu.Lock()
	gotFilled := filledValue
	mu.Unlock()
	if !strings.Contains(gotFilled, val) {
		t.Fatalf("expected driver invoked with %q, got %q", val, gotFilled)
	}

	// 2. Strict "once" semantics + inline deny: invoking the exact same action a second time
	//    MUST create a new pending card; denying it wakes immediately with PERMISSION_DENIED.
	resCh2 := make(chan actionOutcome, 1)
	go func() {
		res, aErr := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
			Action:   browser.ActionFill,
			Selector: &sel,
			Value:    &val,
		}, askWaitCtx)
		resCh2 <- actionOutcome{res: res, err: aErr}
	}()
	card2 := waitPendingCard(botinbox.KindBrowserWrite, map[string]struct{}{card1.ID: {}})
	if card2.ID == card1.ID {
		t.Fatalf("expected a new pending card after consuming card1, got same ID %s", card2.ID)
	}
	resolved2, err := env.inbox.Resolve(ctx, card2.ID, botinbox.ResolveInput{
		Decision:            "deny",
		ExpectedArgsHash:    card2.ArgsHash,
		RequireHighRiskHash: true,
	})
	if err != nil {
		t.Fatalf("resolve card2 deny: %v", err)
	}
	if !env.waiters.Notify(card2.ID, resolved2) {
		t.Fatalf("expected inline waiter registered for %s", card2.ID)
	}
	out2 := <-resCh2
	if out2.err != nil || out2.res.OK || out2.res.ApprovalRequired || out2.res.ErrorCode == nil || *out2.res.ErrorCode != "PERMISSION_DENIED" {
		t.Fatalf("expected explicit PERMISSION_DENIED on human deny, got res=%+v err=%v", out2.res, out2.err)
	}

	// 3. Timeout -> pending dedup -> out-of-band approve -> single-use retry consume -> next call asks again.
	timeoutVal := "retry-after-timeout"
	timeoutCtx := askWaitCtx
	timeoutCtx.ApprovalWaitTimeout = 40 * time.Millisecond
	timedOutRes, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:   browser.ActionFill,
		Selector: &sel,
		Value:    &timeoutVal,
	}, timeoutCtx)
	if err != nil || timedOutRes.OK || !timedOutRes.ApprovalRequired || timedOutRes.ApprovalInboxItemID == nil ||
		timedOutRes.ErrorCode == nil || *timedOutRes.ErrorCode != "APPROVAL_REQUIRED" {
		t.Fatalf("expected APPROVAL_REQUIRED on waiter timeout, got res=%+v err=%v", timedOutRes, err)
	}
	pendingID := *timedOutRes.ApprovalInboxItemID

	// Non-blocking retry while still pending must reuse the exact same pending card (no duplicate cards).
	nonBlockingCtx := askWaitCtx
	nonBlockingCtx.WaitForApproval = false
	dedupRes, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:   browser.ActionFill,
		Selector: &sel,
		Value:    &timeoutVal,
	}, nonBlockingCtx)
	if err != nil || dedupRes.ApprovalInboxItemID == nil || *dedupRes.ApprovalInboxItemID != pendingID {
		t.Fatalf("expected pending card dedup to reuse %s, got res=%+v err=%v", pendingID, dedupRes, err)
	}

	// Approve out-of-band (no active waiter).
	pendingItem, err := env.inbox.GetItem(ctx, pendingID)
	if err != nil {
		t.Fatalf("get pending card: %v", err)
	}
	if _, err := env.inbox.Resolve(ctx, pendingID, botinbox.ResolveInput{
		Decision:            "allow",
		ExpectedArgsHash:    pendingItem.ArgsHash,
		RequireHighRiskHash: true,
	}); err != nil {
		t.Fatalf("resolve timed-out pending card: %v", err)
	}

	// First retry consumes pendingID once and succeeds without waiting.
	retryRes, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:   browser.ActionFill,
		Selector: &sel,
		Value:    &timeoutVal,
	}, askWaitCtx)
	if err != nil || !retryRes.OK {
		t.Fatalf("expected retry to consume approved card once and succeed, got res=%+v err=%v", retryRes, err)
	}

	// Second call after single-use consumption must NOT replay; it must require a fresh approval card.
	replayRes, err := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
		Action:   browser.ActionFill,
		Selector: &sel,
		Value:    &timeoutVal,
	}, nonBlockingCtx)
	if err != nil || replayRes.OK || !replayRes.ApprovalRequired || replayRes.ApprovalInboxItemID == nil || *replayRes.ApprovalInboxItemID == pendingID {
		t.Fatalf("expected fresh approval card after single-use consumption, got res=%+v err=%v", replayRes, err)
	}

	// 4. Human takeover during approval wait: ExecuteAction re-checks ControlOwner/ControlEpoch under TabMutex
	//    after waking up and aborts with BROWSER_HANDOFF_ACTIVE instead of executing over the human.
	takeoverSel := "#takeover-field"
	takeoverVal := "blocked-by-takeover"
	resChTakeover := make(chan actionOutcome, 1)
	go func() {
		res, aErr := env.svc.ExecuteAction(ctx, tab.BrowserTabID, browser.ActionRequest{
			Action:   browser.ActionFill,
			Selector: &takeoverSel,
			Value:    &takeoverVal,
		}, askWaitCtx)
		resChTakeover <- actionOutcome{res: res, err: aErr}
	}()
	cardTakeover := waitPendingCard(botinbox.KindBrowserWrite, map[string]struct{}{
		card1.ID:                       {},
		card2.ID:                       {},
		pendingID:                      {},
		*replayRes.ApprovalInboxItemID: {},
	})
	if _, err := env.svc.TakeoverHandoff(ctx, tab.BrowserTabID, nil, nil, nil); err != nil {
		t.Fatalf("takeover during approval wait failed: %v", err)
	}
	resolvedTakeover, err := env.inbox.Resolve(ctx, cardTakeover.ID, botinbox.ResolveInput{
		Decision:            "allow",
		ExpectedArgsHash:    cardTakeover.ArgsHash,
		RequireHighRiskHash: true,
	})
	if err != nil {
		t.Fatalf("resolve takeover card: %v", err)
	}
	env.waiters.Notify(cardTakeover.ID, resolvedTakeover)
	outTakeover := <-resChTakeover
	if outTakeover.err != nil || outTakeover.res.OK || outTakeover.res.ErrorCode == nil || *outTakeover.res.ErrorCode != "BROWSER_HANDOFF_ACTIVE" {
		t.Fatalf("expected BROWSER_HANDOFF_ACTIVE after human takeover during approval wait, got res=%+v err=%v", outTakeover.res, outTakeover.err)
	}
}
