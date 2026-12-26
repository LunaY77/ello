// Package codex bridges Ello runs to `codex app-server` over bidirectional
// JSON-RPC 2.0 NDJSON stdio with proc.TreeGuard process-tree isolation,
// interactive approval RPCs, live turn steering, read-only `config.toml` +
// live `model/list` RPC discovery, and SecretRedactor scrubbing.
package codex

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// Options configures a Codex Adapter instance.
type Options struct {
	Binary               string
	CmdFactory           core.CommandFactory
	VersionProber        core.VersionProber
	DefaultContextWindow int64
	StopGrace            time.Duration
	RPCTimeout           time.Duration
	JournalCoordinator   *sessjournal.Coordinator
	Redactor             *eventbus.SecretRedactor
	Clock                func() time.Time
	ConfigDir            string              // Optional override for $CODEX_HOME / ~/.codex (used for read-only isolation in tests).
	LookupEnv            func(string) string // Optional env lookup override for isolated unit tests.
	EnableLiveDiscovery  *bool               // Optional toggle for spawning short-lived `codex app-server` model/list discovery.
	DiscoveryTimeout     time.Duration       // Bounded timeout for live RPC model discovery (default 8s).
	DiscoveryCacheTTL    time.Duration       // In-memory cache TTL for discovered models (default 60s).
}

// Adapter bridges Ello runs to `codex app-server` over bidirectional JSON-RPC
// 2.0 stdio with TreeGuard process-tree isolation, approval RPCs, and
// SecretRedactor scrubbing.
type Adapter struct {
	binary               string
	cmdFactory           core.CommandFactory
	versionProber        core.VersionProber
	detailedProber       core.DetailedVersionProber
	defaultContextWindow int64
	stopGrace            time.Duration
	rpcTimeout           time.Duration
	journalCoord         *sessjournal.Coordinator
	redactor             *eventbus.SecretRedactor
	clock                func() time.Time
	configDir            string
	lookupEnv            func(string) string
	liveDiscovery        bool
	discoveryTimeout     time.Duration
	discoveryTTL         time.Duration

	discoveryMu    sync.Mutex
	discoveryCache codexDiscoveryCache
}

// NewAdapter constructs a Codex Adapter.
func NewAdapter(opts Options) *Adapter {
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		bin = "codex"
	}
	ctxWin := opts.DefaultContextWindow
	if ctxWin <= 0 {
		ctxWin = 400_000
	}
	grace := opts.StopGrace
	if grace <= 0 {
		grace = core.DefaultStopGrace
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = 20 * time.Second
	}
	var detailed core.DetailedVersionProber
	prober := opts.VersionProber
	liveDiscovery := opts.VersionProber == nil
	if opts.EnableLiveDiscovery != nil {
		liveDiscovery = *opts.EnableLiveDiscovery
	}
	if prober == nil {
		detailed = core.DefaultDetailedVersionProber(opts.CmdFactory)
		prober = core.DefaultVersionProber(opts.CmdFactory)
	}
	discoveryTimeout := opts.DiscoveryTimeout
	if discoveryTimeout <= 0 {
		discoveryTimeout = defaultCodexDiscoveryTimeout
	}
	discoveryTTL := opts.DiscoveryCacheTTL
	if discoveryTTL <= 0 {
		discoveryTTL = defaultCodexDiscoveryCacheTTL
	}
	return &Adapter{
		binary:               bin,
		cmdFactory:           opts.CmdFactory,
		versionProber:        prober,
		detailedProber:       detailed,
		defaultContextWindow: ctxWin,
		stopGrace:            grace,
		rpcTimeout:           rpcTimeout,
		journalCoord:         opts.JournalCoordinator,
		redactor:             core.DefaultRedactor(opts.Redactor),
		clock:                opts.Clock,
		configDir:            opts.ConfigDir,
		lookupEnv:            opts.LookupEnv,
		liveDiscovery:        liveDiscovery,
		discoveryTimeout:     discoveryTimeout,
		discoveryTTL:         discoveryTTL,
	}
}

// ID returns session.HarnessCodex.
func (a *Adapter) ID() sse.HarnessID {
	return sse.HarnessCodex
}

// Capabilities declares Codex app-server's runtime capabilities.
func (a *Adapter) Capabilities() core.Capabilities {
	return core.Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             true,
		MidRunModelSwitch:     false,
		NativeForkAtHead:      true,
		NativeForkAnyNode:     false,
		NativeRewindAnyNode:   true,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: false,
		PromptSuggestions:     false,
		SupportsSmartAuto:     true,
	}
}

// Probe inspects local `codex` CLI availability, version, auth mode, and
// dynamically discovered model schemas from `codex app-server` (`model/list`)
// and local `$CODEX_HOME` / `~/.codex` configuration. Local config files are
// always read fresh while successful live RPC results are cached for
// DiscoveryCacheTTL until config.toml changes or the TTL expires.
func (a *Adapter) Probe(ctx context.Context) (core.ProbeResult, error) {
	return a.probeWithRefresh(ctx, false)
}

// ProbeFresh bypasses the in-memory RPC model cache and forces a live
// `codex app-server` discovery probe alongside fresh local config reads.
func (a *Adapter) ProbeFresh(ctx context.Context) (core.ProbeResult, error) {
	return a.probeWithRefresh(ctx, true)
}

func (a *Adapter) probeWithRefresh(ctx context.Context, forceRPC bool) (core.ProbeResult, error) {
	var outcome core.VersionProbeOutcome
	if a.detailedProber != nil {
		outcome = a.detailedProber(ctx, a.binary)
	} else {
		installed, ver := a.versionProber(ctx, a.binary)
		outcome = core.VersionProbeOutcome{Installed: installed, Healthy: installed, Version: ver}
	}
	models := a.discoverModels(ctx, outcome.Installed && outcome.Healthy, forceRPC)
	res := core.ProbeCLIHarness(ctx, core.CLIProbeSpec{
		HarnessID:       sse.HarnessCodex,
		DisplayName:     "Codex CLI",
		Binary:          a.binary,
		MinVersion:      MinCodexVersion,
		Capabilities:    a.Capabilities(),
		DefaultModels:   models,
		DefaultCommands: DefaultCodexCommands,
		DetailedProber: func(_ context.Context, _ string) core.VersionProbeOutcome {
			return outcome
		},
		Clock: a.clock,
	})
	if res.Installed {
		res.AuthMode = a.detectAuthMode()
	}
	return res, nil
}

// Start spawns `codex app-server`, runs the JSON-RPC handshake (`initialize` ->
// `initialized` -> `thread/start|thread/resume` -> `turn/start`), and returns
// a live RunHandle streaming notifications into req.EventSink.
func (a *Adapter) Start(ctx context.Context, req core.RunRequest) (core.RunHandle, error) {
	req.HarnessID = sse.HarnessCodex
	redactor := core.DefaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	env := core.FilterSubprocessEnv(core.BaseHostEnv(), req.Boundary.Env, req.Boundary.ExtraPass)
	mp, err := core.StartManagedProcess(ctx, a.cmdFactory, a.binary, []string{"app-server"}, req.Boundary.CWD, env)
	if err != nil {
		return nil, errno.HarnessExecutionError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	recorder := core.NewProcessJournalRecorder(ctx, core.ProcessJournalConfig{
		Coordinator: a.journalCoord,
		SessionID:   req.SessionID,
		RunID:       req.RunID,
		Model:       req.Model,
		Redactor:    redactor,
		EventSink:   req.EventSink,
		HarnessID:   sse.HarnessCodex,
	})

	h := &codexHandle{
		runID:         req.RunID,
		mp:            mp,
		req:           req,
		redactor:      redactor,
		recorder:      recorder,
		stopGrace:     a.stopGrace,
		rpcTimeout:    a.rpcTimeout,
		contextWindow: a.defaultContextWindow,
		turnDone:      make(chan struct{}),
		done:          make(chan struct{}),
	}
	h.rpc = core.NewJSONRPCClient(ctx, mp, h.handleServerRPC, h.handleNotification)

	if err := h.bootstrapTurn(ctx); err != nil {
		h.recorder.Discard()
		h.rpc.Close()
		_ = mp.ForceKill()
		<-h.rpc.Done()
		_, _ = mp.Wait()
		return nil, errno.HarnessExecutionError.WithMessage(redactor.RedactText(err.Error())).WithCause(err)
	}

	gopool.CtxGo(ctx, func() {
		h.waitLoop(ctx)
	})
	return h, nil
}

// Close releases adapter-level resources (no-op for stateless Adapter).
func (a *Adapter) Close() error {
	return nil
}
