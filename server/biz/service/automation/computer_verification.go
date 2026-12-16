package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	snapshotRecheckHint = "Action outcome could not be independently verified; run `ello computer snapshot` to inspect the window state."
	defaultAuditCap     = 256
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
	action ComputerActionKind,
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
		commitLabel := firstNonEmpty(committedNorm, "n/a")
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
	action ComputerActionKind,
	effect, route, delivery string,
	committedPtr *string,
	errCode string,
	observedVal, expectedVal, safeObs, safeExp *string,
) (ActionVerification, bool) {
	if _, bad := contradictedErrorCodes[errCode]; bad || effect == "contradicted" {
		cause := firstNonEmpty(errCode, effect)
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
	action ComputerActionKind,
	effect, route, delivery, committedNorm string,
	committedPtr *string,
	errCode string,
	hasEvidence bool,
	safeObs, safeExp *string,
) (ActionVerification, bool) {
	var reason string
	switch {
	case effect == "refused":
		reason = fmt.Sprintf("Action %q was refused by driver (%s).", action, firstNonEmpty(errCode, "refused"))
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
		masked := FixedPasswordMask
		return &masked
	}
	v := *val
	return &v
}

// ComputerToggleStore manages the default-off master Computer Use toggle file
// ($ELLO_HOME/computer-use.json) and ELLO_ALLOW_COMPUTER_USE environment override.
type ComputerToggleStore struct {
	configPath string
	lookupEnv  func(string) (string, bool)
	clock      func() time.Time
}

// NewComputerToggleStore constructs a ComputerToggleStore under elloHome.
func NewComputerToggleStore(elloHome string, lookupEnv func(string) (string, bool), clock func() time.Time) *ComputerToggleStore {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &ComputerToggleStore{
		configPath: filepath.Join(elloHome, ComputerUseConfigFilename),
		lookupEnv:  lookupEnv,
		clock:      clock,
	}
}

type toggleFilePayload struct {
	Enabled   *bool   `json:"enabled"`
	UpdatedAt *string `json:"updated_at,omitempty"`
}

// ReadState returns the current toggle state, defaulting to disabled.
func (s *ComputerToggleStore) ReadState() ComputerConfigState {
	if isLink, err := isSymlinkOrReparsePoint(s.configPath); err == nil && !isLink {
		if raw, rErr := os.ReadFile(s.configPath); rErr == nil {
			var parsed toggleFilePayload
			if json.Unmarshal(raw, &parsed) == nil && parsed.Enabled != nil {
				return ComputerConfigState{
					Enabled:    *parsed.Enabled,
					Source:     "config_file",
					ConfigPath: s.configPath,
					UpdatedAt:  cloneStrPtr(parsed.UpdatedAt),
				}
			}
		}
	}
	if envVal, ok := s.lookupEnv(ComputerUseEnvVar); ok {
		switch strings.ToLower(strings.TrimSpace(envVal)) {
		case "1", "true", "yes", "on":
			return ComputerConfigState{
				Enabled:    true,
				Source:     "env",
				ConfigPath: s.configPath,
			}
		}
	}
	return ComputerConfigState{
		Enabled:    false,
		Source:     "default_off",
		ConfigPath: s.configPath,
	}
}

// WriteEnabled atomically persists the master Computer Use toggle.
func (s *ComputerToggleStore) WriteEnabled(enabled bool) (ComputerConfigState, error) {
	if isLink, err := isSymlinkOrReparsePoint(s.configPath); err == nil && isLink {
		return ComputerConfigState{}, errno.SymlinkNotAllowed.WithMessage("computer-use.json must not be a symlink or junction.")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ComputerConfigState{}, err
	}
	updatedAt := s.clock().UTC().Format("2006-01-02T15:04:05.000Z")
	if err := writeJSONAtomic(s.configPath, toggleFilePayload{
		Enabled:   &enabled,
		UpdatedAt: &updatedAt,
	}); err != nil {
		return ComputerConfigState{}, err
	}
	return ComputerConfigState{
		Enabled:    enabled,
		Source:     "config_file",
		ConfigPath: s.configPath,
		UpdatedAt:  &updatedAt,
	}, nil
}

// ComputerRateLimiter enforces per-caller sliding-window rate limits for
// Computer Use operations using an injectable clock for deterministic tests.
type ComputerRateLimiter struct {
	mu      sync.Mutex
	maxOps  int
	window  time.Duration
	clock   func() time.Time
	buckets map[string][]time.Time
}

// NewComputerRateLimiter constructs a sliding-window ComputerRateLimiter.
func NewComputerRateLimiter(maxOps int, window time.Duration, clock func() time.Time) *ComputerRateLimiter {
	if maxOps < 1 {
		maxOps = 30
	}
	if window <= 0 {
		window = time.Minute
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &ComputerRateLimiter{
		maxOps:  maxOps,
		window:  window,
		clock:   clock,
		buckets: make(map[string][]time.Time),
	}
}

// Allow checks and records one invocation for callerKey, returning
// errno.RateLimited (HTTP 429) when the window limit is exceeded.
func (l *ComputerRateLimiter) Allow(callerKey string) error {
	if l == nil {
		return nil
	}
	key := strings.TrimSpace(callerKey)
	if key == "" {
		key = "default"
	}
	now := l.clock()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()
	prev := l.buckets[key]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.maxOps {
		l.buckets[key] = kept
		return errno.RateLimited.WithMessage("Computer Use rate limit exceeded; retry later.")
	}
	l.buckets[key] = append(kept, now)
	return nil
}

// ComputerAuditLog retains a bounded ring of redacted ComputerAuditEntry items.
type ComputerAuditLog struct {
	mu       sync.Mutex
	capacity int
	redactor *eventbus.SecretRedactor
	entries  []ComputerAuditEntry
}

// NewComputerAuditLog constructs a bounded ComputerAuditLog.
func NewComputerAuditLog(capacity int, redactor *eventbus.SecretRedactor) *ComputerAuditLog {
	if capacity < 1 {
		capacity = defaultAuditCap
	}
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	return &ComputerAuditLog{
		capacity: capacity,
		redactor: redactor,
		entries:  make([]ComputerAuditEntry, 0, min(capacity, 32)),
	}
}

// Record scrubs entry through SecretRedactor (including extraSecrets) before storing.
func (a *ComputerAuditLog) Record(entry ComputerAuditEntry, extraSecrets ...string) {
	if a == nil {
		return
	}
	entry.Detail = sanitizeText(a.redactor, entry.Detail, extraSecrets)
	if len(entry.ArgsDigest) > 0 {
		redacted := sanitizeText(a.redactor, string(entry.ArgsDigest), extraSecrets)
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
func (a *ComputerAuditLog) Entries() []ComputerAuditEntry {
	if a == nil {
		return []ComputerAuditEntry{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]ComputerAuditEntry, len(a.entries))
	copy(out, a.entries)
	return out
}
