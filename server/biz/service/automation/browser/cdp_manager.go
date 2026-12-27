// Native headless Chromium CDP process-pool manager and DevTools bootstrap.
//
// This file owns the lifecycle of per-profile headless Chromium processes used
// as an automatic fallback when the external `agent-browser` CLI binary is not
// installed on PATH. Each isolated profile directory maps to at most one live
// *cdpSession guarded by a cross-platform proc.TreeGuard (POSIX process group
// or Windows Job Object).
//
// Concurrency and Lock Ordering:
//   - m.mu protects only m.sessions and m.closed.
//   - All process launches, DevTools handshakes, WebSocket dials, and teardown
//     calls (sess.close / sess.terminate) MUST execute outside m.mu so slow OS
//     process shutdowns never block unrelated profiles or deadlock callbacks.
//   - When replacing a dead session for the same profile directory, the stale
//     entry is removed from m.sessions under m.mu and fully closed (reaping its
//     TreeGuard / Job Object handle and releasing SingletonLock) BEFORE a new
//     Chromium process is spawned for that directory.
//
// Security Invariants:
//   - DevTools always binds exclusively to 127.0.0.1 with an ephemeral port
//     (--remote-debugging-address=127.0.0.1 --remote-debugging-port=0).
//   - DevTools discovery HTTP client and WebSocket dialer explicitly set
//     Proxy: nil so system/corporate HTTP proxies can never hijack or stall
//     loopback 127.0.0.1 DevTools handshakes.
//   - Chromium launches with --headless=new, --use-mock-keychain,
//     --password-store=basic, and --proxy-bypass-list=<-loopback> so isolated
//     HOME directories never trigger macOS Keychain prompts or proxy hangs.
//   - Process environments are filtered through buildCleanDriverEnv to strip
//     ELLO_* tokens and sensitive host credentials.
package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	// cdpStartupTimeout caps waiting for Chromium to emit its DevTools WS URL
	// or write DevToolsActivePort (30s accommodates cold starts on CI VMs).
	cdpStartupTimeout = 30 * time.Second
	// cdpReadLimitBytes allows high-DPI PNG screenshot responses up to 32 MiB.
	cdpReadLimitBytes = 32 << 20
	// cdpNavLoadTimeout caps waiting for Page.loadEventFired after navigation.
	cdpNavLoadTimeout = 5 * time.Second
	// cdpDownloadWaitTimeout caps waiting for an active browser download to finish.
	cdpDownloadWaitTimeout = 5 * time.Second
	// cdpEventSettleDelay allows async console/pageerror/download events to flush.
	cdpEventSettleDelay = 60 * time.Millisecond
	// cdpDialogCloseWaitTimeout caps waiting for Page.javascriptDialogClosed.
	cdpDialogCloseWaitTimeout = 300 * time.Millisecond
)

var devToolsListeningRe = regexp.MustCompile(`DevTools listening on (ws://127\.0\.0\.1:\d+/devtools/browser/[^\s]+)`)

// cdpHeadlessManager supervises persistent headless Chromium sessions keyed by
// canonical profile directory path.
type cdpHeadlessManager struct {
	redactor   *eventbus.SecretRedactor
	findBinary func() (string, bool)

	mu       sync.Mutex
	sessions map[string]*cdpSession
	closed   bool
}

func newCDPHeadlessManager(redactor *eventbus.SecretRedactor) *cdpHeadlessManager {
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	return &cdpHeadlessManager{
		redactor: redactor,
		sessions: make(map[string]*cdpSession),
	}
}

// executeActionWithInitialNav routes one validated browser action to the
// profile's persistent headless Chromium session, optionally synchronizing the
// tab's initial URL before non-goto actions and dropping the session if the
// underlying browser connection dies mid-action.
func (m *cdpHeadlessManager) executeActionWithInitialNav(
	ctx context.Context,
	profileDir string,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
	initNav headlessInitialNav,
) (DriverOutput, error) {
	sess, err := m.getOrStartSession(ctx, profileDir)
	if err != nil {
		return DriverOutput{}, err
	}
	out, err := sess.executeActionWithInitialNav(ctx, req, resolvedSecret, hasSecret, initNav)
	if err != nil && sess.isDead() {
		m.dropSession(ctx, profileDir, sess)
	}
	return out, err
}

// releaseProfileDir evicts and terminates any headless Chromium process tree
// bound to profileDir without holding m.mu during teardown.
func (m *cdpHeadlessManager) releaseProfileDir(profileDir string) {
	clean := filepath.Clean(profileDir)
	m.mu.Lock()
	sess, ok := m.sessions[clean]
	if ok {
		delete(m.sessions, clean)
	}
	m.mu.Unlock()
	if ok && sess != nil {
		_ = sess.terminate()
	}
}

// closeAll marks the manager closed and terminates every active Chromium
// session outside m.mu.
func (m *cdpHeadlessManager) closeAll(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	all := make([]*cdpSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	clear(m.sessions)
	m.mu.Unlock()

	var firstErr error
	for _, s := range all {
		if err := s.close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// hasNonBlankSession reports whether profileDir currently holds a live native
// headless Chromium session already navigated away from about:blank.
func (m *cdpHeadlessManager) hasNonBlankSession(profileDir string) bool {
	if m == nil || strings.TrimSpace(profileDir) == "" {
		return false
	}
	clean := filepath.Clean(profileDir)
	m.mu.Lock()
	sess := m.sessions[clean]
	m.mu.Unlock()
	if sess == nil || sess.isDead() {
		return false
	}
	lastURL, _ := sess.cachedPageMeta()
	return !isBlankPageURL(lastURL)
}

// dropSession removes target from m.sessions only if it is still the active
// entry for profileDir, then closes target outside m.mu.
func (m *cdpHeadlessManager) dropSession(ctx context.Context, profileDir string, target *cdpSession) {
	clean := filepath.Clean(profileDir)
	m.mu.Lock()
	if cur, ok := m.sessions[clean]; ok && cur == target {
		delete(m.sessions, clean)
	}
	m.mu.Unlock()
	_ = target.close(context.WithoutCancel(ctx))
}

// getOrStartSession returns an existing healthy session for profileDir or
// launches a new headless Chromium instance. Any dead session found in
// m.sessions is detached under m.mu and closed outside m.mu BEFORE launching
// a replacement on the same --user-data-dir so TreeGuard/Job Object handles
// and Chromium SingletonLock files are never leaked or raced.
func (m *cdpHeadlessManager) getOrStartSession(ctx context.Context, profileDir string) (*cdpSession, error) {
	clean := filepath.Clean(profileDir)
	var stale *cdpSession

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errno.BrowserDriverError.WithMessage("Headless CDP browser manager is closed.")
	}
	if existing, ok := m.sessions[clean]; ok {
		if !existing.isDead() {
			m.mu.Unlock()
			return existing, nil
		}
		delete(m.sessions, clean)
		stale = existing
	}
	m.mu.Unlock()

	if stale != nil {
		_ = stale.close(context.WithoutCancel(ctx))
	}

	findBin := m.findBinary
	if findBin == nil {
		findBin = findHeadlessChromeBinary
	}
	chromeBin, ok := findBin()
	if !ok {
		return nil, errno.BrowserDriverError.WithMessage(
			"Neither 'agent-browser' nor a local Chromium/Chrome executable was found for headless execution.",
		)
	}
	sess, err := startCDPSession(ctx, chromeBin, clean, m.redactor)
	if err != nil {
		return nil, err
	}

	var superseded *cdpSession
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = sess.close(context.WithoutCancel(ctx))
		return nil, errno.BrowserDriverError.WithMessage("Headless CDP browser manager is closed.")
	}
	if existing, ok := m.sessions[clean]; ok {
		if !existing.isDead() {
			m.mu.Unlock()
			_ = sess.close(context.WithoutCancel(ctx))
			return existing, nil
		}
		superseded = existing
	}
	m.sessions[clean] = sess
	m.mu.Unlock()

	if superseded != nil {
		_ = superseded.close(context.WithoutCancel(ctx))
	}
	return sess, nil
}

// findHeadlessChromeBinary locates a local Chromium-compatible browser binary.
// Explicit overrides check ELLO_HEADLESS_BROWSER_BIN first and ELLO_CHROME_BIN
// as a backwards-compatible alias before probing PATH, platform env directories,
// and standard fixed OS install paths (including stripped-env Windows fallbacks).
func findHeadlessChromeBinary() (string, bool) {
	return findHeadlessChromeBinaryWith(runtime.GOOS, os.Getenv, isExecutableFile, exec.LookPath)
}

// findHeadlessChromeBinaryWith is the pure, unit-testable implementation of
// local Chromium/Chrome/Edge discovery across macOS, Windows, and Linux.
func findHeadlessChromeBinaryWith(
	goos string,
	getenv func(string) string,
	isExec func(string) bool,
	lookPath func(string) (string, error),
) (string, bool) {
	for _, envKey := range []string{"ELLO_HEADLESS_BROWSER_BIN", "ELLO_CHROME_BIN"} {
		if custom := strings.TrimSpace(getenv(envKey)); custom != "" {
			if isExec(custom) {
				return custom, true
			}
		}
	}
	var candidates []string
	switch goos {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"google-chrome",
			"chromium",
		}
	case "windows":
		candidates = windowsHeadlessBrowserCandidates(getenv)
	default:
		candidates = []string{
			"chromium",
			"chromium-browser",
			"google-chrome",
			"google-chrome-stable",
			"microsoft-edge",
		}
	}
	for _, cand := range candidates {
		if strings.ContainsAny(cand, `/\`) {
			if isExec(cand) {
				return cand, true
			}
			continue
		}
		if found, err := lookPath(cand); err == nil && found != "" {
			return found, true
		}
	}
	return "", false
}

// windowsHeadlessBrowserCandidates builds the ordered, case-insensitively
// deduplicated Windows browser candidate list: PATH executables, env-derived
// ProgramFiles/LOCALAPPDATA paths, CHROMEWEBDRIVER/EDGEWEBDRIVER sibling browser
// checks (never accepting chromedriver.exe/msedgedriver.exe), and fixed standard
// install paths so headless discovery still succeeds under stripped daemon envs.
func windowsHeadlessBrowserCandidates(getenv func(string) string) []string {
	seen := make(map[string]struct{}, 24)
	var out []string
	add := func(cand string) {
		trimmed := strings.TrimSpace(cand)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}

	add("chrome.exe")
	add("msedge.exe")
	add("chromium.exe")

	for _, envKey := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if base := strings.TrimSpace(getenv(envKey)); base != "" {
			add(winJoinPath(base, "Google", "Chrome", "Application", "chrome.exe"))
			add(winJoinPath(base, "Microsoft", "Edge", "Application", "msedge.exe"))
			add(winJoinPath(base, "Chromium", "Application", "chrome.exe"))
		}
	}

	// Probe CHROMEWEBDRIVER / EDGEWEBDRIVER without ever treating WebDriver
	// executables (chromedriver.exe / msedgedriver.exe) as the browser binary.
	for _, envKey := range []string{"CHROMEWEBDRIVER", "EDGEWEBDRIVER"} {
		raw := strings.TrimSpace(getenv(envKey))
		if raw == "" {
			continue
		}
		norm := strings.TrimRight(strings.ReplaceAll(raw, "/", `\`), `\`)
		base := strings.ToLower(winPathBase(norm))
		switch base {
		case "chrome.exe", "chromium.exe", "msedge.exe":
			add(norm)
		default:
			dir := norm
			if strings.HasSuffix(base, ".exe") {
				if idx := strings.LastIndexByte(norm, '\\'); idx > 0 {
					dir = norm[:idx]
				}
			}
			add(winJoinPath(dir, "chrome.exe"))
			add(winJoinPath(dir, "chromium.exe"))
			add(winJoinPath(dir, "msedge.exe"))
		}
	}

	// Fixed Windows standard installation paths fallback for minimal/stripped
	// service environments where ProgramFiles / LOCALAPPDATA are omitted.
	drives := make([]string, 0, 2)
	if sysDrive := strings.TrimRight(strings.TrimSpace(getenv("SystemDrive")), `\/`); sysDrive != "" {
		drives = append(drives, sysDrive)
	}
	drives = append(drives, "C:")
	for _, drive := range drives {
		add(winJoinPath(drive, "Program Files", "Google", "Chrome", "Application", "chrome.exe"))
		add(winJoinPath(drive, "Program Files (x86)", "Google", "Chrome", "Application", "chrome.exe"))
		add(winJoinPath(drive, "Program Files (x86)", "Microsoft", "Edge", "Application", "msedge.exe"))
		add(winJoinPath(drive, "Program Files", "Microsoft", "Edge", "Application", "msedge.exe"))
	}
	return out
}

func winJoinPath(base string, elems ...string) string {
	b := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base), "/", `\`), `\`)
	parts := make([]string, 0, len(elems)+1)
	if b != "" {
		parts = append(parts, b)
	}
	for _, e := range elems {
		cleaned := strings.Trim(strings.ReplaceAll(strings.TrimSpace(e), "/", `\`), `\`)
		if cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	return strings.Join(parts, `\`)
}

func winPathBase(p string) string {
	trimmed := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), "/", `\`), `\`)
	if idx := strings.LastIndexByte(trimmed, '\\'); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

func isExecutableFile(p string) bool {
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode().Perm()&0o111 != 0
}

// startCDPSession spawns an isolated headless Chromium process attached to a
// proc.TreeGuard, connects to its loopback page target WebSocket with Proxy: nil,
// and enables Page, Runtime, Log, and download-event reporting.
func startCDPSession(
	ctx context.Context,
	chromeBin, profileDir string,
	redactor *eventbus.SecretRedactor,
) (*cdpSession, error) {
	downloadDir := filepath.Join(profileDir, "downloads")
	if err := os.MkdirAll(downloadDir, 0o700); err != nil {
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Create headless download directory: %v", err))
	}
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Create headless browser process guard: %v", err))
	}

	// Headless launch flags:
	//   --headless=new / --disable-gpu / --disable-dev-shm-usage: zero visible
	//     host browser windows and safe shared-memory sizing on Linux CI VMs.
	//   --use-mock-keychain / --password-store=basic: avoid macOS Keychain &
	//     Linux Secret Service stalls when HOME is an isolated directory.
	//   --proxy-bypass-list=<-loopback>: never route local test/preview traffic
	//     through corporate HTTP proxies.
	//   --remote-debugging-address=127.0.0.1 --remote-debugging-port=0: confine
	//     DevTools strictly to loopback on an OS-assigned ephemeral port.
	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-extensions",
		"--disable-component-update",
		"--use-mock-keychain",
		"--password-store=basic",
		"--proxy-bypass-list=<-loopback>",
		"--window-size=1280,800",
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profileDir,
	}
	if linuxNeedsNoSandbox() {
		// Linux hosts where AppArmor or container policies disable unprivileged
		// user namespaces cannot bootstrap Chromium's zygote sandbox. Never add
		// these flags on macOS or Windows.
		args = append(args, "--no-sandbox", "--disable-setuid-sandbox")
	}
	args = append(args, "about:blank")

	// Clear any stale DevToolsActivePort file from a prior run in this profileDir
	// before launching so DevToolsActivePort polling only accepts the new process.
	_ = os.Remove(filepath.Join(profileDir, "DevToolsActivePort"))

	// Detach from the caller's single-action request context so request completion
	// never SIGKILLs the long-lived Chromium process; proc.TreeGuard owns teardown.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), chromeBin, args...)
	cmd.Env = buildCleanDriverEnv(os.Environ())
	guard.ConfigureCmd(cmd)

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = guard.Close()
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Open headless browser stderr: %v", err))
	}
	cmd.Stdout = io.Discard

	if err := cmd.Start(); err != nil {
		_ = guard.Close()
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Start headless browser failed: %v", err))
	}
	if err := guard.Attach(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = guard.Close()
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Attach headless browser process guard: %v", err))
	}

	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		_ = cmd.Wait()
	}()

	browserWSURL, err := readDevToolsWSURL(ctx, stderrPipe, profileDir, cdpStartupTimeout)
	if err != nil {
		_, _ = guard.Terminate(context.WithoutCancel(ctx), defaultProcessStopGrace)
		<-waitDone
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Headless browser DevTools startup failed: %v", err))
	}

	pageWSURL, err := resolveCDPPageWSURL(ctx, browserWSURL)
	if err != nil {
		_, _ = guard.Terminate(context.WithoutCancel(ctx), defaultProcessStopGrace)
		<-waitDone
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Resolve headless browser page target failed: %v", err))
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	dialer := websocket.Dialer{
		Proxy:            nil,
		HandshakeTimeout: 10 * time.Second,
	}
	conn, resp, err := dialer.DialContext(dialCtx, pageWSURL, nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		_, _ = guard.Terminate(context.WithoutCancel(ctx), defaultProcessStopGrace)
		<-waitDone
		return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Connect headless browser CDP websocket: %v", err))
	}
	conn.SetReadLimit(cdpReadLimitBytes)

	s := &cdpSession{
		cmd:         cmd,
		guard:       guard,
		conn:        conn,
		downloadDir: downloadDir,
		redactor:    redactor,
		pending:     make(map[int64]chan cdpResponse),
		downloads:   make(map[string]*cdpTrackedDownload),
		lastURL:     "about:blank",
		readDone:    make(chan struct{}),
		waitDone:    waitDone,
	}
	go s.readLoop()

	initCtx, initCancel := context.WithTimeout(ctx, 10*time.Second)
	defer initCancel()
	for _, method := range []string{"Page.enable", "Runtime.enable", "Log.enable"} {
		if _, err := s.call(initCtx, method, nil); err != nil {
			_ = s.close(context.WithoutCancel(ctx))
			return nil, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Enable CDP %s: %v", method, err))
		}
	}
	if _, err := s.call(initCtx, "Browser.setDownloadBehavior", map[string]any{
		"behavior":      "allowAndName",
		"downloadPath":  downloadDir,
		"eventsEnabled": true,
	}); err != nil {
		_, _ = s.call(initCtx, "Page.setDownloadBehavior", map[string]any{
			"behavior":     "allow",
			"downloadPath": downloadDir,
		})
	}
	return s, nil
}

// linuxNeedsNoSandbox reports whether the current Linux host restricts
// unprivileged user namespaces (for example Ubuntu 23.10+/24.04 AppArmor,
// Docker containers, or GitHub Actions runners) so Chromium needs --no-sandbox.
// Always returns false on macOS and Windows.
func linuxNeedsNoSandbox() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("GITHUB_ACTIONS")), "true") {
		return true
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if raw, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); err == nil {
		if strings.TrimSpace(string(raw)) == "1" {
			return true
		}
	}
	if raw, err := os.ReadFile("/proc/sys/kernel/unprivileged_userns_clone"); err == nil {
		if strings.TrimSpace(string(raw)) == "0" {
			return true
		}
	}
	return false
}

// readDevToolsWSURL discovers the loopback DevTools WebSocket endpoint either
// from Chromium's stderr stream or from <profileDir>/DevToolsActivePort
// (handling buffered stderr on Windows CI), while continuing to drain stderr
// in the background so Chromium never blocks on a full OS pipe buffer.
func readDevToolsWSURL(ctx context.Context, r io.ReadCloser, profileDir string, timeout time.Duration) (string, error) {
	urlCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		defer func() { _ = r.Close() }()
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
		var tail []string
		for scanner.Scan() {
			line := scanner.Text()
			if m := devToolsListeningRe.FindStringSubmatch(line); len(m) > 1 {
				select {
				case urlCh <- m[1]:
				default:
				}
				_, _ = io.Copy(io.Discard, r)
				return
			}
			if len(tail) < 8 {
				tail = append(tail, line)
			}
		}
		errCh <- fmt.Errorf("DevTools endpoint not reported (stderr=%q)", strings.Join(tail, " | "))
	}()

	activePortPath := ""
	if strings.TrimSpace(profileDir) != "" {
		activePortPath = filepath.Join(profileDir, "DevToolsActivePort")
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()

	for {
		select {
		case wsURL := <-urlCh:
			return wsURL, nil
		case <-poll.C:
			if activePortPath != "" {
				if wsURL, ok := readDevToolsActivePortFile(activePortPath); ok {
					return wsURL, nil
				}
			}
		case err := <-errCh:
			if activePortPath != "" {
				if wsURL, ok := readDevToolsActivePortFile(activePortPath); ok {
					return wsURL, nil
				}
			}
			return "", err
		case <-timer.C:
			if activePortPath != "" {
				if wsURL, ok := readDevToolsActivePortFile(activePortPath); ok {
					return wsURL, nil
				}
			}
			return "", fmt.Errorf("timed out after %s waiting for DevTools endpoint", timeout)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func readDevToolsActivePortFile(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return parseDevToolsActivePort(string(raw))
}

func parseDevToolsActivePort(content string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return "", false
	}
	portStr := strings.TrimSpace(lines[0])
	wsPath := strings.TrimSpace(lines[1])
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 || !strings.HasPrefix(wsPath, "/devtools/browser/") {
		return "", false
	}
	return fmt.Sprintf("ws://127.0.0.1:%d%s", port, wsPath), true
}

// resolveCDPPageWSURL polls the loopback DevTools /json/list endpoint with
// Proxy: nil until a attachable "page" target appears.
func resolveCDPPageWSURL(ctx context.Context, browserWSURL string) (string, error) {
	rest := strings.TrimPrefix(browserWSURL, "ws://")
	hostPort, _, ok := strings.Cut(rest, "/")
	if !ok || hostPort == "" {
		return "", fmt.Errorf("malformed DevTools URL %q", browserWSURL)
	}
	httpClient := netguard.NewLoopbackHTTPClient(5 * time.Second)
	listURL := "http://" + hostPort + "/json/list"

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return "", err
		}
		resp, err := httpClient.Do(req)
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			if json.Unmarshal(raw, &targets) == nil {
				for _, tgt := range targets {
					if tgt.Type == "page" && strings.HasPrefix(tgt.WebSocketDebuggerURL, "ws://") {
						return tgt.WebSocketDebuggerURL, nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return "", errors.New("no page target found on DevTools /json/list")
}
