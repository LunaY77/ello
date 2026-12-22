package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// Vendor identifies which first-party Go SDK backs a ModelProfile.
type Vendor string

// Supported LLM SDK vendors.
const (
	VendorOpenAI    Vendor = "openai"
	VendorAnthropic Vendor = "anthropic"
	VendorGemini    Vendor = "gemini"
)

// ModelProfile configures a named model endpoint without exposing raw secrets
// through fmt or JSON serialization.
type ModelProfile struct {
	Name            string            `json:"name,omitempty"`
	Vendor          Vendor            `json:"vendor"`
	APIModel        string            `json:"api_model"`
	BaseURL         string            `json:"base_url,omitempty"`
	APIKey          string            `json:"-"`
	APIKeyEnv       string            `json:"api_key_env,omitempty"`
	HTTPHeaders     map[string]string `json:"http_headers,omitempty"`
	ContextWindow   int               `json:"context_window,omitempty"`
	MaxOutputTokens int               `json:"max_output_tokens,omitempty"`
	ReasoningEffort string            `json:"reasoning_effort,omitempty"`
	ImageInput      bool              `json:"image_input"`
	UseResponsesAPI bool              `json:"use_responses_api,omitempty"`
}

// String formats ModelProfile safely without leaking APIKey or auth headers.
func (p ModelProfile) String() string {
	return fmt.Sprintf("ModelProfile{name=%q, vendor=%q, model=%q, base_url=%q}", p.Name, p.Vendor, p.APIModel, p.BaseURL)
}

// MarshalJSON ensures APIKey is never emitted during JSON serialization.
func (p ModelProfile) MarshalJSON() ([]byte, error) {
	type safeAlias struct {
		Name            string `json:"name,omitempty"`
		Vendor          Vendor `json:"vendor"`
		APIModel        string `json:"api_model"`
		BaseURL         string `json:"base_url,omitempty"`
		APIKeyEnv       string `json:"api_key_env,omitempty"`
		ContextWindow   int    `json:"context_window,omitempty"`
		MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
		ReasoningEffort string `json:"reasoning_effort,omitempty"`
		ImageInput      bool   `json:"image_input"`
		UseResponsesAPI bool   `json:"use_responses_api,omitempty"`
	}
	return json.Marshal(safeAlias{
		Name:            p.Name,
		Vendor:          p.Vendor,
		APIModel:        p.APIModel,
		BaseURL:         p.BaseURL,
		APIKeyEnv:       p.APIKeyEnv,
		ContextWindow:   p.ContextWindow,
		MaxOutputTokens: p.MaxOutputTokens,
		ReasoningEffort: p.ReasoningEffort,
		ImageInput:      p.ImageInput,
		UseResponsesAPI: p.UseResponsesAPI,
	})
}

// Validate verifies profile fields, mutual exclusion of APIKey/APIKeyEnv,
// and outbound BaseURL safety (when BaseURL is non-empty).
func (p ModelProfile) Validate(policy netguard.OutboundPolicy) error {
	if strings.TrimSpace(p.APIModel) == "" {
		return agent.NewError(agent.ErrKindConfig, "api_model must not be empty")
	}
	switch p.Vendor {
	case VendorOpenAI, VendorAnthropic, VendorGemini:
	default:
		return agent.NewError(agent.ErrKindConfig, fmt.Sprintf("unsupported provider vendor %q", p.Vendor))
	}
	if p.APIKey != "" && p.APIKeyEnv != "" {
		return agent.NewError(agent.ErrKindConfig, "set either api_key or api_key_env, not both")
	}
	if p.ContextWindow < 0 || p.MaxOutputTokens < 0 {
		return agent.NewError(agent.ErrKindConfig, "context_window and max_output_tokens must be non-negative")
	}
	if strings.TrimSpace(p.BaseURL) != "" {
		if _, err := netguard.ValidateOutboundURL(p.BaseURL, policy); err != nil {
			return agent.WrapError(agent.ErrKindConfig, "invalid provider base_url", err)
		}
	}
	return nil
}

// ResolveAPIKey returns the effective credential without logging or exposing it.
func (p ModelProfile) ResolveAPIKey() (string, error) {
	if p.APIKey != "" {
		return p.APIKey, nil
	}
	if p.APIKeyEnv != "" {
		val := strings.TrimSpace(os.Getenv(p.APIKeyEnv))
		if val == "" {
			return "", agent.NewError(agent.ErrKindConfig, fmt.Sprintf("missing environment variable %s", p.APIKeyEnv))
		}
		return val, nil
	}
	return "", nil
}

// ClientOption configures provider construction (HTTP client, URL policy, etc.).
type ClientOption func(*clientOptions)

type clientOptions struct {
	httpClient     *http.Client
	outboundPolicy netguard.OutboundPolicy
}

// WithHTTPClient injects a custom *http.Client (e.g., for httptest.Server unit tests).
func WithHTTPClient(c *http.Client) ClientOption {
	return func(o *clientOptions) {
		o.httpClient = c
	}
}

// WithOutboundPolicy customizes BaseURL validation rules (defaults to loopback-only cleartext).
func WithOutboundPolicy(policy netguard.OutboundPolicy) ClientOption {
	return func(o *clientOptions) {
		o.outboundPolicy = policy
	}
}

func resolveClientOptions(opts []ClientOption) clientOptions {
	cfg := clientOptions{
		outboundPolicy: netguard.OutboundPolicy{
			HasCredentials:     true,
			AllowCleartextMode: netguard.BindModeLoopback,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// ResolvedModel bundles a validated ModelProfile with its live agent.Provider.
type ResolvedModel struct {
	Profile  ModelProfile
	Provider agent.Provider
}

// Resolver maps a profile name or model reference to a ResolvedModel.
type Resolver interface {
	Resolve(ctx context.Context, ref string) (ResolvedModel, error)
}

// StaticResolver always returns the same ResolvedModel (ideal for tests and embedded runners).
type StaticResolver struct {
	Model ResolvedModel
}

// Resolve ignores ref and returns StaticResolver.Model.
func (r StaticResolver) Resolve(_ context.Context, _ string) (ResolvedModel, error) {
	if r.Model.Provider == nil {
		return ResolvedModel{}, agent.NewError(agent.ErrKindConfig, "static resolver has nil provider")
	}
	return r.Model, nil
}

// MapResolver resolves named ModelProfiles from an in-memory map, caching
// constructed Provider instances thread-safely.
type MapResolver struct {
	mu       sync.RWMutex
	profiles map[string]ModelProfile
	aliases  map[string]string
	cache    map[string]agent.Provider
	opts     []ClientOption
}

// NewMapResolver creates a MapResolver for profiles and optional role aliases.
func NewMapResolver(profiles map[string]ModelProfile, aliases map[string]string, opts ...ClientOption) *MapResolver {
	cp := make(map[string]ModelProfile, len(profiles))
	for k, v := range profiles {
		cp[k] = v
	}
	ca := make(map[string]string, len(aliases))
	for k, v := range aliases {
		ca[k] = v
	}
	return &MapResolver{
		profiles: cp,
		aliases:  ca,
		cache:    make(map[string]agent.Provider, len(profiles)),
		opts:     opts,
	}
}

// Resolve resolves ref (following at most one alias hop) into a ResolvedModel.
func (r *MapResolver) Resolve(ctx context.Context, ref string) (ResolvedModel, error) {
	key := strings.TrimSpace(ref)
	r.mu.RLock()
	if target, ok := r.aliases[key]; ok {
		key = target
	}
	profile, ok := r.profiles[key]
	cached := r.cache[key]
	r.mu.RUnlock()
	if !ok {
		return ResolvedModel{}, agent.NewError(agent.ErrKindConfig, fmt.Sprintf("unknown model profile %q", ref))
	}
	if cached != nil {
		return ResolvedModel{Profile: profile, Provider: cached}, nil
	}
	p, err := NewFromProfile(ctx, profile, r.opts...)
	if err != nil {
		return ResolvedModel{}, err
	}
	r.mu.Lock()
	r.cache[key] = p
	r.mu.Unlock()
	return ResolvedModel{Profile: profile, Provider: p}, nil
}

// NewFromProfile constructs a first-party SDK Provider for profile.
func NewFromProfile(ctx context.Context, profile ModelProfile, opts ...ClientOption) (agent.Provider, error) {
	cfg := resolveClientOptions(opts)
	if err := profile.Validate(cfg.outboundPolicy); err != nil {
		return nil, err
	}
	apiKey, err := profile.ResolveAPIKey()
	if err != nil {
		return nil, err
	}
	switch profile.Vendor {
	case VendorOpenAI:
		return NewOpenAIProvider(OpenAIConfig{
			APIKey:          apiKey,
			BaseURL:         profile.BaseURL,
			DefaultModel:    profile.APIModel,
			ExtraHeaders:    profile.HTTPHeaders,
			UseResponsesAPI: profile.UseResponsesAPI,
			HTTPClient:      cfg.httpClient,
		}), nil
	case VendorAnthropic:
		return NewAnthropicProvider(AnthropicConfig{
			APIKey:          apiKey,
			BaseURL:         profile.BaseURL,
			DefaultModel:    profile.APIModel,
			DefaultMaxToken: profile.MaxOutputTokens,
			ExtraHeaders:    profile.HTTPHeaders,
			HTTPClient:      cfg.httpClient,
		}), nil
	case VendorGemini:
		return NewGeminiProvider(ctx, GeminiConfig{
			APIKey:       apiKey,
			BaseURL:      profile.BaseURL,
			DefaultModel: profile.APIModel,
			HTTPClient:   cfg.httpClient,
		})
	default:
		return nil, agent.NewError(agent.ErrKindConfig, fmt.Sprintf("unsupported vendor %q", profile.Vendor))
	}
}
