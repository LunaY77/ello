package workspacert_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/biz/service/workspacert/files"
	"github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
	"github.com/LunaY77/ello/server/pkg/watcher"
)

func initRealGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@ello.local")
	runGit("config", "user.name", "Ello Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "chore: initial commit")
}

func shellEchoSleepCmd(marker string) (shell string, args []string) {
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/d", "/c", "echo " + marker + " & ping -n 10 127.0.0.1 >NUL"}
	}
	return "/bin/sh", []string{"-c", "echo " + marker + "; sleep 10"}
}

type workbenchShellCmdBuilder struct {
	shellKind string
}

func newWorkbenchShellCmdBuilder(t *testing.T, defaultShell string) workbenchShellCmdBuilder {
	t.Helper()
	resolved, err := terminal.ResolveShell("", defaultShell)
	if err != nil {
		t.Fatalf("ResolveShell failed: %v", err)
	}
	norm := strings.ReplaceAll(resolved, `\`, "/")
	base := norm
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		base = norm[idx+1:]
	}
	switch strings.ToLower(base) {
	case "pwsh.exe", "powershell.exe", "pwsh", "powershell":
		return workbenchShellCmdBuilder{shellKind: "powershell"}
	case "cmd.exe", "cmd":
		return workbenchShellCmdBuilder{shellKind: "cmd"}
	default:
		return workbenchShellCmdBuilder{shellKind: "posix"}
	}
}

func (b workbenchShellCmdBuilder) keepAlive(marker string) string {
	switch b.shellKind {
	case "powershell":
		return fmt.Sprintf("Write-Output '%s'; Start-Sleep -Seconds 30", marker)
	case "cmd":
		return fmt.Sprintf("echo %s & ping -n 30 127.0.0.1 >NUL", marker)
	default:
		return fmt.Sprintf("echo %s; sleep 30", marker)
	}
}

func (b workbenchShellCmdBuilder) crashExit(marker string, code int) string {
	switch b.shellKind {
	case "powershell":
		return fmt.Sprintf("Write-Output '%s'; exit %d", marker, code)
	case "cmd":
		return fmt.Sprintf("echo %s & exit %d", marker, code)
	default:
		return fmt.Sprintf("echo %s; exit %d", marker, code)
	}
}

type stubTreeGuard struct {
	attachErrFn func(pid int) error
	attachCalls *atomic.Int32
	closed      atomic.Bool
}

func (g *stubTreeGuard) ConfigureCmd(_ *exec.Cmd) {}

func (g *stubTreeGuard) Attach(pid int) error {
	if g.attachCalls != nil {
		g.attachCalls.Add(1)
	}
	if g.attachErrFn != nil {
		return g.attachErrFn(pid)
	}
	return nil
}

func (g *stubTreeGuard) AssignedPIDs() []int { return nil }
func (g *stubTreeGuard) IsOpen() bool        { return !g.closed.Load() }

func (g *stubTreeGuard) Terminate(_ context.Context, _ time.Duration) (proc.StopSignal, error) {
	g.closed.Store(true)
	return proc.StopSignalNone, nil
}

func (g *stubTreeGuard) CloseWithoutKill() error {
	g.closed.Store(true)
	return nil
}

func (g *stubTreeGuard) Close() error {
	g.closed.Store(true)
	return nil
}

// TestTerminalServiceLifecycleAndEnvFilter covers terminal lifecycle routes and env filtering,
// CredentialFilter secret stripping, CWD sandboxing, and real pkg/pty lifecycle.
func TestTerminalServiceLifecycleAndEnvFilter(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()
	root := t.TempDir()
	db := openTestDB(t)
	_, wtID, _, _ := seedWorktreeAndSession(t, db, root)

	// 1. CredentialFilter strips blocked names, prefixes, and registered secret values.
	reg := eventbus.NewInMemorySecretRegistry(0, 0, "super_secret_runtime_token_999")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
	cf := terminal.NewCredentialFilter(terminal.CredentialFilterConfig{Redactor: redactor})
	sanitized := cf.SanitizeEnv(
		[]string{
			"PATH=/usr/bin",
			"ELLO_API_TOKEN=secret1",
			"ELLO_CUSTOM_SECRET=secret2",
			"LARK_APP_SECRET=secret3",
			"CUSTOM_LEAK=contains_super_secret_runtime_token_999_here",
			"SAFE_VAR=keep_me",
			"SHLVL=3",
		},
		map[string]string{"EXTRA_SAFE": "yes", "ELLO_BRIDGE_TOKEN": "drop"},
		root,
		"xterm-256color",
	)
	envMap := make(map[string]string, len(sanitized))
	for _, kv := range sanitized {
		k, v, _ := strings.Cut(kv, "=")
		envMap[k] = v
	}
	for _, forbidden := range []string{"ELLO_API_TOKEN", "ELLO_CUSTOM_SECRET", "LARK_APP_SECRET", "CUSTOM_LEAK", "ELLO_BRIDGE_TOKEN", "SHLVL"} {
		if _, exists := envMap[forbidden]; exists {
			t.Fatalf("expected %s to be stripped from sanitized env", forbidden)
		}
	}
	if envMap["SAFE_VAR"] != "keep_me" || envMap["EXTRA_SAFE"] != "yes" || envMap["TERM"] != "xterm-256color" {
		t.Fatalf("unexpected sanitized env: %+v", envMap)
	}

	// 2. Real PTY lifecycle via TerminalService.
	var invalidated []string
	bus := &fakeGlobalBus{}
	svc := terminal.NewService(terminal.ServiceConfig{
		DB:               db,
		CredentialFilter: cf,
		GlobalBus:        bus,
		PortInvalidator:  func(wid string) { invalidated = append(invalidated, wid) },
	})
	defer func() { _ = svc.Close() }()

	// Reject escaping CWD before spawning PTY.
	if _, err := svc.CreateTerminal(ctx, terminal.CreateInput{
		WorktreeID: wtID,
		Cwd:        "../outside",
	}); !errors.Is(err, errno.HardBlockedL3) {
		t.Fatalf("expected HardBlockedL3 for escaping cwd, got %v", err)
	}

	sh, args := shellEchoSleepCmd("PTY_HELLO_187")
	snap, err := svc.CreateTerminal(ctx, terminal.CreateInput{
		WorktreeID: wtID,
		Shell:      sh,
		Args:       args,
		Cols:       100,
		Rows:       30,
		Title:      "dev-shell",
	})
	if err != nil {
		t.Fatalf("CreateTerminal: %v", err)
	}
	if !strings.HasPrefix(snap.ID, terminal.PrefixTerminal) || snap.Cols != 100 || snap.Rows != 30 || snap.Status != "running" {
		t.Fatalf("unexpected terminal snapshot: %+v", snap)
	}

	// GET /v1/worktrees/{wid}/terminals.
	listResp, err := svc.ListTerminals(ctx, wtID, false)
	if err != nil || len(listResp.Items) != 1 || listResp.Items[0].ID != snap.ID {
		t.Fatalf("ListTerminals: (%+v, %v)", listResp, err)
	}

	// POST /v1/terminals/{tid}/resize.
	resized, err := svc.ResizeTerminal(ctx, snap.ID, 132, 42)
	if err != nil || resized.Cols != 132 || resized.Rows != 42 {
		t.Fatalf("ResizeTerminal: (%+v, %v)", resized, err)
	}

	// POST /v1/terminals/{tid}/signal.
	if _, err := svc.SignalTerminal(ctx, snap.ID, "SIGBOGUS"); !errors.Is(err, errno.InvalidParameter) {
		t.Fatalf("expected InvalidParameter for unsupported signal, got %v", err)
	}
	sigRes, err := svc.SignalTerminal(ctx, snap.ID, "SIGINT")
	if err != nil || sigRes.Signal != "SIGINT" {
		t.Fatalf("SignalTerminal(SIGINT): (%+v, %v)", sigRes, err)
	}

	// DELETE /v1/terminals/{tid}.
	delRes, err := svc.DeleteTerminal(ctx, snap.ID)
	if err != nil || !delRes.Deleted {
		t.Fatalf("DeleteTerminal: (%+v, %v)", delRes, err)
	}
	if _, err := svc.GetTerminal(ctx, snap.ID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected ResourceNotFound after delete, got %v", err)
	}
	if len(invalidated) < 2 {
		t.Fatalf("expected port cache invalidations on create & delete, got %v", invalidated)
	}
}

type staticPIDProvider struct {
	entries map[string][]terminal.RootPIDEntry
}

func (p staticPIDProvider) GetWorktreeRootPIDs(worktreeID string) []terminal.RootPIDEntry {
	return p.entries[worktreeID]
}

// TestPortScannerDiscoveryAndCacheTTL covers listening port discovery: live TCP listener discovery,
// lsof -F pcn & table parsing, BuildPortURL normalization, and 5s TTL caching.
func TestPortScannerDiscoveryAndCacheTTL(t *testing.T) {
	ctx := context.Background()

	// 1. Verify lsof parser (both -F pcn and table format) + BuildPortURL.
	fieldOut := "p1234\ncnode\nn*:3000\nn[::1]:8443\np5678\ncpython3\nn127.0.0.1:443\n"
	parsedField := ports.ParseLsofOutput(fieldOut)
	if len(parsedField) != 3 || parsedField[0].Port != 3000 || parsedField[1].Host != "::1" || parsedField[2].Port != 443 {
		t.Fatalf("ParseLsofOutput(-F pcn) = %+v", parsedField)
	}
	tableOut := "COMMAND  PID USER   FD   TYPE DEVICE SIZE/OFF NODE NAME\nnode\\x20js 1234 user 20u IPv4 0x1 0t0 TCP 0.0.0.0:5173 (LISTEN)\n"
	parsedTable := ports.ParseLsofOutput(tableOut)
	if len(parsedTable) != 1 || parsedTable[0].ProcessName != "node js" || parsedTable[0].Port != 5173 {
		t.Fatalf("ParseLsofOutput(table) = %+v", parsedTable)
	}
	if u := ports.BuildPortURL("0.0.0.0", 5173); u != "http://localhost:5173" {
		t.Fatalf("BuildPortURL(0.0.0.0, 5173) = %q", u)
	}
	if u := ports.BuildPortURL("127.0.0.1", 443); u != "https://127.0.0.1:443" {
		t.Fatalf("BuildPortURL(127.0.0.1, 443) = %q", u)
	}
	if u := ports.BuildPortURL("::1", 8080); u != "http://[::1]:8080" {
		t.Fatalf("BuildPortURL(::1, 8080) = %q", u)
	}

	// 2. Real OS TCP listener owned by current process discovered by platform scanner.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	defer func() { _ = ln.Close() }()
	listenPort := ln.Addr().(*net.TCPAddr).Port
	termID := "term_self"

	liveScanner := ports.NewScanner(ports.Config{
		PIDProviders: []terminal.WorktreePIDProvider{
			staticPIDProvider{entries: map[string][]terminal.RootPIDEntry{
				"wt_live": {{TerminalID: &termID, PID: os.Getpid()}},
			}},
		},
	})
	liveResp, err := liveScanner.ListWorktreePorts(ctx, "wt_live", true)
	if err != nil {
		t.Fatalf("ListWorktreePorts live: %v", err)
	}
	foundLive := false
	for _, p := range liveResp.Items {
		if p.Port == listenPort && p.PID == os.Getpid() && p.TerminalID != nil && *p.TerminalID == termID {
			foundLive = true
		}
	}
	if !foundLive {
		t.Fatalf("expected platform PortScanner to discover live port %d (pid=%d), got %+v", listenPort, os.Getpid(), liveResp.Items)
	}

	// 3. Deterministic 5s TTL cache hit & expiry using virtual clock (zero time.Sleep).
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	scanCalls := 0
	cachedScanner := ports.NewScanner(ports.Config{
		CacheTTL: 5 * time.Second,
		Clock:    func() time.Time { return now },
		PIDProviders: []terminal.WorktreePIDProvider{
			staticPIDProvider{entries: map[string][]terminal.RootPIDEntry{
				"wt_cache": {{TerminalID: &termID, PID: 4242}},
			}},
		},
		PIDTreeResolver: func(_ context.Context, roots []terminal.RootPIDEntry) map[int]*string {
			return map[int]*string{4242: roots[0].TerminalID}
		},
		CommandRunner: func(_ context.Context, _ []string, _ time.Duration) (ports.CommandOutput, error) {
			scanCalls++
			return ports.CommandOutput{ReturnCode: 0, Stdout: "p4242\ncvite\nn127.0.0.1:5173\n"}, nil
		},
	})
	if _, err := cachedScanner.ScanWorktree(ctx, "wt_cache", false); err != nil {
		t.Fatal(err)
	}
	if _, err := cachedScanner.ScanWorktree(ctx, "wt_cache", false); err != nil {
		t.Fatal(err)
	}
	if scanCalls != 1 {
		t.Fatalf("expected 1 scan within TTL cache window, got %d", scanCalls)
	}
	now = now.Add(6 * time.Second)
	if _, err := cachedScanner.ScanWorktree(ctx, "wt_cache", false); err != nil {
		t.Fatal(err)
	}
	if scanCalls != 2 {
		t.Fatalf("expected cache miss after 6s TTL expiry, got %d calls", scanCalls)
	}
}

// TestWatcherBridgeDebouncedGlobalSSEAndCallbacks covers debounced fs and git
// global SSE events, ref-counting, glob callbacks, and zero-leak Close.
func TestWatcherBridgeDebouncedGlobalSSEAndCallbacks(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()
	root := t.TempDir()

	var mu sync.Mutex
	fsCh := make(chan recordedGlobalEvent, 8)
	gitCh := make(chan recordedGlobalEvent, 8)
	bus := &fakeGlobalBus{
		onPub: func(ev recordedGlobalEvent) {
			mu.Lock()
			defer mu.Unlock()
			if ev.entity == "fs" && ev.eventName == "fs.changed" {
				fsCh <- ev
			}
			if ev.entity == "git" && ev.eventName == "git.status_dirty" {
				gitCh <- ev
			}
		},
	}

	bridge := files.NewWatcherBridge(files.WatcherBridgeConfig{
		GlobalBus: bus,
		WatcherConfig: watcher.Config{
			Debounce:    40 * time.Millisecond,
			MaxDebounce: 120 * time.Millisecond,
		},
	})
	defer func() { _ = bridge.Close() }()

	cbCh := make(chan files.FsChangeBatch, 4)
	cbID, err := bridge.RegisterCallback(func(batch files.FsChangeBatch) {
		cbCh <- batch
	}, "wt_watch", []string{"*.md"})
	if err != nil {
		t.Fatalf("RegisterCallback: %v", err)
	}
	defer bridge.UnregisterCallback(cbID)

	rc1, err := bridge.WatchWorktree(ctx, "wt_watch", root, "proj_1")
	if err != nil || rc1 != 1 {
		t.Fatalf("WatchWorktree(1): (%d, %v)", rc1, err)
	}
	rc2, err := bridge.WatchWorktree(ctx, "wt_watch", root, "proj_1")
	if err != nil || rc2 != 2 || bridge.RefCount("wt_watch") != 2 {
		t.Fatalf("WatchWorktree(2): (%d, %v)", rc2, err)
	}

	// Trigger a real file write inside the watched temp directory.
	if err := os.WriteFile(filepath.Join(root, "NOTES.md"), []byte("hello watcher\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case ev := <-fsCh:
		if ev.entityID != "wt_watch" || ev.scope["project_id"] != "proj_1" {
			t.Fatalf("unexpected fs.changed event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fs.changed Global SSE event")
	}

	select {
	case ev := <-gitCh:
		if ev.entityID != "wt_watch" {
			t.Fatalf("unexpected git.status_dirty event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for git.status_dirty Global SSE event")
	}

	select {
	case batch := <-cbCh:
		if len(batch.Changes) == 0 || batch.Changes[0].Path != "NOTES.md" {
			t.Fatalf("unexpected callback batch: %+v", batch)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for glob-filtered callback")
	}

	if rem := bridge.UnwatchWorktree("wt_watch"); rem != 1 {
		t.Fatalf("expected refCount=1 after first unwatch, got %d", rem)
	}
	if rem := bridge.UnwatchWorktree("wt_watch"); rem != 0 {
		t.Fatalf("expected refCount=0 after second unwatch, got %d", rem)
	}
	if len(bridge.ActiveKeys()) != 0 {
		t.Fatalf("expected zero active watch keys, got %v", bridge.ActiveKeys())
	}
}

type fakeSessionPublisher struct {
	mu      sync.Mutex
	subs    map[string]int
	onEvent func(sessionID, eventType string, payload map[string]any)
}

func (f *fakeSessionPublisher) SubscriberCount(sessionID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subs[sessionID]
}

func (f *fakeSessionPublisher) PublishSessionEvent(sessionID, eventType, _, _ string, payload any) {
	if f.onEvent != nil {
		f.onEvent(sessionID, eventType, payloadToMap(payload))
	}
}

// TestWorkbenchServiceAllEndpointsAndRollback covers workbench ack and all 6 internal workbench endpoints.
func TestWorkbenchServiceAllEndpointsAndRollback(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()
	root := t.TempDir()
	elloHome := t.TempDir()
	db := openTestDB(t)
	_, wtID, botID, sessID := seedWorktreeAndSession(t, db, root)

	// Prepare local HTML and Markdown files inside bound worktree and scratch dir.
	if err := os.WriteFile(filepath.Join(root, "preview.html"), []byte("<h1>Hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Doc\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scratchDir := safefs.ScratchDirFor(elloHome, sessID)
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratchDir, "card.html"), []byte("<p>scratch</p>"), 0o644); err != nil {
		t.Fatal(err)
	}

	termSvc := terminal.NewService(terminal.ServiceConfig{DB: db})
	defer func() { _ = termSvc.Close() }()

	reg := eventbus.NewInMemorySecretRegistry(0, 0, "wb_top_secret_value_888")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	var wbSvc *workbench.Service
	pub := &fakeSessionPublisher{
		subs: map[string]int{sessID: 1},
		onEvent: func(_ string, eventType string, payload map[string]any) {
			if eventType == "workbench.command" {
				if cmdID, ok := payload["command_id"].(string); ok && wbSvc != nil {
					_, _ = wbSvc.RecordAck(cmdID, "layout_applied", nil)
				}
			}
		},
	}
	wbSvc = workbench.NewService(workbench.ServiceConfig{
		DB:               db,
		ElloHome:         elloHome,
		Terminals:        termSvc,
		Leases:           proc.NewLeaseManager(proc.WithTermGrace(200 * time.Millisecond)),
		SessionPublisher: pub,
		Redactor:         redactor,
		AckWaitTimeout:   2 * time.Second,
		ProbeInterval:    25 * time.Millisecond,
	})

	caller := workbench.CallerScope{
		RunID:      "run_wb_1",
		SessionID:  sessID,
		BotID:      botID,
		WorktreeID: wtID,
		Harness:    "native",
	}

	// 1. RecordAck validation + cross-scope 403 guard.
	if _, err := wbSvc.RecordAck("", "layout_applied", nil); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for empty command_id, got %v", err)
	}
	if _, err := wbSvc.ListSpace(ctx, caller, "other_bot", ""); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("expected WorkbenchScopeForbidden for cross-bot access, got %v", err)
	}

	// 2. browser/open: http(s), bound-worktree .html, reject ello-preview:// and scratch HTML.
	bHTTP, err := wbSvc.BrowserOpen(ctx, caller, workbench.SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:5173/app",
		Split:       "right",
		ReuseOrigin: true,
	})
	if err != nil || bHTTP.Pane != "secondary" || bHTTP.TabKind != "browser" || bHTTP.AckStatus != "layout_applied" {
		t.Fatalf("BrowserOpen(http): (%+v, %v)", bHTTP, err)
	}
	bHTML, err := wbSvc.BrowserOpen(ctx, caller, workbench.SpaceBrowserOpenRequest{URL: "preview.html"})
	if err != nil || !strings.HasPrefix(bHTML.URL, "file://") {
		t.Fatalf("BrowserOpen(local html): (%+v, %v)", bHTML, err)
	}
	if _, err := wbSvc.BrowserOpen(ctx, caller, workbench.SpaceBrowserOpenRequest{URL: "ello-preview://foo"}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for removed ello-preview://, got %v", err)
	}
	if _, err := wbSvc.BrowserOpen(ctx, caller, workbench.SpaceBrowserOpenRequest{URL: filepath.Join(scratchDir, "card.html")}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError blocking scratch dir local file://, got %v", err)
	}

	// 3. file/open: HTML -> browser, Markdown -> preview, line -> source.
	fHTML, err := wbSvc.FileOpen(ctx, caller, workbench.SpaceFileOpenRequest{Path: "preview.html"})
	if err != nil || fHTML.TabKind != "browser" {
		t.Fatalf("FileOpen(html) should open browser tab: (%+v, %v)", fHTML, err)
	}
	fMD, err := wbSvc.FileOpen(ctx, caller, workbench.SpaceFileOpenRequest{Path: "README.md"})
	if err != nil || fMD.TabKind != "file" || fMD.ViewMode == nil || *fMD.ViewMode != "preview" {
		t.Fatalf("FileOpen(md) expected preview mode: (%+v, %v)", fMD, err)
	}
	line2 := 2
	fLine, err := wbSvc.FileOpen(ctx, caller, workbench.SpaceFileOpenRequest{Path: "README.md", Line: &line2})
	if err != nil || fLine.ViewMode == nil || *fLine.ViewMode != "source" {
		t.Fatalf("FileOpen(md, line=2) expected source mode: (%+v, %v)", fLine, err)
	}

	// 4. terminal/run + stage + list + cleanup.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	srvPort := srv.Listener.Addr().(*net.TCPAddr).Port

	shellCmds := newWorkbenchShellCmdBuilder(t, termSvc.DefaultShell())
	keepAliveCmd := shellCmds.keepAlive("READY_WB_187")
	stageRes, err := wbSvc.Stage(ctx, caller, workbench.SpaceStageRequest{
		Cmd:         keepAliveCmd,
		Name:        "dev-server",
		WaitPort:    &srvPort,
		WaitHTTP:    "/",
		WaitPattern: "READY_WB_187",
		Timeout:     10 * time.Second,
		Lease:       proc.LeaseLevelSession,
	})
	if err != nil || stageRes.LeaseID == "" || stageRes.AckStatus != "layout_applied" {
		t.Fatalf("Stage failed: (%+v, %v)", stageRes, err)
	}

	// Reuse active named terminal.
	reusedRes, err := wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
		Cmd:   keepAliveCmd,
		Name:  "dev-server",
		Reuse: true,
	})
	if err != nil || !reusedRes.Reused || reusedRes.TerminalID != stageRes.TerminalID {
		t.Fatalf("TerminalRun(reuse=true) failed: (%+v, %v)", reusedRes, err)
	}

	// List active leases in scope.
	listRes, err := wbSvc.ListSpace(ctx, caller, "", "")
	if err != nil || len(listRes.Leases) != 1 || listRes.Leases[0].LeaseID != stageRes.LeaseID {
		t.Fatalf("ListSpace failed: (%+v, %v)", listRes, err)
	}

	// Cross-scope cleanup must return 403.
	otherCaller := workbench.CallerScope{RunID: "run_other", SessionID: "sess_other", BotID: "bot_other"}
	if _, err := wbSvc.Cleanup(ctx, otherCaller, workbench.SpaceCleanupRequest{LeaseID: stageRes.LeaseID}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("expected WorkbenchScopeForbidden for cross-scope cleanup, got %v", err)
	}

	// Cleanup owned lease stops terminal and clears active leases.
	cleanRes, err := wbSvc.Cleanup(ctx, caller, workbench.SpaceCleanupRequest{LeaseID: stageRes.LeaseID})
	if err != nil || !cleanRes.OK || cleanRes.Report.StoppedCount != 1 {
		t.Fatalf("Cleanup failed: (%+v, %v)", cleanRes, err)
	}

	// Premature crash during probe rolls back lease, preserves exact exit_code=2,
	// redacts secrets in tail_output, and leaves zero active leases in ListSpace.
	crashCmd := shellCmds.crashExit("FAIL_wb_top_secret_value_888", 2)
	_, probeErr := wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
		Cmd:         crashCmd,
		Name:        "crashing-srv",
		WaitPattern: "NEVER_PRINTED",
		Timeout:     5 * time.Second,
	})
	if !errors.Is(probeErr, errno.WorkbenchProbeFailed) {
		t.Fatalf("expected WorkbenchProbeFailed on premature exit, got %v", probeErr)
	}
	var eno errno.ErrNo
	if !errors.As(probeErr, &eno) {
		t.Fatalf("expected errno.ErrNo details on premature exit, got %T (%v)", probeErr, probeErr)
	}
	if eno.Details["exit_code"] != "2" {
		t.Fatalf("expected exit_code=2 in probe failure details, got %+v", eno.Details)
	}
	if strings.Contains(eno.Details["tail_output"], "wb_top_secret_value_888") {
		t.Fatalf("secret leaked in probe tail_output: %q", eno.Details["tail_output"])
	}
	if eno.Details["rolled_back"] != "true" {
		t.Fatalf("expected rolled_back=true in probe failure details: %+v", eno.Details)
	}
	listAfterCrash, err := wbSvc.ListSpace(ctx, caller, "", "")
	if err != nil || len(listAfterCrash.Leases) != 0 {
		t.Fatalf("expected zero active leases after premature-exit rollback, got (%+v, %v)", listAfterCrash, err)
	}
}

// TestWorkbenchServicePrematureAttachESRCHAndLeaseCleanup verifies that:
// (1) a child process that exits before or during LeaseManager.AttachTerminal
// (returning syscall.ESRCH) degrades to PID=0 attachment so waitForProbes
// reports WorkbenchProbeFailed with exit_code=2 and zero leaked leases;
// (2) ResolveShell, CreateTerminal, and non-exit AttachTerminal failure paths
// reclaim newly created leases cleanly without disturbing pre-existing leases.
func TestWorkbenchServicePrematureAttachESRCHAndLeaseCleanup(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()
	root := t.TempDir()
	elloHome := t.TempDir()
	db := openTestDB(t)
	_, wtID, botID, sessID := seedWorktreeAndSession(t, db, root)

	caller := workbench.CallerScope{
		RunID:      "run_wb_esrch",
		SessionID:  sessID,
		BotID:      botID,
		WorktreeID: wtID,
		Harness:    "native",
	}
	reg := eventbus.NewInMemorySecretRegistry(0, 0, "wb_esrch_secret_999")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	// 1. Simulated ESRCH during AttachTerminal degrades cleanly to PID=0 ->
	// WorkbenchProbeFailed with exit_code=2, redacted output, and zero leases.
	t.Run("premature_exit_esrch_degrades_to_probe_failed", func(t *testing.T) {
		termSvc := terminal.NewService(terminal.ServiceConfig{DB: db})
		defer func() { _ = termSvc.Close() }()
		shellCmds := newWorkbenchShellCmdBuilder(t, termSvc.DefaultShell())

		var attachCalls atomic.Int32
		esrchLeases := proc.NewLeaseManager(
			proc.WithTermGrace(200*time.Millisecond),
			proc.WithGuardFactory(func() (proc.TreeGuard, error) {
				return &stubTreeGuard{
					attachCalls: &attachCalls,
					attachErrFn: func(pid int) error {
						return fmt.Errorf("resolve pgid for pid %d: %w", pid, syscall.ESRCH)
					},
				}, nil
			}),
		)
		wbSvc := workbench.NewService(workbench.ServiceConfig{
			DB:            db,
			ElloHome:      elloHome,
			Terminals:     termSvc,
			Leases:        esrchLeases,
			Redactor:      redactor,
			ProbeInterval: 25 * time.Millisecond,
		})

		_, probeErr := wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
			Cmd:         shellCmds.crashExit("EARLY_wb_esrch_secret_999", 2),
			Name:        "early-exit-esrch",
			WaitPattern: "NEVER_PRINTED",
			Timeout:     5 * time.Second,
		})
		if !errors.Is(probeErr, errno.WorkbenchProbeFailed) {
			t.Fatalf("expected WorkbenchProbeFailed on ESRCH premature exit, got %v", probeErr)
		}
		var eno errno.ErrNo
		if !errors.As(probeErr, &eno) {
			t.Fatalf("expected errno.ErrNo, got %T (%v)", probeErr, probeErr)
		}
		if eno.Details["exit_code"] != "2" {
			t.Fatalf("expected exit_code=2, got %+v", eno.Details)
		}
		if eno.Details["rolled_back"] != "true" {
			t.Fatalf("expected rolled_back=true, got %+v", eno.Details)
		}
		if strings.Contains(eno.Details["tail_output"], "wb_esrch_secret_999") {
			t.Fatalf("secret leaked in tail_output: %q", eno.Details["tail_output"])
		}
		listRes, err := wbSvc.ListSpace(ctx, caller, "", "")
		if err != nil || len(listRes.Leases) != 0 {
			t.Fatalf("expected zero active leases after ESRCH rollback, got (%+v, %v)", listRes, err)
		}
	})

	// 2. Non-exit AttachTerminal error cleans up both spawned terminal and new lease.
	t.Run("attach_non_exit_error_reclaims_lease_and_terminal", func(t *testing.T) {
		termSvc := terminal.NewService(terminal.ServiceConfig{DB: db})
		defer func() { _ = termSvc.Close() }()
		shellCmds := newWorkbenchShellCmdBuilder(t, termSvc.DefaultShell())

		simErr := errors.New("simulated non-exit tree guard bind failure")
		failLeases := proc.NewLeaseManager(
			proc.WithTermGrace(200*time.Millisecond),
			proc.WithGuardFactory(func() (proc.TreeGuard, error) {
				return &stubTreeGuard{
					attachErrFn: func(_ int) error { return simErr },
				}, nil
			}),
		)
		wbSvc := workbench.NewService(workbench.ServiceConfig{
			DB:            db,
			ElloHome:      elloHome,
			Terminals:     termSvc,
			Leases:        failLeases,
			ProbeInterval: 25 * time.Millisecond,
		})

		_, runErr := wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
			Cmd:     shellCmds.keepAlive("ATTACH_FAIL_CLEANUP"),
			Name:    "attach-fail-srv",
			Timeout: 5 * time.Second,
		})
		if !errors.Is(runErr, simErr) {
			t.Fatalf("expected simulated attach error, got %v", runErr)
		}
		listRes, err := wbSvc.ListSpace(ctx, caller, "", "")
		if err != nil || len(listRes.Leases) != 0 {
			t.Fatalf("expected zero active leases after attach failure, got (%+v, %v)", listRes, err)
		}
		terms, err := termSvc.ListTerminals(ctx, wtID, true)
		if err != nil || len(terms.Items) != 0 {
			t.Fatalf("expected spawned terminal cleaned up after attach failure, got (%+v, %v)", terms, err)
		}
	})

	// 3. ResolveShell failure reclaims newly created lease (zero leaked leases).
	t.Run("resolve_shell_failure_reclaims_lease", func(t *testing.T) {
		termSvc := terminal.NewService(terminal.ServiceConfig{DB: db})
		defer func() { _ = termSvc.Close() }()

		wbSvc := workbench.NewService(workbench.ServiceConfig{
			DB:        db,
			ElloHome:  elloHome,
			Terminals: termSvc,
			Leases:    proc.NewLeaseManager(proc.WithTermGrace(200 * time.Millisecond)),
			ShellResolver: func(_, _ string) (string, error) {
				return "", errno.InvalidParameter.WithMessage("simulated shell unavailable")
			},
		})

		_, runErr := wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
			Cmd:  "echo noop",
			Name: "bad-shell",
		})
		if !errors.Is(runErr, errno.InvalidParameter) {
			t.Fatalf("expected InvalidParameter from ResolveShell failure, got %v", runErr)
		}
		listRes, err := wbSvc.ListSpace(ctx, caller, "", "")
		if err != nil || len(listRes.Leases) != 0 {
			t.Fatalf("expected zero active leases after ResolveShell failure, got (%+v, %v)", listRes, err)
		}
	})

	// 4. CreateTerminal failure reclaims newly created lease without touching an
	// already-active caller lease passed via req.LeaseID.
	t.Run("create_terminal_failure_reclaims_new_lease_only", func(t *testing.T) {
		termSvc := terminal.NewService(terminal.ServiceConfig{DB: db})
		defer func() { _ = termSvc.Close() }()

		wbSvc := workbench.NewService(workbench.ServiceConfig{
			DB:        db,
			ElloHome:  elloHome,
			Terminals: termSvc,
			Leases:    proc.NewLeaseManager(proc.WithTermGrace(200 * time.Millisecond)),
		})

		_, runErr := wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
			Cmd:  "echo noop",
			Name: "bad-cwd",
			Cwd:  "../outside",
		})
		if !errors.Is(runErr, errno.HardBlockedL3) {
			t.Fatalf("expected HardBlockedL3 from CreateTerminal escaping cwd, got %v", runErr)
		}
		listRes, err := wbSvc.ListSpace(ctx, caller, "", "")
		if err != nil || len(listRes.Leases) != 0 {
			t.Fatalf("expected zero active leases after CreateTerminal failure, got (%+v, %v)", listRes, err)
		}

		// Pre-existing active lease must NOT be reclaimed when a subsequent spawn fails.
		existing, err := wbSvc.LeaseManager().CreateOrReuse(proc.LeaseSpec{
			LeaseID:    "lease_existing_keep",
			Level:      proc.LeaseLevelSession,
			OwnerScope: caller.BotID + ":" + caller.SessionID,
			SessionID:  caller.SessionID,
			RunID:      caller.RunID,
		})
		if err != nil {
			t.Fatalf("seed existing lease: %v", err)
		}
		_, runErr = wbSvc.TerminalRun(ctx, caller, workbench.SpaceTerminalRunRequest{
			Cmd:     "echo noop",
			Name:    "bad-cwd-reuse-lease",
			Cwd:     "../outside",
			LeaseID: existing.LeaseID,
		})
		if !errors.Is(runErr, errno.HardBlockedL3) {
			t.Fatalf("expected HardBlockedL3 with existing lease, got %v", runErr)
		}
		listRes, err = wbSvc.ListSpace(ctx, caller, "", "")
		if err != nil || len(listRes.Leases) != 1 || listRes.Leases[0].LeaseID != existing.LeaseID {
			t.Fatalf("expected pre-existing lease preserved after CreateTerminal failure, got (%+v, %v)", listRes, err)
		}
		if _, err := wbSvc.Cleanup(ctx, caller, workbench.SpaceCleanupRequest{LeaseID: existing.LeaseID}); err != nil {
			t.Fatalf("cleanup existing lease: %v", err)
		}
	})
}

// TestWorkbenchAckTimeoutSynctest verifies ACK waiter timeout deterministically
// under Go 1.25 testing/synctest virtual time (zero real sleep).
func TestWorkbenchAckTimeoutSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		elloHome := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "doc.md"), []byte("# Hi\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pub := &fakeSessionPublisher{subs: map[string]int{"sess_sync": 1}}
		wb := workbench.NewService(workbench.ServiceConfig{
			ElloHome:         elloHome,
			SessionPublisher: pub,
			AckWaitTimeout:   1500 * time.Millisecond,
		})
		caller := workbench.CallerScope{RunID: "run_s", SessionID: "sess_sync", BotID: "bot_s"}
		res, err := wb.BrowserOpen(context.Background(), caller, workbench.SpaceBrowserOpenRequest{
			URL: "http://127.0.0.1:3000",
		})
		if err != nil {
			t.Fatalf("BrowserOpen: %v", err)
		}
		if res.AckStatus != "pending" {
			t.Fatalf("expected pending ack status after virtual timeout, got %q", res.AckStatus)
		}
	})
}

// TestInternalWorktreeServiceAll4Routes covers all 4 internal worktree endpoints with a real Git repo.
func TestInternalWorktreeServiceAll4Routes(t *testing.T) {
	middleware.RegisterGoPoolPanicHandler(nil)
	ctx := context.Background()
	repoDir := t.TempDir()
	initRealGitRepo(t, repoDir)
	wtBase := t.TempDir()

	db := openTestDB(t)
	now := db.NowISO()
	for _, b := range []model.Bot{
		{ID: "bot_dev", Name: "DevBot", NameKey: "devbot", Icon: "code", Color: "indigo", Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "inherit", ComputerTarget: "local", WhoCanAsk: "owner_only", ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "bot_rev", Name: "RevBot", NameKey: "revbot", Icon: "code", Color: "indigo", Enabled: 1, DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "inherit", ComputerTarget: "local", WhoCanAsk: "owner_only", ToolsConfigJSON: "{}", AllowedSkillsJSON: "[]", PatrolConfigJSON: "{}", MemTidyConfigJSON: "{}", NotifyPrefsJSON: "{}", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Bot.WithContext(ctx).Create(&b); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}

	wsSvc := workspace.NewService(workspace.ServiceConfig{
		DB:               db,
		WorktreesBaseDir: wtBase,
	})
	proj, err := wsSvc.RegisterProject(ctx, repoDir, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	for _, s := range []model.Session{
		{ID: "sess_1", BotID: "bot_dev", ProjectID: &proj.Id, SessionKind: "project", Title: "S1", HarnessID: "native", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "sess_2", BotID: "bot_rev", ProjectID: &proj.Id, SessionKind: "project", Title: "S2", HarnessID: "native", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(&s); err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}

	intSvc := workspacert.NewInternalWorktreeService(db, wsSvc)
	scope := workspacert.InternalWorktreeScope{
		RunID:     "run_1",
		SessionID: "sess_1",
		BotID:     "bot_dev",
		ProjectID: proj.Id,
	}

	// Cross-project access must fail with 403.
	if _, err := intSvc.ListWorktrees(ctx, scope, workspacert.InternalWorktreeListInput{ProjectID: "proj_other"}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected Forbidden on cross-project list, got %v", err)
	}

	// POST /internal/v1/worktree/create with exclusive lease.
	createRes, err := intSvc.CreateWorktree(ctx, scope, workspacert.InternalCreateWorktreeInput{
		Branch:       "feat/internal-wt-test",
		CreateBranch: true,
		AcquireLease: true,
		LeaseMode:    "exclusive",
	})
	if err != nil || len(createRes.Worktrees) != 1 || len(createRes.LeasedWorktreeIDs) != 1 {
		t.Fatalf("CreateWorktree: (%+v, %v)", createRes, err)
	}
	newWTID := createRes.Worktrees[0].Id

	// Conflicting lease from another holder must return WorkspaceConflict.
	if err := intSvc.AcquireWorktreeLease(ctx, newWTID, nil, "sess_2", "shared_readonly"); !errors.Is(err, errno.WorkspaceConflict) {
		t.Fatalf("expected WorkspaceConflict against exclusive lease, got %v", err)
	}

	// GET /internal/v1/worktree returns worktrees with batch-loaded lease info.
	listRes, err := intSvc.ListWorktrees(ctx, scope, workspacert.InternalWorktreeListInput{})
	if err != nil || len(listRes.Items) != 2 {
		t.Fatalf("ListWorktrees: (%+v, %v)", listRes, err)
	}
	foundLeased := false
	for _, item := range listRes.Items {
		if item.Worktree.Id == newWTID && item.Lease != nil && item.Lease.Mode == "exclusive" {
			foundLeased = true
		}
	}
	if !foundLeased {
		t.Fatalf("expected new worktree %s to include exclusive lease in list response", newWTID)
	}

	// POST /internal/v1/worktree/handover: unauthorized bot blocked, owner succeeds.
	unauthScope := workspacert.InternalWorktreeScope{RunID: "run_x", SessionID: "sess_x", BotID: "bot_rev", ProjectID: proj.Id}
	if _, err := intSvc.HandoverWorktree(ctx, unauthScope, workspacert.InternalHandoverWorktreeInput{
		WorktreeID:  newWTID,
		TargetBotID: "bot_rev",
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected Forbidden for non-owner handover, got %v", err)
	}
	handoverRes, err := intSvc.HandoverWorktree(ctx, scope, workspacert.InternalHandoverWorktreeInput{
		WorktreeID:    newWTID,
		TargetBotID:   "bot_rev",
		HarnessPolicy: "keep_current",
	})
	if err != nil || handoverRes.TargetBotId != "bot_rev" {
		t.Fatalf("HandoverWorktree: (%+v, %v)", handoverRes, err)
	}

	// After handover to bot_rev, previous owner bot_dev no longer holds a zombie
	// lease and cannot delete bot_rev's worktree; bot_rev can immediately lease
	// and release+delete the handed-over worktree without a 409 conflict.
	if _, err := intSvc.ReleaseWorktree(ctx, scope, workspacert.InternalReleaseWorktreeInput{
		WorktreeID:     newWTID,
		DeleteWorktree: true,
	}); !errors.Is(err, errno.Forbidden) {
		t.Fatalf("expected previous owner bot_dev delete after handover to fail Forbidden, got %v", err)
	}
	revScope := workspacert.InternalWorktreeScope{
		RunID:     "run_2",
		SessionID: "sess_2",
		BotID:     "bot_rev",
		ProjectID: proj.Id,
	}
	if err := intSvc.AcquireWorktreeLease(ctx, newWTID, nil, revScope.SessionID, "exclusive"); err != nil {
		t.Fatalf("new owner bot_rev AcquireWorktreeLease after handover failed: %v", err)
	}

	// POST /internal/v1/worktree/release: new owner releases lease and deletes clean worktree.
	relRes, err := intSvc.ReleaseWorktree(ctx, revScope, workspacert.InternalReleaseWorktreeInput{
		WorktreeID:     newWTID,
		DeleteWorktree: true,
		DeleteBranch:   true,
	})
	if err != nil || !relRes.LeaseReleased || !relRes.WorktreeDeleted {
		t.Fatalf("ReleaseWorktree: (%+v, %v)", relRes, err)
	}
	if _, err := wsSvc.GetWorktree(ctx, newWTID); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected ResourceNotFound after release+delete, got %v", err)
	}
	_ = fmt.Sprintf("verified %s", newWTID)
}

// TestInternalWorktreeLeaseUpgradeConflictAndOrdering verifies P1-1: when
// sess_a and sess_b both hold shared_readonly leases and sess_a appears before
// sess_b in table order, upgrading sess_a to exclusive MUST fail with
// WorkspaceConflict instead of short-circuiting and leaving conflicting leases.
func TestInternalWorktreeLeaseUpgradeConflictAndOrdering(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db := openTestDB(t)
	projID, wtID, botID, _ := seedWorktreeAndSession(t, db, root)
	now := db.NowISO()
	for _, sid := range []string{"sess_a", "sess_b"} {
		if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
			ID:          sid,
			BotID:       botID,
			ProjectID:   &projID,
			SessionKind: "project",
			Title:       sid,
			HarnessID:   "native",
			Revision:    1,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); err != nil {
			t.Fatalf("seed session %s: %v", sid, err)
		}
	}
	intSvc := workspacert.NewInternalWorktreeService(db, nil)

	if err := intSvc.AcquireWorktreeLease(ctx, wtID, nil, "sess_a", "shared_readonly"); err != nil {
		t.Fatalf("acquire sess_a shared_readonly: %v", err)
	}
	if err := intSvc.AcquireWorktreeLease(ctx, wtID, nil, "sess_b", "shared_readonly"); err != nil {
		t.Fatalf("acquire sess_b shared_readonly: %v", err)
	}

	// sess_a is ordered ahead of sess_b; upgrading to exclusive MUST be rejected.
	if err := intSvc.AcquireWorktreeLease(ctx, wtID, nil, "sess_a", "exclusive"); !errors.Is(err, errno.WorkspaceConflict) {
		t.Fatalf("expected WorkspaceConflict upgrading sess_a while sess_b holds shared_readonly, got %v", err)
	}

	leases, err := intSvc.ListWorktreeLeases(ctx, wtID)
	if err != nil || len(leases) != 2 {
		t.Fatalf("expected 2 active shared_readonly leases after rejected upgrade, got (%+v, %v)", leases, err)
	}
	if leases[0].HolderSessionID == nil || *leases[0].HolderSessionID != "sess_a" || leases[0].Mode != "shared_readonly" {
		t.Fatalf("expected first ordered lease to remain sess_a shared_readonly, got %+v", leases[0])
	}
	if leases[1].HolderSessionID == nil || *leases[1].HolderSessionID != "sess_b" || leases[1].Mode != "shared_readonly" {
		t.Fatalf("expected second ordered lease to remain sess_b shared_readonly, got %+v", leases[1])
	}

	// Once sess_b releases, sess_a can upgrade cleanly to exclusive.
	released, err := intSvc.ReleaseWorktreeLease(ctx, wtID, nil, "sess_b")
	if err != nil || !released {
		t.Fatalf("release sess_b: (%v, %v)", released, err)
	}
	if err := intSvc.AcquireWorktreeLease(ctx, wtID, nil, "sess_a", "exclusive"); err != nil {
		t.Fatalf("upgrade sess_a to exclusive after sess_b release: %v", err)
	}
	leases, err = intSvc.ListWorktreeLeases(ctx, wtID)
	if err != nil || len(leases) != 1 || leases[0].Mode != "exclusive" {
		t.Fatalf("expected single exclusive lease for sess_a, got (%+v, %v)", leases, err)
	}
}

func TestInternalWorktreeCreateRollbackOnLeaseFailure(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initRealGitRepo(t, root)
	wtBase := t.TempDir()

	db := openTestDB(t)
	wsSvc := workspace.NewService(workspace.ServiceConfig{
		DB:               db,
		WorktreesBaseDir: wtBase,
	})
	proj, err := wsSvc.RegisterProject(ctx, root, nil, nil, "local")
	if err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	intSvc := workspacert.NewInternalWorktreeService(db, wsSvc)

	// Missing both DispatchID and SessionID causes AcquireWorktreeLease to fail;
	// CreateWorktree MUST roll back the newly created worktree.
	_, err = intSvc.CreateWorktree(ctx, workspacert.InternalWorktreeScope{
		ProjectID: proj.Id,
	}, workspacert.InternalCreateWorktreeInput{
		ProjectID:    proj.Id,
		Branch:       "feat/rollback-orphan",
		CreateBranch: true,
		AcquireLease: true,
		LeaseMode:    "exclusive",
	})
	if err == nil {
		t.Fatal("expected CreateWorktree to fail when lease acquisition fails")
	}

	listed, err := wsSvc.ListWorktrees(ctx, proj.Id, false, "", 50)
	if err != nil {
		t.Fatalf("ListWorktrees: %v", err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("expected only primary worktree after rollback, got %d items: %+v", len(listed.Items), listed.Items)
	}
}
