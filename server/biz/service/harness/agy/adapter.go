// Package agy bridges Ello runs to Google Antigravity (`agy acp`) with pooled
// ACP processes, Google OAuth sign-in state machine, ToS circuit breaker,
// isolated ACP model discovery & family folding, and zero-billing `/usage`
// quota polling.
//
// Concurrency invariants:
//   - AgyACPPool.mu guards entries, loginRevision, eviction counters, and idle
//     timers; client.Close() and dial() are NEVER invoked while holding pool.mu.
//   - agyHandle executes runs over a leased pooled AgyACPClient, detaching
//     session notification/approval routes and releasing the pool lease via
//     defer before signalling handle.done.
package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/gopkg/util/gopool"
	"golang.org/x/sync/singleflight"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/permission"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// Options configures an AGY Adapter instance.
type Options struct {
	Binary                    string
	HomeDir                   string
	SessionEnvDir             string
	IdleReactiveFlushDebounce time.Duration
	CmdFactory                core.CommandFactory
	VersionProber             core.VersionProber
	QuotaProbeFunc            UsageProbeFunc
	DisableLiveProbe          bool
	DefaultContextWindow      int64
	StopGrace                 time.Duration
	RPCTimeout                time.Duration
	PoolIdleTimeout           time.Duration
	PoolMaxClients            int
	LoginTimeout              time.Duration
	JournalCoordinator        *sessjournal.Coordinator
	Redactor                  *eventbus.SecretRedactor
	Clock                     func() time.Time
}

// Adapter bridges Ello runs to Google Antigravity (`agy acp`) with pooled ACP
// processes, Google OAuth sign-in state machine, ToS circuit breaker, and
// zero-billing `/usage` quota polling.
type Adapter struct {
	binary                    string
	homeDir                   string
	cmdFactory                core.CommandFactory
	versionProber             core.VersionProber
	detailedProber            core.DetailedVersionProber
	liveProbeEnabled          bool
	defaultContextWindow      int64
	stopGrace                 time.Duration
	rpcTimeout                time.Duration
	idleReactiveFlushDebounce time.Duration
	journalCoord              *sessjournal.Coordinator
	redactor                  *eventbus.SecretRedactor
	clock                     func() time.Time
	probeCache                *agyProbeCache
	probeSF                   singleflight.Group
	hookMu                    sync.Mutex
	onProbeCacheInvalidated   func()
	nativePromptSupported     *bool
	sessionAuth               *ACPSessionAuthManager
	idleRoutes                *agyIdleRouteManager
	activeMu                  sync.Mutex
	activeHandles             map[*agyHandle]struct{}
	sessionRevGen             map[string]uint64
	botRevGen                 map[string]uint64

	Breaker *CircuitBreaker
	Pool    *ACPPool
	SignIn  *SignInManager
	Quota   *QuotaPoller
}

// NewAdapter constructs a fully wired AGY Adapter.
func NewAdapter(opts Options) *Adapter {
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
		grace = core.DefaultStopGrace
	}
	rpcTimeout := opts.RPCTimeout
	if rpcTimeout <= 0 {
		rpcTimeout = defaultAgyACPRPTimeout
	}
	var detailed core.DetailedVersionProber
	prober := opts.VersionProber
	if prober == nil {
		detailed = core.DefaultDetailedVersionProber(opts.CmdFactory)
		prober = core.DefaultVersionProber(opts.CmdFactory)
	}
	disableLiveProbe := opts.DisableLiveProbe || (isLiveHarnessProbeDisabledByEnv() && opts.CmdFactory == nil)
	liveProbeEnabled := !disableLiveProbe && (opts.VersionProber == nil || opts.CmdFactory != nil)
	quotaDisabled := !liveProbeEnabled && opts.QuotaProbeFunc == nil && opts.CmdFactory == nil
	redactor := core.DefaultRedactor(opts.Redactor)
	breaker := NewCircuitBreaker(opts.Clock)

	adapter := &Adapter{
		binary:                    bin,
		homeDir:                   opts.HomeDir,
		cmdFactory:                opts.CmdFactory,
		versionProber:             prober,
		detailedProber:            detailed,
		liveProbeEnabled:          liveProbeEnabled,
		defaultContextWindow:      ctxWin,
		stopGrace:                 grace,
		rpcTimeout:                rpcTimeout,
		idleReactiveFlushDebounce: opts.IdleReactiveFlushDebounce,
		journalCoord:              opts.JournalCoordinator,
		redactor:                  redactor,
		clock:                     opts.Clock,
		probeCache:                newAgyProbeCache(),
		sessionAuth:               NewACPSessionAuthManager(opts.SessionEnvDir),
		idleRoutes:                newAGYIdleRouteManager(),
		activeHandles:             make(map[*agyHandle]struct{}),
		sessionRevGen:             make(map[string]uint64),
		botRevGen:                 make(map[string]uint64),
		Breaker:                   breaker,
	}

	adapter.Pool = NewACPPool(ACPPoolOptions{
		IdleTimeout: opts.PoolIdleTimeout,
		MaxClients:  opts.PoolMaxClients,
		Clock:       opts.Clock,
		Dial: func(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*ACPClient, error) {
			cl, err := NewACPClient(ctx, opts.CmdFactory, key.Binary, cwd, env, rpcTimeout, grace)
			if err == nil && cl != nil {
				adapter.recordNativePromptSupport(cl.SupportsNativeSystemPromptAppend())
				cl.SetOnClose(func(closedClient *ACPClient) {
					adapter.idleRoutes.detachByClient(closedClient)
					adapter.sessionAuth.RevokeByClient(closedClient)
				})
			}
			return cl, err
		},
	})

	adapter.Quota = NewQuotaPoller(QuotaOptions{
		Binary:     bin,
		CmdFactory: opts.CmdFactory,
		ProbeFunc:  opts.QuotaProbeFunc,
		SkipUnseededFn: func() bool {
			return adapter.shouldSkipUnseededAgyProbe(adapter.resolveAgyHomeDir())
		},
		Disabled:        quotaDisabled,
		Breaker:         breaker,
		LoginRevisionFn: adapter.Pool.LoginRevision,
		Redactor:        redactor,
		Clock:           opts.Clock,
	})

	adapter.SignIn = NewSignInManager(SignInOptions{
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
			adapter.InvalidateProbeCache()
		},
	})

	return adapter
}

// isLiveHarnessProbeDisabledByEnv reports whether
// ELLO_DISABLE_LIVE_HARNESS_PROBE is set to "1" or "true" (case-insensitive),
// suppressing live background AGY ACP discovery and `/usage` quota probes.
func isLiveHarnessProbeDisabledByEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ELLO_DISABLE_LIVE_HARNESS_PROBE"))) {
	case "1", "true":
		return true
	default:
		return false
	}
}

// ID returns session.HarnessAgy.
func (a *Adapter) ID() sse.HarnessID {
	return sse.HarnessAgy
}

// Capabilities declares AGY ACP's runtime capabilities.
func (a *Adapter) Capabilities() core.Capabilities {
	return core.Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             true,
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
func (a *Adapter) Probe(ctx context.Context) (core.ProbeResult, error) {
	return a.probeWithRefresh(ctx, false)
}

// ProbeFresh forces a fresh AGY probe bypassing the 60s discovery cache.
func (a *Adapter) ProbeFresh(ctx context.Context) (core.ProbeResult, error) {
	return a.probeWithRefresh(ctx, true)
}

// InvalidateProbeCache clears any cached dynamic AGY model discovery snapshot
// and notifies any bound Registry to evict its cached AGY ProbeResult.
func (a *Adapter) InvalidateProbeCache() {
	if a.probeCache != nil {
		a.probeCache.invalidate()
	}
	a.notifyProbeCacheInvalidated()
}

func (a *Adapter) notifyProbeCacheInvalidated() {
	a.hookMu.Lock()
	hook := a.onProbeCacheInvalidated
	a.hookMu.Unlock()
	if hook != nil {
		hook()
	}
}

// SetProbeCacheInvalidatedHook registers a callback invoked whenever the AGY
// discovery cache is invalidated (used by Registry to keep its cache in sync).
func (a *Adapter) SetProbeCacheInvalidatedHook(fn func()) {
	a.hookMu.Lock()
	a.onProbeCacheInvalidated = fn
	a.hookMu.Unlock()
}

func (a *Adapter) recordNativePromptSupport(supported bool) {
	a.hookMu.Lock()
	v := supported
	a.nativePromptSupported = &v
	a.hookMu.Unlock()
}

// UsesFallbackHostContext reports whether the most recently connected AGY ACP
// peer lacked `_meta.antigravity.systemPrompt.append` and therefore requires
// first-turn `<ello_host_context>` wire injection.
func (a *Adapter) UsesFallbackHostContext(_ context.Context) bool {
	if a == nil {
		return false
	}
	a.hookMu.Lock()
	ptr := a.nativePromptSupported
	a.hookMu.Unlock()
	return ptr != nil && !*ptr
}

// Start acquires a pooled `agy acp` client (after asserting the ToS circuit
// breaker is closed), initializes or resumes the ACP session, and streams
// updates into req.EventSink via gopool.CtxGo.
func (a *Adapter) Start(ctx context.Context, req core.RunRequest) (core.RunHandle, error) {
	if err := a.Breaker.AssertClosed(); err != nil {
		return nil, err
	}
	req.HarnessID = sse.HarnessAgy
	rawRequestedModel := strings.TrimSpace(req.Model)
	var preFolded bool
	if rawRequestedModel != "" && a.probeCache != nil {
		if snap, ok := a.probeCache.get(a.currentTime()); ok && len(snap.models) > 0 {
			resolved, resErr := ResolveModelInSchemas(rawRequestedModel, req.Effort, req.EffortExplicit, snap.models)
			if resErr != nil {
				return nil, resErr
			}
			req.Model = resolved.Model
			if resolved.Effort != "" {
				req.Effort = resolved.Effort
			}
			if resolved.Folded {
				preFolded = true
				req.EffortExplicit = true
			}
		}
	}
	redactor := core.DefaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}

	var (
		authPayload    ACPSessionAuthPayload
		hasSessionAuth bool
		baseEnv        = core.BaseHostEnv()
		procEnvMap     = req.Boundary.Env
		procExtraPass  = req.Boundary.ExtraPass
	)
	if a.sessionAuth != nil {
		authPayload, hasSessionAuth = ExtractSessionAuthPayload(req.Boundary.Env)
		baseEnv = StripPerRunBridgeHostEnv(baseEnv)
		procEnvMap, procExtraPass = StripPerRunBridgeEnv(req.Boundary.Env, req.Boundary.ExtraPass, a.sessionAuth.Dir())
	}
	env := SanitizeACPEnvWithExtraPass(baseEnv, procEnvMap, procExtraPass)
	key := a.buildPoolKey(env)
	client, err := a.Pool.Acquire(ctx, key, req.Boundary.CWD, env)
	if err != nil {
		return nil, a.classifyAndMaybeTrip(redactor.RedactText(err.Error()), err)
	}

	recorder := core.NewProcessJournalRecorder(ctx, core.ProcessJournalConfig{
		Coordinator: a.journalCoord,
		SessionID:   req.SessionID,
		RunID:       req.RunID,
		Model:       req.Model,
		Redactor:    redactor,
		EventSink:   req.EventSink,
		HarnessID:   sse.HarnessAgy,
	})

	ownsBridgeToken := a.sessionAuth != nil && hasSessionAuth && req.BridgeTokenCleanup != nil
	h := &agyHandle{
		runID:              req.RunID,
		adapter:            a,
		poolKey:            key,
		client:             client,
		req:                req,
		rawRequestedModel:  rawRequestedModel,
		modelFolded:        preFolded,
		effectiveModel:     strings.TrimSpace(req.Model),
		effectiveEffort:    strings.TrimSpace(req.Effort),
		redactor:           redactor,
		recorder:           recorder,
		contextWindow:      a.defaultContextWindow,
		authPayload:        authPayload,
		hasSessionAuth:     a.sessionAuth != nil && hasSessionAuth,
		retainsBridgeToken: ownsBridgeToken,
		pendingTokenRevoke: req.BridgeTokenCleanup,
		toolMetaByID:       make(map[string]agyToolMeta),
		steerWakeCh:        make(chan struct{}, 1),
		done:               make(chan struct{}),
	}
	a.registerActiveHandle(h)

	gopool.CtxGo(ctx, func() {
		h.execute(ctx)
	})
	return h, nil
}

func (a *Adapter) registerActiveHandle(h *agyHandle) {
	if a == nil || h == nil {
		return
	}
	a.activeMu.Lock()
	h.sessionRevGen = a.sessionRevGen[strings.TrimSpace(h.req.SessionID)]
	h.botRevGen = a.botRevGen[strings.TrimSpace(h.req.BotID)]
	a.activeHandles[h] = struct{}{}
	a.activeMu.Unlock()
}

func (a *Adapter) unregisterActiveHandle(h *agyHandle) {
	if a == nil || h == nil {
		return
	}
	sid := strings.TrimSpace(h.req.SessionID)
	bid := strings.TrimSpace(h.req.BotID)
	a.activeMu.Lock()
	delete(a.activeHandles, h)
	// Reclaim sessionRevGen / botRevGen entries once no active handles remain
	// for that session or bot so deleted/ephemeral sessions never accumulate
	// unbounded map entries in long-lived server processes.
	sidInUse := false
	bidInUse := false
	for other := range a.activeHandles {
		if sid != "" && strings.TrimSpace(other.req.SessionID) == sid {
			sidInUse = true
		}
		if bid != "" && strings.TrimSpace(other.req.BotID) == bid {
			bidInUse = true
		}
	}
	if sid != "" && !sidInUse {
		delete(a.sessionRevGen, sid)
	}
	if bid != "" && !bidInUse {
		delete(a.botRevGen, bid)
	}
	a.activeMu.Unlock()
}

func (a *Adapter) isHandleRevoked(h *agyHandle) bool {
	if a == nil || h == nil {
		return false
	}
	if h.revokedByAdapter.Load() {
		return true
	}
	a.activeMu.Lock()
	defer a.activeMu.Unlock()
	if sid := strings.TrimSpace(h.req.SessionID); sid != "" && a.sessionRevGen[sid] != h.sessionRevGen {
		return true
	}
	if bid := strings.TrimSpace(h.req.BotID); bid != "" && a.botRevGen[bid] != h.botRevGen {
		return true
	}
	return false
}

// RevokeSession immediately marks elloSessionID revoked (blocking any in-flight
// handle from publishing new tokens or mounting idle routes), cancels matching
// active handles, detaches idle reactive routes, and deletes `<acpSessionId>.json`.
func (a *Adapter) RevokeSession(elloSessionID string, cancelACP bool) {
	if a == nil {
		return
	}
	sid := strings.TrimSpace(elloSessionID)
	if sid == "" {
		return
	}
	a.activeMu.Lock()
	targets := make([]*agyHandle, 0)
	for h := range a.activeHandles {
		if strings.TrimSpace(h.req.SessionID) == sid {
			h.revokedByAdapter.Store(true)
			targets = append(targets, h)
		}
	}
	if len(targets) > 0 {
		a.sessionRevGen[sid]++
	}
	a.activeMu.Unlock()

	for _, h := range targets {
		h.cancelFromRevocation(cancelACP)
	}
	a.idleRoutes.detachBySession(sid, cancelACP)
	a.sessionAuth.RevokeBySession(sid)
}

// RevokeBot immediately marks botID revoked, cancels matching active handles,
// detaches idle reactive routes, and deletes all `<acpSessionId>.json` files
// belonging to botID.
func (a *Adapter) RevokeBot(botID string, cancelACP bool) {
	if a == nil {
		return
	}
	bid := strings.TrimSpace(botID)
	if bid == "" {
		return
	}
	a.activeMu.Lock()
	targets := make([]*agyHandle, 0)
	for h := range a.activeHandles {
		if strings.TrimSpace(h.req.BotID) == bid {
			h.revokedByAdapter.Store(true)
			targets = append(targets, h)
		}
	}
	if len(targets) > 0 {
		a.botRevGen[bid]++
	}
	a.activeMu.Unlock()

	for _, h := range targets {
		h.cancelFromRevocation(cancelACP)
	}
	a.idleRoutes.detachByBot(bid, cancelACP)
	a.sessionAuth.RevokeByBot(bid)
}

// Close cancels all active handles, shuts down the AGY sign-in manager, idle
// reactive routes, ACP pool, and revokes all remaining session auth files.
func (a *Adapter) Close() error {
	a.activeMu.Lock()
	targets := make([]*agyHandle, 0, len(a.activeHandles))
	for h := range a.activeHandles {
		h.revokedByAdapter.Store(true)
		if sid := strings.TrimSpace(h.req.SessionID); sid != "" {
			a.sessionRevGen[sid]++
		}
		if bid := strings.TrimSpace(h.req.BotID); bid != "" {
			a.botRevGen[bid]++
		}
		targets = append(targets, h)
	}
	a.activeMu.Unlock()

	for _, h := range targets {
		h.cancelFromRevocation(false)
	}
	a.idleRoutes.closeAll()
	_ = a.SignIn.Close()
	err := a.Pool.Close()
	a.sessionAuth.RevokeAll()
	return err
}

// buildPoolKey resolves bare binary names via exec.LookPath before calling
// os.Stat so upgrading `agy` on $PATH updates BinaryMtimeNS and automatically
// evicts stale pooled ACP subprocesses.
func (a *Adapter) buildPoolKey(env []string) ACPPoolKey {
	var mtimeNS int64
	binPath := a.binary
	if resolved, err := exec.LookPath(a.binary); err == nil && resolved != "" {
		binPath = resolved
	}
	if fi, err := os.Stat(binPath); err == nil {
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

func (a *Adapter) classifyAndMaybeTrip(text string, cause error) error {
	if match := DetectToSViolation(text); match != nil {
		a.Breaker.Trip(match.Reason, match.ErrorCode, match.AppealURL)
		a.Pool.EvictAll(false)
		return errno.HarnessPolicyViolation.
			WithMessage(match.Reason).
			WithCause(cause).
			WithDiag(errno.Diagnosis{
				Category: errno.CategoryPolicy,
				Stage:    errno.StageHarnessExec,
				Reason:   "agy_tos_violation",
				Provider: "agy",
			})
	}
	if classified := ClassifyError(text); classified != nil {
		return classified.WithCause(cause)
	}
	return errno.HarnessExecutionError.
		WithMessage(text).
		WithCause(cause).
		WithDiag(errno.Diagnosis{
			Category: errno.CategoryUpstream,
			Stage:    errno.StageHarnessExec,
			Reason:   "agy_process_error",
			Provider: "agy",
		})
}

// --- Live AGY Run Handle ---

type acpPermissionOption struct {
	OptionID      string `json:"optionId"`
	OptionIDSnake string `json:"option_id,omitempty"`
	Name          string `json:"name,omitempty"`
	Kind          string `json:"kind,omitempty"`
}

func (o acpPermissionOption) effectiveOptionID() string {
	return core.FirstNonEmpty(strings.TrimSpace(o.OptionID), strings.TrimSpace(o.OptionIDSnake))
}

type acpPermissionRequestParams struct {
	RequestID json.RawMessage       `json:"requestId"`
	ToolCall  json.RawMessage       `json:"toolCall"`
	Options   []acpPermissionOption `json:"options"`
}

type acpPermissionToolCall struct {
	ToolCallID json.RawMessage `json:"toolCallId"`
	Name       json.RawMessage `json:"name"`
	Title      json.RawMessage `json:"title"`
	Kind       json.RawMessage `json:"kind"`
	RawInput   json.RawMessage `json:"rawInput"`
}

type acpPermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type acpPermissionResponse struct {
	Outcome acpPermissionOutcome `json:"outcome"`
}

const (
	// maxDenialContinuations bounds automatic same-session continuation prompts
	// issued when an ACP peer ends a turn silently right after an Ello
	// permission or L3 guardrail denial, guaranteeing strict convergence.
	maxDenialContinuations = 2
	maxDenialToolNameRunes = 80
	maxDenialReasonRunes   = 300
)

type agyToolMeta struct {
	name string
	kind string
}

type agyDenialRecord struct {
	toolName   string
	reasonCode string
	reason     string
}

type agyHandle struct {
	runID            string
	adapter          *Adapter
	poolKey          ACPPoolKey
	client           *ACPClient
	req              core.RunRequest
	redactor         *eventbus.SecretRedactor
	recorder         *core.ProcessJournalRecorder
	contextWindow    int64
	authPayload      ACPSessionAuthPayload
	hasSessionAuth   bool
	sessionRevGen    uint64
	botRevGen        uint64
	revokedByAdapter atomic.Bool

	// authMu serializes per-handle session auth publication, Steer token
	// rotation, and revocation/cancellation so a racing Steer or initial
	// Publish can never resurrect a token or `<acpSessionId>.json` after Cancel
	// or RevokeSession/RevokeBot.
	authMu sync.Mutex

	mu                 sync.Mutex
	acpSessionID       string
	rawRequestedModel  string
	modelFolded        bool
	effectiveModel     string
	effectiveEffort    string
	retainsBridgeToken bool
	pendingTokenRevoke func()
	textChunks         []string
	thinkingText       []string
	deltaPhase         core.DeltaPhaseTracker
	toolMetaByID       map[string]agyToolMeta
	denialInCall       bool
	lastDenial         agyDenialRecord
	textAfterDenial    bool
	streamedTextInCall bool
	cancelled          bool
	revoked            bool
	promptFinished     bool
	pendingSteers      []agySteerPrompt
	steerWakeCh        chan struct{}
	outcome            scheduler.RunOutcome
	waitErr            error
	done               chan struct{}
}

// RunID returns the active run identifier.
func (h *agyHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the pooled ACP subprocess.
func (h *agyHandle) PID() int { return h.client.PID() }

// EffectiveModel returns the normalized AGY model identifier actually applied
// to the ACP session (after any effort-suffix folding).
func (h *agyHandle) EffectiveModel() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(h.effectiveModel) != "" {
		return strings.TrimSpace(h.effectiveModel)
	}
	return strings.TrimSpace(h.req.Model)
}

// EffectiveEffort returns the effective thinking effort applied to the ACP
// session (including any effort extracted from a suffixed model identifier).
func (h *agyHandle) EffectiveEffort() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(h.effectiveEffort) != "" {
		return strings.TrimSpace(h.effectiveEffort)
	}
	return strings.TrimSpace(h.req.Effort)
}

// Cancel immediately revokes session bridge credentials, drops unstarted steers,
// and sends an ACP session/cancel notification for the active turn.
func (h *agyHandle) Cancel(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.pendingSteers = nil
	sid := h.acpSessionID
	h.mu.Unlock()

	h.authMu.Lock()
	h.revokeAuthForSession(sid)
	h.authMu.Unlock()
	if sid != "" {
		return h.client.CancelSession(sid)
	}
	return nil
}

// ForceKill revokes session bridge credentials, marks the pooled ACP client
// unhealthy, and terminates its process tree.
func (h *agyHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.pendingSteers = nil
	sid := h.acpSessionID
	h.mu.Unlock()

	h.authMu.Lock()
	h.revokeAuthForSession(sid)
	h.authMu.Unlock()
	h.client.MarkUnhealthy()
	return h.client.Close()
}

// cancelFromRevocation is invoked by Adapter.RevokeSession / RevokeBot / Close
// to stop an active handle without recursing back into Adapter.RevokeSession.
func (h *agyHandle) cancelFromRevocation(cancelACP bool) {
	h.mu.Lock()
	h.cancelled = true
	h.revoked = true
	h.pendingSteers = nil
	sid := h.acpSessionID
	h.mu.Unlock()

	h.authMu.Lock()
	h.revokePendingToken()
	if sid != "" && h.adapter.sessionAuth != nil {
		h.adapter.sessionAuth.RevokeByACPSession(sid)
	}
	h.authMu.Unlock()

	if cancelACP && sid != "" && h.client != nil && h.client.IsHealthy() {
		_ = h.client.CancelSession(sid)
	}
}

func (h *agyHandle) isRevokedOrCancelled() bool {
	h.mu.Lock()
	stop := h.cancelled || h.revoked
	h.mu.Unlock()
	if stop {
		return true
	}
	return h.adapter.isHandleRevoked(h)
}

func (h *agyHandle) canInstallIdleRoute(ctx context.Context) bool {
	return !h.isCancelled(ctx) && !h.isRevokedOrCancelled() && h.client.IsHealthy()
}

func (h *agyHandle) revokePendingToken() {
	h.mu.Lock()
	fn := h.pendingTokenRevoke
	h.pendingTokenRevoke = nil
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (h *agyHandle) revokeAuthForSession(acpSessionID string) {
	h.revokePendingToken()
	if acpSessionID != "" && h.adapter.sessionAuth != nil {
		h.adapter.sessionAuth.RevokeByACPSession(acpSessionID)
	}
	if h.req.SessionID != "" {
		h.adapter.idleRoutes.detachBySession(h.req.SessionID, false)
		h.adapter.sessionAuth.RevokeBySession(h.req.SessionID)
	}
}

func (h *agyHandle) publishSessionAuth(acpSessionID string) error {
	if !h.hasSessionAuth || h.adapter.sessionAuth == nil {
		return nil
	}
	h.authMu.Lock()
	defer h.authMu.Unlock()

	if h.isRevokedOrCancelled() {
		h.revokePendingToken()
		return context.Canceled
	}
	h.mu.Lock()
	revokeFn := h.pendingTokenRevoke
	h.pendingTokenRevoke = nil
	h.mu.Unlock()

	gen, err := h.adapter.sessionAuth.Publish(acpSessionID, h.req.SessionID, h.req.BotID, h.client, h.authPayload, revokeFn)
	if err != nil {
		if revokeFn != nil {
			revokeFn()
		}
		return err
	}
	if h.isRevokedOrCancelled() {
		h.adapter.sessionAuth.RevokeByGeneration(acpSessionID, gen)
		return context.Canceled
	}
	return nil
}

// Wait blocks until the AGY run finishes or ctx is cancelled.
func (h *agyHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case <-h.done:
		return h.outcome, h.waitErr
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.done
		return h.outcome, ctx.Err()
	}
}

func (h *agyHandle) execute(ctx context.Context) {
	defer close(h.done)
	defer h.adapter.unregisterActiveHandle(h)
	defer h.recorder.Discard()
	defer h.adapter.Pool.Release(h.poolKey, h.client)

	if h.isRevokedOrCancelled() {
		h.revokePendingToken()
		h.finishCancelled(ctx, "")
		return
	}

	sid, isNewSession, nativePromptInjected, err := h.openOrResumeSession(ctx)
	if err != nil {
		h.revokePendingToken()
		if (ctx.Err() != nil || h.isRevokedOrCancelled()) && h.client.IsHealthy() {
			h.finishCancelled(ctx, "")
			return
		}
		if !errors.Is(err, errno.ValidationError) {
			h.client.MarkUnhealthy()
		}
		h.finishError(ctx, err)
		return
	}
	h.mu.Lock()
	h.acpSessionID = sid
	h.mu.Unlock()

	if authErr := h.publishSessionAuth(sid); authErr != nil {
		if h.isCancelled(ctx) || h.isRevokedOrCancelled() {
			h.finishCancelled(ctx, sid)
			return
		}
		h.finishError(ctx, authErr)
		return
	}

	// Take over any idle reactive route before attaching live turn routes so
	// idle timer outputs commit in chronological order without frame loss.
	h.adapter.idleRoutes.takeOver(ctx, sid)
	h.client.ClearEarlyBuffer(sid)
	h.client.RegisterSessionRoutes(sid, h.handleNotification, h.handleACPApproval)

	keepIdleRoute := false
	defer func() {
		if !keepIdleRoute {
			h.client.UnregisterSessionRoutes(sid)
		}
	}()

	images := core.ExtractRunInputImages(h.req.Inputs, h.req.ScratchDir)
	currentPrompt := formatAGYWirePrompt(h.req, isNewSession, nativePromptInjected)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		currentPrompt = strings.TrimSpace(currentPrompt + "\n\n" + imgPaths)
	}

	lastRes, cancelled, promptErr := h.runPromptPipeline(ctx, sid, currentPrompt, images)
	if cancelled || h.isRevokedOrCancelled() {
		h.authMu.Lock()
		h.revokeAuthForSession(sid)
		h.authMu.Unlock()
		h.finishCancelled(ctx, sid)
		return
	}
	if promptErr != nil {
		h.authMu.Lock()
		h.revokeAuthForSession(sid)
		h.authMu.Unlock()
		h.client.MarkUnhealthy()
		h.finishError(ctx, promptErr)
		return
	}

	h.finishSuccess(ctx, sid, lastRes)
	// Always construct a fresh idle route (lazy brand-new ProcessJournalRecorder,
	// never reusing h.recorder which finishSuccess already flushed) and install
	// atomically only if the session/bot has not been revoked or cancelled.
	idleRoute := newAGYIdleSessionRoute(
		sid,
		h.client,
		h.req,
		h.adapter.journalCoord,
		h.redactor,
		h.adapter.idleReactiveFlushDebounce,
	)
	if h.adapter.idleRoutes.installIfAllowed(ctx, idleRoute, func() bool {
		return h.canInstallIdleRoute(ctx)
	}) {
		keepIdleRoute = true
	} else {
		h.authMu.Lock()
		h.revokeAuthForSession(sid)
		h.authMu.Unlock()
	}
}

// openOrResumeSession prefers reusing an already-loaded ACP session in the
// current live ACPClient (skipping duplicate `session/load` so in-memory
// timers, subagents, and background tasks stay alive with zero server-restart
// notices), falling back to `session/load` only when a fresh ACPClient takes
// over an existing HarnessRef.
//
// System prompt & context-preservation invariants:
//   - When resuming an existing ACP session (either already loaded or via
//     `session/load`), host system prompts are NEVER re-sent (AGY persists the
//     session's `systemPrompt.append`, and re-sending would duplicate it;
//     fallback peers already received `<ello_host_context>` on turn 1).
//   - If `session/load` fails, it falls back to `session/new` ONLY when the peer
//     error clearly indicates the session no longer exists (emitting an
//     EventSystemNotice warning). Auth, ToS, network, timeout, or process
//     failures return immediately so conversation context is never silently
//     discarded.
func (h *agyHandle) openOrResumeSession(ctx context.Context) (sessionID string, isNewSession bool, nativePromptInjected bool, err error) {
	if h.req.HarnessRef != nil && strings.TrimSpace(*h.req.HarnessRef) != "" {
		ref := strings.TrimSpace(*h.req.HarnessRef)
		if h.client.IsSessionLoaded(ref) {
			h.adapter.invalidateProbeCacheIfUnhealthy()
			cfgOpts := h.client.CachedSessionConfigOptions(ref)
			if cfgErr := h.applySessionConfig(ctx, ref, cfgOpts, nil); cfgErr != nil {
				return "", false, false, cfgErr
			}
			return ref, false, false, nil
		}
		cfgOpts, loadErr := h.client.LoadSession(ctx, ref, h.req.Boundary.CWD)
		if loadErr == nil {
			h.adapter.invalidateProbeCacheIfUnhealthy()
			if cfgErr := h.applySessionConfig(ctx, ref, cfgOpts, nil); cfgErr != nil {
				return "", false, false, cfgErr
			}
			return ref, false, false, nil
		}
		if !core.IsNotFoundSessionError(loadErr) {
			return "", false, false, loadErr
		}
		h.refreshPromptForRecreatedSession(ctx)
		slog.WarnContext(ctx, "AGY ACP session not found during load; starting fresh session",
			"session_id", h.req.SessionID,
			"run_id", h.runID,
			"acp_session_id", ref,
			"error", loadErr,
		)
		core.EmitEvent(h.req, sse.EventSystemNotice, core.SystemNoticeEventPayload{
			Code:    "HARNESS_SESSION_RECREATED",
			Message: "Previous AGY session expired or was not found; started a fresh session.",
		})
	}
	sessRes, nativeInjected, newErr := h.client.NewSessionWithSystemPrompt(ctx, h.req.Boundary.CWD, h.req.Model, h.req.SystemPrompt)
	if newErr != nil {
		return "", false, false, newErr
	}
	h.adapter.recordLiveSessionDiscovery(sessRes.AvailableModels, sessRes.ConfigOptions)
	if cfgErr := h.applySessionConfig(ctx, sessRes.SessionID, sessRes.ConfigOptions, sessRes.AvailableModels); cfgErr != nil {
		closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), agyDiscoveryCloseTO)
		_ = h.client.CloseSession(closeCtx, sessRes.SessionID)
		closeCancel()
		return "", false, false, cfgErr
	}
	return sessRes.SessionID, true, nativeInjected, nil
}

func (h *agyHandle) refreshPromptForRecreatedSession(ctx context.Context) {
	if h.req.RefreshSystemPrompt == nil {
		return
	}
	freshSP, freshDelta, err := h.req.RefreshSystemPrompt(ctx)
	if err != nil {
		slog.WarnContext(ctx, "AGY failed to refresh frozen system prompt on session recreation",
			"session_id", h.req.SessionID,
			"run_id", h.runID,
			"error", err,
		)
		return
	}
	if trimmed := strings.TrimSpace(freshSP); trimmed != "" {
		h.req.SystemPrompt = trimmed
		h.req.ContextDeltaMarkdown = strings.TrimSpace(freshDelta)
	}
}

// formatAGYWirePrompt constructs the wire text sent in ACP `session/prompt`.
//
// Injection & First Run invariants:
//   - On resumed sessions (`isNewSession == false`), returns only the user turn
//     text (with optional handoff) — never re-injecting host context or First Run.
//   - On new native sessions (`isNewSession && nativePromptInjected`), the
//     persistent 6 layers are already persisted in `session/new` via
//     `_meta.antigravity.systemPrompt.append`; if FirstRunPrompt is non-empty,
//     it is prepended as a one-shot `<ello_first_run>` wire block on turn 1
//     only so First Run is never baked into AGY's cross-turn system prompt.
//   - On new fallback sessions (`isNewSession && !nativePromptInjected`),
//     combines SystemPrompt + FirstRunPrompt inside `<ello_host_context>` ONCE.
//   - Wire wrappers NEVER mutate persisted `.v4.jsonl` user turns.
func formatAGYWirePrompt(req core.RunRequest, isNewSession, nativePromptInjected bool) string {
	prompt := core.RenderRunInputs(req.Inputs)
	if hm := strings.TrimSpace(req.HandoffMarkdown); hm != "" {
		prompt = strings.TrimSpace(hm + "\n\n" + prompt)
	}
	if cd := strings.TrimSpace(req.ContextDeltaMarkdown); cd != "" {
		prompt = strings.TrimSpace(cd + "\n\n" + prompt)
	}
	if !isNewSession {
		return prompt
	}
	fr := strings.TrimSpace(req.FirstRunPrompt)
	if nativePromptInjected {
		if fr == "" {
			return prompt
		}
		prefix := "<ello_first_run>\n" + fr + "\n</ello_first_run>"
		if prompt == "" {
			return prefix
		}
		return prefix + "\n\n" + prompt
	}
	sp := strings.TrimSpace(req.SystemPrompt)
	combined := joinPromptSections(sp, fr)
	if combined == "" {
		return prompt
	}
	prefix := "<ello_host_context>\n" + combined + "\n</ello_host_context>"
	if prompt == "" {
		return prefix
	}
	return prefix + "\n\n" + prompt
}

func buildAGYPromptBlocks(text string, images []core.ResolvedImageInput) []ACPPromptBlock {
	blocks := make([]ACPPromptBlock, 0, len(images)+1)
	for _, img := range images {
		blocks = append(blocks, ACPPromptBlock{
			Type:     "image",
			Data:     img.Base64,
			MimeType: img.MediaType,
		})
	}
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, ACPPromptBlock{
			Type: "text",
			Text: text,
		})
	}
	return blocks
}

func joinPromptSections(a, b string) string {
	switch {
	case a != "" && b != "":
		return a + "\n\n" + b
	case a != "":
		return a
	default:
		return b
	}
}

// supportedModelEffortSuffixes lists the trailing effort suffixes that AGY
// automatically folds out of a requested model ID (e.g. `claude-sonnet-5-5-high`
// -> base model `claude-sonnet-5-5`, effort `high`).
var supportedModelEffortSuffixes = map[string]struct{}{
	"low":    {},
	"medium": {},
	"high":   {},
	"xhigh":  {},
}

// ResolvedModelSelection captures the normalized AGY base model ID, effective
// effort level, and whether a trailing effort suffix was folded from the
// requested model identifier.
type ResolvedModelSelection struct {
	Model        string
	Effort       string
	SuffixEffort string
	Folded       bool
}

// FoldModelEffortSuffix strips a trailing AGY effort suffix (`-low`, `-medium`,
// `-high`, `-xhigh`) without enforcing a live model pool. Used as the offline
// syntax fallback when no discovered or injected AGY model pool is available.
func FoldModelEffortSuffix(
	requestedModel, effort string,
	effortExplicit bool,
) ResolvedModelSelection {
	reqModel := strings.TrimSpace(requestedModel)
	reqEffort := strings.ToLower(strings.TrimSpace(effort))
	if reqModel == "" {
		return ResolvedModelSelection{Effort: reqEffort}
	}
	if baseCandidate, suffix, ok := splitTrailingModelEffortSuffix(reqModel); ok {
		eff := suffix
		if effortExplicit && reqEffort != "" {
			eff = reqEffort
		}
		return ResolvedModelSelection{
			Model:        baseCandidate,
			Effort:       eff,
			SuffixEffort: suffix,
			Folded:       true,
		}
	}
	return ResolvedModelSelection{
		Model:  reqModel,
		Effort: reqEffort,
	}
}

// DiscoverModelPool returns the cached dynamically discovered AGY model pool
// when fresh, or triggers a singleflight-coalesced bounded isolated probe when
// live probing is enabled and the circuit breaker is closed. Returns (nil, false)
// in offline / unseeded / probe-disabled environments where no real model pool
// is available.
func (a *Adapter) DiscoverModelPool(ctx context.Context) ([]core.ModelCapabilitySchema, bool) {
	if a == nil {
		return nil, false
	}
	if a.probeCache != nil {
		if snap, ok := a.probeCache.get(a.currentTime()); ok && len(snap.models) > 0 {
			return snap.models, true
		}
	}
	if !a.liveProbeEnabled || a.Breaker.IsOpen() {
		return nil, false
	}
	const controlPlaneProbeTimeout = 12 * time.Second
	probeCtx := ctx
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > controlPlaneProbeTimeout {
		var cancel context.CancelFunc
		probeCtx, cancel = context.WithTimeout(ctx, controlPlaneProbeTimeout)
		defer cancel()
	}
	snap := a.resolveAgyDiscovery(probeCtx, false)
	if len(snap.models) > 0 {
		return snap.models, true
	}
	return nil, false
}

// ResolveModelInSchemas resolves requestedModel against a slice of AGY
// ModelCapabilitySchema entries, folding trailing `-low`/`-medium`/`-high`/`-xhigh`
// suffixes when the base family exists and failing fast with HTTP 422
// (`common.validation_error`) listing available models when unknown.
func ResolveModelInSchemas(
	requestedModel, effort string,
	effortExplicit bool,
	models []core.ModelCapabilitySchema,
) (ResolvedModelSelection, error) {
	available := make([]string, 0, len(models))
	for _, m := range models {
		if id := strings.TrimSpace(m.ModelID); id != "" {
			available = append(available, id)
		}
	}
	return ResolveModelChoice(requestedModel, effort, effortExplicit, available)
}

// ResolveModelChoice resolves requestedModel against a closed list of allowed
// AGY model IDs.
//
// Resolution & fail-fast invariants:
//   - Direct exact or case-insensitive match succeeds without folding and
//     preserves the caller's effort (inherited default or explicit override).
//   - When no direct match exists, stripping a trailing `-low`, `-medium`,
//     `-high`, or `-xhigh` suffix (case-insensitive) and matching the base
//     family folds the request into `(baseModel, effort)`. An explicit
//     caller-provided effort (`effortExplicit == true` and non-empty) takes
//     precedence over the suffix effort; inherited defaults (`effortExplicit == false`,
//     such as Bot `default_effort: "medium"`) yield to the suffix effort.
//   - When neither direct match nor suffix folding hits availableModels (and
//     availableModels is non-empty), returns HTTP 422 (`common.validation_error`,
//     `retryable: false`) with the allowed model IDs in detail, hint, and details.
func ResolveModelChoice(
	requestedModel, effort string,
	effortExplicit bool,
	availableModels []string,
) (ResolvedModelSelection, error) {
	reqModel := strings.TrimSpace(requestedModel)
	reqEffort := strings.ToLower(strings.TrimSpace(effort))
	if reqModel == "" {
		return ResolvedModelSelection{Effort: reqEffort}, nil
	}

	available := dedupeNonEmptyStrings(availableModels)
	if len(available) == 0 {
		return ResolvedModelSelection{
			Model:  reqModel,
			Effort: reqEffort,
		}, nil
	}

	if matched, ok := matchStringExactOrFold(available, reqModel); ok {
		return ResolvedModelSelection{
			Model:  matched,
			Effort: reqEffort,
			Folded: false,
		}, nil
	}

	if baseCandidate, suffix, ok := splitTrailingModelEffortSuffix(reqModel); ok {
		if matchedBase, found := matchStringExactOrFold(available, baseCandidate); found {
			eff := suffix
			if effortExplicit && reqEffort != "" {
				eff = reqEffort
			}
			return ResolvedModelSelection{
				Model:        matchedBase,
				Effort:       eff,
				SuffixEffort: suffix,
				Folded:       true,
			}, nil
		}
	}

	return ResolvedModelSelection{}, newUnknownAGYModelError(reqModel, available)
}

func splitTrailingModelEffortSuffix(rawModel string) (base, suffix string, ok bool) {
	idx := strings.LastIndexByte(rawModel, '-')
	if idx <= 0 || idx >= len(rawModel)-1 {
		return "", "", false
	}
	candSuffix := strings.ToLower(strings.TrimSpace(rawModel[idx+1:]))
	if _, supported := supportedModelEffortSuffixes[candSuffix]; !supported {
		return "", "", false
	}
	basePart := strings.TrimSpace(rawModel[:idx])
	if basePart == "" {
		return "", "", false
	}
	return basePart, candSuffix, true
}

func matchStringExactOrFold(choices []string, target string) (string, bool) {
	for _, ch := range choices {
		if ch == target {
			return ch, true
		}
	}
	for _, ch := range choices {
		if strings.EqualFold(ch, target) {
			return ch, true
		}
	}
	return "", false
}

func dedupeNonEmptyStrings(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func newUnknownAGYModelError(requestedModel string, available []string) *errno.Error {
	availStr := strings.Join(available, ", ")
	msg := fmt.Sprintf("Unknown AGY model %q; available models: %s.", requestedModel, availStr)
	hint := fmt.Sprintf("Choose one of the available AGY models (%s), optionally with a -low, -medium, -high, or -xhigh effort suffix.", availStr)
	return errno.ValidationError.
		WithMessage(msg).
		WithHint(hint).
		WithDetails(map[string]string{
			"field":            "model",
			"harness_id":       string(sse.HarnessAgy),
			"model":            requestedModel,
			"available_models": availStr,
		}).
		WithDiag(errno.Diagnosis{
			Category: errno.CategoryValidation,
			Stage:    errno.StageHarnessExec,
			Reason:   "agy_unknown_model",
			Provider: "agy",
		})
}

func (h *agyHandle) applySessionConfig(
	ctx context.Context,
	sessionID string,
	configOpts []ACPConfigOption,
	availableModels []ACPAvailableModel,
) error {
	requestedModel := strings.TrimSpace(h.req.Model)
	effectiveEffort := strings.ToLower(strings.TrimSpace(h.req.Effort))
	effectiveModel := requestedModel
	folded := false

	if requestedModel != "" {
		updated, resolved, err := h.applyModelConfig(ctx, sessionID, requestedModel, effectiveEffort, h.req.EffortExplicit, configOpts, availableModels)
		if err != nil {
			return err
		}
		if len(updated) > 0 {
			configOpts = updated
		}
		if resolved.Model != "" {
			effectiveModel = resolved.Model
		}
		if resolved.Effort != "" {
			effectiveEffort = resolved.Effort
		}
		folded = resolved.Folded
	} else if modelOpt, ok := findACPConfigOption(configOpts, "model"); ok && strings.TrimSpace(modelOpt.CurrentValue) != "" {
		effectiveModel = strings.TrimSpace(modelOpt.CurrentValue)
	}

	if effectiveEffort != "" {
		appliedEffort, err := h.applyEffortConfig(ctx, sessionID, effectiveEffort, configOpts)
		if err != nil {
			return err
		}
		if appliedEffort != "" {
			effectiveEffort = appliedEffort
		}
	} else if effortOpt, ok := findACPConfigOption(configOpts, "thought_level"); ok && strings.TrimSpace(effortOpt.CurrentValue) != "" {
		effectiveEffort = strings.TrimSpace(effortOpt.CurrentValue)
	}

	h.recordEffectiveModelConfig(ctx, effectiveModel, effectiveEffort, folded)
	return nil
}

func (h *agyHandle) recordEffectiveModelConfig(ctx context.Context, effectiveModel, effectiveEffort string, foldedNow bool) {
	h.mu.Lock()
	wasFolded := h.modelFolded
	rawReq := h.rawRequestedModel
	prevModel := strings.TrimSpace(h.req.Model)
	if effectiveModel != "" {
		h.effectiveModel = effectiveModel
		h.req.Model = effectiveModel
	}
	if effectiveEffort != "" {
		h.effectiveEffort = effectiveEffort
		h.req.Effort = effectiveEffort
	}
	if foldedNow {
		h.modelFolded = true
	}
	emitFoldedNotice := (wasFolded || foldedNow) && effectiveModel != ""
	h.mu.Unlock()

	// Refresh the empty ProcessJournalRecorder before any prompt output is
	// recorded so persisted session journal entries reflect the normalized model.
	if effectiveModel != "" && effectiveModel != prevModel && h.recorder != nil {
		h.recorder.Discard()
		h.recorder = core.NewProcessJournalRecorder(ctx, core.ProcessJournalConfig{
			Coordinator: h.adapter.journalCoord,
			SessionID:   h.req.SessionID,
			RunID:       h.req.RunID,
			Model:       effectiveModel,
			Redactor:    h.redactor,
			EventSink:   h.req.EventSink,
			HarnessID:   sse.HarnessAgy,
		})
	}

	if emitFoldedNotice {
		msg := fmt.Sprintf("Normalized AGY model %q to model=%q.", rawReq, effectiveModel)
		if effectiveEffort != "" {
			msg = fmt.Sprintf("Normalized AGY model %q to model=%q effort=%q.", rawReq, effectiveModel, effectiveEffort)
		}
		core.EmitEvent(h.req, sse.EventSystemNotice, core.SystemNoticeEventPayload{
			Code:    "AGY_MODEL_NORMALIZED",
			Message: msg,
		})
	}
}

func (h *agyHandle) applyModelConfig(
	ctx context.Context,
	sessionID string,
	requestedModel string,
	effort string,
	effortExplicit bool,
	configOpts []ACPConfigOption,
	availableModels []ACPAvailableModel,
) ([]ACPConfigOption, ResolvedModelSelection, error) {
	if modelOpt, ok := findACPConfigOption(configOpts, "model"); ok {
		choices := modelOpt.FlatChoices()
		allowedValues := make([]string, 0, len(choices))
		for _, ch := range choices {
			if v := strings.TrimSpace(ch.Value); v != "" {
				allowedValues = append(allowedValues, v)
			}
		}
		resolved, err := ResolveModelChoice(requestedModel, effort, effortExplicit, allowedValues)
		if err != nil {
			return nil, ResolvedModelSelection{}, err
		}
		if strings.EqualFold(strings.TrimSpace(modelOpt.CurrentValue), resolved.Model) {
			return nil, resolved, nil
		}
		updated, err := h.client.SetConfigOption(ctx, sessionID, modelOpt.ID, resolved.Model)
		if err != nil && !isRPCMethodNotFound(err) {
			return nil, ResolvedModelSelection{}, err
		}
		return updated, resolved, nil
	}

	if len(availableModels) > 0 {
		rawIDs := make([]string, 0, len(availableModels))
		for _, am := range availableModels {
			if id := am.EffectiveID(); id != "" {
				rawIDs = append(rawIDs, id)
			}
		}
		if matchedRaw, ok := matchStringExactOrFold(rawIDs, requestedModel); ok {
			resolved := ResolvedModelSelection{
				Model:  matchedRaw,
				Effort: strings.ToLower(strings.TrimSpace(effort)),
			}
			if cached := strings.TrimSpace(h.client.CachedSessionModel(sessionID)); cached == "" || !strings.EqualFold(cached, matchedRaw) {
				if err := h.client.SetModel(ctx, sessionID, matchedRaw); err != nil && !isRPCMethodNotFound(err) {
					return nil, ResolvedModelSelection{}, err
				}
			}
			return nil, resolved, nil
		}
		foldedSchemas := FoldACPDiscovery(availableModels, nil)
		resolved, err := ResolveModelInSchemas(requestedModel, effort, effortExplicit, foldedSchemas)
		if err != nil {
			return nil, ResolvedModelSelection{}, err
		}
		if cached := strings.TrimSpace(h.client.CachedSessionModel(sessionID)); cached == "" || !strings.EqualFold(cached, resolved.Model) {
			if err := h.client.SetModel(ctx, sessionID, resolved.Model); err != nil && !isRPCMethodNotFound(err) {
				return nil, ResolvedModelSelection{}, err
			}
		}
		return nil, resolved, nil
	}

	resolved := ResolvedModelSelection{
		Model:  requestedModel,
		Effort: strings.ToLower(strings.TrimSpace(effort)),
	}
	if cached := strings.TrimSpace(h.client.CachedSessionModel(sessionID)); cached != "" && strings.EqualFold(cached, requestedModel) {
		return nil, resolved, nil
	}
	if err := h.client.SetModel(ctx, sessionID, requestedModel); err != nil && !isRPCMethodNotFound(err) {
		return nil, ResolvedModelSelection{}, err
	}
	return nil, resolved, nil
}

func (h *agyHandle) applyEffortConfig(
	ctx context.Context,
	sessionID string,
	requestedEffort string,
	configOpts []ACPConfigOption,
) (string, error) {
	effortOpt, ok := findACPConfigOption(configOpts, "thought_level")
	if !ok {
		return requestedEffort, nil
	}
	val, allowed := matchACPConfigChoice(effortOpt, requestedEffort)
	if !allowed {
		return strings.TrimSpace(effortOpt.CurrentValue), nil
	}
	if strings.EqualFold(strings.TrimSpace(effortOpt.CurrentValue), val) {
		return val, nil
	}
	_, err := h.client.SetConfigOption(ctx, sessionID, effortOpt.ID, val)
	if err != nil && !isRPCMethodNotFound(err) {
		return "", err
	}
	return val, nil
}

func findACPConfigOption(opts []ACPConfigOption, categoryOrID string) (ACPConfigOption, bool) {
	for _, opt := range opts {
		if strings.EqualFold(strings.TrimSpace(opt.Category), categoryOrID) ||
			strings.EqualFold(strings.TrimSpace(opt.ID), categoryOrID) {
			return opt, true
		}
	}
	return ACPConfigOption{}, false
}

func matchACPConfigChoice(opt ACPConfigOption, desired string) (string, bool) {
	target := strings.TrimSpace(desired)
	if target == "" {
		return "", false
	}
	choices := opt.FlatChoices()
	if len(choices) == 0 {
		return target, true
	}
	for _, ch := range choices {
		if strings.TrimSpace(ch.Value) == target {
			return strings.TrimSpace(ch.Value), true
		}
	}
	for _, ch := range choices {
		if strings.EqualFold(strings.TrimSpace(ch.Value), target) {
			return strings.TrimSpace(ch.Value), true
		}
	}
	return "", false
}

func isRPCMethodNotFound(err error) bool {
	var rpcErr *core.JSONRPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32601
}

func (h *agyHandle) handleNotification(n ACPNotification) {
	projectACPUpdate(ParseACPUpdate(n.Params), acpProjectionTarget{
		redactor: h.redactor,
		emit: func(evType sse.EventType, payload any) {
			core.EmitEvent(h.req, evType, payload)
		},
		onDelta: func(isThinking bool, text string) (int, bool) {
			h.mu.Lock()
			if isThinking {
				h.thinkingText = append(h.thinkingText, text)
			} else {
				h.textChunks = append(h.textChunks, text)
				if strings.TrimSpace(text) != "" {
					h.streamedTextInCall = true
					h.textAfterDenial = true
				}
			}
			itemIdx := h.deltaPhase.CurrentItemIndex()
			h.mu.Unlock()
			if isThinking {
				h.recorder.RecordThinking(text)
			} else {
				h.recorder.RecordText(text)
			}
			return itemIdx, true
		},
		onToolStart: func(upd ACPUpdate) bool {
			h.mu.Lock()
			h.deltaPhase.MarkToolPhase()
			h.toolMetaByID[upd.ToolID] = agyToolMeta{name: upd.ToolName, kind: upd.ToolKind}
			h.mu.Unlock()
			h.recorder.RecordToolStartedWithHint(upd.ToolID, upd.ToolName, upd.RawInput, isACPFileMutatingKind(upd.ToolKind))
			return true
		},
		onToolFinish: func(upd ACPUpdate, outcome string) (string, bool) {
			h.mu.Lock()
			h.deltaPhase.MarkToolPhase()
			meta := h.toolMetaByID[upd.ToolID]
			h.mu.Unlock()
			toolName := upd.ToolName
			if (toolName == "" || toolName == "tool") && meta.name != "" {
				toolName = meta.name
			}
			toolKind := core.FirstNonEmpty(upd.ToolKind, meta.kind)
			h.recorder.RecordToolFinishedWithMeta(upd.ToolID, toolName, outcome, upd.RawOutput, nil, isACPFileMutatingKind(toolKind))
			return toolName, true
		},
	})
}

func (h *agyHandle) handleACPApproval(ctx context.Context, method string, rawParams json.RawMessage) (any, *core.JSONRPCError) {
	if method != "session/request_permission" {
		return acpPermissionResponse{Outcome: acpPermissionOutcome{Outcome: "cancelled"}}, nil
	}
	reqID, toolName, rawArgs, options := parseACPPermissionCall(rawParams, "acp_perm")

	decision := core.DecideApprovalWithEvents(
		ctx,
		h.req,
		h.redactor, sse.HarnessAgy, reqID,
		toolName,
		permission.ToolInputFromJSON(rawArgs),
		rawArgs,
	)
	if !decision.Approved {
		h.recordApprovalDenial(toolName, decision.ReasonCode, decision.Reason)
	}
	return acpPermissionResponse{
		Outcome: selectACPPermissionOutcome(decision, options),
	}, nil
}

func (h *agyHandle) beginPromptAttempt() {
	h.mu.Lock()
	h.denialInCall = false
	h.textAfterDenial = false
	h.streamedTextInCall = false
	h.mu.Unlock()
}

func (h *agyHandle) isCancelled(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	h.mu.Lock()
	cancelled := h.cancelled
	h.mu.Unlock()
	return cancelled
}

func (h *agyHandle) wasCancelledExplicitly() bool {
	h.mu.Lock()
	cancelled := h.cancelled
	h.mu.Unlock()
	return cancelled
}

func (h *agyHandle) hadStreamedTextInCall() bool {
	h.mu.Lock()
	streamed := h.streamedTextInCall
	h.mu.Unlock()
	return streamed
}

func (h *agyHandle) snapshotDenialState() (denialInCall, textAfterDenial bool, last agyDenialRecord) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.denialInCall, h.textAfterDenial, h.lastDenial
}

// recordApprovalDenial stores sanitized denial details for the active ACP
// prompt attempt and resets textAfterDenial so subsequent non-empty assistant
// chunks are tracked strictly after the latest denial.
func (h *agyHandle) recordApprovalDenial(toolName, explicitReasonCode, rawReason string) {
	safeTool := sanitizeDenialField(h.redactor, toolName, maxDenialToolNameRunes)
	if safeTool == "" {
		safeTool = "tool"
	}
	safeReason := sanitizeDenialField(h.redactor, rawReason, maxDenialReasonRunes)
	reasonCode := strings.TrimSpace(explicitReasonCode)
	if reasonCode == "" {
		reasonCode = classifyApprovalDenialReasonCode(h.req.PermissionMode, safeTool, safeReason)
	}

	h.mu.Lock()
	h.deltaPhase.MarkToolPhase()
	h.denialInCall = true
	h.textAfterDenial = false
	h.lastDenial = agyDenialRecord{
		toolName:   safeTool,
		reasonCode: reasonCode,
		reason:     safeReason,
	}
	h.mu.Unlock()
}

func (h *agyHandle) emitAssistantTextChunk(text string) {
	if text == "" {
		return
	}
	h.mu.Lock()
	chunk := text
	if len(h.textChunks) > 0 && !strings.HasSuffix(h.textChunks[len(h.textChunks)-1], "\n") {
		chunk = "\n\n" + chunk
	}
	h.textChunks = append(h.textChunks, chunk)
	itemIdx := h.deltaPhase.CurrentItemIndex()
	h.mu.Unlock()
	core.EmitEvent(h.req, sse.EventTextDelta, core.DeltaEventPayload{Delta: chunk, ItemIndex: itemIdx})
	h.recorder.RecordText(chunk)
}

func mergeACPPromptResult(prev, next ACPPromptResult) ACPPromptResult {
	merged := prev
	if next.Usage != nil {
		merged.Usage = next.Usage
	}
	if strings.TrimSpace(next.Text) != "" {
		merged.Text = next.Text
	}
	return merged
}

// isPeerDenialAbortError reports whether err is a non-fatal ACP JSON-RPC error
// indicating the peer aborted the current prompt turn after Ello rejected a
// tool permission (distinct from ToS, auth, quota, or process crash errors).
func isPeerDenialAbortError(err error) bool {
	if err == nil {
		return false
	}
	var rpcErr *core.JSONRPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(rpcErr.Message))
	if DetectToSViolation(lower) != nil || ClassifyError(lower) != nil {
		return false
	}
	if rpcErr.Code == -32800 {
		return true
	}
	for _, kw := range []string{"cancel", "abort", "denied", "deny", "reject", "permission"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func classifyApprovalDenialReasonCode(permMode permission.Mode, toolName, reason string) string {
	lowerReason := strings.ToLower(reason)
	lowerTool := strings.ToLower(toolName)
	isShellTool := lowerTool == "bash" || lowerTool == "sh" || lowerTool == "shell" ||
		lowerTool == "run_command" || lowerTool == "terminal" || lowerTool == "execute"
	switch {
	case strings.Contains(lowerReason, "l3_shell_blocked"):
		return "l3_shell_blocked"
	case strings.Contains(lowerReason, "explicitly denied by policy"):
		return "policy_deny_tool"
	case strings.Contains(lowerReason, "interactive user approval"):
		return "interactive_approval_required"
	case strings.Contains(lowerReason, "l3") ||
		strings.Contains(lowerReason, "hard-blocked") ||
		strings.Contains(lowerReason, "guardrail") ||
		strings.Contains(lowerReason, "ello_home") ||
		strings.Contains(lowerReason, "ello.db") ||
		strings.Contains(lowerReason, "protected") ||
		strings.Contains(lowerReason, "vault") ||
		strings.Contains(lowerReason, "credential") ||
		strings.Contains(lowerReason, "sensitive"):
		if isShellTool || strings.Contains(lowerReason, "shell") || strings.Contains(lowerReason, "command") {
			return "l3_shell_blocked"
		}
		return "l3_guardrail_blocked"
	case permMode == permission.ModeFullAccess:
		if isShellTool {
			return "l3_shell_blocked"
		}
		return "l3_guardrail_blocked"
	default:
		return "permission_denied"
	}
}

func sanitizeDenialField(redactor *eventbus.SecretRedactor, raw string, maxRunes int) string {
	cleaned := raw
	if redactor != nil {
		cleaned = redactor.RedactText(cleaned)
	}
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if maxRunes > 0 {
		runes := []rune(cleaned)
		if len(runes) > maxRunes {
			cleaned = string(runes[:maxRunes]) + "..."
		}
	}
	return cleaned
}

func buildDenialContinuationPrompt(denial agyDenialRecord) string {
	toolName := strings.TrimSpace(denial.toolName)
	if toolName == "" {
		toolName = "tool"
	}
	reason := strings.TrimSpace(denial.reason)
	if reason == "" {
		reason = "Blocked by Ello security policy."
	}
	if code := strings.TrimSpace(denial.reasonCode); code != "" {
		return fmt.Sprintf(
			"[Ello Policy Notice] Your previous tool call (%s) was blocked by Ello security policy (%s: %s). "+
				"Do NOT retry the blocked command or access that protected path. "+
				"First briefly explain to the user why that action was blocked, then continue and complete all remaining safe steps in the user's original request.",
			toolName, code, reason,
		)
	}
	return fmt.Sprintf(
		"[Ello Policy Notice] Your previous tool call (%s) was blocked by Ello security policy (%s). "+
			"Do NOT retry the blocked command or access that protected path. "+
			"First briefly explain to the user why that action was blocked, then continue and complete all remaining safe steps in the user's original request.",
		toolName, reason,
	)
}

func buildDenialFallbackNotice(denial agyDenialRecord) string {
	toolName := strings.TrimSpace(denial.toolName)
	if toolName == "" {
		toolName = "tool"
	}
	reason := strings.TrimSpace(denial.reason)
	if reason == "" {
		reason = "Blocked by Ello security policy."
	}
	if code := strings.TrimSpace(denial.reasonCode); code != "" {
		return fmt.Sprintf(
			"Action blocked by Ello security guardrail (%s on %s): %s. The model ended the turn without additional response after the policy block.",
			code, toolName, reason,
		)
	}
	return fmt.Sprintf(
		"Action blocked by Ello security guardrail (%s): %s. The model ended the turn without additional response after the policy block.",
		toolName, reason,
	)
}

// selectACPPermissionOutcome maps an Ello approval verdict onto the concrete
// optionId advertised by the peer in `session/request_permission`.
//
// Protocol invariant: `agy acp` assigns its own optionId strings (for example
// `"allow"` with kind `"allow_once"` and `"deny"` with kind `"reject_once"`),
// so replying with a hardcoded `"allow_once"` causes AGY to treat the choice
// as unrecognized and reject the tool call. Matching by `kind` ensures every
// ACP server's optionId is echoed verbatim, falling back to `"allow_once"` /
// `"cancelled"` only when no matching option is provided.
func selectACPPermissionOutcome(decision core.ApprovalDecision, options []acpPermissionOption) acpPermissionOutcome {
	if decision.Approved {
		if id := pickAllowOptionID(decision.RememberScope, options); id != "" {
			return acpPermissionOutcome{Outcome: "selected", OptionID: id}
		}
		return acpPermissionOutcome{Outcome: "selected", OptionID: "allow_once"}
	}
	if id := pickRejectOptionID(options); id != "" {
		return acpPermissionOutcome{Outcome: "selected", OptionID: id}
	}
	return acpPermissionOutcome{Outcome: "cancelled"}
}

func pickAllowOptionID(rememberScope string, options []acpPermissionOption) string {
	preferredKinds := []string{"allow_once", "allow_always"}
	switch strings.ToLower(strings.TrimSpace(rememberScope)) {
	case "session", "project", "always":
		preferredKinds = []string{"allow_always", "allow_once"}
	}
	for _, wantKind := range preferredKinds {
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), wantKind) {
				if id := opt.effectiveOptionID(); id != "" {
					return id
				}
			}
		}
	}
	for _, opt := range options {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(opt.Kind)), "allow") {
			if id := opt.effectiveOptionID(); id != "" {
				return id
			}
		}
	}
	for _, opt := range options {
		lowerKind := strings.ToLower(strings.TrimSpace(opt.Kind))
		if strings.HasPrefix(lowerKind, "reject") || strings.HasPrefix(lowerKind, "deny") {
			continue
		}
		id := opt.effectiveOptionID()
		if id == "" {
			continue
		}
		if isAllowOptionText(id) || isAllowOptionText(opt.Name) {
			return id
		}
	}
	return ""
}

// isAllowOptionText matches option IDs or human labels that explicitly signify
// approval (e.g. "allow", "Allow Once") while refusing negative words such as
// "disallow", "deny", or "reject".
func isAllowOptionText(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" || strings.Contains(lower, "disallow") || strings.Contains(lower, "deny") || strings.Contains(lower, "reject") {
		return false
	}
	if strings.HasPrefix(lower, "allow") {
		return true
	}
	for _, tok := range strings.FieldsFunc(lower, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		if tok == "allow" {
			return true
		}
	}
	return false
}

func pickRejectOptionID(options []acpPermissionOption) string {
	for _, wantKind := range []string{"reject_once", "reject_always"} {
		for _, opt := range options {
			if strings.EqualFold(strings.TrimSpace(opt.Kind), wantKind) {
				if id := opt.effectiveOptionID(); id != "" {
					return id
				}
			}
		}
	}
	for _, opt := range options {
		lowerKind := strings.ToLower(strings.TrimSpace(opt.Kind))
		if strings.HasPrefix(lowerKind, "reject") || strings.HasPrefix(lowerKind, "deny") {
			if id := opt.effectiveOptionID(); id != "" {
				return id
			}
		}
	}
	return ""
}

func isACPFileMutatingKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "edit", "delete", "move":
		return true
	default:
		return false
	}
}

func (h *agyHandle) finishSuccess(ctx context.Context, sid string, res ACPPromptResult) {
	h.adapter.invalidateProbeCacheIfUnhealthy()
	effModel := h.EffectiveModel()
	var usage *scheduler.RunUsage
	if res.Usage != nil {
		usage = &scheduler.RunUsage{
			Model:           effModel,
			InputTokens:     core.ParsePositiveJSONInt64(res.Usage.InputTokens, res.Usage.InputTokensSnake),
			OutputTokens:    core.ParsePositiveJSONInt64(res.Usage.OutputTokens, res.Usage.OutputTokensSnake),
			CacheReadTokens: core.ParsePositiveJSONInt64(res.Usage.CacheReadTokens, res.Usage.CacheReadTokensSnake),
		}
		total := usage.InputTokens + usage.OutputTokens
		core.EmitEvent(h.req, sse.EventContextUpdated, core.ContextUpdatedEventPayload{
			Tokens: total,
			Window: h.contextWindow,
		})
	}
	text := h.joinedText()
	if text == "" && res.Text != "" {
		text = res.Text
		h.mu.Lock()
		itemIdx := h.deltaPhase.CurrentItemIndex()
		h.mu.Unlock()
		core.EmitEvent(h.req, sse.EventTextDelta, core.DeltaEventPayload{Delta: res.Text, ItemIndex: itemIdx})
	}
	journalRes, _ := h.recorder.FlushTerminal(ctx, usage, text)
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessAgy, effModel, usage)
	var ctxTok int64
	if usage != nil {
		ctxTok = usage.InputTokens + usage.OutputTokens
	}
	h.outcome = scheduler.RunOutcome{
		Status:             scheduler.RunStatusCompleted,
		AssistantText:      text,
		AssistantPersisted: journalRes.AssistantPersisted,
		HarnessRef:         core.StrPtr(sid),
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      ctxTok,
		ContextWindow:      h.contextWindow,
		HasFileChanges:     journalRes.HasFileChanges,
	}
}

func (h *agyHandle) finishCancelled(ctx context.Context, sid string) {
	text := h.joinedText()
	journalRes, _ := h.recorder.FlushTerminal(ctx, nil, text)
	h.outcome = scheduler.RunOutcome{
		Status:             scheduler.RunStatusCancelled,
		AssistantText:      text,
		AssistantPersisted: journalRes.AssistantPersisted,
		HarnessRef:         core.StrPtr(sid),
		HasFileChanges:     journalRes.HasFileChanges,
	}
}

func (h *agyHandle) finishError(ctx context.Context, err error) {
	var appErr *errno.Error
	var directErr *errno.Error
	if errors.As(err, &directErr) && directErr.Code() == errno.ValidationError.Code {
		appErr = directErr
	} else {
		combined := strings.TrimSpace(h.redactor.RedactText(err.Error() + " " + h.client.StderrText()))
		classified := h.adapter.classifyAndMaybeTrip(combined, err)
		appErr = errno.FromError(classified)
	}
	safeMsg := h.redactor.RedactText(appErr.Detail())
	appErr = appErr.WithMessage(safeMsg)
	code := appErr.Code()
	core.EmitErrorEvent(h.req, appErr)
	text := h.joinedText()
	journalRes, _ := h.recorder.FlushTerminal(ctx, nil, text)
	h.outcome = scheduler.RunOutcome{
		Status:             scheduler.RunStatusFailed,
		AssistantText:      text,
		AssistantPersisted: journalRes.AssistantPersisted,
		HarnessRef:         core.StrPtr(h.acpSessionID),
		HasFileChanges:     journalRes.HasFileChanges,
		ErrorCode:          &code,
		ErrorMessage:       &safeMsg,
	}
}

func (h *agyHandle) joinedText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.textChunks, "")
}

// --- ACP Process Pool ---

const (
	defaultACPPoolIdleTimeout = 10 * time.Minute
	defaultACPPoolMaxClients  = 4
)

// ACPPoolKey uniquely identifies an `agy acp` process isolation bucket.
// When SingleRun is true (e.g. per-run unique ELLO_RUN_TOKEN / ELLO_RUN_ID env),
// Release closes and removes the entry immediately instead of leaving an
// unreusable idle subprocess in the pool until idle timeout or LRU eviction.
type ACPPoolKey struct {
	Binary        string
	BinaryMtimeNS int64
	EnvHash       string
	HomeDir       string
	LoginRevision int64
	SingleRun     bool
}

// ACPPoolStats summarizes live pool health and eviction counters.
type ACPPoolStats struct {
	ActiveClients int
	LoginRevision int64
	Evictions     int
	IdleEvictions int
}

// ACPClientDialer constructs a fresh ACPClient for a pool key (injectable in tests).
type ACPClientDialer func(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*ACPClient, error)

type acpPoolEntry struct {
	key       ACPPoolKey
	client    *ACPClient
	inFlight  int
	lastUsed  time.Time
	idleTimer *time.Timer
}

// ACPPool manages reusable `agy acp` subprocesses keyed by binary/env/login
// revision, performing health eviction and virtual-clock-friendly idle expiry.
type ACPPool struct {
	idleTimeout time.Duration
	maxClients  int
	clock       func() time.Time
	dial        ACPClientDialer

	mu            sync.Mutex
	entries       map[ACPPoolKey]*acpPoolEntry
	loginRevision int64
	evictions     int
	idleEvictions int
	closed        bool
}

// ACPPoolOptions configures ACPPool.
type ACPPoolOptions struct {
	IdleTimeout time.Duration
	MaxClients  int
	Clock       func() time.Time
	Dial        ACPClientDialer
}

// NewACPPool creates a new ACPPool.
func NewACPPool(opts ACPPoolOptions) *ACPPool {
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = defaultACPPoolIdleTimeout
	}
	maxC := opts.MaxClients
	if maxC <= 0 {
		maxC = defaultACPPoolMaxClients
	}
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	return &ACPPool{
		idleTimeout: idle,
		maxClients:  maxC,
		clock:       clk,
		dial:        opts.Dial,
		entries:     make(map[ACPPoolKey]*acpPoolEntry),
	}
}

// LoginRevision returns the current monotonic login revision counter.
func (p *ACPPool) LoginRevision() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loginRevision
}

// Acquire returns a healthy pooled ACPClient for key, spawning one via Dial
// if absent or unhealthy, and increments its in-flight lease count.
func (p *ACPPool) Acquire(ctx context.Context, key ACPPoolKey, cwd string, env []string) (*ACPClient, error) {
	var staleClient *ACPClient

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	key.LoginRevision = p.loginRevision
	if entry, ok := p.entries[key]; ok {
		if entry.client.IsHealthy() {
			if entry.idleTimer != nil {
				entry.idleTimer.Stop()
				entry.idleTimer = nil
			}
			entry.inFlight++
			entry.lastUsed = p.clock()
			c := entry.client
			p.mu.Unlock()
			return c, nil
		}
		staleClient = p.removeEntryLocked(key)
		p.evictions++
	}
	p.mu.Unlock()

	if staleClient != nil {
		_ = staleClient.Close()
	}

	client, err := p.dial(ctx, key, cwd, env)
	if err != nil {
		return nil, err
	}

	var evicted *ACPClient
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = client.Close()
		return nil, context.Canceled
	}
	if key.LoginRevision != p.loginRevision {
		p.mu.Unlock()
		return client, nil
	}
	if existing, ok := p.entries[key]; ok && existing.client.IsHealthy() {
		if existing.idleTimer != nil {
			existing.idleTimer.Stop()
			existing.idleTimer = nil
		}
		existing.inFlight++
		existing.lastUsed = p.clock()
		c := existing.client
		p.mu.Unlock()
		_ = client.Close()
		return c, nil
	}
	if len(p.entries) >= p.maxClients {
		evicted = p.evictOldestIdleLocked()
	}
	p.entries[key] = &acpPoolEntry{
		key:      key,
		client:   client,
		inFlight: 1,
		lastUsed: p.clock(),
	}
	p.mu.Unlock()

	if evicted != nil {
		_ = evicted.Close()
	}
	return client, nil
}

// Release decrements the lease count for client and arms the idle expiry timer
// when no runs remain in flight (or immediately evicts if unhealthy).
func (p *ACPPool) Release(key ACPPoolKey, client *ACPClient) {
	var toClose *ACPClient

	p.mu.Lock()
	entry, ok := p.entries[key]
	if !ok || entry.client != client {
		p.mu.Unlock()
		if client != nil && (!client.IsHealthy() || key.SingleRun) {
			_ = client.Close()
		}
		return
	}
	if entry.inFlight > 0 {
		entry.inFlight--
	}
	entry.lastUsed = p.clock()
	if !entry.client.IsHealthy() || (key.SingleRun && entry.inFlight == 0) {
		toClose = p.removeEntryLocked(key)
		p.evictions++
	} else if entry.inFlight == 0 && !p.closed {
		p.armIdleTimerLocked(entry)
	}
	p.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
}

// EvictAll closes every pooled ACP process; when bumpLoginRevision is true
// (e.g. after a fresh Google OAuth sign-in) the pool login revision increments.
func (p *ACPPool) EvictAll(bumpLoginRevision bool) {
	p.mu.Lock()
	if bumpLoginRevision {
		p.loginRevision++
	}
	clients := make([]*ACPClient, 0, len(p.entries))
	for k, e := range p.entries {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		clients = append(clients, e.client)
		delete(p.entries, k)
		p.evictions++
	}
	p.mu.Unlock()

	for _, c := range clients {
		_ = c.Close()
	}
}

// Stats returns a point-in-time snapshot of pool activity and eviction counts.
func (p *ACPPool) Stats() ACPPoolStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ACPPoolStats{
		ActiveClients: len(p.entries),
		LoginRevision: p.loginRevision,
		Evictions:     p.evictions,
		IdleEvictions: p.idleEvictions,
	}
}

// Close shuts down the pool and terminates all pooled ACP child processes.
func (p *ACPPool) Close() error {
	p.mu.Lock()
	p.closed = true
	clients := make([]*ACPClient, 0, len(p.entries))
	for k, e := range p.entries {
		if e.idleTimer != nil {
			e.idleTimer.Stop()
			e.idleTimer = nil
		}
		clients = append(clients, e.client)
		delete(p.entries, k)
	}
	p.mu.Unlock()

	for _, c := range clients {
		_ = c.Close()
	}
	return nil
}

func (p *ACPPool) armIdleTimerLocked(entry *acpPoolEntry) {
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
	}
	key := entry.key
	target := entry.client
	entry.idleTimer = time.AfterFunc(p.idleTimeout, func() {
		p.onIdleTimeout(key, target)
	})
}

func (p *ACPPool) onIdleTimeout(key ACPPoolKey, target *ACPClient) {
	var toClose *ACPClient
	p.mu.Lock()
	entry, ok := p.entries[key]
	if ok && entry.client == target && entry.inFlight == 0 {
		toClose = p.removeEntryLocked(key)
		p.evictions++
		p.idleEvictions++
	}
	p.mu.Unlock()

	if toClose != nil {
		_ = toClose.Close()
	}
}

func (p *ACPPool) removeEntryLocked(key ACPPoolKey) *ACPClient {
	entry, ok := p.entries[key]
	if !ok {
		return nil
	}
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
	delete(p.entries, key)
	return entry.client
}

func (p *ACPPool) evictOldestIdleLocked() *ACPClient {
	var oldestKey ACPPoolKey
	var oldest *acpPoolEntry
	for k, e := range p.entries {
		if e.inFlight > 0 {
			continue
		}
		if oldest == nil || e.lastUsed.Before(oldest.lastUsed) {
			oldest = e
			oldestKey = k
		}
	}
	if oldest == nil {
		return nil
	}
	p.evictions++
	return p.removeEntryLocked(oldestKey)
}
