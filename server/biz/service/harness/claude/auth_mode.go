package claude

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

// detectAuthMode classifies how the installed Claude CLI authenticates using
// strict presence-only checks over environment variables and local settings
// files without retaining, logging, or exposing any credential values.
//
// Precedence:
//  1. Cloud enterprise toggles (Bedrock / Vertex / Foundry) -> enterprise_adc
//  2. Explicit API key / auth token / apiKeyHelper          -> api_key
//  3. Default for an installed CLI binary                   -> personal_subscription
func (a *Adapter) detectAuthMode() core.AuthMode {
	if a.hasEnterpriseCloudEnv() {
		return core.AuthModeEnterpriseADC
	}
	if strings.TrimSpace(a.getenv("ANTHROPIC_API_KEY")) != "" ||
		strings.TrimSpace(a.getenv("ANTHROPIC_AUTH_TOKEN")) != "" {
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

func (a *Adapter) hasEnterpriseCloudEnv() bool {
	for _, key := range []string{
		"CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX",
		"CLAUDE_CODE_USE_FOUNDRY",
	} {
		if b, ok := core.ParseLooseBool(a.getenv(key)); ok && b {
			return true
		}
	}
	return false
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
