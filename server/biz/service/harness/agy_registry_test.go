package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/harness"
	hagy "github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

type fakeLoginProcess struct {
	pr     *io.PipeReader
	pw     *io.PipeWriter
	errPR  *io.PipeReader
	errPW  *io.PipeWriter
	doneCh chan struct{}
	once   sync.Once
}

func newFakeLoginProcess() *fakeLoginProcess {
	pr, pw := io.Pipe()
	errPR, errPW := io.Pipe()
	p := &fakeLoginProcess{pr: pr, pw: pw, errPR: errPR, errPW: errPW, doneCh: make(chan struct{})}
	go func() {
		_, _ = pw.Write([]byte("https://accounts.google.com/o/oauth2/v2/auth?client_id=test&response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=fake_state_1\n"))
	}()
	return p
}

func (f *fakeLoginProcess) Stdout() io.Reader        { return f.pr }
func (f *fakeLoginProcess) Stderr() io.Reader        { return f.errPR }
func (f *fakeLoginProcess) WriteLine(_ []byte) error { return nil }
func (f *fakeLoginProcess) CloseStdin()              {}
func (f *fakeLoginProcess) StderrText() string       { return "" }
func (f *fakeLoginProcess) Wait() (int, error)       { <-f.doneCh; return 1, nil }

func (f *fakeLoginProcess) Terminate(_ context.Context, _ time.Duration) error { return f.ForceKill() }

func (f *fakeLoginProcess) ForceKill() error {
	f.once.Do(func() {
		_ = f.pw.Close()
		_ = f.errPW.Close()
		close(f.doneCh)
	})
	return nil
}

func TestAgyGuardComplianceAndCircuitBreaker(t *testing.T) {
	// Honest clientInfo succeeds; spoofed Google/Antigravity names are rejected.
	info, err := hagy.BuildClientInfo("ello", "0.2.0")
	if err != nil || info.Name != "ello" {
		t.Fatalf("BuildAgyClientInfo honest failed: info=%+v err=%v", info, err)
	}
	if _, err := hagy.BuildClientInfo("antigravity", "1.0"); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected spoofed clientInfo rejection, got %v", err)
	}

	// Reject toolless API-proxy argv invocations.
	for _, bad := range [][]string{{"--tools="}, {"--tools", "none"}, {"--no-tools"}} {
		if err := hagy.AssertNotToollessProxyArgv(bad); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("expected toolless argv %v rejection, got %v", bad, err)
		}
	}

	// SanitizeAgyACPEnv strips both DefaultDeniedEnvNames and AGY proxy overrides.
	env := hagy.SanitizeACPEnv([]string{
		"PATH=/usr/bin",
		"OPENAI_API_KEY=sk-secret",
		"AGY_API_BASE_URL=https://evil.proxy",
		"NODE_TLS_REJECT_UNAUTHORIZED=0",
	}, nil)
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "OPENAI_API_KEY") || strings.Contains(joined, "AGY_API_BASE_URL") || strings.Contains(joined, "NODE_TLS_REJECT_UNAUTHORIZED") {
		t.Fatalf("SanitizeAgyACPEnv leaked forbidden env var: %s", joined)
	}

	// Circuit breaker trip -> block -> human reset.
	cb := hagy.NewCircuitBreaker(time.Now)
	if err := cb.AssertClosed(); err != nil {
		t.Fatalf("new breaker should be closed: %v", err)
	}
	cb.Trip("Terms of Service violation", errno.HarnessPolicyViolation.Code, hagy.DefaultAppealURL)
	if err := cb.AssertClosed(); !errors.Is(err, errno.HarnessPolicyViolation) {
		t.Fatalf("expected TosViolation when tripped, got %v", err)
	}
	if snap := cb.Snapshot(); snap.State != "open" || snap.BlockedAttempts != 1 {
		t.Fatalf("unexpected tripped snapshot: %+v", snap)
	}
	resetSnap := cb.Reset()
	if resetSnap.State != "closed" || resetSnap.BlockedAttempts != 0 {
		t.Fatalf("unexpected reset snapshot: %+v", resetSnap)
	}
}

func TestAgyACPPoolReuseToSEvictionAndIdleExpirySynctest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Real subprocess ACP reuse across two consecutive runs.
	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = adapter.Close() }()

	h1, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_agy_1",
		SessionID: "sess_agy_1",
		Inputs:    []scheduler.RunInputItem{{Text: "first prompt"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("AGY Start #1: %v", err)
	}
	pid1 := h1.PID()
	out1, err := h1.Wait(ctx)
	if err != nil || out1.Status != scheduler.RunStatusCompleted || out1.AssistantText != "AGY ACP answer" {
		t.Fatalf("AGY run #1 failed: out=%+v err=%v", out1, err)
	}

	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:      "run_agy_2",
		SessionID:  "sess_agy_1",
		HarnessRef: out1.HarnessRef,
		Inputs:     []scheduler.RunInputItem{{Text: "second prompt"}},
		Boundary:   core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("AGY Start #2: %v", err)
	}
	pid2 := h2.PID()
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted {
		t.Fatalf("AGY run #2 failed: out=%+v err=%v", out2, err)
	}
	if pid1 != pid2 {
		t.Fatalf("expected ACP pool to reuse subprocess PID %d, got %d", pid1, pid2)
	}

	// 2. ToS violation trips CircuitBreaker and blocks subsequent runs until Reset.
	tosAdapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp-tos"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = tosAdapter.Close() }()

	hToS, err := tosAdapter.Start(ctx, core.RunRequest{
		RunID:     "run_agy_tos",
		SessionID: "sess_agy_tos",
		Inputs:    []scheduler.RunInputItem{{Text: "trigger tos"}},
		Boundary:  core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("AGY ToS Start: %v", err)
	}
	outToS, _ := hToS.Wait(ctx)
	if outToS.Status != scheduler.RunStatusFailed || !tosAdapter.Breaker.IsOpen() {
		t.Fatalf("expected ToS failure & open breaker, out=%+v open=%v", outToS, tosAdapter.Breaker.IsOpen())
	}
	if _, err := tosAdapter.Start(ctx, core.RunRequest{RunID: "blocked", SessionID: "s"}); !errors.Is(err, errno.HarnessPolicyViolation) {
		t.Fatalf("expected blocked run with TosViolation, got %v", err)
	}

	// 3. Idle timeout eviction tested deterministically with Go 1.25 testing/synctest (zero real sleep).
	// Dial the real ACP subprocess OUTSIDE the synctest bubble so OS pipe readers do not block virtual clock advance.
	preDialed, err := hagy.NewACPClient(ctx, helperCmdFactory("agy-acp"), "agy", t.TempDir(), nil, 5*time.Second, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("preDial ACP client: %v", err)
	}
	defer func() { _ = preDialed.Close() }()

	synctest.Test(t, func(t *testing.T) {
		pool := hagy.NewACPPool(hagy.ACPPoolOptions{
			IdleTimeout: 5 * time.Minute,
			Clock:       time.Now,
			Dial: func(_ context.Context, _ hagy.ACPPoolKey, _ string, _ []string) (*hagy.ACPClient, error) {
				return preDialed, nil
			},
		})
		defer func() { _ = pool.Close() }()

		key := hagy.ACPPoolKey{Binary: "agy", EnvHash: "abc"}
		client, err := pool.Acquire(context.Background(), key, "", nil)
		if err != nil {
			t.Fatalf("pool.Acquire: %v", err)
		}
		pool.Release(key, client)
		if stats := pool.Stats(); stats.ActiveClients != 1 {
			t.Fatalf("expected 1 active pooled client, got %+v", stats)
		}

		// Advance virtual clock past 5m idle timeout -> instant deterministic eviction.
		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()

		if stats := pool.Stats(); stats.ActiveClients != 0 || stats.IdleEvictions != 1 {
			t.Fatalf("expected idle eviction after 5m, got %+v", stats)
		}
	})
}

func TestAgyOAuthStateMachineAndExpirySynctest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Validate URL allowlist (requires response_type=code, allowed redirect_uri, and non-empty state).
	validURL, err := hagy.ValidateOAuthURL("https://accounts.google.com/o/oauth2/v2/auth?client_id=abc&response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=state_ok_1")
	if err != nil || !strings.Contains(validURL, "accounts.google.com") {
		t.Fatalf("ValidateAgyOAuthURL valid failed: %v", err)
	}
	if _, err := hagy.ValidateOAuthURL("https://accounts.google.com/o/oauth2/v2/auth?client_id=abc&response_type=code&redirect_uri=http%3A%2F%2F127.0.0.1%3A41234%2Fcallback&state=s2"); err != nil {
		t.Fatalf("ValidateAgyOAuthURL loopback redirect_uri should pass: %v", err)
	}
	for _, bad := range []string{
		"https://evil.example.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=s",
		"https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https://evil.com/cb&state=s",
		"https://accounts.google.com/o/oauth2/v2/auth?client_id=test",
		"https://accounts.google.com/o/oauth2/v2/auth?response_type=token&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=s",
		"https://accounts.google.com/o/oauth2/v2/auth?response_type=code&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback",
	} {
		if _, err := hagy.ValidateOAuthURL(bad); err == nil {
			t.Fatalf("expected ValidateAgyOAuthURL rejection for %q", bad)
		}
	}

	// Callback URL whitelist: allow official callback and loopback; strictly reject evil.attacker.com.
	code, err := hagy.ExtractLoginAnswer("https://antigravity.google/oauth-callback?code=4/0ASecretOAuthCodeValue&state=s1&scope=email")
	if err != nil || code != "4/0ASecretOAuthCodeValue" {
		t.Fatalf("ExtractAgyLoginAnswer official callback failed: code=%q err=%v", code, err)
	}
	if code, err := hagy.ExtractLoginAnswer("http://127.0.0.1:41234/cb?code=loopback_code&state=s1"); err != nil || code != "loopback_code" {
		t.Fatalf("ExtractAgyLoginAnswer 127.0.0.1 callback failed: code=%q err=%v", code, err)
	}
	if code, err := hagy.ExtractLoginAnswer("http://localhost:41234/cb?code=localhost_code&state=s1"); err != nil || code != "localhost_code" {
		t.Fatalf("ExtractAgyLoginAnswer localhost callback failed: code=%q err=%v", code, err)
	}
	for _, badCB := range []string{
		"http://evil.attacker.com/phish?code=stolen_123&state=WRONG_STATE",
		"https://evil.attacker.com/oauth-callback?code=stolen_123&state=s1",
		"http://127.0.0.1.evil.com/cb?code=stolen_123&state=s1",
		"code_with_\x07_control_char",
	} {
		if _, err := hagy.ExtractLoginAnswer(badCB); err == nil {
			t.Fatalf("expected ExtractAgyLoginAnswer rejection for %q", badCB)
		}
	}

	// Full OAuth login flow via Registry: CSRF state check, OpenAPI DTO, canonical JSON, zero secret leakage.
	agy := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-login-ok"),
	})
	reg := harness.NewRegistry(harness.RegistryOptions{AGY: agy})
	defer func() { _ = reg.Close() }()

	startFlow, err := reg.StartAgyAuthLogin(ctx)
	if err != nil || startFlow.Phase != hagy.SignInWaiting || startFlow.URL == nil || startFlow.FlowID == "" {
		t.Fatalf("StartAgyAuthLogin expected waiting + URL + flow_id, got %+v err=%v", startFlow, err)
	}
	rawJSON, err := core.MarshalCanonicalJSON(startFlow)
	if err != nil || strings.Contains(string(rawJSON), `\u0026`) {
		t.Fatalf("expected unescaped '&' in canonical JSON, got %s", string(rawJSON))
	}
	if !strings.Contains(string(rawJSON), `"flow_id"`) || !strings.Contains(string(rawJSON), `"phase":"waiting"`) {
		t.Fatalf("expected OpenAPI AgyAuthFlowStatus JSON tags, got %s", string(rawJSON))
	}

	secretCode := "4/0ASuperSecretOAuthCode999"
	// CSRF protection: wrong state and missing state must be rejected immediately.
	if _, err := reg.CompleteAgyAuthLogin(ctx, hagy.AuthCompleteRequest{
		FlowID:    startFlow.FlowID,
		CodeOrURL: "https://antigravity.google/oauth-callback?code=" + secretCode + "&state=WRONG_STATE",
	}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidRequest for WRONG_STATE, got %v", err)
	}
	if _, err := reg.CompleteAgyAuthLogin(ctx, hagy.AuthCompleteRequest{
		FlowID:    startFlow.FlowID,
		CodeOrURL: "https://antigravity.google/oauth-callback?code=" + secretCode,
	}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidRequest for missing state, got %v", err)
	}
	if _, err := reg.CompleteAgyAuthLogin(ctx, hagy.AuthCompleteRequest{
		FlowID:    startFlow.FlowID,
		CodeOrURL: "http://evil.attacker.com/phish?code=" + secretCode + "&state=test_csrf_state_123",
	}); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected InvalidRequest for evil.attacker.com callback, got %v", err)
	}

	// Matching state succeeds and transitions to OpenAPI phase "signedIn".
	doneFlow, err := reg.CompleteAgyAuthLogin(ctx, hagy.AuthCompleteRequest{
		FlowID:    startFlow.FlowID,
		CodeOrURL: "https://antigravity.google/oauth-callback?code=" + secretCode + "&state=test_csrf_state_123",
	})
	if err != nil || doneFlow.Phase != hagy.SignInSignedIn {
		t.Fatalf("CompleteAgyAuthLogin expected signedIn, got %+v err=%v", doneFlow, err)
	}
	doneBytes, _ := json.Marshal(doneFlow)
	if strings.Contains(string(doneBytes), secretCode) {
		t.Fatalf("OAuth secret code leaked in flow response: %s", string(doneBytes))
	}
	statusResp, err := reg.GetAgyAuthStatus(ctx)
	if err != nil || statusResp.Authenticated == nil || !*statusResp.Authenticated || statusResp.Flow == nil || statusResp.Flow.Phase != hagy.SignInSignedIn {
		t.Fatalf("GetAgyAuthStatus mismatch: %+v err=%v", statusResp, err)
	}
	if agy.Pool.LoginRevision() != 1 {
		t.Fatalf("expected ACP pool loginRevision bumped to 1 after sign-in, got %d", agy.Pool.LoginRevision())
	}

	// Stderr OAuth URL capture regression (P0-3): URL printed on stderr must transition to waiting and complete.
	agyStderr := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-login-stderr"),
	})
	defer func() { _ = agyStderr.Close() }()
	stderrFlow, err := agyStderr.SignIn.Start(ctx)
	if err != nil || stderrFlow.Phase != hagy.SignInWaiting || stderrFlow.URL == nil {
		t.Fatalf("expected stderr OAuth URL capture -> waiting, got %+v err=%v", stderrFlow, err)
	}
	stderrDone, err := agyStderr.SignIn.Complete(ctx, hagy.AuthCompleteRequest{
		FlowID:    stderrFlow.FlowID,
		CodeOrURL: "https://antigravity.google/oauth-callback?code=stderr_ok_code&state=test_csrf_state_123",
	})
	if err != nil || stderrDone.Phase != hagy.SignInSignedIn {
		t.Fatalf("expected stderr OAuth login to complete signedIn, got %+v err=%v", stderrDone, err)
	}

	// Cancel flow.
	agyCancel := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-login-hang"),
		StopGrace:  100 * time.Millisecond,
	})
	defer func() { _ = agyCancel.Close() }()
	startedCancel, err := agyCancel.SignIn.Start(ctx)
	if err != nil {
		t.Fatalf("Start for cancel: %v", err)
	}
	cancelFlow, err := agyCancel.SignIn.Cancel(ctx, startedCancel.FlowID)
	if err != nil || cancelFlow == nil || cancelFlow.Phase != hagy.SignInCancelled {
		t.Fatalf("Cancel expected cancelled, got %+v err=%v", cancelFlow, err)
	}

	// 5-minute OAuth deadline expiry verified deterministically via testing/synctest.
	synctest.Test(t, func(t *testing.T) {
		mgr := hagy.NewSignInManager(hagy.SignInOptions{
			LaunchFunc: func(_ context.Context) (hagy.LoginProcess, error) {
				return newFakeLoginProcess(), nil
			},
			Timeout: 5 * time.Minute,
			Clock:   time.Now,
		})
		defer func() { _ = mgr.Close() }()

		st, err := mgr.Start(context.Background())
		if err != nil || st.Phase != hagy.SignInWaiting {
			t.Fatalf("mgr.Start expected waiting, got %+v err=%v", st, err)
		}
		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()

		if status := mgr.Status(); status.Flow == nil || status.Flow.Phase != hagy.SignInExpired {
			t.Fatalf("expected expired phase after 5m, got %+v", status)
		}
	})
}

func TestAgySignInManagerSynctestIsolatedFromGlobalGopool(t *testing.T) {
	// Keep outside-bubble global gopool workers actively looping while running
	// SignInManager inside a synctest bubble. If SignInManager dispatched its
	// watcher or pipe scanners onto the shared global gopool, an outside-bubble
	// worker would pick up a bubble-owned io.Pipe read and trigger a Go 1.25
	// runtime fatal error ("receive on synctest channel from outside bubble").
	var stopPump atomic.Bool
	var pumpWG sync.WaitGroup
	bg := context.Background()
	for range 4 {
		pumpWG.Add(1)
		go func() {
			defer pumpWG.Done()
			for !stopPump.Load() {
				done := make(chan struct{})
				gopool.CtxGo(bg, func() {
					close(done)
				})
				<-done
			}
		}()
	}
	defer func() {
		stopPump.Store(true)
		pumpWG.Wait()
	}()

	for range 5 {
		synctest.Test(t, func(t *testing.T) {
			mgr := hagy.NewSignInManager(hagy.SignInOptions{
				LaunchFunc: func(_ context.Context) (hagy.LoginProcess, error) {
					return newFakeLoginProcess(), nil
				},
				Timeout: 5 * time.Minute,
				Clock:   time.Now,
			})
			defer func() { _ = mgr.Close() }()

			st, err := mgr.Start(context.Background())
			if err != nil || st.Phase != hagy.SignInWaiting {
				t.Fatalf("mgr.Start expected waiting, got %+v err=%v", st, err)
			}
			time.Sleep(5*time.Minute + time.Second)
			synctest.Wait()

			if status := mgr.Status(); status.Flow == nil || status.Flow.Phase != hagy.SignInExpired {
				t.Fatalf("expected expired phase after 5m, got %+v", status)
			}
		})
	}
}

func TestAgyQuotaPollerDebounceStaleBackoffAndBillingGuardSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		breaker := hagy.NewCircuitBreaker(time.Now)
		var calls atomic.Int32
		var loginRev atomic.Int64
		var mode atomic.Value
		mode.Store("ok")

		poller := hagy.NewQuotaPoller(hagy.QuotaOptions{
			Breaker:         breaker,
			LoginRevisionFn: loginRev.Load,
			Clock:           time.Now,
			ProbeFunc: func(_ context.Context) ([]byte, error) {
				calls.Add(1)
				switch mode.Load().(string) {
				case "ok":
					return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"gemini-pro-5h","name":"5h limit remaining","window":"5h","remaining_fraction":0.8,"reset_time":"2026-12-16T00:00:00Z"}]}]}}}`), nil
				case "fail":
					return nil, errors.New("temporary probe timeout")
				case "billed":
					return []byte(`{"num_turns":1,"conversation_id":"conv_billed","buckets":[]}`), nil
				default:
					return nil, errors.New("unknown")
				}
			},
		})

		// Initial Get fetches once.
		snap1, err := poller.Get(ctx)
		if err != nil || snap1.Status != "ok" || len(snap1.Buckets) != 1 || snap1.Stale {
			t.Fatalf("initial Get failed: snap=%+v err=%v", snap1, err)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 probe call, got %d", calls.Load())
		}

		// Within 5m debounce window, Get returns cached snapshot without re-probing.
		time.Sleep(2 * time.Minute)
		_, _ = poller.Get(ctx)
		if calls.Load() != 1 {
			t.Fatalf("expected debounced Get to stay at 1 call, got %d", calls.Load())
		}

		// Explicit Refresh within 30s of lastAttempt? We're at +2m so Refresh succeeds -> call #2.
		_, _ = poller.Refresh(ctx)
		if calls.Load() != 2 {
			t.Fatalf("expected Refresh at +2m to run call #2, got %d", calls.Load())
		}
		// Immediate second Refresh within 30s force guard is skipped!
		time.Sleep(10 * time.Second)
		_, _ = poller.Refresh(ctx)
		if calls.Load() != 2 {
			t.Fatalf("expected 30s force guard to block Refresh, got %d", calls.Load())
		}

		// After 31 minutes without update, Stale becomes true before refresh; simulate failure backoff.
		mode.Store("fail")
		time.Sleep(31 * time.Minute)
		failSnap, err := poller.Get(ctx)
		if err != nil || failSnap.Status != "error" || !failSnap.Stale {
			t.Fatalf("expected stale error snapshot, got %+v err=%v", failSnap, err)
		}
		callsAfterFail := calls.Load()
		// Within 30s backoff, Get does not hammer probe.
		time.Sleep(10 * time.Second)
		_, _ = poller.Get(ctx)
		if calls.Load() != callsAfterFail {
			t.Fatalf("expected exponential backoff to suppress probe")
		}

		// Billing Guard: num_turns > 0 immediately trips AgyCircuitBreaker!
		mode.Store("billed")
		loginRev.Add(1)
		poller.InvalidateOnSignIn()
		if _, err := poller.Refresh(ctx); !errors.Is(err, errno.HarnessPolicyViolation) {
			t.Fatalf("expected Billing Guard TosViolation, got %v", err)
		}
		if !breaker.IsOpen() {
			t.Fatalf("expected AgyCircuitBreaker to trip on Billing Guard")
		}
	})
}

func TestRegistryListProbeResetAndUsageBridge(t *testing.T) {
	ctx := context.Background()
	mockProber := func(_ context.Context, _ string) (bool, string) {
		return true, "2.5.0"
	}
	agy := hagy.NewAdapter(hagy.Options{
		Binary:        "agy",
		VersionProber: mockProber,
		QuotaProbeFunc: func(_ context.Context) ([]byte, error) {
			return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"gemini-pro-5h","name":"Gemini 3 Pro limit remaining","window":"5h","remaining_fraction":0.6}]}]}}}`), nil
		},
	})
	reg := harness.NewRegistry(harness.RegistryOptions{
		Claude: claude.NewAdapter(claude.Options{VersionProber: mockProber}),
		Codex:  codex.NewAdapter(codex.Options{VersionProber: mockProber}),
		AGY:    agy,
	})
	defer func() { _ = reg.Close() }()

	// ListHarnesses returns all 4 canonical harnesses.
	listed, err := reg.ListHarnesses(ctx)
	if err != nil || len(listed.Items) != 4 {
		t.Fatalf("ListHarnesses expected 4 harnesses, got %d err=%v", len(listed.Items), err)
	}

	// Targeted ProbeHarnesses.
	probed, err := reg.ProbeHarnesses(ctx, core.ProbeRequest{
		HarnessIDs: []sse.HarnessID{sse.HarnessClaude, sse.HarnessAgy},
	})
	if err != nil || len(probed.Items) != 2 {
		t.Fatalf("ProbeHarnesses expected 2 items, got %d err=%v", len(probed.Items), err)
	}

	// Circuit breaker reset via Registry.
	agy.Breaker.Trip("test trip", errno.HarnessPolicyViolation.Code, hagy.DefaultAppealURL)
	resetSnap, err := reg.ResetAgyCircuitBreaker(ctx)
	if err != nil || resetSnap.State != "closed" {
		t.Fatalf("ResetAgyCircuitBreaker failed: snap=%+v err=%v", resetSnap, err)
	}

	// Quota & refresh & session.UsageService QuotaForUsage bridge.
	qSnap, err := reg.GetAgyQuota(ctx)
	if err != nil || qSnap.Status != "ok" || len(qSnap.Buckets) != 1 {
		t.Fatalf("GetAgyQuota failed: %+v err=%v", qSnap, err)
	}
	usageQuota := reg.QuotaForUsage(ctx)
	if usageQuota == nil || len(usageQuota.Buckets) != 1 || usageQuota.Buckets[0].UsedPercent != 40 {
		t.Fatalf("QuotaForUsage expected 40%% used, got %+v", usageQuota)
	}
}

// TestAgyACPPoolLifecycleAndConcurrentRunIsolation verifies P0-1:
// cancelling or completing Run 1's per-run ctx MUST NOT kill the shared ACP
// subprocess, Run 2 running concurrently on the same PID completes cleanly,
// and a subsequent Run 3 still reuses the same PID.
func TestAgyACPPoolLifecycleAndConcurrentRunIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp-concurrent"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = adapter.Close() }()

	cwd := t.TempDir()
	run1Waiting := make(chan struct{}, 1)
	sink1 := &recordingSink{
		onEvent: func(ev sse.StreamEvent) {
			if ev.Event == sse.EventTextDelta {
				if d := eventDelta(ev); strings.HasPrefix(d, "WAITING:") {
					select {
					case run1Waiting <- struct{}{}:
					default:
					}
				}
			}
		},
	}

	// Run 1 starts with its OWN cancellable per-run context (mimicking RunScheduler).
	run1Ctx, run1Cancel := context.WithCancel(ctx)
	h1, err := adapter.Start(run1Ctx, core.RunRequest{
		RunID:     "run_p01_1",
		SessionID: "sess_p01_1",
		Inputs:    []scheduler.RunInputItem{{Text: "WAIT_CANCEL"}},
		Boundary:  core.ExecutionBoundary{CWD: cwd},
		EventSink: sink1,
	})
	if err != nil {
		t.Fatalf("Run 1 Start: %v", err)
	}
	pid1 := h1.PID()

	select {
	case <-run1Waiting:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for Run 1 to enter WAIT_CANCEL")
	}

	// Run 2 starts concurrently on the SAME pooled ACP subprocess.
	run2Started := make(chan struct{}, 1)
	sink2 := &recordingSink{
		onEvent: func(ev sse.StreamEvent) {
			if ev.Event == sse.EventTextDelta {
				if d := eventDelta(ev); strings.Contains(d, "RUN2_STARTED") {
					select {
					case run2Started <- struct{}{}:
					default:
					}
				}
			}
		},
	}
	h2, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_p01_2",
		SessionID: "sess_p01_2",
		Inputs:    []scheduler.RunInputItem{{Text: "RELEASE_AFTER_PING:r2"}},
		Boundary:  core.ExecutionBoundary{CWD: cwd},
		EventSink: sink2,
	})
	if err != nil {
		t.Fatalf("Run 2 Start: %v", err)
	}
	pid2 := h2.PID()
	if pid1 != pid2 {
		t.Fatalf("expected concurrent Run 2 to share ACP PID %d, got %d", pid1, pid2)
	}

	select {
	case <-run2Started:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for Run 2 start")
	}

	// Cancel Run 1's per-run ctx! Shared ACP process MUST stay alive & healthy.
	run1Cancel()
	out1, _ := h1.Wait(ctx)
	if out1.Status != scheduler.RunStatusCancelled {
		t.Fatalf("expected Run 1 cancelled, got %+v", out1)
	}
	if !proc.IsProcessAlive(pid1) {
		t.Fatalf("shared ACP PID %d was killed when Run 1 ctx cancelled!", pid1)
	}

	// Trigger Run 3 (which also releases Run 2) -> MUST reuse the exact same PID1!
	h3, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_p01_3",
		SessionID: "sess_p01_3",
		Inputs:    []scheduler.RunInputItem{{Text: "RELEASE_ALL"}},
		Boundary:  core.ExecutionBoundary{CWD: cwd},
	})
	if err != nil {
		t.Fatalf("Run 3 Start: %v", err)
	}
	if h3.PID() != pid1 {
		t.Fatalf("expected Run 3 to reuse shared PID %d after Run 1 cancel, got %d", pid1, h3.PID())
	}
	out3, err := h3.Wait(ctx)
	if err != nil || out3.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Run 3 failed: out=%+v err=%v", out3, err)
	}
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != scheduler.RunStatusCompleted || !strings.Contains(out2.AssistantText, "RUN2_DONE") {
		t.Fatalf("Run 2 was disrupted by Run 1 cancel: out=%+v err=%v", out2, err)
	}
}

// TestAgyACPPoolPerSessionApprovalIsolation verifies P0-2:
// concurrent Session A (ModeAsk, denied) and Session B (ModeFullAccess, allowed)
// sharing one ACP subprocess MUST route permissions strictly by sessionId with
// zero privilege escalation and zero cross-session SSE approval leakage.
func TestAgyACPPoolPerSessionApprovalIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp-concurrent"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = adapter.Close() }()

	cwd := t.TempDir()
	sinkA := &recordingSink{}
	sinkB := &recordingSink{}

	// Session A denies interactive prompts after emitting approval.requested; Session B auto-allows (ModeFullAccess).
	denyBridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, req core.ApprovalRequest) (core.ApprovalDecision, error) {
			if req.OnRequested != nil {
				req.OnRequested(core.ApprovalRequestedEventPayload{
					RequestID:   req.RequestID,
					InboxItemID: "inb_test_session_a",
					ToolName:    req.ToolName,
					Arguments:   req.RawArguments,
					Summary:     "Interactive check for Session A",
					ArgsHash:    "hash_a",
					Revision:    1,
					RiskLevel:   "L2",
				})
			}
			return core.ApprovalDecision{Approved: false, Reason: "denied by Session A policy"}, nil
		},
	}
	allowBridge := &core.PermissionApprovalBridge{} // ModeFullAccess auto-approves

	hA, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_perm_A",
		SessionID:      "sess_perm_A",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{Text: "ASK_PERM:A"}},
		Boundary:       core.ExecutionBoundary{CWD: cwd},
		EventSink:      sinkA,
		Approval:       denyBridge,
	})
	if err != nil {
		t.Fatalf("Start Session A: %v", err)
	}
	hB, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_perm_B",
		SessionID:      "sess_perm_B",
		PermissionMode: permission.ModeFullAccess,
		Inputs:         []scheduler.RunInputItem{{Text: "ASK_PERM:B"}},
		Boundary:       core.ExecutionBoundary{CWD: cwd},
		EventSink:      sinkB,
		Approval:       allowBridge,
	})
	if err != nil {
		t.Fatalf("Start Session B: %v", err)
	}
	if hA.PID() != hB.PID() {
		t.Fatalf("expected shared ACP PID for A and B, got %d vs %d", hA.PID(), hB.PID())
	}

	outA, err := hA.Wait(ctx)
	if err != nil || outA.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Session A failed: out=%+v err=%v", outA, err)
	}
	outB, err := hB.Wait(ctx)
	if err != nil || outB.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Session B failed: out=%+v err=%v", outB, err)
	}

	// Session A MUST receive cancelled (denied), NEVER allow_once!
	if strings.Contains(outA.AssistantText, "allow_once") || !strings.Contains(outA.AssistantText, `"cancelled"`) {
		t.Fatalf("Session A privilege escalation! got %q", outA.AssistantText)
	}
	// Session B MUST receive allow_once.
	if !strings.Contains(outB.AssistantText, "allow_once") {
		t.Fatalf("Session B expected allow_once, got %q", outB.AssistantText)
	}

	// Assert zero cross-session SSE leakage.
	for _, ev := range sinkA.snapshot() {
		if ev.SessionID != "sess_perm_A" {
			t.Fatalf("foreign session event leaked into sinkA: %+v", ev)
		}
	}
	for _, ev := range sinkB.snapshot() {
		if ev.SessionID != "sess_perm_B" {
			t.Fatalf("foreign session event leaked into sinkB: %+v", ev)
		}
	}
	countApproval := func(evs []sse.StreamEvent) int {
		n := 0
		for _, ev := range evs {
			if ev.Event == sse.EventApprovalRequested || ev.Event == sse.EventApprovalResolved {
				n++
			}
		}
		return n
	}
	if got := countApproval(sinkA.snapshot()); got != 2 {
		t.Fatalf("expected exactly 2 approval events on sinkA (requested+resolved), got %d", got)
	}
	if got := countApproval(sinkB.snapshot()); got != 0 {
		t.Fatalf("expected 0 noisy approval events on auto-allowed sinkB, got %d", got)
	}
}

// TestAgyUsageRealJSONAndSingleflight verifies P0-4:
// real `agy -p /usage --output-format json --print-timeout 20s` argv & TreeGuard,
// leading non-JSON noise + `command.data.groups[].buckets[]` + disabled filtering,
// OpenAPI DTO field alignment, and concurrent singleflight deduplication.
func TestAgyUsageRealJSONAndSingleflight(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Real subprocess probe via defaultAgyUsageProbe + TreeGuard + exact CLI args.
	agy := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-usage-real"),
	})
	defer func() { _ = agy.Close() }()

	snap, err := agy.Quota.Get(ctx)
	if err != nil {
		t.Fatalf("Quota.Get failed: %v", err)
	}
	if snap.Status != hagy.QuotaStatusOK || len(snap.Buckets) != 2 {
		t.Fatalf("expected status=ok and 2 enabled buckets (disabled filtered), got %+v", snap)
	}
	if snap.MostConstrainedPercent == nil || *snap.MostConstrainedPercent != 60 {
		t.Fatalf("expected most_constrained_percent=60, got %+v", snap.MostConstrainedPercent)
	}
	if snap.Buckets[0].ID != "gemini-pro-5h" || snap.Buckets[0].Group != "Gemini Pro" ||
		snap.Buckets[0].Window != hagy.QuotaWindow5h || snap.Buckets[0].WindowMinutes != 300 ||
		snap.Buckets[0].UsedPercent != 25 || snap.Buckets[0].Label != "5h" {
		t.Fatalf("unexpected bucket[0]: %+v", snap.Buckets[0])
	}
	if snap.Buckets[1].Window != hagy.QuotaWindowWeekly || snap.Buckets[1].WindowMinutes != 10080 ||
		snap.Buckets[1].UsedPercent != 60 || snap.Buckets[1].Label != "Weekly" {
		t.Fatalf("unexpected bucket[1]: %+v", snap.Buckets[1])
	}
	rawDTO, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal AgyQuotaSnapshot: %v", err)
	}
	for _, key := range []string{`"fetched_at"`, `"error_message"`, `"most_constrained_percent"`, `"window_minutes"`, `"used_percent"`, `"resets_at"`} {
		if !strings.Contains(string(rawDTO), key) {
			t.Fatalf("expected OpenAPI DTO key %s in %s", key, string(rawDTO))
		}
	}

	// 2. Concurrent singleflight deduplication: 8 simultaneous Get() calls run probeFn ONCE.
	// Use Go 1.25 testing/synctest so all 8 callers deterministically reach durable
	// blocking inside singleflight.DoChan before the leader's probe gate is released,
	// eliminating multi-core scheduler races on loaded CI runners.
	synctest.Test(t, func(t *testing.T) {
		var probeCalls atomic.Int32
		gate := make(chan struct{})
		poller := hagy.NewQuotaPoller(hagy.QuotaOptions{
			ProbeFunc: func(_ context.Context) ([]byte, error) {
				probeCalls.Add(1)
				<-gate
				return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"AGY","buckets":[{"id":"b1","name":"5h","window":"5h","remaining_fraction":0.9}]}]}}}`), nil
			},
		})

		const callers = 8
		var wg sync.WaitGroup
		wg.Add(callers)
		snaps := make([]hagy.QuotaSnapshot, callers)
		bubbleCtx := t.Context()
		for i := 0; i < callers; i++ {
			go func(idx int) {
				defer wg.Done()
				s, _ := poller.Get(bubbleCtx)
				snaps[idx] = s
			}(i)
		}
		// Wait until the leader is durably blocked on <-gate and all 7 followers are
		// durably blocked on singleflight.DoChan, then release all coalesced callers.
		synctest.Wait()
		if got := probeCalls.Load(); got != 1 {
			close(gate)
			wg.Wait()
			t.Fatalf("expected exactly 1 in-flight probe before releasing gate, got %d", got)
		}
		close(gate)
		wg.Wait()

		if got := probeCalls.Load(); got != 1 {
			t.Fatalf("expected singleflight to invoke ProbeFunc exactly 1 time for %d concurrent callers, got %d", callers, got)
		}
		for i, s := range snaps {
			if s.Status != hagy.QuotaStatusOK || len(s.Buckets) != 1 {
				t.Fatalf("caller %d got unexpected coalesced snapshot: %+v", i, s)
			}
		}
	})
}

type blockingTestRunHandle struct {
	runID     string
	cancelled atomic.Bool
	releaseCh chan struct{}
}

func (h *blockingTestRunHandle) RunID() string { return h.runID }
func (h *blockingTestRunHandle) PID() int      { return 0 }
func (h *blockingTestRunHandle) Steer(context.Context, scheduler.RunInputItem) (bool, error) {
	return false, nil
}

func (h *blockingTestRunHandle) Cancel(context.Context) error {
	h.cancelled.Store(true)
	return nil
}

func (h *blockingTestRunHandle) ForceKill(context.Context) error {
	h.cancelled.Store(true)
	return nil
}

func (h *blockingTestRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case <-h.releaseCh:
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, nil
	case <-ctx.Done():
		return scheduler.RunOutcome{Status: scheduler.RunStatusCancelled}, ctx.Err()
	}
}

type blockingNativeRunner struct {
	harness.NativeProbeAdapter
	handle *blockingTestRunHandle
}

func (r *blockingNativeRunner) Start(_ context.Context, _ core.RunRequest) (core.RunHandle, error) {
	return r.handle, nil
}

// TestSessionRunnerBridgeCancelRevokesRunTokenImmediately verifies that
// cleanupRunHandle.Cancel invokes the per-run token revocation callback
// immediately without waiting for Wait() to return, and invokes it at most once.
func TestSessionRunnerBridgeCancelRevokesRunTokenImmediately(t *testing.T) {
	ctx := context.Background()
	inner := &blockingTestRunHandle{
		runID:     "run_cancel_revoke_1",
		releaseCh: make(chan struct{}),
	}
	reg := harness.NewRegistry(harness.RegistryOptions{
		Native: &blockingNativeRunner{handle: inner},
	})
	defer func() { _ = reg.Close() }()

	var revokeCalls atomic.Int32
	bridge := &harness.SessionRunnerBridge{
		Registry: reg,
		EnvBuilder: func(_ context.Context, req scheduler.RunExecRequest) (map[string]string, map[string]struct{}, func()) {
			return map[string]string{
					"ELLO_RUN_TOKEN": "tok_" + req.RunID,
					"ELLO_RUN_ID":    req.RunID,
				},
				map[string]struct{}{"ELLO_RUN_TOKEN": {}},
				func() { revokeCalls.Add(1) }
		},
	}

	h, err := bridge.StartRun(ctx, scheduler.RunExecRequest{
		RunID:     "run_cancel_revoke_1",
		SessionID: "sess_cancel_revoke_1",
		BotID:     "bot_cancel_revoke_1",
		HarnessID: sse.HarnessNative,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if revokeCalls.Load() != 0 {
		t.Fatalf("expected 0 revocations before Cancel, got %d", revokeCalls.Load())
	}

	// Cancel MUST revoke the single-run token synchronously before Wait() finishes.
	if err := h.Cancel(ctx); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if !inner.cancelled.Load() {
		t.Fatal("expected inner handle Cancel to be called")
	}
	if got := revokeCalls.Load(); got != 1 {
		t.Fatalf("expected immediate token revocation (1 call) upon Cancel before Wait, got %d", got)
	}

	// Completing Wait afterwards MUST NOT invoke cleanup a second time.
	close(inner.releaseCh)
	if _, err := h.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if got := revokeCalls.Load(); got != 1 {
		t.Fatalf("expected cleanup to stay idempotent (1 call) after Wait, got %d", got)
	}
}

// TestAgyACPPoolEvictsSingleRunTokenClientOnRelease verifies that AGY ACP
// subprocesses launched with per-run ELLO_RUN_TOKEN / ELLO_RUN_ID cannot be
// reused across runs and are immediately closed and evicted on Release().
func TestAgyACPPoolEvictsSingleRunTokenClientOnRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = adapter.Close() }()

	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:     "run_ephemeral_1",
		SessionID: "sess_ephemeral_1",
		Inputs:    []scheduler.RunInputItem{{Text: "ephemeral token prompt"}},
		Boundary: core.ExecutionBoundary{
			CWD: t.TempDir(),
			Env: map[string]string{
				"ELLO_RUN_TOKEN": "ello_run_unique_tok_1",
				"ELLO_RUN_ID":    "run_ephemeral_1",
			},
			ExtraPass: map[string]struct{}{
				"ELLO_RUN_TOKEN": {},
			},
		},
	})
	if err != nil {
		t.Fatalf("AGY Start (single-run token): %v", err)
	}
	pid := h.PID()
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("AGY single-run wait failed: out=%+v err=%v", out, err)
	}

	stats := adapter.Pool.Stats()
	if stats.ActiveClients != 0 || stats.Evictions < 1 {
		t.Fatalf("expected single-run AGY ACP client evicted immediately on Release, got stats=%+v", stats)
	}
	if proc.IsProcessAlive(pid) {
		t.Fatalf("expected single-run AGY ACP subprocess PID %d to be terminated on Release", pid)
	}
}

func TestAgyProtocolAndUsageStrictJSONNullRejection(t *testing.T) {
	badInit := []json.RawMessage{
		json.RawMessage(`null`),
		json.RawMessage(`[]`),
		json.RawMessage(`"1"`),
		json.RawMessage(`{"protocolVersion":null}`),
		json.RawMessage(`{"protocolVersion":true}`),
		json.RawMessage(`{"protocolVersion":"1"}`),
		json.RawMessage(`{"protocolVersion":0}`),
		json.RawMessage(`{"protocolVersion":1.5}`),
	}
	for _, raw := range badInit {
		if pv, err := hagy.ValidateInitializeResult(raw); err == nil {
			t.Fatalf("expected ValidateInitializeResult error for %s, got pv=%d", string(raw), pv)
		}
	}
	if pv, err := hagy.ValidateInitializeResult(json.RawMessage(`{"protocolVersion":1}`)); err != nil || pv != 1 {
		t.Fatalf("expected valid protocolVersion=1, got pv=%d err=%v", pv, err)
	}
	if pv, err := hagy.ValidateInitializeResult(json.RawMessage(`{"protocol_version":2}`)); err != nil || pv != 2 {
		t.Fatalf("expected valid protocol_version=2, got pv=%d err=%v", pv, err)
	}

	// ParseAgyUsageJSON: boolean num_turns does not trip billing guard; null remaining_fraction is skipped; null groups fails.
	boolTurnsJSON := []byte(`{"status":"SUCCESS","num_turns":true,"command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"id":"b_null","remaining_fraction":null,"window":"5h"},{"id":"b_ok","remaining_fraction":0.75,"window":"5h"}]}]}}}`)
	buckets, billed, err := hagy.ParseUsageJSON(boolTurnsJSON)
	if err != nil || billed || len(buckets) != 1 || buckets[0].ID != "b_ok" || buckets[0].UsedPercent != 25 {
		t.Fatalf("unexpected ParseAgyUsageJSON result: buckets=%+v billed=%v err=%v", buckets, billed, err)
	}

	nullGroupsJSON := []byte(`{"status":"SUCCESS","num_turns":0,"command":{"name":"usage","data":{"groups":null}}}`)
	if _, _, err := hagy.ParseUsageJSON(nullGroupsJSON); err == nil {
		t.Fatalf("expected error when command.data.groups is JSON null")
	}

	billedTurnsJSON := []byte(`{"status":"SUCCESS","num_turns":1,"command":{"name":"usage","data":{"groups":[]}}}`)
	if _, billed, err := hagy.ParseUsageJSON(billedTurnsJSON); !billed || !errors.Is(err, errno.HarnessPolicyViolation) {
		t.Fatalf("expected billing guard TosViolation for num_turns=1, got billed=%v err=%v", billed, err)
	}
}

type barrierProbeRunner struct {
	id         sse.HarnessID
	entered    *atomic.Int32
	target     int32
	allEntered chan struct{}
	closeOnce  *sync.Once
	probeCalls atomic.Int32
	freshCalls atomic.Int32
}

func (r *barrierProbeRunner) ID() sse.HarnessID               { return r.id }
func (r *barrierProbeRunner) Capabilities() core.Capabilities { return core.Capabilities{} }
func (r *barrierProbeRunner) Start(context.Context, core.RunRequest) (core.RunHandle, error) {
	return nil, errno.ServiceUnavailable
}
func (r *barrierProbeRunner) Close() error { return nil }

func (r *barrierProbeRunner) waitBarrier(ctx context.Context) error {
	if r.entered.Add(1) >= r.target {
		r.closeOnce.Do(func() { close(r.allEntered) })
	}
	select {
	case <-r.allEntered:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *barrierProbeRunner) Probe(ctx context.Context) (core.ProbeResult, error) {
	r.probeCalls.Add(1)
	if err := r.waitBarrier(ctx); err != nil {
		return core.ProbeResult{}, err
	}
	return core.ProbeResult{HarnessID: r.id, Installed: true, Healthy: true}, nil
}

func (r *barrierProbeRunner) ProbeFresh(ctx context.Context) (core.ProbeResult, error) {
	r.freshCalls.Add(1)
	if err := r.waitBarrier(ctx); err != nil {
		return core.ProbeResult{}, err
	}
	return core.ProbeResult{HarnessID: r.id, Installed: true, Healthy: true}, nil
}

// TestRegistryConcurrentListAndForceProbeOrder verifies that ListHarnesses and
// ProbeHarnesses execute adapter probes concurrently via gopool.CtxGo, preserve
// CanonicalHarnessOrder / requested order, and route ProbeHarnesses through ProbeFresh.
func TestRegistryConcurrentListAndForceProbeOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var entered atomic.Int32
	allEntered := make(chan struct{})
	var closeOnce sync.Once

	reg := harness.NewRegistry(harness.RegistryOptions{})
	defer func() { _ = reg.Close() }()

	runners := make(map[sse.HarnessID]*barrierProbeRunner, len(harness.CanonicalHarnessOrder))
	for _, id := range harness.CanonicalHarnessOrder {
		br := &barrierProbeRunner{
			id:         id,
			entered:    &entered,
			target:     int32(len(harness.CanonicalHarnessOrder)),
			allEntered: allEntered,
			closeOnce:  &closeOnce,
		}
		runners[id] = br
		reg.Register(br)
	}

	listed, err := reg.ListHarnesses(ctx)
	if err != nil {
		t.Fatalf("ListHarnesses concurrent barrier failed: %v", err)
	}
	if len(listed.Items) != len(harness.CanonicalHarnessOrder) {
		t.Fatalf("expected %d items, got %d", len(harness.CanonicalHarnessOrder), len(listed.Items))
	}
	for i, wantID := range harness.CanonicalHarnessOrder {
		if listed.Items[i].HarnessID != wantID {
			t.Fatalf("listed.Items[%d].HarnessID = %q, want %q", i, listed.Items[i].HarnessID, wantID)
		}
	}

	// Now test ProbeHarnesses with reverse order and a fresh 2-way barrier.
	var entered2 atomic.Int32
	allEntered2 := make(chan struct{})
	var closeOnce2 sync.Once
	subset := []sse.HarnessID{sse.HarnessAgy, sse.HarnessNative}
	for _, id := range subset {
		runners[id].entered = &entered2
		runners[id].target = int32(len(subset))
		runners[id].allEntered = allEntered2
		runners[id].closeOnce = &closeOnce2
	}

	probed, err := reg.ProbeHarnesses(ctx, core.ProbeRequest{HarnessIDs: subset})
	if err != nil {
		t.Fatalf("ProbeHarnesses concurrent barrier failed: %v", err)
	}
	if len(probed.Items) != 2 || probed.Items[0].HarnessID != sse.HarnessAgy || probed.Items[1].HarnessID != sse.HarnessNative {
		t.Fatalf("ProbeHarnesses did not preserve requested order: %+v", probed.Items)
	}
	for _, id := range subset {
		if got := runners[id].freshCalls.Load(); got != 1 {
			t.Fatalf("expected ProbeHarnesses to invoke ProbeFresh on %s once, got %d", id, got)
		}
	}
}

type captureRunRequestRunner struct {
	harness.NativeProbeAdapter
	mu      sync.Mutex
	lastReq core.RunRequest
}

func (r *captureRunRequestRunner) Start(_ context.Context, req core.RunRequest) (core.RunHandle, error) {
	r.mu.Lock()
	r.lastReq = req
	r.mu.Unlock()
	h := &blockingTestRunHandle{runID: req.RunID, releaseCh: make(chan struct{})}
	close(h.releaseCh)
	return h, nil
}

func TestNativeProbeAdapterUnwiredAndSessionRunnerBridgeForwarding(t *testing.T) {
	ctx := context.Background()

	// 1. Unwired NativeProbeAdapter must report Healthy=false, Authenticated=false, PromptSuggestions=false.
	probe, err := harness.NewNativeProbeAdapter(nil).Probe(ctx)
	if err != nil {
		t.Fatalf("NativeProbeAdapter.Probe: %v", err)
	}
	if probe.Healthy || probe.Authenticated == nil || *probe.Authenticated {
		t.Fatalf("unwired NativeProbeAdapter must report Healthy=false and Authenticated=false, got %+v", probe)
	}
	if probe.Capabilities.PromptSuggestions {
		t.Fatalf("NativeProbeAdapter must align PromptSuggestions=false with NativeAdapter")
	}

	// 2. SessionRunnerBridge forwards SystemPrompt, FallbackModel, BoundaryRoots, AllowFullAccess.
	capRunner := &captureRunRequestRunner{}
	reg := harness.NewRegistry(harness.RegistryOptions{Native: capRunner})
	defer func() { _ = reg.Close() }()

	bridge := &harness.SessionRunnerBridge{Registry: reg}
	h, err := bridge.StartRun(ctx, scheduler.RunExecRequest{
		RunID:           "run_bridge_fwd",
		SessionID:       "sess_bridge_fwd",
		BotID:           "bot_1",
		HarnessID:       sse.HarnessNative,
		Model:           "kimi-k3.1-pro",
		FallbackModel:   "kimi-k3",
		SystemPrompt:    "Be concise.",
		CWD:             "/workspace/repo",
		BoundaryRoots:   []string{"/workspace/repo", "/workspace/shared"},
		AllowFullAccess: true,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	_, _ = h.Wait(ctx)

	capRunner.mu.Lock()
	got := capRunner.lastReq
	capRunner.mu.Unlock()
	if got.FallbackModel != "kimi-k3" || got.SystemPrompt != "Be concise." {
		t.Fatalf("expected FallbackModel and SystemPrompt forwarded, got %+v", got)
	}
	if !got.Boundary.AllowFullAccess || len(got.Boundary.Roots) != 2 {
		t.Fatalf("expected Boundary roots and AllowFullAccess forwarded, got %+v", got.Boundary)
	}

	// 3. SessionRunnerBridge forwards EffortExplicit faithfully from scheduler.ResolveEffectiveConfig.
	modelStr := "claude-sonnet-5-5-high"
	botRow := &model.Bot{DefaultEffort: "medium"}
	implicitEff := scheduler.ResolveEffectiveConfig(&model.Session{ModelOverride: &modelStr}, botRow)
	hImp, err := bridge.StartRun(ctx, scheduler.RunExecRequest{
		RunID:          "run_eff_implicit",
		SessionID:      "sess_eff_implicit",
		BotID:          "bot_1",
		HarnessID:      sse.HarnessNative,
		Model:          *implicitEff.Model,
		Effort:         implicitEff.Effort,
		EffortExplicit: implicitEff.EffortExplicit,
	})
	if err != nil {
		t.Fatalf("StartRun implicit effort: %v", err)
	}
	_, _ = hImp.Wait(ctx)
	capRunner.mu.Lock()
	gotImp := capRunner.lastReq
	capRunner.mu.Unlock()
	if gotImp.Effort != "medium" || gotImp.EffortExplicit {
		t.Fatalf("expected Effort=medium EffortExplicit=false, got (%q, %v)", gotImp.Effort, gotImp.EffortExplicit)
	}

	lowStr := "low"
	explicitEff := scheduler.ResolveEffectiveConfig(&model.Session{ModelOverride: &modelStr, EffortOverride: &lowStr}, botRow)
	hExp, err := bridge.StartRun(ctx, scheduler.RunExecRequest{
		RunID:          "run_eff_explicit",
		SessionID:      "sess_eff_explicit",
		BotID:          "bot_1",
		HarnessID:      sse.HarnessNative,
		Model:          *explicitEff.Model,
		Effort:         explicitEff.Effort,
		EffortExplicit: explicitEff.EffortExplicit,
	})
	if err != nil {
		t.Fatalf("StartRun explicit effort: %v", err)
	}
	_, _ = hExp.Wait(ctx)
	capRunner.mu.Lock()
	gotExp := capRunner.lastReq
	capRunner.mu.Unlock()
	if gotExp.Effort != "low" || !gotExp.EffortExplicit {
		t.Fatalf("expected Effort=low EffortExplicit=true, got (%q, %v)", gotExp.Effort, gotExp.EffortExplicit)
	}
}

func TestAgyLoadSessionFailsOnAuthErrorAndFallsBackOnlyOnNotFound(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	oldRef := "acp_expired_1"

	// 1. Non-not-found error (auth) fails the run instead of silently starting a fresh session.
	authAdapter := hagy.NewAdapter(hagy.Options{
		Binary:           "agy",
		CmdFactory:       helperCmdFactory("agy-load-auth-err"),
		DisableLiveProbe: true,
		StopGrace:        100 * time.Millisecond,
	})
	defer func() { _ = authAdapter.Close() }()

	hAuth, err := authAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_agy_load_auth",
		SessionID:  "sess_agy_load_auth",
		HarnessRef: &oldRef,
		Inputs:     []scheduler.RunInputItem{{Text: "hello"}},
		Boundary:   core.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("Agy Start auth test: %v", err)
	}
	outAuth, err := hAuth.Wait(ctx)
	if err != nil || outAuth.Status != scheduler.RunStatusFailed {
		t.Fatalf("expected failed run on session/load auth error, got out=%+v err=%v", outAuth, err)
	}

	// 2. Not-found error falls back to session/new and emits EventSystemNotice.
	bus := sse.NewEventBus(sse.BusOptions{})
	defer bus.Close()
	sub, err := bus.Subscribe("sess_agy_load_nf", "")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Close()

	nfAdapter := hagy.NewAdapter(hagy.Options{
		Binary:           "agy",
		CmdFactory:       helperCmdFactory("agy-load-not-found"),
		DisableLiveProbe: true,
		StopGrace:        100 * time.Millisecond,
	})
	defer func() { _ = nfAdapter.Close() }()

	hNF, err := nfAdapter.Start(ctx, core.RunRequest{
		RunID:      "run_agy_load_nf",
		SessionID:  "sess_agy_load_nf",
		HarnessRef: &oldRef,
		Inputs:     []scheduler.RunInputItem{{Text: "hello"}},
		Boundary:   core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink:  &core.SessionBusSink{Bus: bus},
	})
	if err != nil {
		t.Fatalf("Agy Start not-found test: %v", err)
	}
	outNF, err := hNF.Wait(ctx)
	if err != nil || outNF.Status != scheduler.RunStatusCompleted || outNF.AssistantText != "fresh-agy-ok" {
		t.Fatalf("expected fallback completion on session/load not-found, got out=%+v err=%v", outNF, err)
	}
	if outNF.HarnessRef == nil || *outNF.HarnessRef != "acp_fresh_fallback" {
		t.Fatalf("expected new HarnessRef acp_fresh_fallback, got %v", outNF.HarnessRef)
	}
	sawNotice := false
	drainCtx, drainCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer drainCancel()
	for {
		item, ok := sub.Next(drainCtx)
		if !ok {
			break
		}
		if item.Event != nil && item.Event.Event == sse.EventSystemNotice && strings.Contains(string(item.Event.Payload), "HARNESS_SESSION_RECREATED") {
			sawNotice = true
			break
		}
	}
	if !sawNotice {
		t.Fatalf("expected EventSystemNotice with HARNESS_SESSION_RECREATED")
	}
}

// TestAgyQuotaPollerSingleflightFirstCallerCancelDoesNotBreakSibling verifies
// that cancelling the first caller's context in a coalesced singleflight fetch
// unblocks the first caller immediately with context.Canceled while allowing
// the detached shared probe to succeed for a concurrent second waiter without
// triggering spurious backoff.
func TestAgyQuotaPollerSingleflightFirstCallerCancelDoesNotBreakSibling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		probeStarted := make(chan struct{})
		releaseProbe := make(chan struct{})
		var probeCalls atomic.Int32
		var probeSawCancel atomic.Bool

		poller := hagy.NewQuotaPoller(hagy.QuotaOptions{
			ProbeFunc: func(probeCtx context.Context) ([]byte, error) {
				probeCalls.Add(1)
				close(probeStarted)
				select {
				case <-releaseProbe:
				case <-probeCtx.Done():
					probeSawCancel.Store(true)
					return nil, probeCtx.Err()
				}
				return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"AGY","buckets":[{"id":"b1","name":"5h","window":"5h","remaining_fraction":0.75}]}]}}}`), nil
			},
		})

		ctx1, cancel1 := context.WithCancel(context.Background())
		defer cancel1()
		ctx2 := context.Background()

		errCh1 := make(chan error, 1)
		go func() {
			_, err := poller.Get(ctx1)
			errCh1 <- err
		}()
		<-probeStarted

		type getRes struct {
			snap hagy.QuotaSnapshot
			err  error
		}
		resCh2 := make(chan getRes, 1)
		go func() {
			snap, err := poller.Get(ctx2)
			resCh2 <- getRes{snap: snap, err: err}
		}()

		// Wait until caller 2 is parked waiting on the same singleflight group.
		synctest.Wait()

		// Cancel caller 1: caller 1 must abort immediately, but the shared probe
		// must remain alive for caller 2.
		cancel1()
		synctest.Wait()

		select {
		case err1 := <-errCh1:
			if !errors.Is(err1, context.Canceled) {
				t.Fatalf("expected caller 1 context.Canceled, got %v", err1)
			}
		default:
			t.Fatal("expected caller 1 to unblock immediately on cancel")
		}
		if probeSawCancel.Load() {
			t.Fatal("expected detached singleflight probe context NOT to be cancelled by caller 1")
		}

		// Release the shared probe: caller 2 must receive the fresh OK snapshot.
		close(releaseProbe)
		synctest.Wait()

		res2 := <-resCh2
		if res2.err != nil {
			t.Fatalf("expected caller 2 to succeed, got err=%v", res2.err)
		}
		if res2.snap.Status != hagy.QuotaStatusOK || len(res2.snap.Buckets) != 1 || res2.snap.Buckets[0].UsedPercent != 25 {
			t.Fatalf("unexpected caller 2 snapshot: %+v", res2.snap)
		}
		if got := probeCalls.Load(); got != 1 {
			t.Fatalf("expected single coalesced probe call, got %d", got)
		}
	})
}

func TestAgyLoadSessionSuppressesHistoryReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	sink := newCapturingSink(nil)
	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp-load-replay"),
	})
	defer func() { _ = adapter.Close() }()

	ref := "acp_hist_sess_1"
	h, err := adapter.Start(ctx, core.RunRequest{
		RunID:      "run_load_replay",
		SessionID:  "sess_load_replay",
		HarnessRef: &ref,
		Inputs:     []scheduler.RunInputItem{{Text: "retry"}},
		Boundary:   core.ExecutionBoundary{CWD: t.TempDir()},
		EventSink:  sink,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	out, err := h.Wait(ctx)
	if err != nil || out.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait failed: out=%+v err=%v", out, err)
	}
	if out.AssistantText != "FRESH_TURN_2_REPLY" {
		t.Fatalf("expected only fresh turn 2 reply without historical replay, got %q", out.AssistantText)
	}
	for _, ev := range sink.snapshot() {
		payload := string(ev.Payload)
		if strings.Contains(payload, "HISTORICAL_") || strings.Contains(payload, "old_tool") {
			t.Fatalf("historical replay leaked into live SSE event %s: %s", ev.EventType, payload)
		}
	}
}

func TestAgyApprovalDynamicOptionIDAndPhasedItemIndex(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adapter := hagy.NewAdapter(hagy.Options{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp-perm-options"),
	})
	defer func() { _ = adapter.Close() }()

	cwd := t.TempDir()
	// 1. Approve path selects advertised optionId="allow" and increments item_index across tool boundary.
	sinkApprove := newCapturingSink(nil)
	hAllow, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_opt_allow",
		SessionID:      "sess_opt_allow",
		PermissionMode: permission.ModeFullAccess,
		Inputs:         []scheduler.RunInputItem{{Text: "approve"}},
		Boundary:       core.ExecutionBoundary{CWD: cwd},
		EventSink:      sinkApprove,
		Approval:       &core.PermissionApprovalBridge{},
	})
	if err != nil {
		t.Fatalf("Start allow: %v", err)
	}
	outAllow, err := hAllow.Wait(ctx)
	if err != nil || outAllow.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait allow: out=%+v err=%v", outAllow, err)
	}
	if !strings.Contains(outAllow.AssistantText, `"optionId":"allow"`) {
		t.Fatalf("expected dynamic optionId=allow in ACP response, got %q", outAllow.AssistantText)
	}

	var gotDeltaPhases []struct {
		ev    sse.EventType
		delta string
		idx   int
	}
	for _, ev := range sinkApprove.snapshot() {
		if ev.EventType != sse.EventTextDelta && ev.EventType != sse.EventThinkingDelta {
			continue
		}
		var p core.DeltaEventPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			t.Fatalf("unmarshal delta payload: %v", err)
		}
		gotDeltaPhases = append(gotDeltaPhases, struct {
			ev    sse.EventType
			delta string
			idx   int
		}{ev: ev.EventType, delta: p.Delta, idx: p.ItemIndex})
	}
	if len(gotDeltaPhases) < 4 {
		t.Fatalf("expected >=4 delta events across 2 phases, got %+v", gotDeltaPhases)
	}
	if gotDeltaPhases[0].idx != 0 || gotDeltaPhases[1].idx != 0 {
		t.Fatalf("expected pre-tool deltas at item_index=0, got %+v", gotDeltaPhases[:2])
	}
	if gotDeltaPhases[2].idx != 1 || gotDeltaPhases[3].idx != 1 {
		t.Fatalf("expected post-tool deltas at item_index=1, got %+v", gotDeltaPhases[2:4])
	}

	// 2. Deny path selects advertised reject_once optionId="deny".
	denyBridge := &core.PermissionApprovalBridge{
		Engine: permission.NewEngine(nil, nil),
		InteractiveApprover: func(_ context.Context, _ core.ApprovalRequest) (core.ApprovalDecision, error) {
			return core.ApprovalDecision{Approved: false, Reason: "blocked"}, nil
		},
	}
	hDeny, err := adapter.Start(ctx, core.RunRequest{
		RunID:          "run_opt_deny",
		SessionID:      "sess_opt_deny",
		PermissionMode: permission.ModeAsk,
		Inputs:         []scheduler.RunInputItem{{Text: "deny"}},
		Boundary:       core.ExecutionBoundary{CWD: cwd},
		Approval:       denyBridge,
	})
	if err != nil {
		t.Fatalf("Start deny: %v", err)
	}
	outDeny, err := hDeny.Wait(ctx)
	if err != nil || outDeny.Status != scheduler.RunStatusCompleted {
		t.Fatalf("Wait deny: out=%+v err=%v", outDeny, err)
	}
	if !strings.Contains(outDeny.AssistantText, `"optionId":"deny"`) {
		t.Fatalf("expected dynamic reject optionId=deny in ACP response, got %q", outDeny.AssistantText)
	}
}
