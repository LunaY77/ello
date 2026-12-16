package harness

import (
	"context"
	"fmt"
	"os"
	"strings"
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
	binary               string
	homeDir              string
	cmdFactory           CommandFactory
	versionProber        VersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	rpcTimeout           time.Duration
	redactor             *eventbus.SecretRedactor
	clock                func() time.Time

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
	redactor := defaultRedactor(opts.Redactor)
	breaker := NewAgyCircuitBreaker(opts.Clock)

	adapter := &AgyAdapter{
		binary:               bin,
		homeDir:              opts.HomeDir,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		rpcTimeout:           rpcTimeout,
		redactor:             redactor,
		clock:                opts.Clock,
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

// Probe inspects local `agy` CLI availability, version, auth state, folded
// model families, and ToS circuit-breaker status.
func (a *AgyAdapter) Probe(ctx context.Context) (ProbeResult, error) {
	installed, ver := a.versionProber(ctx, a.binary)
	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if installed && ver != "" && VersionIsBelow(ver, MinAgyVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("AGY CLI %s is below recommended minimum %s.", ver, MinAgyVersion)
		upgradeHint = &hint
	}
	breakerSnap := a.Breaker.Snapshot()
	healthy := installed && breakerSnap.State == "closed"
	models := FoldAgyModelFamilies(DefaultAgyModels)
	for i := range models {
		models[i].Available = healthy && models[i].Available
		models[i].CLIVersion = cliVer
		models[i].UpgradeHint = upgradeHint
	}
	var authBool *bool
	authStatus := a.SignIn.Status()
	if authStatus.Authenticated != nil {
		v := *authStatus.Authenticated
		authBool = &v
	} else if authStatus.Flow != nil && authStatus.Flow.Phase == AgySignInSignedIn {
		t := true
		authBool = &t
	}
	authMode := AuthModeUnknown
	if installed {
		authMode = AuthModePersonalSubscription
	}
	return ProbeResult{
		HarnessID:        session.HarnessAgy,
		Installed:        installed,
		Healthy:          healthy,
		Authenticated:    authBool,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     a.Capabilities(),
		Models:           models,
		ProviderCommands: DefaultAgyCommands,
		SkillRoots:       []string{},
		CircuitBreaker:   breakerSnap,
		ProbedAt:         nowISO(a.clock),
	}, nil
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
