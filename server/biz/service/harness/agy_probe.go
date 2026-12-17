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
	agyDiscoveryCacheTTL     = 60 * time.Second
	agyDiscoveryTimeout      = 15 * time.Second
	agyDiscoveryCloseTimeout = 2 * time.Second
	agyProbeSeedFileMaxBytes = 1024 * 1024
	agyDefaultContextWindow  = 1_000_000
)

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

type agyDiscoverySnapshot struct {
	models    []ModelCapabilitySchema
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

func isAgyAuthProbeError(err error, combined string) bool {
	var rpcErr *JSONRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32000 {
		return true
	}
	classified := ClassifyAgyError(combined)
	return classified != nil && classified.Key == errno.HarnessAuthRequired.Key
}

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

type agyFoldEntry struct {
	id          string
	displayName string
	efforts     map[string]struct{}
}

// FoldAgyACPDiscovery folds ACP `session/new` availableModels variants and
// configOptions model families into canonical UI-ready ModelCapabilitySchema
// entries with deterministically ordered effort levels and routing groups.
func FoldAgyACPDiscovery(availableModels []ACPAvailableModel, configOptions []ACPConfigOption) []ModelCapabilitySchema {
	order, families, declaredSet := collectDeclaredAgyFamilies(configOptions, len(availableModels))
	order = mergeAgyAvailableModels(order, families, declaredSet, availableModels)

	out := make([]ModelCapabilitySchema, 0, len(order))
	for _, famID := range order {
		entry := families[famID]
		lowerID := strings.ToLower(entry.id)
		out = append(out, ModelCapabilitySchema{
			ModelID:          entry.id,
			DisplayName:      entry.displayName,
			RoutingGroup:     strPtr(deriveAgyRoutingGroup(entry.id, entry.displayName)),
			ContextWindow:    agyDefaultContextWindow,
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
