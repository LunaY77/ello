package native

// Native model catalog, `$ELLO_HOME/models.json` hot-reload cache, and
// OpenAI-compatible gateway `/v1/models` discovery.
//
// Security invariants:
//   - `$ELLO_HOME/models.json` is inspected with os.Lstat + opened-FD f.Stat()
//     (rejecting symlinks, non-regular files, and files > 2 MiB) and credentials
//     are never logged or returned in ProbeResult.
//   - Outbound gateway discovery calls enforce netguard.ValidateOutboundURL
//     (loopback-only cleartext HTTP, zero embedded userinfo/query/fragment),
//     disable HTTP 3xx redirects to block SSRF pivots, and sanitize rejected
//     URLs via netguard.SanitizeURLForLog + SecretRedactor before logging.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	defaultNativeModelRef     = "primary"
	defaultContextWindow      = 200000
	defaultKimiContextWindow  = 1000000
	defaultKimiBaseURL        = "https://api.moonshot.cn/v1"
	defaultKimiModelID        = "kimi-k3.1-pro"
	defaultOpenAIModelID      = "gpt-5.2"
	defaultAnthropicModelID   = "claude-sonnet-4-6"
	defaultGeminiModelID      = "gemini-2.5-pro"
	defaultNativeMaxOutTokens = 16384
	nativeModelsJSONFileName  = "models.json"
	nativeModelsJSONMaxBytes  = 2 * 1024 * 1024
	nativeMaxDiscoveredModels = 512
	nativeGatewayMaxBytes     = 2 * 1024 * 1024
	nativeGatewayTimeout      = 3 * time.Second
)

var errGatewayRedirectDisallowed = errors.New("http redirects are disabled for gateway model discovery")

var defaultNativeProviderCommands = []core.SlashCommandSpec{
	{
		Name:        "/compact",
		Description: "Compact conversation history into a structured checkpoint summary",
		Source:      "native",
	},
	{
		Name:        "/plan",
		Description: "Enter structured planning mode before editing files",
		Source:      "native",
	},
	{
		Name:        "/clear",
		Description: "Start a fresh conversation context",
		Source:      "native",
	},
}

// ModelCatalog holds configured model profiles and role aliases for the
// in-process Native Adapter across OpenAI, Anthropic, Gemini, and
// OpenAI-compatible endpoints (such as Kimi K3.1 Pro / K3).
type ModelCatalog struct {
	Profiles map[string]provider.ModelProfile
	Aliases  map[string]string
}

// DefaultModelCatalog constructs a baseline catalog of first-party and
// OpenAI-compatible profiles populated from standard host environment variables
// without storing raw API keys in serialized metadata.
func DefaultModelCatalog(lookupEnv func(string) string) ModelCatalog {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	profiles := map[string]provider.ModelProfile{
		"openai": {
			Name:            "openai",
			Vendor:          provider.VendorOpenAI,
			APIModel:        envOrDefault(lookupEnv, "ELLO_OPENAI_MODEL", defaultOpenAIModelID),
			BaseURL:         strings.TrimSpace(lookupEnv("OPENAI_BASE_URL")),
			APIKeyEnv:       "OPENAI_API_KEY",
			ContextWindow:   defaultContextWindow,
			MaxOutputTokens: defaultNativeMaxOutTokens,
			ImageInput:      true,
		},
		"anthropic": {
			Name:            "anthropic",
			Vendor:          provider.VendorAnthropic,
			APIModel:        envOrDefault(lookupEnv, "ELLO_ANTHROPIC_MODEL", defaultAnthropicModelID),
			BaseURL:         strings.TrimSpace(lookupEnv("ANTHROPIC_BASE_URL")),
			APIKeyEnv:       "ANTHROPIC_API_KEY",
			ContextWindow:   defaultContextWindow,
			MaxOutputTokens: defaultNativeMaxOutTokens,
			ImageInput:      true,
		},
		"gemini": {
			Name:            "gemini",
			Vendor:          provider.VendorGemini,
			APIModel:        envOrDefault(lookupEnv, "ELLO_GEMINI_MODEL", defaultGeminiModelID),
			BaseURL:         strings.TrimSpace(lookupEnv("GEMINI_BASE_URL")),
			APIKeyEnv:       "GEMINI_API_KEY",
			ContextWindow:   defaultKimiContextWindow,
			MaxOutputTokens: defaultNativeMaxOutTokens,
			ImageInput:      true,
		},
		"kimi-k3.1-pro": {
			Name:            "kimi-k3.1-pro",
			Vendor:          provider.VendorOpenAI,
			APIModel:        envOrDefault(lookupEnv, "ELLO_KIMI_MODEL", defaultKimiModelID),
			BaseURL:         envOrDefault(lookupEnv, "KIMI_BASE_URL", defaultKimiBaseURL),
			APIKeyEnv:       selectKimiKeyEnv(lookupEnv),
			ContextWindow:   defaultKimiContextWindow,
			MaxOutputTokens: defaultNativeMaxOutTokens,
			ImageInput:      true,
		},
		"kimi-k3": {
			Name:            "kimi-k3",
			Vendor:          provider.VendorOpenAI,
			APIModel:        "kimi-k3",
			BaseURL:         envOrDefault(lookupEnv, "KIMI_BASE_URL", defaultKimiBaseURL),
			APIKeyEnv:       selectKimiKeyEnv(lookupEnv),
			ContextWindow:   defaultKimiContextWindow,
			MaxOutputTokens: defaultNativeMaxOutTokens,
			ImageInput:      true,
		},
	}

	aliases := make(map[string]string, 4)
	if primary := selectPrimaryProfile(profiles, lookupEnv); primary != "" {
		aliases[defaultNativeModelRef] = primary
	}
	aliases["auto/kimi-k3.1-pro"] = "kimi-k3.1-pro"
	aliases["auto/kimi-k3"] = "kimi-k3"

	return ModelCatalog{
		Profiles: profiles,
		Aliases:  aliases,
	}
}

// BuildResolver constructs a caching provider.MapResolver for c.
func (c ModelCatalog) BuildResolver(opts ...provider.ClientOption) *provider.MapResolver {
	return provider.NewMapResolver(c.Profiles, c.Aliases, opts...)
}

// DiscoverSchemas converts configured profiles into deterministic
// ModelCapabilitySchema entries for GET /v1/harnesses probe output.
func (c ModelCatalog) DiscoverSchemas(lookupEnv func(string) string) []core.ModelCapabilitySchema {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	names := make([]string, 0, len(c.Profiles))
	for name := range c.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)

	schemas := make([]core.ModelCapabilitySchema, 0, len(names))
	for _, name := range names {
		prof := c.Profiles[name]
		avail := profileHasCredentials(prof, lookupEnv)
		win := int64(prof.ContextWindow)
		if win <= 0 {
			win = defaultContextWindow
		}
		display := prof.Name
		if display == "" {
			display = prof.APIModel
		}
		modelID := name
		if modelID == "" {
			modelID = prof.APIModel
		}
		schemas = append(schemas, core.ModelCapabilitySchema{
			ModelID:          modelID,
			DisplayName:      display,
			ContextWindow:    win,
			Available:        avail,
			EffortLevels:     []string{"low", "medium", "high"},
			Fast:             false,
			Ultracode:        false,
			SupportsVision:   prof.ImageInput,
			ProviderCommands: slices.Clone(defaultNativeProviderCommands),
		})
	}
	return schemas
}

// HasAnyAuthenticated reports whether at least one profile has credentials present.
func (c ModelCatalog) HasAnyAuthenticated(lookupEnv func(string) string) bool {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	for _, prof := range c.Profiles {
		if profileHasCredentials(prof, lookupEnv) {
			return true
		}
	}
	return false
}

func profileHasCredentials(prof provider.ModelProfile, lookupEnv func(string) string) bool {
	if strings.TrimSpace(prof.APIKey) != "" {
		return true
	}
	if prof.APIKeyEnv != "" && strings.TrimSpace(lookupEnv(prof.APIKeyEnv)) != "" {
		return true
	}
	return false
}

func selectKimiKeyEnv(lookupEnv func(string) string) string {
	if strings.TrimSpace(lookupEnv("KIMI_API_KEY")) != "" {
		return "KIMI_API_KEY"
	}
	return "MOONSHOT_API_KEY"
}

func selectPrimaryProfile(profiles map[string]provider.ModelProfile, lookupEnv func(string) string) string {
	order := []string{"kimi-k3.1-pro", "anthropic", "openai", "gemini", "kimi-k3"}
	for _, name := range order {
		if prof, ok := profiles[name]; ok && profileHasCredentials(prof, lookupEnv) {
			return name
		}
	}
	return "kimi-k3.1-pro"
}

func envOrDefault(lookupEnv func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(lookupEnv(key)); v != "" {
		return v
	}
	return fallback
}

func resolveModelWithFallback(
	ctx context.Context,
	resolver provider.Resolver,
	requested string,
	fallback string,
) (string, provider.ResolvedModel, error) {
	ref := strings.TrimSpace(requested)
	if ref == "" {
		ref = defaultNativeModelRef
	}
	resolved, err := resolver.Resolve(ctx, ref)
	if err == nil {
		return ref, resolved, nil
	}
	if fb := strings.TrimSpace(fallback); fb != "" && fb != ref {
		fbResolved, fbErr := resolver.Resolve(ctx, fb)
		if fbErr == nil {
			return fb, fbResolved, nil
		}
	}
	return ref, provider.ResolvedModel{}, err
}

// --- `$ELLO_HOME/models.json` Hot-Reload Cache ---

// ModelsFileEntry mirrors one model entry in `$ELLO_HOME/models.json`.
type ModelsFileEntry struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Context int      `json:"context"`
	Output  int      `json:"output"`
	Images  bool     `json:"images"`
	Efforts []string `json:"efforts"`
}

// ModelsFile mirrors the `$ELLO_HOME/models.json` schema.
type ModelsFile struct {
	Default string            `json:"default"`
	BaseURL string            `json:"base_url"`
	APIKey  string            `json:"api_key"`
	Models  []ModelsFileEntry `json:"models"`
}

// ModelsFileCache caches `$ELLO_HOME/models.json` safely using os.Lstat +
// opened-FD f.Stat() (rejecting symlinks, non-regular files, and files > 2 MiB)
// and reloads automatically whenever mtime or size changes.
type ModelsFileCache struct {
	path    string
	mu      sync.Mutex
	loaded  bool
	modTime time.Time
	size    int64
	gen     uint64
	file    *ModelsFile
}

// NewModelsFileCache constructs a ModelsFileCache for `$elloHome/models.json`.
// Returns nil when elloHome is blank.
func NewModelsFileCache(elloHome string) *ModelsFileCache {
	trimmed := strings.TrimSpace(elloHome)
	if trimmed == "" {
		return nil
	}
	return &ModelsFileCache{
		path: filepath.Join(trimmed, nativeModelsJSONFileName),
	}
}

// Load returns a defensive copy of the current ModelsFile along with whether
// the cached configuration changed since the previous load.
func (c *ModelsFileCache) Load() (*ModelsFile, bool) {
	mf, changed, _ := c.LoadWithGen()
	return mf, changed
}

// LoadWithGen returns a defensive copy of the current ModelsFile, whether it
// changed on disk since the previous load, and its monotonic generation counter.
func (c *ModelsFileCache) LoadWithGen() (*ModelsFile, bool, uint64) {
	if c == nil || c.path == "" {
		return nil, false, 0
	}
	fi, err := os.Lstat(c.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("native models.json stat failed; falling back", "path", c.path)
		}
		return c.clearIfNeeded()
	}
	if !fi.Mode().IsRegular() {
		slog.Warn("native models.json skipped: not a regular file", "path", c.path)
		return c.storeMalformed(fi.ModTime(), fi.Size())
	}
	if fi.Size() > nativeModelsJSONMaxBytes {
		slog.Warn("native models.json skipped: exceeds 2 MiB limit", "path", c.path, "size", fi.Size())
		return c.storeMalformed(fi.ModTime(), fi.Size())
	}

	c.mu.Lock()
	if c.loaded && c.modTime.Equal(fi.ModTime()) && c.size == fi.Size() {
		snap := cloneNativeModelsFile(c.file)
		gen := c.gen
		c.mu.Unlock()
		return snap, false, gen
	}
	c.mu.Unlock()

	parsed, ok := readAndParseNativeModelsFile(c.path)
	if !ok {
		return c.storeMalformed(fi.ModTime(), fi.Size())
	}

	c.mu.Lock()
	c.loaded = true
	c.modTime = fi.ModTime()
	c.size = fi.Size()
	c.gen++
	c.file = parsed
	gen := c.gen
	snap := cloneNativeModelsFile(parsed)
	c.mu.Unlock()
	return snap, true, gen
}

// HasChangedSince reports whether models.json has changed on disk or been
// reloaded since lastGen.
func (c *ModelsFileCache) HasChangedSince(lastGen uint64) bool {
	if c == nil || c.path == "" {
		return false
	}
	fi, err := os.Lstat(c.path)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != lastGen {
		return true
	}
	if err != nil {
		return c.loaded && c.file != nil
	}
	if !fi.Mode().IsRegular() || fi.Size() > nativeModelsJSONMaxBytes {
		return !c.loaded || !c.modTime.Equal(fi.ModTime()) || c.size != fi.Size() || c.file != nil
	}
	return !c.loaded || !c.modTime.Equal(fi.ModTime()) || c.size != fi.Size()
}

func (c *ModelsFileCache) clearIfNeeded() (*ModelsFile, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.loaded && c.file != nil
	if changed {
		c.gen++
	}
	c.loaded = false
	c.modTime = time.Time{}
	c.size = 0
	c.file = nil
	return nil, changed, c.gen
}

func (c *ModelsFileCache) storeMalformed(modTime time.Time, size int64) (*ModelsFile, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.file != nil
	if changed {
		c.gen++
	}
	c.loaded = true
	c.modTime = modTime
	c.size = size
	c.file = nil
	return nil, changed, c.gen
}

func readAndParseNativeModelsFile(path string) (*ModelsFile, bool) {
	f, err := safefs.OpenReadShared(path)
	if err != nil {
		slog.Warn("native models.json open failed; falling back", "path", path)
		return nil, false
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > nativeModelsJSONMaxBytes {
		slog.Warn("native models.json rejected after open", "path", path)
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, nativeModelsJSONMaxBytes+1))
	if err != nil || int64(len(raw)) > nativeModelsJSONMaxBytes {
		slog.Warn("native models.json read failed or exceeded 2 MiB", "path", path)
		return nil, false
	}
	var parsed ModelsFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		slog.Warn("native models.json contains invalid JSON; falling back", "path", path)
		return nil, false
	}
	parsed.Default = strings.TrimSpace(parsed.Default)
	parsed.BaseURL = strings.TrimSpace(parsed.BaseURL)
	parsed.APIKey = strings.TrimSpace(parsed.APIKey)
	return &parsed, true
}

func cloneNativeModelsFile(in *ModelsFile) *ModelsFile {
	if in == nil {
		return nil
	}
	cp := *in
	if len(in.Models) > 0 {
		cp.Models = make([]ModelsFileEntry, len(in.Models))
		for i, m := range in.Models {
			mc := m
			if m.Efforts != nil {
				mc.Efforts = slices.Clone(m.Efforts)
			}
			cp.Models[i] = mc
		}
	}
	return &cp
}

type nativeDiscoveryResult struct {
	catalog       ModelCatalog
	schemas       []core.ModelCapabilitySchema
	authenticated bool
}

func mergeNativeDiscovery(
	baseCatalog ModelCatalog,
	mf *ModelsFile,
	gatewayModels []nativeGatewayModel,
	lookupEnv func(string) string,
) nativeDiscoveryResult {
	profiles := maps.Clone(baseCatalog.Profiles)
	if profiles == nil {
		profiles = make(map[string]provider.ModelProfile)
	}
	aliases := maps.Clone(baseCatalog.Aliases)
	if aliases == nil {
		aliases = make(map[string]string)
	}
	schemas := make([]core.ModelCapabilitySchema, 0, 16)
	seen := make(map[string]struct{}, 16)
	baseAuthed := baseCatalog.HasAnyAuthenticated(lookupEnv)

	var fileDynamic, fileAuthed bool
	schemas, fileDynamic, fileAuthed = applyModelsFileDiscovery(mf, profiles, aliases, schemas, seen)
	var gwDynamic, gwAuthed bool
	schemas, gwDynamic, gwAuthed = applyGatewayDiscovery(gatewayModels, profiles, schemas, seen)

	if mf != nil && mf.Default != "" {
		if _, ok := profiles[mf.Default]; ok {
			aliases[defaultNativeModelRef] = mf.Default
		}
	} else if !fileDynamic && !baseAuthed && len(gatewayModels) > 0 {
		aliases[defaultNativeModelRef] = gatewayModels[0].id
	}

	authenticated := baseAuthed || fileAuthed || gwAuthed
	if fileDynamic || gwDynamic {
		schemas = appendAuthenticatedBaseSchemas(schemas, seen, baseCatalog, lookupEnv)
	} else {
		schemas = baseCatalog.DiscoverSchemas(lookupEnv)
	}

	return nativeDiscoveryResult{
		catalog:       ModelCatalog{Profiles: profiles, Aliases: aliases},
		schemas:       schemas,
		authenticated: authenticated,
	}
}

func applyModelsFileDiscovery(
	mf *ModelsFile,
	profiles map[string]provider.ModelProfile,
	aliases map[string]string,
	schemas []core.ModelCapabilitySchema,
	seen map[string]struct{},
) ([]core.ModelCapabilitySchema, bool, bool) {
	if mf == nil {
		return schemas, false, false
	}
	fileAvail := mf.APIKey != "" || mf.BaseURL != ""
	ordered := orderedNativeModelsEntries(mf)
	hasDynamic := false
	for _, entry := range ordered {
		if _, dup := seen[entry.ID]; dup || len(schemas) >= nativeMaxDiscoveredModels {
			continue
		}
		hasDynamic = true
		seen[entry.ID] = struct{}{}
		schemas = append(schemas, schemaFromModelsFileEntry(entry, fileAvail))
		profiles[entry.ID] = profileFromModelsFileEntry(entry, mf.BaseURL, mf.APIKey)
	}
	if mf.Default != "" {
		if _, ok := profiles[mf.Default]; ok {
			aliases[defaultNativeModelRef] = mf.Default
		}
	} else if len(ordered) > 0 {
		aliases[defaultNativeModelRef] = ordered[0].ID
	}
	return schemas, hasDynamic, fileAvail
}

func applyGatewayDiscovery(
	gatewayModels []nativeGatewayModel,
	profiles map[string]provider.ModelProfile,
	schemas []core.ModelCapabilitySchema,
	seen map[string]struct{},
) ([]core.ModelCapabilitySchema, bool, bool) {
	if len(gatewayModels) == 0 {
		return schemas, false, false
	}
	for _, gm := range gatewayModels {
		if _, dup := seen[gm.id]; dup {
			continue
		}
		seen[gm.id] = struct{}{}
		profiles[gm.id] = profileFromGatewayModel(gm)
		if len(schemas) < nativeMaxDiscoveredModels {
			schemas = append(schemas, schemaFromGatewayModel(gm))
		}
	}
	return schemas, true, true
}

func orderedNativeModelsEntries(mf *ModelsFile) []ModelsFileEntry {
	out := make([]ModelsFileEntry, 0, len(mf.Models)+1)
	seen := make(map[string]struct{}, len(mf.Models)+1)

	if mf.Default != "" {
		for _, m := range mf.Models {
			id := strings.TrimSpace(m.ID)
			if id == mf.Default {
				mc := m
				mc.ID = id
				mc.Name = strings.TrimSpace(m.Name)
				out = append(out, mc)
				seen[id] = struct{}{}
				break
			}
		}
	}
	for _, m := range mf.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		mc := m
		mc.ID = id
		mc.Name = strings.TrimSpace(m.Name)
		out = append(out, mc)
	}
	if len(out) == 0 && mf.Default != "" {
		out = append(out, ModelsFileEntry{
			ID:   mf.Default,
			Name: mf.Default,
		})
	}
	return out
}

func schemaFromModelsFileEntry(entry ModelsFileEntry, available bool) core.ModelCapabilitySchema {
	win := int64(entry.Context)
	if win <= 0 {
		win = defaultContextWindow
	}
	display := entry.Name
	if display == "" {
		display = entry.ID
	}
	efforts := make([]string, 0, len(entry.Efforts))
	for _, ef := range entry.Efforts {
		if trimmed := strings.TrimSpace(ef); trimmed != "" {
			efforts = append(efforts, trimmed)
		}
	}
	return core.ModelCapabilitySchema{
		ModelID:          entry.ID,
		DisplayName:      display,
		ContextWindow:    win,
		Available:        available,
		EffortLevels:     efforts,
		Fast:             false,
		Ultracode:        false,
		SupportsVision:   entry.Images,
		ProviderCommands: slices.Clone(defaultNativeProviderCommands),
	}
}

func profileFromModelsFileEntry(entry ModelsFileEntry, baseURL, apiKey string) provider.ModelProfile {
	ctxWin := entry.Context
	if ctxWin <= 0 {
		ctxWin = defaultContextWindow
	}
	maxOut := entry.Output
	if maxOut <= 0 {
		maxOut = defaultNativeMaxOutTokens
	}
	name := entry.Name
	if name == "" {
		name = entry.ID
	}
	return provider.ModelProfile{
		Name:            name,
		Vendor:          provider.VendorOpenAI,
		APIModel:        entry.ID,
		BaseURL:         baseURL,
		APIKey:          apiKey,
		ContextWindow:   ctxWin,
		MaxOutputTokens: maxOut,
		ImageInput:      entry.Images,
	}
}

func appendAuthenticatedBaseSchemas(
	schemas []core.ModelCapabilitySchema,
	seen map[string]struct{},
	baseCatalog ModelCatalog,
	lookupEnv func(string) string,
) []core.ModelCapabilitySchema {
	for _, s := range baseCatalog.DiscoverSchemas(lookupEnv) {
		if !s.Available {
			continue
		}
		if _, dup := seen[s.ModelID]; dup || len(schemas) >= nativeMaxDiscoveredModels {
			continue
		}
		seen[s.ModelID] = struct{}{}
		schemas = append(schemas, s)
	}
	return schemas
}

// --- OpenAI-Compatible Gateway `/v1/models` Discovery ---

type nativeGatewayTarget struct {
	baseURL string
	apiKey  string
}

type nativeGatewayModel struct {
	id            string
	ownedBy       string
	contextWindow int64
	target        nativeGatewayTarget
}

type openAIModelsListResponse struct {
	Data []openAIModelListItem `json:"data"`
}

type openAIModelListItem struct {
	ID            string `json:"id"`
	OwnedBy       string `json:"owned_by"`
	ContextWindow int64  `json:"context_window"`
	MaxContext    int64  `json:"max_context_length"`
}

func collectGatewayTargets(mf *ModelsFile, lookupEnv func(string) string) []nativeGatewayTarget {
	targets := make([]nativeGatewayTarget, 0, 3)
	seen := make(map[string]struct{}, 3)
	add := func(baseURL, apiKey string) {
		norm := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if norm == "" {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		targets = append(targets, nativeGatewayTarget{
			baseURL: norm,
			apiKey:  strings.TrimSpace(apiKey),
		})
	}

	if mf != nil && mf.BaseURL != "" {
		add(mf.BaseURL, mf.APIKey)
	}
	if openAIBase := strings.TrimSpace(lookupEnv("OPENAI_BASE_URL")); openAIBase != "" {
		add(openAIBase, lookupEnv("OPENAI_API_KEY"))
	}
	if kimiBase := strings.TrimSpace(lookupEnv("KIMI_BASE_URL")); kimiBase != "" {
		keyEnv := selectKimiKeyEnv(lookupEnv)
		add(kimiBase, lookupEnv(keyEnv))
	}
	return targets
}

var gatewayDialPolicy = netguard.DialPolicy{AllowLoopback: true}

func buildGatewayDiscoveryClient(base *http.Client) *http.Client {
	var baseRT http.RoundTripper
	timeout := nativeGatewayTimeout
	if base != nil {
		baseRT = base.Transport
		if base.Timeout > 0 && base.Timeout < nativeGatewayTimeout {
			timeout = base.Timeout
		}
	}
	return &http.Client{
		Transport: netguard.WrapRoundTripperWithPolicy(baseRT, nil, gatewayDialPolicy),
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errGatewayRedirectDisallowed
		},
	}
}

func buildGatewayRuntimeClient(base *http.Client) *http.Client {
	var baseRT http.RoundTripper
	var timeout time.Duration
	if base != nil {
		baseRT = base.Transport
		timeout = base.Timeout
	}
	return &http.Client{
		Transport: netguard.WrapRoundTripperWithPolicy(baseRT, nil, gatewayDialPolicy),
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errGatewayRedirectDisallowed
		},
	}
}

func fetchGatewayModels(
	ctx context.Context,
	client *http.Client,
	target nativeGatewayTarget,
	redactor *eventbus.SecretRedactor,
	extraSecrets []string,
) []nativeGatewayModel {
	modelsURL := strings.TrimRight(target.baseURL, "/") + "/models"
	policy := netguard.OutboundPolicy{
		HasCredentials:     target.apiKey != "",
		AllowCleartextMode: netguard.BindModeLoopback,
	}
	if _, err := netguard.ValidateOutboundURL(modelsURL, policy); err != nil {
		safeURL := netguard.SanitizeURLForLog(target.baseURL)
		if redactor != nil {
			safeURL = redactor.RedactText(safeURL, extraSecrets...)
		}
		slog.Warn("native gateway discovery blocked unsafe url", "base_url", safeURL)
		return nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, nativeGatewayTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	if target.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+target.apiKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, nativeGatewayMaxBytes+1))
	if err != nil || int64(len(body)) > nativeGatewayMaxBytes {
		return nil
	}

	var parsed openAIModelsListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil
	}

	out := make([]nativeGatewayModel, 0, min(len(parsed.Data), nativeMaxDiscoveredModels))
	seen := make(map[string]struct{}, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ctxWin := item.ContextWindow
		if ctxWin <= 0 {
			ctxWin = item.MaxContext
		}
		out = append(out, nativeGatewayModel{
			id:            id,
			ownedBy:       strings.TrimSpace(item.OwnedBy),
			contextWindow: ctxWin,
			target:        target,
		})
		if len(out) >= nativeMaxDiscoveredModels {
			break
		}
	}
	return out
}

func schemaFromGatewayModel(gm nativeGatewayModel) core.ModelCapabilitySchema {
	win := gm.contextWindow
	if win <= 0 {
		win = defaultContextWindow
	}
	return core.ModelCapabilitySchema{
		ModelID:          gm.id,
		DisplayName:      gm.id,
		RoutingGroup:     core.StrPtr(gm.ownedBy),
		ContextWindow:    win,
		Available:        true,
		EffortLevels:     []string{},
		Fast:             false,
		Ultracode:        false,
		SupportsVision:   false,
		ProviderCommands: slices.Clone(defaultNativeProviderCommands),
	}
}

func profileFromGatewayModel(gm nativeGatewayModel) provider.ModelProfile {
	ctxWin := int(gm.contextWindow)
	if ctxWin <= 0 {
		ctxWin = defaultContextWindow
	}
	prof := provider.ModelProfile{
		Name:            gm.id,
		Vendor:          provider.VendorOpenAI,
		APIModel:        gm.id,
		BaseURL:         gm.target.baseURL,
		ContextWindow:   ctxWin,
		MaxOutputTokens: defaultNativeMaxOutTokens,
		ImageInput:      false,
	}
	if gm.target.apiKey != "" {
		prof.APIKey = gm.target.apiKey
	}
	return prof
}
