package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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
)

// AgyQuotaBucket describes one provider model-family quota bucket.
type AgyQuotaBucket struct {
	GroupKey          string  `json:"group_key"`
	Label             string  `json:"label"`
	RemainingFraction float64 `json:"remaining_fraction"`
	ResetAt           *string `json:"reset_at,omitempty"`
}

// AgyQuotaSnapshot is the response payload for HTTP-082 and HTTP-083.
type AgyQuotaSnapshot struct {
	Status        string           `json:"status"`
	Stale         bool             `json:"stale"`
	Buckets       []AgyQuotaBucket `json:"buckets"`
	UpdatedAt     *string          `json:"updated_at,omitempty"`
	Error         *string          `json:"error,omitempty"`
	LoginRevision int64            `json:"login_revision"`
}

// AgyUsageProbeFunc executes the zero-billing AGY usage probe command and
// returns raw stdout bytes (injectable in unit tests).
type AgyUsageProbeFunc func(ctx context.Context) ([]byte, error)

// ParseAgyUsageJSON parses `agy chat "/usage" --output-format json` output and
// enforces the Billing Guard: if `num_turns > 0` or `conversation_id` is set,
// billingTripped is true so the caller immediately trips the circuit breaker.
func ParseAgyUsageJSON(raw []byte) (buckets []AgyQuotaBucket, billingTripped bool, err error) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false, fmt.Errorf("parse agy usage json: %w", err)
	}
	if firstPositiveInt64(payload, "num_turns", "numTurns") > 0 {
		return nil, true, errno.TosViolation.WithMessage("AGY /usage probe unexpectedly executed a billed turn (num_turns > 0).")
	}
	if cid := strings.TrimSpace(firstNonEmpty(asString(payload["conversation_id"]), asString(payload["conversationId"]))); cid != "" {
		return nil, true, errno.TosViolation.WithMessage("AGY /usage probe unexpectedly opened a billed conversation_id.")
	}
	buckets = extractQuotaBuckets(payload)
	return buckets, false, nil
}

func extractQuotaBuckets(payload map[string]any) []AgyQuotaBucket {
	rawList := pickBucketSlice(payload)
	out := make([]AgyQuotaBucket, 0, len(rawList))
	for _, entry := range rawList {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		key := firstNonEmpty(asString(m["group_key"]), asString(m["groupKey"]), asString(m["id"]), asString(m["model"]), "agy")
		label := firstNonEmpty(asString(m["label"]), asString(m["display_name"]), key)
		rem := extractFloat(m, "remaining_fraction", "remainingFraction", "remaining")
		if rem > 1.0 && rem <= 100.0 {
			rem /= 100.0
		}
		if rem < 0 {
			rem = 0
		}
		if rem > 1 {
			rem = 1
		}
		resetAt := strPtr(firstNonEmpty(asString(m["reset_at"]), asString(m["resetAt"])))
		out = append(out, AgyQuotaBucket{
			GroupKey:          key,
			Label:             label,
			RemainingFraction: rem,
			ResetAt:           resetAt,
		})
	}
	return out
}

func pickBucketSlice(payload map[string]any) []any {
	for _, key := range []string{"buckets", "quota", "quotas", "models"} {
		if list, ok := payload[key].([]any); ok {
			return list
		}
	}
	if data, ok := payload["data"].(map[string]any); ok {
		return pickBucketSlice(data)
	}
	return nil
}

func extractFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		case int64:
			return float64(v)
		}
	}
	return 0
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
// and login-revision race protection.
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

	mu              sync.Mutex
	snapshot        AgyQuotaSnapshot
	hasSnapshot     bool
	lastUpdatedAt   time.Time
	lastAttemptAt   time.Time
	failureStreak   int
	nextAllowedAt   time.Time
	cachedLoginRev  int64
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
		snapshot:        AgyQuotaSnapshot{Status: "unknown", Buckets: []AgyQuotaBucket{}},
	}
}

func positiveOrDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

func defaultAgyUsageProbe(binary string, factory CommandFactory) AgyUsageProbeFunc {
	return func(ctx context.Context) ([]byte, error) {
		argv := []string{"chat", "/usage", "--output-format", "json"}
		if err := AssertNotToollessProxyArgv(argv); err != nil {
			return nil, err
		}
		env := SanitizeAgyACPEnv(baseHostEnv(), nil)
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := defaultCmdFactory(factory)(probeCtx, binary, argv...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}
}

// Get returns the cached AGY quota snapshot, refreshing when uncached or past
// the 5-minute debounce window (unless in exponential backoff or breaker open).
func (p *AgyQuotaPoller) Get(ctx context.Context) (AgyQuotaSnapshot, error) {
	now := p.clock()
	curRev := p.currentLoginRev()

	p.mu.Lock()
	shouldFetch := !p.hasSnapshot || p.cachedLoginRev != curRev || now.Sub(p.lastAttemptAt) >= p.debounce
	if shouldFetch && !p.nextAllowedAt.IsZero() && now.Before(p.nextAllowedAt) && p.cachedLoginRev == curRev {
		shouldFetch = false
	}
	cached := p.snapshotWithStaleLocked(now)
	p.mu.Unlock()

	if !shouldFetch {
		return cached, nil
	}
	return p.fetch(ctx, curRev)
}

// Refresh forces a quota refresh subject to the 30-second force-refresh guard
// (bypassed automatically after a login-revision bump).
func (p *AgyQuotaPoller) Refresh(ctx context.Context) (AgyQuotaSnapshot, error) {
	now := p.clock()
	curRev := p.currentLoginRev()

	p.mu.Lock()
	tooSoon := p.hasSnapshot && p.cachedLoginRev == curRev && now.Sub(p.lastAttemptAt) < p.forceGuard
	cached := p.snapshotWithStaleLocked(now)
	p.mu.Unlock()

	if tooSoon {
		return cached, nil
	}
	return p.fetch(ctx, curRev)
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
		used := int(math.Round((1.0 - b.RemainingFraction) * 100.0))
		if used < 0 {
			used = 0
		}
		if used > 100 {
			used = 100
		}
		out = append(out, session.QuotaLimitBucket{
			ID:          b.GroupKey,
			Group:       string(session.HarnessAgy),
			Label:       b.Label,
			UsedPercent: used,
			ResetsAt:    b.ResetAt,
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
	endRev := p.currentLoginRev()
	if endRev != startRev {
		// Auth state changed mid-flight; discard stale result.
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
		Status:        "ok",
		Stale:         false,
		Buckets:       buckets,
		UpdatedAt:     &ts,
		LoginRevision: startRev,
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
	status := "error"
	if classified := ClassifyAgyError(clean); classified != nil && classified.Key == errno.HarnessAuthRequired.Key {
		status = "unauthenticated"
	}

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
			Status:        status,
			Buckets:       []AgyQuotaBucket{},
			Error:         strPtr(clean),
			LoginRevision: rev,
		}
		p.hasSnapshot = true
	} else {
		p.snapshot.Status = status
		p.snapshot.Error = strPtr(clean)
		p.snapshot.LoginRevision = rev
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
