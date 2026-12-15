package harness_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	harnesshandler "github.com/LunaY77/ello/server/biz/handler/harness"
	harnessrouter "github.com/LunaY77/ello/server/biz/router/harness"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
)

const (
	harnessHandlerHelperEnv = "ELLO_HARNESS_HANDLER_TEST_HELPER_MODE"
	handlerOAuthTestState   = "handler_csrf_state_1"
)

func fakeAgyLoginCmdFactory() harnesssvc.CommandFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestHelperProcess$", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
		cmd.Env = []string{harnessHandlerHelperEnv + "=agy-login-ok"}
		return cmd
	}
}

// TestHelperProcess emulates `agy acp --login` deterministically in a child
// process without ever invoking a real host `agy` binary.
func TestHelperProcess(t *testing.T) {
	if os.Getenv(harnessHandlerHelperEnv) != "agy-login-ok" {
		return
	}
	dashIdx := -1
	for i, a := range os.Args {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	if dashIdx < 0 || len(os.Args[dashIdx+1:]) < 2 || os.Args[dashIdx+1] != "acp" || os.Args[dashIdx+2] != "--login" {
		fmt.Fprintln(os.Stderr, "expected 'acp --login' subcommand")
		os.Exit(12)
	}
	fmt.Println("Open this URL to sign in: https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&state=" + handlerOAuthTestState)
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		os.Exit(1)
	}
	if strings.TrimSpace(sc.Text()) == "" {
		os.Exit(1)
	}
	fmt.Println("Signed in successfully")
	os.Exit(0)
}

func setupHarnessTestServer(t *testing.T) *server.Hertz {
	t.Helper()
	prober := func(_ context.Context, binary string) (bool, string) {
		return true, "2.5.0"
	}
	agy := harnesssvc.NewAgyAdapter(harnesssvc.AgyOptions{
		Binary:        "agy",
		CmdFactory:    fakeAgyLoginCmdFactory(),
		StopGrace:     100 * time.Millisecond,
		VersionProber: prober,
		QuotaProbeFunc: func(_ context.Context) ([]byte, error) {
			return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Pro","buckets":[{"id":"b1","label":"5h","remainingFraction":0.8,"window":"5h"}]}]}}}`), nil
		},
	})
	reg := harnesssvc.NewRegistry(harnesssvc.RegistryOptions{
		Claude: harnesssvc.NewClaudeAdapter(harnesssvc.ClaudeOptions{VersionProber: prober}),
		Codex:  harnesssvc.NewCodexAdapter(harnesssvc.CodexOptions{VersionProber: prober}),
		AGY:    agy,
	})
	t.Cleanup(func() { _ = reg.Close() })

	harnesshandler.ConfigureDefault(harnesshandler.NewHandler(reg))
	harnessrouter.ConfigureMiddleware(harnessrouter.MiddlewareConfig{})
	h := server.New()
	harnessrouter.Register(h)
	return h
}

func performHarness(h *server.Hertz, method, path string, body any) *ut.ResponseRecorder {
	var bodyOpt *ut.Body
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyOpt = &ut.Body{Body: bytes.NewReader(raw), Len: len(raw)}
	}
	return ut.PerformRequest(h.Engine, method, path, bodyOpt, ut.Header{Key: "Content-Type", Value: "application/json"})
}

// TestAll9HarnessRoutesEndToEnd exercises HTTP-076..084 over Hertz using a
// deterministic fake CmdFactory so no real host `agy` binary is ever required.
func TestAll9HarnessRoutesEndToEnd(t *testing.T) {
	h := setupHarnessTestServer(t)

	// HTTP-076 GET /v1/harnesses (all + filtered + refresh)
	rec := performHarness(h, http.MethodGet, "/v1/harnesses", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses = %d %s", rec.Code, rec.Body.String())
	}
	var listResp harnesssvc.ListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Items) != 4 {
		t.Fatalf("expected 4 harnesses, got %d (err=%v)", len(listResp.Items), err)
	}
	if rec = performHarness(h, http.MethodGet, "/v1/harnesses?harness_id=agy&refresh=true", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses?harness_id=agy = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-084 POST /v1/harnesses/probe
	if rec = performHarness(h, http.MethodPost, "/v1/harnesses/probe", map[string]any{"harness_ids": []string{"native", "agy"}}); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/probe = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-080 GET /v1/harnesses/agy/auth/status (initial idle state)
	if rec = performHarness(h, http.MethodGet, "/v1/harnesses/agy/auth/status", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/auth/status = %d %s", rec.Code, rec.Body.String())
	}

	// Complete without an active flow returns 409/400.
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/complete", map[string]any{
		"flow_id":     "nonexistent",
		"code_or_url": "abc",
	})
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusConflict {
		t.Fatalf("POST /v1/harnesses/agy/auth/complete without active flow = %d %s", rec.Code, rec.Body.String())
	}

	// HTTP-079 POST /v1/harnesses/agy/auth/login -> deterministic 200 OK waiting flow with validated Google OAuth URL.
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/login", map[string]any{"intent": "sign_in"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/auth/login = %d %s", rec.Code, rec.Body.String())
	}
	var startedFlow harnesssvc.AgyAuthFlowStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &startedFlow); err != nil || startedFlow.FlowID == "" || startedFlow.Phase != harnesssvc.AgySignInWaiting || startedFlow.URL == nil {
		t.Fatalf("unexpected login flow response: %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-080 GET /v1/harnesses/agy/auth/status reports active waiting flow.
	rec = performHarness(h, http.MethodGet, "/v1/harnesses/agy/auth/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/auth/status (waiting) = %d %s", rec.Code, rec.Body.String())
	}
	var waitingStatus harnesssvc.AgyAuthStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &waitingStatus); err != nil || waitingStatus.Flow == nil || waitingStatus.Flow.FlowID != startedFlow.FlowID || waitingStatus.Flow.Phase != harnesssvc.AgySignInWaiting {
		t.Fatalf("unexpected waiting auth status: %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-078 POST /v1/harnesses/agy/auth/complete -> deterministic 200 OK signedIn without leaking the OAuth code.
	secretCode := "4/0AHandlerSecretCode987"
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/complete", map[string]any{
		"flow_id":     startedFlow.FlowID,
		"code_or_url": "https://antigravity.google/oauth-callback?code=" + secretCode + "&state=" + handlerOAuthTestState,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/auth/complete = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretCode) {
		t.Fatalf("OAuth secret code leaked in complete response: %s", rec.Body.String())
	}
	var completedFlow harnesssvc.AgyAuthFlowStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &completedFlow); err != nil || completedFlow.Phase != harnesssvc.AgySignInSignedIn {
		t.Fatalf("expected signedIn phase, got %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-080 GET /v1/harnesses/agy/auth/status reports authenticated=true after completion.
	rec = performHarness(h, http.MethodGet, "/v1/harnesses/agy/auth/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/auth/status (signedIn) = %d %s", rec.Code, rec.Body.String())
	}
	var signedStatus harnesssvc.AgyAuthStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &signedStatus); err != nil || signedStatus.Authenticated == nil || !*signedStatus.Authenticated || signedStatus.Flow == nil || signedStatus.Flow.Phase != harnesssvc.AgySignInSignedIn {
		t.Fatalf("unexpected signedIn auth status: %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-077 POST /v1/harnesses/agy/auth/cancel cancels an active login flow deterministically.
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/login", map[string]any{"intent": "change_account"})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/auth/login (cancel flow) = %d %s", rec.Code, rec.Body.String())
	}
	var cancelTarget harnesssvc.AgyAuthFlowStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &cancelTarget); err != nil || cancelTarget.FlowID == "" || cancelTarget.Phase != harnesssvc.AgySignInWaiting {
		t.Fatalf("unexpected second login flow response: %s (err=%v)", rec.Body.String(), err)
	}
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/auth/cancel", map[string]any{"flow_id": cancelTarget.FlowID})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/auth/cancel = %d %s", rec.Code, rec.Body.String())
	}
	var cancelledFlow harnesssvc.AgyAuthFlowStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &cancelledFlow); err != nil || cancelledFlow.Phase != harnesssvc.AgySignInCancelled {
		t.Fatalf("expected cancelled phase, got %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-081 POST /v1/harnesses/agy/circuit-breaker/reset returns HarnessProbeResult
	rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/circuit-breaker/reset", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/circuit-breaker/reset = %d %s", rec.Code, rec.Body.String())
	}
	var probe harnesssvc.ProbeResult
	if err := json.Unmarshal(rec.Body.Bytes(), &probe); err != nil || probe.HarnessID != "agy" || probe.CircuitBreaker.State != "closed" {
		t.Fatalf("unexpected reset response: %s (err=%v)", rec.Body.String(), err)
	}

	// HTTP-082 GET /v1/harnesses/agy/quota & HTTP-083 POST /v1/harnesses/agy/quota/refresh
	if rec = performHarness(h, http.MethodGet, "/v1/harnesses/agy/quota", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/harnesses/agy/quota = %d %s", rec.Code, rec.Body.String())
	}
	if rec = performHarness(h, http.MethodPost, "/v1/harnesses/agy/quota/refresh", nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/harnesses/agy/quota/refresh = %d %s", rec.Code, rec.Body.String())
	}
}
