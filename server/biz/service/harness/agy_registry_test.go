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

	"github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type fakeLoginProcess struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	doneCh  chan struct{}
	once    sync.Once
}

func newFakeLoginProcess() *fakeLoginProcess {
	pr, pw := io.Pipe()
	p := &fakeLoginProcess{pr: pr, pw: pw, doneCh: make(chan struct{})}
	go func() {
		_, _ = pw.Write([]byte("https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback\n"))
	}()
	return p
}

func (f *fakeLoginProcess) Stdout() io.Reader                                    { return f.pr }
func (f *fakeLoginProcess) WriteLine(_ []byte) error                             { return nil }
func (f *fakeLoginProcess) CloseStdin()                                          {}
func (f *fakeLoginProcess) StderrText() string                                   { return "" }
func (f *fakeLoginProcess) Wait() (int, error)                                   { <-f.doneCh; return 1, nil }
func (f *fakeLoginProcess) Terminate(_ context.Context, _ time.Duration) error   { return f.ForceKill() }
func (f *fakeLoginProcess) ForceKill() error {
	f.once.Do(func() {
		_ = f.pw.Close()
		close(f.doneCh)
	})
	return nil
}

func TestAgyGuardComplianceAndCircuitBreaker(t *testing.T) {
	// Honest clientInfo succeeds; spoofed Google/Antigravity names are rejected.
	info, err := harness.BuildAgyClientInfo("ello", "0.2.0")
	if err != nil || info["name"] != "ello" {
		t.Fatalf("BuildAgyClientInfo honest failed: info=%+v err=%v", info, err)
	}
	if _, err := harness.BuildAgyClientInfo("antigravity", "1.0"); !errors.Is(err, errno.InvalidRequest) {
		t.Fatalf("expected spoofed clientInfo rejection, got %v", err)
	}

	// Reject toolless API-proxy argv invocations.
	for _, bad := range [][]string{{"--tools="}, {"--tools", "none"}, {"--no-tools"}} {
		if err := harness.AssertNotToollessProxyArgv(bad); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("expected toolless argv %v rejection, got %v", bad, err)
		}
	}

	// SanitizeAgyACPEnv strips both DefaultDeniedEnvNames and AGY proxy overrides.
	env := harness.SanitizeAgyACPEnv([]string{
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
	cb := harness.NewAgyCircuitBreaker(time.Now)
	if err := cb.AssertClosed(); err != nil {
		t.Fatalf("new breaker should be closed: %v", err)
	}
	cb.Trip("Terms of Service violation", errno.TosViolation.Key, harness.AgyDefaultAppealURL)
	if err := cb.AssertClosed(); !errors.Is(err, errno.TosViolation) {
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
	adapter := harness.NewAgyAdapter(harness.AgyOptions{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = adapter.Close() }()

	h1, err := adapter.Start(ctx, harness.RunRequest{
		RunID:     "run_agy_1",
		SessionID: "sess_agy_1",
		Inputs:    []session.RunInputItem{{Text: "first prompt"}},
		Boundary:  harness.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("AGY Start #1: %v", err)
	}
	pid1 := h1.PID()
	out1, err := h1.Wait(ctx)
	if err != nil || out1.Status != session.RunStatusCompleted || out1.AssistantText != "AGY ACP answer" {
		t.Fatalf("AGY run #1 failed: out=%+v err=%v", out1, err)
	}

	h2, err := adapter.Start(ctx, harness.RunRequest{
		RunID:      "run_agy_2",
		SessionID:  "sess_agy_1",
		HarnessRef: out1.HarnessRef,
		Inputs:     []session.RunInputItem{{Text: "second prompt"}},
		Boundary:   harness.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("AGY Start #2: %v", err)
	}
	pid2 := h2.PID()
	out2, err := h2.Wait(ctx)
	if err != nil || out2.Status != session.RunStatusCompleted {
		t.Fatalf("AGY run #2 failed: out=%+v err=%v", out2, err)
	}
	if pid1 != pid2 {
		t.Fatalf("expected ACP pool to reuse subprocess PID %d, got %d", pid1, pid2)
	}

	// 2. ToS violation trips CircuitBreaker and blocks subsequent runs until Reset.
	tosAdapter := harness.NewAgyAdapter(harness.AgyOptions{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-acp-tos"),
		RPCTimeout: 5 * time.Second,
	})
	defer func() { _ = tosAdapter.Close() }()

	hToS, err := tosAdapter.Start(ctx, harness.RunRequest{
		RunID:     "run_agy_tos",
		SessionID: "sess_agy_tos",
		Inputs:    []session.RunInputItem{{Text: "trigger tos"}},
		Boundary:  harness.ExecutionBoundary{CWD: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("AGY ToS Start: %v", err)
	}
	outToS, _ := hToS.Wait(ctx)
	if outToS.Status != session.RunStatusFailed || !tosAdapter.Breaker.IsOpen() {
		t.Fatalf("expected ToS failure & open breaker, out=%+v open=%v", outToS, tosAdapter.Breaker.IsOpen())
	}
	if _, err := tosAdapter.Start(ctx, harness.RunRequest{RunID: "blocked", SessionID: "s"}); !errors.Is(err, errno.TosViolation) {
		t.Fatalf("expected blocked run with TosViolation, got %v", err)
	}

	// 3. Idle timeout eviction tested deterministically with Go 1.25 testing/synctest (zero real sleep).
	// Dial the real ACP subprocess OUTSIDE the synctest bubble so OS pipe readers do not block virtual clock advance.
	preDialed, err := harness.NewAgyACPClient(ctx, helperCmdFactory("agy-acp"), "agy", t.TempDir(), nil, 5*time.Second, 200*time.Millisecond)
	if err != nil {
		t.Fatalf("preDial ACP client: %v", err)
	}
	defer func() { _ = preDialed.Close() }()

	synctest.Test(t, func(t *testing.T) {
		pool := harness.NewAgyACPPool(harness.ACPPoolOptions{
			IdleTimeout: 5 * time.Minute,
			Clock:       time.Now,
			Dial: func(_ context.Context, _ harness.ACPPoolKey, _ string, _ []string) (*harness.AgyACPClient, error) {
				return preDialed, nil
			},
		})
		defer func() { _ = pool.Close() }()

		key := harness.ACPPoolKey{Binary: "agy", EnvHash: "abc"}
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

	// Validate URL allowlist & secret-free answer extraction.
	validURL, err := harness.ValidateAgyOAuthURL("https://accounts.google.com/o/oauth2/v2/auth?client_id=abc&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback")
	if err != nil || !strings.Contains(validURL, "accounts.google.com") {
		t.Fatalf("ValidateAgyOAuthURL valid failed: %v", err)
	}
	if _, err := harness.ValidateAgyOAuthURL("https://evil.example.com/o/oauth2/v2/auth"); err == nil {
		t.Fatalf("expected rejection of non-Google OAuth URL")
	}
	if _, err := harness.ValidateAgyOAuthURL("https://accounts.google.com/o/oauth2/v2/auth?redirect_uri=https://evil.com/cb"); err == nil {
		t.Fatalf("expected rejection of disallowed redirect_uri")
	}
	code, err := harness.ExtractAgyLoginAnswer("https://antigravity.google/oauth-callback?code=4/0ASecretOAuthCodeValue&scope=email")
	if err != nil || code != "4/0ASecretOAuthCodeValue" {
		t.Fatalf("ExtractAgyLoginAnswer failed: code=%q err=%v", code, err)
	}

	// Full OAuth login flow via Registry (HTTP-078/079/080): verify canonical JSON (SetEscapeHTML=false) & zero secret leakage.
	agy := harness.NewAgyAdapter(harness.AgyOptions{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-login-ok"),
	})
	reg := harness.NewRegistry(harness.RegistryOptions{AGY: agy})
	defer func() { _ = reg.Close() }()

	startSt, err := reg.StartAgyAuthLogin(ctx)
	if err != nil || startSt.State != harness.AgyAuthWaiting || startSt.AuthURL == nil {
		t.Fatalf("StartAgyAuthLogin expected waiting + URL, got %+v err=%v", startSt, err)
	}
	rawJSON, err := harness.MarshalCanonicalJSON(startSt)
	if err != nil || strings.Contains(string(rawJSON), `\u0026`) {
		t.Fatalf("expected unescaped '&' in canonical JSON, got %s", string(rawJSON))
	}

	secretCode := "4/0ASuperSecretOAuthCode999"
	doneSt, err := reg.CompleteAgyAuthLogin(ctx, harness.AgyAuthCompleteRequest{
		AttemptID: *startSt.AttemptID,
		Answer:    "https://antigravity.google/oauth-callback?code=" + secretCode,
	})
	if err != nil || doneSt.State != harness.AgyAuthSignedIn {
		t.Fatalf("CompleteAgyAuthLogin expected signed_in, got %+v err=%v", doneSt, err)
	}
	doneBytes, _ := json.Marshal(doneSt)
	if strings.Contains(string(doneBytes), secretCode) {
		t.Fatalf("OAuth secret code leaked in status response: %s", string(doneBytes))
	}
	if agy.Pool.LoginRevision() != 1 {
		t.Fatalf("expected ACP pool loginRevision bumped to 1 after sign-in, got %d", agy.Pool.LoginRevision())
	}

	// Cancel flow (HTTP-084).
	agyCancel := harness.NewAgyAdapter(harness.AgyOptions{
		Binary:     "agy",
		CmdFactory: helperCmdFactory("agy-login-hang"),
		StopGrace:  100 * time.Millisecond,
	})
	defer func() { _ = agyCancel.Close() }()
	if _, err := agyCancel.SignIn.Start(ctx); err != nil {
		t.Fatalf("Start for cancel: %v", err)
	}
	cancelSt, err := agyCancel.SignIn.Cancel(ctx)
	if err != nil || cancelSt.State != harness.AgyAuthCancelled {
		t.Fatalf("Cancel expected cancelled, got %+v err=%v", cancelSt, err)
	}

	// 5-minute OAuth deadline expiry verified deterministically via testing/synctest (zero OS pipe syscalls inside bubble).
	synctest.Test(t, func(t *testing.T) {
		mgr := harness.NewAgySignInManager(harness.AgySignInOptions{
			LaunchFunc: func(_ context.Context) (harness.LoginProcess, error) {
				return newFakeLoginProcess(), nil
			},
			Timeout: 5 * time.Minute,
			Clock:   time.Now,
		})
		defer func() { _ = mgr.Close() }()

		st, err := mgr.Start(context.Background())
		if err != nil || st.State != harness.AgyAuthWaiting {
			t.Fatalf("mgr.Start expected waiting, got %+v err=%v", st, err)
		}
		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()

		if st := mgr.Status(); st.State != harness.AgyAuthExpired {
			t.Fatalf("expected expired state after 5m, got %+v", st)
		}
	})
}

func TestAgyQuotaPollerDebounceStaleBackoffAndBillingGuardSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		breaker := harness.NewAgyCircuitBreaker(time.Now)
		var calls atomic.Int32
		var loginRev atomic.Int64
		var mode atomic.Value
		mode.Store("ok")

		poller := harness.NewAgyQuotaPoller(harness.AgyQuotaOptions{
			Breaker:         breaker,
			LoginRevisionFn: loginRev.Load,
			Clock:           time.Now,
			ProbeFunc: func(_ context.Context) ([]byte, error) {
				calls.Add(1)
				switch mode.Load().(string) {
				case "ok":
					return []byte(`{"buckets":[{"group_key":"gemini-pro","label":"Gemini 3 Pro","remaining_fraction":0.8,"reset_at":"2026-12-16T00:00:00Z"}]}`), nil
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
		if _, err := poller.Refresh(ctx); !errors.Is(err, errno.TosViolation) {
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
	agy := harness.NewAgyAdapter(harness.AgyOptions{
		Binary:        "agy",
		VersionProber: mockProber,
		QuotaProbeFunc: func(_ context.Context) ([]byte, error) {
			return []byte(`{"buckets":[{"group_key":"gemini-pro","label":"Gemini 3 Pro","remaining_fraction":0.6}]}`), nil
		},
	})
	reg := harness.NewRegistry(harness.RegistryOptions{
		Claude: harness.NewClaudeAdapter(harness.ClaudeOptions{VersionProber: mockProber}),
		Codex:  harness.NewCodexAdapter(harness.CodexOptions{VersionProber: mockProber}),
		AGY:    agy,
	})
	defer func() { _ = reg.Close() }()

	// HTTP-076: ListHarnesses returns all 4 canonical harnesses.
	listed, err := reg.ListHarnesses(ctx)
	if err != nil || len(listed.Items) != 4 {
		t.Fatalf("ListHarnesses expected 4 harnesses, got %d err=%v", len(listed.Items), err)
	}

	// HTTP-077: Targeted ProbeHarnesses.
	probed, err := reg.ProbeHarnesses(ctx, harness.ProbeRequest{
		HarnessIDs: []session.HarnessID{session.HarnessClaude, session.HarnessAgy},
	})
	if err != nil || len(probed.Items) != 2 {
		t.Fatalf("ProbeHarnesses expected 2 items, got %d err=%v", len(probed.Items), err)
	}

	// HTTP-081: Circuit breaker reset via Registry.
	agy.Breaker.Trip("test trip", errno.TosViolation.Key, harness.AgyDefaultAppealURL)
	resetSnap, err := reg.ResetAgyCircuitBreaker(ctx)
	if err != nil || resetSnap.State != "closed" {
		t.Fatalf("ResetAgyCircuitBreaker failed: snap=%+v err=%v", resetSnap, err)
	}

	// HTTP-082 & HTTP-083 & session.UsageService QuotaForUsage bridge.
	qSnap, err := reg.GetAgyQuota(ctx)
	if err != nil || qSnap.Status != "ok" || len(qSnap.Buckets) != 1 {
		t.Fatalf("GetAgyQuota failed: %+v err=%v", qSnap, err)
	}
	usageQuota := reg.QuotaForUsage(ctx)
	if usageQuota == nil || len(usageQuota.Buckets) != 1 || usageQuota.Buckets[0].UsedPercent != 40 {
		t.Fatalf("QuotaForUsage expected 40%% used, got %+v", usageQuota)
	}
}
