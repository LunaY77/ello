//go:build !windows

package terminal

import (
	"strings"
	"testing"
)

func TestCredentialFilterUsesEnvguard(t *testing.T) {
	cf := NewCredentialFilter(CredentialFilterConfig{})
	base := []string{
		"PATH=/usr/bin",
		"OPENAI_API_KEY=sk-openai",
		"ANTHROPIC_API_KEY=sk-ant",
		"GEMINI_API_KEY=gem-key",
		"GITHUB_TOKEN=ghp_1234",
		"GH_TOKEN=gho_5678",
		"AWS_SECRET_ACCESS_KEY=aws-secret",
		"CUSTOM_ENCRYPT_KEY=enc-key",
		"SAFE_APP_ENV=development",
	}
	out := cf.SanitizeEnv(base, nil, "/tmp", "xterm-256color")
	joined := "\n" + strings.Join(out, "\n") + "\n"
	for _, blocked := range []string{
		"OPENAI_API_KEY=",
		"ANTHROPIC_API_KEY=",
		"GEMINI_API_KEY=",
		"GITHUB_TOKEN=",
		"GH_TOKEN=",
		"AWS_SECRET_ACCESS_KEY=",
		"CUSTOM_ENCRYPT_KEY=",
	} {
		if strings.Contains(joined, "\n"+blocked) {
			t.Fatalf("CredentialFilter leaked %q", blocked)
		}
	}
	if !strings.Contains(joined, "\nSAFE_APP_ENV=development\n") {
		t.Fatal("CredentialFilter unexpectedly stripped SAFE_APP_ENV")
	}
}

func TestParseUnixPSOutputSpacesAndBackgroundExclusion(t *testing.T) {
	// Shell PID 100 (pgid=100, tpgid=100) spawns a background job (pid=200,
	// pgid=200, tpgid=100) whose path contains spaces on macOS.
	bgOnly := strings.Join([]string{
		"100   1 100 100 /bin/zsh -l",
		"200 100 200 100 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome --headless",
	}, "\n")
	entries := parseUnixPSOutput(bgOnly)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %+v", len(entries), entries)
	}
	if entries[1].name != "Google" || !strings.Contains(entries[1].cmdline, "Google Chrome --headless") {
		t.Fatalf("unexpected space-path parsing: %+v", entries[1])
	}
	metaBG := buildUnixProcessMetadata(100, entries)
	if metaBG.ActiveProcessCount != 1 {
		t.Fatalf("ActiveProcessCount = %d, want 1", metaBG.ActiveProcessCount)
	}
	if metaBG.HasActiveForegroundProcess {
		t.Fatalf("background job (pgid=200 != tpgid=100) must NOT report HasActiveForegroundProcess=true: %+v", metaBG)
	}

	// Now add an actual foreground child (pid=300, pgid=300, tpgid=300).
	withFG := bgOnly + "\n300 100 300 300 /usr/local/bin/go test ./..."
	metaFG := buildUnixProcessMetadata(100, parseUnixPSOutput(withFG))
	if !metaFG.HasActiveForegroundProcess || metaFG.ForegroundProcess == nil {
		t.Fatalf("expected active foreground process, got %+v", metaFG)
	}
	if metaFG.ForegroundProcess.PID != 300 || metaFG.ForegroundProcess.Name != "go" {
		t.Fatalf("unexpected foreground process: %+v", metaFG.ForegroundProcess)
	}
	if metaFG.ActiveProcessCount != 2 {
		t.Fatalf("ActiveProcessCount = %d, want 2", metaFG.ActiveProcessCount)
	}
}
