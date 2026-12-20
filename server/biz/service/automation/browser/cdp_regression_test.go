package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

type trackingTreeGuard struct {
	terminateCalls atomic.Int32
	closeCalls     atomic.Int32
}

func (g *trackingTreeGuard) ConfigureCmd(_ *exec.Cmd) {}
func (g *trackingTreeGuard) Attach(_ int) error       { return nil }
func (g *trackingTreeGuard) AssignedPIDs() []int      { return nil }
func (g *trackingTreeGuard) IsOpen() bool {
	return g.terminateCalls.Load() == 0 && g.closeCalls.Load() == 0
}
func (g *trackingTreeGuard) CloseWithoutKill() error { return nil }
func (g *trackingTreeGuard) Terminate(_ context.Context, _ time.Duration) (proc.StopSignal, error) {
	g.terminateCalls.Add(1)
	return proc.StopSignalTerm, nil
}

func (g *trackingTreeGuard) Close() error {
	g.closeCalls.Add(1)
	return nil
}

func newClosedFakeCDPSession(guard proc.TreeGuard, dead bool) *cdpSession {
	readDone := make(chan struct{})
	close(readDone)
	waitDone := make(chan struct{})
	close(waitDone)
	s := &cdpSession{
		guard:     guard,
		pending:   make(map[int64]chan cdpResponse),
		downloads: make(map[string]*cdpTrackedDownload),
		readDone:  readDone,
		waitDone:  waitDone,
	}
	s.dead.Store(dead)
	return s
}

func TestHeadlessDriverNativeCDPRejectsDisallowedURLSchemesAndArgs(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	profileDir := filepath.Join(tmp, "prof_guard")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		t.Fatalf("mkdir profileDir: %v", err)
	}
	// Point binary to a non-existent path so shouldUseNativeCDP returns true.
	driver := NewHeadlessDriver("", nil, eventbus.NewSecretRedactor())
	driver.binary = filepath.Join(tmp, "missing-agent-browser")
	defer func() { _ = driver.Close(ctx) }()

	blockedURLs := []string{
		"chrome://version",
		"chrome://settings",
		"javascript:alert(1)",
		"about:blank",
		"data:text/html,<h1>x</h1>",
		"--flag-injection",
	}
	for _, rawURL := range blockedURLs {
		u := rawURL
		_, err := driver.ExecuteAction(ctx, ActionRequest{
			Action: ActionGoto,
			URL:    &u,
		}, "", profileDir, true, "", false)
		if !errors.Is(err, errno.ValidationError) {
			t.Fatalf("native CDP ExecuteAction(goto %q) expected ValidationError, got %v", rawURL, err)
		}
		_, batchErr := driver.ExecuteBatch(ctx, []ActionRequest{
			{Action: ActionGoto, URL: &u},
		}, true, nil, "", profileDir, true, nil)
		if !errors.Is(batchErr, errno.ValidationError) {
			t.Fatalf("native CDP ExecuteBatch(goto %q) expected ValidationError, got %v", rawURL, batchErr)
		}
	}

	// Disallowed selector/direction/dialog action args must also fail closed before CDP launch.
	badActions := []ActionRequest{
		{Action: ActionClick, Selector: ports.NonEmptyStrPtr("--bad-flag")},
		{Action: ActionScroll, ExtraArgs: &ActionExtraArgs{Direction: "sideways"}},
		{Action: ActionDialog, Value: ports.NonEmptyStrPtr("explode")},
		{Action: ActionEval, Value: ports.NonEmptyStrPtr("--evil")},
	}
	for _, req := range badActions {
		if _, err := driver.ExecuteAction(ctx, req, "", profileDir, true, "", false); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("native CDP ExecuteAction(%+v) expected ValidationError, got %v", req, err)
		}
	}

	driver.cdp.mu.Lock()
	activeSessions := len(driver.cdp.sessions)
	driver.cdp.mu.Unlock()
	if activeSessions != 0 {
		t.Fatalf("rejected actions must never launch Chromium sessions, got %d", activeSessions)
	}
}

func TestHeadlessBrowserPoolEvictionAndDeadSessionCloseGuards(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}

	now := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	driver := NewHeadlessDriver("", nil, eventbus.NewSecretRedactor())
	driver.binary = filepath.Join(tmp, "missing-agent-browser")
	defer func() { _ = driver.Close(ctx) }()

	pool := NewHeadlessBrowserPool(elloHome, driver, HeadlessBrowserPoolConfig{
		MaxProfiles: 1,
		IdleTTL:     5 * time.Minute,
	}, clock)
	defer func() { _ = pool.Close(ctx) }()

	// 1. MaxProfiles=1: acquiring prof_a then prof_b evicts prof_a and closes its TreeGuard.
	leaseA, err := pool.acquireLease("prof_a")
	if err != nil {
		t.Fatalf("acquireLease(prof_a): %v", err)
	}
	guardA := &trackingTreeGuard{}
	driver.cdp.mu.Lock()
	driver.cdp.sessions[filepath.Clean(leaseA.profileDir)] = newClosedFakeCDPSession(guardA, false)
	driver.cdp.mu.Unlock()

	now = now.Add(time.Second)
	leaseB, err := pool.acquireLease("prof_b")
	if err != nil {
		t.Fatalf("acquireLease(prof_b): %v", err)
	}
	if guardA.closeCalls.Load() != 1 {
		t.Fatalf("evicting prof_a via MaxProfiles=1 must close its TreeGuard, got closeCalls=%d", guardA.closeCalls.Load())
	}
	driver.cdp.mu.Lock()
	_, stillA := driver.cdp.sessions[filepath.Clean(leaseA.profileDir)]
	driver.cdp.mu.Unlock()
	if stillA {
		t.Fatal("evicted prof_a session still present in cdpHeadlessManager.sessions")
	}

	// 2. IdleTTL stale eviction also releases the evicted profile's TreeGuard.
	guardB := &trackingTreeGuard{}
	driver.cdp.mu.Lock()
	driver.cdp.sessions[filepath.Clean(leaseB.profileDir)] = newClosedFakeCDPSession(guardB, false)
	driver.cdp.mu.Unlock()

	now = now.Add(10 * time.Minute)
	leaseC, err := pool.acquireLease("prof_c")
	if err != nil {
		t.Fatalf("acquireLease(prof_c): %v", err)
	}
	if guardB.closeCalls.Load() != 1 {
		t.Fatalf("evicting stale prof_b via IdleTTL must close its TreeGuard, got closeCalls=%d", guardB.closeCalls.Load())
	}

	// 3. Dead session replacement in getOrStartSession detaches and closes the dead
	//    session's TreeGuard BEFORE attempting to launch a new Chromium process.
	guardDead := &trackingTreeGuard{}
	cleanC := filepath.Clean(leaseC.profileDir)
	driver.cdp.mu.Lock()
	driver.cdp.sessions[cleanC] = newClosedFakeCDPSession(guardDead, true)
	driver.cdp.mu.Unlock()

	// Use an empty PATH and bogus overrides so no real Chrome launches during this unit test.
	t.Setenv("ELLO_HEADLESS_BROWSER_BIN", filepath.Join(tmp, "no-such-chrome"))
	t.Setenv("ELLO_CHROME_BIN", filepath.Join(tmp, "no-such-chrome"))
	_, _ = driver.cdp.getOrStartSession(ctx, cleanC)

	if guardDead.terminateCalls.Load() != 1 {
		t.Fatalf("dead session replacement must call close/Terminate on stale TreeGuard, got %d", guardDead.terminateCalls.Load())
	}
}

func TestCDPSessionModalDialogStateMachineAndNonDeadlock(t *testing.T) {
	ctx := context.Background()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		mu              sync.Mutex
		dialogOpenOnSrv bool
		evalWhileDialog bool
		handledDialog   bool
	)

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req cdpRequest
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			switch req.Method {
			case "Runtime.evaluate":
				paramsBytes, _ := json.Marshal(req.Params)
				exprStr := string(paramsBytes)
				mu.Lock()
				if dialogOpenOnSrv {
					evalWhileDialog = true
				}
				mu.Unlock()

				switch {
				case strings.Contains(exprStr, "window.location.href"):
					_ = conn.WriteJSON(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"result": map[string]any{
								"value": map[string]any{"url": "http://127.0.0.1:9999/page", "title": "Dialog Page"},
							},
						},
					})
				case strings.Contains(exprStr, "#alert-btn"):
					// Simulate Chromium pausing Runtime.evaluate and emitting Page.javascriptDialogOpening
					// without ever replying to req.ID until Page.handleJavaScriptDialog arrives.
					mu.Lock()
					dialogOpenOnSrv = true
					mu.Unlock()
					_ = conn.WriteJSON(map[string]any{
						"method": "Page.javascriptDialogOpening",
						"params": map[string]any{"type": "alert", "message": "hi-alert-mock"},
					})
				default:
					_ = conn.WriteJSON(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"result": map[string]any{"type": "number", "value": 2},
						},
					})
				}
			case "Page.handleJavaScriptDialog":
				mu.Lock()
				dialogOpenOnSrv = false
				handledDialog = true
				mu.Unlock()
				_ = conn.WriteJSON(map[string]any{
					"method": "Page.javascriptDialogClosed",
					"params": map[string]any{"result": false},
				})
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{},
				})
			}
		}
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	dialer := websocket.Dialer{Proxy: nil}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial mock CDP ws: %v", err)
	}
	waitDone := make(chan struct{})
	close(waitDone)
	sess := &cdpSession{
		conn:      conn,
		redactor:  eventbus.NewSecretRedactor(),
		pending:   make(map[int64]chan cdpResponse),
		downloads: make(map[string]*cdpTrackedDownload),
		readDone:  make(chan struct{}),
		waitDone:  waitDone,
	}
	go sess.readLoop()
	defer func() { _ = sess.close(ctx) }()

	// 1. Clicking #alert-btn must short-circuit immediately on Page.javascriptDialogOpening
	//    instead of deadlocking on Runtime.evaluate.
	clickStart := time.Now()
	clickOut, err := sess.executeAction(ctx, ActionRequest{
		Action:    ActionClick,
		Selector:  ports.NonEmptyStrPtr("#alert-btn"),
		TimeoutMS: 2000,
	}, "", false)
	if err != nil || !clickOut.OK {
		t.Fatalf("click triggering alert failed: out=%+v err=%v", clickOut, err)
	}
	if time.Since(clickStart) > time.Second {
		t.Fatalf("click triggering alert took too long (%s); expected immediate dialog short-circuit", time.Since(clickStart))
	}
	if len(clickOut.Dialogs) == 0 || !strings.Contains(clickOut.Dialogs[0], "hi-alert-mock") {
		t.Fatalf("expected alert dialog in effects.dialogs, got %+v", clickOut.Dialogs)
	}

	// 2. ActionDialog(dismiss) must NOT call Runtime.evaluate while dialog is open
	//    and must immediately resolve the dialog via Page.handleJavaScriptDialog.
	dlgOut, err := sess.executeAction(ctx, ActionRequest{
		Action:    ActionDialog,
		Value:     ports.NonEmptyStrPtr("dismiss"),
		TimeoutMS: 2000,
	}, "", false)
	if err != nil || !dlgOut.OK {
		t.Fatalf("ActionDialog(dismiss) failed: out=%+v err=%v", dlgOut, err)
	}
	mu.Lock()
	sawEvalDuringDlg := evalWhileDialog
	sawHandle := handledDialog
	mu.Unlock()
	if sawEvalDuringDlg {
		t.Fatal("Runtime.evaluate was called while a JS modal dialog was open")
	}
	if !sawHandle || sess.isDialogOpen() {
		t.Fatalf("dialog was not cleanly closed (handled=%v dialogOpen=%v)", sawHandle, sess.isDialogOpen())
	}

	// 3. Follow-up eval succeeds on the unlocked page.
	evalOut, err := sess.executeAction(ctx, ActionRequest{
		Action:    ActionEval,
		Value:     ports.NonEmptyStrPtr("1+1"),
		TimeoutMS: 2000,
	}, "", false)
	if err != nil || !evalOut.OK || evalOut.Output != "2" {
		t.Fatalf("post-dialog eval failed: out=%+v err=%v", evalOut, err)
	}
}

func TestRealChromeHeadlessPoolEvictionAlertDialogAndURLBlock(t *testing.T) {
	if _, ok := findHeadlessChromeBinary(); !ok {
		t.Skip("no local Chromium/Chrome binary installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>Real Dialog Page</title></head><body>
<button id="alert-btn" onclick="alert('hi-alert-real')">Trigger Alert</button>
</body></html>`)
	}))
	defer pageSrv.Close()

	elloHome := filepath.Join(tmp, "ello-home")
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("mkdir elloHome: %v", err)
	}
	driver := NewHeadlessDriver("", nil, eventbus.NewSecretRedactor())
	driver.binary = filepath.Join(tmp, "missing-agent-browser")
	pool := NewHeadlessBrowserPool(elloHome, driver, HeadlessBrowserPoolConfig{
		MaxProfiles: 1,
		IdleTTL:     5 * time.Minute,
	}, nil)
	defer func() { _ = pool.Close(ctx) }()

	// 1. Run prof_a and record its real Chrome OS PID.
	outA, err := pool.ExecuteAction(ctx, "prof_evict_a", ActionRequest{
		Action: ActionEval,
		Value:  ports.NonEmptyStrPtr("1+1"),
	}, "", false)
	if err != nil || !outA.OK || outA.Output != "2" {
		t.Fatalf("prof_evict_a eval failed: out=%+v err=%v", outA, err)
	}
	dirA, err := pool.ProfileDirFor("prof_evict_a")
	if err != nil {
		t.Fatalf("ProfileDirFor(prof_evict_a): %v", err)
	}
	driver.cdp.mu.Lock()
	sessA := driver.cdp.sessions[filepath.Clean(dirA)]
	driver.cdp.mu.Unlock()
	if sessA == nil || sessA.cmd == nil || sessA.cmd.Process == nil {
		t.Fatal("expected live Chromium process for prof_evict_a")
	}
	pidA := sessA.cmd.Process.Pid

	// 2. Run prof_b under MaxProfiles=1: prof_a MUST be evicted and its Chrome PID MUST exit immediately.
	outB, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action: ActionEval,
		Value:  ports.NonEmptyStrPtr("2+2"),
	}, "", false)
	if err != nil || !outB.OK || outB.Output != "4" {
		t.Fatalf("prof_evict_b eval failed: out=%+v err=%v", outB, err)
	}
	if proc.IsProcessAlive(pidA) {
		t.Fatalf("evicted prof_evict_a Chrome pid=%d leaked after MaxProfiles=1 eviction", pidA)
	}
	dirB, err := pool.ProfileDirFor("prof_evict_b")
	if err != nil {
		t.Fatalf("ProfileDirFor(prof_evict_b): %v", err)
	}
	driver.cdp.mu.Lock()
	sessB := driver.cdp.sessions[filepath.Clean(dirB)]
	sessionCount := len(driver.cdp.sessions)
	driver.cdp.mu.Unlock()
	if sessionCount != 1 || sessB == nil || sessB.cmd == nil || sessB.cmd.Process == nil {
		t.Fatalf("expected exactly 1 live session (prof_evict_b), got count=%d", sessionCount)
	}
	pidB := sessB.cmd.Process.Pid

	// 3. Direct driver/pool URL scheme bypass defense: chrome://version MUST be blocked.
	if _, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action: ActionGoto,
		URL:    ports.NonEmptyStrPtr("chrome://version"),
	}, "", false); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError blocking chrome://version on native CDP, got %v", err)
	}

	// 4. Real alert() click -> dialog dismiss -> eval 1+1 (zero deadlock).
	if gotoOut, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action: ActionGoto,
		URL:    ports.NonEmptyStrPtr(pageSrv.URL),
	}, "", false); err != nil || !gotoOut.OK {
		t.Fatalf("goto pageSrv failed: out=%+v err=%v", gotoOut, err)
	}
	alertOut, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action:    ActionClick,
		Selector:  ports.NonEmptyStrPtr("#alert-btn"),
		TimeoutMS: 3000,
	}, "", false)
	if err != nil || !alertOut.OK || len(alertOut.Dialogs) == 0 || !strings.Contains(alertOut.Dialogs[0], "hi-alert-real") {
		t.Fatalf("real Chrome alert() click failed or missed dialog: out=%+v err=%v", alertOut, err)
	}
	dismissOut, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action:    ActionDialog,
		Value:     ports.NonEmptyStrPtr("dismiss"),
		TimeoutMS: 3000,
	}, "", false)
	if err != nil || !dismissOut.OK {
		t.Fatalf("real Chrome action=dialog dismiss failed: out=%+v err=%v", dismissOut, err)
	}
	postEval, err := pool.ExecuteAction(ctx, "prof_evict_b", ActionRequest{
		Action:    ActionEval,
		Value:     ports.NonEmptyStrPtr("1+1"),
		TimeoutMS: 3000,
	}, "", false)
	if err != nil || !postEval.OK || postEval.Output != "2" {
		t.Fatalf("real Chrome post-dialog eval failed: out=%+v err=%v", postEval, err)
	}

	// 5. pool.Close terminates prof_evict_b cleanly with zero orphan PIDs.
	if err := pool.Close(ctx); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if proc.IsProcessAlive(pidB) {
		t.Fatalf("prof_evict_b Chrome pid=%d still alive after pool.Close", pidB)
	}
}
