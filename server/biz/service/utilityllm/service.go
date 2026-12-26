// Package utilityllm provides lightweight, single-shot text completion over
// authenticated Native LLM providers for non-interactive helper tasks such as
// multi-turn side-chat distillation and background session auto-titling.
//
// Invariants:
//   - Never spawns external CLI harnesses (Claude/Codex/AGY); when no Native
//     provider has valid credentials, CompleteText returns ErrNoUtilityProvider
//     without emitting Error-level logs so callers fall back deterministically.
//   - Always executes tool-free, non-reasoning completions with bounded output
//     tokens, max 2 attempts (1 retry), and a short per-call timeout (default 10s).
//   - Hot-reloads `$ELLO_HOME/models.json` safely using os.Lstat + opened-FD
//     f.Stat() (rejecting symlinks, non-regular files, and files > 2 MiB) and
//     never logs raw API keys.
package utilityllm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/LunaY77/ello/server/biz/service/harness/native"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	// TaskSideChatDistill identifies multi-turn btw side-chat conclusion distillation.
	TaskSideChatDistill = "side_chat_distill"
	// TaskSessionAutoTitle identifies background concise session title generation.
	TaskSessionAutoTitle = "session_auto_title"

	defaultTimeout      = 10 * time.Second
	defaultMaxTokens    = 512
	modelsFileName      = "models.json"
	modelsFileMaxBytes  = 2 * 1024 * 1024
	retryBaseDelay      = 250 * time.Millisecond
	retryMaxDelay       = 1500 * time.Millisecond
	defaultClientOutTok = 4096
)

// ErrNoUtilityProvider indicates no authenticated Native LLM provider is
// available for lightweight text completion. Callers should degrade quietly
// to deterministic rule-based output.
var ErrNoUtilityProvider = errors.New("no authenticated native utility llm provider available")

var errRedirectDisallowed = errors.New("http redirects are disabled for utility llm requests")

// Request configures a single lightweight text-completion call.
type Request struct {
	Task           string
	PreferredModel string
	SystemPrompt   string
	UserPrompt     string
	MaxTokens      int
	Timeout        time.Duration
}

// Result contains the completed text and the model identifier that produced it.
type Result struct {
	Text  string
	Model string
}

// Completer executes tool-free single-shot text completions for utility tasks.
type Completer interface {
	CompleteText(ctx context.Context, req Request) (Result, error)
}

// Options configures a utilityllm Service.
type Options struct {
	ElloHome        string
	BaseCatalog     *native.ModelCatalog
	Resolver        provider.Resolver
	CandidateModels []string
	HTTPClient      *http.Client
	EnvLookup       func(string) string
	Redactor        *eventbus.SecretRedactor
	SecretRegistrar func(string)
	Logger          *slog.Logger
}

type candidateModel struct {
	ref      string
	apiModel string
	vendor   provider.Vendor
}

type modelsFileCache struct {
	path    string
	mu      sync.Mutex
	loaded  bool
	modTime time.Time
	size    int64
	file    *native.ModelsFile
}

// Service implements Completer backed by hot-reloaded Native model profiles
// and pkg/agent/provider streaming retry collection.
//
// Lock ordering invariant (strictly acyclic):
//   - syncMu serializes `$ELLO_HOME/models.json` fingerprint inspection, disk
//     reads, and resolver swaps so concurrent hot-reloads can never overwrite
//     newer configs with stale ones.
//   - mu protects cachedCatalog / cachedResolver / cachedFile snapshots.
type Service struct {
	syncMu          sync.Mutex
	mu              sync.RWMutex
	customResolver  provider.Resolver
	customModels    []string
	baseCatalog     native.ModelCatalog
	modelsCache     *modelsFileCache
	cachedCatalog   native.ModelCatalog
	cachedResolver  provider.Resolver
	cachedFile      *native.ModelsFile
	httpClient      *http.Client
	envLookup       func(string) string
	redactor        *eventbus.SecretRedactor
	secretRegistrar func(string)
	logger          *slog.Logger
}

// NewService constructs a utilityllm Service using hot-reloaded
// `$ELLO_HOME/models.json` and standard Native provider environment variables.
func NewService(opts Options) *Service {
	envLookup := opts.EnvLookup
	if envLookup == nil {
		envLookup = os.Getenv
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var baseCatalog native.ModelCatalog
	if opts.BaseCatalog != nil {
		baseCatalog = *opts.BaseCatalog
	} else {
		baseCatalog = native.DefaultModelCatalog(envLookup)
	}
	elloHome := strings.TrimSpace(opts.ElloHome)
	if elloHome == "" && opts.BaseCatalog == nil && opts.Resolver == nil {
		elloHome = strings.TrimSpace(envLookup("ELLO_HOME"))
	}
	var mCache *modelsFileCache
	if elloHome != "" && opts.Resolver == nil {
		mCache = &modelsFileCache{path: filepath.Join(elloHome, modelsFileName)}
	}
	// Always enforce no-redirect SSRF guard and bounded timeout even when callers
	// omit opts.HTTPClient (production wiring passes nil).
	safeHTTP := &http.Client{
		Timeout: defaultTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errRedirectDisallowed
		},
	}
	if opts.HTTPClient != nil {
		safeHTTP.Transport = opts.HTTPClient.Transport
		if opts.HTTPClient.Timeout > 0 {
			safeHTTP.Timeout = opts.HTTPClient.Timeout
		}
	}

	svc := &Service{
		customResolver:  opts.Resolver,
		customModels:    slices.Clone(opts.CandidateModels),
		baseCatalog:     baseCatalog,
		modelsCache:     mCache,
		httpClient:      safeHTTP,
		envLookup:       envLookup,
		redactor:        opts.Redactor,
		secretRegistrar: opts.SecretRegistrar,
		logger:          logger,
	}
	if opts.Resolver == nil {
		svc.rebuildResolver(nil)
	}
	return svc
}

// CompleteText performs a single tool-free text completion using the fastest
// authenticated Native model available. Returns ErrNoUtilityProvider when no
// Native credentials are configured.
func (s *Service) CompleteText(ctx context.Context, req Request) (Result, error) {
	if s == nil {
		return Result{}, ErrNoUtilityProvider
	}
	userPrompt := strings.TrimSpace(req.UserPrompt)
	if userPrompt == "" {
		return Result{}, errors.New("utilityllm user prompt must not be empty")
	}

	resolver, modelRef, err := s.resolveCandidate(req.PreferredModel)
	if err != nil {
		return Result{}, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resolved, err := resolver.Resolve(callCtx, modelRef)
	if err != nil {
		return Result{}, fmt.Errorf("resolve utility model %q: %w", modelRef, err)
	}

	messages := make([]agent.Message, 0, 2)
	if sys := strings.TrimSpace(req.SystemPrompt); sys != "" {
		messages = append(messages, agent.NewSystemMessage(sys))
	}
	messages = append(messages, agent.NewUserMessage(userPrompt))

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	apiModel := strings.TrimSpace(resolved.Profile.APIModel)
	if apiModel == "" {
		apiModel = modelRef
	}

	policy := provider.RetryPolicy{
		RequestMaxRetries: 1,
		StreamMaxRetries:  1,
		BaseDelay:         retryBaseDelay,
		MaxDelay:          retryMaxDelay,
	}
	turn, err := provider.CollectStreamWithRetry(
		callCtx,
		resolved.Provider,
		agent.StreamRequest{
			Model:           apiModel,
			Messages:        messages,
			MaxOutputTokens: maxTokens,
		},
		policy,
		nil,
		nil,
	)
	if err != nil {
		safeErr := err.Error()
		if s.redactor != nil {
			safeErr = s.redactor.RedactText(safeErr)
		}
		s.logger.DebugContext(ctx, "utilityllm completion failed; caller may fall back",
			"task", req.Task,
			"model", modelRef,
			"error", safeErr,
		)
		return Result{}, err
	}

	reportedModel := strings.TrimSpace(turn.Message.Model)
	if reportedModel == "" {
		reportedModel = apiModel
	}
	return Result{
		Text:  strings.TrimSpace(turn.Message.Content),
		Model: reportedModel,
	}, nil
}

func (s *Service) resolveCandidate(preferredModel string) (provider.Resolver, string, error) {
	if s.customResolver != nil {
		modelRef := selectFromCustomModels(s.customModels, preferredModel, s.configuredFastModel())
		return s.customResolver, modelRef, nil
	}

	s.syncModelsFile()

	s.mu.RLock()
	resolver := s.cachedResolver
	catalog := s.cachedCatalog
	mf := s.cachedFile
	s.mu.RUnlock()

	if resolver == nil {
		return nil, "", ErrNoUtilityProvider
	}

	candidates := collectAuthenticatedCandidates(catalog, mf, s.envLookup)
	if len(candidates) == 0 {
		return nil, "", ErrNoUtilityProvider
	}

	chosen := selectBestCandidate(candidates, mf, preferredModel, s.configuredFastModel())
	if chosen == "" {
		return nil, "", ErrNoUtilityProvider
	}
	return resolver, chosen, nil
}

func (s *Service) configuredFastModel() string {
	for _, key := range []string{"ELLO_UTILITY_MODEL", "ELLO_FAST_MODEL"} {
		if v := strings.TrimSpace(s.envLookup(key)); v != "" {
			return v
		}
	}
	return ""
}

func (s *Service) syncModelsFile() {
	if s.modelsCache == nil {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	mf, changed := s.modelsCache.load()
	if mf != nil && mf.APIKey != "" && s.secretRegistrar != nil {
		s.secretRegistrar(mf.APIKey)
	}
	if !changed {
		return
	}
	s.rebuildResolver(mf)
}

func (s *Service) rebuildResolver(mf *native.ModelsFile) {
	profiles := maps.Clone(s.baseCatalog.Profiles)
	if profiles == nil {
		profiles = make(map[string]provider.ModelProfile)
	}
	aliases := maps.Clone(s.baseCatalog.Aliases)
	if aliases == nil {
		aliases = make(map[string]string)
	}

	if mf != nil && isModelsFileAuthenticated(mf) {
		for _, entry := range mf.Models {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				continue
			}
			profiles[id] = profileFromModelsEntry(entry, mf.BaseURL, mf.APIKey)
		}
		if def := strings.TrimSpace(mf.Default); def != "" {
			if _, ok := profiles[def]; !ok {
				profiles[def] = profileFromModelsEntry(native.ModelsFileEntry{ID: def, Name: def}, mf.BaseURL, mf.APIKey)
			}
		}
		if cfgFast := s.configuredFastModel(); cfgFast != "" {
			if _, ok := profiles[cfgFast]; !ok && mf.BaseURL != "" {
				profiles[cfgFast] = profileFromModelsEntry(native.ModelsFileEntry{ID: cfgFast, Name: cfgFast}, mf.BaseURL, mf.APIKey)
			}
		}
	}

	merged := native.ModelCatalog{Profiles: profiles, Aliases: aliases}
	var clientOpts []provider.ClientOption
	if s.httpClient != nil {
		clientOpts = append(clientOpts, provider.WithHTTPClient(s.httpClient))
	}
	resolver := merged.BuildResolver(clientOpts...)

	s.mu.Lock()
	s.cachedCatalog = merged
	s.cachedResolver = resolver
	s.cachedFile = mf
	s.mu.Unlock()
}

func collectAuthenticatedCandidates(
	catalog native.ModelCatalog,
	mf *native.ModelsFile,
	lookupEnv func(string) string,
) []candidateModel {
	out := make([]candidateModel, 0, len(catalog.Profiles))
	seen := make(map[string]struct{}, len(catalog.Profiles))

	add := func(ref string, prof provider.ModelProfile) {
		if _, dup := seen[ref]; dup {
			return
		}
		if !profileAuthenticated(prof, lookupEnv) {
			return
		}
		seen[ref] = struct{}{}
		out = append(out, candidateModel{
			ref:      ref,
			apiModel: prof.APIModel,
			vendor:   prof.Vendor,
		})
	}

	// Preserve models.json declaration order first so user-configured models take priority.
	if mf != nil && isModelsFileAuthenticated(mf) {
		for _, entry := range mf.Models {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				continue
			}
			if prof, ok := catalog.Profiles[id]; ok {
				add(id, prof)
			}
		}
		if def := strings.TrimSpace(mf.Default); def != "" {
			if prof, ok := catalog.Profiles[def]; ok {
				add(def, prof)
			}
		}
	}

	// Append remaining authenticated catalog profiles in deterministic order.
	names := make([]string, 0, len(catalog.Profiles))
	for name := range catalog.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		add(name, catalog.Profiles[name])
	}
	return out
}

func selectBestCandidate(
	candidates []candidateModel,
	mf *native.ModelsFile,
	preferredModel string,
	configuredFast string,
) string {
	if len(candidates) == 0 {
		return ""
	}
	if cfg := strings.TrimSpace(configuredFast); cfg != "" {
		if match := findCandidateMatch(candidates, cfg); match != "" {
			return match
		}
	}

	prefVendor := inferVendorHint(preferredModel)
	if prefVendor != "" {
		for _, c := range candidates {
			if c.vendor == prefVendor && isLightweightModelName(c.ref, c.apiModel) {
				return c.ref
			}
		}
	}
	for _, c := range candidates {
		if isLightweightModelName(c.ref, c.apiModel) {
			return c.ref
		}
	}

	if pref := strings.TrimSpace(preferredModel); pref != "" {
		if match := findCandidateMatch(candidates, pref); match != "" {
			return match
		}
	}

	if mf != nil && strings.TrimSpace(mf.Default) != "" {
		if match := findCandidateMatch(candidates, mf.Default); match != "" {
			return match
		}
	}
	return candidates[0].ref
}

func selectFromCustomModels(models []string, preferredModel, configuredFast string) string {
	if cfg := strings.TrimSpace(configuredFast); cfg != "" {
		for _, m := range models {
			if strings.EqualFold(strings.TrimSpace(m), cfg) {
				return strings.TrimSpace(m)
			}
		}
	}
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed != "" && isLightweightModelName(trimmed, trimmed) {
			return trimmed
		}
	}
	if pref := strings.TrimSpace(preferredModel); pref != "" {
		if len(models) == 0 {
			return pref
		}
		for _, m := range models {
			if strings.EqualFold(strings.TrimSpace(m), pref) {
				return strings.TrimSpace(m)
			}
		}
	}
	for _, m := range models {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			return trimmed
		}
	}
	if pref := strings.TrimSpace(preferredModel); pref != "" {
		return pref
	}
	return "default"
}

func findCandidateMatch(candidates []candidateModel, target string) string {
	needle := strings.TrimSpace(target)
	if needle == "" {
		return ""
	}
	for _, c := range candidates {
		if strings.EqualFold(c.ref, needle) || strings.EqualFold(c.apiModel, needle) {
			return c.ref
		}
	}
	return ""
}

func isLightweightModelName(ref, apiModel string) bool {
	joined := strings.ToLower(ref + " " + apiModel)
	for _, token := range []string{"flash", "haiku", "mini", "nano", "lite", "fast"} {
		if strings.Contains(joined, token) {
			return true
		}
	}
	return false
}

func inferVendorHint(model string) provider.Vendor {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case lower == "":
		return ""
	case strings.Contains(lower, "claude") || strings.Contains(lower, "anthropic"):
		return provider.VendorAnthropic
	case strings.Contains(lower, "gemini"):
		return provider.VendorGemini
	case strings.Contains(lower, "gpt") || strings.Contains(lower, "o1") || strings.Contains(lower, "o3") || strings.Contains(lower, "o4") || strings.Contains(lower, "openai"):
		return provider.VendorOpenAI
	default:
		return ""
	}
}

func profileAuthenticated(prof provider.ModelProfile, lookupEnv func(string) string) bool {
	if strings.TrimSpace(prof.APIKey) != "" {
		return true
	}
	if prof.APIKeyEnv != "" && strings.TrimSpace(lookupEnv(prof.APIKeyEnv)) != "" {
		return true
	}
	// A keyless profile is only considered reachable when pointing to a validated
	// loopback OpenAI-compatible gateway (e.g., local Ollama/vLLM or local test server).
	if prof.APIKeyEnv == "" && isAllowedLoopbackBaseURL(prof.BaseURL) {
		return true
	}
	return false
}

func isModelsFileAuthenticated(mf *native.ModelsFile) bool {
	if mf == nil {
		return false
	}
	if strings.TrimSpace(mf.APIKey) != "" {
		return true
	}
	return isAllowedLoopbackBaseURL(mf.BaseURL)
}

func isAllowedLoopbackBaseURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	_, err := netguard.ValidateOutboundURL(trimmed, netguard.OutboundPolicy{
		HasCredentials:     false,
		AllowCleartextMode: netguard.BindModeLoopback,
	})
	if err != nil {
		return false
	}
	// Restrict keyless access strictly to loopback addresses so remote HTTPS endpoints
	// without an API key are never mistaken for authenticated providers.
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "http://127.0.0.1") ||
		strings.HasPrefix(lower, "http://localhost") ||
		strings.HasPrefix(lower, "http://[::1]")
}

func profileFromModelsEntry(entry native.ModelsFileEntry, baseURL, apiKey string) provider.ModelProfile {
	maxOut := entry.Output
	if maxOut <= 0 {
		maxOut = defaultClientOutTok
	}
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		name = strings.TrimSpace(entry.ID)
	}
	return provider.ModelProfile{
		Name:            name,
		Vendor:          provider.VendorOpenAI,
		APIModel:        strings.TrimSpace(entry.ID),
		BaseURL:         strings.TrimSpace(baseURL),
		APIKey:          strings.TrimSpace(apiKey),
		ContextWindow:   entry.Context,
		MaxOutputTokens: maxOut,
		ImageInput:      entry.Images,
	}
}

func (c *modelsFileCache) load() (*native.ModelsFile, bool) {
	if c == nil || c.path == "" {
		return nil, false
	}
	fi, err := os.Lstat(c.path)
	if err != nil {
		return c.clearIfNeeded()
	}
	if !fi.Mode().IsRegular() || fi.Size() > modelsFileMaxBytes {
		return c.storeEmpty(fi.ModTime(), fi.Size())
	}

	c.mu.Lock()
	if c.loaded && c.modTime.Equal(fi.ModTime()) && c.size == fi.Size() {
		snap := c.file
		c.mu.Unlock()
		return snap, false
	}
	c.mu.Unlock()

	parsed := readModelsFile(c.path)

	c.mu.Lock()
	c.loaded = true
	c.modTime = fi.ModTime()
	c.size = fi.Size()
	c.file = parsed
	c.mu.Unlock()
	return parsed, true
}

func (c *modelsFileCache) clearIfNeeded() (*native.ModelsFile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.loaded && c.file != nil
	c.loaded = false
	c.modTime = time.Time{}
	c.size = 0
	c.file = nil
	return nil, changed
}

func (c *modelsFileCache) storeEmpty(modTime time.Time, size int64) (*native.ModelsFile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := c.file != nil
	c.loaded = true
	c.modTime = modTime
	c.size = size
	c.file = nil
	return nil, changed
}

func readModelsFile(path string) *native.ModelsFile {
	f, err := safefs.OpenReadShared(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > modelsFileMaxBytes {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, modelsFileMaxBytes+1))
	if err != nil || int64(len(raw)) > modelsFileMaxBytes {
		return nil
	}
	var parsed native.ModelsFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	parsed.Default = strings.TrimSpace(parsed.Default)
	parsed.BaseURL = strings.TrimSpace(parsed.BaseURL)
	parsed.APIKey = strings.TrimSpace(parsed.APIKey)
	return &parsed
}
