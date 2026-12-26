package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

var (
	buildServerOnce sync.Once
	builtServerDir  string
	builtServerPath string
	builtServerErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtServerDir != "" {
		_ = os.RemoveAll(builtServerDir)
	}
	os.Exit(code)
}

func buildElloServerBinary(t *testing.T) string {
	t.Helper()
	buildServerOnce.Do(func() {
		binName := "ello-server"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		if envDir := strings.TrimSpace(os.Getenv("ELLO_BIN_DIR")); envDir != "" {
			absDir, err := filepath.Abs(envDir)
			if err != nil {
				builtServerErr = fmt.Errorf("resolve ELLO_BIN_DIR %q: %w", envDir, err)
				return
			}
			candidate := filepath.Join(absDir, binName)
			fi, statErr := os.Stat(candidate)
			if statErr != nil {
				builtServerErr = fmt.Errorf("ELLO_BIN_DIR missing %s at %s: %w", binName, candidate, statErr)
				return
			}
			if fi.IsDir() {
				builtServerErr = fmt.Errorf("ELLO_BIN_DIR %s path %s is a directory", binName, candidate)
				return
			}
			builtServerPath = candidate
			return
		}

		tmpDir, err := os.MkdirTemp("", "ello-server-integration-bin-*")
		if err != nil {
			builtServerErr = err
			return
		}
		builtServerDir = tmpDir
		outPath := filepath.Join(tmpDir, binName)
		serverModuleRoot, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			builtServerErr = err
			return
		}
		cmd := exec.Command("go", "build", "-trimpath", "-o", outPath, "./cmd/ello-server")
		cmd.Dir = serverModuleRoot
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		output, err := cmd.CombinedOutput()
		if err != nil {
			builtServerErr = fmt.Errorf("go build ./cmd/ello-server: %w\n%s", err, string(output))
			return
		}
		builtServerPath = outPath
	})
	if builtServerErr != nil {
		t.Fatalf("build ello-server binary: %v", builtServerErr)
	}
	return builtServerPath
}

type liveServerOpts struct {
	DataDir        string
	DBPath         string
	HomeDir        string
	MaxBodyBytes   int64
	SSEHeartbeatMS int
	ExtraArgs      []string
	ExtraEnv       map[string]string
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

type liveServer struct {
	BaseURL      string
	Addr         string
	InternalURL  string
	InternalAddr string
	APIToken     string
	TokenPath    string
	DataDir      string
	DBPath       string
	cmd          *exec.Cmd
	stderrBuf    *lockedBuffer
	waitDone     chan struct{}
	stopOnce     sync.Once
}

func (s *liveServer) Stop(t *testing.T) {
	t.Helper()
	s.stopOnce.Do(func() {
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		if s.waitDone != nil {
			select {
			case <-s.waitDone:
			case <-time.After(5 * time.Second):
				t.Logf("warning: ello-server process did not exit within 5s")
			}
		}
	})
}

func replaceEnvVars(base []string, overrides map[string]string) []string {
	upperOverrides := make(map[string]struct{}, len(overrides))
	for k := range overrides {
		upperOverrides[strings.ToUpper(k)] = struct{}{}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, drop := upperOverrides[strings.ToUpper(k)]; drop {
				continue
			}
		}
		out = append(out, entry)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func startRealElloServer(t *testing.T, opts liveServerOpts) *liveServer {
	t.Helper()
	binPath := buildElloServerBinary(t)

	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = t.TempDir()
	}
	dbPath := opts.DBPath
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "ello.db")
	}
	heartbeatMS := opts.SSEHeartbeatMS
	if heartbeatMS <= 0 {
		heartbeatMS = 50
	}

	args := []string{
		"--db", dbPath,
		"--data-dir", dataDir,
		"serve",
		"--addr", "127.0.0.1:0",
		"--sse-heartbeat-ms", fmt.Sprintf("%d", heartbeatMS),
	}
	if opts.MaxBodyBytes > 0 {
		args = append(args, "--max-body-bytes", fmt.Sprintf("%d", opts.MaxBodyBytes))
	}
	args = append(args, opts.ExtraArgs...)

	cmd := exec.Command(binPath, args...)
	envOverrides := map[string]string{
		"ELLO_DISABLE_LIVE_HARNESS_PROBE": "1",
	}
	if opts.HomeDir != "" {
		envOverrides["HOME"] = opts.HomeDir
		envOverrides["USERPROFILE"] = opts.HomeDir
	}
	for k, v := range opts.ExtraEnv {
		envOverrides[k] = v
	}
	cmd.Env = replaceEnvVars(os.Environ(), envOverrides)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	stderrBuf := &lockedBuffer{}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("start ello-server: %v", err)
	}

	stdoutDone := make(chan struct{})
	waitDone := make(chan struct{})
	readyCh := make(chan struct {
		ev  readyPayload
		err error
	}, 1)

	go func() {
		defer close(stdoutDone)
		sc := bufio.NewScanner(stdoutPipe)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var ev readyPayload
			if jErr := json.Unmarshal([]byte(line), &ev); jErr == nil && ev.Event == "server_listening" {
				readyCh <- struct {
					ev  readyPayload
					err error
				}{ev: ev}
				// Drain remaining stdout until EOF so child process never blocks
				// on pipe writes and stdoutPipe reads finish before cmd.Wait().
				_, _ = io.Copy(io.Discard, stdoutPipe)
				return
			}
		}
		readyCh <- struct {
			ev  readyPayload
			err error
		}{err: fmt.Errorf("ello-server exited before emitting server_listening (stderr=%s)", stderrBuf.String())}
	}()

	// Respect os/exec.Cmd.StdoutPipe contract: never invoke cmd.Wait until all
	// reads from stdoutPipe have completed.
	go func() {
		<-stdoutDone
		_ = cmd.Wait()
		close(waitDone)
	}()

	var ready readyPayload
	select {
	case res := <-readyCh:
		if res.err != nil {
			_ = cmd.Process.Kill()
			<-waitDone
			t.Fatalf("wait ello-server ready: %v", res.err)
		}
		ready = res.ev
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("timed out waiting for ello-server ready (stderr=%s)", stderrBuf.String())
	}

	tokenRaw, err := os.ReadFile(ready.APITokenPath)
	if err != nil {
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("read generated api.token %q: %v", ready.APITokenPath, err)
	}

	srv := &liveServer{
		BaseURL:      ready.URL,
		Addr:         ready.Addr,
		InternalURL:  ready.InternalURL,
		InternalAddr: ready.InternalAddr,
		APIToken:     strings.TrimSpace(string(tokenRaw)),
		TokenPath:    ready.APITokenPath,
		DataDir:      dataDir,
		DBPath:       dbPath,
		cmd:          cmd,
		stderrBuf:    stderrBuf,
		waitDone:     waitDone,
	}
	t.Cleanup(func() {
		srv.Stop(t)
	})
	return srv
}

type readyPayload struct {
	Event        string `json:"event"`
	Addr         string `json:"addr"`
	URL          string `json:"url"`
	InternalAddr string `json:"internal_addr"`
	InternalURL  string `json:"internal_url"`
	APITokenPath string `json:"api_token_path"`
	DatabasePath string `json:"database_path"`
	Version      string `json:"version"`
}

func runElloServerCLI(t *testing.T, args ...string) (stdout string, stderr string, err error) {
	t.Helper()
	binPath := buildElloServerBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func doHTTPJSON(t *testing.T, method, rawURL, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			bodyReader = bytes.NewReader(v)
		case string:
			bodyReader = strings.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(context.Background(), method, rawURL, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, rawURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, rawResp
}

type sseFrame struct {
	id    string
	event string
	data  string
}

func readSSEFrame(t *testing.T, br *bufio.Reader, timeout time.Duration) sseFrame {
	t.Helper()
	type res struct {
		frame sseFrame
		err   error
	}
	ch := make(chan res, 1)
	go func() {
		var f sseFrame
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				ch <- res{err: err}
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if f.event != "" || f.data != "" || f.id != "" {
					ch <- res{frame: f}
					return
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "id:") {
				f.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			} else if strings.HasPrefix(line, "event:") {
				f.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				f.data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("readSSEFrame: %v", r.err)
		}
		return r.frame
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for SSE frame", timeout)
		return sseFrame{}
	}
}

func dialAuthenticatedWS(t *testing.T, addr, path, bearerToken string) *websocket.Conn {
	t.Helper()
	hdr := http.Header{}
	if bearerToken != "" {
		hdr.Set("Authorization", "Bearer "+bearerToken)
	}
	conn, resp, err := websocket.DefaultDialer.Dial("ws://"+addr+path, hdr)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial ws://%s%s: %v", addr, path, err)
	}
	return conn
}
