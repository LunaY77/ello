package envguard_test

import (
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/pkg/envguard"
)

func TestIsSensitiveKeyAndSanitizeEnv(t *testing.T) {
	t.Parallel()

	for _, k := range []string{
		"ELLO_API_TOKEN",
		"ELLO_ENCRYPTION_KEY",
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"GEMINI_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
		"MASTER_ENCRYPTION_KEY",
		"WEBHOOK_SIGNING_KEY",
		"CUSTOM_TLS_KEY",
		"GITHUB_TOKEN",
		"GH_TOKEN",
		"CUSTOM_PASSWORD",
		"LANGFUSE_SECRET_KEY",
	} {
		if !envguard.IsSensitiveKey(k) {
			t.Errorf("IsSensitiveKey(%q) = false, want true", k)
		}
	}

	for _, k := range []string{"PATH", "HOME", "TERM", "EDITOR", "LANG"} {
		if envguard.IsSensitiveKey(k) {
			t.Errorf("IsSensitiveKey(%q) = true, want false", k)
		}
	}

	base := []string{
		"PATH=/usr/bin",
		"OPENAI_API_KEY=sk-secret",
		"ELLO_API_TOKEN=tok-secret",
		"ELLO_ENCRYPTION_KEY=enc-master-secret",
		"MASTER_ENCRYPTION_KEY=master-enc-val",
		"WEBHOOK_SIGNING_KEY=whsec-signing-val",
		"CUSTOM_TLS_KEY=tls-priv-val",
		"SAFE_VAR=keep",
	}
	out := envguard.SanitizeEnv(base, []string{"EXPLICIT_TOKEN=allow-me", "SAFE_VAR=overridden"})
	got := make(map[string]string, len(out))
	for _, kv := range out {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			got[k] = v
		}
	}
	for _, forbidden := range []string{
		"OPENAI_API_KEY",
		"ELLO_API_TOKEN",
		"ELLO_ENCRYPTION_KEY",
		"MASTER_ENCRYPTION_KEY",
		"WEBHOOK_SIGNING_KEY",
		"CUSTOM_TLS_KEY",
	} {
		if _, leaked := got[forbidden]; leaked {
			t.Fatalf("%s leaked through SanitizeEnv", forbidden)
		}
	}
	if got["PATH"] != "/usr/bin" || got["SAFE_VAR"] != "overridden" || got["EXPLICIT_TOKEN"] != "allow-me" {
		t.Fatalf("unexpected sanitized env: %+v", got)
	}
}

func TestSanitizeEnvWithExtraPassAndSecretGuards(t *testing.T) {
	t.Parallel()

	base := []string{
		"Path=/usr/bin:/bin",
		"ELLO_API_TOKEN=master_secret_value_123456",
		"ELLO_ENCRYPTION_KEY=ello_enc_secret_654321",
		"OPENAI_API_KEY=sk-host-secret-999999",
		"MASTER_ENCRYPTION_KEY=master_enc_secret_111111",
		"WEBHOOK_SIGNING_KEY=webhook_sign_secret_222222",
		"CUSTOM_TLS_KEY=custom_tls_secret_333333",
		"DATABASE_URL=postgres://user:pass@localhost/db",
		"BASE_ALIAS_LEAK=master_secret_value_123456",
		"KEEP_ME=base_val",
	}
	extraEnv := map[string]string{
		"PATH":                "/opt/ello/bin:/usr/bin:/bin",
		"ELLO_CLI_COMMAND":    "/opt/ello/bin/ello",
		"ELLO_RUN_TOKEN":      "ert_scoped_run_token_abc123",
		"ALLOWLISTED_APP_KEY": "explicit_allowlisted_key_xyz",
		"ELLO_API_TOKEN":      "attempted_override_master",
		"ELLO_ENCRYPTION_KEY": "attempted_override_enc",
		"CUSTOM_TLS_KEY":      "attempted_unlisted_tls_key",
		"UNLISTED_TOKEN":      "should_be_stripped",
		"ALIAS_LEAK_VAR":      "sk-host-secret-999999",
		"SAFE_EXTRA":          "extra_val",
	}
	extraPass := map[string]struct{}{
		"ELLO_RUN_TOKEN":      {},
		"ALLOWLISTED_APP_KEY": {}, // non-never-pass *_KEY explicitly allowlisted
		"ELLO_API_TOKEN":      {}, // must still be blocked by neverPassKeys
		"ELLO_ENCRYPTION_KEY": {}, // must still be blocked by neverPassKeys
	}
	defaults := []string{"PAGER=cat", "CI=true", "GITHUB_TOKEN=should_not_pass_default"}

	out := envguard.SanitizeEnvWithExtraPass(base, extraEnv, extraPass, defaults)
	got := make(map[string]string, len(out))
	pathCount := 0
	for _, kv := range out {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			if strings.EqualFold(k, "PATH") {
				pathCount++
			}
			got[k] = v
		}
	}

	if pathCount != 1 || got["PATH"] != "/opt/ello/bin:/usr/bin:/bin" {
		t.Fatalf("PATH = %q (count=%d), want 1 case-folded PATH entry", got["PATH"], pathCount)
	}
	if got["ELLO_CLI_COMMAND"] != "/opt/ello/bin/ello" {
		t.Fatalf("ELLO_CLI_COMMAND = %q, want /opt/ello/bin/ello", got["ELLO_CLI_COMMAND"])
	}
	if got["ELLO_RUN_TOKEN"] != "ert_scoped_run_token_abc123" {
		t.Fatalf("ELLO_RUN_TOKEN = %q, want allowlisted token", got["ELLO_RUN_TOKEN"])
	}
	if got["ALLOWLISTED_APP_KEY"] != "explicit_allowlisted_key_xyz" {
		t.Fatalf("ALLOWLISTED_APP_KEY = %q, want allowlisted key", got["ALLOWLISTED_APP_KEY"])
	}
	if got["PAGER"] != "cat" || got["CI"] != "true" || got["KEEP_ME"] != "base_val" || got["SAFE_EXTRA"] != "extra_val" {
		t.Fatalf("unexpected non-sensitive env values: %+v", got)
	}
	for _, forbidden := range []string{
		"ELLO_API_TOKEN",
		"ELLO_ENCRYPTION_KEY",
		"OPENAI_API_KEY",
		"MASTER_ENCRYPTION_KEY",
		"WEBHOOK_SIGNING_KEY",
		"CUSTOM_TLS_KEY",
		"DATABASE_URL",
		"BASE_ALIAS_LEAK",
		"UNLISTED_TOKEN",
		"ALIAS_LEAK_VAR",
		"GITHUB_TOKEN",
	} {
		if v, leaked := got[forbidden]; leaked {
			t.Fatalf("forbidden env key %s leaked with value %q", forbidden, v)
		}
	}

	secrets := envguard.CollectAllowlistedSensitiveValues(extraEnv, extraPass)
	if len(secrets) != 2 || secrets[0] != "ert_scoped_run_token_abc123" || secrets[1] != "explicit_allowlisted_key_xyz" {
		t.Fatalf("CollectAllowlistedSensitiveValues = %v, want [ert_scoped_run_token_abc123 explicit_allowlisted_key_xyz]", secrets)
	}
}
