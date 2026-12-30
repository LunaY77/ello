package connector_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/LunaY77/ello/server/biz/service/connector/core"
)

func TestGitHubCLIConnectionStateSyncAndDeniedAuditTargetRef(t *testing.T) {
	engine, db, mgr, _, _ := setupTestEngine(t)
	ctx := context.Background()

	botAllowed := seedBot(t, db, "gh-sync-allowed")
	botDenied := seedBot(t, db, "gh-sync-denied")
	sessAllowed := seedSession(t, db, botAllowed)
	sessDenied := seedSession(t, db, botDenied)

	// 1. Create a gh_cli GitHub connector (initial connection_state = "disconnected").
	wCreate := doReq(engine, http.MethodPost, "/v1/connectors", `{"kind":"github","name":"GitHub CLI Sync","config":{"auth_mode":"gh_cli","host":"github.com"}}`, authHdr("admin-token"), jsonHdr())
	if wCreate.Code != http.StatusCreated {
		t.Fatalf("POST /v1/connectors github = %d (%s)", wCreate.Code, wCreate.Body.String())
	}
	var created core.View
	if err := json.Unmarshal(wCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created connector: %v", err)
	}
	if created.ConnectionState != core.StateDisconnected {
		t.Fatalf("initial connection_state = %q, want disconnected", created.ConnectionState)
	}

	// 2. Manager.Probe succeeds in gh_cli mode and immediately syncs connection_state = "connected" + last_connected_at.
	probeRes, err := mgr.Probe(ctx, created.ID)
	if err != nil || !probeRes.OK {
		t.Fatalf("Manager.Probe github gh_cli = (%+v, %v), want OK", probeRes, err)
	}
	afterProbe, err := mgr.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("mgr.Get after probe: %v", err)
	}
	if afterProbe.ConnectionState != core.StateConnected || afterProbe.LastConnectedAt == nil || *afterProbe.LastConnectedAt == "" {
		t.Fatalf("expected connected + last_connected_at after probe, got state=%q last_connected_at=%v", afterProbe.ConnectionState, afterProbe.LastConnectedAt)
	}

	// 3. Reset to disconnected and verify GET /v1/connectors/:cid/github/status syncs back to connected.
	if _, err := mgr.Stop(ctx, created.ID); err != nil {
		t.Fatalf("mgr.Stop: %v", err)
	}
	if w := doReq(engine, http.MethodGet, "/v1/connectors/"+created.ID+"/github/status", "", authHdr("admin-token")); w.Code != http.StatusOK {
		t.Fatalf("GET /v1/connectors/:cid/github/status = %d (%s)", w.Code, w.Body.String())
	}
	afterConnStatus, err := mgr.Get(ctx, created.ID)
	if err != nil || afterConnStatus.ConnectionState != core.StateConnected {
		t.Fatalf("expected connected after connector github/status, got %+v err=%v", afterConnStatus, err)
	}

	// 4. Reset to disconnected, set allowlist policy, verify allowed /v1/github/status syncs connected,
	//    and verify EVERY denied audit entry (including github.status) persists non-empty target_ref.
	if _, err := mgr.Stop(ctx, created.ID); err != nil {
		t.Fatalf("mgr.Stop 2: %v", err)
	}
	if w := doReq(engine, http.MethodPut, "/v1/connectors/github/policy", `{"mode":"allowlist","allowed_bot_ids":["`+botAllowed+`"]}`, authHdr("admin-token"), jsonHdr()); w.Code != http.StatusOK {
		t.Fatalf("PUT github policy = %d (%s)", w.Code, w.Body.String())
	}
	if w := doReq(engine, http.MethodGet, "/v1/github/status", "", agentAuthHdr(botAllowed, sessAllowed)); w.Code != http.StatusOK {
		t.Fatalf("allowed /v1/github/status = %d (%s)", w.Code, w.Body.String())
	}
	afterPublicStatus, err := mgr.Get(ctx, created.ID)
	if err != nil || afterPublicStatus.ConnectionState != core.StateConnected {
		t.Fatalf("expected connected after public /v1/github/status, got %+v err=%v", afterPublicStatus, err)
	}

	// Denied requests across status, pr, watch-pr must ALL record non-empty target_ref.
	if w := doReq(engine, http.MethodGet, "/v1/github/status", "", agentAuthHdr(botDenied, sessDenied)); w.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want 403", w.Code)
	}
	if w := doReq(engine, http.MethodGet, "/v1/github/pr?ref=LunaY77/ello%23221", "", agentAuthHdr(botDenied, sessDenied)); w.Code != http.StatusForbidden {
		t.Fatalf("denied pr = %d, want 403", w.Code)
	}
	if w := doReq(engine, http.MethodPost, "/v1/github/watch-pr", `{"subject":"LunaY77/ello#221"}`, jsonHdr(), agentAuthHdr(botDenied, sessDenied)); w.Code != http.StatusForbidden {
		t.Fatalf("denied watch-pr = %d, want 403", w.Code)
	}

	auditPage, err := mgr.ListAuditLogs(ctx, core.AuditLogFilter{Kind: "github", BotID: botDenied, Outcome: string(core.AuditOutcomeDenied), Limit: 10})
	if err != nil {
		t.Fatalf("ListAuditLogs denied: %v", err)
	}
	if len(auditPage.Items) != 3 {
		t.Fatalf("expected 3 denied audit entries, got %d (%+v)", len(auditPage.Items), auditPage.Items)
	}
	for _, entry := range auditPage.Items {
		if entry.TargetRef == nil || *entry.TargetRef == "" {
			t.Fatalf("denied audit entry for op %q missing non-empty target_ref: %+v", entry.Operation, entry)
		}
	}
}
