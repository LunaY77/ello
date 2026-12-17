package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	// agyDiscoveryCacheTTL bounds how long a successful or auth-required AGY
	// isolated ACP probe snapshot is reused across GET /v1/harnesses calls.
	agyDiscoveryCacheTTL = 60 * time.Second
	// agyDiscoveryTimeout caps one isolated `agy acp` discovery subprocess run.
	agyDiscoveryTimeout = 15 * time.Second
	// agyDiscoveryCloseTimeout bounds the best-effort `session/close` RPC before
	// tearing down the isolated probe subprocess.
	agyDiscoveryCloseTimeout = 2 * time.Second
	// agyProbeSeedFileMaxBytes caps individual seed files copied read-only from
	// `$HOME/.gemini` into the ephemeral probe directory at 1 MiB.
	agyProbeSeedFileMaxBytes = 1024 * 1024
	// agyDefaultContextWindow is the standard context window advertised for
	// dynamically discovered AGY model families.
	agyDefaultContextWindow = 1_000_000
)

// agyDiscoverySnapshot stores the folded model catalog and authentication state
// observed by one isolated `agy acp` probe.
type agyDiscoverySnapshot struct {
	models    []ModelCapabilitySchema
	authKnown bool
	authed    bool
}

// agyProbeCache provides mutex-protected, TTL-bounded caching of
// agyDiscoverySnapshot values with deep-cloned reads and writes so concurrent
// callers never share mutable slice headers.
type agyProbeCache struct {
	mu       sync.Mutex
	hasValue bool
	probedAt time.Time
	snapshot agyDiscoverySnapshot
}

// newAgyProbeCache constructs an empty agyProbeCache.
func newAgyProbeCache() *agyProbeCache {
	return &agyProbeCache{}
}

// get returns a deep-cloned snapshot when a non-expired cache entry exists.
func (c *agyProbeCache) get(now time.Time) (agyDiscoverySnapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasValue || now.Sub(c.probedAt) >= agyDiscoveryCacheTTL {
		return agyDiscoverySnapshot{}, false
	}
	return cloneAgyDiscoverySnapshot(c.snapshot), true
}

// isFresh reports whether the cache currently holds a non-expired snapshot.
func (c *agyProbeCache) isFresh(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hasValue && now.Sub(c.probedAt) < agyDiscoveryCacheTTL
}

// set records a deep-cloned snapshot stamped with now.
func (c *agyProbeCache) set(now time.Time, snap agyDiscoverySnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hasValue = true
	c.probedAt = now
	c.snapshot = cloneAgyDiscoverySnapshot(snap)
}

// invalidate clears the cached discovery snapshot immediately (e.g. after AGY
// Google OAuth sign-in or ToS circuit-breaker reset).
func (c *agyProbeCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hasValue = false
	c.probedAt = time.Time{}
	c.snapshot = agyDiscoverySnapshot{}
}

// cloneAgyDiscoverySnapshot deep-copies nested capability slices so callers can
// mutate returned ProbeResult.Models safely.
func cloneAgyDiscoverySnapshot(in agyDiscoverySnapshot) agyDiscoverySnapshot {
	out := agyDiscoverySnapshot{
		authKnown: in.authKnown,
		authed:    in.authed,
	}
	if len(in.models) > 0 {
		out.models = make([]ModelCapabilitySchema, len(in.models))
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
// refreshed because the adapter's 60s discovery TTL has expired or been
// invalidated. When live ACP discovery is disabled (e.g. stubbed unit tests)
// or the ToS circuit breaker is tripped open, Registry reuses its cached entry
// until explicit invalidation (sign-in or circuit-breaker reset).
func (a *AgyAdapter) IsProbeCacheStale() bool {
	if !a.liveProbeEnabled || a.probeCache == nil || a.Breaker.IsOpen() {
		return false
	}
	return !a.probeCache.isFresh(a.currentTime())
}

// probeWithRefresh gathers local `agy` binary installation, version, auth
// state, dynamically discovered & folded ACP model families, and ToS
// circuit-breaker status. When forceRefresh is false, cached discovery results
// within agyDiscoveryCacheTTL are reused.
func (a *AgyAdapter) probeWithRefresh(ctx context.Context, forceRefresh bool) (ProbeResult, error) {
	installed, ver := a.versionProber(ctx, a.binary)
	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if installed && ver != "" && VersionIsBelow(ver, MinAgyVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("AGY CLI %s is below recommended minimum %s.", ver, MinAgyVersion)
		upgradeHint = &hint
	}

	var authBool *bool
	authStatus := a.SignIn.Status()
	if authStatus.Authenticated != nil {
		v := *authStatus.Authenticated
		authBool = &v
	} else if authStatus.Flow != nil && authStatus.Flow.Phase == AgySignInSignedIn {
		t := true
		authBool = &t
	}

	var discovered []ModelCapabilitySchema
	if installed && a.liveProbeEnabled && !a.Breaker.IsOpen() {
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
	healthy := installed && breakerSnap.State == "closed" && authedOK

	models := discovered
	if len(models) == 0 || !healthy {
		models = FoldAgyModelFamilies(DefaultAgyModels)
	}
	for i := range models {
		models[i].Available = healthy && models[i].Available
		models[i].CLIVersion = cliVer
		models[i].UpgradeHint = upgradeHint
	}

	authMode := AuthModeUnknown
	if installed {
		authMode = AuthModePersonalSubscription
	}
	return ProbeResult{
		HarnessID:        session.HarnessAgy,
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
		ProbedAt:         nowISO(a.clock),
	}, nil
}

// resolveAgyDiscovery returns a cached snapshot when valid and !forceRefresh,
// otherwise invokes an isolated ACP probe and caches cacheable outcomes.
func (a *AgyAdapter) resolveAgyDiscovery(ctx context.Context, forceRefresh bool) agyDiscoverySnapshot {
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

// runIsolatedAgyACPProbe spawns a short-lived `agy acp` subprocess inside a
// dedicated `--app-data-dir` and ephemeral `--gemini-dir` so probing never
// mutates the user's host `~/.gemini` state or conversation DB, disables CLI
// auto-update, runs `initialize` + `session/new`, closes the session cleanly,
// and folds the advertised model families. The temp dir and child process are
// always torn down on return.
func (a *AgyAdapter) runIsolatedAgyACPProbe(ctx context.Context) (agyDiscoverySnapshot, bool) {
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
	env := SanitizeAgyACPEnv(baseHostEnv(), map[string]string{
		"AGY_CLI_DISABLE_AUTO_UPDATE": "true",
	})

	probeCtx, cancel := context.WithTimeout(ctx, agyDiscoveryTimeout)
	defer cancel()

	client, err := newAgyACPClientWithArgs(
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

	closeCtx, closeCancel := context.WithTimeout(context.WithoutCancel(ctx), agyDiscoveryCloseTimeout)
	_ = client.CloseSession(closeCtx, sessRes.SessionID)
	closeCancel()

	models := FoldAgyACPDiscovery(sessRes.AvailableModels, sessRes.ConfigOptions)
	snap := agyDiscoverySnapshot{
		models:    models,
		authKnown: true,
		authed:    true,
	}
	return snap, len(models) > 0
}

// handleAgyProbeError classifies isolated probe failures after secret
// redaction: ToS violations immediately trip the circuit breaker and evict the
// ACP pool (uncached), auth-required errors (-32000 / HarnessAuthRequired)
// cache `authed=false` for the TTL window, and transient errors stay uncached
// so subsequent probes can recover.
func (a *AgyAdapter) handleAgyProbeError(err error, stderrText string) (agyDiscoverySnapshot, bool) {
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

// isAgyAuthProbeError reports whether err/combined represents an
// unauthenticated AGY CLI session (ACP JSON-RPC -32000 or auth error wording).
func isAgyAuthProbeError(err error, combined string) bool {
	var rpcErr *JSONRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32000 {
		return true
	}
	classified := ClassifyAgyError(combined)
	return classified != nil && classified.Key == errno.HarnessAuthRequired.Key
}

// prepareAgyDiscoveryTempDir creates a 0700 ephemeral directory tree for one
// isolated ACP probe and copies only non-sensitive read-only seed files
// (`settings.json` and the keyring fallback marker) from `$HOME/.gemini`,
// never touching conversation databases or credential stores.
func (a *AgyAdapter) prepareAgyDiscoveryTempDir() (string, string, error) {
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

// copyProbeSeedFile copies a single regular file <= 1 MiB using os.Lstat so
// symlinks, junctions, devices, and oversized files are safely skipped.
func copyProbeSeedFile(srcPath, dstPath string) {
	fi, err := os.Lstat(srcPath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > agyProbeSeedFileMaxBytes {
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
	data, err := io.ReadAll(io.LimitReader(src, agyProbeSeedFileMaxBytes+1))
	if err != nil || int64(len(data)) > agyProbeSeedFileMaxBytes {
		return
	}
	_ = os.WriteFile(dstPath, data, 0o600)
}

// randomProbeSuffix generates a 16-hex-character random suffix to isolate
// concurrent `--app-data-dir` instances across probes.
func randomProbeSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (a *AgyAdapter) currentTime() time.Time {
	if a.clock != nil {
		return a.clock()
	}
	return time.Now()
}
