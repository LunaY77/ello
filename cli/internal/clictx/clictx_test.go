package clictx

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

func TestCheckValidationRules(t *testing.T) {
	if err := Check(
		Required("--title", "Valid Title"),
		ResourceID("item_id", "witem_01"),
		OptionalResourceID("--parent", ""),
		OptionalResourceID("--session", "sess_01"),
		NoControl("--cursor", "cur_1"),
		TextInput("--body", "line1\n\tline2"),
		RelativeSubPath("--cwd", "sub/dir"),
		IdempotencyKey("idem-1"),
		OneOf("--status", "planned", []string{"planned", "done"}),
		RequiredOneOf("--kind", "task", []string{"status", "task"}),
		IntRange("--limit", 50, 1, 200),
		FloatRange("--timeout", 10.5, 0.5, 300, "seconds"),
		FloatPositiveRange("--wait", 60, 3600, "seconds"),
		When(false, Required("--never", "")),
		JSONObject("--spec-json", `{"k":"v"}`),
		MaxRunes("--body", "hello", 10),
		Reject(false, "never"),
	); err != nil {
		t.Fatalf("expected all valid rules to pass, got: %v", err)
	}

	cases := []struct {
		name string
		rule Rule
		want string
	}{
		{"required empty", Required("--title", "   "), "--title is required"},
		{"resource traversal", ResourceID("id", "../etc"), "path traversal"},
		{"resource query", OptionalResourceID("--item", "a?b=1"), "forbidden character"},
		{"control char", NoControl("--q", "hi\x07"), "ASCII control"},
		{"text control", TextInput("--body", "ok\x00bad"), "ASCII control"},
		{"subpath traversal", RelativeSubPath("--cwd", "a/../b"), "path traversal"},
		{"oneof invalid", RequiredOneOf("--kind", "bogus", []string{"status", "task"}), "status|task"},
		{"int range", IntRange("--limit", 0, 1, 200), "between 1 and 200"},
		{"float range", FloatRange("--timeout", 0.1, 0.5, 300, "seconds"), "between 0.5 and 300 seconds"},
		{"float positive", FloatPositiveRange("--wait", 0, 60, "seconds"), "between 1 and 60 seconds"},
		{"when active", When(true, Required("--bot", "")), "--bot is required"},
		{"json array rejected", JSONObject("--spec", `[1,2]`), "JSON object"},
		{"max runes", MaxRunes("--body", "汉字长度超限", 3), "maximum length of 3"},
		{"reject cond", Reject(true, "mutually exclusive"), "mutually exclusive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Check(tc.rule)
			if err == nil {
				t.Fatalf("expected validation error containing %q, got nil", tc.want)
			}
			var cliErr *CLIError
			if !errors.As(err, &cliErr) || cliErr.ExitCode != output.ExitValidation {
				t.Fatalf("expected ValidationErr (exit 2), got %T: %v", err, err)
			}
			if !strings.Contains(cliErr.Detail.Message, tc.want) {
				t.Fatalf("message %q does not contain %q", cliErr.Detail.Message, tc.want)
			}
		})
	}
}

func TestRuntimeRunErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantExit int
		wantCode string
	}{
		{"validation", ValidationErr("bad input"), output.ExitValidation, "VALIDATION_ERROR"},
		{"auth", ForbiddenErr("denied"), output.ExitAuth, "FORBIDDEN"},
		{"host only", HostOnlyErr("ello token"), output.ExitAuth, "HOST_TOKEN_REQUIRED"},
		{"not found", NotFoundErr("SKILL_NOT_FOUND", "missing", "", nil), output.ExitNotFound, "SKILL_NOT_FOUND"},
		{"conflict", ConflictErr("CONFIRMATION_REQUIRED", "need --yes", "", nil), output.ExitConflict, "CONFIRMATION_REQUIRED"},
		{"runtime", RuntimeErr("BOOM", "failed", "", nil), output.ExitRuntime, "BOOM"},
		{"api 404", &transport.APIError{StatusCode: http.StatusNotFound, Code: "RESOURCE_NOT_FOUND", Message: "missing"}, output.ExitNotFound, "RESOURCE_NOT_FOUND"},
		{"api 409", APIErr(&transport.APIError{StatusCode: http.StatusConflict, Code: "REVISION_CONFLICT", Message: "stale"}), output.ExitConflict, "REVISION_CONFLICT"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var outBuf, errBuf bytes.Buffer
			rt := NewRuntime(&outBuf, &errBuf, &GlobalFlags{JSONMode: true}, "0.1.0")
			cmd := &cobra.Command{Use: "test"}
			run := rt.Run("ello test --help", func(_ *cobra.Command, _ []string) error {
				return tc.err
			})
			got := run(cmd, nil)
			var exitErr *ExitError
			if !errors.As(got, &exitErr) || exitErr.Code != tc.wantExit || !exitErr.Reported {
				t.Fatalf("expected ExitError(code=%d, Reported=true), got %v", tc.wantExit, got)
			}
			var env output.ErrorEnvelope
			if err := json.Unmarshal(errBuf.Bytes(), &env); err != nil {
				t.Fatalf("decode stderr envelope: %v (%q)", err, errBuf.String())
			}
			if env.OK || env.Error.Code != tc.wantCode || env.Error.Hint == "" {
				t.Fatalf("unexpected envelope: %+v", env)
			}
		})
	}
}

func TestExecMutationHostOnlyDryRunAndLive(t *testing.T) {
	var hits int
	var gotIdem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotIdem = r.Header.Get("Idempotency-Key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"item_1"}`))
	}))
	defer srv.Close()

	// 1. HostOnlyCmd blocks Agent Run BEFORE --dry-run (exit 3, 0 HTTP calls).
	t.Setenv("ELLO_RUN_TOKEN", "ert_test")
	var outBuf, errBuf bytes.Buffer
	rt := NewRuntime(&outBuf, &errBuf, &GlobalFlags{BaseURL: srv.URL, DryRun: true, JSONMode: true}, "0.1.0")
	cmd := &cobra.Command{Use: "test"}
	err := rt.ExecSimpleMutation(cmd, "ello test", MutationSpec{
		Method:      http.MethodDelete,
		Path:        "/v1/devices/dev_1",
		HostOnlyCmd: "ello devices revoke",
	}, func(_ *api.Client, _ CallerContext) (any, error) {
		return map[string]any{"ok": true}, nil
	})
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth || hits != 0 {
		t.Fatalf("expected host-only block before dry-run (exit 3, hits=0), got err=%v hits=%d", err, hits)
	}

	// 2. --dry-run emits plan JSON with Idempotency-Key and 0 HTTP calls.
	t.Setenv("ELLO_RUN_TOKEN", "")
	outBuf.Reset()
	errBuf.Reset()
	err = rt.ExecSimpleMutation(cmd, "ello test", MutationSpec{
		Method:         http.MethodPost,
		Path:           "/v1/items",
		IdempotencyKey: "idem-dry-1",
		Body:           map[string]any{"title": "Dry"},
	}, func(_ *api.Client, _ CallerContext) (any, error) {
		t.Fatal("callback must not execute on --dry-run")
		return nil, nil
	})
	if err != nil || hits != 0 || !strings.Contains(outBuf.String(), `"dry_run":true`) || !strings.Contains(outBuf.String(), `"Idempotency-Key":"idem-dry-1"`) {
		t.Fatalf("dry-run mismatch: err=%v hits=%d out=%s", err, hits, outBuf.String())
	}

	// 3. Live ExecSimpleMutation forwards Idempotency-Key and renders JSON.
	outBuf.Reset()
	errBuf.Reset()
	rtLive := NewRuntime(&outBuf, &errBuf, &GlobalFlags{BaseURL: srv.URL, Token: "host-tok", JSONMode: true}, "0.1.0")
	err = rtLive.ExecSimpleMutation(cmd, "ello test", MutationSpec{
		Method:         http.MethodPost,
		Path:           "/v1/items",
		IdempotencyKey: "idem-live-1",
	}, func(client *api.Client, _ CallerContext) (any, error) {
		raw, doErr := client.DoRawJSON(t.Context(), http.MethodPost, "/v1/items", nil, map[string]any{"title": "Live"})
		if doErr != nil {
			return nil, doErr
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out, nil
	})
	if err != nil || hits != 1 || gotIdem != "idem-live-1" || !strings.Contains(outBuf.String(), `"ok":true`) {
		t.Fatalf("live ExecMutation failed: err=%v hits=%d idem=%q out=%s", err, hits, gotIdem, outBuf.String())
	}
}

func TestPathGuardAndSafeFileWrite(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "sub", "note.txt")
	saved, err := WriteSafeLocalFileMode(dst, []byte("hello"), 0o600)
	if err != nil || saved == "" {
		t.Fatalf("WriteSafeLocalFileMode failed: %v", err)
	}
	got, err := ReadSafeRegularFile(dst, 1024)
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadSafeRegularFile = (%q, %v)", string(got), err)
	}

	for _, bad := range []string{
		`\\evil\share\f.txt`,
		`\\?\C:\Windows\win.ini`,
		"../escape.txt",
		"CON.txt",
		"file.txt::$DATA",
		"trailing.",
		"C:relative.txt",
	} {
		if err := ValidateLocalFilePath(bad); err == nil {
			t.Fatalf("expected ValidateLocalFilePath(%q) to fail", bad)
		}
	}
}
