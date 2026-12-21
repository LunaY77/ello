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
		CommandOK     *bool  `json:"command_ok"`
		TailOutput    string `json:"tail_output"`
		LeaseReleased bool   `json:"lease_released"`
		AckStatus     string `json:"ack_status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("decode runResp: %v (%s)", err, rec.Body.String())
	}
	if !runResp.OK || !runResp.Exited || runResp.ExitCode == nil || *runResp.ExitCode != 0 ||
		runResp.CommandOK == nil || !*runResp.CommandOK ||
		runResp.AckStatus != "headless_ready" ||
		!strings.Contains(runResp.TailOutput, "L3") {
		t.Fatalf("unexpected wait_exit runResp: %+v", runResp)
	}

	// 1b. Non-zero wait_exit returns ok=true, exit_code!=0, command_ok=false.
	failCmd := "printf 'FAIL_LINE\\n'; exit 7"
	if runtime.GOOS == "windows" {
		failCmd = "Write-Output 'FAIL_LINE'; exit 7"
	}
	recFail := doReq(http.MethodPost, "/internal/v1/workbench/terminal/run", map[string]any{
		"cmd":        failCmd,
		"name":       "oneshot-fail",
		"wait_exit":  true,
		"tail_lines": 10,
	})
	if recFail.Code != http.StatusOK {
		t.Fatalf("terminal/run non-zero wait_exit = %d %s", recFail.Code, recFail.Body.String())
	}
	var failResp struct {
		OK        bool   `json:"ok"`
		Exited    bool   `json:"exited"`
		ExitCode  *int   `json:"exit_code"`
		CommandOK *bool  `json:"command_ok"`
		AckStatus string `json:"ack_status"`
	}
	if err := json.Unmarshal(recFail.Body.Bytes(), &failResp); err != nil {
		t.Fatalf("decode failResp: %v (%s)", err, recFail.Body.String())
	}
	if !failResp.OK || !failResp.Exited || failResp.ExitCode == nil || *failResp.ExitCode == 0 ||
		failResp.CommandOK == nil || *failResp.CommandOK || failResp.AckStatus != "headless_ready" {
		t.Fatalf("expected command_ok=false and headless_ready on non-zero exit, got %+v (body=%s)", failResp, recFail.Body.String())
	}

	// 1c. GET /internal/v1/workbench/list hides exited terminals by default, shows them with ?include_exited=true,
	//     and POST /internal/v1/workbench/cleanup prunes exited terminal records.
	recListDefault := doReq(http.MethodGet, "/internal/v1/workbench/list", nil)
	if recListDefault.Code != http.StatusOK {
		t.Fatalf("workbench/list default = %d %s", recListDefault.Code, recListDefault.Body.String())
	}
	var listDefault struct {
		OK                bool  `json:"ok"`
		Terminals         []any `json:"terminals"`
		ExitedHiddenCount int   `json:"exited_hidden_count"`
	}
	if err := json.Unmarshal(recListDefault.Body.Bytes(), &listDefault); err != nil {
		t.Fatalf("decode listDefault: %v (%s)", err, recListDefault.Body.String())
	}
	if !listDefault.OK || len(listDefault.Terminals) != 0 || listDefault.ExitedHiddenCount < 2 {
		t.Fatalf("expected default list to hide >=2 exited terminals, got %+v", listDefault)
	}

	recListAll := doReq(http.MethodGet, "/internal/v1/workbench/list?include_exited=true", nil)
	if recListAll.Code != http.StatusOK {
		t.Fatalf("workbench/list?include_exited=true = %d %s", recListAll.Code, recListAll.Body.String())
	}
	var listAll struct {
		OK                bool  `json:"ok"`
		Terminals         []any `json:"terminals"`
		ExitedHiddenCount int   `json:"exited_hidden_count"`
	}
	if err := json.Unmarshal(recListAll.Body.Bytes(), &listAll); err != nil {
		t.Fatalf("decode listAll: %v (%s)", err, recListAll.Body.String())
	}
	if !listAll.OK || len(listAll.Terminals) < 2 || listAll.ExitedHiddenCount != 0 {
		t.Fatalf("expected include_exited=true to reveal >=2 exited terminals, got %+v", listAll)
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
	recClean1 := doReq(http.MethodPost, "/internal/v1/workbench/cleanup", map[string]any{"lease_id": stageNoOpen.LeaseID})
	if recClean1.Code != http.StatusOK {
		t.Fatalf("cleanup stageNoOpen = %d %s", recClean1.Code, recClean1.Body.String())
	}
	var cleanResp1 struct {
		OK     bool `json:"ok"`
		Report struct {
			PrunedExitedTerminals int `json:"pruned_exited_terminals"`
		} `json:"report"`
	}
	if err := json.Unmarshal(recClean1.Body.Bytes(), &cleanResp1); err != nil || !cleanResp1.OK || cleanResp1.Report.PrunedExitedTerminals < 3 {
		t.Fatalf("expected first cleanup to prune >=3 exited terminals, got %+v (body=%s)", cleanResp1, recClean1.Body.String())
	}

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
	recClean := doReq(http.MethodPost, "/internal/v1/workbench/cleanup", map[string]any{"all_owned": true})
	if recClean.Code != http.StatusOK {
		t.Fatalf("final cleanup = %d %s", recClean.Code, recClean.Body.String())
	}
	var cleanResp struct {
		OK     bool `json:"ok"`
		Report struct {
			PrunedExitedTerminals int `json:"pruned_exited_terminals"`
		} `json:"report"`
	}
	if err := json.Unmarshal(recClean.Body.Bytes(), &cleanResp); err != nil {
		t.Fatalf("decode cleanResp: %v (%s)", err, recClean.Body.String())
	}
	if !cleanResp.OK || cleanResp.Report.PrunedExitedTerminals < 1 {
		t.Fatalf("expected cleanup to prune >=1 exited terminal, got %+v (body=%s)", cleanResp, recClean.Body.String())
	}
	recListAfterClean := doReq(http.MethodGet, "/internal/v1/workbench/list?include_exited=true", nil)
	if recListAfterClean.Code != http.StatusOK {
		t.Fatalf("list after cleanup = %d %s", recListAfterClean.Code, recListAfterClean.Body.String())
	}
	var listAfterClean struct {
		Terminals []any `json:"terminals"`
	}
	if err := json.Unmarshal(recListAfterClean.Body.Bytes(), &listAfterClean); err != nil || len(listAfterClean.Terminals) != 0 {
		t.Fatalf("expected 0 terminals after cleanup prune, got %s", recListAfterClean.Body.String())
	}
}

type staticRunTokenVerifier struct {
	scope *workitem.InternalCallerScope
}

func (v *staticRunTokenVerifier) VerifyRunToken(_ context.Context, _ string) (*workitem.InternalCallerScope, error) {
	return v.scope, nil
}
