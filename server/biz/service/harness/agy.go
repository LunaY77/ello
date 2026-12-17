package harness

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// AgyOptions configures an AgyAdapter instance.
type AgyOptions struct {
	Binary               string
	HomeDir              string
	CmdFactory           CommandFactory
	VersionProber        VersionProber
	QuotaProbeFunc       AgyUsageProbeFunc
	DisableLiveProbe     bool
	DefaultContextWindow int64
	StopGrace            time.Duration
	RPCTimeout           time.Duration
	PoolIdleTimeout      time.Duration
	PoolMaxClients       int
	LoginTimeout         time.Duration
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
}

// AgyAdapter bridges Ello runs to Google Antigravity (`agy --acp`) with pooled
// ACP processes, Google OAuth sign-in state machine, ToS circuit breaker, and
// zero-billing `/usage` quota polling.
type AgyAdapter struct {
	binary                  string
	homeDir                 string
	cmdFactory              CommandFactory
	versionProber           VersionProber
	liveProbeEnabled        bool
	defaultContextWindow    int64
	stopGrace               time.Duration
	rpcTimeout              time.Duration
	redactor                *eventbus.SecretRedactor
	clock                   func() time.Time
	probeCache              *agyProbeCache
	hookMu                  sync.Mutex
	onProbeCacheInvalidated func()

	Breaker *AgyCircuitBreaker
	Pool    *AgyACPPool
	SignIn  *AgySignInManager
	Quota   *AgyQuotaPoller
}

// NewAgyAdapter constructs a fully wired AgyAdapter.
func NewAgyAdapter(opts AgyOptions) *AgyAdapter {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "agy"
	}
	ctxWin := opts.DefaultContextWindow
	if ctxWin <= 0 {
		ctxWin = 1_000_000
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = defaultStopGrace
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = defaultAgyACPRPTimeout
	}
	prober := opts.VersionProber
	if prober == nil {
		prober = DefaultVersionProber(opts.CmdFactory)
	}
	// Enable isolated ACP model discovery in production (VersionProber == nil)
	// or whenever a custom CmdFactory is injected; skip only when explicitly
	// disabled or when unit tests stub VersionProber without a CmdFactory.
	liveProbeEnabled := !opts.DisableLiveProbe && (opts.VersionProber == nil || opts.CmdFactory != nil)
	redactor := defaultRedactor(opts.Redactor)
	breaker := NewAgyCircuitBreaker(opts.Clock)

	adapter := &AgyAdapter{
		binary:               bin,
		homeDir:              opts.HomeDir,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		liveProbeEnabled:     liveProbeEnabled,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		rpcTimeout:           rpcTimeout,
		redactor:             redactor,
		clock:                opts.Clock,
		probeCache:           newAgyProbeCache(),
		Breaker:              breaker,
	}

	adapter.Pool = NewAgyACPPool(ACPPoolOptions{
		IdleTimeout: opts.PoolIdleTimeout,
		MaxClients:  opts.PoolMaxClients,
		Clock:       opts.Clock,
		Dial: func(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*AgyACPClient, error) {
			return NewAgyACPClient(ctx, opts.CmdFactory, key.Binary, cwd, env, rpcTimeout, grace)
		},
	})

	adapter.Quota = NewAgyQuotaPoller(AgyQuotaOptions{
		Binary:          bin,
		CmdFactory:      opts.CmdFactory,
		ProbeFunc:       opts.QuotaProbeFunc,
		Breaker:         breaker,
		LoginRevisionFn: adapter.Pool.LoginRevision,
		Redactor:        redactor,
		Clock:           opts.Clock,
	})

	adapter.SignIn = NewAgySignInManager(AgySignInOptions{
		Binary:     bin,
		CmdFactory: opts.CmdFactory,
		Timeout:    opts.LoginTimeout,
		StopGrace:  grace,
		Clock:      opts.Clock,
		Redactor:   redactor,
		Breaker:    breaker,
		OnSignedIn: func() {
			adapter.Pool.EvictAll(true)
			adapter.Quota.InvalidateOnSignIn()
			// Clears both the 60s ACP discovery cache and any bound Registry entry.
			adapter.InvalidateProbeCache()
		},
	})

	return adapter
}

// ID returns session.HarnessAgy.
func (a *AgyAdapter) ID() session.HarnessID {
	return session.HarnessAgy
}

// Capabilities declares AGY ACP's runtime capabilities.
func (a *AgyAdapter) Capabilities() Capabilities {
	return Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             false,
		MidRunModelSwitch:     false,
		NativeForkAtHead:      false,
		NativeForkAnyNode:     false,
		NativeRewindAnyNode:   false,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: false,
		PromptSuggestions:     false,
		SupportsSmartAuto:     true,
	}
}

// Probe inspects local `agy` CLI availability, version, auth state, dynamically
// discovered & folded model families (cached for 60s), and ToS circuit-breaker status.
func (a *AgyAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	return a.probeWithRefresh(ctx, false)
}

// ProbeFresh forces a fresh AGY probe bypassing the 60s discovery cache.
func (a *AgyAdapter) ProbeFresh(ctx context.Context) (ProbeResult, error) {
	return a.probeWithRefresh(ctx, true)
}

// InvalidateProbeCache clears any cached dynamic AGY model discovery snapshot
// and notifies any bound Registry to evict its cached AGY ProbeResult.
func (a *AgyAdapter) InvalidateProbeCache() {
	if a.probeCache != nil {
		a.probeCache.invalidate()
	}
	a.hookMu.Lock()
	hook := a.onProbeCacheInvalidated
	a.hookMu.Unlock()
	if hook != nil {
		hook()
	}
}

func (a *AgyAdapter) setProbeCacheInvalidatedHook(fn func()) {
	a.hookMu.Lock()
	a.onProbeCacheInvalidated = fn
	a.hookMu.Unlock()
}

// Start acquires a pooled `agy acp` client (after asserting the ToS circuit
// breaker is closed), initializes or resumes the ACP session, and streams
// updates into req.EventSink via gopool.CtxGo.
func (a *AgyAdapter) Start(ctx context.Context, req RunRequest) (RunHandle, error) {
	if err := a.Breaker.AssertClosed(); err != nil {
		return nil, err
	}
	req.HarnessID = session.HarnessAgy
	redactor := defaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := SanitizeAgyACPEnvWithExtraPass(baseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	key := a.buildPoolKey(env)
	client, err := a.Pool.Acquire(ctx, key, req.Boundary.CWD, env)
	if err != nil {
		return nil, a.classifyAndMaybeTrip(redactor.RedactText(err.Error()), err)
	}

	h := &agyHandle{
		runID:         req.RunID,
		adapter:       a,
		poolKey:       key,
		client:        client,
		req:           req,
		redactor:      redactor,
		contextWindow: a.defaultContextWindow,
		done:          make(chan struct{}),
	}

	gopool.CtxGo(ctx, func() {
		h.execute(ctx)
	})
	return h, nil
}

// Close shuts down the AGY sign-in manager and ACP pool.
func (a *AgyAdapter) Close() error {
	_ = a.SignIn.Close()
	return a.Pool.Close()
}

func (a *AgyAdapter) buildPoolKey(env []string) ACPPoolKey {
	var mtimeNS int64
	if fi, err := os.Stat(a.binary); err == nil {
		mtimeNS = fi.ModTime().UnixNano()
	}
	return ACPPoolKey{
		Binary:        a.binary,
		BinaryMtimeNS: mtimeNS,
		EnvHash:       ComputeEnvHash(env),
		HomeDir:       a.homeDir,
		LoginRevision: a.Pool.LoginRevision(),
		SingleRun:     hasPerRunUniqueEnv(env),
	}
}

// hasPerRunUniqueEnv reports whether env contains per-run unique credentials or
// identifiers (ELLO_RUN_TOKEN / ELLO_RUN_ID) that prevent safe cross-run pool
// reuse and require immediate teardown upon Release.
func hasPerRunUniqueEnv(env []string) bool {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "ELLO_RUN_TOKEN", "ELLO_RUN_ID":
			return true
		}
	}
	return false
}

func (a *AgyAdapter) classifyAndMaybeTrip(text string, cause error) error {
	if match := DetectToSViolation(text); match != nil {
		a.Breaker.Trip(match.Reason, match.ErrorCode, match.AppealURL)
		a.Pool.EvictAll(false)
		return errno.TosViolation.WithMessage(match.Reason).WithCause(cause)
	}
	if classified := ClassifyAgyError(text); classified != nil {
		return classified.WithCause(cause)
	}
	return errno.HarnessProcessError.WithMessage(text).WithCause(cause)
}
