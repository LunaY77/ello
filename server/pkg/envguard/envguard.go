package envguard

import (
	"os"
	"runtime"
	"slices"
	"strings"
)

const minBlockedSecretValueLen = 6

// neverPassKeys lists host master credentials that must NEVER be forwarded into
// any child subprocess even if explicitly listed in an extraPass allowlist.
var neverPassKeys = map[string]struct{}{
	"ELLO_API_TOKEN":            {},
	"ELLO_AUTH_TOKEN":           {},
	"ELLO_SERVER_TOKEN":         {},
	"ELLO_TOKEN":                {},
	"ELLO_BRIDGE_TOKEN":         {},
	"ELLO_SECRET":               {},
	"ELLO_SECRET_KEY":           {},
	"ELLO_ENCRYPTION_KEY":       {},
	"ELLO_MASTER_KEY":           {},
	"ELLO_KEYRING_SECRET":       {},
	"ELLO_STREAM_TICKET_SECRET": {},
	"LANGFUSE_PUBLIC_KEY":       {},
	"LANGFUSE_SECRET_KEY":       {},
}

var sensitiveExactKeys = map[string]struct{}{
	"ELLO_API_TOKEN":                 {},
	"ELLO_ENCRYPTION_KEY":            {},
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
	"_ENCRYPT_KEY",
	"_KEY",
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
	if _, protected := neverPassKeys[upper]; protected {
		return true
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
	return strings.HasPrefix(upper, "ELLO_") && strings.HasSuffix(upper, "_APP_ID")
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

// IsNeverPassKey reports whether key names a host master credential that must
// never be forwarded into child subprocesses even when explicitly listed in an
// extraPass allowlist.
func IsNeverPassKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	_, protected := neverPassKeys[upper]
	return protected
}

// SanitizeEnvWithExtraPass builds a non-nil subprocess environment slice by:
//  1. Stripping all sensitive and never-pass keys from base (defaulting to
//     os.Environ() when base is nil) and fingerprinting stripped secret values
//     to block value-alias smuggling.
//  2. Applying any static non-sensitive default slices (such as non-interactive
//     shell flags) in order.
//  3. Merging extraEnv in deterministic key order, permitting sensitive keys
//     only when explicitly allowlisted in extraPass and unconditionally
//     blocking never-pass master keys and host secret value aliases.
func SanitizeEnvWithExtraPass(
	base []string,
	extraEnv map[string]string,
	extraPass map[string]struct{},
	defaults ...[]string,
) []string {
	if base == nil {
		base = os.Environ()
	}
	passSet := normalizePassSet(extraPass)
	blockedValues := make(map[string]struct{})
	out := make([]string, 0, len(base)+len(extraEnv)+8)
	indexByKey := make(map[string]int, len(base)+len(extraEnv)+8)

	setEntry := func(key, entry string) {
		norm := strings.ToUpper(key)
		if idx, exists := indexByKey[norm]; exists {
			out[idx] = entry
			return
		}
		indexByKey[norm] = len(out)
		out = append(out, entry)
	}

	type baseEntry struct {
		key   string
		val   string
		entry string
	}
	keptBase := make([]baseEntry, 0, len(base))
	for _, entry := range base {
		key, val, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		if IsNeverPassKey(key) {
			if len(val) >= minBlockedSecretValueLen {
				blockedValues[val] = struct{}{}
			}
			continue
		}
		if IsSensitiveKey(key) {
			if _, allowed := passSet[strings.ToUpper(strings.TrimSpace(key))]; !allowed {
				if len(val) >= minBlockedSecretValueLen {
					blockedValues[val] = struct{}{}
				}
				continue
			}
		}
		keptBase = append(keptBase, baseEntry{key: key, val: val, entry: entry})
	}
	for _, be := range keptBase {
		if len(be.val) >= minBlockedSecretValueLen {
			if _, leaked := blockedValues[be.val]; leaked {
				continue
			}
		}
		setEntry(be.key, be.entry)
	}

	for _, group := range defaults {
		for _, entry := range group {
			key, _, ok := strings.Cut(entry, "=")
			if !ok || key == "" || IsNeverPassKey(key) || IsSensitiveKey(key) {
				continue
			}
			setEntry(key, entry)
		}
	}

	if len(extraEnv) > 0 {
		keys := make([]string, 0, len(extraEnv))
		for k := range extraEnv {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if k == "" || strings.ContainsAny(k, "=\x00") {
				continue
			}
			v := extraEnv[k]
			if IsNeverPassKey(k) {
				continue
			}
			if IsSensitiveKey(k) {
				if _, allowed := passSet[strings.ToUpper(strings.TrimSpace(k))]; !allowed {
					continue
				}
			}
			if len(v) >= minBlockedSecretValueLen {
				if _, leaked := blockedValues[v]; leaked {
					continue
				}
			}
			setEntry(k, k+"="+v)
		}
	}
	return out
}

// CollectAllowlistedSensitiveValues returns the non-empty values in extraEnv
// whose keys match IsSensitiveKey (excluding never-pass master keys) and are
// explicitly allowlisted in extraPass. Callers can pass these values to a
// SecretRedactor so sensitive per-run credentials injected into subprocesses
// are scrubbed if echoed back on stdout or stderr.
func CollectAllowlistedSensitiveValues(extraEnv map[string]string, extraPass map[string]struct{}) []string {
	if len(extraEnv) == 0 || len(extraPass) == 0 {
		return nil
	}
	passSet := normalizePassSet(extraPass)
	seen := make(map[string]struct{}, len(passSet))
	out := make([]string, 0, len(passSet))
	for k, v := range extraEnv {
		if v == "" || IsNeverPassKey(k) || !IsSensitiveKey(k) {
			continue
		}
		if _, allowed := passSet[strings.ToUpper(strings.TrimSpace(k))]; !allowed {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

func normalizePassSet(extraPass map[string]struct{}) map[string]struct{} {
	if len(extraPass) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(extraPass))
	for k := range extraPass {
		if upper := strings.ToUpper(strings.TrimSpace(k)); upper != "" {
			out[upper] = struct{}{}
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
