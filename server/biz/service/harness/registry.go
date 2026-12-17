package harness

import (
	"context"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type refreshableProber interface {
	ProbeFresh(ctx context.Context) (ProbeResult, error)
}

// cacheFreshnessChecker allows adapters that maintain their own invalidation
// criteria (such as `$ELLO_HOME/models.json` mtime/size tracking or an internal
// discovery TTL) to signal when Registry's cached ProbeResult is stale and must
// be re-probed during ListHarnesses.
type cacheFreshnessChecker interface {
	IsProbeCacheStale() bool
}

// CanonicalHarnessOrder defines deterministic listing order for GET /v1/harnesses.
var CanonicalHarnessOrder = []session.HarnessID{
	session.HarnessNative,
	session.HarnessClaude,
	session.HarnessCodex,
	session.HarnessAgy,
}

// NativeProbeAdapter provides capability and probe metadata for Ello's built-in
// native harness when no concrete native runner has been registered yet.
type NativeProbeAdapter struct {
	clock func() time.Time
}

// NewNativeProbeAdapter creates a NativeProbeAdapter.
func NewNativeProbeAdapter(clock func() time.Time) *NativeProbeAdapter {
	return &NativeProbeAdapter{clock: clock}
}

// ID returns session.HarnessNative.
func (a *NativeProbeAdapter) ID() session.HarnessID {
	return session.HarnessNative
}

// Capabilities declares Ello Native harness runtime capabilities.
func (a *NativeProbeAdapter) Capabilities() Capabilities {
	return Capabilities{
		StreamingText:         true,
		StreamingReasoning:    true,
		StreamingToolEvents:   true,
		LiveSteer:             true,
		MidRunModelSwitch:     true,
		NativeForkAtHead:      true,
		NativeForkAnyNode:     true,
		NativeRewindAnyNode:   true,
		NativeCompact:         true,
		InlineToolApproval:    true,
		ExactContextBreakdown: true,
		PromptSuggestions:     true,
		SupportsSmartAuto:     true,
	}
}

// Probe returns healthy local metadata for Ello's built-in native runtime.
func (a *NativeProbeAdapter) Probe(_ context.Context) (ProbeResult, error) {
	t := true
	return ProbeResult{
		HarnessID:        session.HarnessNative,
		Installed:        true,
		Healthy:          true,
		Authenticated:    &t,
		AuthMode:         AuthModeAPIKey,
		Capabilities:     a.Capabilities(),
		Models:           []ModelCapabilitySchema{},
		ProviderCommands: []SlashCommandSpec{},
		SkillRoots:       []string{},
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         nowISO(a.clock),
	}, nil
}

// Start returns ServiceUnavailable because concrete native agent execution is
// supplied by the native service layer (`pkg/agent` + `biz/service/native`).
func (a *NativeProbeAdapter) Start(_ context.Context, _ RunRequest) (RunHandle, error) {
	return nil, errno.ServiceUnavailable.WithMessage("Native runner is not wired into this Registry.")
}

// Close is a no-op for NativeProbeAdapter.
func (a *NativeProbeAdapter) Close() error {
	return nil
}

// RegistryOptions configures a Registry instance.
type RegistryOptions struct {
	Claude *ClaudeAdapter
	Codex  *CodexAdapter
	AGY    *AgyAdapter
	Native Runner
	Clock  func() time.Time
}

// Registry is the unified service facade for harness discovery, probing, AGY
// OAuth login lifecycle, AGY circuit breaker reset, AGY quota caching/refresh,
// and adapter lookup for SessionRunnerBridge.
type Registry struct {
	mu       sync.RWMutex
	adapters map[session.HarnessID]Runner
	cached   map[session.HarnessID]ProbeResult
	epochs   map[session.HarnessID]uint64
	agy      *AgyAdapter
}

// NewRegistry constructs a Registry with default or injected adapters.
func NewRegistry(opts RegistryOptions) *Registry {
	claude := opts.Claude
	if claude == nil {
		claude = NewClaudeAdapter(ClaudeOptions{Clock: opts.Clock})
	}
	codex := opts.Codex
	if codex == nil {
		codex = NewCodexAdapter(CodexOptions{Clock: opts.Clock})
	}
	agy := opts.AGY
	if agy == nil {
		agy = NewAgyAdapter(AgyOptions{Clock: opts.Clock})
	}
	native := opts.Native
	if native == nil {
		native = NewNativeProbeAdapter(opts.Clock)
	}
	reg := &Registry{
		adapters: map[session.HarnessID]Runner{
			session.HarnessNative: native,
			session.HarnessClaude: claude,
			session.HarnessCodex:  codex,
			session.HarnessAgy:    agy,
		},
		cached: make(map[session.HarnessID]ProbeResult, 4),
		epochs: make(map[session.HarnessID]uint64, 4),
		agy:    agy,
	}
	reg.bindAgyInvalidation(agy)
	return reg
}

// Register replaces or adds a Runner implementation for adapter.ID().
func (r *Registry) Register(adapter Runner) {
	if adapter == nil {
		return
	}
	var newAgy *AgyAdapter
	r.mu.Lock()
	r.adapters[adapter.ID()] = adapter
	if agy, ok := adapter.(*AgyAdapter); ok {
		r.agy = agy
		newAgy = agy
	}
	r.epochs[adapter.ID()]++
	delete(r.cached, adapter.ID())
	r.mu.Unlock()
	if newAgy != nil {
		r.bindAgyInvalidation(newAgy)
	}
}

// InvalidateCache evicts any cached ProbeResult for harnessID and advances its
// cache epoch so an older in-flight probe cannot overwrite the invalidation.
func (r *Registry) InvalidateCache(harnessID session.HarnessID) {
	r.mu.Lock()
	r.epochs[harnessID]++
	delete(r.cached, harnessID)
	r.mu.Unlock()
}

func (r *Registry) bindAgyInvalidation(agy *AgyAdapter) {
	if agy == nil {
		return
	}
	agy.setProbeCacheInvalidatedHook(func() {
		r.InvalidateCache(session.HarnessAgy)
	})
}

// Get retrieves the registered Runner for harnessID.
func (r *Registry) Get(harnessID session.HarnessID) (Runner, error) {
	r.mu.RLock()
	adapter, ok := r.adapters[harnessID]
	r.mu.RUnlock()
	if !ok {
		return nil, errno.ResourceNotFound.WithMessage("Unknown harness: " + string(harnessID))
	}
	return adapter, nil
}

type pendingHarnessProbe struct {
	slot    int
	id      session.HarnessID
	adapter Runner
	epoch   uint64
}

// ListHarnesses serves `GET /v1/harnesses`, returning fresh cached probe
// results or probing uncached/stale registered adapters concurrently via
// gopool.CtxGo while preserving CanonicalHarnessOrder.
func (r *Registry) ListHarnesses(ctx context.Context) (ListResponse, error) {
	slots, present, pending := r.snapshotCachedOrPending()
	if len(pending) > 0 {
		results, errs := probeAdaptersConcurrently(ctx, pending, false)
		for i, err := range errs {
			if err != nil {
				return ListResponse{}, err
			}
			slots[pending[i].slot] = results[i]
			present[pending[i].slot] = true
		}
		r.mu.Lock()
		for i, p := range pending {
			if r.epochs[p.id] == p.epoch {
				r.cached[p.id] = results[i]
			}
		}
		r.mu.Unlock()
	}

	items := make([]ProbeResult, 0, len(CanonicalHarnessOrder))
	for i := range CanonicalHarnessOrder {
		if present[i] {
			items = append(items, slots[i])
		}
	}
	return ListResponse{Items: items}, nil
}

func (r *Registry) snapshotCachedOrPending() ([]ProbeResult, []bool, []pendingHarnessProbe) {
	slots := make([]ProbeResult, len(CanonicalHarnessOrder))
	present := make([]bool, len(CanonicalHarnessOrder))
	pending := make([]pendingHarnessProbe, 0, len(CanonicalHarnessOrder))

	type slotSnapshot struct {
		id        session.HarnessID
		adapter   Runner
		cached    ProbeResult
		hasCached bool
		epoch     uint64
	}
	snaps := make([]slotSnapshot, len(CanonicalHarnessOrder))

	r.mu.RLock()
	agy := r.agy
	for i, id := range CanonicalHarnessOrder {
		cached, hasCached := r.cached[id]
		snaps[i] = slotSnapshot{
			id:        id,
			adapter:   r.adapters[id],
			cached:    cached,
			hasCached: hasCached,
			epoch:     r.epochs[id],
		}
	}
	r.mu.RUnlock()

	// Evaluate adapter freshness outside r.mu so filesystem stat checks and
	// adapter-internal locks never nest under the registry lock.
	for i, s := range snaps {
		stale := false
		if s.hasCached && s.adapter != nil {
			if checker, ok := s.adapter.(cacheFreshnessChecker); ok {
				stale = checker.IsProbeCacheStale()
			}
		}
		if s.hasCached && !stale {
			cached := s.cached
			if s.id == session.HarnessAgy && agy != nil {
				cached.CircuitBreaker = agy.Breaker.Snapshot()
				authedOK := cached.Authenticated == nil || *cached.Authenticated
				cached.Healthy = cached.Installed && cached.CircuitBreaker.State == "closed" && authedOK
			}
			slots[i] = cached
			present[i] = true
			continue
		}
		if s.adapter != nil {
			pending = append(pending, pendingHarnessProbe{
				slot:    i,
				id:      s.id,
				adapter: s.adapter,
				epoch:   s.epoch,
			})
		}
	}
	return slots, present, pending
}

// ProbeHarnesses serves `POST /v1/harnesses/probe`, concurrently forcing a
// fresh probe of requested (or all) harnesses via gopool.CtxGo (bypassing
// adapter-internal caches) and updating the cached snapshot.
func (r *Registry) ProbeHarnesses(ctx context.Context, req ProbeRequest) (ListResponse, error) {
	targets := req.HarnessIDs
	if len(targets) == 0 {
		targets = CanonicalHarnessOrder
	}
	pending := make([]pendingHarnessProbe, 0, len(targets))
	r.mu.RLock()
	for i, id := range targets {
		adapter, ok := r.adapters[id]
		if !ok {
			r.mu.RUnlock()
			return ListResponse{}, errno.ResourceNotFound.WithMessage("Unknown harness: " + string(id))
		}
		pending = append(pending, pendingHarnessProbe{
			slot:    i,
			id:      id,
			adapter: adapter,
			epoch:   r.epochs[id],
		})
	}
	r.mu.RUnlock()

	results, errs := probeAdaptersConcurrently(ctx, pending, true)
	for _, err := range errs {
		if err != nil {
			return ListResponse{}, err
		}
	}

	r.mu.Lock()
	for i, p := range pending {
		if r.epochs[p.id] == p.epoch {
			r.cached[p.id] = results[i]
		}
	}
	r.mu.Unlock()
	return ListResponse{Items: results}, nil
}

func probeAdaptersConcurrently(
	ctx context.Context,
	jobs []pendingHarnessProbe,
	forceRefresh bool,
) ([]ProbeResult, []error) {
	results := make([]ProbeResult, len(jobs))
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	wg.Add(len(jobs))
	for idx, job := range jobs {
		gopool.CtxGo(ctx, func() {
			defer wg.Done()
			if forceRefresh {
				if rp, ok := job.adapter.(refreshableProber); ok {
					results[idx], errs[idx] = rp.ProbeFresh(ctx)
					return
				}
			}
			results[idx], errs[idx] = job.adapter.Probe(ctx)
		})
	}
	wg.Wait()
	return results, errs
}

// StartAgyAuthLogin starts or joins an active AGY Google OAuth sign-in flow.
func (r *Registry) StartAgyAuthLogin(ctx context.Context, req ...AgyAuthLoginRequest) (AgyAuthFlowStatus, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyAuthFlowStatus{}, err
	}
	return agy.SignIn.Start(ctx, req...)
}

// GetAgyAuthStatus returns the current secret-free AGY authentication status.
func (r *Registry) GetAgyAuthStatus(_ context.Context) (AgyAuthStatusResponse, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyAuthStatusResponse{}, err
	}
	return agy.SignIn.Status(), nil
}

// CompleteAgyAuthLogin validates and delivers an OAuth callback URL or code to
// the active AGY login flow.
func (r *Registry) CompleteAgyAuthLogin(ctx context.Context, req AgyAuthCompleteRequest) (AgyAuthFlowStatus, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyAuthFlowStatus{}, err
	}
	return agy.SignIn.Complete(ctx, req)
}

// CancelAgyAuthLogin cancels the active AGY login flow if one is running.
func (r *Registry) CancelAgyAuthLogin(ctx context.Context, flowID ...string) (*AgyAuthFlowStatus, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return nil, err
	}
	return agy.SignIn.Cancel(ctx, flowID...)
}

// ResetAgyCircuitBreaker resets a tripped AGY ToS circuit breaker back to closed.
func (r *Registry) ResetAgyCircuitBreaker(_ context.Context) (CircuitBreakerSnapshot, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return CircuitBreakerSnapshot{}, err
	}
	snap := agy.Breaker.Reset()
	agy.InvalidateProbeCache()
	r.InvalidateCache(session.HarnessAgy)
	return snap, nil
}

// GetAgyQuota returns the cached AGY quota snapshot (refreshing if needed).
func (r *Registry) GetAgyQuota(ctx context.Context) (AgyQuotaSnapshot, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyQuotaSnapshot{}, err
	}
	return agy.Quota.Get(ctx)
}

// RefreshAgyQuota triggers a force-guarded AGY quota refresh.
func (r *Registry) RefreshAgyQuota(ctx context.Context) (AgyQuotaSnapshot, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyQuotaSnapshot{}, err
	}
	return agy.Quota.Refresh(ctx)
}

// QuotaForUsage returns live AGY quota buckets for session.UsageService without
// circular imports.
func (r *Registry) QuotaForUsage(ctx context.Context) *session.QuotaSnapshotForUsage {
	agy, err := r.requireAgy()
	if err != nil {
		return nil
	}
	return agy.Quota.ToUsageLimits(ctx)
}

// Close shuts down all registered harness adapters cleanly.
func (r *Registry) Close() error {
	r.mu.RLock()
	adapters := make([]Runner, 0, len(r.adapters))
	for _, a := range r.adapters {
		adapters = append(adapters, a)
	}
	r.mu.RUnlock()

	var firstErr error
	for _, a := range adapters {
		if err := a.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (r *Registry) requireAgy() (*AgyAdapter, error) {
	r.mu.RLock()
	agy := r.agy
	r.mu.RUnlock()
	if agy == nil {
		return nil, errno.ServiceUnavailable.WithMessage("AGY harness adapter is not registered.")
	}
	return agy, nil
}
