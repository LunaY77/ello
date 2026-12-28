package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LunaY77/ello/cli/internal/output"
)

func TestPeerCommandsHostOnlyAndDryRun(t *testing.T) {
	t.Setenv("ELLO_RUN_TOKEN", "ert_agent_test_token")
	t.Setenv("ELLO_SESSION_ID", "sess_agent_1")
	t.Setenv("ELLO_BOT_ID", "bot_agent_1")

	hostOnlyCases := [][]string{
		{"peer", "invite"},
		{"peer", "join", "ello://pair?v=1&e=http%3A%2F%2F127.0.0.1%3A18421&c=0123456789abcdef0123456789abcdef&fp=sha256:abc&r=p&x=9999999999"},
		{"peer", "revoke", "psrv_01"},
		{"peer", "allow", "psrv_01", "--policy", "always_allow"},
		{"approvals", "resolve", "inb_01", "--decision", "allow"},
	}
	for _, args := range hostOnlyCases {
		var out, errOut bytes.Buffer
		err := Execute(args, nil, &out, &errOut)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
			t.Fatalf("args %v: expected exit code %d, got err=%v stderr=%s", args, output.ExitAuth, err, errOut.String())
		}
		if !strings.Contains(errOut.String(), output.CodeAuthHostTokenRequired) {
			t.Fatalf("args %v: expected %s in stderr, got %s", args, output.CodeAuthHostTokenRequired, errOut.String())
		}
	}
}

func TestGlobalTargetPeerBlocksAgentRunWithOnPeerGuidance(t *testing.T) {
	t.Setenv("ELLO_RUN_TOKEN", "ert_agent_test_token")
	t.Setenv("ELLO_SESSION_ID", "sess_agent_1")
	t.Setenv("ELLO_BOT_ID", "bot_agent_1")

	var out, errOut bytes.Buffer
	err := Execute([]string{"--target", "studio-win", "mail", "send", "--to", "developer", "--body", "hi"}, nil, &out, &errOut)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitAuth {
		t.Fatalf("expected exit %d, got err=%v stderr=%s", output.ExitAuth, err, errOut.String())
	}
	var pd output.ProblemDetail
	if uErr := json.Unmarshal(errOut.Bytes(), &pd); uErr != nil {
		t.Fatalf("decode stderr problem detail: %v (%s)", uErr, errOut.String())
	}
	if pd.Code != output.CodeAuthHostTokenRequired {
		t.Fatalf("expected code %s, got %s", output.CodeAuthHostTokenRequired, pd.Code)
	}
	if !strings.Contains(pd.Guidance, "--on studio-win") {
		t.Fatalf("expected guidance pointing to '--on studio-win', got %q", pd.Guidance)
	}
	if len(pd.NextActions) == 0 || !strings.Contains(pd.NextActions[0].Command, "--on studio-win") {
		t.Fatalf("expected next_actions guiding to --on studio-win, got %+v", pd.NextActions)
	}
}

func TestGlobalTargetPeerHeaderAndOfflineFastFailExitCode6(t *testing.T) {
	var seenTargetHeader string
	var seenPath string
	var seenBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTargetHeader = r.Header.Get("X-Ello-Target-Peer")
		seenPath = r.URL.Path
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&seenBody)
		}
		switch r.URL.Path {
		case "/v1/peers/bots":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"bot_1","name":"dev","role":"eng","enabled":true,"paused":false,"default_harness_id":"native","peer_id":"psrv_1","server_id":"srv_1","peer_name":"win-box","is_local":false,"peer_status":"online","freshness":"live"}]}`))
		case "/v1/bots":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[],"has_more":false}`))
		case "/v1/mail/send":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"type":"urn:ello:error:host.unavailable","title":"Host Unavailable","status":503,"detail":"Paired server 'win-box' is offline.","code":"host.unavailable","origin":"system","retryable":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Host operator global --target <peer> attaches X-Ello-Target-Peer header.
	var out, errOut bytes.Buffer
	err := Execute([]string{"--base-url", srv.URL, "--token", "host_tok", "--target", "win-box", "bot", "list"}, nil, &out, &errOut)
	if err != nil {
		t.Fatalf("host --target bot list failed: %v stderr=%s", err, errOut.String())
	}
	if seenTargetHeader != "win-box" || seenPath != "/v1/bots" {
		t.Fatalf("expected X-Ello-Target-Peer=win-box on /v1/bots, got header=%q path=%q", seenTargetHeader, seenPath)
	}

	// 2. `ello bots list --all-peers` alias routes to GET /v1/peers/bots.
	out.Reset()
	errOut.Reset()
	err = Execute([]string{"--base-url", srv.URL, "--token", "host_tok", "bots", "list", "--all-peers"}, nil, &out, &errOut)
	if err != nil {
		t.Fatalf("bots list --all-peers failed: %v stderr=%s", err, errOut.String())
	}
	if seenPath != "/v1/peers/bots" || !strings.Contains(out.String(), `"freshness":"live"`) {
		t.Fatalf("unexpected --all-peers response: path=%q out=%s", seenPath, out.String())
	}

	// 3. `ello mail send --on win-box` fast-fails with CLI exit code 6 on 503 host.unavailable.
	out.Reset()
	errOut.Reset()
	err = Execute([]string{
		"--base-url", srv.URL, "--token", "host_tok",
		"mail", "send", "--on", "win-box", "--to", "dev", "--body", "hello",
		"--from-bot", "bot_local", "--from-session", "sess_local",
	}, nil, &out, &errOut)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != output.ExitRetryable {
		t.Fatalf("expected exit code %d (ExitRetryable) on host.unavailable, got err=%v stderr=%s", output.ExitRetryable, err, errOut.String())
	}
	if seenBody["on_peer"] != "win-box" || seenBody["kind"] != "handoff" {
		t.Fatalf("expected on_peer=win-box and default kind=handoff, got %+v", seenBody)
	}
}
