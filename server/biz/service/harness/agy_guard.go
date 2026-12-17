package harness

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// AGY compliance constants governing client identity, concurrency, and appeal routing.
const (
	MinAgyVersion        = "0.1.0"
	AgyClientName        = "ello"
	AgyClientTitle       = "Ello"
	AgyClientVersion     = "0.2.0"
	AgyDefaultAppealURL  = "https://support.google.com/accounts/contact/disabled2"
	AgyMaxConcurrentRuns = 2
	AgyMinStaggerMS      = 300
)

// AgyProhibitedSpoofNames are clientInfo names forbidden by compliance redlines.
var AgyProhibitedSpoofNames = map[string]struct{}{
	"antigravity":        {},
	"antigravity-ide":    {},
	"agy":                {},
	"google-antigravity": {},
	"cloudcode":          {},
	"gemini-code-assist": {},
}

// AgyStrippedACPEnvNames lists proxy/override env variables stripped before
// launching `agy --acp` to enforce honest direct official transport.
var AgyStrippedACPEnvNames = map[string]struct{}{
	"AGY_API_BASE_URL":             {},
	"AGY_ENDPOINT":                 {},
	"AGY_CUSTOM_ENDPOINT":          {},
	"ANTIGRAVITY_BASE_URL":         {},
	"ANTIGRAVITY_API_URL":          {},
	"GOOGLE_CLOUDCODE_URL":         {},
	"CLOUDCODE_BASE_URL":           {},
	"HTTP_PROXY_OVERRIDE":          {},
	"HTTPS_PROXY_OVERRIDE":         {},
	"NODE_TLS_REJECT_UNAUTHORIZED": {},
}

// DefaultAgyCommands lists canonical AGY slash commands.
var DefaultAgyCommands = []SlashCommandSpec{
	{Name: "/compact", Description: "Compact AGY session context", Source: "provider"},
	{Name: "/clear", Description: "Clear AGY conversation history", Source: "provider"},
	{Name: "/usage", Description: "Inspect AGY quota buckets", Source: "provider"},
	{Name: "/model", Description: "Switch AGY model family", Source: "provider"},
}

// DefaultAgyModels lists default AGY model capability schemas.
var DefaultAgyModels = []ModelCapabilitySchema{
	{
		ModelID:          "gemini-3-pro",
		DisplayName:      "Gemini 3 Pro",
		RoutingGroup:     strPtr("Gemini Pro"),
		ContextWindow:    1_000_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high"},
		Fast:             false,
		Ultracode:        false,
		SupportsVision:   true,
		ProviderCommands: DefaultAgyCommands,
	},
	{
		ModelID:          "gemini-3-flash",
		DisplayName:      "Gemini 3 Flash",
		RoutingGroup:     strPtr("Gemini Flash"),
		ContextWindow:    1_000_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		ProviderCommands: DefaultAgyCommands,
	},
	{
		ModelID:          "claude-sonnet-4-6",
		DisplayName:      "Claude Sonnet 4.6 (via AGY)",
		RoutingGroup:     strPtr("Claude via AGY"),
		ContextWindow:    200_000,
		Available:        true,
		EffortLevels:     []string{"low", "medium", "high"},
		Fast:             true,
		Ultracode:        false,
		SupportsVision:   true,
		ProviderCommands: DefaultAgyCommands,
	},
}

var (
	agyToSPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)terms\s+of\s+service`),
		regexp.MustCompile(`(?i)account\s+(has\s+been\s+)?(suspended|disabled|banned|terminated|restricted)`),
		regexp.MustCompile(`(?i)unauthorized\s+third[-\s]?party\s+client`),
		regexp.MustCompile(`(?i)policy\s+violation`),
		regexp.MustCompile(`(?i)abuse\s+detected`),
		regexp.MustCompile(`(?i)\btos_violation\b`),
	}
	agyAppealURLPattern = regexp.MustCompile(`https://[^\s"'<>]+`)
)

// AgyClientInfo identifies Ello honestly during ACP initialize handshakes.
type AgyClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

// BuildAgyClientInfo builds an honest ACP `clientInfo` payload and rejects any
// attempt to spoof Google / Antigravity client names.
func BuildAgyClientInfo(name, version string) (AgyClientInfo, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		n = AgyClientName
	}
	if _, forbidden := AgyProhibitedSpoofNames[strings.ToLower(n)]; forbidden {
		return AgyClientInfo{}, errno.InvalidRequest.WithMessage(fmt.Sprintf("prohibited spoofed ACP clientInfo name %q", n))
	}
	v := strings.TrimSpace(version)
	if v == "" {
		v = AgyClientVersion
	}
	return AgyClientInfo{
		Name:    n,
		Title:   AgyClientTitle,
		Version: v,
	}, nil
}

// AssertNotToollessProxyArgv rejects `--tools=""` / `--tools none` / `--no-tools`
// flags that would turn `agy` into a prohibited toolless API proxy.
func AssertNotToollessProxyArgv(argv []string) error {
	for i := 0; i < len(argv); i++ {
		arg := strings.TrimSpace(argv[i])
		lower := strings.ToLower(arg)
		if lower == "--no-tools" || lower == "--tools=" || lower == "--tools=none" || lower == "--tools=\"\"" {
			return errno.InvalidRequest.WithMessage("toolless proxy invocation of agy CLI is prohibited")
		}
		if lower == "--tools" && i+1 < len(argv) {
			next := strings.ToLower(strings.TrimSpace(argv[i+1]))
			if next == "" || next == "none" || next == `""` {
				return errno.InvalidRequest.WithMessage("toolless proxy invocation of agy CLI is prohibited")
			}
		}
	}
	return nil
}

// SanitizeAgyACPEnv filters both DefaultDeniedEnvNames and AgyStrippedACPEnvNames
// before starting `agy --acp` or `agy chat`.
func SanitizeAgyACPEnv(base []string, overrides map[string]string) []string {
	return SanitizeAgyACPEnvWithExtraPass(base, overrides, nil)
}

// SanitizeAgyACPEnvWithExtraPass filters DefaultDeniedEnvNames (honoring
// extraPass for explicit single-run keys such as ELLO_RUN_TOKEN) and
// AgyStrippedACPEnvNames before starting `agy --acp` or `agy chat`.
func SanitizeAgyACPEnvWithExtraPass(base []string, overrides map[string]string, extraPass map[string]struct{}) []string {
	filtered := FilterSubprocessEnv(base, overrides, extraPass)
	out := make([]string, 0, len(filtered))
	for _, kv := range filtered {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, stripped := AgyStrippedACPEnvNames[strings.ToUpper(k)]; stripped {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// AgyToSMatch holds structured evidence when an AGY ToS / suspension error is detected.
type AgyToSMatch struct {
	Reason    string
	ErrorCode string
	AppealURL string
}

// DetectToSViolation scans stderr/error payloads for Google Antigravity ToS
// violation or account suspension signals.
func DetectToSViolation(text string) *AgyToSMatch {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil
	}
	matched := false
	for _, pat := range agyToSPatterns {
		if pat.MatchString(clean) {
			matched = true
			break
		}
	}
	if !matched {
		return nil
	}
	appeal := AgyDefaultAppealURL
	if rawURL := agyAppealURLPattern.FindString(clean); rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil && u.Scheme == "https" && isGoogleSupportHost(u.Hostname()) {
			appeal = rawURL
		}
	}
	reason := clean
	if len(reason) > 300 {
		reason = reason[:300]
	}
	return &AgyToSMatch{
		Reason:    reason,
		ErrorCode: errno.TosViolation.Key,
		AppealURL: appeal,
	}
}

func isGoogleSupportHost(host string) bool {
	h := strings.ToLower(host)
	return h == "support.google.com" || h == "accounts.google.com" || h == "antigravity.google" || strings.HasSuffix(h, ".google.com")
}

// ClassifyAgyError classifies AGY CLI/ACP error messages into canonical errno values.
func ClassifyAgyError(text string) *errno.ErrNo {
	if m := DetectToSViolation(text); m != nil {
		e := errno.TosViolation.WithMessage(m.Reason)
		return &e
	}
	lower := strings.ToLower(text)
	authMarkers := []string{"401", "unauthorized", "not logged in", "agy acp --login", "agy --login", "sign in required", "unauthenticated", "oauth"}
	for _, m := range authMarkers {
		if strings.Contains(lower, m) {
			e := errno.HarnessAuthRequired.WithMessage("AGY authentication required; sign in with Google via AGY auth flow.")
			return &e
		}
	}
	quotaMarkers := []string{"429", "quota", "rate limit", "exhausted", "resource_exhausted"}
	for _, m := range quotaMarkers {
		if strings.Contains(lower, m) {
			e := errno.HarnessQuotaExceeded.WithMessage("AGY quota or rate limit exceeded.")
			return &e
		}
	}
	return nil
}

// AgyCircuitBreaker enforces a hard stop on all AGY subprocess launches after
// a ToS violation or billing-guard trip until an explicit human reset.
type AgyCircuitBreaker struct {
	clock func() time.Time

	mu              sync.Mutex
	open            bool
	trippedAt       string
	reason          string
	errorCode       string
	appealURL       string
	blockedAttempts int
}

// NewAgyCircuitBreaker constructs a closed AgyCircuitBreaker.
func NewAgyCircuitBreaker(clock func() time.Time) *AgyCircuitBreaker {
	return &AgyCircuitBreaker{clock: clock}
}

// Trip opens the circuit breaker and records the triggering reason and code.
func (cb *AgyCircuitBreaker) Trip(reason, errorCode, appealURL string) CircuitBreakerSnapshot {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.open = true
	if cb.trippedAt == "" {
		cb.trippedAt = nowISO(cb.clock)
	}
	cb.reason = strings.TrimSpace(reason)
	if errorCode == "" {
		errorCode = errno.TosViolation.Key
	}
	cb.errorCode = errorCode
	if appealURL != "" {
		cb.appealURL = appealURL
	} else if cb.appealURL == "" {
		cb.appealURL = AgyDefaultAppealURL
	}
	return cb.snapshotLocked()
}

// AssertClosed returns errno.TosViolation when tripped (incrementing blockedAttempts).
func (cb *AgyCircuitBreaker) AssertClosed() error {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if !cb.open {
		return nil
	}
	cb.blockedAttempts++
	msg := cb.reason
	if msg == "" {
		msg = "AGY circuit breaker is open; manual reset is required."
	}
	return errno.TosViolation.WithMessage(msg)
}

// IsOpen reports whether the breaker is currently tripped.
func (cb *AgyCircuitBreaker) IsOpen() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.open
}

// Reset clears the circuit breaker back to closed state (human-initiated).
func (cb *AgyCircuitBreaker) Reset() CircuitBreakerSnapshot {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.open = false
	cb.trippedAt = ""
	cb.reason = ""
	cb.errorCode = ""
	cb.appealURL = ""
	cb.blockedAttempts = 0
	return cb.snapshotLocked()
}

// Snapshot returns a point-in-time read-only view of the breaker.
func (cb *AgyCircuitBreaker) Snapshot() CircuitBreakerSnapshot {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.snapshotLocked()
}

func (cb *AgyCircuitBreaker) snapshotLocked() CircuitBreakerSnapshot {
	state := "closed"
	if cb.open {
		state = "open"
	}
	return CircuitBreakerSnapshot{
		State:           state,
		TrippedAt:       strPtr(cb.trippedAt),
		Reason:          strPtr(cb.reason),
		ErrorCode:       strPtr(cb.errorCode),
		AppealURL:       strPtr(cb.appealURL),
		BlockedAttempts: cb.blockedAttempts,
	}
}

// FoldAgyModelFamilies normalizes AGY model identifiers into UI routing groups.
func FoldAgyModelFamilies(models []ModelCapabilitySchema) []ModelCapabilitySchema {
	out := make([]ModelCapabilitySchema, 0, len(models))
	for _, m := range models {
		mc := m
		if mc.RoutingGroup == nil || *mc.RoutingGroup == "" {
			mc.RoutingGroup = strPtr(deriveAgyRoutingGroup(mc.ModelID, mc.DisplayName))
		}
		out = append(out, mc)
	}
	return out
}

func deriveAgyRoutingGroup(modelID, displayName string) string {
	lowerID := strings.ToLower(strings.TrimSpace(modelID))
	lowerName := strings.ToLower(strings.TrimSpace(displayName))
	switch {
	case strings.Contains(lowerID, "claude") || strings.Contains(lowerName, "claude"):
		return "Claude"
	case strings.Contains(lowerID, "orchestrator") || strings.Contains(lowerName, "orchestrator"):
		return "Orchestrator"
	case strings.Contains(lowerID, "flash") || strings.Contains(lowerName, "flash"):
		return "Gemini Flash"
	default:
		return "Gemini Pro"
	}
}
