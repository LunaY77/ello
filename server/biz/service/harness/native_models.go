package harness

import (
	"context"
	"os"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent/provider"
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
)

var defaultNativeProviderCommands = []SlashCommandSpec{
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

// NativeModelCatalog holds configured model profiles and role aliases for the
// in-process NativeAdapter across OpenAI, Anthropic, Gemini, and
// OpenAI-compatible endpoints (such as Kimi K3.1 Pro / K3).
type NativeModelCatalog struct {
	Profiles map[string]provider.ModelProfile
	Aliases  map[string]string
}

// DefaultNativeModelCatalog constructs a baseline catalog of first-party and
// OpenAI-compatible profiles populated from standard host environment variables
// without storing raw API keys in serialized metadata.
func DefaultNativeModelCatalog(lookupEnv func(string) string) NativeModelCatalog {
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

	return NativeModelCatalog{
		Profiles: profiles,
		Aliases:  aliases,
	}
}

// BuildResolver constructs a caching provider.MapResolver for c.
func (c NativeModelCatalog) BuildResolver(opts ...provider.ClientOption) *provider.MapResolver {
	return provider.NewMapResolver(c.Profiles, c.Aliases, opts...)
}

// DiscoverSchemas converts configured profiles into deterministic
// ModelCapabilitySchema entries for GET /v1/harnesses probe output.
func (c NativeModelCatalog) DiscoverSchemas(lookupEnv func(string) string) []ModelCapabilitySchema {
	if lookupEnv == nil {
		lookupEnv = os.Getenv
	}
	names := make([]string, 0, len(c.Profiles))
	for name := range c.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)

	schemas := make([]ModelCapabilitySchema, 0, len(names))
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
		schemas = append(schemas, ModelCapabilitySchema{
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
func (c NativeModelCatalog) HasAnyAuthenticated(lookupEnv func(string) string) bool {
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

// resolveModelWithFallback resolves requested model (or primary) and falls back
// to fallbackModel when requested is unavailable.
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
