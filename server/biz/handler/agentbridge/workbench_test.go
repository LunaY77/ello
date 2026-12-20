package agentbridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/pack"
	agentbridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/workspacert/terminal"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
)

type stubManagedBrowserOpener struct {
	mu      sync.Mutex
	calls   int
	byScope map[string]string
}

func (s *stubManagedBrowserOpener) OpenOrReuseTab(_ context.Context, in workbench.ManagedBrowserOpenInput) (workbench.ManagedBrowserOpenResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.byScope == nil {
		s.byScope = make(map[string]string)
	}
	key := in.SessionID + "::" + in.URL
	if in.ReuseOrigin {
		if existing, ok := s.byScope[key]; ok {
			return workbench.ManagedBrowserOpenResult{
				BrowserTabID: existing,
				URL:          in.URL,
				Reused:       true,
			}, nil
		}
	}
	tabID := fmt.Sprintf("btab_stub_%d", s.calls)
	s.byScope[key] = tabID
	return workbench.ManagedBrowserOpenResult{
		BrowserTabID: tabID,
		URL:          in.URL,
		Reused:       false,
	}, nil
}

func TestWorkbenchTerminalReadWaitKillAndStageRoutes(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	db, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "wb_handler.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := db.NowISO()
	const (
		botID  = "bot_wb_h1"
		sessID = "sess_wb_h1"
		runID  = "run_wb_h1"
	)
	if err := db.WriterDB.Create(&model.Bot{
		ID: botID, Name: "WBHandlerBot", NameKey: "wbhandlerbot", DefaultHarnessID: "native",
		Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := db.WriterDB.Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native", Title: "Home",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}

	terms := terminal.NewService(terminal.ServiceConfig{DB: db})
	t.Cleanup(func() { _ = terms.Close() })
	opener := &stubManagedBrowserOpener{}
	wbSvc := workbench.NewService(workbench.ServiceConfig{
		DB:            db,
		ElloHome:      tmp,
		Terminals:     terms,
		BrowserOpener: opener,
	})

	h := bridgehandler.NewHandler(nil, nil, nil, nil, nil, bridgehandler.WithWorkbench(wbSvc))
	srv := server.New(server.WithCustomBinder(pack.NewStrictBinder()))
	verifier := &staticRunTokenVerifier{
		scope: &workitem.InternalCallerScope{RunID: runID, SessionID: sessID, BotID: botID},
	}
	agentbridgerouter.RegisterProtected(srv, h, agentbridgerouter.MiddlewareConfig{RunTokens: verifier})

	doReq := func(method, path string, body any) *ut.ResponseRecorder {
		var bodyOpt *ut.Body
		if body != nil {
			raw, _ := json.Marshal(body)
			bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
		}
		return ut.PerformRequest(srv.Engine, method, path, bodyOpt,
			ut.Header{Key: "Content-Type", Value: "application/json"},
			ut.Header{Key: "Authorization", Value: "Bearer valid-tok"},
		)
	}

	// 1. terminal/run with wait_exit=true returns exited=true, exit_code=0, tail_output.
	oneShotCmd := "printf 'L1\\nL2\\nL3\\n'"
	if runtime.GOOS == "windows" {
		oneShotCmd = "Write-Output 'L1'; Write-Output 'L2'; Write-Output 'L3'"
	}
	rec := doReq(http.MethodPost, "/internal/v1/workbench/terminal/run", map[string]any{
		"cmd":        oneShotCmd,
		"name":       "oneshot",
		"wait_exit":  true,
		"tail_lines": 10,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal/run wait_exit = %d %s", rec.Code, rec.Body.String())
	}
	var runResp struct {
		OK            bool   `json:"ok"`
		TerminalID    string `json:"terminal_id"`
		Exited        bool   `json:"exited"`
		ExitCode      *int   `json:"exit_code"`
		TailOutput    string `json:"tail_output"`
		LeaseReleased bool   `json:"lease_released"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("decode runResp: %v (%s)", err, rec.Body.String())
	}
	if !runResp.OK || !runResp.Exited || runResp.ExitCode == nil || *runResp.ExitCode != 0 || !strings.Contains(runResp.TailOutput, "L3") {
		t.Fatalf("unexpected wait_exit runResp: %+v", runResp)
	}

	// 2. terminal/read with lines=2 clips tail and reports truncated=true.
	rec = doReq(http.MethodGet, "/internal/v1/workbench/terminal/read?terminal_id="+runResp.TerminalID+"&lines=2", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal/read = %d %s", rec.Code, rec.Body.String())
	}
	var readResp struct {
		OK         bool   `json:"ok"`
		TerminalID string `json:"terminal_id"`
		Alive      bool   `json:"alive"`
		ExitCode   *int   `json:"exit_code"`
		Output     string `json:"output"`
		Truncated  bool   `json:"truncated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &readResp); err != nil {
		t.Fatalf("decode readResp: %v (%s)", err, rec.Body.String())
	}
	if !readResp.OK || readResp.Alive || readResp.ExitCode == nil || *readResp.ExitCode != 0 || !readResp.Truncated || !strings.Contains(readResp.Output, "L3") {
		t.Fatalf("unexpected readResp: %+v", readResp)
	}

	// 3. Long-running terminal -> terminal/wait (pattern) -> terminal/kill (releases lease).
	longCmd := "echo READY_362 && sleep 30"
	if runtime.GOOS == "windows" {
		longCmd = "Write-Output 'READY_362'; Start-Sleep -Seconds 30"
	}
	rec = doReq(http.MethodPost, "/internal/v1/workbench/terminal/run", map[string]any{
		"cmd":   longCmd,
		"name":  "svc-long",
		"lease": "session",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal/run long = %d %s", rec.Code, rec.Body.String())
	}
	var longRun struct {
		TerminalID string `json:"terminal_id"`
		LeaseID    string `json:"lease_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &longRun); err != nil || longRun.TerminalID == "" {
		t.Fatalf("decode longRun: %v (%s)", err, rec.Body.String())
	}

	rec = doReq(http.MethodPost, "/internal/v1/workbench/terminal/wait", map[string]any{
		"terminal_id":  longRun.TerminalID,
		"wait_pattern": "READY_362",
		"timeout_sec":  10,
		"tail_lines":   20,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal/wait = %d %s", rec.Code, rec.Body.String())
	}
	var waitResp struct {
		OK      bool   `json:"ok"`
		Matched bool   `json:"matched"`
		Alive   bool   `json:"alive"`
		Output  string `json:"output"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &waitResp); err != nil {
		t.Fatalf("decode waitResp: %v (%s)", err, rec.Body.String())
	}
	if !waitResp.OK || !waitResp.Matched || !waitResp.Alive || !strings.Contains(waitResp.Output, "READY_362") {
		t.Fatalf("unexpected waitResp: %+v", waitResp)
	}

	rec = doReq(http.MethodPost, "/internal/v1/workbench/terminal/kill", map[string]any{
		"terminal_id": longRun.TerminalID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("terminal/kill = %d %s", rec.Code, rec.Body.String())
	}
	var killResp struct {
		OK               bool     `json:"ok"`
		Killed           bool     `json:"killed"`
		LeaseReleased    bool     `json:"lease_released"`
		ReleasedLeaseIDs []string `json:"released_lease_ids"`
		ReleasedPorts    []int    `json:"released_ports"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &killResp); err != nil {
		t.Fatalf("decode killResp: %v (%s)", err, rec.Body.String())
	}
	if !killResp.OK || !killResp.Killed || !killResp.LeaseReleased || len(killResp.ReleasedLeaseIDs) != 1 || killResp.ReleasedLeaseIDs[0] != longRun.LeaseID {
		t.Fatalf("unexpected killResp: %+v", killResp)
	}

	// 4. stage with no_open=true skips browser opener; normal stage returns browser_tab_id + reused=false then reused=true.
	rec = doReq(http.MethodPost, "/internal/v1/workbench/stage", map[string]any{
		"cmd":     longCmd,
		"name":    "stage-no-open",
		"url":     "http://127.0.0.1:18123",
		"no_open": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("stage no_open = %d %s", rec.Code, rec.Body.String())
	}
	var stageNoOpen struct {
		OK           bool    `json:"ok"`
		NoOpen       bool    `json:"no_open"`
		BrowserTabID *string `json:"browser_tab_id"`
		LeaseID      string  `json:"lease_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stageNoOpen); err != nil {
		t.Fatalf("decode stageNoOpen: %v (%s)", err, rec.Body.String())
	}
	if !stageNoOpen.OK || !stageNoOpen.NoOpen || stageNoOpen.BrowserTabID != nil || opener.calls != 0 {
		t.Fatalf("stage no_open unexpectedly opened browser: resp=%+v calls=%d", stageNoOpen, opener.calls)
	}
	_ = doReq(http.MethodPost, "/internal/v1/workbench/cleanup", map[string]any{"lease_id": stageNoOpen.LeaseID})

	rec = doReq(http.MethodPost, "/internal/v1/workbench/stage", map[string]any{
		"cmd":  longCmd,
		"name": "stage-open",
		"url":  "http://127.0.0.1:18123",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("stage open 1 = %d %s", rec.Code, rec.Body.String())
	}
	var stage1 struct {
		BrowserTabID *string `json:"browser_tab_id"`
		Reused       bool    `json:"reused"`
		LeaseID      string  `json:"lease_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stage1); err != nil {
		t.Fatalf("decode stage1: %v (%s)", err, rec.Body.String())
	}
	if stage1.BrowserTabID == nil || *stage1.BrowserTabID != "btab_stub_1" || stage1.Reused {
		t.Fatalf("unexpected stage1: %+v", stage1)
	}

	rec = doReq(http.MethodPost, "/internal/v1/workbench/browser/open", map[string]any{
		"url": "http://127.0.0.1:18123",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("browser/open reuse = %d %s", rec.Code, rec.Body.String())
	}
	var open2 struct {
		BrowserTabID *string `json:"browser_tab_id"`
		Reused       bool    `json:"reused"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &open2); err != nil {
		t.Fatalf("decode open2: %v (%s)", err, rec.Body.String())
	}
	if open2.BrowserTabID == nil || *open2.BrowserTabID != "btab_stub_1" || !open2.Reused {
		t.Fatalf("expected reused btab_stub_1 on second open, got %+v", open2)
	}
	_ = doReq(http.MethodPost, "/internal/v1/workbench/cleanup", map[string]any{"all_owned": true})
}

type staticRunTokenVerifier struct {
	scope *workitem.InternalCallerScope
}

func (v *staticRunTokenVerifier) VerifyRunToken(_ context.Context, _ string) (*workitem.InternalCallerScope, error) {
	return v.scope, nil
}
