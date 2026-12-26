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

	// Stub browser discovery so this offline unit test deterministically exercises
	// dead-session teardown without launching a host Chrome process.
	driver.cdp.findBinary = func() (string, bool) { return "", false }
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

func TestReadDevToolsWSURLFallbackToActivePortFile(t *testing.T) {
	profileDir := t.TempDir()
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()

	// Write DevToolsActivePort while stderr stays silent (simulating buffered stderr on Windows).
	portFile := filepath.Join(profileDir, "DevToolsActivePort")
	if err := os.WriteFile(portFile, []byte("54321\r\n/devtools/browser/test-guid-123\r\n"), 0o600); err != nil {
		t.Fatalf("write DevToolsActivePort: %v", err)
	}

	got, err := readDevToolsWSURL(context.Background(), pr, profileDir, 2*time.Second)
	if err != nil {
		t.Fatalf("readDevToolsWSURL via DevToolsActivePort failed: %v", err)
	}
	want := "ws://127.0.0.1:54321/devtools/browser/test-guid-123"
	if got != want {
		t.Fatalf("readDevToolsWSURL = %q, want %q", got, want)
	}
	_ = pw.Close()
}

func TestFindHeadlessChromeBinaryWindowsDiscovery(t *testing.T) {
	noLookPath := func(string) (string, error) { return "", exec.ErrNotFound }
	envOf := func(m map[string]string) func(string) string {
		upper := make(map[string]string, len(m))
		for k, v := range m {
			upper[strings.ToUpper(k)] = v
		}
		return func(k string) string {
			return upper[strings.ToUpper(k)]
		}
	}
	execSet := func(paths ...string) func(string) bool {
		allowed := make(map[string]struct{}, len(paths))
		for _, p := range paths {
			allowed[strings.ToLower(p)] = struct{}{}
		}
		return func(p string) bool {
			_, ok := allowed[strings.ToLower(p)]
			return ok
		}
	}

	t.Run("stripped env falls back to fixed standard Chrome path", func(t *testing.T) {
		const fixedChrome = `C:\Program Files\Google\Chrome\Application\chrome.exe`
		got, ok := findHeadlessChromeBinaryWith("windows", envOf(nil), execSet(fixedChrome), noLookPath)
		if !ok || got != fixedChrome {
			t.Fatalf("got (%q, %v), want (%q, true)", got, ok, fixedChrome)
		}
	})

	t.Run("stripped env falls back to fixed standard Edge x86 path", func(t *testing.T) {
		const fixedEdge = `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
		got, ok := findHeadlessChromeBinaryWith("windows", envOf(nil), execSet(fixedEdge), noLookPath)
		if !ok || got != fixedEdge {
			t.Fatalf("got (%q, %v), want (%q, true)", got, ok, fixedEdge)
		}
	})

	t.Run("CHROMEWEBDRIVER never selects chromedriver.exe and falls through to Chrome", func(t *testing.T) {
		const (
			driverBin   = `C:\SeleniumWebDrivers\ChromeDriver\chromedriver.exe`
			fixedChrome = `C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`
		)
		got, ok := findHeadlessChromeBinaryWith(
			"windows",
			envOf(map[string]string{"CHROMEWEBDRIVER": `C:\SeleniumWebDrivers\ChromeDriver`}),
			execSet(driverBin, fixedChrome),
			noLookPath,
		)
		if !ok || got != fixedChrome {
			t.Fatalf("got (%q, %v), want (%q, true)", got, ok, fixedChrome)
		}
	})

	t.Run("CHROMEWEBDRIVER sibling chrome.exe is accepted", func(t *testing.T) {
		const bundledChrome = `D:\runners\chrome\chrome.exe`
		got, ok := findHeadlessChromeBinaryWith(
			"windows",
			envOf(map[string]string{"CHROMEWEBDRIVER": `D:\runners\chrome`}),
			execSet(bundledChrome),
			noLookPath,
		)
		if !ok || got != bundledChrome {
			t.Fatalf("got (%q, %v), want (%q, true)", got, ok, bundledChrome)
		}
	})

	t.Run("explicit ELLO_HEADLESS_BROWSER_BIN overrides ELLO_CHROME_BIN and standard paths", func(t *testing.T) {
		const (
			primary = `D:\custom\chrome.exe`
			alias   = `D:\alias\chrome.exe`
			fixed   = `C:\Program Files\Google\Chrome\Application\chrome.exe`
		)
		got, ok := findHeadlessChromeBinaryWith(
			"windows",
			envOf(map[string]string{
				"ELLO_HEADLESS_BROWSER_BIN": primary,
				"ELLO_CHROME_BIN":           alias,
			}),
			execSet(primary, alias, fixed),
			noLookPath,
		)
		if !ok || got != primary {
			t.Fatalf("got (%q, %v), want (%q, true)", got, ok, primary)
		}
	})
}

func TestCDPSessionScreenshotSelectorClipAndPromptDialog(t *testing.T) {
	ctx := context.Background()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		mu               sync.Mutex
		capturedClip     map[string]any
		capturedPrompt   string
		capturedAccepted bool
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
				expr := string(paramsBytes)
				switch {
				case strings.Contains(expr, "getBoundingClientRect"):
					_ = conn.WriteJSON(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"result": map[string]any{
								"value": map[string]any{
									"ok":     true,
									"x":      15,
									"y":      25,
									"width":  200,
									"height": 120,
								},
							},
						},
					})
				default:
					_ = conn.WriteJSON(map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"result": map[string]any{
								"value": map[string]any{"url": "http://127.0.0.1:9999/clip", "title": "Clip"},
							},
						},
					})
				}
			case "Page.captureScreenshot":
				paramsBytes, _ := json.Marshal(req.Params)
				var p map[string]any
				_ = json.Unmarshal(paramsBytes, &p)
				if clip, ok := p["clip"].(map[string]any); ok {
					mu.Lock()
					capturedClip = clip
					mu.Unlock()
				}
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"data": "iVBORw0KGgo="},
				})
			case "Page.handleJavaScriptDialog":
				paramsBytes, _ := json.Marshal(req.Params)
				var p map[string]any
				_ = json.Unmarshal(paramsBytes, &p)
				mu.Lock()
				capturedAccepted, _ = p["accept"].(bool)
				capturedPrompt, _ = p["promptText"].(string)
				mu.Unlock()
				_ = conn.WriteJSON(map[string]any{
					"id":     req.ID,
					"result": map[string]any{},
				})
			}
		}
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	conn, resp, err := (&websocket.Dialer{}).Dial(wsURL, nil)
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

	// 1. Screenshot with selector captures region clip
	shotOut, err := sess.executeAction(ctx, ActionRequest{
		Action:    ActionScreenshot,
		Selector:  ports.NonEmptyStrPtr("#card"),
		TimeoutMS: 2000,
	}, "", false)
	if err != nil || !shotOut.OK || !strings.HasPrefix(shotOut.Output, "data:image/png;base64,") {
		t.Fatalf("selector screenshot failed: out=%+v err=%v", shotOut, err)
	}
	mu.Lock()
	clip := capturedClip
	mu.Unlock()
	if clip["x"] != float64(15) || clip["y"] != float64(25) || clip["width"] != float64(200) || clip["height"] != float64(120) {
		t.Fatalf("unexpected screenshot clip: %+v", clip)
	}

	// 2. Dialog with prompt_text forwards promptText to Page.handleJavaScriptDialog
	dlgOut, err := sess.executeAction(ctx, ActionRequest{
		Action:    ActionDialog,
		Value:     ports.NonEmptyStrPtr("accept"),
		ExtraArgs: &ActionExtraArgs{PromptText: "approve-123"},
		TimeoutMS: 2000,
	}, "", false)
	if err != nil || !dlgOut.OK {
		t.Fatalf("dialog with prompt_text failed: out=%+v err=%v", dlgOut, err)
	}
	mu.Lock()
	gotAccept, gotPrompt := capturedAccepted, capturedPrompt
	mu.Unlock()
	if !gotAccept || gotPrompt != "approve-123" {
		t.Fatalf("expected accept=true promptText='approve-123', got accept=%v prompt=%q", gotAccept, gotPrompt)
	}

	// 3. resolveScrollArgs parses extra_args & value variants cleanly
	dir, amt, err := resolveScrollArgs(ActionRequest{Action: ActionScroll, Value: ports.NonEmptyStrPtr("left 320")})
	if err != nil || dir != "left" || amt != 320 {
		t.Fatalf("resolveScrollArgs('left 320') = (%q, %d, %v)", dir, amt, err)
	}
	dir, amt, err = resolveScrollArgs(ActionRequest{Action: ActionScroll, Value: ports.NonEmptyStrPtr("-180")})
	if err != nil || dir != "up" || amt != 180 {
		t.Fatalf("resolveScrollArgs('-180') = (%q, %d, %v)", dir, amt, err)
	}

	// 4. Headless DOM action script includes React select prototype setter + input/change & fail-closed press focus check
	script := buildCDPDOMActionScript(`{"action":"select"}`)
	for _, needle := range []string{
		"HTMLSelectElement.prototype",
		"new Event('input'",
		"new Event('change'",
		"OPTION_NOT_FOUND",
		"FOCUS_TARGET_MISSING",
		"ELEMENT_NOT_FOCUSABLE",
		"pe === document.body || pe === document.documentElement",
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("headless DOM action script missing %q", needle)
		}
	}
}
