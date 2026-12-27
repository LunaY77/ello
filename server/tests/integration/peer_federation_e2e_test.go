package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	peersvc "github.com/LunaY77/ello/server/biz/service/peer"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/pairing"
)

type testPeerNode struct {
	Name      string
	DataDir   string
	DBPath    string
	App       *app.App
	Cancel    context.CancelFunc
	ServeDone chan struct{}
	BotID     string
	SessionID string
}

func startPeerTestNode(t *testing.T, name string, dataDir string, grace time.Duration) *testPeerNode {
	t.Helper()
	if dataDir == "" {
		dataDir = t.TempDir()
	}
	dbPath := filepath.Join(dataDir, "ello.db")
	cfg := app.DefaultConfig()
	cfg.Server.Addr = "127.0.0.1:0"
	cfg.Database.Path = dbPath

	if grace <= 0 {
		grace = 3 * time.Hour
	}

	ctx := context.Background()
	inst, err := app.New(ctx, app.Options{
		Config:                   cfg,
		DataDir:                  dataDir,
		ServerName:               name,
		PeerHeartbeatInterval:    500 * time.Millisecond,
		PeerReadTimeout:          5 * time.Second,
		PeerReconnectGracePeriod: grace,
		PeerStaleThreshold:       2 * time.Second,
	})
	if err != nil {
		t.Fatalf("app.New(%s): %v", name, err)
	}

	serveCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = inst.Serve(serveCtx)
	}()

	// Wait until /healthz responds 200 OK.
	waitUntil(t, 5*time.Second, fmt.Sprintf("%s /healthz ready", name), func() bool {
		resp, err := http.Get(inst.BaseURL + "/healthz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	node := &testPeerNode{
		Name:      name,
		DataDir:   dataDir,
		DBPath:    dbPath,
		App:       inst,
		Cancel:    cancel,
		ServeDone: done,
	}
	t.Cleanup(func() {
		node.Stop()
	})
	return node
}

func (n *testPeerNode) Stop() {
	if n == nil {
		return
	}
	if n.Cancel != nil {
		n.Cancel()
	}
	if n.ServeDone != nil {
		select {
		case <-n.ServeDone:
		case <-time.After(5 * time.Second):
		}
	}
}

func (n *testPeerNode) SeedBotAndHomeSession(t *testing.T, botName string) (string, string) {
	t.Helper()
	resp, body := n.DoJSON(t, http.MethodPost, "/v1/bots", n.App.APIToken, nil, map[string]any{
		"name":                    botName,
		"role":                    "federation worker",
		"default_harness_id":      "native",
		"default_permission_mode": "accept_edits",
	})
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("%s create bot %q failed (%d): %s", n.Name, botName, resp.StatusCode, body)
	}
	var created struct {
		ID            string `json:"id"`
		HomeSessionID string `json:"home_session_id"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.ID == "" {
		t.Fatalf("%s parse created bot: %v (%s)", n.Name, err, body)
	}

	sessID := created.HomeSessionID
	if sessID == "" {
		resp2, body2 := n.DoJSON(t, http.MethodGet, "/v1/sessions?bot_id="+created.ID, n.App.APIToken, nil, nil)
		if resp2.StatusCode == http.StatusOK {
			var list struct {
				Items []struct {
					ID          string `json:"id"`
					SessionKind string `json:"session_kind"`
				} `json:"items"`
			}
			_ = json.Unmarshal(body2, &list)
			for _, s := range list.Items {
				if s.SessionKind == "home" || sessID == "" {
					sessID = s.ID
				}
			}
		}
	}
	if sessID == "" {
		resp2, body2 := n.DoJSON(t, http.MethodPost, "/v1/sessions", n.App.APIToken, nil, map[string]any{
			"bot_id":       created.ID,
			"session_kind": "home",
			"title":        botName + " home",
		})
		if resp2.StatusCode != http.StatusCreated && resp2.StatusCode != http.StatusOK {
			t.Fatalf("%s create session failed (%d): %s", n.Name, resp2.StatusCode, body2)
		}
		var sess struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(body2, &sess); err != nil || sess.ID == "" {
			t.Fatalf("%s parse created session: %v (%s)", n.Name, err, body2)
		}
		sessID = sess.ID
	}
	n.BotID = created.ID
	n.SessionID = sessID
	return created.ID, sessID
}

func (n *testPeerNode) DoJSON(
	t *testing.T,
	method, path, token string,
	extraHeaders map[string]string,
	body any,
) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, n.App.BaseURL+path, r)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	cli := &http.Client{Timeout: 10 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("%s %s %s: %v", n.Name, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, _ := io.ReadAll(resp.Body)
	return resp, rawResp
}

func pairNodes(
	t *testing.T,
	initiator, responder *testPeerNode,
	alias string,
	trust bool,
	advertiseInitiatorEndpoint bool,
) (initiatorPeerID string) {
	t.Helper()
	resp, body := responder.DoJSON(t, http.MethodPost, "/v1/peers/codes", responder.App.APIToken, nil, map[string]any{
		"endpoint": responder.App.BaseURL,
		"label":    initiator.Name,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", resp.StatusCode, body)
	}
	var inv struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(body, &inv); err != nil || inv.URI == "" {
		t.Fatalf("parse invite response: %v (%s)", err, body)
	}
	if !strings.Contains(inv.URI, "v=1") || !strings.Contains(inv.URI, "r=p") {
		t.Fatalf("expected v=1 and r=p in pairing URI, got %q", inv.URI)
	}

	joinBody := map[string]any{
		"uri":   inv.URI,
		"name":  alias,
		"trust": trust,
	}
	if advertiseInitiatorEndpoint {
		joinBody["advertise_endpoint"] = initiator.App.BaseURL
	}
	jResp, jBody := initiator.DoJSON(t, http.MethodPost, "/v1/peers/join", initiator.App.APIToken, nil, joinBody)
	if jResp.StatusCode != http.StatusOK {
		t.Fatalf("join peer failed (%d): %s", jResp.StatusCode, jBody)
	}
	var joined struct {
		OK   bool `json:"ok"`
		Peer struct {
			ID string `json:"id"`
		} `json:"peer"`
	}
	if err := json.Unmarshal(jBody, &joined); err != nil || !joined.OK || joined.Peer.ID == "" {
		t.Fatalf("parse join response: %v (%s)", err, jBody)
	}

	waitUntil(t, 5*time.Second, fmt.Sprintf("%s<->%s tunnel online", initiator.Name, responder.Name), func() bool {
		return isPeerOnlineHTTP(t, initiator, alias) && isPeerOnlineHTTP(t, responder, initiator.Name)
	})
	return joined.Peer.ID
}

func isPeerOnlineHTTP(t *testing.T, node *testPeerNode, name string) bool {
	t.Helper()
	resp, body := node.DoJSON(t, http.MethodGet, "/v1/peers", node.App.APIToken, nil, nil)
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var list struct {
		Items []struct {
			Name      string `json:"name"`
			Status    string `json:"status"`
			Freshness string `json:"freshness"`
		} `json:"items"`
	}
	if json.Unmarshal(body, &list) != nil {
		return false
	}
	for _, p := range list.Items {
		if strings.EqualFold(p.Name, name) && p.Status == "online" && p.Freshness == "live" {
			return true
		}
	}
	return false
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

// TestDualServerPairingTamperedSignatureAndRevoke4401 verifies:
//   - Mutual Ed25519 pairing succeeds on v=1&r=p;
//   - Tampered Ed25519 signature on POST /v1/peers/exchange is rejected with 401
//     auth.pairing_invalid without consuming the pairing code;
//   - DELETE /v1/peers/:id increments trust_revision, kicks the live tunnel with
//     4401, and fail-closed trips pending peer_links + shadow delegation tasks.
func TestDualServerPairingTamperedSignatureAndRevoke4401(t *testing.T) {
	nodeA := startPeerTestNode(t, "node-a", "", 0)
	nodeB := startPeerTestNode(t, "node-b", "", 0)
	nodeA.SeedBotAndHomeSession(t, "lead")
	nodeB.SeedBotAndHomeSession(t, "worker")

	// 1. Issue invite on B and post a tampered Ed25519 signature to /v1/peers/exchange.
	invResp, invBody := nodeB.DoJSON(t, http.MethodPost, "/v1/peers/codes", nodeB.App.APIToken, nil, map[string]any{
		"endpoint": nodeB.App.BaseURL,
		"label":    "node-a",
	})
	if invResp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite failed (%d): %s", invResp.StatusCode, invBody)
	}
	var inv struct {
		URI string `json:"uri"`
	}
	_ = json.Unmarshal(invBody, &inv)
	parsed, err := pairing.ParseURI(inv.URI)
	if err != nil {
		t.Fatalf("ParseURI: %v", err)
	}

	tamperResp, tamperBody := nodeB.DoJSON(t, http.MethodPost, "/v1/peers/exchange", "", nil, map[string]any{
		"code":          parsed.Code,
		"server_id":     "srv_forged_peer",
		"server_name":   "forged",
		"public_key":    "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"challenge":     "0123456789abcdef0123456789abcdef",
		"inbound_token": "elp_forged_inbound_token_1234567890",
		"signature":     "invalid_tampered_signature_base64",
	})
	if tamperResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(tamperBody), "auth.pairing_invalid") {
		t.Fatalf("expected 401 auth.pairing_invalid on tampered signature, got %d: %s", tamperResp.StatusCode, tamperBody)
	}

	// 2. Genuine node A joins using the same unconsumed URI.
	jResp, jBody := nodeA.DoJSON(t, http.MethodPost, "/v1/peers/join", nodeA.App.APIToken, nil, map[string]any{
		"uri":   inv.URI,
		"name":  "peer-b",
		"trust": true,
	})
	if jResp.StatusCode != http.StatusOK {
		t.Fatalf("genuine join after tampered rejection failed (%d): %s", jResp.StatusCode, jBody)
	}
	var joined struct {
		Peer struct {
			ID string `json:"id"`
		} `json:"peer"`
	}
	_ = json.Unmarshal(jBody, &joined)

	waitUntil(t, 5*time.Second, "node-a<->node-b online", func() bool {
		return isPeerOnlineHTTP(t, nodeA, "peer-b") && isPeerOnlineHTTP(t, nodeB, "node-a")
	})

	// Allow node-a on B so delegation starts immediately into running state.
	allowResp, allowBody := nodeB.DoJSON(t, http.MethodPost, "/v1/peers/node-a/allowances", nodeB.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})
	if allowResp.StatusCode != http.StatusOK {
		t.Fatalf("allow node-a failed (%d): %s", allowResp.StatusCode, allowBody)
	}

	// 3. Start a cross-peer delegation from A -> B (dispatch_run=false so it stays running/in-flight).
	dResp, dBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "peer-b",
		"to":              "worker",
		"title":           "Pending before revoke",
		"dispatch_run":    false,
	})
	if dResp.StatusCode != http.StatusOK {
		t.Fatalf("delegate start failed (%d): %s", dResp.StatusCode, dBody)
	}
	var delStart struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(dBody, &delStart)

	// 4. Revoke peer-b on A -> kicks active WS with 4401 and fail-closed trips the pending task.
	revResp, revBody := nodeA.DoJSON(t, http.MethodDelete, "/v1/peers/"+joined.Peer.ID, nodeA.App.APIToken, nil, nil)
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke failed (%d): %s", revResp.StatusCode, revBody)
	}
	var rev struct {
		OK                bool  `json:"ok"`
		TrustRevision     int64 `json:"trust_revision"`
		KickedConnections int32 `json:"kicked_connections"`
		FailedLinks       int32 `json:"failed_links"`
	}
	_ = json.Unmarshal(revBody, &rev)
	if !rev.OK || rev.TrustRevision < 2 || rev.KickedConnections < 1 || rev.FailedLinks < 1 {
		t.Fatalf("unexpected revoke response: %+v (%s)", rev, revBody)
	}

	// Verify shadow task on A immediately failed closed.
	tRow, err := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
		Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(delStart.Task.ID)).First()
	if err != nil || tRow.Status != "failed" {
		t.Fatalf("expected shadow task failed closed after revoke, got row=%+v err=%v", tRow, err)
	}
	// Verify peer B sees the disconnect after 4401 kick.
	waitUntil(t, 3*time.Second, "node-b sees tunnel dropped after 4401 kick", func() bool {
		return !isPeerOnlineHTTP(t, nodeB, "node-a")
	})
}

// TestDualServerNATZeroInboundReverseMultiplexing verifies that when Node A
// pairs with Node B WITHOUT advertising an inbound endpoint (outbound-only NAT
// laptop), Node B can STILL initiate BOTH cross-peer mail AND cross-peer
// delegation back to Node A over that single full-duplex WebSocket tunnel, and
// Node A's Bot replies / finishes back to Node B.
func TestDualServerNATZeroInboundReverseMultiplexing(t *testing.T) {
	nodeA := startPeerTestNode(t, "laptop-nat", "", 0)
	nodeB := startPeerTestNode(t, "server-always-on", "", 0)
	nodeA.SeedBotAndHomeSession(t, "laptop-bot")
	nodeB.SeedBotAndHomeSession(t, "server-bot")

	// Laptop joins Server with advertiseInitiatorEndpoint=false and --trust=true.
	pairNodes(t, nodeA, nodeB, "always-on", true, false)

	// Confirm Server B stored endpoint=NULL for laptop-nat (zero inbound listener assumed).
	psAOnB, err := nodeB.App.DB.ReaderQuery.PairedServer.WithContext(context.Background()).
		Where(nodeB.App.DB.ReaderQuery.PairedServer.Name.Eq("laptop-nat")).First()
	if err != nil {
		t.Fatalf("lookup laptop-nat on B: %v", err)
	}
	if psAOnB.Endpoint != nil && *psAOnB.Endpoint != "" {
		t.Fatalf("expected nil endpoint for NAT laptop, got %q", *psAOnB.Endpoint)
	}

	// 1. Server B sends cross-peer mail BACK to NAT laptop A over the single outbound tunnel!
	mResp, mBody := nodeB.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": nodeB.SessionID,
		"on_peer":         "laptop-nat",
		"to":              "laptop-bot",
		"kind":            "question",
		"body":            "Can you hear me across NAT?",
	})
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("reverse mail over NAT tunnel failed (%d): %s", mResp.StatusCode, mBody)
	}

	// Verify laptop-bot received the message on Node A and replies via POST /v1/mail/reply.
	var inboundMsg *model.BotMessage
	waitUntil(t, 3*time.Second, "laptop-bot receives inbound mail", func() bool {
		msgs, _ := nodeA.App.DB.ReaderQuery.BotMessage.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.BotMessage.ToBotID.Eq(nodeA.BotID)).Find()
		for _, m := range msgs {
			if strings.Contains(m.PayloadJSON, "Can you hear me across NAT?") {
				inboundMsg = m
				return true
			}
		}
		return false
	})

	repResp, repBody := nodeA.DoJSON(t, http.MethodPost, "/v1/mail/reply", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"reply_to_msg_id": inboundMsg.ID,
		"body":            "Loud and clear across NAT!",
	})
	if repResp.StatusCode != http.StatusOK {
		t.Fatalf("laptop reply failed (%d): %s", repResp.StatusCode, repBody)
	}

	// Verify Server B receives the reverse mail reply cleanly.
	waitUntil(t, 4*time.Second, "server-bot receives reverse mail reply", func() bool {
		msgs, _ := nodeB.App.DB.ReaderQuery.BotMessage.WithContext(context.Background()).
			Where(
				nodeB.App.DB.ReaderQuery.BotMessage.ToBotID.Eq(nodeB.BotID),
				nodeB.App.DB.ReaderQuery.BotMessage.Kind.Eq("reply"),
			).Find()
		for _, m := range msgs {
			if strings.Contains(m.PayloadJSON, "Loud and clear across NAT!") {
				return true
			}
		}
		return false
	})

	// 2. Server B also starts a cross-peer delegation BACK onto NAT laptop A!
	dResp, dBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": nodeB.SessionID,
		"on_peer":         "laptop-nat",
		"to":              "laptop-bot",
		"title":           "Run NAT reverse task",
		"dispatch_run":    false,
	})
	if dResp.StatusCode != http.StatusOK {
		t.Fatalf("reverse delegate over NAT tunnel failed (%d): %s", dResp.StatusCode, dBody)
	}
	var delStart struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(dBody, &delStart)

	// Find inbound delegation task on laptop A and complete it via POST /v1/delegate/done.
	var remoteLink *model.PeerLink
	waitUntil(t, 3*time.Second, "laptop A has inbound delegation link", func() bool {
		l, err := nodeA.App.DB.ReaderQuery.PeerLink.WithContext(context.Background()).
			Where(
				nodeA.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"),
				nodeA.App.DB.ReaderQuery.PeerLink.Kind.Eq("delegate"),
			).First()
		if err == nil && l != nil && l.LocalRefID != "" {
			remoteLink = l
			return true
		}
		return false
	})

	doneResp, doneBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/done", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": *remoteLink.LocalSessionID,
		"task_id":         remoteLink.LocalRefID,
		"dispatch_id":     *remoteLink.LocalDispatchID,
		"status":          "completed",
		"summary":         "NAT reverse delegation succeeded",
	})
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("laptop delegate done failed (%d): %s", doneResp.StatusCode, doneBody)
	}

	// Verify Server B's shadow delegation converges to completed automatically!
	waitUntil(t, 4*time.Second, "server B shadow task completed", func() bool {
		row, err := nodeB.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
			Where(nodeB.App.DB.ReaderQuery.DelegationTask.ID.Eq(delStart.Task.ID)).First()
		return err == nil && row != nil && row.Status == "completed"
	})
}

// TestDualServerOfflineFastFailQueueLidSleepPoisonAndCrashRecovery verifies:
//   - Offline peer default Fast-Fail (503 host.unavailable);
//   - --queue-if-offline durable peer_outbox queueing + auto-delivery on reconnect;
//   - Mid-delegation disconnect -> offline completion in peer_outbox -> reconnect
//     effectively-once delivery waking initiator + single-conversation poison
//     message 'held' isolation not blocking sibling conversations;
//   - Offline stop_owed cancel replay on reconnect;
//   - Startup crash-orphan immediate failure recovery without waiting 3h.
func TestDualServerOfflineFastFailQueueLidSleepPoisonAndCrashRecovery(t *testing.T) {
	nodeA := startPeerTestNode(t, "node-init", "", 3*time.Hour)
	dirB := t.TempDir()
	nodeB := startPeerTestNode(t, "node-worker", dirB, 3*time.Hour)
	nodeA.SeedBotAndHomeSession(t, "coord")
	nodeB.SeedBotAndHomeSession(t, "builder")

	peerBID := pairNodes(t, nodeA, nodeB, "worker-box", true, true)
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/node-init/allowances", nodeB.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})

	// 1. Start two delegations: taskLive (will finish while disconnected) & taskCancel (will receive offline stop_owed cancel).
	d1Resp, d1Body := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "worker-box",
		"to":              "builder",
		"title":           "Task finishing during lid-sleep",
		"dispatch_run":    false,
	})
	if d1Resp.StatusCode != http.StatusOK {
		t.Fatalf("start task 1 failed (%d): %s", d1Resp.StatusCode, d1Body)
	}
	var task1 struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(d1Body, &task1)

	d2Resp, d2Body := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "worker-box",
		"to":              "builder",
		"title":           "Task cancelled offline stop_owed",
		"dispatch_run":    false,
	})
	if d2Resp.StatusCode != http.StatusOK {
		t.Fatalf("start task 2 failed (%d): %s", d2Resp.StatusCode, d2Body)
	}
	var task2 struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(d2Body, &task2)

	// Locate inbound link for task1 on B before simulating lid-sleep disconnect.
	var link1OnB *model.PeerLink
	waitUntil(t, 3*time.Second, "inbound link1 on B", func() bool {
		l, err := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(context.Background()).
			Where(
				nodeB.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"),
				nodeB.App.DB.ReaderQuery.PeerLink.RemoteRefID.Eq(task1.Task.ID),
			).First()
		if err == nil && l != nil {
			link1OnB = l
			return true
		}
		return false
	})

	// 2. Simulate lid-sleep network drop by stopping A's tunnel loop (without revoking!).
	nodeA.App.Peers.Transport().StopPeerLoop(peerBID, constants.WSCloseGoingAway, "simulated_lid_sleep")
	// Also drop B's side so both sides observe offline immediately.
	psAOnB, _ := nodeB.App.DB.ReaderQuery.PairedServer.WithContext(context.Background()).
		Where(nodeB.App.DB.ReaderQuery.PairedServer.Name.Eq("node-init")).First()
	nodeB.App.Peers.Transport().StopPeerLoop(psAOnB.ID, constants.WSCloseGoingAway, "simulated_lid_sleep")
	waitUntil(t, 3*time.Second, "node A observes worker-box offline", func() bool {
		return !isPeerOnlineHTTP(t, nodeA, "worker-box")
	})

	// 3. Offline Fast-Fail: mail send without --queue-if-offline MUST return 503 host.unavailable.
	ffResp, ffBody := nodeA.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "worker-box",
		"to":              "builder",
		"kind":            "handoff",
		"body":            "Should fast-fail",
	})
	if ffResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(ffBody), "host.unavailable") {
		t.Fatalf("expected 503 host.unavailable fast-fail, got %d: %s", ffResp.StatusCode, ffBody)
	}

	// 4. Offline --queue-if-offline: queues durably in peer_outbox.
	qResp, qBody := nodeA.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":      nodeA.BotID,
		"from_session_id":  nodeA.SessionID,
		"on_peer":          "worker-box",
		"to":               "builder",
		"kind":             "handoff",
		"body":             "Queued while sleeping",
		"queue_if_offline": true,
	})
	if qResp.StatusCode != http.StatusOK || !strings.Contains(string(qBody), "queued_offline") {
		t.Fatalf("expected 200 queued_offline, got %d: %s", qResp.StatusCode, qBody)
	}

	// 5. Inject a poison outbox message (origin_hop=2 -> permanent 403 policy_blocked)
	// on a separate conversation_key "conv_poison" to verify per-conversation held isolation.
	_ = nodeA.App.DB.WriteTx(context.Background(), func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := nodeA.App.Peers.EnqueueOutboxInTx(context.Background(), tx, peersvc.OutboxEnqueueInput{
			PeerID:          peerBID,
			ConversationKey: "conv_poison",
			RequestID:       "req_poison_hop2",
			Method:          "peer.mail.deliver",
			Payload: map[string]any{
				"request_id":        "req_poison_hop2",
				"initiator_link_id": "conv_poison",
				"initiator_msg_id":  "bmsg_poison",
				"origin_hop":        2,
				"from_bot_name":     "coord",
				"to":                "builder",
				"kind":              "handoff",
				"body":              "Poison hop 2",
			},
		}, time.Now().UTC())
		return nil, err
	})

	// 6. Offline cancel of task2 (without queue_if_offline) -> honestly returns 503 session.stop_unknown AND sets stop_owed=1!
	cResp, cBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/cancel", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"task_id":         task2.Task.ID,
		"reason":          "cancelled while peer sleeping",
	})
	if cResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(cBody), "session.stop_unknown") {
		t.Fatalf("expected 503 session.stop_unknown on offline cancel, got %d: %s", cResp.StatusCode, cBody)
	}
	link2OnA, _ := nodeA.App.DB.ReaderQuery.PeerLink.WithContext(context.Background()).
		Where(nodeA.App.DB.ReaderQuery.PeerLink.LocalRefID.Eq(task2.Task.ID)).First()
	if link2OnA == nil || link2OnA.StopOwed != 1 {
		t.Fatalf("expected stop_owed=1 persisted on link2, got %+v", link2OnA)
	}

	// 7. While still disconnected, worker B finishes task1 offline (atomic peer_outbox write!).
	doneResp, doneBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/done", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": *link1OnB.LocalSessionID,
		"task_id":         link1OnB.LocalRefID,
		"dispatch_id":     *link1OnB.LocalDispatchID,
		"status":          "completed",
		"summary":         "Completed offline during lid-sleep",
	})
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("offline delegate done on B failed (%d): %s", doneResp.StatusCode, doneBody)
	}

	// Verify A did NOT kill task1 during grace period (still running + freshness=unverifiable).
	t1Row, _ := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
		Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(task1.Task.ID)).First()
	if t1Row.Status != "running" {
		t.Fatalf("expected task1 still running within 3h lid-sleep grace, got %q", t1Row.Status)
	}

	// 8. Reconnect tunnel (simulating lid open within 3h grace window)!
	nodeA.App.Peers.Transport().EnsurePeerLoop(peerBID)
	waitUntil(t, 5*time.Second, "node A reconnected to worker-box", func() bool {
		return isPeerOnlineHTTP(t, nodeA, "worker-box")
	})

	// Verify ALL 4 reconnect recoveries converged automatically:
	// (a) task1 completed on A from B's peer_outbox!
	waitUntil(t, 5*time.Second, "task1 completed on A after reconnect", func() bool {
		row, err := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(task1.Task.ID)).First()
		return err == nil && row != nil && row.Status == "completed"
	})
	// (b) offline queued mail delivered to builder on B!
	waitUntil(t, 5*time.Second, "queued offline mail delivered to B", func() bool {
		msgs, _ := nodeB.App.DB.ReaderQuery.BotMessage.WithContext(context.Background()).
			Where(nodeB.App.DB.ReaderQuery.BotMessage.ToBotID.Eq(nodeB.BotID)).Find()
		for _, m := range msgs {
			if strings.Contains(m.PayloadJSON, "Queued while sleeping") {
				return true
			}
		}
		return false
	})
	// (c) poison message isolated to status='held' without blocking sibling queued mail!
	waitUntil(t, 5*time.Second, "poison message isolated to held state", func() bool {
		po, err := nodeA.App.DB.ReaderQuery.PeerOutbox.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.PeerOutbox.ConversationKey.Eq("conv_poison")).First()
		return err == nil && po != nil && po.Status == peersvc.OutboxStatusHeld && po.HeldReason != nil
	})
	// (d) stop_owed cancel replayed to B and converged task2 to cancelled + stop_owed=0!
	waitUntil(t, 5*time.Second, "stop_owed cancel converged task2 to cancelled", func() bool {
		row, err := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(task2.Task.ID)).First()
		lnk, lErr := nodeA.App.DB.ReaderQuery.PeerLink.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.PeerLink.LocalRefID.Eq(task2.Task.ID)).First()
		return err == nil && row.Status == "cancelled" && lErr == nil && lnk.StopOwed == 0
	})

	// 9. Crash/Restart orphan recovery: start task3 on B, stop B, restart B on same dataDir ->
	// B immediately emits deterministic restart-failure event so A fails task3 without waiting 3h!
	d3Resp, d3Body := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "worker-box",
		"to":              "builder",
		"title":           "Task active during B crash restart",
		"dispatch_run":    false,
	})
	if d3Resp.StatusCode != http.StatusOK {
		t.Fatalf("start task3 failed (%d): %s", d3Resp.StatusCode, d3Body)
	}
	var task3 struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(d3Body, &task3)

	// Stop B cleanly and bring up a restarted B on the exact same DataDir (SQLite DB + identity)!
	nodeB.Stop()
	nodeBRestarted := startPeerTestNode(t, "node-worker", dirB, 3*time.Hour)
	// Update B's endpoint on A (new ephemeral port) or let B dial A since A advertised its endpoint!
	waitUntil(t, 6*time.Second, "task3 immediately failed after B restart orphan recovery", func() bool {
		row, err := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(task3.Task.ID)).First()
		return err == nil && row != nil && row.Status == "failed" && row.ResultJSON != nil && strings.Contains(*row.ResultJSON, "restarted")
	})
	_ = nodeBRestarted
}

// TestDualServerPeerAskApprovalProxyFenceAndOneHopGuard verifies:
//   - Untrusted peer triggers plain-text sanitized kind="peer_ask" inbox card;
//   - RoleAgentRun (ert_*) cannot self-approve peer_ask (403 auth.host_token_required);
//   - Host approval with always_allow executes the deferred request and bypasses future asks;
//   - Operator X-Ello-Target-Peer proxies over the tunnel, while RoleAgentRun is blocked;
//   - 1-hop federation loop guard blocks A -> B -> C forwarding with 403 common.policy_blocked.
func TestDualServerPeerAskApprovalProxyFenceAndOneHopGuard(t *testing.T) {
	nodeA := startPeerTestNode(t, "node-alpha", "", 0)
	nodeB := startPeerTestNode(t, "node-beta", "", 0)
	nodeC := startPeerTestNode(t, "node-gamma", "", 0)

	nodeA.SeedBotAndHomeSession(t, "alpha-lead")
	nodeB.SeedBotAndHomeSession(t, "beta-dev")
	nodeC.SeedBotAndHomeSession(t, "gamma-qa")

	// Pair A <-> B WITHOUT --trust (so B defaults to policy="ask").
	pairNodes(t, nodeA, nodeB, "beta", false, true)
	// Pair B <-> C WITH --trust (for the 1-hop loop guard check).
	pairNodes(t, nodeB, nodeC, "gamma", true, true)
	_, _ = nodeC.DoJSON(t, http.MethodPost, "/v1/peers/node-beta/allowances", nodeC.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})

	// 1. Send cross-peer delegation from A -> B with Markdown/HTML injection in title/spec.
	dResp, dBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "beta",
		"to":              "beta-dev",
		"title":           "Check [Click Me](https://evil.test/steal)<script>alert(1)</script>",
		"spec":            map[string]any{"instruction": "Run <b>audit</b> via [link](https://phish.test)"},
		"dispatch_run":    false,
	})
	if dResp.StatusCode != http.StatusOK {
		t.Fatalf("delegate start awaiting peer_ask failed (%d): %s", dResp.StatusCode, dBody)
	}

	// Verify B created a sanitized kind="peer_ask" inbox card.
	inbResp, inbBody := nodeB.DoJSON(t, http.MethodGet, "/v1/inbox?kind=peer_ask&state=pending", nodeB.App.APIToken, nil, nil)
	if inbResp.StatusCode != http.StatusOK {
		t.Fatalf("list peer_ask inbox failed (%d): %s", inbResp.StatusCode, inbBody)
	}
	var inbList struct {
		Items []struct {
			ID      string `json:"id"`
			Kind    string `json:"kind"`
			Title   string `json:"title"`
			Summary string `json:"summary"`
		} `json:"items"`
	}
	_ = json.Unmarshal(inbBody, &inbList)
	if len(inbList.Items) != 1 {
		t.Fatalf("expected 1 pending peer_ask card on B, got %d (%s)", len(inbList.Items), inbBody)
	}
	card := inbList.Items[0]
	if strings.Contains(card.Title, "https://evil.test") || strings.Contains(card.Title, "<script>") ||
		strings.Contains(card.Summary, "https://phish.test") || strings.Contains(card.Summary, "<b>") {
		t.Fatalf("peer_ask card was not sanitized: title=%q summary=%q", card.Title, card.Summary)
	}

	// 2. Mint a RoleAgentRun (ert_*) token on B and verify it CANNOT self-approve peer_ask!
	agentToken, err := nodeB.App.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_agent_test_1",
		SessionID: nodeB.SessionID,
		BotID:     nodeB.BotID,
	}, time.Hour)
	if err != nil {
		t.Fatalf("issue agent token: %v", err)
	}
	selfApproveResp, selfApproveBody := nodeB.DoJSON(t, http.MethodPost, "/v1/inbox/"+card.ID+"/resolve", agentToken, nil, map[string]any{
		"kind":     "peer_ask",
		"decision": "allow",
	})
	if selfApproveResp.StatusCode != http.StatusForbidden || !strings.Contains(string(selfApproveBody), "auth.host_token_required") {
		t.Fatalf("expected 403 auth.host_token_required for RoleAgentRun peer_ask self-approval, got %d: %s", selfApproveResp.StatusCode, selfApproveBody)
	}

	// 3. Host approves peer_ask with always_allow -> executes deferred delegation on B!
	approveResp, approveBody := nodeB.DoJSON(t, http.MethodPost, "/v1/inbox/"+card.ID+"/resolve", nodeB.App.APIToken, nil, map[string]any{
		"kind":     "peer_ask",
		"decision": "always_allow",
	})
	if approveResp.StatusCode != http.StatusOK {
		t.Fatalf("host resolve peer_ask failed (%d): %s", approveResp.StatusCode, approveBody)
	}

	// Wait for deferred inbound delegation link on B to obtain its worker session & dispatch.
	var inboundOnB *model.PeerLink
	waitUntil(t, 4*time.Second, "deferred inbound delegation spawned on B", func() bool {
		l, err := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(context.Background()).
			Where(
				nodeB.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"),
				nodeB.App.DB.ReaderQuery.PeerLink.Kind.Eq("delegate"),
			).First()
		if err == nil && l != nil && l.LocalSessionID != nil && *l.LocalSessionID != "" {
			inboundOnB = l
			return true
		}
		return false
	})

	// 4. Subsequent request from A -> B now bypasses peer_ask automatically because of always_allow!
	m2Resp, m2Body := nodeA.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeA.BotID,
		"from_session_id": nodeA.SessionID,
		"on_peer":         "beta",
		"to":              "beta-dev",
		"kind":            "handoff",
		"body":            "Bypassed peer_ask via always_allow",
	})
	if m2Resp.StatusCode != http.StatusOK || strings.Contains(string(m2Body), "pending_approval") {
		t.Fatalf("expected direct delivery after always_allow, got %d: %s", m2Resp.StatusCode, m2Body)
	}

	// 5. 1-hop loop guard: the inbound session on B spawned by A CANNOT forward to C!
	hopResp, hopBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": *inboundOnB.LocalSessionID,
		"on_peer":         "gamma",
		"to":              "gamma-qa",
		"title":           "Forbidden second hop A -> B -> C",
		"dispatch_run":    false,
	})
	if hopResp.StatusCode != http.StatusForbidden || !strings.Contains(string(hopBody), "common.policy_blocked") {
		t.Fatalf("expected 403 common.policy_blocked for 2nd-hop A->B->C forwarding, got %d: %s", hopResp.StatusCode, hopBody)
	}

	// 6. Operator --target <peer> header proxies GET /v1/bots to B over tunnel,
	// while RoleAgentRun carrying X-Ello-Target-Peer is blocked with --on guidance!
	proxyResp, proxyBody := nodeA.DoJSON(t, http.MethodGet, "/v1/bots", nodeA.App.APIToken, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	}, nil)
	if proxyResp.StatusCode != http.StatusOK || !strings.Contains(string(proxyBody), "beta-dev") {
		t.Fatalf("expected operator X-Ello-Target-Peer proxy to return beta-dev, got %d: %s", proxyResp.StatusCode, proxyBody)
	}

	agentOnA, err := nodeA.App.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_agent_proxy_fence",
		SessionID: nodeA.SessionID,
		BotID:     nodeA.BotID,
	}, time.Hour)
	if err != nil {
		t.Fatalf("issue agent token on A: %v", err)
	}
	fenceResp, fenceBody := nodeA.DoJSON(t, http.MethodGet, "/v1/bots", agentOnA, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	}, nil)
	if fenceResp.StatusCode != http.StatusForbidden || !strings.Contains(string(fenceBody), "auth.host_token_required") || !strings.Contains(string(fenceBody), "--on beta") {
		t.Fatalf("expected 403 auth.host_token_required with --on beta guidance, got %d: %s", fenceResp.StatusCode, fenceBody)
	}
}
