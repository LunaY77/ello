//go:build live_l1

package live_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestLiveDualServerPeerFederationCLI exercises TWO real compiled ello-server
// binaries and the real compiled ello CLI binary over loopback HTTP/WS with
// isolated ELLO_HOME directories and exact-PID teardown verification.
func TestLiveDualServerPeerFederationCLI(t *testing.T) {
	ctx := context.Background()
	srvA := startLiveServer(t, liveServerOpts{})
	srvB := startLiveServer(t, liveServerOpts{})

	// Seed one Bot on each real server.
	for _, tc := range []struct {
		srv  *liveServer
		name string
	}{
		{srv: srvA, name: "mac-lead"},
		{srv: srvB, name: "win-worker"},
	} {
		resp, body := doJSONRequest(ctx, t, http.MethodPost, tc.srv.BaseURL+"/v1/bots", tc.srv.APIToken, map[string]any{
			"name":                    tc.name,
			"role":                    "live federation test bot",
			"default_harness_id":      "native",
			"default_permission_mode": "accept_edits",
		})
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("create bot %s failed (%d): %s", tc.name, resp.StatusCode, body)
		}
	}

	envA := isolatedEnvMap(srvA.HomeDir, srvA.ElloHome)
	envB := isolatedEnvMap(srvB.HomeDir, srvB.ElloHome)

	// 1. Server B issues invite via real `ello peer invite --endpoint <srvB.BaseURL>`.
	invOut, invErr, err := runBinaryCmd(ctx, t, srvB.Bins.CLI, srvB.ElloHome, envB,
		"--base-url", srvB.BaseURL, "--token", srvB.APIToken,
		"peer", "invite", "--endpoint", srvB.BaseURL, "--label", "mac-node",
	)
	if err != nil {
		t.Fatalf("ello peer invite failed: %v\nstdout=%s\nstderr=%s", err, invOut, invErr)
	}
	var inv struct {
		URI string `json:"uri"`
	}
	decodeFirstJSONObject(invOut, &inv)
	if !strings.HasPrefix(inv.URI, "ello://pair?v=1&") || !strings.Contains(inv.URI, "r=p") {
		t.Fatalf("unexpected peer invite URI: %q (out=%s)", inv.URI, invOut)
	}

	// 2. Server A joins via real `ello peer join <uri> --name win-node --trust`.
	joinOut, joinErr, err := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
		"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
		"peer", "join", inv.URI, "--name", "win-node", "--trust",
	)
	if err != nil {
		t.Fatalf("ello peer join failed: %v\nstdout=%s\nstderr=%s", err, joinOut, joinErr)
	}
	assertNoSecretLeak(t, "peer join stdout", joinOut, srvB.APIToken)

	// 3. Wait until `ello peer list` on A shows win-node status=online & freshness=live.
	deadline := time.Now().Add(5 * time.Second)
	var online bool
	for time.Now().Before(deadline) {
		listOut, _, lErr := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
			"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
			"peer", "list",
		)
		if lErr == nil && strings.Contains(listOut, `"status":"online"`) && strings.Contains(listOut, `"freshness":"live"`) {
			online = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !online {
		t.Fatal("timed out waiting for compiled dual ello-server peer tunnel online")
	}

	// 4. Verify `ello bot list --all-peers` aggregates both local mac-lead and remote win-worker.
	botsOut, botsErr, err := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
		"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
		"bot", "list", "--all-peers",
	)
	if err != nil {
		t.Fatalf("ello bot list --all-peers failed: %v\nstderr=%s", err, botsErr)
	}
	if !strings.Contains(botsOut, "mac-lead") || !strings.Contains(botsOut, "win-worker") {
		t.Fatalf("expected both mac-lead and win-worker in --all-peers output: %s", botsOut)
	}

	// 5. Verify operator `ello --target win-node bot list` is fail-closed (403)
	// before B grants global always_allow, succeeds after B grants global
	// always_allow, and ALWAYS blocks host-trust/inbox endpoints (/v1/inbox).
	deniedOut, deniedErr, err := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
		"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
		"--target", "win-node", "bot", "list",
	)
	if err == nil || (!strings.Contains(deniedOut+deniedErr, "auth.forbidden") && !strings.Contains(deniedOut+deniedErr, "always_allow")) {
		t.Fatalf("expected --target proxy denied before global always_allow, err=%v out=%s stderr=%s", err, deniedOut, deniedErr)
	}
	allowOut, allowErr, err := runBinaryCmd(ctx, t, srvB.Bins.CLI, srvB.ElloHome, envB,
		"--base-url", srvB.BaseURL, "--token", srvB.APIToken,
		"peer", "allow", "mac-node", "--policy", "always_allow",
	)
	if err != nil {
		t.Fatalf("ello peer allow mac-node on B failed: %v\nstdout=%s\nstderr=%s", err, allowOut, allowErr)
	}

	targetOut, targetErr, err := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
		"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
		"--target", "win-node", "bot", "list",
	)
	if err != nil {
		t.Fatalf("ello --target win-node bot list failed: %v\nstderr=%s", err, targetErr)
	}
	if !strings.Contains(targetOut, "win-worker") || strings.Contains(targetOut, "mac-lead") {
		t.Fatalf("expected only win-worker from --target proxy, got: %s", targetOut)
	}
	inboxProxyOut, inboxProxyErr, err := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
		"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
		"--target", "win-node", "approvals", "list",
	)
	if err == nil || !strings.Contains(inboxProxyOut+inboxProxyErr, "auth.forbidden") {
		t.Fatalf("expected --target proxy on /v1/inbox blocked with auth.forbidden, err=%v out=%s stderr=%s", err, inboxProxyOut, inboxProxyErr)
	}

	// 6. Revoke win-node via real `ello peer revoke win-node` and confirm kick >= 1.
	revOut, revErr, err := runBinaryCmd(ctx, t, srvA.Bins.CLI, srvA.ElloHome, envA,
		"--base-url", srvA.BaseURL, "--token", srvA.APIToken,
		"peer", "revoke", "win-node",
	)
	if err != nil {
		t.Fatalf("ello peer revoke failed: %v\nstderr=%s", err, revErr)
	}
	var rev struct {
		OK                bool  `json:"ok"`
		KickedConnections int32 `json:"kicked_connections"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(revOut)), &rev); err != nil || !rev.OK || rev.KickedConnections < 1 {
		t.Fatalf("unexpected revoke output: %s (err=%v)", revOut, err)
	}
}
