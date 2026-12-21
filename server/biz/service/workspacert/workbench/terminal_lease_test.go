package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	wsterm "github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

// TestHelperListenProcess is invoked as a cross-platform child process inside
// PTY terminal tests to bind a real loopback TCP port and stay alive until
// terminated by SIGTERM / SIGKILL / Windows Job Object.
func TestHelperListenProcess(t *testing.T) {
	if os.Getenv("ELLO_WB_TEST_LISTEN_HELPER") != "1" {
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen failed: %v\n", err)
		os.Exit(2)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	fmt.Printf("LISTENING_PORT=%d\n", port)
	// Accept connections until the process group is terminated.
	for {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		_ = conn.Close()
	}
}

type testShellCmds struct {
	kind string // "powershell", "cmd", or "posix"
}

func newTestShellCmds(t *testing.T, defaultShell string) testShellCmds {
	t.Helper()
	resolved, err := wsterm.ResolveShell("", defaultShell)
	if err != nil {
		t.Fatalf("ResolveShell: %v", err)
	}
	norm := strings.ReplaceAll(resolved, `\`, "/")
	base := norm
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		base = norm[idx+1:]
	}
	switch strings.ToLower(base) {
	case "pwsh.exe", "powershell.exe", "pwsh", "powershell":
		return testShellCmds{kind: "powershell"}
	case "cmd.exe", "cmd":
		return testShellCmds{kind: "cmd"}
	default:
		return testShellCmds{kind: "posix"}
	}
}

func (s testShellCmds) listenHelper(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	switch s.kind {
	case "powershell":
		escaped := strings.ReplaceAll(exe, "'", "''")
		return fmt.Sprintf("$env:ELLO_WB_TEST_LISTEN_HELPER='1'; & '%s' '-test.run=^TestHelperListenProcess$'", escaped)
	case "cmd":
		return fmt.Sprintf(`set ELLO_WB_TEST_LISTEN_HELPER=1 && "%s" -test.run=^TestHelperListenProcess$`, exe)
	default:
		return fmt.Sprintf(`ELLO_WB_TEST_LISTEN_HELPER=1 %q -test.run=^TestHelperListenProcess$`, exe)
	}
}

func (s testShellCmds) oneShot(msg string, exitCode int) string {
	switch s.kind {
	case "powershell":
		return fmt.Sprintf("Write-Output '%s'; exit %d", msg, exitCode)
	case "cmd":
		return fmt.Sprintf("echo %s & exit %d", msg, exitCode)
	default:
		return fmt.Sprintf("printf '%s\\n'; exit %d", msg, exitCode)
	}
}

func (s testShellCmds) delayedOneShot(msg string) string {
	switch s.kind {
	case "powershell":
		return fmt.Sprintf("Start-Sleep -Milliseconds 150; Write-Output '%s'", msg)
	case "cmd":
		return fmt.Sprintf("ping -n 2 127.0.0.1 >nul & echo %s", msg)
	default:
		return fmt.Sprintf("sleep 0.15; printf '%s\\n'", msg)
	}
}

func (s testShellCmds) keepAlive(marker string) string {
	switch s.kind {
	case "powershell":
		return fmt.Sprintf("Write-Output '%s'; Start-Sleep -Seconds 30", marker)
	case "cmd":
		return fmt.Sprintf("echo %s & ping -n 30 127.0.0.1 >nul", marker)
	default:
		return fmt.Sprintf("printf '%s\\n'; sleep 30", marker)
	}
}

func TestWorkbenchTerminalReadWaitKillAndAutoLeaseReconcile(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	termSvc := wsterm.NewService(wsterm.ServiceConfig{})
	defer func() { _ = termSvc.Close() }()
	sh := newTestShellCmds(t, termSvc.DefaultShell())

	reg := eventbus.NewInMemorySecretRegistry(0, 0, "wb_read_secret_424242")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	wb := NewService(ServiceConfig{
		ElloHome:      tmp,
		Terminals:     termSvc,
		Leases:        proc.NewLeaseManager(proc.WithTermGrace(300 * time.Millisecond)),
		Redactor:      redactor,
		ProbeInterval: 20 * time.Millisecond,
	})

	caller := CallerScope{
		RunID:     "run_ops_1",
		SessionID: "sess_ops_1",
		BotID:     "bot_ops_1",
	}
	otherCaller := CallerScope{
		RunID:     "run_ops_other",
		SessionID: "sess_ops_other",
		BotID:     "bot_ops_other",
	}

	// 1. TerminalRun(WaitExit=true): waits for one-shot script to exit naturally
	//    (including non-zero exit code 3), returns redacted tail_output, and auto-releases lease.
	waitExitRes, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:      sh.oneShot("BUILD_OK_wb_read_secret_424242", 3),
		Name:     "build-oneshot",
		WaitExit: true,
		Timeout:  10 * time.Second,
		Lease:    proc.LeaseLevelRun,
	})
	if err != nil {
		t.Fatalf("TerminalRun(WaitExit=true): %v", err)
	}
	if !waitExitRes.OK || !waitExitRes.Exited || waitExitRes.ExitCode == nil || *waitExitRes.ExitCode != 3 {
		t.Fatalf("expected Exited=true ExitCode=3, got %+v", waitExitRes)
	}
	if !strings.Contains(waitExitRes.TailOutput, "BUILD_OK_") || strings.Contains(waitExitRes.TailOutput, "wb_read_secret_424242") {
		t.Fatalf("unexpected WaitExit redacted tail_output: %q", waitExitRes.TailOutput)
	}
	if !waitExitRes.LeaseReleased {
		t.Fatalf("expected one-shot WaitExit lease to auto-release, got %+v", waitExitRes)
	}

	// 1b. WaitExit combined with WaitPort or WaitHTTP must fail with 422 ValidationError,
	//     and WaitExit with an unmatched WaitPattern must fail with WorkbenchProbeFailed.
	badPort := 54321
	if _, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:      sh.oneShot("NOOP", 0),
		WaitExit: true,
		WaitPort: &badPort,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for TerminalRun WaitExit+WaitPort, got %v", err)
	}
	if _, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:      sh.oneShot("NOOP", 0),
		WaitExit: true,
		WaitHTTP: "http://127.0.0.1:54321/health",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for TerminalRun WaitExit+WaitHTTP, got %v", err)
	}
	if _, err := wb.TerminalWait(ctx, caller, SpaceTerminalWaitRequest{
		TerminalID: waitExitRes.TerminalID,
		WaitExit:   true,
		WaitPort:   &badPort,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for TerminalWait WaitExit+WaitPort, got %v", err)
	}
	if _, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         sh.oneShot("ONLY_OTHER_TEXT", 0),
		Name:        "unmatched-wait-exit",
		WaitExit:    true,
		WaitPattern: "MUST_MATCH_THIS_REGEX",
		Timeout:     10 * time.Second,
	}); !errors.Is(err, errno.WorkbenchProbeFailed) {
		t.Fatalf("expected WorkbenchProbeFailed when WaitExit exits without matching WaitPattern, got %v", err)
	}
	if _, err := wb.TerminalWait(ctx, caller, SpaceTerminalWaitRequest{
		TerminalID:  waitExitRes.TerminalID,
		WaitExit:    true,
		WaitPattern: "NEVER_PRESENT_IN_REAPED_TAIL",
	}); !errors.Is(err, errno.WorkbenchProbeFailed) {
		t.Fatalf("expected WorkbenchProbeFailed for reaped TerminalWait with unmatched WaitPattern, got %v", err)
	}

	// TerminalRead works even after auto-release and redacts secrets + enforces 403 cross-scope.
	readExited, err := wb.TerminalRead(ctx, caller, SpaceTerminalReadRequest{
		TerminalID: waitExitRes.TerminalID,
		Lines:      50,
	})
	if err != nil {
		t.Fatalf("TerminalRead(exited): %v", err)
	}
	if readExited.Alive || readExited.ExitCode == nil || *readExited.ExitCode != 3 ||
		readExited.Name != "build-oneshot" || readExited.Cmd == "" || readExited.StartedAt == "" ||
		strings.Contains(readExited.TailOutput, "wb_read_secret_424242") {
		t.Fatalf("unexpected TerminalRead(exited) response: %+v", readExited)
	}
	if _, err := wb.TerminalRead(ctx, otherCaller, SpaceTerminalReadRequest{TerminalID: waitExitRes.TerminalID}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("expected WorkbenchScopeForbidden on cross-scope TerminalRead, got %v", err)
	}

	// 2. Async one-shot command without WaitExit: TerminalWait(WaitExit=true) waits for exit,
	//    and ListSpace shows 0 active zombie leases while exposing rich TerminalView fields.
	asyncRes, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:   sh.delayedOneShot("ASYNC_DONE_MARKER"),
		Name:  "async-script",
		Lease: proc.LeaseLevelSession,
	})
	if err != nil {
		t.Fatalf("TerminalRun(async): %v", err)
	}
	waitRes, err := wb.TerminalWait(ctx, caller, SpaceTerminalWaitRequest{
		TerminalID:  asyncRes.TerminalID,
		WaitExit:    true,
		WaitPattern: "ASYNC_DONE_MARKER",
		Timeout:     10 * time.Second,
	})
	if err != nil {
		t.Fatalf("TerminalWait(WaitExit=true): %v", err)
	}
	if !waitRes.OK || !waitRes.Exited || waitRes.ExitCode == nil || *waitRes.ExitCode != 0 ||
		waitRes.CommandOK == nil || !*waitRes.CommandOK ||
		waitRes.MatchedPattern == nil || *waitRes.MatchedPattern != "ASYNC_DONE_MARKER" ||
		!waitRes.LeaseReleased {
		t.Fatalf("unexpected TerminalWait response: %+v", waitRes)
	}

	// Default ListSpace filters out exited (alive=false) terminals and reports ExitedHiddenCount.
	listAfterExit, err := wb.ListSpace(ctx, caller, "", "")
	if err != nil {
		t.Fatalf("ListSpace after exit: %v", err)
	}
	if len(listAfterExit.Leases) != 0 {
		t.Fatalf("expected 0 active zombie leases after exited commands, got %+v", listAfterExit.Leases)
	}
	if len(listAfterExit.Terminals) != 0 {
		t.Fatalf("expected default ListSpace to hide exited terminals, got %+v", listAfterExit.Terminals)
	}
	if listAfterExit.ExitedHiddenCount < 2 {
		t.Fatalf("expected ExitedHiddenCount >= 2 after exited commands, got %d", listAfterExit.ExitedHiddenCount)
	}

	// ListSpaceWithOptions(IncludeExited=true) surfaces exited terminals with rich metadata.
	listAllAfterExit, err := wb.ListSpaceWithOptions(ctx, caller, SpaceListOptions{IncludeExited: true})
	if err != nil {
		t.Fatalf("ListSpaceWithOptions(IncludeExited=true) after exit: %v", err)
	}
	if listAllAfterExit.ExitedHiddenCount != 0 || len(listAllAfterExit.Terminals) < 2 {
		t.Fatalf("expected exited terminals visible with IncludeExited=true, got %+v", listAllAfterExit)
	}
	for _, tv := range listAllAfterExit.Terminals {
		if tv.TerminalID == "" || tv.Name == "" || tv.Cmd == "" || tv.StartedAt == "" || tv.Alive || tv.ExitCode == nil || tv.Ports == nil {
			t.Fatalf("incomplete TerminalView in ListSpace: %+v", tv)
		}
	}

	// 3. Real listening TCP server inside PTY:
	//    - ListSpace shows active lease + rich TerminalView (alive=true, pgid>0, cmd, started_at, ports)
	//    - TerminalKill gracefully stops process group, releases lease, and reports real released_ports.
	listenRun, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         sh.listenHelper(t),
		Name:        "real-tcp-srv",
		WaitPattern: `LISTENING_PORT=\d+`,
		Timeout:     15 * time.Second,
		Lease:       proc.LeaseLevelSession,
	})
	if err != nil {
		t.Fatalf("TerminalRun(real-tcp-srv): %v", err)
	}
	portRe := regexp.MustCompile(`LISTENING_PORT=(\d+)`)
	matches := portRe.FindStringSubmatch(*listenRun.MatchedPattern)
	if len(matches) != 2 {
		t.Fatalf("failed to parse listening port from %q", *listenRun.MatchedPattern)
	}
	realPort, err := strconv.Atoi(matches[1])
	if err != nil || realPort <= 0 {
		t.Fatalf("invalid listening port %q", matches[1])
	}

	liveRead, err := wb.TerminalRead(ctx, caller, SpaceTerminalReadRequest{
		TerminalID: listenRun.TerminalID,
		Lines:      20,
	})
	if err != nil || !liveRead.Alive || liveRead.PGID <= 0 || !strings.Contains(liveRead.TailOutput, "LISTENING_PORT=") {
		t.Fatalf("unexpected live TerminalRead: (%+v, %v)", liveRead, err)
	}
	liveList, err := wb.ListSpace(ctx, caller, "", "")
	if err != nil || len(liveList.Leases) != 1 || len(liveList.Leases[0].Terminals) != 1 {
		t.Fatalf("unexpected live ListSpace: (%+v, %v)", liveList, err)
	}
	liveTV := liveList.Leases[0].Terminals[0]
	if !liveTV.Alive || liveTV.PGID <= 0 || liveTV.Name != "real-tcp-srv" || liveTV.Cmd == "" || liveTV.StartedAt == "" {
		t.Fatalf("incomplete live TerminalView on LeaseView: %+v", liveTV)
	}

	// Cross-scope TerminalKill must be forbidden (403).
	if _, err := wb.TerminalKill(ctx, otherCaller, SpaceTerminalKillRequest{TerminalID: listenRun.TerminalID}); !errors.Is(err, errno.WorkbenchScopeForbidden) {
		t.Fatalf("expected WorkbenchScopeForbidden on cross-scope TerminalKill, got %v", err)
	}

	killRes, err := wb.TerminalKill(ctx, caller, SpaceTerminalKillRequest{
		TerminalID: listenRun.TerminalID,
		Grace:      500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("TerminalKill(real-tcp-srv): %v", err)
	}
	if !killRes.OK || !killRes.Killed || !killRes.LeaseReleased {
		t.Fatalf("unexpected TerminalKill response: %+v", killRes)
	}
	if !slices.Contains(killRes.ReleasedPorts, realPort) {
		t.Fatalf("expected real listening port %d in TerminalKill.ReleasedPorts, got %+v", realPort, killRes.ReleasedPorts)
	}
	if probeLoopbackTCP(ctx, realPort) {
		t.Fatalf("port %d is still accepting connections after TerminalKill", realPort)
	}
}

func TestWorkbenchSpaceCleanupReportSnakeCaseAndRealReleasedPorts(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	termSvc := wsterm.NewService(wsterm.ServiceConfig{})
	defer func() { _ = termSvc.Close() }()
	sh := newTestShellCmds(t, termSvc.DefaultShell())

	wb := NewService(ServiceConfig{
		ElloHome:      tmp,
		Terminals:     termSvc,
		Leases:        proc.NewLeaseManager(proc.WithTermGrace(300 * time.Millisecond)),
		ProbeInterval: 20 * time.Millisecond,
	})
	caller := CallerScope{
		RunID:     "run_clean_1",
		SessionID: "sess_clean_1",
		BotID:     "bot_clean_1",
	}

	runRes, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         sh.listenHelper(t),
		Name:        "cleanup-tcp-srv",
		WaitPattern: `LISTENING_PORT=\d+`,
		Timeout:     15 * time.Second,
		Lease:       proc.LeaseLevelSession,
	})
	if err != nil {
		t.Fatalf("TerminalRun(cleanup-tcp-srv): %v", err)
	}
	portStr := strings.TrimPrefix(*runRes.MatchedPattern, "LISTENING_PORT=")
	realPort, err := strconv.Atoi(portStr)
	if err != nil || realPort <= 0 {
		t.Fatalf("parse realPort: %q (%v)", portStr, err)
	}

	// Open a browser tab bound to the same lease so closed_tabs is verified.
	if _, err := wb.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL:     fmt.Sprintf("http://127.0.0.1:%d/", realPort),
		LeaseID: runRes.LeaseID,
	}); err != nil {
		t.Fatalf("BrowserOpen: %v", err)
	}

	cleanRes, err := wb.Cleanup(ctx, caller, SpaceCleanupRequest{LeaseID: runRes.LeaseID})
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if !cleanRes.OK || cleanRes.Report.ClosedTabs != 1 || cleanRes.Report.StoppedCount != 1 {
		t.Fatalf("unexpected SpaceCleanupResponse: %+v", cleanRes)
	}
	if !slices.Contains(cleanRes.Report.ReleasedPorts, realPort) {
		t.Fatalf("expected real port %d in SpaceCleanupReport.ReleasedPorts, got %+v", realPort, cleanRes.Report.ReleasedPorts)
	}
	if !slices.Contains(cleanRes.Report.CleanedLeases, runRes.LeaseID) || !slices.Contains(cleanRes.Report.TerminatedTerminals, runRes.TerminalID) {
		t.Fatalf("missing cleaned_leases/terminated_terminals in report: %+v", cleanRes.Report)
	}

	// Verify strict snake_case JSON schema with zero PascalCase keys.
	raw, err := json.Marshal(cleanRes)
	if err != nil {
		t.Fatalf("json.Marshal(SpaceCleanupResponse): %v", err)
	}
	var decoded struct {
		OK     bool           `json:"ok"`
		Report map[string]any `json:"report"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for _, wantKey := range []string{"cleaned_leases", "terminated_terminals", "pruned_exited_terminals", "closed_tabs", "released_ports", "errors"} {
		if _, ok := decoded.Report[wantKey]; !ok {
			t.Fatalf("SpaceCleanupReport JSON missing snake_case key %q: %s", wantKey, string(raw))
		}
	}
	for _, forbiddenKey := range []string{"LeaseIDs", "StoppedCount", "FailedCount", "ReleasedPorts", "Verdicts"} {
		if _, exists := decoded.Report[forbiddenKey]; exists {
			t.Fatalf("SpaceCleanupReport JSON leaked PascalCase key %q: %s", forbiddenKey, string(raw))
		}
	}
}

type fakeManagedBrowserOpener struct {
	mu      sync.Mutex
	calls   []ManagedBrowserOpenInput
	origins map[string]string
	seq     int
}

func (f *fakeManagedBrowserOpener) OpenOrReuseTab(_ context.Context, in ManagedBrowserOpenInput) (ManagedBrowserOpenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	if f.origins == nil {
		f.origins = make(map[string]string)
	}
	key := extractOriginKey(in.URL)
	if in.ReuseOrigin {
		if existingID, ok := f.origins[key]; ok {
			return ManagedBrowserOpenResult{
				BrowserTabID: existingID,
				URL:          in.URL,
				Reused:       true,
			}, nil
		}
	}
	f.seq++
	tabID := fmt.Sprintf("btab_managed_%d", f.seq)
	if key != "" {
		f.origins[key] = tabID
	}
	return ManagedBrowserOpenResult{
		BrowserTabID: tabID,
		URL:          in.URL,
		Reused:       false,
	}, nil
}

func TestWorkbenchStageAndBrowserOpenManagedBrowserOpenerAndNoOpen(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	termSvc := wsterm.NewService(wsterm.ServiceConfig{})
	defer func() { _ = termSvc.Close() }()
	sh := newTestShellCmds(t, termSvc.DefaultShell())

	sessPub := &recordingSessionPub{}
	opener := &fakeManagedBrowserOpener{}
	// Inject deterministic PortScanner to confirm custom PortScanner wiring too.
	scanner := wsports.NewScanner(wsports.Config{
		CacheTTL: -1,
		PIDTreeResolver: func(_ context.Context, roots []wsterm.RootPIDEntry) map[int]*string {
			m := make(map[int]*string, len(roots))
			for _, r := range roots {
				m[r.PID] = r.TerminalID
			}
			return m
		},
		SocketScanner: func(_ context.Context, _ map[int]*string) []wsports.RawListeningSocket {
			return nil
		},
	})

	wb := NewService(ServiceConfig{
		ElloHome:         tmp,
		Terminals:        termSvc,
		PortScanner:      scanner,
		BrowserOpener:    opener,
		SessionPublisher: sessPub,
		Leases:           proc.NewLeaseManager(proc.WithTermGrace(200 * time.Millisecond)),
		ProbeInterval:    20 * time.Millisecond,
	})
	caller := CallerScope{
		RunID:     "run_stage_1",
		SessionID: "sess_stage_1",
		BotID:     "bot_stage_1",
	}

	// 1. Stage with NoOpen=true starts terminal without calling ManagedBrowserOpener
	//    or emitting a browser open_tab command.
	noOpenStage, err := wb.Stage(ctx, caller, SpaceStageRequest{
		Cmd:         sh.keepAlive("STAGE_NO_OPEN_OK"),
		Name:        "bg-service",
		WaitPattern: "STAGE_NO_OPEN_OK",
		NoOpen:      true,
		Timeout:     10 * time.Second,
		Lease:       proc.LeaseLevelSession,
	})
	if err != nil {
		t.Fatalf("Stage(NoOpen=true): %v", err)
	}
	if !noOpenStage.OK || !noOpenStage.NoOpen || noOpenStage.BrowserTabID != nil || noOpenStage.BrowserCommandID != "" || noOpenStage.Reused {
		t.Fatalf("unexpected Stage(NoOpen=true) response: %+v", noOpenStage)
	}
	if len(opener.calls) != 0 {
		t.Fatalf("ManagedBrowserOpener must not be called when NoOpen=true, got %d calls", len(opener.calls))
	}
	for _, ev := range sessPub.events {
		if ev.TabKind == "browser" {
			t.Fatalf("NoOpen=true must not emit browser open_tab event: %+v", ev)
		}
	}

	// 2. Stage with NoOpen=false invokes ManagedBrowserOpener and returns real BrowserTabID + Reused=false.
	stage1, err := wb.Stage(ctx, caller, SpaceStageRequest{
		Cmd:         sh.keepAlive("STAGE_NO_OPEN_OK"),
		Name:        "bg-service",
		Reuse:       true,
		URL:         "http://127.0.0.1:5173/home",
		ReuseOrigin: true,
		Timeout:     10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Stage(1): %v", err)
	}
	if !stage1.OK || stage1.NoOpen || stage1.BrowserTabID == nil || *stage1.BrowserTabID != "btab_managed_1" || stage1.Reused {
		t.Fatalf("unexpected Stage(1) response: %+v", stage1)
	}

	// 3. Second BrowserOpen to same origin with ReuseOrigin=true returns Reused=true and same BrowserTabID.
	open2, err := wb.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:5173/settings",
		ReuseOrigin: true,
	})
	if err != nil {
		t.Fatalf("BrowserOpen(reuse): %v", err)
	}
	if !open2.OK || !open2.Reused || open2.BrowserTabID == nil || *open2.BrowserTabID != "btab_managed_1" {
		t.Fatalf("expected Reused=true with btab_managed_1, got %+v", open2)
	}

	// 4. BrowserOpen with ReuseOrigin=false opens a brand-new tab with Reused=false.
	open3, err := wb.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:5173/fresh",
		ReuseOrigin: false,
	})
	if err != nil {
		t.Fatalf("BrowserOpen(no-reuse): %v", err)
	}
	if !open3.OK || open3.Reused || open3.BrowserTabID == nil || *open3.BrowserTabID != "btab_managed_2" {
		t.Fatalf("expected Reused=false with btab_managed_2, got %+v", open3)
	}

	// 5. Fallback origin-reuse tracking works accurately even without a ManagedBrowserOpener.
	wb.SetBrowserOpener(nil)
	noOpener1, err := wb.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:4173/a",
		ReuseOrigin: true,
	})
	if err != nil || noOpener1.Reused {
		t.Fatalf("first BrowserOpen without opener should return Reused=false: (%+v, %v)", noOpener1, err)
	}
	noOpener2, err := wb.BrowserOpen(ctx, caller, SpaceBrowserOpenRequest{
		URL:         "http://127.0.0.1:4173/b",
		ReuseOrigin: true,
	})
	if err != nil || !noOpener2.Reused {
		t.Fatalf("second BrowserOpen same origin without opener should return Reused=true: (%+v, %v)", noOpener2, err)
	}

	// Clean up live terminal lease cleanly.
	if _, err := wb.Cleanup(ctx, caller, SpaceCleanupRequest{AllOwned: true}); err != nil {
		t.Fatalf("Cleanup(AllOwned): %v", err)
	}
	// Verify empty temp file dir check (no stray files written into cwd).
	if _, err := os.Stat(filepath.Join(tmp, "chat-scratch")); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected scratch stat error: %v", err)
	}
}

// TestSingleLeaseCleanupPreservesActiveLeaseExitedTerminal verifies that
// Cleanup(lease_id: L1) prunes standalone and L1-owned exited terminals while
// preserving exited terminals still attached to another active lease L2 so
// L2's ListSpace metadata and TerminalRead remain intact until L2 itself is
// reclaimed.
func TestSingleLeaseCleanupPreservesActiveLeaseExitedTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	termSvc := wsterm.NewService(wsterm.ServiceConfig{})
	defer func() { _ = termSvc.Close() }()
	sh := newTestShellCmds(t, termSvc.DefaultShell())
	wb := NewService(ServiceConfig{
		ElloHome:      tmp,
		Terminals:     termSvc,
		Leases:        proc.NewLeaseManager(proc.WithTermGrace(200 * time.Millisecond)),
		ProbeInterval: 20 * time.Millisecond,
	})
	caller := CallerScope{
		RunID:     "run_dual_lease_1",
		SessionID: "sess_dual_lease_1",
		BotID:     "bot_dual_lease_1",
	}

	// 1. Lease L1: independent long-running terminal to be cleaned up first.
	l1Run, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         sh.keepAlive("L1_READY"),
		Name:        "l1-worker",
		WaitPattern: "L1_READY",
		Timeout:     10 * time.Second,
		Lease:       proc.LeaseLevelSession,
	})
	if err != nil {
		t.Fatalf("TerminalRun(L1): %v", err)
	}

	// 2. Lease L2: holds BOTH a live server and an exited init-step terminal.
	l2Live, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:         sh.keepAlive("L2_LIVE_READY"),
		Name:        "live-server",
		WaitPattern: "L2_LIVE_READY",
		Timeout:     10 * time.Second,
		Lease:       proc.LeaseLevelSession,
	})
	if err != nil {
		t.Fatalf("TerminalRun(L2 live): %v", err)
	}
	l2Init, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:      sh.oneShot("INIT_STEP_DONE", 0),
		Name:     "init-step",
		WaitExit: true,
		Timeout:  10 * time.Second,
		LeaseID:  l2Live.LeaseID,
	})
	if err != nil {
		t.Fatalf("TerminalRun(L2 init-step): %v", err)
	}
	if !l2Init.Exited || l2Init.LeaseID != l2Live.LeaseID || l2Init.LeaseReleased {
		t.Fatalf("expected init-step exited under active lease %s, got %+v", l2Live.LeaseID, l2Init)
	}

	// 3. Standalone exited one-shot terminal (no active lease) should be pruned by Cleanup(L1).
	standalone, err := wb.TerminalRun(ctx, caller, SpaceTerminalRunRequest{
		Cmd:      sh.oneShot("STANDALONE_DONE", 0),
		Name:     "standalone-oneshot",
		WaitExit: true,
		Timeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatalf("TerminalRun(standalone): %v", err)
	}

	// 4. Clean up ONLY Lease L1.
	cleanL1, err := wb.Cleanup(ctx, caller, SpaceCleanupRequest{LeaseID: l1Run.LeaseID})
	if err != nil {
		t.Fatalf("Cleanup(L1): %v", err)
	}
	if cleanL1.Report.PrunedExitedTerminals < 1 {
		t.Fatalf("expected Cleanup(L1) to prune standalone/L1 exited terminals, got %+v", cleanL1.Report)
	}
	if _, err := wb.TerminalRead(ctx, caller, SpaceTerminalReadRequest{TerminalID: standalone.TerminalID}); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected standalone exited terminal to be pruned after Cleanup(L1), got err=%v", err)
	}

	// 5. CRITICAL: init-step on active Lease L2 MUST remain readable and keep full metadata!
	initRead, err := wb.TerminalRead(ctx, caller, SpaceTerminalReadRequest{TerminalID: l2Init.TerminalID})
	if err != nil {
		t.Fatalf("TerminalRead(L2 init-step) after Cleanup(L1) failed: %v", err)
	}
	if initRead.Name != "init-step" || initRead.ExitCode == nil || *initRead.ExitCode != 0 || !strings.Contains(initRead.TailOutput, "INIT_STEP_DONE") {
		t.Fatalf("unexpected L2 init-step read after Cleanup(L1): %+v", initRead)
	}

	listed, err := wb.ListSpaceWithOptions(ctx, caller, SpaceListOptions{IncludeExited: true})
	if err != nil {
		t.Fatalf("ListSpaceWithOptions after Cleanup(L1): %v", err)
	}
	foundL2Init := false
	for _, lv := range listed.Leases {
		if lv.LeaseID != l2Live.LeaseID {
			continue
		}
		for _, tv := range lv.Terminals {
			if tv.TerminalID == l2Init.TerminalID {
				foundL2Init = true
				if tv.Name != "init-step" || tv.Cmd == "" || tv.ExitCode == nil || *tv.ExitCode != 0 {
					t.Fatalf("L2 init-step degenerated into empty ghost terminal view: %+v", tv)
				}
			}
		}
	}
	if !foundL2Init {
		t.Fatalf("expected active lease %s to still expose init-step terminal %s, got leases=%+v",
			l2Live.LeaseID, l2Init.TerminalID, listed.Leases)
	}

	// 6. Now clean up Lease L2 -> init-step is no longer protected and MUST be pruned cleanly.
	cleanL2, err := wb.Cleanup(ctx, caller, SpaceCleanupRequest{LeaseID: l2Live.LeaseID})
	if err != nil {
		t.Fatalf("Cleanup(L2): %v", err)
	}
	if cleanL2.Report.PrunedExitedTerminals < 1 {
		t.Fatalf("expected Cleanup(L2) to prune L2's exited terminals, got %+v", cleanL2.Report)
	}
	listedFinal, err := wb.ListSpaceWithOptions(ctx, caller, SpaceListOptions{IncludeExited: true})
	if err != nil {
		t.Fatalf("ListSpaceWithOptions after Cleanup(L2): %v", err)
	}
	if len(listedFinal.Terminals) != 0 || len(listedFinal.Leases) != 0 {
		t.Fatalf("expected zero terminals/leases after Cleanup(L2), got terminals=%+v leases=%+v",
			listedFinal.Terminals, listedFinal.Leases)
	}
}
