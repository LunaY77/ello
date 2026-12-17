package harness

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent/provider"
)

const (
	nativeModelsJSONFileName  = "models.json"
	nativeModelsJSONMaxBytes  = 2 * 1024 * 1024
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

type nativeModelsFileCache struct {
	path    string
	mu      sync.Mutex
	loaded  bool
	modTime time.Time
	size    int64
	file    *NativeModelsFile
}

func newNativeModelsFileCache(elloHome string) *nativeModelsFileCache {
	trimmed := strings.TrimSpace(elloHome)
	if trimmed == "" {
		return nil
	}
	return &nativeModelsFileCache{
		path: filepath.Join(trimmed, nativeModelsJSONFileName),
	}
}

// load inspects `$ELLO_HOME/models.json` via os.Lstat (regular file + <= 2 MiB)
// and reloads only when mtime or size has changed. Returns the cloned snapshot
// and whether the cached file state changed.
func (c *nativeModelsFileCache) load() (*NativeModelsFile, bool) {
	if c == nil || c.path == "" {
		return nil, false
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
		c.mu.Unlock()
		return snap, false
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
	c.file = parsed
	snap := cloneNativeModelsFile(parsed)
	c.mu.Unlock()
	return snap, true
}

func (c *nativeModelsFileCache) clearIfNeeded() (*NativeModelsFile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.loaded && c.file != nil
	c.loaded = false
	c.modTime = time.Time{}
	c.size = 0
	c.file = nil
	return nil, changed
}

func (c *nativeModelsFileCache) storeMalformed(modTime time.Time, size int64) (*NativeModelsFile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.file != nil
	c.loaded = true
	c.modTime = modTime
	c.size = size
	c.file = nil
	return nil, changed
}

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

func mergeNativeDiscovery(
	baseCatalog NativeModelCatalog,
	mf *NativeModelsFile,
	gatewayModels []nativeGatewayModel,
	lookupEnv func(string) string,
) nativeDiscoveryResult {
	profiles := cloneProfileMap(baseCatalog.Profiles)
	aliases := cloneStringMap(baseCatalog.Aliases)
	schemas := make([]ModelCapabilitySchema, 0, 16)
	seen := make(map[string]struct{}, 16)
	authenticated := baseCatalog.HasAnyAuthenticated(lookupEnv)

	var fileDynamic, fileAuthed bool
	schemas, fileDynamic, fileAuthed = applyModelsFileDiscovery(mf, profiles, aliases, schemas, seen)
	var gwDynamic, gwAuthed bool
	schemas, gwDynamic, gwAuthed = applyGatewayDiscovery(gatewayModels, profiles, schemas, seen)

	authenticated = authenticated || fileAuthed || gwAuthed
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
		if _, exists := profiles[gm.id]; !exists {
			profiles[gm.id] = profileFromGatewayModel(gm)
		}
		if _, dup := seen[gm.id]; dup || len(schemas) >= nativeMaxDiscoveredModels {
			continue
		}
		seen[gm.id] = struct{}{}
		schemas = append(schemas, schemaFromGatewayModel(gm))
	}
	return schemas, true, true
}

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

func cloneProfileMap(in map[string]provider.ModelProfile) map[string]provider.ModelProfile {
	out := make(map[string]provider.ModelProfile, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
