package claude

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

// claudeAuthEnvFingerprint captures ONLY non-secret boolean presence/toggle
// indicators of Claude auth environment variables so IsProbeCacheStale detects
// runtime env changes without ever retaining credential values.
type claudeAuthEnvFingerprint struct {
	hasAnthropicAPIKey  bool
	hasAnthropicAuthTok bool
	useBedrock          bool
	useVertex           bool
	useFoundry          bool
}

func (a *Adapter) captureAuthEnvFingerprint() claudeAuthEnvFingerprint {
	return claudeAuthEnvFingerprint{
		hasAnthropicAPIKey:  strings.TrimSpace(a.getenv("ANTHROPIC_API_KEY")) != "",
		hasAnthropicAuthTok: strings.TrimSpace(a.getenv("ANTHROPIC_AUTH_TOKEN")) != "",
		useBedrock:          isEnvTruthyBool(a.getenv("CLAUDE_CODE_USE_BEDROCK")),
		useVertex:           isEnvTruthyBool(a.getenv("CLAUDE_CODE_USE_VERTEX")),
		useFoundry:          isEnvTruthyBool(a.getenv("CLAUDE_CODE_USE_FOUNDRY")),
	}
}

func isEnvTruthyBool(raw string) bool {
	b, ok := core.ParseLooseBool(raw)
	return ok && b
}

// detectAuthMode classifies how the installed Claude CLI authenticates using
// strict presence-only checks over environment variables and local settings
// files without retaining, logging, or exposing any credential values.
//
// Precedence:
//  1. Cloud enterprise toggles (Bedrock / Vertex / Foundry) -> enterprise_adc
//  2. Explicit API key / auth token / apiKeyHelper          -> api_key
//  3. Default for an installed CLI binary                   -> personal_subscription
func (a *Adapter) detectAuthMode() core.AuthMode {
	envFP := a.captureAuthEnvFingerprint()
	if envFP.useBedrock || envFP.useVertex || envFP.useFoundry {
		return core.AuthModeEnterpriseADC
	}
	if envFP.hasAnthropicAPIKey || envFP.hasAnthropicAuthTok {
		return core.AuthModeAPIKey
	}

	configDir := a.resolveConfigDir()
	if configDir != "" {
		for _, name := range []string{"settings.local.json", "settings.json"} {
			if mode, found := detectClaudeSettingsAuthMode(filepath.Join(configDir, name)); found {
				return mode
			}
		}
	}
	return core.AuthModePersonalSubscription
}

// claudeAuthPresenceDoc decodes ONLY auth-mode indicators so detectClaudeSettingsAuthMode
// can inspect boolean presence immediately and discard the transient bytes.
type claudeAuthPresenceDoc struct {
	APIKeyHelper json.RawMessage `json:"apiKeyHelper"`
	Env          struct {
		AnthropicAPIKey  json.RawMessage `json:"ANTHROPIC_API_KEY"`
		AnthropicAuthTok json.RawMessage `json:"ANTHROPIC_AUTH_TOKEN"`
		UseBedrock       json.RawMessage `json:"CLAUDE_CODE_USE_BEDROCK"`
		UseVertex        json.RawMessage `json:"CLAUDE_CODE_USE_VERTEX"`
		UseFoundry       json.RawMessage `json:"CLAUDE_CODE_USE_FOUNDRY"`
	} `json:"env"`
}

func detectClaudeSettingsAuthMode(path string) (core.AuthMode, bool) {
	raw, ok := core.ReadRegularFileLimited(path, core.MaxLocalConfigFileBytes)
	if !ok {
		return "", false
	}
	var doc claudeAuthPresenceDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", false
	}
	for _, flag := range []json.RawMessage{doc.Env.UseBedrock, doc.Env.UseVertex, doc.Env.UseFoundry} {
		if isJSONTruthyFlag(flag) {
			return core.AuthModeEnterpriseADC, true
		}
	}
	if hasNonEmptyJSONString(doc.APIKeyHelper) ||
		hasNonEmptyJSONString(doc.Env.AnthropicAPIKey) ||
		hasNonEmptyJSONString(doc.Env.AnthropicAuthTok) {
		return core.AuthModeAPIKey, true
	}
	return "", false
}

func isJSONTruthyFlag(raw json.RawMessage) bool {
	if b, ok := core.ParseStrictJSONBool(raw); ok {
		return b
	}
	if s, ok := core.ExtractStrictJSONString(raw); ok {
		if b, valid := core.ParseLooseBool(s); valid {
			return b
		}
	}
	return false
}

func hasNonEmptyJSONString(raw json.RawMessage) bool {
	s, ok := core.ExtractStrictJSONString(raw)
	return ok && strings.TrimSpace(s) != ""
}
