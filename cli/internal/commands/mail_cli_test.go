package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMailSendValidationHintListsAllFiveKinds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	_, errOut, err := runCLI([]string{
		"mail", "send", "--to", "Coder", "--body", "hello", "--kind", "bogus", "--json",
	}, nil)
	if err == nil {
		t.Fatal("expected VALIDATION_ERROR for invalid --kind")
	}
	var env struct {
		OK        bool   `json:"ok"`
		ErrorCode string `json:"error_code"`
		Message   string `json:"message"`
		UsageHint string `json:"usage_hint"`
	}
	if decErr := json.Unmarshal([]byte(errOut), &env); decErr != nil {
		t.Fatalf("decode error JSON: %v (%q)", decErr, errOut)
	}
	if env.OK || env.ErrorCode != "VALIDATION_ERROR" {
		t.Fatalf("unexpected error envelope: %+v", env)
	}
	const wantKinds = "status|broadcast|handoff|task|question"
	if !strings.Contains(env.UsageHint, wantKinds) {
		t.Fatalf("usage_hint missing all 5 kinds %q: %q", wantKinds, env.UsageHint)
	}
	if !strings.Contains(env.Message, wantKinds) {
		t.Fatalf("error message missing all 5 kinds %q: %q", wantKinds, env.Message)
	}
}

func TestMailAskTimeoutPreservesHotWakeModeAndUsageHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/internal/v1/mail/ask" {
			_, _ = w.Write([]byte(`{
				"ok": true,
				"status": "timeout",
				"wake_mode": "hot",
				"usage_hint": "Target session sess_b finished its woken run run_b1 (status=completed) without calling 'ello mail reply --to-msg bmsg_1 --body \"...\"'.",
				"message": {"id": "bmsg_1", "swarm_id": "swm_1", "kind": "question", "status": "consumed"},
				"target_state": "idle"
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	setupBridgeEnv(t, srv.URL)

	outJSON, errOut, err := runCLI([]string{
		"mail", "ask", "--to", "Reviewer", "--question", "Ready?", "--wait", "--timeout", "5", "--json",
	}, nil)
	if err != nil {
		t.Fatalf("mail ask --json failed: err=%v stderr=%q", err, errOut)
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

	outText, errOut, err := runCLI([]string{
		"mail", "ask", "--to", "Reviewer", "--question", "Ready?", "--wait", "--timeout", "5", "--text",
	}, nil)
	if err != nil {
		t.Fatalf("mail ask --text failed: err=%v stderr=%q", err, errOut)
	}
	for _, want := range []string{"STATUS", "timeout", "WAKE_MODE", "hot", "USAGE_HINT", "ello mail reply --to-msg bmsg_1"} {
		if !strings.Contains(outText, want) {
			t.Fatalf("mail ask --text missing %q:\n%s", want, outText)
		}
	}
}
