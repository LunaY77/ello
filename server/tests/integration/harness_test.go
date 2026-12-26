package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/app"
)

type inProcessServerOpts struct {
	DataDir        string
	DBPath         string
	HomeDir        string
	Addr           string
	MaxBodyBytes   int64
	SSEHeartbeatMS int
	AllowPublic    bool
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

type inProcessServer struct {
	App       *app.App
	BaseURL   string
	Addr      string
	APIToken  string
	TokenPath string
	DataDir   string
	DBPath    string
	stderrBuf *lockedBuffer
	cancel    context.CancelFunc
	serveDone chan error
	stopOnce  sync.Once
}

func (s *inProcessServer) Stop(t *testing.T) {
	t.Helper()
	s.stopOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		if s.serveDone != nil {
			select {
			case err := <-s.serveDone:
				if err != nil {
					t.Errorf("in-process ello-server Serve error: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Errorf("in-process ello-server did not stop within 5s")
			}
		}
		if s.App != nil {
			_ = s.App.Shutdown(context.Background())
		}
	})
}

// startInProcessServer boots a real SQLite-backed Hertz app.App directly in
// process on 127.0.0.1:0 (or opts.Addr) with zero `go build` subprocess
// cold-starts; black-box compiled-binary tests live under server/tests/live.
func startInProcessServer(t *testing.T, opts inProcessServerOpts) *inProcessServer {
	t.Helper()
	t.Setenv("ELLO_DISABLE_LIVE_HARNESS_PROBE", "1")
	homeDir := opts.HomeDir
	if homeDir == "" {
		homeDir = t.TempDir()
	}
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	installOfflineGHStub(t, homeDir)

	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = t.TempDir()
	}
	dbPath := opts.DBPath
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "ello.db")
	}

	cfg := app.DefaultConfig()
	cfg.Server.Addr = opts.Addr
	if cfg.Server.Addr == "" {
		cfg.Server.Addr = "127.0.0.1:0"
	}
	cfg.Database.Path = dbPath
	if opts.SSEHeartbeatMS > 0 {
		cfg.Server.SSEHeartbeatIntervalMS = opts.SSEHeartbeatMS
	} else {
		cfg.Server.SSEHeartbeatIntervalMS = 50
	}
	if opts.MaxBodyBytes > 0 {
		cfg.Server.MaxBodyBytes = opts.MaxBodyBytes
	}

	stderrBuf := &lockedBuffer{}
	readyBuf := &lockedBuffer{}
	rt, err := app.New(context.Background(), app.Options{
		Config:      cfg,
		DataDir:     dataDir,
		AllowPublic: opts.AllowPublic,
		ReadyWriter: readyBuf,
		ErrorWriter: stderrBuf,
	})
	if err != nil {
		t.Fatalf("app.New: %v (stderr=%s)", err, stderrBuf.String())
	}

	runCtx, cancel := context.WithCancel(context.Background())
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- rt.Serve(runCtx)
	}()

	// Wait for Serve's ready event instead of spinning HTTP dials.
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if strings.Contains(readyBuf.String(), `"server_listening"`) {
			ready = true
			break
		}
		select {
		case sErr := <-serveDone:
			t.Fatalf("in-process ello-server exited before ready: %v (stderr=%s)", sErr, stderrBuf.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
	if !ready {
		cancel()
		sErr := <-serveDone
		_ = rt.Shutdown(context.Background())
		t.Fatalf("timed out waiting for in-process ello-server ready (serveErr=%v stderr=%s)", sErr, stderrBuf.String())
	}

	srv := &inProcessServer{
		App:       rt,
		BaseURL:   rt.BaseURL,
		Addr:      rt.Addr,
		APIToken:  rt.APIToken,
		TokenPath: rt.TokenPath,
		DataDir:   dataDir,
		DBPath:    dbPath,
		stderrBuf: stderrBuf,
		cancel:    cancel,
		serveDone: serveDone,
	}
	t.Cleanup(func() {
		srv.Stop(t)
	})
	return srv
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
