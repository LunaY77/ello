package agy

// AGY compliance guards, ToS circuit breaker, isolated ACP dynamic model
// discovery, and model-family folding.
//
// Security & compliance invariants:
//   - Before spawning `agy acp`, background probes verify via `os.OpenRoot` +
//     per-segment `Lstat` (rejecting symlinks and Windows NTFS reparse points)
//     that the host home contains at least one non-sensitive AGY initialization
//     seed file (`~/.gemini/antigravity-cli/{settings.json,cache/onboarding.json,
//     cache/default_project_id.txt,cache/antigravity-keyring-unavailable}` or
//     root-level `~/.gemini/{settings.json,cache/antigravity-keyring-unavailable}`).
//     Fresh or empty-HOME hosts return `authenticated=false` immediately without
//     launching `agy acp` or triggering host-browser SSO popups.
//   - Isolated probes (`agy acp` and `agy -p /usage`) run with non-interactive,
//     no-browser environment guards (`AGY_CLI_NONINTERACTIVE_HEADLESS=1`,
//     `NO_BROWSER=1`, `BROWSER=false`, `SSH_CONNECTION`, `SSH_CLIENT`,
//     `SSH_TTY`, with `DISPLAY`/`WAYLAND_DISPLAY` stripped, and on non-Windows
//     platforms a process-wide read-only temp shim directory containing 0755
//     no-op `open` and `xdg-open` scripts prepended to `PATH`). `agy acp`
//     probes additionally run inside an ephemeral 0700 temp directory with
//     dedicated `--app-data-dir` and `--gemini-dir`, copying ONLY non-sensitive
//     read-only seed files via os.Lstat so host `~/.gemini` state and
//     conversation DBs are never mutated and credentials are never copied or
//     logged.
//   - Transient cold-start, network, or generic JSON-RPC `-32000` errors without
//     confirmed unauthenticated evidence NEVER report or cache `authenticated=false`.
//   - BuildClientInfo rejects any spoofed Google/Antigravity client name, and
//     AssertNotToollessProxyArgv rejects toolless proxy invocations.
//   - Any ToS violation trips CircuitBreaker open and evicts the ACP pool until
//     explicit human reset.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// AGY compliance constants governing client identity, concurrency, and appeal routing.
const (
	MinAgyVersion        = "0.1.0"
	ClientName           = "ello"
	ClientTitle          = "Ello"
	ClientVersion        = "0.2.0"
	DefaultAppealURL     = "https://support.google.com/accounts/contact/disabled2"
	MaxConcurrentRuns    = 2
	MinStaggerMS         = 300
	agyDiscoveryCacheTTL = 60 * time.Second
	agyDiscoveryTimeout  = 25 * time.Second
	agyDiscoveryCloseTO  = 2 * time.Second
	agyProbeSeedMaxBytes = 1024 * 1024
	agyDefaultCtxWindow  = 1_000_000
	agyDefaultAppDataDir = "antigravity-cli"
)

// ProhibitedSpoofNames are clientInfo names forbidden by compliance redlines.
var ProhibitedSpoofNames = map[string]struct{}{
	"antigravity":        {},
	"antigravity-ide":    {},
	"agy":                {},
	"google-antigravity": {},
	"cloudcode":          {},
	"gemini-code-assist": {},
}

// StrippedACPEnvNames lists proxy/override env variables stripped before
// launching `agy acp` to enforce honest direct official transport.
var StrippedACPEnvNames = map[string]struct{}{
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
var DefaultAgyCommands = []core.SlashCommandSpec{
	{Name: "/compact", Description: "Compact AGY session context", Source: "provider"},
	{Name: "/clear", Description: "Clear AGY conversation history", Source: "provider"},
	{Name: "/usage", Description: "Inspect AGY quota buckets", Source: "provider"},
	{Name: "/model", Description: "Switch AGY model family", Source: "provider"},
}

// DefaultAgyModels lists default AGY model capability schemas.
var DefaultAgyModels = []core.ModelCapabilitySchema{
	{
		ModelID:          "gemini-3-pro",
		DisplayName:      "Gemini 3 Pro",
		RoutingGroup:     core.StrPtr("Gemini Pro"),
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
		RoutingGroup:     core.StrPtr("Gemini Flash"),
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
		RoutingGroup:     core.StrPtr("Claude via AGY"),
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
	agyHTTP401Pattern   = regexp.MustCompile(`(?i)\b(?:http(?:/\d(?:\.\d)?)?\s+401|status(?:\s+code)?[\s:=]+401|401\s+unauthorized)\b`)
)

// ClientInfo identifies Ello honestly during ACP initialize handshakes.
type ClientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

// BuildClientInfo builds an honest ACP `clientInfo` payload and rejects any
// attempt to spoof Google / Antigravity client names.
func BuildClientInfo(name, version string) (ClientInfo, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		n = ClientName
	}
	if _, forbidden := ProhibitedSpoofNames[strings.ToLower(n)]; forbidden {
		return ClientInfo{}, errno.InvalidRequest.WithMessage(fmt.Sprintf("prohibited spoofed ACP clientInfo name %q", n))
	}
	v := strings.TrimSpace(version)
	if v == "" {
		v = ClientVersion
	}
	return ClientInfo{
		Name:    n,
		Title:   ClientTitle,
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

// SanitizeACPEnv filters both core.DefaultDeniedEnvNames and StrippedACPEnvNames
// before starting `agy acp` or `agy chat`.
func SanitizeACPEnv(base []string, overrides map[string]string) []string {
	return SanitizeACPEnvWithExtraPass(base, overrides, nil)
}

// SanitizeACPEnvWithExtraPass filters core.DefaultDeniedEnvNames (honoring
// extraPass for explicit single-run keys such as ELLO_RUN_TOKEN) and
// StrippedACPEnvNames before starting `agy acp`.
func SanitizeACPEnvWithExtraPass(base []string, overrides map[string]string, extraPass map[string]struct{}) []string {
	filtered := core.FilterSubprocessEnv(base, overrides, extraPass)
	out := make([]string, 0, len(filtered))
	for _, kv := range filtered {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, stripped := StrippedACPEnvNames[strings.ToUpper(k)]; stripped {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// ToSMatch holds structured evidence when an AGY ToS / suspension error is detected.
type ToSMatch struct {
	Reason    string
	ErrorCode string
	AppealURL string
}

// DetectToSViolation scans stderr/error payloads for Google Antigravity ToS
// violation or account suspension signals.
func DetectToSViolation(text string) *ToSMatch {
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
	appeal := DefaultAppealURL
	if rawURL := agyAppealURLPattern.FindString(clean); rawURL != "" {
		if u, err := url.Parse(rawURL); err == nil && u.Scheme == "https" && isGoogleSupportHost(u.Hostname()) {
			appeal = rawURL
		}
	}
	reason := clean
	if len(reason) > 300 {
		reason = reason[:300]
	}
	return &ToSMatch{
		Reason:    reason,
		ErrorCode: errno.HarnessPolicyViolation.Code,
		AppealURL: appeal,
	}
}

func isGoogleSupportHost(host string) bool {
	h := strings.ToLower(host)
	return h == "support.google.com" || h == "accounts.google.com" || h == "antigravity.google" || strings.HasSuffix(h, ".google.com")
}

// ClassifyError classifies AGY CLI/ACP error messages into canonical *errno.Error values.
func ClassifyError(text string) *errno.Error {
	if m := DetectToSViolation(text); m != nil {
		return errno.HarnessPolicyViolation.
			WithMessage(m.Reason).
			WithDiag(errno.Diagnosis{
				Category: errno.CategoryPolicy,
				Stage:    errno.StageHarnessExec,
				Reason:   "agy_tos_violation",
				Provider: "agy",
			})
	}
	lower := strings.ToLower(text)
	if !isTransientAgyProbeError(nil, text) {
		if isConfirmedAgyAuthMessage(text) || strings.Contains(lower, "oauth") {
			return errno.HarnessAuthRequired.
				WithMessage("AGY authentication required; sign in with Google via AGY auth flow.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "agy_auth_required",
					Provider: "agy",
				})
		}
	}
	quotaMarkers := []string{"429", "quota", "rate limit", "exhausted", "resource_exhausted"}
	for _, m := range quotaMarkers {
		if strings.Contains(lower, m) {
			return errno.UpstreamRateLimited.
				WithMessage("AGY quota or rate limit exceeded.").
				WithDetails(map[string]string{"provider": "agy"}).
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryUpstream,
					Stage:    errno.StageHarnessExec,
					Reason:   "agy_rate_limited",
					Provider: "agy",
				})
		}
	}
	overflowMarkers := []string{"context length", "context window", "maximum context", "too many tokens"}
	for _, m := range overflowMarkers {
		if strings.Contains(lower, m) {
			return errno.HarnessContextOverflow.
				WithMessage("AGY conversation context exceeds the model window.").
				WithDiag(errno.Diagnosis{
					Category: errno.CategoryValidation,
					Stage:    errno.StageHarnessExec,
					Reason:   "agy_context_overflow",
					Provider: "agy",
				})
		}
	}
	return nil
}

// CircuitBreaker enforces a hard stop on all AGY subprocess launches after a
// ToS violation or billing-guard trip until an explicit human reset.
type CircuitBreaker struct {
	clock func() time.Time

	mu              sync.Mutex
	open            bool
	trippedAt       string
	reason          string
	errorCode       string
	appealURL       string
	blockedAttempts int
}

// NewCircuitBreaker constructs a closed CircuitBreaker.
func NewCircuitBreaker(clock func() time.Time) *CircuitBreaker {
	return &CircuitBreaker{clock: clock}
}

// Trip opens the circuit breaker and records the triggering reason and code.
func (cb *CircuitBreaker) Trip(reason, errorCode, appealURL string) core.CircuitBreakerSnapshot {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.open = true
	if cb.trippedAt == "" {
		cb.trippedAt = core.NowISO(cb.clock)
	}
	cb.reason = strings.TrimSpace(reason)
	if errorCode == "" {
		errorCode = errno.HarnessPolicyViolation.Code
	}
	cb.errorCode = errorCode
	if appealURL != "" {
		cb.appealURL = appealURL
	} else if cb.appealURL == "" {
		cb.appealURL = DefaultAppealURL
	}
	return cb.snapshotLocked()
}

// AssertClosed returns errno.HarnessPolicyViolation when tripped (incrementing blockedAttempts).
func (cb *CircuitBreaker) AssertClosed() error {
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
	return errno.HarnessPolicyViolation.WithMessage(msg)
}

// IsOpen reports whether the breaker is currently tripped.
func (cb *CircuitBreaker) IsOpen() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.open
}

// Reset clears the circuit breaker back to closed state (human-initiated).
func (cb *CircuitBreaker) Reset() core.CircuitBreakerSnapshot {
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
func (cb *CircuitBreaker) Snapshot() core.CircuitBreakerSnapshot {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.snapshotLocked()
}

func (cb *CircuitBreaker) snapshotLocked() core.CircuitBreakerSnapshot {
	state := "closed"
	if cb.open {
		state = "open"
	}
	return core.CircuitBreakerSnapshot{
		State:           state,
		TrippedAt:       core.StrPtr(cb.trippedAt),
		Reason:          core.StrPtr(cb.reason),
		ErrorCode:       core.StrPtr(cb.errorCode),
		AppealURL:       core.StrPtr(cb.appealURL),
		BlockedAttempts: cb.blockedAttempts,
	}
}

// --- Isolated ACP Probe & Cache ---

type agyDiscoverySnapshot struct {
	models    []core.ModelCapabilitySchema
	authKnown bool
	authed    bool
}

type agyProbeCache struct {
	mu       sync.Mutex
	hasValue bool
	probedAt time.Time
	snapshot agyDiscoverySnapshot
}

func newAgyProbeCache() *agyProbeCache {
	return &agyProbeCache{}
}

func (c *agyProbeCache) get(now time.Time) (agyDiscoverySnapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasValue || now.Sub(c.probedAt) >= agyDiscoveryCacheTTL {
		return agyDiscoverySnapshot{}, false
	}
	return cloneAgyDiscoverySnapshot(c.snapshot), true
}

func (c *agyProbeCache) isFresh(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hasValue && now.Sub(c.probedAt) < agyDiscoveryCacheTTL
}

func (c *agyProbeCache) set(now time.Time, snap agyDiscoverySnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hasValue = true
	c.probedAt = now
	c.snapshot = cloneAgyDiscoverySnapshot(snap)
}

func (c *agyProbeCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hasValue = false
	c.probedAt = time.Time{}
	c.snapshot = agyDiscoverySnapshot{}
}

func (c *agyProbeCache) hasFailedAuthSnapshot() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hasValue && c.snapshot.authKnown && !c.snapshot.authed
}

// setFromLiveSession updates the cache with models observed during a live ACP
// `session/new` call and reports whether Registry's outer cached ProbeResult
// should be invalidated so callers immediately observe the fresh healthy state.
func (c *agyProbeCache) setFromLiveSession(now time.Time, snap agyDiscoverySnapshot) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	wasExpired := !c.hasValue || now.Sub(c.probedAt) >= agyDiscoveryCacheTTL
	shouldNotify := wasExpired ||
		(c.snapshot.authKnown && !c.snapshot.authed) ||
		len(c.snapshot.models) != len(snap.models)
	if !shouldNotify {
		for i := range snap.models {
			if c.snapshot.models[i].ModelID != snap.models[i].ModelID {
				shouldNotify = true
				break
			}
		}
	}
	c.hasValue = true
	c.probedAt = now
	c.snapshot = cloneAgyDiscoverySnapshot(snap)
	return shouldNotify
}

func cloneAgyDiscoverySnapshot(in agyDiscoverySnapshot) agyDiscoverySnapshot {
	out := agyDiscoverySnapshot{
		authKnown: in.authKnown,
		authed:    in.authed,
	}
	if len(in.models) > 0 {
		out.models = make([]core.ModelCapabilitySchema, len(in.models))
		for i, m := range in.models {
			mc := m
			if m.EffortLevels != nil {
				mc.EffortLevels = slices.Clone(m.EffortLevels)
			}
			if m.ProviderCommands != nil {
				mc.ProviderCommands = slices.Clone(m.ProviderCommands)
			}
			out.models[i] = mc
		}
	}
	return out
}

// IsProbeCacheStale reports whether Registry's cached AGY ProbeResult should be
// refreshed because the adapter's 60s discovery TTL has expired or been invalidated.
func (a *Adapter) IsProbeCacheStale() bool {
	if !a.liveProbeEnabled || a.probeCache == nil || a.Breaker.IsOpen() {
		return false
	}
	return !a.probeCache.isFresh(a.currentTime())
}

func (a *Adapter) probeWithRefresh(ctx context.Context, forceRefresh bool) (core.ProbeResult, error) {
	var outcome core.VersionProbeOutcome
	if a.detailedProber != nil {
		outcome = a.detailedProber(ctx, a.binary)
	} else {
		installed, ver := a.versionProber(ctx, a.binary)
		outcome = core.VersionProbeOutcome{Installed: installed, Healthy: installed, Version: ver}
	}
	installed := outcome.Installed
	binHealthy := outcome.Installed && outcome.Healthy
	ver := outcome.Version

	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if binHealthy && ver != "" && core.VersionIsBelow(ver, MinAgyVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("AGY CLI %s is below recommended minimum %s.", ver, MinAgyVersion)
		upgradeHint = &hint
	} else if installed && !binHealthy && outcome.Hint != "" {
		hint := fmt.Sprintf("AGY CLI is installed but unhealthy: %s", outcome.Hint)
		upgradeHint = &hint
	}

	var authBool *bool
	authStatus := a.SignIn.Status()
	if authStatus.Authenticated != nil {
		v := *authStatus.Authenticated
		authBool = &v
	} else if authStatus.Flow != nil && authStatus.Flow.Phase == SignInSignedIn {
		t := true
		authBool = &t
	}

	var discovered []core.ModelCapabilitySchema
	if binHealthy && a.liveProbeEnabled && !a.Breaker.IsOpen() {
		snap := a.resolveAgyDiscovery(ctx, forceRefresh)
		if snap.authKnown {
			v := snap.authed
			authBool = &v
		}
		if len(snap.models) > 0 {
			discovered = snap.models
		}
	}

	breakerSnap := a.Breaker.Snapshot()
	authedOK := authBool == nil || *authBool
	healthy := binHealthy && breakerSnap.State == "closed" && authedOK

	models := discovered
	if len(models) == 0 || !healthy {
		models = FoldModelFamilies(DefaultAgyModels)
	}
	for i := range models {
		models[i].Available = healthy && models[i].Available
		models[i].CLIVersion = cliVer
		models[i].UpgradeHint = upgradeHint
	}

	authMode := core.AuthModeUnknown
	if installed {
		authMode = core.AuthModePersonalSubscription
	}
	return core.ProbeResult{
		HarnessID:        sse.HarnessAgy,
		Installed:        installed,
		Healthy:          healthy,
		Authenticated:    authBool,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     a.Capabilities(),
		Models:           models,
		ProviderCommands: slices.Clone(DefaultAgyCommands),
		SkillRoots:       []string{},
		CircuitBreaker:   breakerSnap,
		ProbedAt:         core.NowISO(a.clock),
	}, nil
}

// recordLiveSessionDiscovery hydrates probeCache from a live `session/new`
// response (or invalidates a stale unauthenticated cache entry) so a successful
// real AGY session immediately clears any prior negative probe state.
func (a *Adapter) recordLiveSessionDiscovery(availableModels []ACPAvailableModel, configOptions []ACPConfigOption) {
	if a.probeCache == nil {
		return
	}
	models := FoldACPDiscovery(availableModels, configOptions)
	if len(models) > 0 {
		snap := agyDiscoverySnapshot{
			models:    models,
			authKnown: true,
			authed:    true,
		}
		if a.probeCache.setFromLiveSession(a.currentTime(), snap) {
			a.notifyProbeCacheInvalidated()
		}
		return
	}
	a.invalidateProbeCacheIfUnhealthy()
}

// invalidateProbeCacheIfUnhealthy clears probeCache and notifies Registry when
// a real AGY session succeeds while probeCache holds an unauthenticated snapshot.
func (a *Adapter) invalidateProbeCacheIfUnhealthy() {
	if a.probeCache != nil && a.probeCache.hasFailedAuthSnapshot() {
		a.InvalidateProbeCache()
	}
}

func (a *Adapter) resolveAgyDiscovery(ctx context.Context, forceRefresh bool) agyDiscoverySnapshot {
	now := a.currentTime()
	if !forceRefresh && a.probeCache != nil {
		if cached, ok := a.probeCache.get(now); ok {
			return cached
		}
	}
	if ctx.Err() != nil {
		return agyDiscoverySnapshot{}
	}

	// Coalesce concurrent cold-start discovery probes via singleflight under a
	// detached context so cancelling one HTTP caller does not abort a shared
	// subprocess handshake for concurrent callers.
	ch := a.probeSF.DoChan("discover", func() (any, error) {
		probeCtx := context.WithoutCancel(ctx)
		snap, cacheable := a.runIsolatedAgyACPProbe(probeCtx)
		if cacheable && a.probeCache != nil {
			a.probeCache.set(a.currentTime(), snap)
		}
		return snap, nil
	})
	select {
	case res := <-ch:
		if snap, ok := res.Val.(agyDiscoverySnapshot); ok {
			return cloneAgyDiscoverySnapshot(snap)
		}
		return agyDiscoverySnapshot{}
	case <-ctx.Done():
		return agyDiscoverySnapshot{}
	}
}

// agyProbeStrippedGUIEnvNames lists display-server env variables stripped from
// background ACP discovery subprocesses so desktop open helpers (such as
// `xdg-open`) are never invoked during silent probing.
var agyProbeStrippedGUIEnvNames = map[string]struct{}{
	"DISPLAY":         {},
	"WAYLAND_DISPLAY": {},
}

// agyLocalAuthSeedSegments lists non-sensitive read-only local files under a
// user's home directory whose presence indicates AGY CLI has been initialized
// or signed in on this host (covering both `agy 1.6+` `~/.gemini/antigravity-cli/`
// and root-level `~/.gemini/` layouts).
var agyLocalAuthSeedSegments = [][]string{
	{".gemini", agyDefaultAppDataDir, "cache", "onboarding.json"},
	{".gemini", agyDefaultAppDataDir, "cache", "default_project_id.txt"},
	{".gemini", agyDefaultAppDataDir, "settings.json"},
	{".gemini", agyDefaultAppDataDir, "cache", "antigravity-keyring-unavailable"},
	{".gemini", "settings.json"},
	{".gemini", "cache", "antigravity-keyring-unavailable"},
}

var (
	agyNoBrowserShimMu  sync.Mutex
	agyNoBrowserShimDir string
)

const agyNoBrowserShimScript = "#!/bin/sh\nexit 0\n"

// ensureAgyNoBrowserShimDir lazily creates and reuses a process-wide read-only
// temporary directory containing executable 0755 no-op `open` and `xdg-open`
// shims on non-Windows platforms. Prepending this directory to PATH physically
// blocks silent background probes (`agy acp` and `agy -p /usage`) from opening
// the host OS browser on macOS or Linux without affecting user-initiated
// `POST /v1/harnesses/agy/auth/login`.
func ensureAgyNoBrowserShimDir() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	agyNoBrowserShimMu.Lock()
	defer agyNoBrowserShimMu.Unlock()

	if agyNoBrowserShimDir != "" && hasValidNoBrowserShims(agyNoBrowserShimDir) {
		return agyNoBrowserShimDir
	}

	dir, err := os.MkdirTemp("", "ello-agy-nobrowser-*")
	if err != nil {
		return ""
	}
	for _, name := range []string{"open", "xdg-open"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(agyNoBrowserShimScript), 0o755); err != nil {
			_ = os.RemoveAll(dir)
			return ""
		}
		if err := os.Chmod(p, 0o755); err != nil {
			_ = os.RemoveAll(dir)
			return ""
		}
	}
	// Lock the shim directory to read+traverse-only (0500) for the owner so
	// child processes can resolve and execute the shims without modifying them.
	_ = os.Chmod(dir, 0o500)
	agyNoBrowserShimDir = dir
	return dir
}

func hasValidNoBrowserShims(dir string) bool {
	for _, name := range []string{"open", "xdg-open"} {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
			return false
		}
	}
	return true
}

func prependPathDir(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	sep := string(os.PathListSeparator)
	found := false
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k == "PATH" {
			if !found {
				found = true
				switch {
				case v == "":
					out = append(out, "PATH="+dir)
				case v == dir || strings.HasPrefix(v, dir+sep):
					out = append(out, kv)
				default:
					out = append(out, "PATH="+dir+sep+v)
				}
			}
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}

// buildAgyProbeEnv constructs a sanitized, non-interactive environment for
// background silent AGY probes (`runIsolatedAgyACPProbe` and
// `defaultAgyUsageProbe`). It is NEVER used by explicit user-initiated
// `POST /v1/harnesses/agy/auth/login`.
//
// Security & UX invariants:
//   - Inherits SanitizeACPEnv filtering (blocks leaked provider API keys and
//     custom endpoint/proxy overrides).
//   - Injects non-interactive / SSH-headless markers
//     (`AGY_CLI_NONINTERACTIVE_HEADLESS=1`, `NO_BROWSER=1`, `BROWSER=false`,
//     `SSH_CONNECTION`, `SSH_CLIENT`, `SSH_TTY`) and strips `DISPLAY` /
//     `WAYLAND_DISPLAY`.
//   - On non-Windows platforms, prepends the process-wide read-only no-op
//     `open` / `xdg-open` shim directory to `PATH`, providing OS-level hard
//     blocking so background probes can never pop up a host browser SSO page.
func buildAgyProbeEnv(base []string) []string {
	env := SanitizeACPEnv(base, map[string]string{
		"AGY_CLI_DISABLE_AUTO_UPDATE":     "true",
		"AGY_CLI_NONINTERACTIVE_HEADLESS": "1",
		"NO_BROWSER":                      "1",
		"BROWSER":                         "false",
		"SSH_CONNECTION":                  "127.0.0.1 1 127.0.0.1 22",
		"SSH_CLIENT":                      "127.0.0.1 1 22",
		"SSH_TTY":                         "/dev/null",
	})
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, stripped := agyProbeStrippedGUIEnvNames[strings.ToUpper(k)]; stripped {
			continue
		}
		out = append(out, kv)
	}
	if shimDir := ensureAgyNoBrowserShimDir(); shimDir != "" {
		out = prependPathDir(out, shimDir)
	}
	return out
}

func (a *Adapter) runIsolatedAgyACPProbe(ctx context.Context) (agyDiscoverySnapshot, bool) {
	if err := a.Breaker.AssertClosed(); err != nil {
		return agyDiscoverySnapshot{}, false
	}
	srcHome := a.resolveAgyHomeDir()
	if a.shouldSkipUnseededAgyProbe(srcHome) {
		slog.DebugContext(ctx, "skipping isolated AGY ACP probe: no local AGY auth seed present")
		return agyDiscoverySnapshot{authKnown: true, authed: false}, true
	}
	appDataDir := fmt.Sprintf("ello-probe-%d-%s", os.Getpid(), randomProbeSuffix())
	tmpRoot, discoveryGemini, err := a.prepareAgyDiscoveryTempDir(appDataDir)
	if err != nil {
		return agyDiscoverySnapshot{}, false
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	extraArgs := []string{"--app-data-dir", appDataDir, "--gemini-dir", discoveryGemini}
	env := buildAgyProbeEnv(core.BaseHostEnv())

	probeCtx, cancel := context.WithTimeout(ctx, agyDiscoveryTimeout)
	defer cancel()

	client, err := newACPClientWithArgs(
		probeCtx,
		a.cmdFactory,
		a.binary,
		extraArgs,
		tmpRoot,
		env,
		agyDiscoveryTimeout,
		a.stopGrace,
	)
	if err != nil {
		return a.handleAgyProbeError(ctx, err, "")
	}
	defer func() { _ = client.Close() }()

	sessRes, err := client.NewSession(probeCtx, tmpRoot, "")
	if err != nil {
		return a.handleAgyProbeError(ctx, err, client.StderrText())
	}

	closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), agyDiscoveryCloseTO)
	_ = client.CloseSession(closeCtx, sessRes.SessionID)
	closeCancel()

	models := FoldACPDiscovery(sessRes.AvailableModels, sessRes.ConfigOptions)
	snap := agyDiscoverySnapshot{
		models:    models,
		authKnown: true,
		authed:    true,
	}
	return snap, len(models) > 0
}

func (a *Adapter) handleAgyProbeError(ctx context.Context, err error, stderrText string) (agyDiscoverySnapshot, bool) {
	combined := strings.TrimSpace(a.redactor.RedactText(err.Error() + " " + stderrText))
	if match := DetectToSViolation(combined); match != nil {
		a.Breaker.Trip(match.Reason, match.ErrorCode, match.AppealURL)
		a.Pool.EvictAll(false)
		slog.WarnContext(ctx, "isolated AGY ACP probe detected ToS violation; circuit breaker opened",
			"error_code", match.ErrorCode,
		)
		return agyDiscoverySnapshot{}, false
	}
	var rpcCode int
	var rpcErr *core.JSONRPCError
	if errors.As(err, &rpcErr) {
		rpcCode = rpcErr.Code
	}
	confirmedAuth := isAgyAuthProbeError(err, combined)
	slog.WarnContext(ctx, "isolated AGY ACP probe failed",
		"rpc_code", rpcCode,
		"confirmed_unauthenticated", confirmedAuth,
		"error", combined,
	)
	if confirmedAuth {
		return agyDiscoverySnapshot{authKnown: true, authed: false}, true
	}
	return agyDiscoverySnapshot{}, false
}

// isAgyAuthProbeError reports whether an isolated AGY probe failure represents
// a confirmed unauthenticated state rather than a transient cold-start,
// network, or generic JSON-RPC server error.
//
// Invariant: JSON-RPC `-32000` is a generic server error code; it is treated
// as unauthenticated ONLY when the error message or stderr carries an explicit
// authentication-required signal and is not a transient transport/timeout error.
func isAgyAuthProbeError(err error, combined string) bool {
	if isTransientAgyProbeError(err, combined) {
		return false
	}
	var rpcErr *core.JSONRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32000 {
		return isConfirmedAgyAuthMessage(rpcErr.Message) || isConfirmedAgyAuthMessage(combined)
	}
	return isConfirmedAgyAuthMessage(combined)
}

func isTransientAgyProbeError(err error, combined string) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	lower := strings.ToLower(combined)
	transientMarkers := []string{
		"context deadline exceeded",
		"context canceled",
		"i/o timeout",
		"timed out",
		"dial tcp",
		"connection refused",
		"connection reset",
		"broken pipe",
		"proxyconnect",
		"tls handshake",
		"unexpected eof",
		"temporary failure",
		"502 bad gateway",
		"503 service unavailable",
		"504 gateway timeout",
	}
	for _, m := range transientMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func isConfirmedAgyAuthMessage(text string) bool {
	if agyHTTP401Pattern.MatchString(text) {
		return true
	}
	lower := strings.ToLower(text)
	authMarkers := []string{
		"authentication required",
		"auth_required",
		"not logged in",
		"not logged into antigravity",
		"sign in required",
		"please sign in",
		"login required",
		"unauthenticated",
		"unauthorized",
		"agy acp --login",
		"agy --login",
		"invalid_grant",
		"token has been expired or revoked",
	}
	for _, m := range authMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// resolveAgyHomeDir returns the configured HomeDir or falls back to the
// process user home directory.
func (a *Adapter) resolveAgyHomeDir() string {
	if h := strings.TrimSpace(a.homeDir); h != "" {
		return h
	}
	if h, err := os.UserHomeDir(); err == nil {
		return strings.TrimSpace(h)
	}
	return ""
}

// shouldSkipUnseededAgyProbe reports whether background isolated probing should
// short-circuit to `authenticated=false` without spawning `agy acp`.
//
// Invariants:
//   - Production adapters always run with `cmdFactory == nil` against the real
//     host `agy` binary, so the filesystem preflight is always enforced there.
//   - Explicit in-process OAuth sign-in (`POST /v1/harnesses/agy/auth/login`)
//     marks SignIn as signed in and bypasses the file check so post-login
//     discovery immediately succeeds even if credentials live purely in an OS
//     keyring.
//   - Synthetic CmdFactories injected by cross-package unit tests run against
//     mock helper processes and are not blocked by empty temporary homes.
func (a *Adapter) shouldSkipUnseededAgyProbe(srcHome string) bool {
	if a.cmdFactory != nil {
		return false
	}
	if a.SignIn != nil {
		st := a.SignIn.Status()
		if (st.Authenticated != nil && *st.Authenticated) ||
			(st.Flow != nil && st.Flow.Phase == SignInSignedIn) {
			return false
		}
	}
	return !hasLocalAgyAuthSeed(srcHome)
}

// hasLocalAgyAuthSeed reports whether srcHome contains at least one
// non-symlink regular AGY initialization/configuration marker under `.gemini/`.
//
// Security invariant: inspection uses Go 1.25 `os.OpenRoot` plus per-segment
// `Lstat` so symlinks and Windows NTFS reparse points/junctions at any path
// component are rejected, and no credential or token content is ever read,
// copied, or logged.
func hasLocalAgyAuthSeed(srcHome string) bool {
	home := strings.TrimSpace(srcHome)
	if home == "" {
		return false
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()

	for _, segs := range agyLocalAuthSeedSegments {
		if isRegularNonSymlinkPath(root, segs...) {
			return true
		}
	}
	return false
}

// isRegularNonSymlinkPath verifies that every intermediate segment under root
// is a real directory (not a symlink or irregular/reparse entry) and that the
// final segment is a regular file.
func isRegularNonSymlinkPath(root *os.Root, segments ...string) bool {
	if root == nil || len(segments) == 0 {
		return false
	}
	cur := ""
	for i, seg := range segments {
		if cur == "" {
			cur = seg
		} else {
			cur = filepath.Join(cur, seg)
		}
		fi, err := root.Lstat(cur)
		if err != nil {
			return false
		}
		if fi.Mode()&os.ModeSymlink != 0 || fi.Mode()&os.ModeIrregular != 0 {
			return false
		}
		if i < len(segments)-1 {
			if !fi.IsDir() {
				return false
			}
			continue
		}
		return fi.Mode().IsRegular()
	}
	return false
}

// prepareAgyDiscoveryTempDir creates an isolated 0700 temp directory with
// `<tmpRoot>/gemini/<appDataDir>` and copies ONLY non-sensitive read-only seed
// files from `~/.gemini/antigravity-cli/` (falling back to `~/.gemini/`).
// Host DBs, conversations, daemon sockets, credentials, and symlinks are never
// copied.
func (a *Adapter) prepareAgyDiscoveryTempDir(appDataDir string) (string, string, error) {
	tmpRoot, err := os.MkdirTemp("", "agy-discovery-*")
	if err != nil {
		return "", "", err
	}
	_ = os.Chmod(tmpRoot, 0o700)
	discoveryGemini := filepath.Join(tmpRoot, "gemini")
	discoveryAppData := filepath.Join(discoveryGemini, appDataDir)
	if err := os.MkdirAll(discoveryAppData, 0o700); err != nil {
		_ = os.RemoveAll(tmpRoot)
		return "", "", err
	}
	srcHome := a.resolveAgyHomeDir()
	if srcHome != "" {
		srcGemini := filepath.Join(srcHome, ".gemini")
		srcAppData := filepath.Join(srcGemini, agyDefaultAppDataDir)

		// Seed `<discoveryGemini>/<appDataDir>` for `agy 1.6+` (`--app-data-dir`
		// resolves under `--gemini-dir`), preferring `~/.gemini/antigravity-cli/`
		// and falling back to `~/.gemini/` for non-sensitive settings/markers.
		copyFirstExistingProbeSeed(
			filepath.Join(discoveryAppData, "settings.json"),
			filepath.Join(srcAppData, "settings.json"),
			filepath.Join(srcGemini, "settings.json"),
		)
		copyFirstExistingProbeSeed(
			filepath.Join(discoveryAppData, "cache", "antigravity-keyring-unavailable"),
			filepath.Join(srcAppData, "cache", "antigravity-keyring-unavailable"),
			filepath.Join(srcGemini, "cache", "antigravity-keyring-unavailable"),
		)
		copyProbeSeedFile(
			filepath.Join(srcAppData, "cache", "onboarding.json"),
			filepath.Join(discoveryAppData, "cache", "onboarding.json"),
		)
		copyProbeSeedFile(
			filepath.Join(srcAppData, "cache", "default_project_id.txt"),
			filepath.Join(discoveryAppData, "cache", "default_project_id.txt"),
		)

		// Retain root-level seed copies when present directly under `~/.gemini/`
		// so older AGY layouts continue reading them without mutating host state.
		copyProbeSeedFile(
			filepath.Join(srcGemini, "settings.json"),
			filepath.Join(discoveryGemini, "settings.json"),
		)
		copyProbeSeedFile(
			filepath.Join(srcGemini, "cache", "antigravity-keyring-unavailable"),
			filepath.Join(discoveryGemini, "cache", "antigravity-keyring-unavailable"),
		)
	}
	return tmpRoot, discoveryGemini, nil
}

func copyFirstExistingProbeSeed(dstPath string, srcPaths ...string) {
	for _, srcPath := range srcPaths {
		if copyProbeSeedFile(srcPath, dstPath) {
			return
		}
	}
}

func copyProbeSeedFile(srcPath, dstPath string) bool {
	fi, err := os.Lstat(srcPath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > agyProbeSeedMaxBytes {
		return false
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return false
	}
	defer func() { _ = src.Close() }()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(src, agyProbeSeedMaxBytes+1))
	if err != nil || int64(len(data)) > agyProbeSeedMaxBytes {
		return false
	}
	return os.WriteFile(dstPath, data, 0o600) == nil
}

func randomProbeSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (a *Adapter) currentTime() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}

// --- Model Family Folding ---

var agyEffortRank = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
	"max":     6,
}

var agyDisplayEffortSuffixes = map[string]struct{}{
	"none":     {},
	"minimal":  {},
	"low":      {},
	"medium":   {},
	"high":     {},
	"xhigh":    {},
	"max":      {},
	"extra":    {},
	"thinking": {},
}

type agyFoldEntry struct {
	id          string
	displayName string
	efforts     map[string]struct{}
}

// FoldACPDiscovery folds ACP `session/new` availableModels variants and
// configOptions model families into canonical UI-ready ModelCapabilitySchema
// entries with deterministically ordered effort levels and routing groups.
func FoldACPDiscovery(availableModels []ACPAvailableModel, configOptions []ACPConfigOption) []core.ModelCapabilitySchema {
	order, families, declaredSet := collectDeclaredAgyFamilies(configOptions, len(availableModels))
	order = mergeAgyAvailableModels(order, families, declaredSet, availableModels)

	out := make([]core.ModelCapabilitySchema, 0, len(order))
	for _, famID := range order {
		entry := families[famID]
		lowerID := strings.ToLower(entry.id)
		out = append(out, core.ModelCapabilitySchema{
			ModelID:          entry.id,
			DisplayName:      entry.displayName,
			RoutingGroup:     core.StrPtr(deriveAgyRoutingGroup(entry.id, entry.displayName)),
			ContextWindow:    agyDefaultCtxWindow,
			Available:        true,
			EffortLevels:     sortAgyEfforts(entry.efforts),
			Fast:             isAgyFastModel(lowerID),
			Ultracode:        isAgyUltracodeModel(lowerID),
			SupportsVision:   true,
			ProviderCommands: slices.Clone(DefaultAgyCommands),
		})
	}
	return out
}

// FoldModelFamilies normalizes AGY model identifiers into UI routing groups.
func FoldModelFamilies(models []core.ModelCapabilitySchema) []core.ModelCapabilitySchema {
	out := make([]core.ModelCapabilitySchema, 0, len(models))
	for _, m := range models {
		mc := m
		if mc.RoutingGroup == nil || *mc.RoutingGroup == "" {
			mc.RoutingGroup = core.StrPtr(deriveAgyRoutingGroup(mc.ModelID, mc.DisplayName))
		}
		out = append(out, mc)
	}
	return out
}

func collectDeclaredAgyFamilies(
	configOptions []ACPConfigOption,
	hintCap int,
) ([]string, map[string]*agyFoldEntry, map[string]struct{}) {
	order := make([]string, 0, hintCap)
	families := make(map[string]*agyFoldEntry, hintCap)
	declaredSet := make(map[string]struct{})
	modelOpt, ok := findACPConfigOption(configOptions, "model")
	if !ok {
		return order, families, declaredSet
	}
	for _, ch := range modelOpt.FlatChoices() {
		famID := strings.TrimSpace(ch.Value)
		if famID == "" {
			continue
		}
		declaredSet[famID] = struct{}{}
		if _, exists := families[famID]; exists {
			continue
		}
		name := cleanAgyDisplayName(ch.Name)
		if name == "" {
			name = famID
		}
		families[famID] = &agyFoldEntry{id: famID, displayName: name, efforts: make(map[string]struct{})}
		order = append(order, famID)
	}
	return order, families, declaredSet
}

func mergeAgyAvailableModels(
	order []string,
	families map[string]*agyFoldEntry,
	declaredSet map[string]struct{},
	availableModels []ACPAvailableModel,
) []string {
	for _, am := range availableModels {
		rawID := am.EffectiveID()
		if rawID == "" {
			continue
		}
		baseID, effort := splitAgyModelVariant(rawID, declaredSet)
		entry, exists := families[baseID]
		if !exists {
			name := cleanAgyDisplayName(am.EffectiveName())
			if name == "" {
				name = baseID
			}
			entry = &agyFoldEntry{id: baseID, displayName: name, efforts: make(map[string]struct{})}
			families[baseID] = entry
			order = append(order, baseID)
		} else if entry.displayName == "" || entry.displayName == entry.id {
			if cleaned := cleanAgyDisplayName(am.EffectiveName()); cleaned != "" {
				entry.displayName = cleaned
			}
		}
		if effort != "" {
			entry.efforts[effort] = struct{}{}
		}
	}
	return order
}

func splitAgyModelVariant(rawID string, declaredSet map[string]struct{}) (string, string) {
	if _, exact := declaredSet[rawID]; exact {
		return rawID, ""
	}
	idx := strings.LastIndexAny(rawID, "-:")
	if idx <= 0 || idx >= len(rawID)-1 {
		return rawID, ""
	}
	suffix := strings.ToLower(strings.TrimSpace(rawID[idx+1:]))
	if _, ok := agyEffortRank[suffix]; !ok {
		return rawID, ""
	}
	return strings.TrimSpace(rawID[:idx]), suffix
}

func cleanAgyDisplayName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasSuffix(trimmed, ")") {
		return trimmed
	}
	openIdx := strings.LastIndexByte(trimmed, '(')
	if openIdx <= 0 {
		return trimmed
	}
	inner := strings.ToLower(strings.TrimSpace(trimmed[openIdx+1 : len(trimmed)-1]))
	if _, isEffortTag := agyDisplayEffortSuffixes[inner]; !isEffortTag {
		return trimmed
	}
	return strings.TrimSpace(trimmed[:openIdx])
}

func sortAgyEfforts(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(set))
	for level := range set {
		out = append(out, level)
	}
	slices.SortFunc(out, func(a, b string) int {
		ra, rb := agyEffortRank[a], agyEffortRank[b]
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	return out
}

func isAgyFastModel(lowerID string) bool {
	return strings.Contains(lowerID, "flash") ||
		strings.Contains(lowerID, "fast") ||
		strings.Contains(lowerID, "haiku")
}

func isAgyUltracodeModel(lowerID string) bool {
	return strings.Contains(lowerID, "ultracode") ||
		strings.Contains(lowerID, "opus") ||
		strings.Contains(lowerID, "orchestrator")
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
