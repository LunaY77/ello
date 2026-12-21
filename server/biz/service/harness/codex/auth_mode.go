package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
)

// detectAuthMode classifies how the installed Codex CLI authenticates using
// strict presence-only checks over environment variables and `$CODEX_HOME/auth.json`
// without retaining, logging, or exposing any secret material.
//
// Precedence:
//  1. Explicit OPENAI_API_KEY or CODEX_API_KEY env var -> api_key
//  2. `$CODEX_HOME/auth.json` auth_mode / key presence -> api_key or personal_subscription
//  3. Default for an installed CLI binary              -> personal_subscription
func (a *Adapter) detectAuthMode() core.AuthMode {
	if strings.TrimSpace(a.getenv("OPENAI_API_KEY")) != "" ||
		strings.TrimSpace(a.getenv("CODEX_API_KEY")) != "" {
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
	if modeStr, has := core.ExtractStrictJSONString(doc.AuthMode); has {
		switch strings.ToLower(strings.TrimSpace(modeStr)) {
		case "apikey", "api_key":
			return core.AuthModeAPIKey, true
		case "chatgpt", "oauth", "personal_subscription":
			return core.AuthModePersonalSubscription, true
		}
	}
	if keyStr, has := core.ExtractStrictJSONString(doc.OpenAIAPIKey); has && strings.TrimSpace(keyStr) != "" {
		if !hasNonEmptyJSONObject(doc.Tokens) {
			return core.AuthModeAPIKey, true
		}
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
