package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	defaultQuotaDebounce    = 5 * time.Minute
	defaultQuotaForceGuard  = 30 * time.Second
	defaultQuotaStaleAfter  = 30 * time.Minute
	defaultQuotaBackoffBase = 30 * time.Second
	defaultQuotaBackoffMax  = 15 * time.Minute
	agyUsageTimeout         = 30 * time.Second
	agyUsageMaxStdoutBytes  = 512 * 1024
	agyUsageMaxStderrBytes  = 64 * 1024
)

type quotaFlight struct {
	done chan struct{}
	snap AgyQuotaSnapshot
	err  error
}

// AgyQuotaOptions configures AgyQuotaPoller.
type AgyQuotaOptions struct {
	Binary           string
	CmdFactory       CommandFactory
	ProbeFunc        AgyUsageProbeFunc
	Breaker          *AgyCircuitBreaker
	LoginRevisionFn  func() int64
	Redactor         *eventbus.SecretRedactor
	Clock            func() time.Time
	DebounceInterval time.Duration
	ForceGuard       time.Duration
	StaleAfter       time.Duration
	BackoffBase      time.Duration
	BackoffMax       time.Duration
}

// AgyQuotaPoller caches AGY `/usage` quota snapshots with 5m debounce, 30s
// force-refresh guard, 30m stale detection, exponential backoff, billing guard,
// singleflight deduplication, and login-revision race protection.
type AgyQuotaPoller struct {
	probeFn         AgyUsageProbeFunc
	breaker         *AgyCircuitBreaker
	loginRevisionFn func() int64
	redactor        *eventbus.SecretRedactor
	clock           func() time.Time
	debounce        time.Duration
	forceGuard      time.Duration
	staleAfter      time.Duration
	backoffBase     time.Duration
	backoffMax      time.Duration

	mu             sync.Mutex
	inflight       *quotaFlight
	snapshot       AgyQuotaSnapshot
	hasSnapshot    bool
	lastUpdatedAt  time.Time
	lastAttemptAt  time.Time
	failureStreak  int
	nextAllowedAt  time.Time
	cachedLoginRev int64
}

// NewAgyQuotaPoller constructs an AgyQuotaPoller.
func NewAgyQuotaPoller(opts AgyQuotaOptions) *AgyQuotaPoller {
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	probeFn := opts.ProbeFunc
	if probeFn == nil {
		bin := strings.TrimSpace(opts.Binary)
		if bin == "" {
			bin = "agy"
		}
		probeFn = defaultAgyUsageProbe(bin, opts.CmdFactory)
	}
	return &AgyQuotaPoller{
		probeFn:         probeFn,
		breaker:         opts.Breaker,
		loginRevisionFn: opts.LoginRevisionFn,
		redactor:        defaultRedactor(opts.Redactor),
		clock:           clk,
		debounce:        positiveOrDefault(opts.DebounceInterval, defaultQuotaDebounce),
		forceGuard:      positiveOrDefault(opts.ForceGuard, defaultQuotaForceGuard),
		staleAfter:      positiveOrDefault(opts.StaleAfter, defaultQuotaStaleAfter),
		backoffBase:     positiveOrDefault(opts.BackoffBase, defaultQuotaBackoffBase),
		backoffMax:      positiveOrDefault(opts.BackoffMax, defaultQuotaBackoffMax),
		snapshot:        AgyQuotaSnapshot{Status: AgyQuotaStatusUnavailable, Buckets: []AgyQuotaBucket{}},
	}
}

func positiveOrDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

// defaultAgyUsageProbe launches `agy -p /usage --output-format json --print-timeout 20s`
// under proc.TreeGuard with bounded stdout/stderr capture.
func defaultAgyUsageProbe(binary string, factory CommandFactory) AgyUsageProbeFunc {
	return func(ctx context.Context) ([]byte, error) {
		argv := []string{"-p", "/usage", "--output-format", "json", "--print-timeout", "20s"}
		if err := AssertNotToollessProxyArgv(argv); err != nil {
			return nil, err
		}
		env := SanitizeAgyACPEnv(baseHostEnv(), nil)
		probeCtx, cancel := context.WithTimeout(ctx, agyUsageTimeout)
		defer cancel()
		stdout, stderr, code, err := runGuardedCommandOutput(
			probeCtx, factory, binary, argv, env, agyUsageMaxStdoutBytes, agyUsageMaxStderrBytes,
		)
		if err != nil {
			msg := strings.TrimSpace(string(stderr))
			if msg == "" {
				msg = fmt.Sprintf("agy /usage exited with code %d: %v", code, err)
			}
			return nil, fmt.Errorf("%s", msg)
		}
		return stdout, nil
	}
}

// Get returns the cached AGY quota snapshot, coalescing concurrent refreshes
// via singleflight when uncached or past the 5-minute debounce window.
func (p *AgyQuotaPoller) Get(ctx context.Context) (AgyQuotaSnapshot, error) {
	now := p.clock()
	curRev := p.currentLoginRev()

	p.mu.Lock()
	if p.inflight != nil {
		fl := p.inflight
		p.mu.Unlock()
		return p.awaitFlight(ctx, fl)
	}
	shouldFetch := !p.hasSnapshot || p.cachedLoginRev != curRev || now.Sub(p.lastAttemptAt) >= p.debounce
	if shouldFetch && !p.nextAllowedAt.IsZero() && now.Before(p.nextAllowedAt) && p.cachedLoginRev == curRev {
		shouldFetch = false
	}
	if !shouldFetch {
		cached := p.snapshotWithStaleLocked(now)
		p.mu.Unlock()
		return cached, nil
	}
	fl := &quotaFlight{done: make(chan struct{})}
	p.inflight = fl
	p.mu.Unlock()

	return p.runFlight(ctx, fl, curRev)
}

// Refresh forces a quota refresh subject to the 30-second force-refresh guard
// (bypassed automatically after a login-revision bump) with singleflight deduplication.
func (p *AgyQuotaPoller) Refresh(ctx context.Context) (AgyQuotaSnapshot, error) {
	now := p.clock()
	curRev := p.currentLoginRev()

	p.mu.Lock()
	if p.inflight != nil {
		fl := p.inflight
		p.mu.Unlock()
		return p.awaitFlight(ctx, fl)
	}
	tooSoon := p.hasSnapshot && p.cachedLoginRev == curRev && now.Sub(p.lastAttemptAt) < p.forceGuard
	if tooSoon {
		cached := p.snapshotWithStaleLocked(now)
		p.mu.Unlock()
		return cached, nil
	}
	fl := &quotaFlight{done: make(chan struct{})}
	p.inflight = fl
	p.mu.Unlock()

	return p.runFlight(ctx, fl, curRev)
}

func (p *AgyQuotaPoller) runFlight(ctx context.Context, fl *quotaFlight, startRev int64) (AgyQuotaSnapshot, error) {
	snap, err := p.fetch(ctx, startRev)
	fl.snap = snap
	fl.err = err
	p.mu.Lock()
	if p.inflight == fl {
		p.inflight = nil
	}
	p.mu.Unlock()
	close(fl.done)
	return snap, err
}

func (p *AgyQuotaPoller) awaitFlight(ctx context.Context, fl *quotaFlight) (AgyQuotaSnapshot, error) {
	select {
	case <-fl.done:
		return fl.snap, fl.err
	case <-ctx.Done():
		p.mu.Lock()
		snap := p.snapshotWithStaleLocked(p.clock())
		p.mu.Unlock()
		return snap, ctx.Err()
	}
}

// InvalidateOnSignIn clears backoff and forces the next Get/Refresh to re-probe.
func (p *AgyQuotaPoller) InvalidateOnSignIn() {
	p.mu.Lock()
	p.failureStreak = 0
	p.nextAllowedAt = time.Time{}
	p.hasSnapshot = false
	p.mu.Unlock()
}

// ToUsageLimits adapts AGY quota buckets into *session.QuotaSnapshotForUsage for GET /v1/usage.
func (p *AgyQuotaPoller) ToUsageLimits(ctx context.Context) *session.QuotaSnapshotForUsage {
	snap, err := p.Get(ctx)
	if err != nil || len(snap.Buckets) == 0 {
		return nil
	}
	out := make([]session.QuotaLimitBucket, 0, len(snap.Buckets))
	for _, b := range snap.Buckets {
		out = append(out, session.QuotaLimitBucket{
			ID:          b.ID,
			Group:       b.Group,
			Label:       b.Label,
			UsedPercent: b.UsedPercent,
			ResetsAt:    b.ResetsAt,
		})
	}
	return &session.QuotaSnapshotForUsage{Buckets: out}
}

func (p *AgyQuotaPoller) fetch(ctx context.Context, startRev int64) (AgyQuotaSnapshot, error) {
	if p.breaker != nil {
		if err := p.breaker.AssertClosed(); err != nil {
			p.mu.Lock()
			snap := p.snapshotWithStaleLocked(p.clock())
			p.mu.Unlock()
			return snap, err
		}
	}

	raw, probeErr := p.probeFn(ctx)
	now := p.clock()
	if p.currentLoginRev() != startRev {
		p.mu.Lock()
		snap := p.snapshotWithStaleLocked(now)
		p.mu.Unlock()
		return snap, nil
	}

	if probeErr != nil {
		return p.recordFailure(now, startRev, probeErr.Error()), nil
	}
	buckets, billingTripped, parseErr := ParseAgyUsageJSON(raw)
	if billingTripped {
		if p.breaker != nil {
			p.breaker.Trip(parseErr.Error(), errno.TosViolation.Key, AgyDefaultAppealURL)
		}
		snap := p.recordFailure(now, startRev, parseErr.Error())
		return snap, parseErr
	}
	if parseErr != nil {
		return p.recordFailure(now, startRev, parseErr.Error()), nil
	}

	ts := dal.FormatISO(now.UTC())
	p.mu.Lock()
	p.snapshot = AgyQuotaSnapshot{
		Status:                 AgyQuotaStatusOK,
		FetchedAt:              &ts,
		Stale:                  false,
		ErrorMessage:           nil,
		Buckets:                buckets,
		MostConstrainedPercent: computeMostConstrainedPercent(buckets),
	}
	p.hasSnapshot = true
	p.lastUpdatedAt = now
	p.lastAttemptAt = now
	p.cachedLoginRev = startRev
	p.failureStreak = 0
	p.nextAllowedAt = time.Time{}
	snap := p.snapshotWithStaleLocked(now)
	p.mu.Unlock()
	return snap, nil
}

func (p *AgyQuotaPoller) recordFailure(now time.Time, rev int64, rawErr string) AgyQuotaSnapshot {
	clean := strings.TrimSpace(p.redactor.RedactText(rawErr))
	if m := DetectToSViolation(clean); m != nil && p.breaker != nil {
		p.breaker.Trip(m.Reason, m.ErrorCode, m.AppealURL)
	}
	status := ClassifyAgyUsageError(clean)

	p.mu.Lock()
	p.lastAttemptAt = now
	p.cachedLoginRev = rev
	p.failureStreak++
	backoff := p.backoffBase << min(p.failureStreak-1, 8)
	if backoff > p.backoffMax {
		backoff = p.backoffMax
	}
	p.nextAllowedAt = now.Add(backoff)
	if !p.hasSnapshot {
		p.snapshot = AgyQuotaSnapshot{
			Status:       status,
			Buckets:      []AgyQuotaBucket{},
			ErrorMessage: strPtr(clean),
		}
		p.hasSnapshot = true
	} else {
		p.snapshot.Status = status
		p.snapshot.ErrorMessage = strPtr(clean)
	}
	snap := p.snapshotWithStaleLocked(now)
	p.mu.Unlock()
	return snap
}

func (p *AgyQuotaPoller) snapshotWithStaleLocked(now time.Time) AgyQuotaSnapshot {
	snap := p.snapshot
	if snap.Buckets == nil {
		snap.Buckets = []AgyQuotaBucket{}
	}
	if !p.lastUpdatedAt.IsZero() && now.Sub(p.lastUpdatedAt) >= p.staleAfter {
		snap.Stale = true
	}
	return snap
}

func (p *AgyQuotaPoller) currentLoginRev() int64 {
	if p.loginRevisionFn == nil {
		return 0
	}
	return p.loginRevisionFn()
}
