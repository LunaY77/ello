package git

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildSafeSubprocessEnvStripsSensitiveKeys(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-openai-secret")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("GEMINI_API_KEY", "gemini-secret")
	t.Setenv("GITHUB_TOKEN", "ghp_secret")
	t.Setenv("GH_TOKEN", "gho_secret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
	t.Setenv("ELLO_API_TOKEN", "ello-secret")
	t.Setenv("CUSTOM_ENCRYPT_KEY", "enc-secret")
	t.Setenv("SAFE_PUBLIC_FLAG", "keep-me")

	env := BuildSafeSubprocessEnv(map[string]string{"GH_HOST": "ghe.example.com"})
	joined := "\n" + strings.Join(env, "\n") + "\n"

	for _, forbidden := range []string{
		"\nOPENAI_API_KEY=",
		"\nANTHROPIC_API_KEY=",
		"\nGEMINI_API_KEY=",
		"\nGITHUB_TOKEN=",
		"\nGH_TOKEN=",
		"\nAWS_SECRET_ACCESS_KEY=",
		"\nELLO_API_TOKEN=",
		"\nCUSTOM_ENCRYPT_KEY=",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("BuildSafeSubprocessEnv leaked sensitive key %q", strings.TrimSpace(forbidden))
		}
	}
	if !strings.Contains(joined, "\nSAFE_PUBLIC_FLAG=keep-me\n") {
		t.Fatalf("expected non-sensitive env var SAFE_PUBLIC_FLAG to be preserved")
	}
	if !strings.Contains(joined, "\nGH_HOST=ghe.example.com\n") {
		t.Fatalf("expected explicit extra env var GH_HOST to be injected")
	}
}

func TestRunGitForcesCanonicalDiffPrefixes(t *testing.T) {
	var capturedArgv []string
	runner := NewRunner(func(
		_ context.Context, argv []string, _ string, _ map[string]string, _ []byte, _ time.Duration,
	) (CommandResult, error) {
		capturedArgv = append([]string(nil), argv...)
		return CommandResult{ReturnCode: 0}, nil
	})

	if _, err := runner.RunGit(context.Background(), t.TempDir(), []string{"diff"}, nil, 5*time.Second, true); err != nil {
		t.Fatalf("RunGit failed: %v", err)
	}
	if !slices.Contains(capturedArgv, "core.quotepath=false") {
		t.Fatalf("RunGit missing core.quotepath=false: %v", capturedArgv)
	}
	if !slices.Contains(capturedArgv, "diff.noprefix=false") {
		t.Fatalf("RunGit missing diff.noprefix=false: %v", capturedArgv)
	}
	if !slices.Contains(capturedArgv, "diff.mnemonicPrefix=false") {
		t.Fatalf("RunGit missing diff.mnemonicPrefix=false: %v", capturedArgv)
	}
}

func TestParseUnifiedDiffHunksViaGoGitDiff(t *testing.T) {
	rawDiff := strings.Join([]string{
		"diff --git a/hello.go b/hello.go",
		"index 1111111..2222222 100644",
		"--- a/hello.go",
		"+++ b/hello.go",
		"@@ -1,3 +1,4 @@ package main",
		" package main",
		" ",
		"-func old() {}",
		"+func updated() {}",
		"+func extra() {}",
		"",
	}, "\n")

	parsed := ParseUnifiedDiffHunks(rawDiff)
	fh, ok := parsed["hello.go"]
	if !ok {
		t.Fatalf("expected hello.go in parsed map, got keys=%v", parsed)
	}
	if fh.Truncated || len(fh.Hunks) != 1 {
		t.Fatalf("unexpected parsed file hunks: %+v", fh)
	}
	h := fh.Hunks[0]
	if h.Header != "@@ -1,3 +1,4 @@ package main" {
		t.Fatalf("hunk Header = %q, want %q", h.Header, "@@ -1,3 +1,4 @@ package main")
	}
	if h.OldStart != 1 || h.OldCount != 3 || h.NewStart != 1 || h.NewCount != 4 {
		t.Fatalf("unexpected hunk range: %+v", h)
	}
	if len(h.Lines) != 5 {
		t.Fatalf("expected 5 diff lines, got %d: %+v", len(h.Lines), h.Lines)
	}

	// Verify a fragment without a trailing section comment renders cleanly too.
	noCommentDiff := strings.Join([]string{
		"diff --git a/plain.txt b/plain.txt",
		"--- a/plain.txt",
		"+++ b/plain.txt",
		"@@ -1,1 +1,1 @@",
		"-before",
		"+after",
		"",
	}, "\n")
	plainParsed := ParseUnifiedDiffHunks(noCommentDiff)
	pfh, ok := plainParsed["plain.txt"]
	if !ok || len(pfh.Hunks) != 1 || pfh.Hunks[0].Header != "@@ -1,1 +1,1 @@" {
		t.Fatalf("unexpected plain hunk header: %+v", pfh)
	}
}
