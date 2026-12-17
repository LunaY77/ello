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
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"GEMINI_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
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
	if _, leaked := got["OPENAI_API_KEY"]; leaked {
		t.Fatal("OPENAI_API_KEY leaked")
	}
	if _, leaked := got["ELLO_API_TOKEN"]; leaked {
		t.Fatal("ELLO_API_TOKEN leaked")
	}
	if got["PATH"] != "/usr/bin" || got["SAFE_VAR"] != "overridden" || got["EXPLICIT_TOKEN"] != "allow-me" {
		t.Fatalf("unexpected sanitized env: %+v", got)
	}
}
