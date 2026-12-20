package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	cdpStartupTimeout      = 15 * time.Second
	cdpReadLimitBytes      = 32 << 20 // 32 MiB for high-DPI PNG screenshots
	cdpNavLoadTimeout      = 5 * time.Second
	cdpDownloadWaitTimeout = 5 * time.Second
	cdpEventSettleDelay    = 60 * time.Millisecond
)

var devToolsListeningRe = regexp.MustCompile(`DevTools listening on (ws://127\.0\.0\.1:\d+/devtools/browser/[^\s]+)`)

type cdpHeadlessManager struct {
	redactor *eventbus.SecretRedactor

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

func (m *cdpHeadlessManager) executeAction(
	ctx context.Context,
	profileDir string,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	sess, err := m.getOrStartSession(ctx, profileDir)
	if err != nil {
		return DriverOutput{}, err
	}
	out, err := sess.executeAction(ctx, req, resolvedSecret, hasSecret)
	if err != nil && sess.isDead() {
		m.dropSession(ctx, profileDir, sess)
	}
	return out, err
}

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

func (m *cdpHeadlessManager) dropSession(ctx context.Context, profileDir string, target *cdpSession) {
	clean := filepath.Clean(profileDir)
	m.mu.Lock()
	if cur, ok := m.sessions[clean]; ok && cur == target {
		delete(m.sessions, clean)
	}
	m.mu.Unlock()
	_ = target.close(context.WithoutCancel(ctx))
}

func (m *cdpHeadlessManager) getOrStartSession(ctx context.Context, profileDir string) (*cdpSession, error) {
	clean := filepath.Clean(profileDir)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errno.BrowserDriverError.WithMessage("Headless CDP browser manager is closed.")
	}
	if existing, ok := m.sessions[clean]; ok && !existing.isDead() {
		m.mu.Unlock()
		return existing, nil
	}
	m.mu.Unlock()

	chromeBin, ok := findHeadlessChromeBinary()
	if !ok {
		return nil, errno.BrowserDriverError.WithMessage(
			"Neither 'agent-browser' nor a local Chromium/Chrome executable was found for headless execution.",
		)
	}
	sess, err := startCDPSession(ctx, chromeBin, clean, m.redactor)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = sess.close(context.WithoutCancel(ctx))
		return nil, errno.BrowserDriverError.WithMessage("Headless CDP browser manager is closed.")
	}
	if existing, ok := m.sessions[clean]; ok && !existing.isDead() {
		m.mu.Unlock()
		_ = sess.close(context.WithoutCancel(ctx))
		return existing, nil
	}
	m.sessions[clean] = sess
	m.mu.Unlock()
	return sess, nil
}

func findHeadlessChromeBinary() (string, bool) {
	if custom := strings.TrimSpace(os.Getenv("ELLO_CHROME_BIN")); custom != "" {
		if isExecutableFile(custom) {
			return custom, true
		}
	}
	var candidates []string
	switch runtime.GOOS {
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
		candidates = []string{"chrome.exe", "msedge.exe", "chromium.exe"}
		for _, envKey := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
			if base := strings.TrimSpace(os.Getenv(envKey)); base != "" {
				candidates = append(candidates,
					filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
				)
			}
		}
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
			if isExecutableFile(cand) {
				return cand, true
			}
			continue
		}
		if found, err := exec.LookPath(cand); err == nil && found != "" {
			return found, true
		}
	}
	return "", false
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

type cdpRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type cdpWireMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type cdpResponse struct {
	Result json.RawMessage
	Err    error
}

type cdpTrackedDownload struct {
	guid      string
	filename  string
	url       string
	sizeBytes int64
	completed bool
	canceled  bool
}

type cdpSession struct {
	cmd         *exec.Cmd
	guard       proc.TreeGuard
	conn        *websocket.Conn
	downloadDir string
	redactor    *eventbus.SecretRedactor

	execMu  sync.Mutex
	writeMu sync.Mutex
	nextID  atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan cdpResponse

	evtMu           sync.Mutex
	consoleErrors   []string
	dialogs         []string
	downloads       map[string]*cdpTrackedDownload
	downloadOrder   []string
	loadNotifyCh    chan struct{}
	dlBeginNotifyCh chan struct{}
	dlDoneNotifyCh  chan struct{}

	dead     atomic.Bool
	closeOne sync.Once
	readDone chan struct{}
	waitDone chan struct{}
}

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

	args := []string{
		"--headless=new",
		"--disable-gpu",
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
		"about:blank",
	}
	cmd := exec.Command(chromeBin, args...)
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

	browserWSURL, err := readDevToolsWSURL(ctx, stderrPipe, cdpStartupTimeout)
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
	conn, resp, err := websocket.DefaultDialer.DialContext(dialCtx, pageWSURL, nil)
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

func readDevToolsWSURL(ctx context.Context, r io.ReadCloser, timeout time.Duration) (string, error) {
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
				urlCh <- m[1]
				// Drain remaining stderr in background so Chromium never blocks on pipe writes.
				_, _ = io.Copy(io.Discard, r)
				return
			}
			if len(tail) < 8 {
				tail = append(tail, line)
			}
		}
		errCh <- fmt.Errorf("DevTools endpoint not reported (stderr=%q)", strings.Join(tail, " | "))
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case wsURL := <-urlCh:
		return wsURL, nil
	case err := <-errCh:
		return "", err
	case <-timer.C:
		return "", fmt.Errorf("timed out after %s waiting for DevTools endpoint", timeout)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func resolveCDPPageWSURL(ctx context.Context, browserWSURL string) (string, error) {
	// browserWSURL format: ws://127.0.0.1:<port>/devtools/browser/<id>
	rest := strings.TrimPrefix(browserWSURL, "ws://")
	hostPort, _, ok := strings.Cut(rest, "/")
	if !ok || hostPort == "" {
		return "", fmt.Errorf("malformed DevTools URL %q", browserWSURL)
	}
	httpClient := &http.Client{Timeout: 5 * time.Second}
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

func (s *cdpSession) isDead() bool {
	return s.dead.Load()
}

func (s *cdpSession) terminate() error {
	var firstErr error
	s.closeOne.Do(func() {
		s.dead.Store(true)
		if s.conn != nil {
			_ = s.conn.Close()
		}
		<-s.readDone
		if s.guard != nil {
			if err := s.guard.Close(); err != nil {
				firstErr = err
			}
		}
		select {
		case <-s.waitDone:
		case <-time.After(defaultProcessStopGrace + 500*time.Millisecond):
		}
	})
	return firstErr
}

func (s *cdpSession) close(ctx context.Context) error {
	var firstErr error
	s.closeOne.Do(func() {
		s.dead.Store(true)
		if s.conn != nil {
			_ = s.conn.Close()
		}
		<-s.readDone
		if s.guard != nil {
			termCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultProcessStopGrace)
			defer cancel()
			if _, err := s.guard.Terminate(termCtx, defaultProcessStopGrace); err != nil {
				firstErr = err
			}
		}
		select {
		case <-s.waitDone:
		case <-time.After(defaultProcessStopGrace + 500*time.Millisecond):
		}
	})
	return firstErr
}

func (s *cdpSession) readLoop() {
	defer close(s.readDone)
	defer func() {
		s.dead.Store(true)
		s.pendingMu.Lock()
		for id, ch := range s.pending {
			ch <- cdpResponse{Err: errors.New("headless CDP connection closed")}
			delete(s.pending, id)
		}
		s.pendingMu.Unlock()
	}()

	for {
		_, raw, err := s.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg cdpWireMessage
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			s.pendingMu.Lock()
			ch, ok := s.pending[msg.ID]
			if ok {
				delete(s.pending, msg.ID)
			}
			s.pendingMu.Unlock()
			if ok {
				if msg.Error != nil {
					ch <- cdpResponse{Err: fmt.Errorf("CDP error %d: %s", msg.Error.Code, msg.Error.Message)}
				} else {
					ch <- cdpResponse{Result: msg.Result}
				}
			}
			continue
		}
		if msg.Method != "" {
			s.handleEvent(msg.Method, msg.Params)
		}
	}
}

func (s *cdpSession) handleEvent(method string, params json.RawMessage) {
	switch method {
	case "Page.loadEventFired":
		s.evtMu.Lock()
		if s.loadNotifyCh != nil {
			select {
			case s.loadNotifyCh <- struct{}{}:
			default:
			}
		}
		s.evtMu.Unlock()

	case "Runtime.consoleAPICalled":
		var ev struct {
			Type string `json:"type"`
			Args []struct {
				Type        string `json:"type"`
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.Type != "error" {
			return
		}
		parts := make([]string, 0, len(ev.Args))
		for _, arg := range ev.Args {
			switch {
			case strings.TrimSpace(arg.Description) != "":
				parts = append(parts, strings.TrimSpace(arg.Description))
			case arg.Value != nil:
				parts = append(parts, fmt.Sprint(arg.Value))
			}
		}
		if text := strings.TrimSpace(strings.Join(parts, " ")); text != "" {
			s.evtMu.Lock()
			s.consoleErrors = append(s.consoleErrors, text)
			s.evtMu.Unlock()
		}

	case "Runtime.exceptionThrown":
		var ev struct {
			ExceptionDetails json.RawMessage `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &ev) != nil {
			return
		}
		if detail := extractStructuredExceptionDetail(ev.ExceptionDetails); detail != "" {
			s.evtMu.Lock()
			s.consoleErrors = append(s.consoleErrors, "pageerror: "+detail)
			s.evtMu.Unlock()
		}

	case "Log.entryAdded":
		var ev struct {
			Entry struct {
				Level string `json:"level"`
				Text  string `json:"text"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.Entry.Level != "error" {
			return
		}
		if text := strings.TrimSpace(ev.Entry.Text); text != "" {
			s.evtMu.Lock()
			s.consoleErrors = append(s.consoleErrors, text)
			s.evtMu.Unlock()
		}

	case "Page.javascriptDialogOpening":
		var ev struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(params, &ev) == nil && strings.TrimSpace(ev.Message) != "" {
			s.evtMu.Lock()
			s.dialogs = append(s.dialogs, fmt.Sprintf("%s: %s", ev.Type, ev.Message))
			s.evtMu.Unlock()
		}

	case "Browser.downloadWillBegin", "Page.downloadWillBegin":
		var ev struct {
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.GUID == "" {
			return
		}
		name := strings.TrimSpace(ev.SuggestedFilename)
		if name == "" {
			name = inferFilenameFromURL(ev.URL)
		}
		s.evtMu.Lock()
		if _, exists := s.downloads[ev.GUID]; !exists {
			s.downloadOrder = append(s.downloadOrder, ev.GUID)
		}
		s.downloads[ev.GUID] = &cdpTrackedDownload{
			guid:     ev.GUID,
			filename: name,
			url:      strings.TrimSpace(ev.URL),
		}
		if s.dlBeginNotifyCh != nil {
			select {
			case s.dlBeginNotifyCh <- struct{}{}:
			default:
			}
		}
		s.evtMu.Unlock()

	case "Browser.downloadProgress", "Page.downloadProgress":
		var ev struct {
			GUID          string  `json:"guid"`
			TotalBytes    float64 `json:"totalBytes"`
			ReceivedBytes float64 `json:"receivedBytes"`
			State         string  `json:"state"`
		}
		if json.Unmarshal(params, &ev) != nil || ev.GUID == "" {
			return
		}
		s.evtMu.Lock()
		dl, ok := s.downloads[ev.GUID]
		if ok {
			sz := int64(ev.ReceivedBytes)
			if int64(ev.TotalBytes) > sz {
				sz = int64(ev.TotalBytes)
			}
			dl.sizeBytes = sz
			switch ev.State {
			case "completed":
				dl.completed = true
			case "canceled":
				dl.canceled = true
			}
		}
		if (ev.State == "completed" || ev.State == "canceled") && s.dlDoneNotifyCh != nil {
			select {
			case s.dlDoneNotifyCh <- struct{}{}:
			default:
			}
		}
		s.evtMu.Unlock()
	}
}

func (s *cdpSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if s.isDead() {
		return nil, errors.New("headless CDP session is closed")
	}
	id := s.nextID.Add(1)
	ch := make(chan cdpResponse, 1)
	s.pendingMu.Lock()
	s.pending[id] = ch
	s.pendingMu.Unlock()

	s.writeMu.Lock()
	wErr := s.conn.WriteJSON(cdpRequest{ID: id, Method: method, Params: params})
	s.writeMu.Unlock()
	if wErr != nil {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return nil, wErr
	}

	select {
	case resp := <-ch:
		return resp.Result, resp.Err
	case <-ctx.Done():
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *cdpSession) resetActionEvents() (loadCh, dlBeginCh, dlDoneCh chan struct{}) {
	loadCh = make(chan struct{}, 2)
	dlBeginCh = make(chan struct{}, 4)
	dlDoneCh = make(chan struct{}, 4)
	s.evtMu.Lock()
	// Keep any asynchronous console_errors / pageerrors emitted between actions
	// so drainActionEvents reports them instead of silently dropping them.
	s.dialogs = nil
	clear(s.downloads)
	s.downloadOrder = nil
	s.loadNotifyCh = loadCh
	s.dlBeginNotifyCh = dlBeginCh
	s.dlDoneNotifyCh = dlDoneCh
	s.evtMu.Unlock()
	return loadCh, dlBeginCh, dlDoneCh
}

func (s *cdpSession) drainActionEvents(extraSecrets []string) (consoleErrors, dialogs []string, downloads []DownloadEffect) {
	s.evtMu.Lock()
	rawErrs := append([]string(nil), s.consoleErrors...)
	rawDialogs := append([]string(nil), s.dialogs...)
	tracked := make([]cdpTrackedDownload, 0, len(s.downloadOrder))
	for _, guid := range s.downloadOrder {
		if dl, ok := s.downloads[guid]; ok && !dl.canceled {
			tracked = append(tracked, *dl)
		}
	}
	s.consoleErrors = nil
	s.dialogs = nil
	clear(s.downloads)
	s.downloadOrder = nil
	s.evtMu.Unlock()

	consoleErrors = ports.SanitizeSlice(s.redactor, mergeUniqueErrors(rawErrs), extraSecrets)
	dialogs = ports.SanitizeSlice(s.redactor, rawDialogs, extraSecrets)
	downloads = make([]DownloadEffect, 0, len(tracked))
	for _, dl := range tracked {
		sz := dl.sizeBytes
		mimeType := mime.TypeByExtension(filepath.Ext(dl.filename))
		savedPath := filepath.Join(s.downloadDir, dl.guid)
		if fi, err := os.Stat(savedPath); err == nil && !fi.IsDir() {
			if fi.Size() > sz {
				sz = fi.Size()
			}
			if mimeType == "" {
				if f, oErr := os.Open(savedPath); oErr == nil {
					buf := make([]byte, 512)
					n, _ := f.Read(buf)
					_ = f.Close()
					if n > 0 {
						mimeType = http.DetectContentType(buf[:n])
					}
				}
			}
		}
		if semi := strings.IndexByte(mimeType, ';'); semi >= 0 {
			mimeType = strings.TrimSpace(mimeType[:semi])
		}
		downloads = append(downloads, DownloadEffect{
			Filename:  ports.SanitizeText(s.redactor, dl.filename, extraSecrets),
			URL:       ports.SanitizeText(s.redactor, dl.url, extraSecrets),
			MimeType:  ports.SanitizeText(s.redactor, mimeType, extraSecrets),
			SizeBytes: sz,
		})
	}
	return consoleErrors, dialogs, downloads
}

func (s *cdpSession) hasPendingDownloads() bool {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	for _, dl := range s.downloads {
		if !dl.completed && !dl.canceled {
			return true
		}
	}
	return false
}

func (s *cdpSession) hasAnyDownload() bool {
	s.evtMu.Lock()
	defer s.evtMu.Unlock()
	return len(s.downloadOrder) > 0
}

func (s *cdpSession) waitForDownloads(ctx context.Context, dlDoneCh <-chan struct{}, limit time.Duration) {
	if !s.hasPendingDownloads() {
		return
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for s.hasPendingDownloads() {
		select {
		case <-dlDoneCh:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (s *cdpSession) currentPageMeta(ctx context.Context) (pageURL, title string) {
	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    "({ url: window.location.href || '', title: document.title || '' })",
		"returnByValue": true,
	})
	if err != nil {
		return "", ""
	}
	var out struct {
		Result struct {
			Value struct {
				URL   string `json:"url"`
				Title string `json:"title"`
			} `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &out) == nil {
		return out.Result.Value.URL, out.Result.Value.Title
	}
	return "", ""
}

func (s *cdpSession) executeAction(
	ctx context.Context,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
) (DriverOutput, error) {
	s.execMu.Lock()
	defer s.execMu.Unlock()

	timeout := time.Duration(req.EffectiveTimeoutMS()) * time.Millisecond
	if timeout < time.Second {
		timeout = time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var extraSecrets []string
	if hasSecret && resolvedSecret != "" {
		extraSecrets = []string{resolvedSecret}
	}

	prevURL, prevTitle := s.currentPageMeta(runCtx)
	if req.ExpectURL != nil && strings.TrimSpace(*req.ExpectURL) != "" && prevURL != strings.TrimSpace(*req.ExpectURL) {
		code := "BROWSER_EXPECTED_URL_MISMATCH"
		msg := fmt.Sprintf("Expected URL %q, got %q", strings.TrimSpace(*req.ExpectURL), prevURL)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []DownloadEffect{},
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	loadCh, dlBeginCh, dlDoneCh := s.resetActionEvents()

	switch req.Action {
	case ActionGoto:
		return s.execGoto(runCtx, req, prevURL, prevTitle, loadCh, dlBeginCh, dlDoneCh, extraSecrets)
	case ActionScreenshot:
		return s.execScreenshot(runCtx, prevURL, prevTitle, extraSecrets)
	case ActionEval:
		return s.execEval(runCtx, req, prevURL, prevTitle, dlDoneCh, extraSecrets)
	case ActionSnapshot:
		return s.execSnapshot(runCtx, req, prevURL, prevTitle, extraSecrets)
	case ActionDialog:
		return s.execDialog(runCtx, req, prevURL, prevTitle, extraSecrets)
	default:
		return s.execDOMAction(runCtx, req, resolvedSecret, hasSecret, prevURL, prevTitle, dlBeginCh, dlDoneCh, extraSecrets)
	}
}

func (s *cdpSession) execGoto(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	loadCh, dlBeginCh, dlDoneCh <-chan struct{},
	extraSecrets []string,
) (DriverOutput, error) {
	if req.URL == nil || strings.TrimSpace(*req.URL) == "" {
		return DriverOutput{}, errno.ValidationError.WithMessage("'goto' action requires non-empty 'url'.")
	}
	target := strings.TrimSpace(*req.URL)
	raw, err := s.call(ctx, "Page.navigate", map[string]any{"url": target})
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP Page.navigate failed: %v", err))
	}
	var navRes struct {
		ErrorText string `json:"errorText"`
	}
	_ = json.Unmarshal(raw, &navRes)

	if navRes.ErrorText != "" {
		if strings.Contains(navRes.ErrorText, "ERR_ABORTED") && !s.hasAnyDownload() {
			timer := time.NewTimer(600 * time.Millisecond)
			select {
			case <-dlBeginCh:
			case <-timer.C:
			case <-ctx.Done():
			}
			timer.Stop()
		}
		if s.hasAnyDownload() {
			s.waitForDownloads(ctx, dlDoneCh, cdpDownloadWaitTimeout)
			consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
			return DriverOutput{
				OK:            true,
				Output:        fmt.Sprintf("Download triggered (%d file(s))", len(dls)),
				URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
				Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
				Navigated:     false,
				ConsoleErrors: consoleErrs,
				Dialogs:       dialogs,
				Downloads:     dls,
				NewTabIDs:     []string{},
			}, nil
		}
		consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
		code := "NAVIGATION_FAILED"
		msg := ports.SanitizeText(s.redactor, navRes.ErrorText, extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			Navigated:     false,
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	// Wait for document load or download start.
	loadTimer := time.NewTimer(cdpNavLoadTimeout)
	select {
	case <-loadCh:
	case <-dlBeginCh:
	case <-loadTimer.C:
	case <-ctx.Done():
	}
	loadTimer.Stop()

	if s.hasAnyDownload() {
		s.waitForDownloads(ctx, dlDoneCh, cdpDownloadWaitTimeout)
	} else {
		settleTimer := time.NewTimer(cdpEventSettleDelay)
		select {
		case <-settleTimer.C:
		case <-ctx.Done():
		}
		settleTimer.Stop()
	}

	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	curURL, curTitle := s.currentPageMeta(ctx)
	if len(dls) > 0 && (curURL == "" || curURL == prevURL || isDownloadURL(curURL, dls)) {
		return DriverOutput{
			OK:            true,
			Output:        fmt.Sprintf("Download triggered (%d file(s))", len(dls)),
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			Navigated:     false,
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
		}, nil
	}
	if curURL == "" {
		curURL = target
	}
	return DriverOutput{
		OK:            true,
		Output:        ports.SanitizeText(s.redactor, "Navigated to "+curURL, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Navigated:     true,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execScreenshot(
	ctx context.Context,
	prevURL, prevTitle string,
	extraSecrets []string,
) (DriverOutput, error) {
	raw, err := s.call(ctx, "Page.captureScreenshot", map[string]any{"format": "png"})
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP Page.captureScreenshot failed: %v", err))
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &shot); err != nil || shot.Data == "" {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage("CDP Page.captureScreenshot returned empty image data.")
	}
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	return DriverOutput{
		OK:            true,
		Output:        "data:image/png;base64," + shot.Data,
		URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
		Navigated:     false,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execEval(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	dlDoneCh <-chan struct{},
	extraSecrets []string,
) (DriverOutput, error) {
	expr := ports.DerefStr(req.Value)
	if strings.TrimSpace(expr) == "" {
		code := "INVALID_PARAMS"
		msg := `Action "eval" requires a non-empty "value" expression.`
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []DownloadEffect{},
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	})
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP Runtime.evaluate failed: %v", err))
	}
	var evalRes struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &evalRes); err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("Decode CDP eval response: %v", err))
	}

	if s.hasAnyDownload() {
		s.waitForDownloads(ctx, dlDoneCh, cdpDownloadWaitTimeout)
	} else {
		settleTimer := time.NewTimer(cdpEventSettleDelay)
		select {
		case <-settleTimer.C:
		case <-ctx.Done():
		}
		settleTimer.Stop()
	}

	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	curURL, curTitle := s.currentPageMeta(ctx)
	if curURL == "" || (len(dls) > 0 && isDownloadURL(curURL, dls)) {
		curURL = prevURL
		curTitle = prevTitle
	}

	if len(bytes.TrimSpace(evalRes.ExceptionDetails)) > 0 && !bytes.Equal(bytes.TrimSpace(evalRes.ExceptionDetails), []byte("null")) {
		detail := extractStructuredExceptionDetail(evalRes.ExceptionDetails)
		if detail == "" {
			detail = "Uncaught JavaScript exception"
		}
		code := "EVAL_EXCEPTION"
		msg := ports.SanitizeText(s.redactor, detail, extraSecrets)
		consoleErrs = ports.SanitizeSlice(s.redactor, mergeUniqueErrors(consoleErrs, []string{msg}), extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
			Navigated:     curURL != "" && curURL != prevURL,
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	var rendered string
	switch {
	case evalRes.Result.Type == "undefined":
		rendered = "undefined"
	case evalRes.Result.Value != nil:
		if str, ok := evalRes.Result.Value.(string); ok {
			rendered = str
		} else if b, mErr := json.Marshal(evalRes.Result.Value); mErr == nil {
			rendered = string(b)
		} else {
			rendered = fmt.Sprint(evalRes.Result.Value)
		}
	default:
		rendered = evalRes.Result.Description
	}
	return DriverOutput{
		OK:            true,
		Output:        ports.SanitizeText(s.redactor, rendered, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Navigated:     curURL != "" && curURL != prevURL && len(dls) == 0,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execSnapshot(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	extraSecrets []string,
) (DriverOutput, error) {
	optsJSON, _ := json.Marshal(map[string]any{
		"interactiveOnly": req.EffectiveInteractiveOnly(),
		"compact":         req.EffectiveCompact(),
		"selector":        targetSelector(req),
	})
	expr := buildCDPSnapshotScript(string(optsJSON))
	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
	})
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP snapshot failed: %v", err))
	}
	var out struct {
		Result struct {
			Value struct {
				Snapshot string `json:"snapshot"`
				URL      string `json:"url"`
				Title    string `json:"title"`
			} `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &out)
	snapText := ports.SanitizeText(s.redactor, out.Result.Value.Snapshot, extraSecrets)
	curURL := ports.FirstNonEmpty(out.Result.Value.URL, prevURL)
	curTitle := ports.FirstNonEmpty(out.Result.Value.Title, prevTitle)
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	return DriverOutput{
		OK:            true,
		Output:        snapText,
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Snapshot:      &snapText,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execDialog(
	ctx context.Context,
	req ActionRequest,
	prevURL, prevTitle string,
	extraSecrets []string,
) (DriverOutput, error) {
	act, err := validateDriverDialogAction(ports.DerefStr(req.Value))
	if err != nil {
		return DriverOutput{}, err
	}
	accept := act == "accept"
	if _, err := s.call(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": accept}); err != nil {
		code := "DIALOG_FAILED"
		msg := ports.SanitizeText(s.redactor, err.Error(), extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
			ConsoleErrors: []string{},
			Dialogs:       []string{},
			Downloads:     []DownloadEffect{},
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}
	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	return DriverOutput{
		OK:            true,
		Output:        "Handled dialog: " + act,
		URL:           ports.SanitizeText(s.redactor, prevURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, prevTitle, extraSecrets),
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
	}, nil
}

func (s *cdpSession) execDOMAction(
	ctx context.Context,
	req ActionRequest,
	resolvedSecret string,
	hasSecret bool,
	prevURL, prevTitle string,
	dlBeginCh, dlDoneCh <-chan struct{},
	extraSecrets []string,
) (DriverOutput, error) {
	val := ports.DerefStr(req.Value)
	if hasSecret {
		val = resolvedSecret
	}
	if req.Action == ActionWait && targetSelector(req) == "" {
		ms := 500
		if req.ExtraArgs != nil && req.ExtraArgs.MS > 0 {
			ms = req.ExtraArgs.MS
		}
		if parsed, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && parsed > 0 {
			ms = parsed
		}
		if ms > 30000 {
			ms = 30000
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return DriverOutput{}, ctx.Err()
		}
		timer.Stop()
		consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
		curURL, curTitle := s.currentPageMeta(ctx)
		return DriverOutput{
			OK:            true,
			Output:        fmt.Sprintf("Waited %dms", ms),
			URL:           ports.SanitizeText(s.redactor, ports.FirstNonEmpty(curURL, prevURL), extraSecrets),
			Title:         ports.SanitizeText(s.redactor, ports.FirstNonEmpty(curTitle, prevTitle), extraSecrets),
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
		}, nil
	}

	dir := "down"
	amt := 400
	if req.ExtraArgs != nil {
		if req.ExtraArgs.Direction != "" {
			dir = req.ExtraArgs.Direction
		}
		if req.ExtraArgs.Amount > 0 {
			amt = req.ExtraArgs.Amount
		}
	}
	payloadJSON, _ := json.Marshal(map[string]any{
		"action":    string(req.Action),
		"ref":       strings.TrimSpace(ports.DerefStr(req.Ref)),
		"selector":  strings.TrimSpace(ports.DerefStr(req.Selector)),
		"value":     val,
		"key":       ports.FirstNonEmpty(ports.DerefStr(req.Key), val, "Enter"),
		"direction": dir,
		"amount":    amt,
	})
	raw, err := s.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    buildCDPDOMActionScript(string(payloadJSON)),
		"returnByValue": true,
		"userGesture":   true,
	})
	if err != nil {
		return DriverOutput{}, errno.BrowserDriverError.WithMessage(fmt.Sprintf("CDP DOM action failed: %v", err))
	}
	var out struct {
		Result struct {
			Value struct {
				OK           bool   `json:"ok"`
				Output       string `json:"output"`
				ErrorCode    string `json:"error_code"`
				ErrorMessage string `json:"error_message"`
			} `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	_ = json.Unmarshal(raw, &out)

	// Allow triggered downloads or console errors to arrive before draining.
	settleTimer := time.NewTimer(cdpEventSettleDelay)
	select {
	case <-dlBeginCh:
	case <-settleTimer.C:
	case <-ctx.Done():
	}
	settleTimer.Stop()
	if s.hasAnyDownload() {
		s.waitForDownloads(ctx, dlDoneCh, cdpDownloadWaitTimeout)
	}

	consoleErrs, dialogs, dls := s.drainActionEvents(extraSecrets)
	curURL, curTitle := s.currentPageMeta(ctx)
	if curURL == "" || (len(dls) > 0 && isDownloadURL(curURL, dls)) {
		curURL = prevURL
		curTitle = prevTitle
	}
	if len(bytes.TrimSpace(out.ExceptionDetails)) > 0 && !bytes.Equal(bytes.TrimSpace(out.ExceptionDetails), []byte("null")) {
		code := "ACTION_EXCEPTION"
		msg := ports.SanitizeText(s.redactor, extractStructuredExceptionDetail(out.ExceptionDetails), extraSecrets)
		return DriverOutput{
			OK:            false,
			URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
			Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
			ConsoleErrors: consoleErrs,
			Dialogs:       dialogs,
			Downloads:     dls,
			NewTabIDs:     []string{},
			ErrorCode:     &code,
			ErrorMessage:  &msg,
		}, nil
	}

	res := out.Result.Value
	var errCode, errMsg *string
	if !res.OK {
		c := ports.FirstNonEmpty(res.ErrorCode, "ACTION_FAILED")
		m := ports.SanitizeText(s.redactor, ports.FirstNonEmpty(res.ErrorMessage, "Browser action failed"), extraSecrets)
		errCode = &c
		errMsg = &m
	}
	return DriverOutput{
		OK:            res.OK,
		Output:        ports.SanitizeText(s.redactor, res.Output, extraSecrets),
		URL:           ports.SanitizeText(s.redactor, curURL, extraSecrets),
		Title:         ports.SanitizeText(s.redactor, curTitle, extraSecrets),
		Navigated:     curURL != "" && curURL != prevURL && len(dls) == 0,
		ConsoleErrors: consoleErrs,
		Dialogs:       dialogs,
		Downloads:     dls,
		NewTabIDs:     []string{},
		ErrorCode:     errCode,
		ErrorMessage:  errMsg,
	}, nil
}

func buildCDPSnapshotScript(serializedOpts string) string {
	return `(function(opts) {
		var REG_SYM = Symbol.for('ello.cdpRefs');
		var refMap = new Map();
		window[REG_SYM] = refMap;
		var root = opts.selector ? document.querySelector(opts.selector) : (document.body || document.documentElement);
		var pageUrl = window.location.href || '';
		var pageTitle = document.title || '';
		if (!root) {
			return { snapshot: '', url: pageUrl, title: pageTitle };
		}
		var INTERACTIVE = new Set(['A', 'BUTTON', 'INPUT', 'SELECT', 'TEXTAREA', 'SUMMARY']);
		var lines = ['page "' + pageTitle.replace(/"/g, '\\"') + '" url=' + pageUrl];
		var seq = 0;
		var walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
		var cur = root;
		while (cur && lines.length < 300) {
			if (cur instanceof Element) {
				var interactive = INTERACTIVE.has(cur.tagName) || cur.getAttribute('role') === 'button' || cur.getAttribute('role') === 'textbox';
				var txt = String(cur.getAttribute('aria-label') || cur.getAttribute('placeholder') || cur.innerText || cur.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 120);
				if (interactive) {
					seq += 1;
					var ref = '@e' + seq;
					refMap.set(ref, cur);
					lines.push('- ' + cur.tagName.toLowerCase() + (txt ? ' "' + txt.replace(/"/g, '\\"') + '"' : '') + ' [ref=' + ref + ']');
				} else if (!opts.interactiveOnly && txt) {
					lines.push('- ' + cur.tagName.toLowerCase() + ' "' + txt.replace(/"/g, '\\"') + '"');
				}
			}
			cur = walker.nextNode();
		}
		if (seq === 0) {
			var bodyTxt = String(root.innerText || root.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 1200);
			if (bodyTxt) lines.push('- text "' + bodyTxt.replace(/"/g, '\\"') + '"');
		}
		return { snapshot: lines.join('\n'), url: pageUrl, title: pageTitle };
	})(` + serializedOpts + `)`
}

func buildCDPDOMActionScript(serializedArgs string) string {
	return `(function(args) {
		var REG_SYM = Symbol.for('ello.cdpRefs');
		var refMap = window[REG_SYM] instanceof Map ? window[REG_SYM] : null;
		function findTarget() {
			if (args.ref && refMap) {
				var el = refMap.get(args.ref);
				if (el && el.isConnected) return el;
			}
			if (args.selector) {
				try { return document.querySelector(args.selector); } catch (e) { return { __err: String(e) }; }
			}
			return null;
		}
		if (args.action === 'read') {
			var rt = findTarget();
			if (rt && rt.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: rt.__err };
			var src = rt || document.body || document.documentElement;
			return { ok: true, output: src ? String(src.innerText || src.textContent || '').slice(0, 48000) : '' };
		}
		if (args.action === 'scroll') {
			var dx = 0, dy = 0;
			if (args.direction === 'up') dy = -args.amount;
			else if (args.direction === 'left') dx = -args.amount;
			else if (args.direction === 'right') dx = args.amount;
			else dy = args.amount;
			window.scrollBy(dx, dy);
			return { ok: true, output: 'Scrolled ' + args.direction + ' ' + args.amount };
		}
		if (args.action === 'press') {
			var pe = findTarget() || document.activeElement || document.body;
			if (pe && pe.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: pe.__err };
			pe.dispatchEvent(new KeyboardEvent('keydown', { key: args.key, bubbles: true }));
			pe.dispatchEvent(new KeyboardEvent('keyup', { key: args.key, bubbles: true }));
			return { ok: true, output: 'Pressed ' + args.key };
		}
		var target = findTarget();
		if (target && target.__err) return { ok: false, error_code: 'INVALID_SELECTOR', error_message: target.__err };
		if (!target) return { ok: false, error_code: 'ELEMENT_NOT_FOUND', error_message: 'Target element not found: ' + (args.ref || args.selector || '(none)') };
		if (args.action === 'wait') return { ok: true, output: 'Element ready' };
		if (args.action === 'hover') {
			target.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
			return { ok: true, output: 'Hovered ' + (args.ref || args.selector) };
		}
		if (args.action === 'click') {
			if (typeof target.click === 'function') target.click();
			else target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
			return { ok: true, output: 'Clicked ' + (args.ref || args.selector) };
		}
		if (args.action === 'fill' || args.action === 'type') {
			if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
				target.value = args.action === 'type' ? (target.value + args.value) : args.value;
				target.dispatchEvent(new Event('input', { bubbles: true }));
				target.dispatchEvent(new Event('change', { bubbles: true }));
				return { ok: true, output: (args.action === 'fill' ? 'Filled ' : 'Typed ') + (args.ref || args.selector) };
			}
			return { ok: false, error_code: 'ELEMENT_NOT_EDITABLE', error_message: 'Target element is not editable' };
		}
		if (args.action === 'select') {
			if (!(target instanceof HTMLSelectElement)) return { ok: false, error_code: 'ELEMENT_NOT_SELECT', error_message: 'Target is not a <select>' };
			target.value = args.value;
			target.dispatchEvent(new Event('change', { bubbles: true }));
			return { ok: true, output: 'Selected ' + args.value };
		}
		return { ok: false, error_code: 'UNSUPPORTED_ACTION', error_message: 'Unsupported action: ' + args.action };
	})(` + serializedArgs + `)`
}
