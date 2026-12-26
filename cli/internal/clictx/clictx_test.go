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
		FloatPositiveRange("--wait", 0.2, 3600, "seconds"),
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
		{"float positive", FloatPositiveRange("--wait", 0, 60, "seconds"), "> 0 and <= 60 seconds"},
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
			if !strings.Contains(cliErr.Detail.Detail, tc.want) {
				t.Fatalf("detail %q does not contain %q", cliErr.Detail.Detail, tc.want)
			}
		})
	}
}

func TestRuntimeRunErrorMapping(t *testing.T) {
	cases := []struct {
		name          string
		err           error
		wantExit      int
		wantCode      string
		wantOrigin    string
		wantRetryable bool
	}{
		{"validation", ValidationErr("bad input"), output.ExitValidation, output.CodeValidationError, output.OriginClient, false},
		{"invalid request", InvalidRequestErr("bad flag", "", nil), output.ExitValidation, output.CodeInvalidRequest, output.OriginClient, false},
		{"auth", ForbiddenErr("denied"), output.ExitAuth, output.CodeAuthForbidden, output.OriginClient, false},
		{"host only", HostOnlyErr("ello token"), output.ExitAuth, output.CodeAuthHostTokenRequired, output.OriginClient, false},
		{"not found", NotFoundErr(output.CodeNotFound, "missing", "", map[string]any{"entity": "skill"}), output.ExitNotFound, output.CodeNotFound, output.OriginClient, false},
		{"conflict", ConflictErr(output.CodeConflict, "need --yes", "", map[string]any{"reason": "confirmation_required"}), output.ExitConflict, output.CodeConflict, output.OriginClient, false},
		{"retryable", RetryableErr(output.CodeTimeout, "timed out", "", nil), output.ExitRetryable, output.CodeTimeout, output.OriginSystem, true},
		{"runtime", RuntimeErr(output.CodeInternalError, "failed", "", nil), output.ExitRuntime, output.CodeInternalError, output.OriginSystem, false},
		{"api 404", &transport.APIError{StatusCode: http.StatusNotFound, Code: output.CodeNotFound, Message: "missing", Origin: output.OriginClient}, output.ExitNotFound, output.CodeNotFound, output.OriginClient, false},
		{"api 405", &transport.APIError{StatusCode: http.StatusMethodNotAllowed, Code: output.CodeMethodNotAllowed, Message: "method not allowed", Origin: output.OriginClient}, output.ExitValidation, output.CodeMethodNotAllowed, output.OriginClient, false},
		{"api 409 revision", APIErr(&transport.APIError{StatusCode: http.StatusConflict, Code: output.CodeRevisionConflict, Message: "stale", Origin: output.OriginClient, Retryable: true}), output.ExitConflict, output.CodeRevisionConflict, output.OriginClient, true},
		{"api 409 cancelled", APIErr(&transport.APIError{StatusCode: http.StatusConflict, Code: output.CodeSessionRunCancelled, Message: "cancelled", Origin: output.OriginClient}), output.ExitRuntime, output.CodeSessionRunCancelled, output.OriginClient, false},
		{"api 429 rate limited", APIErr(&transport.APIError{StatusCode: http.StatusTooManyRequests, Code: output.CodeRateLimited, Message: "slow down", Origin: output.OriginClient, Retryable: true}), output.ExitRetryable, output.CodeRateLimited, output.OriginClient, true},
		{"api 502 harness auth", APIErr(&transport.APIError{StatusCode: http.StatusBadGateway, Code: output.CodeHarnessAuthRequired, Message: "sign in", Origin: output.OriginUpstream}), output.ExitAuth, output.CodeHarnessAuthRequired, output.OriginUpstream, false},
		{"api 502 connector auth", APIErr(&transport.APIError{StatusCode: http.StatusBadGateway, Code: output.CodeConnectorAuthError, Message: "bad creds", Origin: output.OriginUpstream}), output.ExitAuth, output.CodeConnectorAuthError, output.OriginUpstream, false},
		{"api 503 unavailable", APIErr(&transport.APIError{StatusCode: http.StatusServiceUnavailable, Code: output.CodeServiceUnavailable, Message: "draining", Origin: output.OriginSystem, Retryable: true}), output.ExitRetryable, output.CodeServiceUnavailable, output.OriginSystem, true},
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
			var rawMap map[string]any
			if err := json.Unmarshal(errBuf.Bytes(), &rawMap); err != nil {
				t.Fatalf("decode stderr map: %v (%q)", err, errBuf.String())
			}
			if _, wrapped := rawMap["error"]; wrapped {
				t.Fatalf("stderr must be flat RFC 9457 without outer error wrapper: %s", errBuf.String())
			}
			var problem output.ProblemDetail
			if err := json.Unmarshal(errBuf.Bytes(), &problem); err != nil {
				t.Fatalf("decode stderr ProblemDetail: %v (%q)", err, errBuf.String())
			}
			if problem.Code != tc.wantCode || problem.Origin != tc.wantOrigin || problem.Retryable != tc.wantRetryable || problem.Hint == "" {
				t.Fatalf("unexpected problem: %+v", problem)
			}
		})
	}
}

func TestClassifyExitCodeAll35CodesAndFallbacks(t *testing.T) {
	for _, spec := range output.AllErrorSpecs() {
		if got := ClassifyExitCode(spec.Code, spec.HTTPStatus, spec.Retryable); got != spec.CLIExitCode {
			t.Fatalf("ClassifyExitCode(%q, %d, %v) = %d, want %d", spec.Code, spec.HTTPStatus, spec.Retryable, got, spec.CLIExitCode)
		}
	}
	fallbackCases := []struct {
		code      string
		status    int
		retryable bool
		want      int
	}{
		{"", http.StatusBadRequest, false, output.ExitValidation},
		{"", http.StatusMethodNotAllowed, false, output.ExitValidation},
		{"", http.StatusRequestEntityTooLarge, false, output.ExitValidation},
		{"", http.StatusUnsupportedMediaType, false, output.ExitValidation},
		{"", http.StatusUnprocessableEntity, false, output.ExitValidation},
		{"", http.StatusUnauthorized, false, output.ExitAuth},
		{"", http.StatusForbidden, false, output.ExitAuth},
		{"", http.StatusNotFound, false, output.ExitNotFound},
		{"", http.StatusConflict, true, output.ExitConflict},
		{"", http.StatusTooManyRequests, true, output.ExitRetryable},
		{"", http.StatusBadGateway, true, output.ExitRetryable},
		{"", http.StatusServiceUnavailable, true, output.ExitRetryable},
		{"", http.StatusGatewayTimeout, true, output.ExitRetryable},
		{"", http.StatusInternalServerError, false, output.ExitRuntime},
		{"unknown.transient", 0, true, output.ExitRetryable},
		{"unknown.fatal", 0, false, output.ExitRuntime},
	}
	for _, tc := range fallbackCases {
		if got := ClassifyExitCode(tc.code, tc.status, tc.retryable); got != tc.want {
			t.Fatalf("ClassifyExitCode(%q, %d, %v) = %d, want %d", tc.code, tc.status, tc.retryable, got, tc.want)
		}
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

func TestResolveBotExactHandlesBotPrefixNamesAndPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet || r.URL.Path != "/v1/bots" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("cursor") == "page2" {
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_01JHELPER","name":"bot_helper","role":"Helper"}],"has_more":false}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"bot_01JLEAD","name":"lead","role":"Lead"}],"next_cursor":"page2","has_more":true}`))
	}))
	defer srv.Close()

	tr, err := transport.NewClient(transport.Config{BaseURL: srv.URL, Token: "tok-1"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client := api.NewClient(tr)

	// Bot named "bot_helper" MUST resolve to its ULID rather than short-circuiting on the "bot_" prefix.
	for _, ref := range []string{"bot_helper", "BOT_HELPER", "@bot_helper", "bot_01JHELPER"} {
		got, err := ResolveBotExact(t.Context(), client, ref)
		if err != nil {
			t.Fatalf("ResolveBotExact(%q) error = %v", ref, err)
		}
		if got != "bot_01JHELPER" {
			t.Fatalf("ResolveBotExact(%q) = %q, want %q", ref, got, "bot_01JHELPER")
		}
	}

	gotLead, err := ResolveBotExact(t.Context(), client, "@Lead")
	if err != nil || gotLead != "bot_01JLEAD" {
		t.Fatalf("ResolveBotExact(@Lead) = (%q, %v), want bot_01JLEAD", gotLead, err)
	}

	if _, err := ResolveBotExact(t.Context(), client, "bot_nonexistent"); err == nil {
		t.Fatal("expected not-found error for missing bot_nonexistent")
	} else {
		var cliErr *CLIError
		if !errors.As(err, &cliErr) || cliErr.ExitCode != output.ExitNotFound {
			t.Fatalf("expected ExitNotFound for missing bot, got %v", err)
		}
	}
}
