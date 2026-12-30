// Package harness provides the unified harness Registry, SessionRunnerBridge,
// run observability service, and backward-compatible type aliases over its
// sub-packages (core, claude, codex, agy, native, skills).
//
// Concurrency invariants:
//   - Registry.mu guards adapters, cached probe snapshots, and per-harness
//     monotonic cache epochs. Adapter freshness checks (IsProbeCacheStale) and
//     concurrent Probe calls NEVER execute while holding Registry.mu.
//   - Write-back into cached requires r.epochs[id] == p.epoch so an older
//     in-flight probe cannot overwrite a newer Register or InvalidateCache call.
package harness

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/agy"
	"github.com/LunaY77/ello/server/biz/service/harness/claude"
	"github.com/LunaY77/ello/server/biz/service/harness/codex"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type refreshableProber interface {
	ProbeFresh(ctx context.Context) (core.ProbeResult, error)
}

// cacheFreshnessChecker allows adapters that maintain their own invalidation
// criteria (such as `$ELLO_HOME/models.json` mtime/size tracking or an internal
// discovery TTL) to signal when Registry's cached ProbeResult is stale and must
// be re-probed during ListHarnesses.
type cacheFreshnessChecker interface {
	IsProbeCacheStale() bool
}

// CanonicalHarnessOrder defines deterministic listing order for GET /v1/harnesses.
var CanonicalHarnessOrder = []sse.HarnessID{sse.HarnessNative, sse.HarnessClaude, sse.HarnessCodex, sse.HarnessAgy}

// NativeProbeAdapter provides honest unwired-placeholder metadata for Ello's
// built-in native harness when no concrete NativeAdapter has been registered.
// Because Start() returns ServiceUnavailable, Probe() explicitly reports
// Healthy=false and Authenticated=false instead of falsely advertising readiness.
type NativeProbeAdapter struct {
	clock func() time.Time
}

// NewNativeProbeAdapter creates a NativeProbeAdapter.
func NewNativeProbeAdapter(clock func() time.Time) *NativeProbeAdapter {
	return &NativeProbeAdapter{clock: clock}
}

// ID returns session.HarnessNative.
func (a *NativeProbeAdapter) ID() sse.HarnessID {
	return sse.HarnessNative
}

// Capabilities declares Ello Native harness runtime capabilities aligned with
// the concrete NativeAdapter.
func (a *NativeProbeAdapter) Capabilities() core.Capabilities {
	return core.Capabilities{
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
		PromptSuggestions:     false,
		SupportsSmartAuto:     true,
	}
}

// Probe reports that the native runtime placeholder is installed in-binary
// but neither wired nor authenticated until a concrete NativeAdapter is registered.
func (a *NativeProbeAdapter) Probe(_ context.Context) (core.ProbeResult, error) {
	unwired := false
	return core.ProbeResult{
		HarnessID:        sse.HarnessNative,
		Installed:        true,
		Healthy:          false,
		Authenticated:    &unwired,
		AuthMode:         core.AuthModeAPIKey,
		Capabilities:     a.Capabilities(),
		Models:           []core.ModelCapabilitySchema{},
		ProviderCommands: []core.SlashCommandSpec{},
		SkillRoots:       []string{},
		CircuitBreaker:   core.CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         core.NowISO(a.clock),
	}, nil
}

// Start returns ServiceUnavailable because concrete native agent execution is
// supplied by the native sub-package (`biz/service/harness/native`).
func (a *NativeProbeAdapter) Start(_ context.Context, _ core.RunRequest) (core.RunHandle, error) {
	return nil, errno.ServiceUnavailable.WithMessage("Native runner is not wired into this Registry.")
}

// Close is a no-op for NativeProbeAdapter.
func (a *NativeProbeAdapter) Close() error {
	return nil
}

// RegistryOptions configures a Registry instance.
type RegistryOptions struct {
	Claude *claude.Adapter
	Codex  *codex.Adapter
	AGY    *agy.Adapter
	Native core.Runner
	Clock  func() time.Time
}

// Registry is the unified service facade for harness discovery, probing, AGY
// OAuth login lifecycle, AGY circuit breaker reset, AGY quota caching/refresh,
// and adapter lookup for SessionRunnerBridge.
type Registry struct {
	mu       sync.RWMutex
	adapters map[sse.HarnessID]core.Runner
	cached   map[sse.HarnessID]core.ProbeResult
	epochs   map[sse.HarnessID]uint64
	agy      *agy.Adapter
}

// NewRegistry constructs a Registry with default or injected adapters.
func NewRegistry(opts RegistryOptions) *Registry {
	cl := opts.Claude
	if cl == nil {
		cl = claude.NewAdapter(claude.Options{Clock: opts.Clock})
	}
	cx := opts.Codex
	if cx == nil {
		cx = codex.NewAdapter(codex.Options{Clock: opts.Clock})
	}
	ag := opts.AGY
	if ag == nil {
		ag = agy.NewAdapter(agy.Options{Clock: opts.Clock})
	}
	nat := opts.Native
	if nat == nil {
		nat = NewNativeProbeAdapter(opts.Clock)
	}
	reg := &Registry{
		adapters: map[sse.HarnessID]core.Runner{sse.HarnessNative: nat, sse.HarnessClaude: cl, sse.HarnessCodex: cx, sse.HarnessAgy: ag},
		cached:   make(map[sse.HarnessID]core.ProbeResult, 4),
		epochs:   make(map[sse.HarnessID]uint64, 4),
		agy:      ag,
	}
	reg.bindAgyInvalidation(ag)
	return reg
}

// Register replaces or adds a Runner implementation for adapter.ID().
func (r *Registry) Register(adapter core.Runner) {
	if adapter == nil {
		return
	}
	var newAgy *agy.Adapter
	r.mu.Lock()
	r.adapters[adapter.ID()] = adapter
	if ag, ok := adapter.(*agy.Adapter); ok {
		r.agy = ag
		newAgy = ag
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
func (r *Registry) InvalidateCache(harnessID sse.HarnessID) {
	r.mu.Lock()
	r.epochs[harnessID]++
	delete(r.cached, harnessID)
	r.mu.Unlock()
}

func (r *Registry) bindAgyInvalidation(ag *agy.Adapter) {
	if ag == nil {
		return
	}
	ag.SetProbeCacheInvalidatedHook(func() {
		r.InvalidateCache(sse.HarnessAgy)
	})
}

// Get retrieves the registered Runner for harnessID.
func (r *Registry) Get(harnessID sse.HarnessID) (core.Runner, error) {
	r.mu.RLock()
	adapter, ok := r.adapters[harnessID]
	r.mu.RUnlock()
	if !ok {
		return nil, errno.NotFound.WithMessage("Unknown harness: " + string(harnessID))
	}
	return adapter, nil
}

// RevokeSession immediately revokes long-lived harness session bridge
// credentials and detaches idle reactive routes for sessionID.
func (r *Registry) RevokeSession(sessionID string, cancelACP bool) {
	if r == nil {
		return
	}
	r.mu.RLock()
	ag := r.agy
	r.mu.RUnlock()
	if ag != nil {
		ag.RevokeSession(sessionID, cancelACP)
	}
}

// RevokeBot immediately revokes all long-lived harness session bridge
// credentials and detaches idle reactive routes for botID.
func (r *Registry) RevokeBot(botID string, cancelACP bool) {
	if r == nil {
		return
	}
	r.mu.RLock()
	ag := r.agy
	r.mu.RUnlock()
	if ag != nil {
		ag.RevokeBot(botID, cancelACP)
	}
}

type pendingHarnessProbe struct {
	slot    int
	id      sse.HarnessID
	adapter core.Runner
	epoch   uint64
}

// ListHarnesses serves `GET /v1/harnesses`, returning fresh cached probe
// results or probing uncached/stale registered adapters concurrently via
// gopool.CtxGo while preserving CanonicalHarnessOrder.
func (r *Registry) ListHarnesses(ctx context.Context) (core.ListResponse, error) {
	slots, present, pending := r.snapshotCachedOrPending()
	if len(pending) > 0 {
		results, errs := probeAdaptersConcurrently(ctx, pending, false)
		for i, err := range errs {
			if err != nil {
				return core.ListResponse{}, err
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

	items := make([]core.ProbeResult, 0, len(CanonicalHarnessOrder))
	for i := range CanonicalHarnessOrder {
		if present[i] {
			items = append(items, slots[i])
		}
	}
	return core.ListResponse{Items: items}, nil
}

func (r *Registry) snapshotCachedOrPending() ([]core.ProbeResult, []bool, []pendingHarnessProbe) {
	slots := make([]core.ProbeResult, len(CanonicalHarnessOrder))
	present := make([]bool, len(CanonicalHarnessOrder))
	pending := make([]pendingHarnessProbe, 0, len(CanonicalHarnessOrder))

	type slotSnapshot struct {
		id        sse.HarnessID
		adapter   core.Runner
		cached    core.ProbeResult
		hasCached bool
		epoch     uint64
	}
	snaps := make([]slotSnapshot, len(CanonicalHarnessOrder))

	r.mu.RLock()
	ag := r.agy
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

	for i, s := range snaps {
		stale := false
		if s.hasCached && s.adapter != nil {
			if checker, ok := s.adapter.(cacheFreshnessChecker); ok {
				stale = checker.IsProbeCacheStale()
			}
		}
		if s.hasCached && !stale {
			cached := s.cached
			if s.id == sse.HarnessAgy && ag != nil {
				cached.CircuitBreaker = ag.Breaker.Snapshot()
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
// fresh probe of requested (or all) harnesses via gopool.CtxGo and updating
// the cached snapshot.
func (r *Registry) ProbeHarnesses(ctx context.Context, req core.ProbeRequest) (core.ListResponse, error) {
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
			return core.ListResponse{}, errno.NotFound.WithMessage("Unknown harness: " + string(id))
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
			return core.ListResponse{}, err
		}
	}

	r.mu.Lock()
	for i, p := range pending {
		if r.epochs[p.id] == p.epoch {
			r.cached[p.id] = results[i]
		}
	}
	r.mu.Unlock()
	return core.ListResponse{Items: results}, nil
}

func probeAdaptersConcurrently(
	ctx context.Context,
	jobs []pendingHarnessProbe,
	forceRefresh bool,
) ([]core.ProbeResult, []error) {
	results := make([]core.ProbeResult, len(jobs))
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
func (r *Registry) StartAgyAuthLogin(ctx context.Context, req ...agy.AuthLoginRequest) (agy.AuthFlowStatus, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return agy.AuthFlowStatus{}, err
	}
	return ag.SignIn.Start(ctx, req...)
}

// GetAgyAuthStatus returns the current secret-free AGY authentication status.
func (r *Registry) GetAgyAuthStatus(_ context.Context) (agy.AuthStatusResponse, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return agy.AuthStatusResponse{}, err
	}
	return ag.SignIn.Status(), nil
}

// CompleteAgyAuthLogin validates and delivers an OAuth callback URL or code to
// the active AGY login flow.
func (r *Registry) CompleteAgyAuthLogin(ctx context.Context, req agy.AuthCompleteRequest) (agy.AuthFlowStatus, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return agy.AuthFlowStatus{}, err
	}
	return ag.SignIn.Complete(ctx, req)
}

// CancelAgyAuthLogin cancels the active AGY login flow if one is running.
func (r *Registry) CancelAgyAuthLogin(ctx context.Context, flowID ...string) (*agy.AuthFlowStatus, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return nil, err
	}
	return ag.SignIn.Cancel(ctx, flowID...)
}

// ResetAgyCircuitBreaker resets a tripped AGY ToS circuit breaker back to closed.
func (r *Registry) ResetAgyCircuitBreaker(_ context.Context) (core.CircuitBreakerSnapshot, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return core.CircuitBreakerSnapshot{}, err
	}
	snap := ag.Breaker.Reset()
	ag.InvalidateProbeCache()
	r.InvalidateCache(sse.HarnessAgy)
	return snap, nil
}

// GetAgyQuota returns the cached AGY quota snapshot (refreshing if needed).
func (r *Registry) GetAgyQuota(ctx context.Context) (agy.QuotaSnapshot, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return agy.QuotaSnapshot{}, err
	}
	return ag.Quota.Get(ctx)
}

// RefreshAgyQuota triggers a force-guarded AGY quota refresh.
func (r *Registry) RefreshAgyQuota(ctx context.Context) (agy.QuotaSnapshot, error) {
	ag, err := r.requireAgy()
	if err != nil {
		return agy.QuotaSnapshot{}, err
	}
	return ag.Quota.Refresh(ctx)
}

// QuotaForUsage returns live AGY quota buckets for session.UsageService without
// circular imports.
func (r *Registry) QuotaForUsage(ctx context.Context) *session.QuotaSnapshotForUsage {
	ag, err := r.requireAgy()
	if err != nil {
		return nil
	}
	return ag.Quota.ToUsageLimits(ctx)
}

// NormalizeAndValidateModel folds trailing AGY effort suffixes (`-low`,
// `-medium`, `-high`, `-xhigh`) and validates the requested model against the
// discovered or injected AGY model pool when available.
//
// Invariants:
//   - For non-AGY harnesses, returns the trimmed model and effort untouched.
//   - For AGY with a live-probed or injected healthy model pool, resolves
//     directly or via suffix folding and fails fast with HTTP 422
//     (`common.validation_error`) listing available models when unknown.
//   - For offline/unseeded/live-probe-disabled environments without a known
//     AGY model pool, applies pure suffix folding without false-positive 422s.
func (r *Registry) NormalizeAndValidateModel(
	ctx context.Context,
	harnessID, requestedModel, effort string,
	effortExplicit bool,
) (agy.ResolvedModelSelection, error) {
	reqModel := strings.TrimSpace(requestedModel)
	reqEffort := strings.ToLower(strings.TrimSpace(effort))
	if reqModel == "" {
		return agy.ResolvedModelSelection{Effort: reqEffort}, nil
	}
	targetHarness := sse.NormalizeHarnessID(harnessID)
	if targetHarness != sse.HarnessAgy {
		return agy.ResolvedModelSelection{
			Model:  reqModel,
			Effort: reqEffort,
		}, nil
	}
	if r == nil {
		return agy.FoldModelEffortSuffix(reqModel, reqEffort, effortExplicit), nil
	}

	r.mu.RLock()
	adapter := r.adapters[sse.HarnessAgy]
	r.mu.RUnlock()
	if adapter == nil {
		return agy.FoldModelEffortSuffix(reqModel, reqEffort, effortExplicit), nil
	}

	if ag, ok := adapter.(*agy.Adapter); ok {
		if models, poolOK := ag.DiscoverModelPool(ctx); poolOK && len(models) > 0 {
			return agy.ResolveModelInSchemas(reqModel, reqEffort, effortExplicit, models)
		}
		return agy.FoldModelEffortSuffix(reqModel, reqEffort, effortExplicit), nil
	}

	res, ok, err := r.probeSingleHarness(ctx, sse.HarnessAgy)
	if err != nil {
		return agy.ResolvedModelSelection{}, err
	}
	if ok && res.Healthy && len(res.Models) > 0 {
		return agy.ResolveModelInSchemas(reqModel, reqEffort, effortExplicit, res.Models)
	}
	return agy.FoldModelEffortSuffix(reqModel, reqEffort, effortExplicit), nil
}

func (r *Registry) probeSingleHarness(ctx context.Context, id sse.HarnessID) (core.ProbeResult, bool, error) {
	r.mu.RLock()
	adapter, exists := r.adapters[id]
	cached, hasCached := r.cached[id]
	epoch := r.epochs[id]
	r.mu.RUnlock()
	if !exists || adapter == nil {
		return core.ProbeResult{}, false, nil
	}
	stale := false
	if hasCached {
		if checker, ok := adapter.(cacheFreshnessChecker); ok {
			stale = checker.IsProbeCacheStale()
		}
	}
	if hasCached && !stale {
		return cached, true, nil
	}
	res, err := adapter.Probe(ctx)
	if err != nil {
		return core.ProbeResult{}, false, err
	}
	r.mu.Lock()
	if r.epochs[id] == epoch {
		r.cached[id] = res
	}
	r.mu.Unlock()
	return res, true, nil
}

// Close shuts down all registered harness adapters cleanly.
func (r *Registry) Close() error {
	r.mu.RLock()
	adapters := make([]core.Runner, 0, len(r.adapters))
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

func (r *Registry) requireAgy() (*agy.Adapter, error) {
	r.mu.RLock()
	ag := r.agy
	r.mu.RUnlock()
	if ag == nil {
		return nil, errno.ServiceUnavailable.WithMessage("AGY harness adapter is not registered.")
	}
	return ag, nil
}
