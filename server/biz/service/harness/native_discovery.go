package harness

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent/provider"
)

const (
	// nativeModelsJSONFileName is the user/plugin model catalog filename under $ELLO_HOME.
	nativeModelsJSONFileName = "models.json"
	// nativeModelsJSONMaxBytes bounds models.json reads to 2 MiB to prevent memory abuse.
	nativeModelsJSONMaxBytes = 2 * 1024 * 1024
	// nativeMaxDiscoveredModels caps merged Native schemas returned by Probe().
	nativeMaxDiscoveredModels = 512
)

// NativeModelsFileEntry mirrors one model entry in `$ELLO_HOME/models.json`.
type NativeModelsFileEntry struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Context int      `json:"context"`
	Output  int      `json:"output"`
	Images  bool     `json:"images"`
	Efforts []string `json:"efforts"`
}

// NativeModelsFile mirrors the `$ELLO_HOME/models.json` schema written by
// Ello settings or the Magpie integration plugin.
type NativeModelsFile struct {
	Default string                  `json:"default"`
	BaseURL string                  `json:"base_url"`
	APIKey  string                  `json:"api_key"`
	Models  []NativeModelsFileEntry `json:"models"`
}

// nativeModelsFileCache caches parsed `$ELLO_HOME/models.json` keyed by
// `(modTime, size)` and tracks a monotonic generation counter so both Start()
// and Registry.ListHarnesses() detect hot-reloads without re-reading unchanged
// files on every call.
type nativeModelsFileCache struct {
	path    string
	mu      sync.Mutex
	loaded  bool
	modTime time.Time
	size    int64
	gen     uint64
	file    *NativeModelsFile
}

// newNativeModelsFileCache constructs a file cache bound to `$ELLO_HOME/models.json`.
// Returns nil when elloHome is blank.
func newNativeModelsFileCache(elloHome string) *nativeModelsFileCache {
	trimmed := strings.TrimSpace(elloHome)
	if trimmed == "" {
		return nil
	}
	return &nativeModelsFileCache{
		path: filepath.Join(trimmed, nativeModelsJSONFileName),
	}
}

// loadWithGen inspects `$ELLO_HOME/models.json` via os.Lstat (rejecting
// symlinks, non-regular files, and files over 2 MiB) and reloads only when
// mtime or size changed. It returns a deep-cloned snapshot, whether the cached
// file state changed, and the cache's current monotonic generation counter.
func (c *nativeModelsFileCache) loadWithGen() (*NativeModelsFile, bool, uint64) {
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

// hasChangedSince reports whether `$ELLO_HOME/models.json` differs on disk
// from the last cached metadata or has already been reloaded past lastGen
// (for instance, by NativeAdapter.Start before Registry.ListHarnesses).
func (c *nativeModelsFileCache) hasChangedSince(lastGen uint64) bool {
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

// clearIfNeeded resets cached state when models.json is removed or unreadable,
// advancing gen only when a previously valid snapshot was cleared.
func (c *nativeModelsFileCache) clearIfNeeded() (*NativeModelsFile, bool, uint64) {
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

// storeMalformed remembers the `(modTime, size)` of an invalid or oversized
// file so repeated probes do not re-parse or spam warnings until the file
// changes again.
func (c *nativeModelsFileCache) storeMalformed(modTime time.Time, size int64) (*NativeModelsFile, bool, uint64) {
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

// readAndParseNativeModelsFile opens path, re-validates regular-file status
// and the 2 MiB cap on the opened descriptor to guard against TOCTOU swaps,
// and unmarshals the JSON payload without ever logging raw file contents or
// credentials.
func readAndParseNativeModelsFile(path string) (*NativeModelsFile, bool) {
	f, err := os.Open(path)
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
	var parsed NativeModelsFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		slog.Warn("native models.json contains invalid JSON; falling back", "path", path)
		return nil, false
	}
	parsed.Default = strings.TrimSpace(parsed.Default)
	parsed.BaseURL = strings.TrimSpace(parsed.BaseURL)
	parsed.APIKey = strings.TrimSpace(parsed.APIKey)
	return &parsed, true
}

// cloneNativeModelsFile returns an isolated deep copy of in so callers cannot
// mutate cached slices concurrently.
func cloneNativeModelsFile(in *NativeModelsFile) *NativeModelsFile {
	if in == nil {
		return nil
	}
	cp := *in
	if len(in.Models) > 0 {
		cp.Models = make([]NativeModelsFileEntry, len(in.Models))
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
	catalog       NativeModelCatalog
	schemas       []ModelCapabilitySchema
	authenticated bool
}

// mergeNativeDiscovery combines three model sources in strict precedence order:
//  1. Explicit `$ELLO_HOME/models.json` entries (preserving rich metadata and
//     hoisting `default` to the first slot),
//  2. Live OpenAI-compatible gateway `/v1/models` discoveries (permitted to
//     override unauthenticated baseline catalog stubs so Probe and Start stay
//     consistent),
//  3. Authenticated baseline catalog profiles (or the full baseline catalog
//     when no dynamic models were discovered).
//
// When neither `models.json` nor the baseline catalog supplies an authenticated
// primary model, the default alias is pointed at the first discovered gateway
// model so runs without an explicit model ID execute cleanly.
func mergeNativeDiscovery(
	baseCatalog NativeModelCatalog,
	mf *NativeModelsFile,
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
	schemas := make([]ModelCapabilitySchema, 0, 16)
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
		catalog:       NativeModelCatalog{Profiles: profiles, Aliases: aliases},
		schemas:       schemas,
		authenticated: authenticated,
	}
}

// applyModelsFileDiscovery projects explicit `$ELLO_HOME/models.json` entries
// into profiles, aliases, and schemas, recording each declared ID in seen so
// subsequent gateway or baseline passes never clobber user-provided metadata.
func applyModelsFileDiscovery(
	mf *NativeModelsFile,
	profiles map[string]provider.ModelProfile,
	aliases map[string]string,
	schemas []ModelCapabilitySchema,
	seen map[string]struct{},
) ([]ModelCapabilitySchema, bool, bool) {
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

// applyGatewayDiscovery overlays live `/v1/models` discoveries onto profiles
// and schemas. Only IDs already in seen (explicitly declared in models.json or
// claimed by an earlier higher-priority gateway) are protected; baseline
// catalog stubs such as unauthenticated kimi-k3.1-pro are intentionally
// replaced by the reachable gateway profile so Probe() and Start() never
// diverge.
func applyGatewayDiscovery(
	gatewayModels []nativeGatewayModel,
	profiles map[string]provider.ModelProfile,
	schemas []ModelCapabilitySchema,
	seen map[string]struct{},
) ([]ModelCapabilitySchema, bool, bool) {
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

// orderedNativeModelsEntries deduplicates models.json entries while hoisting
// mf.Default to index 0 when present (or synthesizing an entry when only
// mf.Default is specified).
func orderedNativeModelsEntries(mf *NativeModelsFile) []NativeModelsFileEntry {
	out := make([]NativeModelsFileEntry, 0, len(mf.Models)+1)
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
		out = append(out, NativeModelsFileEntry{
			ID:   mf.Default,
			Name: mf.Default,
		})
	}
	return out
}

// schemaFromModelsFileEntry converts a models.json entry into a secret-free
// UI-facing ModelCapabilitySchema.
func schemaFromModelsFileEntry(entry NativeModelsFileEntry, available bool) ModelCapabilitySchema {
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
	return ModelCapabilitySchema{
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

// profileFromModelsFileEntry builds an executable OpenAI-compatible
// ModelProfile backed by the models.json base_url and api_key.
func profileFromModelsFileEntry(entry NativeModelsFileEntry, baseURL, apiKey string) provider.ModelProfile {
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

// appendAuthenticatedBaseSchemas appends any remaining host-authenticated
// baseline profiles not already shadowed by models.json or gateway discoveries.
func appendAuthenticatedBaseSchemas(
	schemas []ModelCapabilitySchema,
	seen map[string]struct{},
	baseCatalog NativeModelCatalog,
	lookupEnv func(string) string,
) []ModelCapabilitySchema {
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
