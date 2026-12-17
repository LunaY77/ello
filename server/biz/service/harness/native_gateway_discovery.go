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
	"github.com/LunaY77/ello/server/pkg/netguard"
)

const (
	nativeGatewayMaxBytes = 2 * 1024 * 1024
	nativeGatewayTimeout  = 3 * time.Second
)

var errGatewayRedirectDisallowed = errors.New("http redirects are disabled for gateway model discovery")

type nativeGatewayTarget struct {
	baseURL   string
	apiKey    string
	apiKeyEnv string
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

func collectGatewayTargets(mf *NativeModelsFile, lookupEnv func(string) string) []nativeGatewayTarget {
	targets := make([]nativeGatewayTarget, 0, 3)
	seen := make(map[string]struct{}, 3)
	add := func(baseURL, apiKey, apiKeyEnv string) {
		norm := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if norm == "" {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		targets = append(targets, nativeGatewayTarget{
			baseURL:   norm,
			apiKey:    strings.TrimSpace(apiKey),
			apiKeyEnv: strings.TrimSpace(apiKeyEnv),
		})
	}

	if mf != nil && mf.BaseURL != "" {
		add(mf.BaseURL, mf.APIKey, "")
	}
	if openAIBase := strings.TrimSpace(lookupEnv("OPENAI_BASE_URL")); openAIBase != "" {
		add(openAIBase, lookupEnv("OPENAI_API_KEY"), "OPENAI_API_KEY")
	}
	if kimiBase := strings.TrimSpace(lookupEnv("KIMI_BASE_URL")); kimiBase != "" {
		keyEnv := selectKimiKeyEnv(lookupEnv)
		add(kimiBase, lookupEnv(keyEnv), keyEnv)
	}
	return targets
}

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

func fetchGatewayModels(
	ctx context.Context,
	client *http.Client,
	target nativeGatewayTarget,
) []nativeGatewayModel {
	modelsURL := strings.TrimRight(target.baseURL, "/") + "/models"
	policy := netguard.OutboundPolicy{
		HasCredentials:     target.apiKey != "",
		AllowCleartextMode: netguard.BindModeLoopback,
	}
	if _, err := netguard.ValidateOutboundURL(modelsURL, policy); err != nil {
		slog.Warn("native gateway discovery blocked unsafe url", "base_url", target.baseURL)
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
	} else if gm.target.apiKeyEnv != "" {
		prof.APIKeyEnv = gm.target.apiKeyEnv
	}
	return prof
}
