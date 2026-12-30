package commands

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestOpenURLAndFilePropagateAllowedLocalRootAndFastFailHints(t *testing.T) {
	const stageHint = "Run 'ello terminal stage --ready-port <port>' to serve a local HTTP preview, or place the file inside a bound worktree, bots/<id>/workspace, or items/<id>/artifacts directory."
	var requests []recordedRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		requests = append(requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Body:   string(raw),
		})
		if r.Method != http.MethodPost || r.URL.Path != "/v1/workbench/focus" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			TargetType string `json:"target_type"`
			URL        string `json:"url"`
			FilePath   string `json:"file_path"`
		}
		_ = json.Unmarshal(raw, &body)

		switch {
		case strings.Contains(body.URL, "outside-forbidden.html"):
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:workspace.path_forbidden","title":"Forbidden","status":403,"detail":"Local HTML preview path escapes allowed roots.","code":"workspace.path_forbidden","origin":"client","retryable":false,"hint":"` + stageHint + `"}`))
		case strings.Contains(body.FilePath, "outside-invalid.html"):
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:common.validation_error","title":"Unprocessable Entity","status":422,"detail":"Preview target is outside allowed local root.","code":"common.validation_error","origin":"client","retryable":false,"hint":"` + stageHint + `"}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"request_id":"req_focus_1","target_type":"` + body.TargetType + `","focus":false,"delivered_to_gui":true,"ack_status":"acked","allowed_local_root":"/tmp/ello/bots/bot_1/workspace"}`))
		}
	}))
	defer srv.Close()

	setupBridgeEnv(t, srv.URL)

	// 1. Valid local HTML preview returns allowed_local_root verbatim in stdout JSON.
	out, stderr, err := runCLI([]string{"open", "url", "preview.html"}, nil)
	if err != nil {
		t.Fatalf("ello open url preview.html failed: %v (stderr=%s stdout=%s)", err, stderr, out)
	}
	if !strings.Contains(out, `"allowed_local_root":"/tmp/ello/bots/bot_1/workspace"`) {
		t.Fatalf("expected allowed_local_root in open url JSON output, got:\n%s", out)
	}

	// 2. Valid open file returns allowed_local_root verbatim in stdout JSON.
	fileOut, fileErr, err := runCLI([]string{"open", "file", "reports/preview.html"}, nil)
	if err != nil {
		t.Fatalf("ello open file failed: %v (stderr=%s stdout=%s)", err, fileErr, fileOut)
	}
	if !strings.Contains(fileOut, `"allowed_local_root":"/tmp/ello/bots/bot_1/workspace"`) {
		t.Fatalf("expected allowed_local_root in open file JSON output, got:\n%s", fileOut)
	}

	// 3. Out-of-bounds 403 preserves workspace.path_forbidden and exact ello terminal stage hint verbatim.
	_, forbiddenErrOut, err := runCLI([]string{"open", "url", "/tmp/outside-forbidden.html"}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit %d for 403 workspace.path_forbidden, got err=%v stderr=%s", output.ExitAuth, err, forbiddenErrOut)
	}
	prob403 := decodeProblemDetail(t, forbiddenErrOut)
	if prob403.Code != "workspace.path_forbidden" || prob403.Status != http.StatusForbidden || !strings.Contains(prob403.Hint, "ello terminal stage --ready-port") {
		t.Fatalf("expected 403 problem with ello terminal stage hint verbatim, got: %+v", prob403)
	}

	// 4. Out-of-bounds 422 preserves common.validation_error and exact ello terminal stage hint verbatim.
	_, invalidErrOut, err := runCLI([]string{"open", "file", "/tmp/outside-invalid.html"}, nil)
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitValidation {
		t.Fatalf("expected exit %d for 422 validation_error, got err=%v stderr=%s", output.ExitValidation, err, invalidErrOut)
	}
	prob422 := decodeProblemDetail(t, invalidErrOut)
	if prob422.Code != "common.validation_error" || prob422.Status != http.StatusUnprocessableEntity || !strings.Contains(prob422.Hint, "ello terminal stage --ready-port") {
		t.Fatalf("expected 422 problem with ello terminal stage hint verbatim, got: %+v", prob422)
	}

	// 5. Local fast-fail on non-HTML preview path surfaces ello terminal stage alternative without HTTP call.
	before := len(requests)
	_, localErrOut, err := runCLI([]string{"open", "url", "notes.txt"}, nil)
	if err == nil || len(requests) != before {
		t.Fatalf("expected local validation error with zero HTTP calls, err=%v extraCalls=%d", err, len(requests)-before)
	}
	if !strings.Contains(localErrOut, "ello terminal stage") {
		t.Fatalf("expected ello terminal stage guidance in local non-HTML fast-fail, got:\n%s", localErrOut)
	}
}
