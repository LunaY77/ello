//go:build live_l1

// Package live_test implements Ello's L1 headless compiled-binary regression
// suite. Every test drives the real compiled ello-server, ello, and ello-node
// binaries purely as black-box OS processes over HTTP, SSE, WebSocket, and
// CLI stdio with zero server/biz imports and zero mocks.
//
// Isolation & cleanup invariants:
//   - Binary discovery prefers prebuilt artifacts from ELLO_BIN_DIR (handling
//     Windows .exe suffixes automatically) and falls back to building all three
//     decoupled CGO_ENABLED=0 binaries once into a temporary directory cleaned
//     up in TestMain.
//   - Every server instance runs inside an isolated temporary ELLO_HOME with a
//     strict minimal OS environment allowlist plus explicit HOME, USERPROFILE,
//     ELLO_HOME, ELLO_DATA_DIR, XDG_*, APPDATA/LOCALAPPDATA, and isolated Git
//     config overrides (GIT_CONFIG_NOSYSTEM=1, empty GIT_CONFIG_GLOBAL),
//     guaranteeing zero reads/writes against ~/.ello, ~/.claude, ~/.codex, or
//     host gitconfig and zero outbound network traffic or credential leakage.
//   - Listeners always bind to 127.0.0.1:0, publish readiness via --ready-file
//     (ready.json), and are torn down deterministically by exact process PID in
//     t.Cleanup with post-exit liveness verification.
package live_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	serverReadyTimeout = 15 * time.Second
	serverStopTimeout  = 5 * time.Second
	cliExecTimeout     = 15 * time.Second
)

type binarySet struct {
	Server string
	CLI    string
	Node   string
}

var (
	resolveBinsOnce sync.Once
	resolvedBins    binarySet
	builtBinsDir    string
	resolveBinsErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtBinsDir != "" {
		_ = os.RemoveAll(builtBinsDir)
	}
	os.Exit(code)
}

// resolveBinaries returns paths to the compiled ello-server, ello, and
// ello-node binaries. When ELLO_BIN_DIR is set, all three binaries are loaded
// directly from that directory; otherwise they are compiled on demand once per
// test process with CGO_ENABLED=0.
func resolveBinaries(t *testing.T) binarySet {
	t.Helper()
	resolveBinsOnce.Do(func() {
		ext := binaryExt()
		if envDir := strings.TrimSpace(os.Getenv("ELLO_BIN_DIR")); envDir != "" {
			absDir, err := filepath.Abs(envDir)
			if err != nil {
				resolveBinsErr = fmt.Errorf("resolve ELLO_BIN_DIR %q: %w", envDir, err)
				return
			}
			candidate := binarySet{
				Server: filepath.Join(absDir, "ello-server"+ext),
				CLI:    filepath.Join(absDir, "ello"+ext),
				Node:   filepath.Join(absDir, "ello-node"+ext),
			}
			for name, path := range map[string]string{
				"ello-server": candidate.Server,
				"ello":        candidate.CLI,
				"ello-node":   candidate.Node,
			} {
				fi, statErr := os.Stat(path)
				if statErr != nil {
					resolveBinsErr = fmt.Errorf("ELLO_BIN_DIR missing %s binary at %s: %w", name, path, statErr)
					return
				}
				if fi.IsDir() {
					resolveBinsErr = fmt.Errorf("ELLO_BIN_DIR %s path %s is a directory", name, path)
					return
				}
			}
			resolvedBins = candidate
			return
		}

		tmpDir, err := os.MkdirTemp("", "ello-live-l1-bins-*")
		if err != nil {
			resolveBinsErr = fmt.Errorf("create temp bin dir: %w", err)
			return
		}
		builtBinsDir = tmpDir

		serverDir, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			resolveBinsErr = fmt.Errorf("resolve server module root: %w", err)
			return
		}
		cliDir := filepath.Join(filepath.Dir(serverDir), "cli")

		out := binarySet{
			Server: filepath.Join(tmpDir, "ello-server"+ext),
			CLI:    filepath.Join(tmpDir, "ello"+ext),
			Node:   filepath.Join(tmpDir, "ello-node"+ext),
		}
		buildTargets := []struct {
			dir string
			out string
			pkg string
		}{
			{dir: serverDir, out: out.Server, pkg: "./cmd/ello-server"},
			{dir: serverDir, out: out.Node, pkg: "./cmd/ello-node"},
			{dir: cliDir, out: out.CLI, pkg: "./cmd/ello"},
		}
		for _, target := range buildTargets {
			cmd := exec.Command("go", "build", "-trimpath", "-o", target.out, target.pkg)
			cmd.Dir = target.dir
			cmd.Env = withEnvOverrides(os.Environ(), map[string]string{"CGO_ENABLED": "0"})
			if output, bErr := cmd.CombinedOutput(); bErr != nil {
				resolveBinsErr = fmt.Errorf("go build %s in %s: %w\n%s", target.pkg, target.dir, bErr, string(output))
				return
			}
		}
		resolvedBins = out
	})
	if resolveBinsErr != nil {
		t.Fatalf("resolve L1 binaries: %v", resolveBinsErr)
	}
	return resolvedBins
}

func binaryExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type readyFilePayload struct {
	Event        string `json:"event"`
	Addr         string `json:"addr"`
	URL          string `json:"url"`
	APITokenPath string `json:"api_token_path"`
	DatabasePath string `json:"database_path"`
	Version      string `json:"version"`
}

type liveServerOpts struct {
	HomeDir   string
	ElloHome  string
	DisableRG bool
	ExtraEnv  map[string]string
}

type liveServer struct {
	Bins         binarySet
	HomeDir      string
	ElloHome     string
	BaseURL      string
	Addr         string
	APIToken     string
	APITokenPath string
	DatabasePath string
	Version      string
	PID          int

	cmd       *exec.Cmd
	stdoutBuf *lockedBuffer
	stderrBuf *lockedBuffer
	waitDone  chan struct{}
	stopOnce  sync.Once
}

// startLiveServer launches a real compiled ello-server binary inside an
// isolated temporary environment on 127.0.0.1:0, waits for ready.json
// handshake completion, and registers exact-PID teardown in t.Cleanup.
func startLiveServer(t *testing.T, opts liveServerOpts) *liveServer {
	t.Helper()
	bins := resolveBinaries(t)

	homeDir := opts.HomeDir
	if homeDir == "" {
		homeDir = t.TempDir()
	}
	elloHome := opts.ElloHome
	if elloHome == "" {
		elloHome = filepath.Join(homeDir, "ello-home")
	}
	if err := os.MkdirAll(elloHome, 0o700); err != nil {
		t.Fatalf("create isolated ELLO_HOME: %v", err)
	}

	readyDir := t.TempDir()
	readyFile := filepath.Join(readyDir, "ready.json")
	dbPath := filepath.Join(elloHome, "ello.db")

	ensureEmptyGitConfig(t, homeDir)
	envMap := isolatedEnvMap(homeDir, elloHome)
	if opts.DisableRG {
		envMap["PATH"] = buildPathWithoutRG(t)
	}
	for k, v := range opts.ExtraEnv {
		envMap[k] = v
	}

	args := []string{
		"--db", dbPath,
		"--data-dir", elloHome,
		"serve",
		"--addr", "127.0.0.1:0",
		"--ready-file", readyFile,
	}
	cmd := exec.Command(bins.Server, args...)
	cmd.Dir = elloHome
	cmd.Env = withEnvOverrides(minimalSystemEnv(os.Environ()), envMap)

	stdoutBuf := &lockedBuffer{}
	stderrBuf := &lockedBuffer{}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("start ello-server binary %s: %v", bins.Server, err)
	}

	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()

	srv := &liveServer{
		Bins:      bins,
		HomeDir:   homeDir,
		ElloHome:  elloHome,
		PID:       cmd.Process.Pid,
		cmd:       cmd,
		stdoutBuf: stdoutBuf,
		stderrBuf: stderrBuf,
		waitDone:  waitDone,
	}
	t.Cleanup(func() {
		srv.Stop(t)
	})

	ready, err := waitForReadyFile(readyFile, waitDone, serverReadyTimeout)
	if err != nil {
		srv.Stop(t)
		t.Fatalf("wait for ello-server ready.json (pid=%d): %v\nstdout:\n%s\nstderr:\n%s",
			srv.PID, err, stdoutBuf.String(), stderrBuf.String())
	}

	tokenBytes, err := os.ReadFile(ready.APITokenPath)
	if err != nil {
		srv.Stop(t)
		t.Fatalf("read api_token_path %s: %v", ready.APITokenPath, err)
	}
	token := strings.TrimSpace(string(tokenBytes))
	if token == "" {
		srv.Stop(t)
		t.Fatalf("api_token_path %s was empty", ready.APITokenPath)
	}

	srv.BaseURL = strings.TrimRight(ready.URL, "/")
	srv.Addr = ready.Addr
	srv.APIToken = token
	srv.APITokenPath = ready.APITokenPath
	srv.DatabasePath = ready.DatabasePath
	srv.Version = ready.Version
	return srv
}

// Stop gracefully terminates the exact ello-server PID, escalates to Kill only
// on timeout, and verifies the process is no longer alive.
func (s *liveServer) Stop(t *testing.T) {
	t.Helper()
	s.stopOnce.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			return
		}
		_ = terminateProcess(s.cmd.Process)
		select {
		case <-s.waitDone:
		case <-time.After(serverStopTimeout):
			_ = s.cmd.Process.Kill()
			select {
			case <-s.waitDone:
			case <-time.After(serverStopTimeout):
				t.Errorf("ello-server pid=%d did not exit after forced Kill", s.PID)
			}
		}
		if isProcessAlive(s.PID) {
			t.Errorf("ello-server pid=%d is still alive after Stop", s.PID)
		}
	})
}

func (s *liveServer) CombinedLogs() string {
	return s.stdoutBuf.String() + "\n" + s.stderrBuf.String()
}

type liveMockServer struct {
	*httptest.Server
	Done <-chan struct{}
}

// newLiveMockServer starts a local httptest.Server whose shutdown is registered
// via t.Cleanup rather than defer. Callers must invoke newLiveMockServer before
// startLiveServer so LIFO t.Cleanup stops the live ello-server child process
// first, then closes Done and force-closes any remaining client connections
// before httptest.Server.Close blocks.
func newLiveMockServer(
	t *testing.T,
	handler func(w http.ResponseWriter, r *http.Request, done <-chan struct{}),
) *liveMockServer {
	t.Helper()
	done := make(chan struct{})
	var closeOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r, done)
	}))
	t.Cleanup(func() {
		closeOnce.Do(func() { close(done) })
		srv.CloseClientConnections()
		srv.Close()
	})
	return &liveMockServer{
		Server: srv,
		Done:   done,
	}
}

func waitForReadyFile(readyPath string, waitDone <-chan struct{}, timeout time.Duration) (readyFilePayload, error) {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		if raw, err := os.ReadFile(readyPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			var payload readyFilePayload
			if jErr := json.Unmarshal(raw, &payload); jErr == nil && payload.Event == "server_listening" && payload.URL != "" {
				return payload, nil
			}
		}
		select {
		case <-waitDone:
			return readyFilePayload{}, errors.New("ello-server exited before publishing ready.json")
		case <-ticker.C:
			if time.Now().After(deadline) {
				return readyFilePayload{}, fmt.Errorf("timed out after %s waiting for %s", timeout, readyPath)
			}
		}
	}
}

// minimalSystemEnv filters the host environment down to a strict minimal OS
// allowlist (case-insensitive for Windows compatibility) so no host API keys,
// LLM provider endpoints, proxies, connectors, or developer credentials can
// ever leak into spawned ello-server, ello, ello-node, or git child processes.
func minimalSystemEnv(base []string) []string {
	allowedExact := map[string]struct{}{
		"PATH":                 {},
		"SYSTEMROOT":           {},
		"SYSTEMDRIVE":          {},
		"WINDIR":               {},
		"COMSPEC":              {},
		"PATHEXT":              {},
		"TEMP":                 {},
		"TMP":                  {},
		"TMPDIR":               {},
		"LANG":                 {},
		"TZ":                   {},
		"TERM":                 {},
		"USER":                 {},
		"USERNAME":             {},
		"LOGNAME":              {},
		"OS":                   {},
		"NUMBER_OF_PROCESSORS": {},
	}
	allowedPrefixes := []string{
		"LC_",
		"PROCESSOR_",
	}
	out := make([]string, 0, len(allowedExact)+4)
	for _, kv := range base {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			continue
		}
		upper := strings.ToUpper(key)
		if _, keep := allowedExact[upper]; keep {
			out = append(out, kv)
			continue
		}
		for _, prefix := range allowedPrefixes {
			if strings.HasPrefix(upper, prefix) {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}

func emptyGitConfigPath(homeDir string) string {
	return filepath.Join(homeDir, "empty.gitconfig")
}

func ensureEmptyGitConfig(t *testing.T, homeDir string) string {
	t.Helper()
	p := emptyGitConfigPath(homeDir)
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if wErr := os.WriteFile(p, nil, 0o600); wErr != nil {
			t.Fatalf("create empty gitconfig %s: %v", p, wErr)
		}
	}
	return p
}

func isolatedEnvMap(homeDir, elloHome string) map[string]string {
	return map[string]string{
		"HOME":                            homeDir,
		"USERPROFILE":                     homeDir,
		"ELLO_HOME":                       elloHome,
		"ELLO_DATA_DIR":                   elloHome,
		"XDG_CONFIG_HOME":                 filepath.Join(homeDir, ".config"),
		"XDG_DATA_HOME":                   filepath.Join(homeDir, ".local", "share"),
		"XDG_CACHE_HOME":                  filepath.Join(homeDir, ".cache"),
		"APPDATA":                         filepath.Join(homeDir, "AppData", "Roaming"),
		"LOCALAPPDATA":                    filepath.Join(homeDir, "AppData", "Local"),
		"GIT_CONFIG_NOSYSTEM":             "1",
		"GIT_CONFIG_GLOBAL":               emptyGitConfigPath(homeDir),
		"ELLO_DISABLE_LIVE_HARNESS_PROBE": "1",
	}
}

func withEnvOverrides(base []string, overrides map[string]string) []string {
	norm := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	replaced := make(map[string]struct{}, len(overrides))
	for k := range overrides {
		replaced[norm(k)] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, drop := replaced[norm(k)]; drop {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

// buildPathWithoutRG constructs a PATH that omits every directory containing
// ripgrep (`rg` / `rg.exe`) while preserving `git` so workspace search
// deterministically exercises the pure-Go fallback engine ("go").
func buildPathWithoutRG(t *testing.T) string {
	t.Helper()
	rgName := "rg" + binaryExt()
	gitName := "git" + binaryExt()

	origGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("locate git binary on host PATH: %v", err)
	}

	rawPath := os.Getenv("PATH")
	kept := make([]string, 0, 16)
	hasGit := false
	for _, dir := range filepath.SplitList(rawPath) {
		if dir == "" {
			continue
		}
		if fi, sErr := os.Stat(filepath.Join(dir, rgName)); sErr == nil && !fi.IsDir() {
			continue
		}
		kept = append(kept, dir)
		if !hasGit {
			if fi, sErr := os.Stat(filepath.Join(dir, gitName)); sErr == nil && !fi.IsDir() {
				hasGit = true
			}
		}
	}

	if !hasGit {
		// Host git lived in the same directory as rg; expose only git via a
		// dedicated temporary directory so rg stays absent from PATH.
		gitShimDir := t.TempDir()
		if runtime.GOOS == "windows" {
			shimPath := filepath.Join(gitShimDir, "git.cmd")
			script := fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", origGit)
			if wErr := os.WriteFile(shimPath, []byte(script), 0o600); wErr != nil {
				t.Fatalf("write git.cmd shim: %v", wErr)
			}
		} else {
			if sErr := os.Symlink(origGit, filepath.Join(gitShimDir, "git")); sErr != nil {
				t.Fatalf("symlink git binary: %v", sErr)
			}
		}
		kept = append([]string{gitShimDir}, kept...)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func doJSONRequest(
	ctx context.Context,
	t *testing.T,
	method, url, token string,
	body any,
) (*http.Response, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body for %s %s: %v", method, url, err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("execute %s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response %s %s: %v", method, url, err)
	}
	return resp, respBytes
}

func runBinaryCmd(
	ctx context.Context,
	t *testing.T,
	binPath, workDir string,
	envOverrides map[string]string,
	args ...string,
) (string, string, error) {
	t.Helper()
	runCtx, cancel := context.WithTimeout(ctx, cliExecTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binPath, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = withEnvOverrides(minimalSystemEnv(os.Environ()), envOverrides)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func assertNoSecretLeak(t *testing.T, label, content, secret string) {
	t.Helper()
	if secret != "" && strings.Contains(content, secret) {
		t.Fatalf("secret leaked in %s", label)
	}
}

type sseEvent struct {
	Comment string
	ID      string
	Event   string
	Data    string
}

type sseStream struct {
	resp   *http.Response
	cancel context.CancelFunc
	events chan sseEvent
	errs   chan error
}

func openSSEStream(ctx context.Context, t *testing.T, url, bearerToken string) (*sseStream, int, []byte) {
	t.Helper()
	streamCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, url, nil)
	if err != nil {
		cancel()
		t.Fatalf("build SSE request %s: %v", url, err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("dial SSE %s: %v", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		return nil, resp.StatusCode, raw
	}

	stream := &sseStream{
		resp:   resp,
		cancel: cancel,
		events: make(chan sseEvent, 32),
		errs:   make(chan error, 1),
	}
	go stream.readLoop()
	return stream, resp.StatusCode, nil
}

func (s *sseStream) readLoop() {
	reader := bufio.NewReader(s.resp.Body)
	var cur sseEvent
	var dataLines []string
	flush := func() {
		if cur.ID == "" && cur.Event == "" && len(dataLines) == 0 {
			return
		}
		cur.Data = strings.Join(dataLines, "\n")
		s.events <- cur
		cur = sseEvent{}
		dataLines = nil
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			flush()
			s.errs <- err
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			flush()
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			s.events <- sseEvent{Comment: strings.TrimSpace(strings.TrimPrefix(trimmed, ":"))}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "id:"):
			cur.ID = strings.TrimSpace(strings.TrimPrefix(trimmed, "id:"))
		case strings.HasPrefix(trimmed, "event:"):
			cur.Event = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		case strings.HasPrefix(trimmed, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
	}
}

func (s *sseStream) Next(timeout time.Duration) (sseEvent, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ev := <-s.events:
		return ev, nil
	case err := <-s.errs:
		return sseEvent{}, err
	case <-timer.C:
		return sseEvent{}, fmt.Errorf("timed out after %s waiting for SSE frame", timeout)
	}
}

func (s *sseStream) Close() {
	if s == nil {
		return
	}
	s.cancel()
	if s.resp != nil && s.resp.Body != nil {
		_ = s.resp.Body.Close()
	}
}

// mockOpenAIMessage mirrors the subset of OpenAI chat completion messages
// inspected by L1 scripted mock LLM servers.
type mockOpenAIMessage struct {
	Role       string `json:"role"`
	ToolCallID string `json:"tool_call_id"`
	Content    any    `json:"content"`
}

// mockOpenAIRequest holds the decoded messages and first/latest user prompts
// from an incoming mock OpenAI chat completion request.
type mockOpenAIRequest struct {
	Messages   []mockOpenAIMessage
	FirstUser  string
	LatestUser string
}

// parseMockOpenAIRequest decodes a chat completion request body and extracts
// the first and latest user message texts.
func parseMockOpenAIRequest(r *http.Request) mockOpenAIRequest {
	body, _ := io.ReadAll(r.Body)
	var payload struct {
		Messages []mockOpenAIMessage `json:"messages"`
	}
	_ = json.Unmarshal(body, &payload)
	req := mockOpenAIRequest{Messages: payload.Messages}
	for _, m := range payload.Messages {
		if m.Role == "user" {
			if s, ok := m.Content.(string); ok {
				if req.FirstUser == "" {
					req.FirstUser = s
				}
				req.LatestUser = s
			}
		}
	}
	return req
}

// ToolOutput returns the serialized tool message content matching callID.
func (r mockOpenAIRequest) ToolOutput(callID string) string {
	for _, m := range r.Messages {
		if m.Role != "tool" || m.ToolCallID != callID {
			continue
		}
		if s, ok := m.Content.(string); ok {
			return s
		}
		if raw, err := json.Marshal(m.Content); err == nil {
			return string(raw)
		}
	}
	return ""
}

// writeMockOpenAISSE writes a single OpenAI chat-completion SSE chunk followed
// by the terminal [DONE] marker and flushes immediately.
func writeMockOpenAISSE(w http.ResponseWriter, chunk []byte) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	if flusher != nil {
		flusher.Flush()
	}
}

// mockBashToolCallSSE encodes an OpenAI streaming chunk invoking the bash tool.
func mockBashToolCallSSE(modelID, id, callID, cmd string, timeoutSec int) []byte {
	argsMap := map[string]any{"command": cmd}
	if timeoutSec > 0 {
		argsMap["timeout"] = timeoutSec
	}
	args, _ := json.Marshal(argsMap)
	b, _ := json.Marshal(map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": 1,
		"model":   modelID,
		"choices": []map[string]any{{
			"index": 0,
			"delta": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"index": 0,
					"id":    callID,
					"type":  "function",
					"function": map[string]any{
						"name":      "bash",
						"arguments": string(args),
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
	})
	return b
}

// mockStopSSE encodes a terminal OpenAI streaming assistant text chunk.
func mockStopSSE(modelID, id, text string) []byte {
	b, _ := json.Marshal(map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": 1,
		"model":   modelID,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{"role": "assistant", "content": text},
			"finish_reason": "stop",
		}},
	})
	return b
}

// decodeFirstJSONObject decodes the first JSON object found in raw into dst.
func decodeFirstJSONObject(raw string, dst any) {
	if idx := strings.Index(raw, "{"); idx >= 0 {
		_ = json.NewDecoder(strings.NewReader(raw[idx:])).Decode(dst)
	}
}
