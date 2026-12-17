package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	// nativeGatewayMaxBytes caps GET /v1/models response bodies at 2 MiB.
	nativeGatewayMaxBytes = 2 * 1024 * 1024
	// nativeGatewayTimeout bounds each gateway discovery HTTP call to 3 seconds
	// so an unreachable local proxy never stalls GET /v1/harnesses.
	nativeGatewayTimeout = 3 * time.Second
)

// errGatewayRedirectDisallowed aborts HTTP 3xx redirects during gateway model
// discovery and runtime requests to prevent SSRF pivots and Authorization
// header forwarding to untrusted hosts.
var errGatewayRedirectDisallowed = errors.New("http redirects are disabled for gateway model discovery")

// nativeGatewayTarget identifies one OpenAI-compatible gateway base URL and
// its optional bearer API key. When apiKey is empty (e.g. local Ollama/vLLM),
// both discovery and runtime execution operate in keyless mode.
type nativeGatewayTarget struct {
	baseURL string
	apiKey  string
}

// nativeGatewayModel holds one normalized model entry returned by GET /v1/models
// together with the gateway target that advertised it.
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

// collectGatewayTargets builds the deduplicated, priority-ordered list of
// OpenAI-compatible gateway targets to probe:
//  1. `$ELLO_HOME/models.json` `base_url` (highest priority),
//  2. `OPENAI_BASE_URL` (paired with `OPENAI_API_KEY` when set),
//  3. `KIMI_BASE_URL` (paired with `KIMI_API_KEY` or `MOONSHOT_API_KEY` when set).
//
// Targets with an empty API key remain eligible so keyless loopback gateways
// such as Ollama, vLLM, or LM Studio can be discovered and invoked directly.
func collectGatewayTargets(mf *NativeModelsFile, lookupEnv func(string) string) []nativeGatewayTarget {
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

// buildGatewayDiscoveryClient constructs an HTTP client for GET /v1/models
// probes with a hard <=3s timeout and disabled 3xx redirect following.
func buildGatewayDiscoveryClient(base *http.Client) *http.Client {
	client := &http.Client{
		Timeout: nativeGatewayTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errGatewayRedirectDisallowed
		},
	}
	if base != nil {
		client.Transport = base.Transport
		if base.Timeout > 0 && base.Timeout < nativeGatewayTimeout {
			client.Timeout = base.Timeout
		}
	}
	return client
}

// buildGatewayRuntimeClient wraps an optional injected HTTP client for runtime
// model execution while preserving the no-redirect SSRF defense.
func buildGatewayRuntimeClient(base *http.Client) *http.Client {
	if base == nil {
		return nil
	}
	return &http.Client{
		Transport: base.Transport,
		Timeout:   base.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errGatewayRedirectDisallowed
		},
	}
}

// fetchGatewayModels queries `<baseURL>/models` after enforcing
// netguard.ValidateOutboundURL (loopback-only cleartext HTTP, zero embedded
// userinfo/query/fragment smuggling). Rejected URLs are sanitized via
// netguard.SanitizeURLForLog and SecretRedactor before logging so embedded
// credentials or custom API keys never reach server logs. Network, HTTP, or
// JSON errors degrade gracefully to nil.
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

// schemaFromGatewayModel projects a gateway `/v1/models` entry into a
// secret-free UI-facing ModelCapabilitySchema marked Available.
func schemaFromGatewayModel(gm nativeGatewayModel) ModelCapabilitySchema {
	win := gm.contextWindow
	if win <= 0 {
		win = defaultContextWindow
	}
	return ModelCapabilitySchema{
		ModelID:          gm.id,
		DisplayName:      gm.id,
		RoutingGroup:     strPtr(gm.ownedBy),
		ContextWindow:    win,
		Available:        true,
		EffortLevels:     []string{},
		Fast:             false,
		Ultracode:        false,
		SupportsVision:   false,
		ProviderCommands: slices.Clone(defaultNativeProviderCommands),
	}
}

// profileFromGatewayModel builds an executable OpenAI-compatible ModelProfile
// for a gateway-discovered model. When target.apiKey is empty (keyless local
// gateways such as Ollama/vLLM), both APIKey and APIKeyEnv are intentionally
// left unset so provider.ModelProfile.ResolveAPIKey succeeds and
// NewOpenAIProvider supplies its placeholder key.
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
