package commands

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestItemsComment16000RuneValidationWithBodyAndBodyFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	tooLong := strings.Repeat("汉", 16001)

	_, errOut, err := runCLI([]string{"items", "comment", "witem_1", "--body", tooLong}, nil)
	if err == nil {
		t.Fatal("expected VALIDATION_ERROR for 16001-rune --body")
	}
	if !strings.Contains(errOut, "16000") || !strings.Contains(errOut, "16001") {
		t.Fatalf("expected untruncated 16000 and 16001 counts in error output:\n%s", errOut)
	}

	bodyFile := filepath.Join(t.TempDir(), "long_comment.txt")
	if wErr := os.WriteFile(bodyFile, []byte(tooLong), 0o600); wErr != nil {
		t.Fatalf("write body file: %v", wErr)
	}
	_, fileErrOut, err := runCLI([]string{"items", "comment", "witem_1", "--body-file", bodyFile}, nil)
	if err == nil {
		t.Fatal("expected VALIDATION_ERROR for 16001-rune --body-file")
	}
	if !strings.Contains(fileErrOut, "16000") || !strings.Contains(fileErrOut, "16001") {
		t.Fatalf("expected untruncated 16000 and 16001 counts for --body-file:\n%s", fileErrOut)
	}
}

func TestWorktreeCreateAndReleaseHelpTextSemantics(t *testing.T) {
	createHelp, _, err := runCLI([]string{"worktree", "create", "--help"}, nil)
	if err != nil {
		t.Fatalf("worktree create --help: %v", err)
	}
	if !strings.Contains(createHelp, "--project") {
		t.Fatalf("worktree create --help missing --project:\n%s", createHelp)
	}

	releaseHelp, _, err := runCLI([]string{"worktree", "release", "--help"}, nil)
	if err != nil {
		t.Fatalf("worktree release --help: %v", err)
	}
	lowerRelease := strings.ToLower(releaseHelp)
	for _, want := range []string{"without --delete", "with --delete", "preserve", "directory"} {
		if !strings.Contains(lowerRelease, want) {
			t.Fatalf("worktree release --help missing %q:\n%s", want, releaseHelp)
		}
	}
}

func TestMemoryWriteInvalidTopicSurfacesServerUsageHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{
			"ok": false,
			"error_code": "MEMORY_INVALID",
			"message": "Invalid memory topic name \"bad topic\". Allowed format: 1-64 lowercase ASCII characters matching [a-z0-9_-] (no .md suffix).",
			"details": {
				"topic": "bad_topic_hint",
				"usage_hint": "Use a lowercase ASCII topic slug matching [a-z0-9_-] (1-64 chars, no spaces, no .md suffix, e.g. 'project_notes')."
			}
		}`))
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	_, errOut, err := runCLI([]string{"memory", "write", "--topic", "BadTopic.md", "--content", "# Title"}, nil)
	if err == nil {
		t.Fatal("expected MEMORY_INVALID error")
	}
	env := decodeErrorEnvelope(t, errOut)
	if env.Error.Code != "MEMORY_INVALID" || !strings.Contains(env.Error.Hint, "[a-z0-9_-]") || !strings.Contains(env.Error.Hint, ".md") {
		t.Fatalf("expected server usage_hint surfaced for invalid memory topic, got %+v", env)
	}
}
