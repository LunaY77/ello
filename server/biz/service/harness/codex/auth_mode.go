package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

// codexAuthEnvFingerprint captures ONLY non-secret boolean presence indicators
// of Codex auth environment variables so IsProbeCacheStale detects runtime env
// changes without ever retaining credential values.
type codexAuthEnvFingerprint struct {
	hasOpenAIAPIKey bool
	hasCodexAPIKey  bool
}

func (a *Adapter) captureAuthEnvFingerprint() codexAuthEnvFingerprint {
	return codexAuthEnvFingerprint{
		hasOpenAIAPIKey: strings.TrimSpace(a.getenv("OPENAI_API_KEY")) != "",
		hasCodexAPIKey:  strings.TrimSpace(a.getenv("CODEX_API_KEY")) != "",
	}
}

// detectAuthMode classifies how the installed Codex CLI authenticates using
// strict presence-only checks over environment variables and `$CODEX_HOME/auth.json`
// without retaining, logging, or exposing any secret material.
//
// Precedence:
//  1. Explicit OPENAI_API_KEY or CODEX_API_KEY env var -> api_key
//  2. `$CODEX_HOME/auth.json` auth_mode / key presence -> api_key or personal_subscription
//     (fail-closed: auth_mode="apikey" requires a non-empty non-whitespace OPENAI_API_KEY)
//  3. Default for an installed CLI binary              -> personal_subscription
func (a *Adapter) detectAuthMode() core.AuthMode {
	envFP := a.captureAuthEnvFingerprint()
	if envFP.hasOpenAIAPIKey || envFP.hasCodexAPIKey {
		return core.AuthModeAPIKey
	}
	if dir := a.resolveConfigDir(); dir != "" {
		if mode, found := detectCodexAuthJSONMode(filepath.Join(dir, "auth.json")); found {
			return mode
		}
	}
	return core.AuthModePersonalSubscription
}

type codexAuthPresenceDoc struct {
	AuthMode     json.RawMessage `json:"auth_mode"`
	OpenAIAPIKey json.RawMessage `json:"OPENAI_API_KEY"`
	Tokens       json.RawMessage `json:"tokens"`
}

func detectCodexAuthJSONMode(path string) (core.AuthMode, bool) {
	raw, ok := core.ReadRegularFileLimited(path, core.MaxLocalConfigFileBytes)
	if !ok {
		return "", false
	}
	var doc codexAuthPresenceDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", false
	}
	hasAPIKey := false
	if keyStr, has := core.ExtractStrictJSONString(doc.OpenAIAPIKey); has && strings.TrimSpace(keyStr) != "" {
		hasAPIKey = true
	}
	if modeStr, has := core.ExtractStrictJSONString(doc.AuthMode); has {
		switch strings.ToLower(strings.TrimSpace(modeStr)) {
		case "apikey", "api_key":
			if hasAPIKey {
				return core.AuthModeAPIKey, true
			}
			// Fail closed: auth_mode declares apikey without a non-empty key.
			return core.AuthModePersonalSubscription, true
		case "chatgpt", "oauth", "personal_subscription":
			return core.AuthModePersonalSubscription, true
		}
	}
	if hasAPIKey && !hasNonEmptyJSONObject(doc.Tokens) {
		return core.AuthModeAPIKey, true
	}
	return "", false
}

func hasNonEmptyJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return false
	}
	return len(obj) > 0
}
