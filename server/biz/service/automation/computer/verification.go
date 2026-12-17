package computer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	snapshotRecheckHint   = "Action outcome could not be independently verified; run `ello computer snapshot` to inspect the window state."
	defaultAuditCap       = 256
	maxRateLimiterBuckets = 4096
)

var (
	contradictedErrorCodes = map[string]struct{}{
		"contradicted": {}, "value_mismatch": {}, "text_mismatch": {}, "verification_failed": {},
	}
	unverifiedRoutes = map[string]struct{}{
		"synthetic_events": {}, "global_input": {}, "clipboard_paste": {}, "unknown": {},
	}
	confirmedEvidenceKinds = map[string]struct{}{
		"value_readback": {}, "window_change": {},
	}
)

// VerificationEvidence represents a single driver-reported verification signal.
type VerificationEvidence struct {
	Kind   string  `json:"kind"`
	Detail *string `json:"detail,omitempty"`
}

// RawVerificationInput captures raw driver verification fields before normalization.
type RawVerificationInput struct {
	Effect        string
	Route         string
	DeliveryMode  string
	Committed     string
	ErrorCode     string
	ObservedValue *string
	Evidence      []VerificationEvidence
}

// NormalizeActionVerification converts raw cua-driver outcome signals into a
// strict three-state ActionVerification (verified / unverified / contradicted).
// When maskSensitive is true, contradiction checking runs against the real
// observed/expected strings before masking both values in the returned struct.
func NormalizeActionVerification(
	raw RawVerificationInput,
	action ActionKind,
	expectedValue *string,
	maskSensitive bool,
) ActionVerification {
	effect := strings.ToLower(strings.TrimSpace(raw.Effect))
	if effect == "" {
		effect = "unverifiable"
	}
	route := strings.ToLower(strings.TrimSpace(raw.Route))
	if route == "" {
		route = "unknown"
	}
	delivery := strings.ToLower(strings.TrimSpace(raw.DeliveryMode))
	if delivery == "" {
		delivery = "unknown"
	}
	committedNorm := strings.ToLower(strings.TrimSpace(raw.Committed))
	var committedPtr *string
	if committedNorm != "" {
		committedPtr = &committedNorm
	}
	errCode := strings.ToLower(strings.TrimSpace(raw.ErrorCode))
	hasEvidence := hasIndependentEvidence(raw.Evidence)

	safeObs := maskOptional(raw.ObservedValue, maskSensitive)
	safeExp := maskOptional(expectedValue, maskSensitive)

	if hit, ok := checkContradictedVerification(action, effect, route, delivery, committedPtr, errCode, raw.ObservedValue, expectedValue, safeObs, safeExp); ok {
		return hit
	}
	if hit, ok := checkUnverifiedVerification(action, effect, route, delivery, committedNorm, committedPtr, errCode, hasEvidence, safeObs, safeExp); ok {
		return hit
	}
	if effect == "confirmed" || committedNorm == "committed" || hasEvidence {
		commitLabel := ports.FirstNonEmpty(committedNorm, "n/a")
		return ActionVerification{
			State:        VerificationVerified,
			Reason:       fmt.Sprintf("Verified %q via %q (effect=%s, committed=%s).", action, route, effect, commitLabel),
			Effect:       effect,
			Route:        route,
			DeliveryMode: delivery,
			Committed:    committedPtr,
			ObservedVal:  safeObs,
			ExpectedVal:  safeExp,
		}
	}
	hint := snapshotRecheckHint
	return ActionVerification{
		State:        VerificationUnverified,
		Reason:       fmt.Sprintf("Unverified %q outcome (effect=%s, route=%s).", action, effect, route),
		Effect:       effect,
		Route:        route,
		DeliveryMode: delivery,
		Committed:    committedPtr,
		ObservedVal:  safeObs,
		ExpectedVal:  safeExp,
		FollowUpHint: &hint,
	}
}

func checkContradictedVerification(
	action ActionKind,
	effect, route, delivery string,
	committedPtr *string,
	errCode string,
	observedVal, expectedVal, safeObs, safeExp *string,
) (ActionVerification, bool) {
	if _, bad := contradictedErrorCodes[errCode]; bad || effect == "contradicted" {
		cause := ports.FirstNonEmpty(errCode, effect)
		hint := "Re-read `ello computer snapshot` to inspect actual control value before retrying."
		return ActionVerification{
			State:        VerificationContradicted,
			Reason:       fmt.Sprintf("Driver reported contradicted state for %q (%s).", action, cause),
			Effect:       effect,
			Route:        route,
			DeliveryMode: delivery,
			Committed:    committedPtr,
			ObservedVal:  safeObs,
			ExpectedVal:  safeExp,
			FollowUpHint: &hint,
		}, true
	}
	if expectedVal != nil && observedVal != nil && *observedVal != *expectedVal {
		hint := "Control value did not match target; inspect with `ello computer snapshot`."
		return ActionVerification{
			State: VerificationContradicted,
			Reason: fmt.Sprintf(
				"Post-action readback contradicted expected value for %q: observed length=%d vs expected length=%d.",
				action, len(*observedVal), len(*expectedVal),
			),
			Effect:       effect,
			Route:        route,
			DeliveryMode: delivery,
			Committed:    committedPtr,
			ObservedVal:  safeObs,
			ExpectedVal:  safeExp,
			FollowUpHint: &hint,
		}, true
	}
	return ActionVerification{}, false
}

func checkUnverifiedVerification(
	action ActionKind,
	effect, route, delivery, committedNorm string,
	committedPtr *string,
	errCode string,
	hasEvidence bool,
	safeObs, safeExp *string,
) (ActionVerification, bool) {
	var reason string
	switch {
	case effect == "refused":
		reason = fmt.Sprintf("Action %q was refused by driver (%s).", action, ports.FirstNonEmpty(errCode, "refused"))
	case effect == "suspected_noop" || effect == "unverifiable" || effect == "partial":
		reason = fmt.Sprintf("Driver reported %q via route %q for %q.", effect, route, action)
	case committedNorm == "not_committed" || committedNorm == "unproven":
		reason = fmt.Sprintf("Target application edit commit state is %q for %q.", committedNorm, action)
	default:
		if _, unverified := unverifiedRoutes[route]; unverified && !hasEvidence && committedNorm != "committed" {
			reason = fmt.Sprintf("Action %q dispatched via %q without independent post-action readback.", action, route)
		}
	}
	if reason == "" {
		return ActionVerification{}, false
	}
	hint := snapshotRecheckHint
	return ActionVerification{
		State:        VerificationUnverified,
		Reason:       reason,
		Effect:       effect,
		Route:        route,
		DeliveryMode: delivery,
		Committed:    committedPtr,
		ObservedVal:  safeObs,
		ExpectedVal:  safeExp,
		FollowUpHint: &hint,
	}, true
}

func hasIndependentEvidence(items []VerificationEvidence) bool {
	for _, ev := range items {
		if _, ok := confirmedEvidenceKinds[strings.ToLower(strings.TrimSpace(ev.Kind))]; ok {
			return true
		}
	}
	return false
}

func maskOptional(val *string, maskSensitive bool) *string {
	if val == nil {
		return nil
	}
	if maskSensitive {
		masked := ports.FixedPasswordMask
		return &masked
	}
	v := *val
	return &v
}

// ToggleStore manages the default-off master Computer Use toggle file
// ($ELLO_HOME/computer-use.json) and ELLO_ALLOW_COMPUTER_USE environment override.
//
// Security Invariant: if computer-use.json exists as a symlink/junction, cannot
// be read, contains malformed JSON, or omits the "enabled" boolean, ReadState
// fails closed (Enabled=false, Source="config_error") and NEVER falls back to
// ELLO_ALLOW_COMPUTER_USE.
type ToggleStore struct {
	configPath string
	lookupEnv  func(string) (string, bool)
	clock      func() time.Time
}

// NewComputerToggleStore constructs a ToggleStore under elloHome.
func NewComputerToggleStore(elloHome string, lookupEnv func(string) (string, bool), clock func() time.Time) *ToggleStore {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &ToggleStore{
		configPath: filepath.Join(elloHome, ComputerUseConfigFilename),
		lookupEnv:  lookupEnv,
		clock:      clock,
	}
}

type toggleFilePayload struct {
	Enabled   *bool   `json:"enabled"`
	UpdatedAt *string `json:"updated_at,omitempty"`
}

// ReadState returns the current toggle state, defaulting to disabled and
// failing closed on symlink/junction or corrupted config files.
func (s *ToggleStore) ReadState() ConfigState {
	isLink, err := safefs.IsSymlinkOrReparsePoint(s.configPath)
	if err == nil {
		if isLink {
			return ConfigState{Enabled: false, Source: "config_error", ConfigPath: s.configPath}
		}
		raw, rErr := os.ReadFile(s.configPath)
		if rErr != nil {
			return ConfigState{Enabled: false, Source: "config_error", ConfigPath: s.configPath}
		}
		var parsed toggleFilePayload
		if json.Unmarshal(raw, &parsed) != nil || parsed.Enabled == nil {
			return ConfigState{Enabled: false, Source: "config_error", ConfigPath: s.configPath}
		}
		return ConfigState{
			Enabled:    *parsed.Enabled,
			Source:     "config_file",
			ConfigPath: s.configPath,
			UpdatedAt:  ports.CloneStrPtr(parsed.UpdatedAt),
		}
	}
	if !errors.Is(err, os.ErrNotExist) {
		return ConfigState{Enabled: false, Source: "config_error", ConfigPath: s.configPath}
	}

	if envVal, ok := s.lookupEnv(ComputerUseEnvVar); ok {
		switch strings.ToLower(strings.TrimSpace(envVal)) {
		case "1", "true", "yes", "on":
			return ConfigState{
				Enabled:    true,
				Source:     "env",
				ConfigPath: s.configPath,
			}
		}
	}
	return ConfigState{
		Enabled:    false,
		Source:     "default_off",
		ConfigPath: s.configPath,
	}
}

// WriteEnabled atomically persists the master Computer Use toggle via safefs.
func (s *ToggleStore) WriteEnabled(enabled bool) (ConfigState, error) {
	if isLink, err := safefs.IsSymlinkOrReparsePoint(s.configPath); err == nil && isLink {
		return ConfigState{}, errno.SymlinkNotAllowed.WithMessage("computer-use.json must not be a symlink or junction.")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ConfigState{}, err
	}
	updatedAt := s.clock().UTC().Format("2006-01-02T15:04:05.000Z")
	if err := ports.WriteJSONAtomic(s.configPath, toggleFilePayload{
		Enabled:   &enabled,
		UpdatedAt: &updatedAt,
	}); err != nil {
		return ConfigState{}, err
	}
	return ConfigState{
		Enabled:    enabled,
		Source:     "config_file",
		ConfigPath: s.configPath,
		UpdatedAt:  &updatedAt,
	}, nil
}

type callerBucket struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// RateLimiter enforces per-caller token-bucket rate limits backed by
// golang.org/x/time/rate with an injectable clock for deterministic tests and
// automatic idle-bucket eviction to keep memory bounded in long-lived servers.
type RateLimiter struct {
	mu      sync.Mutex
	maxOps  int
	window  time.Duration
	limit   rate.Limit
	clock   func() time.Time
	buckets map[string]*callerBucket
}

// NewComputerRateLimiter constructs a token-bucket RateLimiter allowing
// up to maxOps operations per window per caller key.
func NewComputerRateLimiter(maxOps int, window time.Duration, clock func() time.Time) *RateLimiter {
	if maxOps < 1 {
		maxOps = 30
	}
	if window <= 0 {
		window = time.Minute
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &RateLimiter{
		maxOps:  maxOps,
		window:  window,
		limit:   rate.Limit(float64(maxOps) / window.Seconds()),
		clock:   clock,
		buckets: make(map[string]*callerBucket),
	}
}

// BucketCount returns the number of active caller buckets currently retained.
func (l *RateLimiter) BucketCount() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Allow checks and consumes one token for callerKey at l.clock(), returning
// errno.RateLimited (HTTP 429) when the caller's budget is exhausted.
func (l *RateLimiter) Allow(callerKey string) error {
	if l == nil {
		return nil
	}
	key := strings.TrimSpace(callerKey)
	if key == "" {
		key = "default"
	}
	now := l.clock()

	l.mu.Lock()
	defer l.mu.Unlock()
	l.evictIdleLocked(now)

	bucket, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxRateLimiterBuckets {
			l.evictOldestLocked()
		}
		bucket = &callerBucket{
			limiter:  rate.NewLimiter(l.limit, l.maxOps),
			lastSeen: now,
		}
		l.buckets[key] = bucket
	}
	bucket.lastSeen = now
	if !bucket.limiter.AllowN(now, 1) {
		return errno.RateLimited.WithMessage("Computer Use rate limit exceeded; retry later.")
	}
	return nil
}

func (l *RateLimiter) evictIdleLocked(now time.Time) {
	idleTTL := 2 * l.window
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) >= idleTTL {
			delete(l.buckets, k)
		}
	}
}

func (l *RateLimiter) evictOldestLocked() {
	var oldestKey string
	var oldestAt time.Time
	for k, b := range l.buckets {
		if oldestKey == "" || b.lastSeen.Before(oldestAt) {
			oldestKey = k
			oldestAt = b.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}

// AuditLog retains a bounded ring of redacted AuditEntry items.
type AuditLog struct {
	mu       sync.Mutex
	capacity int
	redactor *eventbus.SecretRedactor
	entries  []AuditEntry
}

// NewComputerAuditLog constructs a bounded AuditLog.
func NewComputerAuditLog(capacity int, redactor *eventbus.SecretRedactor) *AuditLog {
	if capacity < 1 {
		capacity = defaultAuditCap
	}
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	return &AuditLog{
		capacity: capacity,
		redactor: redactor,
		entries:  make([]AuditEntry, 0, min(capacity, 32)),
	}
}

// Record scrubs entry through SecretRedactor (including extraSecrets) before storing.
func (a *AuditLog) Record(entry AuditEntry, extraSecrets ...string) {
	if a == nil {
		return
	}
	entry.Detail = ports.SanitizeText(a.redactor, entry.Detail, extraSecrets)
	if len(entry.ArgsDigest) > 0 {
		redacted := ports.SanitizeText(a.redactor, string(entry.ArgsDigest), extraSecrets)
		if json.Valid([]byte(redacted)) {
			entry.ArgsDigest = json.RawMessage(redacted)
		} else {
			encoded, _ := json.Marshal(redacted)
			entry.ArgsDigest = encoded
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.entries) >= a.capacity {
		copy(a.entries, a.entries[1:])
		a.entries[len(a.entries)-1] = entry
		return
	}
	a.entries = append(a.entries, entry)
}

// Entries returns a defensive copy of recorded audit entries.
func (a *AuditLog) Entries() []AuditEntry {
	if a == nil {
		return []AuditEntry{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuditEntry, len(a.entries))
	copy(out, a.entries)
	return out
}
