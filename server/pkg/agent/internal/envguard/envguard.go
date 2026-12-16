// Package envguard scrubs sensitive host credentials from subprocess
// environments while preserving explicit caller-supplied overrides.
package envguard

import (
	"os"
	"runtime"
	"strings"
)

var sensitiveExactKeys = map[string]struct{}{
	"ELLO_API_TOKEN":                 {},
	"ELLO_MASTER_KEY":                {},
	"GOOGLE_API_KEY":                 {},
	"GOOGLE_APPLICATION_CREDENTIALS": {},
	"GITHUB_TOKEN":                   {},
	"GH_TOKEN":                       {},
	"NPM_TOKEN":                      {},
	"PYPI_TOKEN":                     {},
	"HF_TOKEN":                       {},
	"DOCKER_PASSWORD":                {},
	"DATABASE_URL":                   {},
	"REDIS_URL":                      {},
	"JWT_SECRET":                     {},
	"COOKIE_SECRET":                  {},
	"SESSION_SECRET":                 {},
	"PRIVATE_KEY":                    {},
	"SSH_PRIVATE_KEY":                {},
}

var sensitivePrefixes = []string{
	"ELLO_SECRET",
	"ELLO_TOKEN",
	"ELLO_KEY",
	"OPENAI_",
	"ANTHROPIC_",
	"GEMINI_",
	"AWS_",
	"AZURE_",
	"GCP_",
	"DEEPSEEK_",
	"KIMI_",
	"MOONSHOT_",
	"ZAI_",
	"ZHIPU_",
	"OPENROUTER_",
	"XAI_",
	"COHERE_",
	"MISTRAL_",
	"GROQ_",
	"PERPLEXITY_",
	"TAVILY_",
	"BRAVE_",
	"SERPER_",
	"LANGFUSE_",
	"SLACK_",
	"LINEAR_",
	"STRIPE_",
	"TWILIO_",
	"SENDGRID_",
}

var sensitiveSuffixes = []string{
	"_API_KEY",
	"_SECRET_KEY",
	"_ACCESS_KEY",
	"_TOKEN",
	"_SECRET",
	"_PASSWORD",
	"_PASSWD",
	"_PRIVATE_KEY",
	"_CREDENTIAL",
	"_CREDENTIALS",
	"_AUTH",
}

// IsSensitiveKey reports whether an environment variable name holds host
// credentials or provider/cloud secrets that must not leak into child processes.
func IsSensitiveKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	if _, exact := sensitiveExactKeys[upper]; exact {
		return true
	}
	for _, pref := range sensitivePrefixes {
		if strings.HasPrefix(upper, pref) {
			return true
		}
	}
	for _, suf := range sensitiveSuffixes {
		if strings.HasSuffix(upper, suf) {
			return true
		}
	}
	return false
}

// SanitizeEnv builds a non-nil subprocess environment slice by stripping all
// sensitive keys from base (defaulting to os.Environ() when base is nil) and
// applying each override slice in order. Explicit override entries are always
// retained even if their key matches a sensitive pattern.
func SanitizeEnv(base []string, overrides ...[]string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+8)
	indexByKey := make(map[string]int, len(base)+8)

	for _, entry := range base {
		key, ok := splitEnvKey(entry)
		if !ok || IsSensitiveKey(key) {
			continue
		}
		norm := normalizeEnvKey(key)
		if idx, exists := indexByKey[norm]; exists {
			out[idx] = entry
			continue
		}
		indexByKey[norm] = len(out)
		out = append(out, entry)
	}

	for _, group := range overrides {
		for _, entry := range group {
			key, ok := splitEnvKey(entry)
			if !ok {
				continue
			}
			norm := normalizeEnvKey(key)
			if idx, exists := indexByKey[norm]; exists {
				out[idx] = entry
				continue
			}
			indexByKey[norm] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func splitEnvKey(entry string) (string, bool) {
	idx := strings.IndexByte(entry, '=')
	if idx <= 0 {
		return "", false
	}
	return entry[:idx], true
}

func normalizeEnvKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}
