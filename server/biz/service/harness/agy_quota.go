package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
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

// AgyQuotaWindow enumerates quota reset windows aligned with OpenAPI `AgyQuotaWindow`.
type AgyQuotaWindow string

// Canonical AgyQuotaWindow values.
const (
	AgyQuotaWindow5h      AgyQuotaWindow = "5h"
	AgyQuotaWindowWeekly  AgyQuotaWindow = "weekly"
	AgyQuotaWindowUnknown AgyQuotaWindow = "unknown"
)

// AgyQuotaStatus enumerates AGY quota poll states aligned with OpenAPI `AgyQuotaStatus`.
type AgyQuotaStatus string

// Canonical AgyQuotaStatus values.
const (
	AgyQuotaStatusOK                 AgyQuotaStatus = "ok"
	AgyQuotaStatusMissingCredentials AgyQuotaStatus = "missing_credentials"
	AgyQuotaStatusNoSubscription     AgyQuotaStatus = "no_subscription"
	AgyQuotaStatusRateLimited        AgyQuotaStatus = "rate_limited"
	AgyQuotaStatusUnavailable        AgyQuotaStatus = "unavailable"
	AgyQuotaStatusError              AgyQuotaStatus = "error"
)

var (
	agyLimitRemainingSuffix = regexp.MustCompile(`(?i)\s*limit\s+remaining\s*$`)
	agyWindowMinutesMap     = map[AgyQuotaWindow]int{
		AgyQuotaWindow5h:      300,
		AgyQuotaWindowWeekly:  10080,
		AgyQuotaWindowUnknown: 0,
	}
)

// AgyQuotaBucket describes one Antigravity model-pool quota bucket aligned 1:1
// with OpenAPI `AgyQuotaBucket`.
type AgyQuotaBucket struct {
	ID                string         `json:"id"`
	Group             string         `json:"group"`
	Label             string         `json:"label"`
	Window            AgyQuotaWindow `json:"window"`
	WindowMinutes     int            `json:"window_minutes"`
	RemainingFraction float64        `json:"remaining_fraction"`
	UsedPercent       int            `json:"used_percent"`
	ResetsAt          *string        `json:"resets_at"`
}

// AgyQuotaSnapshot is the response payload for HTTP-082 and HTTP-083 aligned
// 1:1 with OpenAPI `AgyQuotaSnapshot`.
type AgyQuotaSnapshot struct {
	Status                 AgyQuotaStatus   `json:"status"`
	FetchedAt              *string          `json:"fetched_at"`
	Stale                  bool             `json:"stale"`
	ErrorMessage           *string          `json:"error_message"`
	Buckets                []AgyQuotaBucket `json:"buckets"`
	MostConstrainedPercent *int             `json:"most_constrained_percent"`
}

// AgyUsageProbeFunc executes the zero-billing AGY usage probe command and
// returns raw stdout bytes (injectable in unit tests).
type AgyUsageProbeFunc func(ctx context.Context) ([]byte, error)

// ParseAgyUsageJSON parses `agy -p /usage --output-format json --print-timeout 20s`
// output (including non-JSON leading noise lines and real `command.data.groups[].buckets[]`
// payloads), filters disabled buckets, and enforces the Billing Guard: if
// `num_turns > 0` or `conversation_id` is set, billingTripped is true.
func ParseAgyUsageJSON(raw []byte) (buckets []AgyQuotaBucket, billingTripped bool, err error) {
	envelope, ok := extractUsageJSONEnvelope(string(raw))
	if !ok {
		return nil, false, fmt.Errorf("parse agy usage json: no valid JSON object envelope found")
	}
	if hasPositiveNonBoolTurns(envelope) {
		return nil, true, errno.TosViolation.WithMessage("AGY /usage probe unexpectedly executed a billed turn (num_turns > 0).")
	}
	if cid := strings.TrimSpace(firstNonEmpty(asString(envelope["conversation_id"]), asString(envelope["conversationId"]))); cid != "" {
		return nil, true, errno.TosViolation.WithMessage("AGY /usage probe unexpectedly opened a billed conversation_id.")
	}
	if !strings.EqualFold(strings.TrimSpace(asString(envelope["status"])), "SUCCESS") {
		errMsg := firstNonEmpty(asString(envelope["error"]), asString(envelope["message"]), "agy /usage returned non-SUCCESS status")
		return nil, false, fmt.Errorf("agy /usage status error: %s", errMsg)
	}
	cmd, ok := envelope["command"].(map[string]any)
	if !ok || !strings.EqualFold(strings.TrimSpace(asString(cmd["name"])), "usage") {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	data, ok := cmd["data"].(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("agy /usage response missing command.data")
	}
	groupsRaw, ok := data["groups"].([]any)
	if !ok {
		return nil, false, fmt.Errorf("agy /usage response missing command.data.groups array")
	}
	return parseAgyGroupBuckets(groupsRaw), false, nil
}

// ClassifyAgyUsageError classifies `/usage` error text into an OpenAPI AgyQuotaStatus.
func ClassifyAgyUsageError(text string) AgyQuotaStatus {
	lower := strings.ToLower(text)
	for _, tok := range []string{"unauthenticated", "authentication required", "401", "not logged in"} {
		if strings.Contains(lower, tok) {
			return AgyQuotaStatusMissingCredentials
		}
	}
	for _, tok := range []string{"permission_denied", "403", "subscription_required", "no subscription"} {
		if strings.Contains(lower, tok) {
			return AgyQuotaStatusNoSubscription
		}
	}
	for _, tok := range []string{"resource_exhausted", "429", "rate limit", "quota exceeded"} {
		if strings.Contains(lower, tok) {
			return AgyQuotaStatusRateLimited
		}
	}
	return AgyQuotaStatusError
}

func extractUsageJSONEnvelope(stdoutText string) (map[string]any, bool) {
	for _, line := range strings.Split(stdoutText, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "{") {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil && obj != nil {
			return obj, true
		}
	}
	trimmedAll := strings.TrimSpace(stdoutText)
	if strings.HasPrefix(trimmedAll, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmedAll), &obj); err == nil && obj != nil {
			return obj, true
		}
	}
	return nil, false
}

func hasPositiveNonBoolTurns(envelope map[string]any) bool {
	for _, key := range []string{"num_turns", "numTurns"} {
		raw, exists := envelope[key]
		if !exists || raw == nil {
			continue
		}
		if _, isBool := raw.(bool); isBool {
			continue
		}
		if v, ok := extractStrictFloat(envelope, key); ok && v > 0 {
			return true
		}
	}
	return false
}

func parseAgyGroupBuckets(groupsRaw []any) []AgyQuotaBucket {
	buckets := make([]AgyQuotaBucket, 0, len(groupsRaw)*2)
	for _, grpItem := range groupsRaw {
		grpMap, ok := grpItem.(map[string]any)
		if !ok {
			continue
		}
		groupName := strings.TrimSpace(asString(grpMap["name"]))
		if groupName == "" {
			groupName = "Antigravity"
		}
		rawBuckets, ok := grpMap["buckets"].([]any)
		if !ok {
			continue
		}
		for _, bItem := range rawBuckets {
			if parsed, ok := parseSingleAgyBucket(groupName, bItem); ok {
				buckets = append(buckets, parsed)
			}
		}
	}
	return buckets
}

func parseSingleAgyBucket(groupName string, raw any) (AgyQuotaBucket, bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		return AgyQuotaBucket{}, false
	}
	if disabled, isBool := m["disabled"].(bool); isBool && disabled {
		return AgyQuotaBucket{}, false
	}
	rem, hasRem := extractStrictFloat(m, "remaining_fraction", "remainingFraction")
	if !hasRem {
		return AgyQuotaBucket{}, false
	}
	if rem < 0 {
		rem = 0
	}
	if rem > 1 {
		rem = 1
	}
	usedPct := int(math.Round((1.0 - rem) * 100.0))
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}
	win := normalizeAgyQuotaWindow(asString(m["window"]))
	bucketID := strings.TrimSpace(firstNonEmpty(asString(m["id"]), fmt.Sprintf("%s-%s", strings.ToLower(groupName), win)))
	rawName := firstNonEmpty(asString(m["name"]), asString(m["label"]), string(win))
	return AgyQuotaBucket{
		ID:                bucketID,
		Group:             groupName,
		Label:             normalizeAgyQuotaLabel(rawName, win),
		Window:            win,
		WindowMinutes:     agyWindowMinutesMap[win],
		RemainingFraction: rem,
		UsedPercent:       usedPct,
		ResetsAt:          normalizeAgyResetTime(firstNonEmpty(asString(m["reset_time"]), asString(m["resets_at"]), asString(m["reset_at"]))),
	}, true
}

func extractStrictFloat(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v, true
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		}
	}
	return 0, false
}

func normalizeAgyQuotaWindow(raw string) AgyQuotaWindow {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "5h", "5_hour", "five_hour", "five-hour":
		return AgyQuotaWindow5h
	case "weekly", "week", "7d":
		return AgyQuotaWindowWeekly
	default:
		return AgyQuotaWindowUnknown
	}
}

func normalizeAgyQuotaLabel(rawName string, win AgyQuotaWindow) string {
	cleaned := strings.TrimSpace(agyLimitRemainingSuffix.ReplaceAllString(strings.TrimSpace(rawName), ""))
	if cleaned != "" {
		return cleaned
	}
	if win == AgyQuotaWindow5h {
		return "5h"
	}
	if win == AgyQuotaWindowWeekly {
		return "Weekly"
	}
	if s := strings.TrimSpace(rawName); s != "" {
		return s
	}
	return "Quota"
}

func normalizeAgyResetTime(raw string) *string {
	text := strings.TrimSpace(raw)
	if text == "" || strings.HasPrefix(text, "1970-01-01T00:00:00") {
		return nil
	}
	return &text
}

func computeMostConstrainedPercent(buckets []AgyQuotaBucket) *int {
	if len(buckets) == 0 {
		return nil
	}
	maxUsed := buckets[0].UsedPercent
	for _, b := range buckets[1:] {
		if b.UsedPercent > maxUsed {
			maxUsed = b.UsedPercent
		}
	}
	return &maxUsed
}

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
