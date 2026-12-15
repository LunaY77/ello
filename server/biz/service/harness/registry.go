package harness

import (
	"context"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// CanonicalHarnessOrder defines deterministic listing order for GET /v1/harnesses.
var CanonicalHarnessOrder = []session.HarnessID{
	session.HarnessNative,
	session.HarnessClaude,
	session.HarnessCodex,
	session.HarnessAgy,
}

// NativeProbeAdapter provides capability and probe metadata for Ello's built-in
// native harness when no external M1-B4 native runner has been registered yet.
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
// wired by M1-B4 (`pkg/agent` + `biz/service/native`).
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

// Registry is the unified service facade for HTTP-076..084: harness discovery,
// probing, AGY OAuth login lifecycle, AGY circuit breaker reset, AGY quota
// caching/refresh, and adapter lookup for SessionRunnerBridge.
type Registry struct {
	mu       sync.RWMutex
	adapters map[session.HarnessID]Runner
	cached   map[session.HarnessID]ProbeResult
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
	r := &Registry{
		adapters: map[session.HarnessID]Runner{
			session.HarnessNative: native,
			session.HarnessClaude: claude,
			session.HarnessCodex:  codex,
			session.HarnessAgy:    agy,
		},
		cached: make(map[session.HarnessID]ProbeResult, 4),
		agy:    agy,
	}
	return r
}

// Register replaces or adds a Runner implementation for adapter.ID().
func (r *Registry) Register(adapter Runner) {
	if adapter == nil {
		return
	}
	r.mu.Lock()
	r.adapters[adapter.ID()] = adapter
	if agy, ok := adapter.(*AgyAdapter); ok {
		r.agy = agy
	}
	delete(r.cached, adapter.ID())
	r.mu.Unlock()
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

// ListHarnesses implements HTTP-076 (`GET /v1/harnesses`), returning cached
// probe results or probing on first call.
func (r *Registry) ListHarnesses(ctx context.Context) (ListResponse, error) {
	items := make([]ProbeResult, 0, len(CanonicalHarnessOrder))
	for _, id := range CanonicalHarnessOrder {
		r.mu.RLock()
		cached, hasCached := r.cached[id]
		adapter := r.adapters[id]
		r.mu.RUnlock()

		if hasCached {
			// Always refresh live AGY circuit breaker snapshot even on cached list.
			if id == session.HarnessAgy && r.agy != nil {
				cached.CircuitBreaker = r.agy.Breaker.Snapshot()
				cached.Healthy = cached.Installed && cached.CircuitBreaker.State == "closed"
			}
			items = append(items, cached)
			continue
		}
		if adapter == nil {
			continue
		}
		res, err := adapter.Probe(ctx)
		if err != nil {
			return ListResponse{}, err
		}
		r.mu.Lock()
		r.cached[id] = res
		r.mu.Unlock()
		items = append(items, res)
	}
	return ListResponse{Items: items}, nil
}

// ProbeHarnesses implements HTTP-077 (`POST /v1/harnesses/probe`), forcing a
// fresh probe of requested (or all) harnesses and updating the cache.
func (r *Registry) ProbeHarnesses(ctx context.Context, req ProbeRequest) (ListResponse, error) {
	targets := req.HarnessIDs
	if len(targets) == 0 {
		targets = CanonicalHarnessOrder
	}
	items := make([]ProbeResult, 0, len(targets))
	for _, id := range targets {
		adapter, err := r.Get(id)
		if err != nil {
			return ListResponse{}, err
		}
		res, err := adapter.Probe(ctx)
		if err != nil {
			return ListResponse{}, err
		}
		r.mu.Lock()
		r.cached[id] = res
		r.mu.Unlock()
		items = append(items, res)
	}
	return ListResponse{Items: items}, nil
}

// StartAgyAuthLogin implements HTTP-078 (`POST /v1/harnesses/agy/auth/login`).
func (r *Registry) StartAgyAuthLogin(ctx context.Context, req ...AgyAuthLoginRequest) (AgyAuthFlowStatus, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyAuthFlowStatus{}, err
	}
	return agy.SignIn.Start(ctx, req...)
}

// GetAgyAuthStatus implements HTTP-079 (`GET /v1/harnesses/agy/auth/status`).
func (r *Registry) GetAgyAuthStatus(_ context.Context) (AgyAuthStatusResponse, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyAuthStatusResponse{}, err
	}
	return agy.SignIn.Status(), nil
}

// CompleteAgyAuthLogin implements HTTP-080 (`POST /v1/harnesses/agy/auth/complete`).
func (r *Registry) CompleteAgyAuthLogin(ctx context.Context, req AgyAuthCompleteRequest) (AgyAuthFlowStatus, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyAuthFlowStatus{}, err
	}
	return agy.SignIn.Complete(ctx, req)
}

// CancelAgyAuthLogin implements HTTP-084 (`POST /v1/harnesses/agy/auth/cancel`).
func (r *Registry) CancelAgyAuthLogin(ctx context.Context, flowID ...string) (*AgyAuthFlowStatus, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return nil, err
	}
	return agy.SignIn.Cancel(ctx, flowID...)
}

// ResetAgyCircuitBreaker implements HTTP-081 (`POST /v1/harnesses/agy/circuit-breaker/reset`).
func (r *Registry) ResetAgyCircuitBreaker(_ context.Context) (CircuitBreakerSnapshot, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return CircuitBreakerSnapshot{}, err
	}
	snap := agy.Breaker.Reset()
	r.mu.Lock()
	delete(r.cached, session.HarnessAgy)
	r.mu.Unlock()
	return snap, nil
}

// GetAgyQuota implements HTTP-082 (`GET /v1/harnesses/agy/quota`).
func (r *Registry) GetAgyQuota(ctx context.Context) (AgyQuotaSnapshot, error) {
	agy, err := r.requireAgy()
	if err != nil {
		return AgyQuotaSnapshot{}, err
	}
	return agy.Quota.Get(ctx)
}

// RefreshAgyQuota implements HTTP-083 (`POST /v1/harnesses/agy/quota/refresh`).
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
