package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestMailSendValidationHintListsAllFiveKinds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	_, errOut, err := runCLI([]string{
		"mail", "send", "--to", "Coder", "--body", "hello", "--kind", "bogus",
	}, nil)
	if err == nil {
		t.Fatal("expected VALIDATION_ERROR for invalid --kind")
	}
	prob := decodeProblemDetail(t, errOut)
	if prob.Code != output.CodeValidationError {
		t.Fatalf("unexpected error problem: %+v", prob)
	}
	const wantKinds = "status|broadcast|handoff|task|question"
	if !strings.Contains(prob.Hint, wantKinds) {
		t.Fatalf("hint missing all 5 kinds %q: %q", wantKinds, prob.Hint)
	}
	if !strings.Contains(prob.Detail, wantKinds) {
		t.Fatalf("error detail missing all 5 kinds %q: %q", wantKinds, prob.Detail)
	}
}

func TestMailAskTimeoutPreservesHotWakeModeAndUsageHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/mail/ask" {
			_, _ = w.Write([]byte(`{
				"ok": true,
				"status": "timeout",
				"wake_mode": "hot",
				"usage_hint": "Target session sess_b finished its woken run run_b1 (status=completed) without calling 'ello mail reply --to-msg bmsg_1 --body \"...\"'.",
				"message": {"id": "bmsg_1", "kind": "question", "status": "consumed"},
				"target_state": "idle"
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	outJSON, errOut, err := runCLI([]string{
		"mail", "ask", "--to", "Reviewer", "--question", "Ready?", "--wait", "--timeout", "5",
	}, nil)
	if err != nil {
		t.Fatalf("mail ask failed: err=%v stderr=%q", err, errOut)
	}
	var res map[string]any
	if decErr := json.Unmarshal([]byte(outJSON), &res); decErr != nil {
		t.Fatalf("decode JSON: %v (%q)", decErr, outJSON)
	}
	if res["status"] != "timeout" || res["wake_mode"] != "hot" {
		t.Fatalf("expected status=timeout wake_mode=hot, got %+v", res)
	}
	hintStr, _ := res["usage_hint"].(string)
	if !strings.Contains(hintStr, "ello mail reply --to-msg bmsg_1") {
		t.Fatalf("expected usage_hint in JSON output, got %+v", res)
	}
}
