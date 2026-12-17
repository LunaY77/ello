package agy

// AGY compliance guards, ToS circuit breaker, isolated ACP dynamic model
// discovery, and model-family folding.
//
// Security & compliance invariants:
//   - Isolated probes spawn `agy acp` in an ephemeral 0700 temp directory with
//     dedicated `--app-data-dir` and `--gemini-dir`, copying ONLY non-sensitive
//     read-only seed files (`settings.json` and keyring-unavailable marker) via
//     os.Lstat so host `~/.gemini` state and conversation DBs are never mutated.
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
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
	agyDiscoveryTimeout  = 15 * time.Second
	agyDiscoveryCloseTO  = 2 * time.Second
	agyProbeSeedMaxBytes = 1024 * 1024
	agyDefaultCtxWindow  = 1_000_000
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
		ErrorCode: errno.TosViolation.Key,
		AppealURL: appeal,
	}
}

func isGoogleSupportHost(host string) bool {
	h := strings.ToLower(host)
	return h == "support.google.com" || h == "accounts.google.com" || h == "antigravity.google" || strings.HasSuffix(h, ".google.com")
}

// ClassifyError classifies AGY CLI/ACP error messages into canonical errno values.
func ClassifyError(text string) *errno.ErrNo {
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
		errorCode = errno.TosViolation.Key
	}
	cb.errorCode = errorCode
	if appealURL != "" {
		cb.appealURL = appealURL
	} else if cb.appealURL == "" {
		cb.appealURL = DefaultAppealURL
	}
	return cb.snapshotLocked()
}

// AssertClosed returns errno.TosViolation when tripped (incrementing blockedAttempts).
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
	return errno.TosViolation.WithMessage(msg)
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

func (a *Adapter) resolveAgyDiscovery(ctx context.Context, forceRefresh bool) agyDiscoverySnapshot {
	now := a.currentTime()
	if !forceRefresh && a.probeCache != nil {
		if cached, ok := a.probeCache.get(now); ok {
			return cached
		}
	}
	snap, cacheable := a.runIsolatedAgyACPProbe(ctx)
	if cacheable && a.probeCache != nil {
		a.probeCache.set(a.currentTime(), snap)
	}
	return snap
}

func (a *Adapter) runIsolatedAgyACPProbe(ctx context.Context) (agyDiscoverySnapshot, bool) {
	if err := a.Breaker.AssertClosed(); err != nil {
		return agyDiscoverySnapshot{}, false
	}
	tmpRoot, discoveryGemini, err := a.prepareAgyDiscoveryTempDir()
	if err != nil {
		return agyDiscoverySnapshot{}, false
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	appDataDir := fmt.Sprintf("ello-probe-%d-%s", os.Getpid(), randomProbeSuffix())
	extraArgs := []string{"--app-data-dir", appDataDir, "--gemini-dir", discoveryGemini}
	env := SanitizeACPEnv(core.BaseHostEnv(), map[string]string{
		"AGY_CLI_DISABLE_AUTO_UPDATE": "true",
	})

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
		return a.handleAgyProbeError(err, "")
	}
	defer func() { _ = client.Close() }()

	sessRes, err := client.NewSession(probeCtx, tmpRoot, "")
	if err != nil {
		return a.handleAgyProbeError(err, client.StderrText())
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

func (a *Adapter) handleAgyProbeError(err error, stderrText string) (agyDiscoverySnapshot, bool) {
	combined := strings.TrimSpace(a.redactor.RedactText(err.Error() + " " + stderrText))
	if match := DetectToSViolation(combined); match != nil {
		a.Breaker.Trip(match.Reason, match.ErrorCode, match.AppealURL)
		a.Pool.EvictAll(false)
		return agyDiscoverySnapshot{}, false
	}
	if isAgyAuthProbeError(err, combined) {
		return agyDiscoverySnapshot{authKnown: true, authed: false}, true
	}
	return agyDiscoverySnapshot{}, false
}

func isAgyAuthProbeError(err error, combined string) bool {
	var rpcErr *core.JSONRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32000 {
		return true
	}
	classified := ClassifyError(combined)
	return classified != nil && classified.Key == errno.HarnessAuthRequired.Key
}

func (a *Adapter) prepareAgyDiscoveryTempDir() (string, string, error) {
	tmpRoot, err := os.MkdirTemp("", "agy-discovery-*")
	if err != nil {
		return "", "", err
	}
	_ = os.Chmod(tmpRoot, 0o700)
	discoveryGemini := filepath.Join(tmpRoot, "gemini")
	if err := os.MkdirAll(discoveryGemini, 0o700); err != nil {
		_ = os.RemoveAll(tmpRoot)
		return "", "", err
	}
	srcHome := strings.TrimSpace(a.homeDir)
	if srcHome == "" {
		if h, hErr := os.UserHomeDir(); hErr == nil {
			srcHome = h
		}
	}
	if srcHome != "" {
		srcGemini := filepath.Join(srcHome, ".gemini")
		copyProbeSeedFile(filepath.Join(srcGemini, "settings.json"), filepath.Join(discoveryGemini, "settings.json"))
		copyProbeSeedFile(
			filepath.Join(srcGemini, "cache", "antigravity-keyring-unavailable"),
			filepath.Join(discoveryGemini, "cache", "antigravity-keyring-unavailable"),
		)
	}
	return tmpRoot, discoveryGemini, nil
}

func copyProbeSeedFile(srcPath, dstPath string) {
	fi, err := os.Lstat(srcPath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > agyProbeSeedMaxBytes {
		return
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return
	}
	defer func() { _ = src.Close() }()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return
	}
	data, err := io.ReadAll(io.LimitReader(src, agyProbeSeedMaxBytes+1))
	if err != nil || int64(len(data)) > agyProbeSeedMaxBytes {
		return
	}
	_ = os.WriteFile(dstPath, data, 0o600)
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
