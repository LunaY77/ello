package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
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

func TestValidateAndNormalizePatchCRLFAndPreamble(t *testing.T) {
	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "app.go"), []byte("package main\r\n\r\nfunc main() {}\r\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}

	t.Run("accepts all-CRLF git diff and preserves CRLF body bytes", func(t *testing.T) {
		crlfPatch := strings.Join([]string{
			"diff --git a/app.go b/app.go",
			"index 1111111..2222222 100644",
			"--- a/app.go",
			"+++ b/app.go",
			"@@ -1,3 +1,3 @@",
			" package main",
			" ",
			"-func main() {}",
			"+func main() { println(\"hi\") }",
			"",
		}, "\r\n")

		got, err := ValidateAndNormalizePatch(repoDir, crlfPatch)
		if err != nil {
			t.Fatalf("ValidateAndNormalizePatch(CRLF) failed: %v", err)
		}
		if !bytes.Contains(got, []byte("-func main() {}\r\n+func main() { println(\"hi\") }\r\n")) {
			t.Fatalf("expected returned patch bytes to preserve CRLF body, got %q", string(got))
		}
	})

	t.Run("accepts LF headers with CRLF hunk body (real Windows git diff output)", func(t *testing.T) {
		mixedPatch := "diff --git a/app.go b/app.go\n" +
			"--- a/app.go\n" +
			"+++ b/app.go\n" +
			"@@ -1,3 +1,3 @@\n" +
			" package main\r\n" +
			" \r\n" +
			"-func main() {}\r\n" +
			"+func main() { println(\"win\") }\r\n"

		got, err := ValidateAndNormalizePatch(repoDir, mixedPatch)
		if err != nil {
			t.Fatalf("ValidateAndNormalizePatch(LF headers + CRLF body) failed: %v", err)
		}
		if !bytes.HasSuffix(got, []byte("\n")) {
			t.Fatalf("expected trailing newline on normalized patch")
		}
	})

	t.Run("accepts traditional CRLF unified diff without diff --git header", func(t *testing.T) {
		tradCRLF := strings.Join([]string{
			"--- a/app.go",
			"+++ b/app.go",
			"@@ -1,3 +1,3 @@",
			" package main",
			" ",
			"-func main() {}",
			"+func main() { println(\"trad\") }",
			"",
		}, "\r\n")

		if _, err := ValidateAndNormalizePatch(repoDir, tradCRLF); err != nil {
			t.Fatalf("ValidateAndNormalizePatch(traditional CRLF) failed: %v", err)
		}
	})

	t.Run("accepts leading CRLF blank lines before diff header", func(t *testing.T) {
		leadingBlank := "\r\n\r\n" + strings.Join([]string{
			"diff --git a/app.go b/app.go",
			"--- a/app.go",
			"+++ b/app.go",
			"@@ -1,1 +1,1 @@",
			"-old",
			"+new",
			"",
		}, "\r\n")

		if _, err := ValidateAndNormalizePatch(repoDir, leadingBlank); err != nil {
			t.Fatalf("ValidateAndNormalizePatch(leading CRLF blank lines) failed: %v", err)
		}
	})

	t.Run("rejects unexpected preamble before CRLF diff headers (including stderr warnings)", func(t *testing.T) {
		cases := []struct {
			name  string
			patch string
		}{
			{
				name: "git autocrlf stderr warning prepended",
				patch: "warning: in the working copy of 'app.go', LF will be replaced by CRLF the next time Git touches it\r\n" +
					"diff --git a/app.go b/app.go\r\n" +
					"--- a/app.go\r\n" +
					"+++ b/app.go\r\n" +
					"@@ -1,1 +1,1 @@\r\n" +
					"-old\r\n" +
					"+new\r\n",
			},
			{
				name: "arbitrary junk preamble",
				patch: "unexpected junk line\r\n" +
					"diff --git a/app.go b/app.go\r\n" +
					"--- a/app.go\r\n" +
					"+++ b/app.go\r\n" +
					"@@ -1,1 +1,1 @@\r\n" +
					"-old\r\n" +
					"+new\r\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ValidateAndNormalizePatch(repoDir, tc.patch)
				if !errors.Is(err, errno.InvalidRequest) {
					t.Fatalf("expected errno.InvalidRequest for preamble, got %v", err)
				}
				if !strings.Contains(err.Error(), "unexpected preamble before diff headers") {
					t.Fatalf("unexpected error message: %v", err)
				}
			})
		}
	})

	t.Run("rejects bare CR injection in diff header", func(t *testing.T) {
		bareCR := "diff --git a/app.go b/app.go\r--- a/app.go\n+++ b/app.go\n@@ -1,1 +1,1 @@\n-old\n+new\n"
		if _, err := ValidateAndNormalizePatch(repoDir, bareCR); !errors.Is(err, errno.WorkspacePathForbidden) {
			t.Fatalf("expected errno.WorkspacePathForbidden for bare CR in header, got %v", err)
		}
	})
}

func TestRunnerSeparatesAutocrlfStderrFromDiffStdout(t *testing.T) {
	ctx := context.Background()
	runner := NewRunner(nil)
	repoDir := t.TempDir()

	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "core.autocrlf", "true"},
		{"config", "user.name", "Test Dev"},
		{"config", "user.email", "dev@example.com"},
	} {
		if _, err := runner.RunGit(ctx, repoDir, args, nil, DefaultShortGitTimeout, true); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	appPath := filepath.Join(repoDir, "app.go")
	if err := os.WriteFile(appPath, []byte("package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n"), 0o644); err != nil {
		t.Fatalf("write initial app.go: %v", err)
	}
	if _, err := runner.RunGit(ctx, repoDir, []string{"add", "-A"}, nil, DefaultShortGitTimeout, true); err != nil {
		t.Fatalf("git add: %v", err)
	}
	if _, err := runner.RunGit(ctx, repoDir, []string{"commit", "-m", "chore: init"}, nil, DefaultShortGitTimeout, true); err != nil {
		t.Fatalf("git commit: %v", err)
	}

	// Overwrite with LF under core.autocrlf=true so Git emits an autocrlf advisory on stderr.
	if err := os.WriteFile(appPath, []byte("package main\n\nfunc main() {\n\tprintln(\"changed\")\n}\n"), 0o644); err != nil {
		t.Fatalf("modify app.go: %v", err)
	}

	diffRes, err := runner.RunGit(ctx, repoDir, []string{"diff", "--unified=3", "--", "app.go"}, nil, DefaultShortGitTimeout, true)
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	patchBytes, err := ValidateAndNormalizePatch(repoDir, diffRes.StdoutText())
	if err != nil {
		t.Fatalf("ValidateAndNormalizePatch(core.autocrlf=true diff stdout) failed: %v\nstdout:\n%s\nstderr:\n%s",
			err, diffRes.StdoutText(), diffRes.StderrText())
	}
	if _, err := runner.RunGit(ctx, repoDir, []string{"apply", "-p1", "--check", "--cached", "--"}, patchBytes, DefaultShortGitTimeout, true); err != nil {
		t.Fatalf("git apply --check --cached failed: %v", err)
	}
}
