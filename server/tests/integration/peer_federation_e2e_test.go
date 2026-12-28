package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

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

	// Wait until /healthz responds 200 OK using a bounded-timeout HTTP client.
	healthCli := &http.Client{Timeout: 2 * time.Second}
	waitUntil(t, 5*time.Second, fmt.Sprintf("%s /healthz ready", name), func() bool {
		req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, inst.BaseURL+"/healthz", nil)
		if reqErr != nil {
			return false
		}
		resp, err := healthCli.Do(req)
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

	// 5. 1-hop loop guard:
	// (a) The inbound delegation session on B spawned by A CANNOT forward to C.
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

	// (b) A local child delegation spawned by the inbound delegation session on B
	// MUST ALSO be blocked from forwarding onto C.
	childResp, childBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": *inboundOnB.LocalSessionID,
		"to":              "beta-dev",
		"title":           "Local child task under inbound peer delegation",
		"dispatch_run":    false,
	})
	if childResp.StatusCode != http.StatusOK {
		t.Fatalf("local child delegate under inbound session failed (%d): %s", childResp.StatusCode, childBody)
	}
	var childStarted struct {
		Task struct {
			AssignedSessionID string `json:"assigned_session_id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(childBody, &childStarted)
	childHopResp, childHopBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": childStarted.Task.AssignedSessionID,
		"on_peer":         "gamma",
		"to":              "gamma-qa",
		"title":           "Forbidden transitive child hop A -> B(child) -> C",
		"dispatch_run":    false,
	})
	if childHopResp.StatusCode != http.StatusForbidden || !strings.Contains(string(childHopBody), "common.policy_blocked") {
		t.Fatalf("expected 403 common.policy_blocked for transitive child delegation hop, got %d: %s", childHopResp.StatusCode, childHopBody)
	}

	// (c) Persistent Home Session on B (even after receiving inbound cross-peer
	// mail m2Resp from A!) MUST NOT be locked and can initiate fresh 1-hop mail to C!
	homeHopResp, homeHopBody := nodeB.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     nodeB.BotID,
		"from_session_id": nodeB.SessionID,
		"on_peer":         "gamma",
		"to":              "gamma-qa",
		"kind":            "handoff",
		"body":            "Fresh 1-hop mail from Home Session after prior inbound mail",
	})
	if homeHopResp.StatusCode != http.StatusOK {
		t.Fatalf("Home Session must remain unlocked for new 1-hop --on <peer> mail, got %d: %s", homeHopResp.StatusCode, homeHopBody)
	}

	// 6. Operator --target <peer> proxy security hardening:
	// (a) Bot-scoped always_allow on beta-dev MUST NOT grant host-wide --target proxy!
	untrustedProxyResp, untrustedProxyBody := nodeA.DoJSON(t, http.MethodGet, "/v1/bots", nodeA.App.APIToken, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	}, nil)
	if untrustedProxyResp.StatusCode != http.StatusForbidden || !strings.Contains(string(untrustedProxyBody), "auth.forbidden") {
		t.Fatalf("expected 403 auth.forbidden for --target proxy without global always_allow, got %d: %s", untrustedProxyResp.StatusCode, untrustedProxyBody)
	}

	// (b) Grant global "*" always_allow on B for A -> GET /v1/bots succeeds!
	grantResp, grantBody := nodeB.DoJSON(t, http.MethodPost, "/v1/peers/node-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})
	if grantResp.StatusCode != http.StatusOK {
		t.Fatalf("grant global always_allow on B failed (%d): %s", grantResp.StatusCode, grantBody)
	}
	proxyResp, proxyBody := nodeA.DoJSON(t, http.MethodGet, "/v1/bots", nodeA.App.APIToken, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	}, nil)
	if proxyResp.StatusCode != http.StatusOK || !strings.Contains(string(proxyBody), "beta-dev") {
		t.Fatalf("expected operator X-Ello-Target-Peer proxy to return beta-dev, got %d: %s", proxyResp.StatusCode, proxyBody)
	}

	// (c) Denylisted sensitive paths and traversal attempts MUST STILL fail 403
	// even after global always_allow (blocking self-approval of inbox/peer_ask!).
	for _, forbiddenPath := range []string{
		"/v1/inbox",
		"/v1/inbox/" + card.ID + "/resolve",
		"/v1/approvals",
		"/v1/approvals/" + card.ID + "/resolve",
		"/v1/peers",
		"/v1/pairing/codes",
		"/v1/devices",
		"/v1/settings",
		"/v1/bots/../inbox",
		"/v1/%69nbox",
		"/v1/bots/%2e%2e/settings",
	} {
		fResp, fBody := nodeA.DoJSON(t, http.MethodGet, forbiddenPath, nodeA.App.APIToken, map[string]string{
			peersvc.TargetPeerHeader: "beta",
		}, nil)
		if fResp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for denylisted/traversal proxy path %q, got %d: %s", forbiddenPath, fResp.StatusCode, fBody)
		}
	}

	// (d) Read-only ui_client token (api:read without api:write) can proxy GET
	// but MUST be rejected with 403 auth.forbidden when proxying POST!
	roCodeResp, roCodeBody := nodeA.DoJSON(t, http.MethodPost, "/v1/pairing/codes", nodeA.App.APIToken, nil, map[string]any{
		"role": "ui_client",
	})
	if roCodeResp.StatusCode != http.StatusCreated {
		t.Fatalf("create read-only ui_client code failed (%d): %s", roCodeResp.StatusCode, roCodeBody)
	}
	var roCode struct {
		PairID string `json:"pair_id"`
		URI    string `json:"uri"`
	}
	_ = json.Unmarshal(roCodeBody, &roCode)
	if _, err := nodeA.App.DB.WriterQuery.PairingSession.WithContext(context.Background()).
		Where(nodeA.App.DB.WriterQuery.PairingSession.ID.Eq(roCode.PairID)).
		Update(nodeA.App.DB.WriterQuery.PairingSession.ScopesJSON, `["api:read"]`); err != nil {
		t.Fatalf("narrow pairing session scopes to api:read: %v", err)
	}
	roParsed, err := pairing.ParseURI(roCode.URI)
	if err != nil {
		t.Fatalf("ParseURI roCode: %v", err)
	}
	roExResp, roExBody := nodeA.DoJSON(t, http.MethodPost, "/v1/pairing/exchange", "", nil, map[string]any{
		"code":        roParsed.Code,
		"challenge":   pairing.B64URLEncodeNoPad([]byte("ro-proxy-chal-01")),
		"device_name": "ReadOnly UI",
		"platform":    "macos",
	})
	if roExResp.StatusCode != http.StatusOK {
		t.Fatalf("exchange read-only ui_client failed (%d): %s", roExResp.StatusCode, roExBody)
	}
	var roEx struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
	}
	_ = json.Unmarshal(roExBody, &roEx)
	roGetResp, roGetBody := nodeA.DoJSON(t, http.MethodGet, "/v1/bots", roEx.DeviceToken, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	}, nil)
	if roGetResp.StatusCode != http.StatusOK {
		t.Fatalf("read-only ui_client GET proxy should succeed, got %d: %s", roGetResp.StatusCode, roGetBody)
	}
	roPostResp, roPostBody := nodeA.DoJSON(t, http.MethodPost, "/v1/bots", roEx.DeviceToken, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	}, map[string]any{"name": "should-fail"})
	if roPostResp.StatusCode != http.StatusForbidden || !strings.Contains(string(roPostBody), "auth.forbidden") {
		t.Fatalf("read-only ui_client POST proxy must be rejected 403 auth.forbidden, got %d: %s", roPostResp.StatusCode, roPostBody)
	}

	// (e) RoleAgentRun (ert_*) is blocked on BOTH X-Ello-Target-Peer AND POST /v1/peers/exchange!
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
	exAgentResp, exAgentBody := nodeB.DoJSON(t, http.MethodPost, "/v1/peers/exchange", agentToken, nil, map[string]any{
		"code": "AAAAAAAAAAAAAAAAAAAAAA",
	})
	if exAgentResp.StatusCode != http.StatusForbidden || !strings.Contains(string(exAgentBody), "auth.host_token_required") {
		t.Fatalf("expected 403 auth.host_token_required for RoleAgentRun POST /v1/peers/exchange, got %d: %s", exAgentResp.StatusCode, exAgentBody)
	}
}

// TestDualServerFollowupIDORBatchAndRevokeRepairFlow verifies Round-1 fixes:
//   - Cross-peer delegate start -> followup -> complete without FK errors;
//   - RoleAgentRun cross-bot IDOR blocked on status/followup/cancel;
//   - Batch delegation items[].on_peer routes cross-peer items to target peer;
//   - WS tunnel handshake rejects trust_revision <= 0 with 4401;
//   - Revoke -> reverse re-pair converges identical trust_revision on both ends,
//     cleans up exited dial workers, and restores NAT bidirectional RPC;
//   - Revoked peer's pending peer_ask card cannot be approved.
func TestDualServerFollowupIDORBatchAndRevokeRepairFlow(t *testing.T) {
	nodeA := startPeerTestNode(t, "nat-laptop", "", 0)
	nodeB := startPeerTestNode(t, "win-alwayson", "", 0)

	leadBotID, leadSessID := nodeA.SeedBotAndHomeSession(t, "alpha-lead")
	workerBotID, _ := nodeB.SeedBotAndHomeSession(t, "worker-bot")

	// Seed a second unrelated Bot on A to test RoleAgentRun cross-bot IDOR.
	intResp, intBody := nodeA.DoJSON(t, http.MethodPost, "/v1/bots", nodeA.App.APIToken, nil, map[string]any{
		"name":                    "intruder-bot",
		"role":                    "unrelated bot",
		"default_harness_id":      "native",
		"default_permission_mode": "accept_edits",
	})
	if intResp.StatusCode != http.StatusCreated && intResp.StatusCode != http.StatusOK {
		t.Fatalf("create intruder-bot failed (%d): %s", intResp.StatusCode, intBody)
	}
	var intruder struct {
		ID            string `json:"id"`
		HomeSessionID string `json:"home_session_id"`
	}
	_ = json.Unmarshal(intBody, &intruder)

	// Pair NAT laptop A (no advertised endpoint) -> always-on B with mutual trust.
	pairNodes(t, nodeA, nodeB, "worker", true, false)
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/nat-laptop/allowances", nodeB.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})

	// 1. Cross-peer delegate start -> followup -> complete (zero SQLite FK violation).
	startResp, startBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     leadBotID,
		"from_session_id": leadSessID,
		"on_peer":         "worker",
		"to":              "worker-bot",
		"title":           "Initial task before followup",
		"dispatch_run":    false,
	})
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("start delegate failed (%d): %s", startResp.StatusCode, startBody)
	}
	var started struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(startBody, &started)

	fuResp, fuBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/followup", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     leadBotID,
		"from_session_id": leadSessID,
		"task_id":         started.Task.ID,
		"on_peer":         "worker",
		"instruction":     "Apply follow-up verification step",
		"dispatch_run":    false,
	})
	if fuResp.StatusCode != http.StatusOK {
		t.Fatalf("cross-peer delegate followup failed (%d): %s", fuResp.StatusCode, fuBody)
	}

	// Verify remote B created dispatch attempt=2 with a FK-valid handoff message,
	// then complete that dispatch and verify completion propagates back to A.
	var inboundLink *model.PeerLink
	waitUntil(t, 4*time.Second, "inbound followup link updated on B", func() bool {
		l, err := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(context.Background()).
			Where(
				nodeB.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"),
				nodeB.App.DB.ReaderQuery.PeerLink.Kind.Eq("delegate"),
				nodeB.App.DB.ReaderQuery.PeerLink.RemoteRefID.Eq(started.Task.ID),
			).First()
		if err != nil || l == nil || l.LocalDispatchID == nil {
			return false
		}
		d, dErr := nodeB.App.DB.ReaderQuery.DelegationDispatch.WithContext(context.Background()).
			Where(nodeB.App.DB.ReaderQuery.DelegationDispatch.ID.Eq(*l.LocalDispatchID)).First()
		if dErr == nil && d != nil && d.Attempt == 2 {
			inboundLink = l
			return true
		}
		return false
	})

	doneResp, doneBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/done", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     workerBotID,
		"from_session_id": *inboundLink.LocalSessionID,
		"task_id":         inboundLink.LocalRefID,
		"dispatch_id":     *inboundLink.LocalDispatchID,
		"status":          "completed",
		"summary":         "Followup completed cleanly",
	})
	if doneResp.StatusCode != http.StatusOK {
		t.Fatalf("complete followup dispatch on B failed (%d): %s", doneResp.StatusCode, doneBody)
	}
	waitUntil(t, 4*time.Second, "shadow task completed on A after followup", func() bool {
		tr, err := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(context.Background()).
			Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(started.Task.ID)).First()
		return err == nil && tr != nil && tr.Status == "completed"
	})

	// 2. RoleAgentRun cross-bot IDOR checks on status/followup/cancel.
	s2Resp, s2Body := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     leadBotID,
		"from_session_id": leadSessID,
		"on_peer":         "worker",
		"to":              "worker-bot",
		"title":           "Lead private cross-peer task",
		"dispatch_run":    false,
	})
	if s2Resp.StatusCode != http.StatusOK {
		t.Fatalf("start private task failed (%d): %s", s2Resp.StatusCode, s2Body)
	}
	var privTask struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(s2Body, &privTask)

	intruderTok, err := nodeA.App.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_intruder_idor",
		SessionID: intruder.HomeSessionID,
		BotID:     intruder.ID,
	}, time.Hour)
	if err != nil {
		t.Fatalf("issue intruder run token: %v", err)
	}
	// Single-task status lookup by another Bot's RoleAgentRun -> 403 auth.forbidden.
	idorStatusResp, idorStatusBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/status", intruderTok, nil, map[string]any{
		"on_peer": "worker",
		"task_id": privTask.Task.ID,
	})
	if idorStatusResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-bot RoleAgentRun status(task_id), got %d: %s", idorStatusResp.StatusCode, idorStatusBody)
	}
	// List status by another Bot's RoleAgentRun -> 200 with 0 tasks (no cross-bot leak).
	idorListResp, idorListBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/status", intruderTok, nil, map[string]any{
		"on_peer": "worker",
	})
	if idorListResp.StatusCode != http.StatusOK || strings.Contains(string(idorListBody), privTask.Task.ID) {
		t.Fatalf("expected filtered empty list for intruder status, got %d: %s", idorListResp.StatusCode, idorListBody)
	}
	// Followup and Cancel by another Bot's RoleAgentRun -> 403 auth.forbidden.
	idorFuResp, idorFuBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/followup", intruderTok, nil, map[string]any{
		"task_id":     privTask.Task.ID,
		"on_peer":     "worker",
		"instruction": "Hijack attempt",
	})
	if idorFuResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-bot RoleAgentRun followup, got %d: %s", idorFuResp.StatusCode, idorFuBody)
	}
	idorCancelResp, idorCancelBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/cancel", intruderTok, nil, map[string]any{
		"task_id": privTask.Task.ID,
		"on_peer": "worker",
	})
	if idorCancelResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-bot RoleAgentRun cancel, got %d: %s", idorCancelResp.StatusCode, idorCancelBody)
	}

	// 3. Batch delegation items[].on_peer routes remote item to peer B and local item to A.
	batchResp, batchBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     leadBotID,
		"from_session_id": leadSessID,
		"dispatch_run":    false,
		"items": []map[string]any{
			{"on_peer": "worker", "to": "worker-bot", "title": "Batch remote item"},
			{"to": "alpha-lead", "title": "Batch local item"},
		},
	})
	if batchResp.StatusCode != http.StatusOK {
		t.Fatalf("mixed batch delegation failed (%d): %s", batchResp.StatusCode, batchBody)
	}
	var batchOut struct {
		SwarmID string `json:"swarm_id"`
		Items   []struct {
			Task struct {
				ID      string  `json:"id"`
				SwarmID string  `json:"swarm_id"`
				PeerID  *string `json:"peer_id"`
			} `json:"task"`
		} `json:"items"`
	}
	_ = json.Unmarshal(batchBody, &batchOut)
	if len(batchOut.Items) != 2 || batchOut.Items[0].Task.PeerID == nil || *batchOut.Items[0].Task.PeerID == "" ||
		batchOut.Items[1].Task.PeerID != nil || batchOut.Items[0].Task.SwarmID != batchOut.Items[1].Task.SwarmID {
		t.Fatalf("unexpected mixed batch delegation result: %s", batchBody)
	}

	// 4. WS tunnel handshake MUST reject trust_revision=0 with 4401!
	rawPeerOnB, err := nodeB.App.DB.ReaderQuery.PairedServer.WithContext(context.Background()).
		Where(nodeB.App.DB.ReaderQuery.PairedServer.Name.Eq("nat-laptop")).First()
	if err != nil {
		t.Fatalf("lookup nat-laptop on B: %v", err)
	}
	rawPeerOnA, err := nodeA.App.DB.ReaderQuery.PairedServer.WithContext(context.Background()).
		Where(nodeA.App.DB.ReaderQuery.PairedServer.Name.Eq("worker")).First()
	if err != nil {
		t.Fatalf("lookup worker on A: %v", err)
	}
	serverIDA := rawPeerOnB.ServerID
	serverIDB := rawPeerOnA.ServerID

	probePub, probePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate probe ed25519 key: %v", err)
	}
	probeFP, err := pairing.ComputePublicKeyFingerprint(probePub)
	if err != nil {
		t.Fatalf("compute probe fingerprint: %v", err)
	}
	// Dial B's /v1/peers/tunnel directly with valid bearer token + valid Ed25519
	// signature, but trust_revision=0 -> B MUST fail-closed with 4401!
	zeroTok := "ept_zero_trust_revision_probe_token_0123456789"
	nowISO := dal.FormatISO(time.Now().UTC())
	if err := nodeB.App.DB.WriterQuery.PairedServer.WithContext(context.Background()).Create(&model.PairedServer{
		ID:               "psrv_zero_rev_probe",
		ServerID:         "srv_zero_rev_probe",
		Name:             "zero-probe",
		PublicKey:        pairing.B64URLEncodeNoPad(probePub),
		Fingerprint:      probeFP,
		TransportHint:    "direct",
		InboundTokenHash: peersvc.ComputePeerTokenHash(zeroTok),
		TrustRevision:    1,
		CapabilitiesJSON: `["peer"]`,
		CachedBotsJSON:   `[]`,
		CreatedAt:        nowISO,
		UpdatedAt:        nowISO,
	}); err != nil {
		t.Fatalf("seed zero-rev probe peer: %v", err)
	}
	wsURL := "ws" + strings.TrimPrefix(nodeB.App.BaseURL, "http") + "/v1/peers/tunnel"
	hdr := http.Header{
		"Authorization":         []string{"Bearer " + zeroTok},
		"X-Ello-Peer-Server-ID": []string{"srv_zero_rev_probe"},
	}
	wsConn, wsResp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if wsResp != nil && wsResp.Body != nil {
		_ = wsResp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial ws probe: %v", err)
	}
	nonce, _ := peersvc.GenerateChallenge128()
	tsMS := time.Now().UTC().UnixMilli()
	zeroSig := pairing.SignPeerTunnelHello(probePriv, "srv_zero_rev_probe", serverIDB, 0, tsMS, nonce)
	helloPayload, _ := json.Marshal(peersvc.TunnelHelloPayload{
		DialerServerID:  "srv_zero_rev_probe",
		TargetServerID:  serverIDB,
		TrustRevision:   0,
		TimestampUnixMS: tsMS,
		DialerNonce:     nonce,
		Signature:       zeroSig,
	})
	_ = wsConn.WriteJSON(peersvc.TunnelFrame{
		Type:      peersvc.FrameTypeHello,
		TrustRev:  0,
		Timestamp: tsMS,
		Payload:   helloPayload,
	})
	_, _, readErr := wsConn.ReadMessage()
	_ = wsConn.Close()
	if !websocket.IsCloseError(readErr, constants.WSCloseDeviceRevoked) && (readErr == nil || !strings.Contains(readErr.Error(), "4401")) {
		t.Fatalf("expected WS 4401 close for trust_revision=0, got %v", readErr)
	}

	// 5. Revoke on B (bumping B's rev to 2 while NAT laptop A is at rev 1),
	// verify A's outbound worker exits cleanly without leaving a zombie entry,
	// then re-pair from A using a fresh invite from B -> both MUST converge to
	// identical trust_revision=3 and restore bidirectional RPC over NAT!
	revResp, revBody := nodeB.DoJSON(t, http.MethodDelete, "/v1/peers/"+rawPeerOnB.ID, nodeB.App.APIToken, nil, nil)
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke nat-laptop on B failed (%d): %s", revResp.StatusCode, revBody)
	}
	waitUntil(t, 4*time.Second, "NAT laptop tunnel drops after B revokes", func() bool {
		resp, body := nodeA.DoJSON(t, http.MethodGet, "/v1/peers", nodeA.App.APIToken, nil, nil)
		return resp.StatusCode == http.StatusOK && strings.Contains(string(body), `"status":"offline"`)
	})
	// Re-pair: B issues fresh invite, NAT laptop A joins again (still no endpoint!).
	pairNodes(t, nodeA, nodeB, "worker", true, false)

	afterA, err := nodeA.App.DB.ReaderQuery.PairedServer.WithContext(context.Background()).
		Where(nodeA.App.DB.ReaderQuery.PairedServer.ServerID.Eq(serverIDB)).First()
	if err != nil {
		t.Fatalf("reload A peer after re-pair: %v", err)
	}
	afterB, err := nodeB.App.DB.ReaderQuery.PairedServer.WithContext(context.Background()).
		Where(nodeB.App.DB.ReaderQuery.PairedServer.ServerID.Eq(serverIDA)).First()
	if err != nil {
		t.Fatalf("reload B peer after re-pair: %v", err)
	}
	if afterA.TrustRevision != afterB.TrustRevision || afterA.TrustRevision < 3 {
		t.Fatalf("expected symmetric trust_revision >= 3 after revoke+repair, got A=%d B=%d", afterA.TrustRevision, afterB.TrustRevision)
	}

	// Verify bidirectional RPC works over the re-established NAT tunnel (both A->B and B->A)!
	mABResp, mABBody := nodeA.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     leadBotID,
		"from_session_id": leadSessID,
		"on_peer":         "worker",
		"to":              "worker-bot",
		"kind":            "handoff",
		"body":            "Post-repair A->B mail",
	})
	if mABResp.StatusCode != http.StatusOK {
		t.Fatalf("post-repair A->B mail failed (%d): %s", mABResp.StatusCode, mABBody)
	}
	mBAResp, mBABody := nodeB.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     workerBotID,
		"from_session_id": nodeB.SessionID,
		"on_peer":         "nat-laptop",
		"to":              "alpha-lead",
		"kind":            "handoff",
		"body":            "Post-repair reverse B->A NAT mail",
	})
	if mBAResp.StatusCode != http.StatusOK {
		t.Fatalf("post-repair reverse B->A NAT mail failed (%d): %s", mBAResp.StatusCode, mBABody)
	}

	// 6. Revoked peer's pending peer_ask card MUST NOT be approvable.
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/"+afterB.ID+"/allowances", nodeB.App.APIToken, nil, map[string]any{
		"policy": "ask",
	})
	askResp, askBody := nodeA.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     leadBotID,
		"from_session_id": leadSessID,
		"on_peer":         "worker",
		"to":              "worker-bot",
		"kind":            "handoff",
		"body":            "Needs peer_ask before revoke",
	})
	if askResp.StatusCode != http.StatusOK {
		t.Fatalf("send peer_ask mail failed (%d): %s", askResp.StatusCode, askBody)
	}
	inbResp, inbBody := nodeB.DoJSON(t, http.MethodGet, "/v1/inbox?kind=peer_ask&state=pending", nodeB.App.APIToken, nil, nil)
	if inbResp.StatusCode != http.StatusOK {
		t.Fatalf("list peer_ask inbox failed (%d): %s", inbResp.StatusCode, inbBody)
	}
	var pendingCards struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	_ = json.Unmarshal(inbBody, &pendingCards)
	if len(pendingCards.Items) == 0 {
		t.Fatalf("expected pending peer_ask card on B, got %s", inbBody)
	}
	cardID := pendingCards.Items[0].ID

	// Revoke peer on B -> card cannot be approved (403 or already cancelled, never approved!).
	_, _ = nodeB.DoJSON(t, http.MethodDelete, "/v1/peers/"+afterB.ID, nodeB.App.APIToken, nil, nil)
	resResp, resBody := nodeB.DoJSON(t, http.MethodPost, "/v1/inbox/"+cardID+"/resolve", nodeB.App.APIToken, nil, map[string]any{
		"kind":     "peer_ask",
		"decision": "always_allow",
	})
	if resResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 auth.forbidden resolving peer_ask of revoked peer, got %d: %s", resResp.StatusCode, resBody)
	}
	inbRow, err := nodeB.App.DB.ReaderQuery.InboxItem.WithContext(context.Background()).
		Where(nodeB.App.DB.ReaderQuery.InboxItem.ID.Eq(cardID)).First()
	if err != nil || inbRow.State == "resolved" {
		t.Fatalf("revoked peer_ask inbox card must not become resolved/approved: row=%+v err=%v", inbRow, err)
	}
}

// sendRawHTTPWire sends an HTTP/1.1 request with an exact un-normalized request
// target (preserving multi-layer %25 encoding and uppercase /V1/ paths) so Go's
// net/http client never cleans or re-encodes the target before Hertz parses it.
func sendRawHTTPWire(t *testing.T, baseURL, method, rawTarget, bearerToken string, extraHeaders map[string]string) (int, string) {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse baseURL %q: %v", baseURL, err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 3*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", u.Host, err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "%s %s HTTP/1.1\r\n", method, rawTarget)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", u.Host)
	fmt.Fprintf(&reqBuf, "Connection: close\r\n")
	if bearerToken != "" {
		fmt.Fprintf(&reqBuf, "Authorization: Bearer %s\r\n", bearerToken)
	}
	for k, v := range extraHeaders {
		fmt.Fprintf(&reqBuf, "%s: %s\r\n", k, v)
	}
	reqBuf.WriteString("\r\n")
	if _, err := io.WriteString(conn, reqBuf.String()); err != nil {
		t.Fatalf("write raw HTTP request: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		t.Fatalf("read raw HTTP response for %s %s: %v", method, rawTarget, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// TestMultiServerRound2RedTeamSecurityAndDistributedBoundaries exercises all 5
// Round-2 red-team blockers plus batch atomic offline pre-check over real
// dual/triple ello-server instances, SQLite WAL pools, and WebSocket tunnels:
//  1. Multi-layer %25 URL encoding over raw HTTP & direct WS peer.proxy.http
//     plus /V1/Auth/stream-ticket, /v1/auth/*, /v1/events/stream, /v1/hosts,
//     /v1/connectors, /v1/ws denylist enforcement;
//  2. Inbound delegate followup peer_allowances enforcement (blocking switch
//     to deny/ask Bots and blocking continuation after downgrade to deny);
//  3. Offline stop_owed=1 cancel racing against offline remote completed
//     preserves completed + ResultJSON on both ends with stop_owed==0;
//  4. StatusDelegateOnPeer SQL-pushed RoleAgentRun pagination (no empty page
//     when sibling Bots create newer tasks beyond limit);
//  5. Triple-server A -> B(S1) -> local mail --new-session(S2) -> --on C
//     1-hop trampoline bypass blocked with 403 common.policy_blocked;
//  6. Mixed batch delegation atomic offline pre-check (503, zero dirty tasks).
func TestMultiServerRound2RedTeamSecurityAndDistributedBoundaries(t *testing.T) {
	ctx := context.Background()
	nodeA := startPeerTestNode(t, "rt-alpha", "", 3*time.Hour)
	nodeB := startPeerTestNode(t, "rt-beta", "", 3*time.Hour)
	nodeC := startPeerTestNode(t, "rt-gamma", "", 3*time.Hour)

	botA1, sessA1 := nodeA.SeedBotAndHomeSession(t, "bot-a1")
	botBAllowed, _ := nodeB.SeedBotAndHomeSession(t, "allowed-bot")
	nodeC.SeedBotAndHomeSession(t, "gamma-bot")

	createBot := func(n *testPeerNode, name string) (string, string) {
		t.Helper()
		resp, body := n.DoJSON(t, http.MethodPost, "/v1/bots", n.App.APIToken, nil, map[string]any{
			"name":                    name,
			"role":                    "test bot",
			"default_harness_id":      "native",
			"default_permission_mode": "accept_edits",
		})
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
			t.Fatalf("create bot %s on %s failed (%d): %s", name, n.Name, resp.StatusCode, body)
		}
		var out struct {
			ID            string `json:"id"`
			HomeSessionID string `json:"home_session_id"`
		}
		_ = json.Unmarshal(body, &out)
		return out.ID, out.HomeSessionID
	}

	botA2, sessA2 := createBot(nodeA, "bot-a2")
	botBDenied, _ := createBot(nodeB, "denied-bot")
	botBGuarded, _ := createBot(nodeB, "guarded-bot")
	botBLocal2, _ := createBot(nodeB, "beta-local2")

	// Pair A <-> B and B <-> C.
	peerBOnA := pairNodes(t, nodeA, nodeB, "beta", true, true)
	peerCOnB := pairNodes(t, nodeB, nodeC, "gamma", true, true)

	// Grant global "*" always_allow on B for A so we test proxy denylist &
	// per-bot deny/ask overrides strictly against a globally trusted peer.
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/rt-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})
	_, _ = nodeC.DoJSON(t, http.MethodPost, "/v1/peers/rt-beta/allowances", nodeC.App.APIToken, nil, map[string]any{
		"policy": "always_allow",
	})

	// =========================================================================
	// 1. Blocker #1: Multi-layer %25 encoding (HTTP + direct WS) & denylist
	// =========================================================================
	httpProbes := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/v1/%2525252569nbox"},
		{http.MethodPost, "/v1/%2525252570airing/codes"},
		{http.MethodGet, "/v1/%252569nbox/inb_1/resolve"},
		{http.MethodPost, "/V1/Auth/stream-ticket"},
		{http.MethodPost, "/v1/Auth/stream-ticket"},
		{http.MethodPost, "/v1/auth/stream-ticket"},
		{http.MethodGet, "/v1/events/stream?cursor=0"},
		{http.MethodGet, "/v1/ws"},
		{http.MethodGet, "/v1/hosts"},
		{http.MethodGet, "/v1/connectors"},
	}
	for _, p := range httpProbes {
		code, body := sendRawHTTPWire(t, nodeA.App.BaseURL, p.method, p.target, nodeA.App.APIToken, map[string]string{
			peersvc.TargetPeerHeader: "beta",
		})
		if code != http.StatusForbidden && code != http.StatusBadRequest {
			t.Fatalf("raw HTTP probe %s %s MUST be blocked (400/403), got %d: %s", p.method, p.target, code, body)
		}
	}
	// Verify legitimate /v1/bots proxy still succeeds cleanly.
	okCode, okBody := sendRawHTTPWire(t, nodeA.App.BaseURL, http.MethodGet, "/v1/bots", nodeA.App.APIToken, map[string]string{
		peersvc.TargetPeerHeader: "beta",
	})
	if okCode != http.StatusOK || !strings.Contains(okBody, "allowed-bot") {
		t.Fatalf("expected legitimate /v1/bots proxy 200 OK, got %d: %s", okCode, okBody)
	}
	// Direct WS peer.proxy.http frame with 3-layer %25 encoding & /v1/auth/stream-ticket
	// (bypassing initiator TargetProxyMiddleware to prove target-side defense-in-depth).
	for _, wsPath := range []string{
		"/v1/%252569nbox",
		"/v1/%252570airing/codes",
		"/V1/Auth/stream-ticket",
		"/v1/auth/stream-ticket",
	} {
		rawReq, _ := json.Marshal(map[string]any{
			"method": http.MethodPost,
			"path":   wsPath,
		})
		_, rpcErr := nodeA.App.Peers.Transport().SendRPC(ctx, peerBOnA, peersvc.TunnelChannelPeer, "peer.proxy.http", rawReq, 5*time.Second)
		if rpcErr == nil || !strings.Contains(rpcErr.Error(), "auth.forbidden") {
			t.Fatalf("direct WS peer.proxy.http probe %q MUST fail with auth.forbidden, got %v", wsPath, rpcErr)
		}
	}

	// =========================================================================
	// 2. Blocker #2: Inbound delegate followup peer_allowances enforcement
	// =========================================================================
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/rt-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"bot":    botBDenied,
		"policy": "deny",
	})
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/rt-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"bot":    botBGuarded,
		"policy": "ask",
	})

	fuStartResp, fuStartBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"on_peer":         "beta",
		"to":              "allowed-bot",
		"title":           "Followup policy guard test",
		"dispatch_run":    false,
	})
	if fuStartResp.StatusCode != http.StatusOK {
		t.Fatalf("start followup policy test failed (%d): %s", fuStartResp.StatusCode, fuStartBody)
	}
	var fuTask struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(fuStartBody, &fuTask)

	// Switch to deny bot -> 403 auth.forbidden.
	fuDenyResp, fuDenyBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/followup", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"task_id":         fuTask.Task.ID,
		"on_peer":         "beta",
		"to":              "denied-bot",
		"instruction":     "Attempt escalation to denied-bot",
		"dispatch_run":    false,
	})
	if fuDenyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 switching followup to denied-bot, got %d: %s", fuDenyResp.StatusCode, fuDenyBody)
	}
	// Switch to ask-protected bot -> 403 auth.forbidden.
	fuAskResp, fuAskBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/followup", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"task_id":         fuTask.Task.ID,
		"on_peer":         "beta",
		"to":              "guarded-bot",
		"instruction":     "Attempt escalation to guarded-bot",
		"dispatch_run":    false,
	})
	if fuAskResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 switching followup to ask-policy guarded-bot, got %d: %s", fuAskResp.StatusCode, fuAskBody)
	}
	// Verify B's delegation_tasks.assigned_bot_id was NOT tampered with.
	fuLinkOnB, err := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
		Where(nodeB.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"), nodeB.App.DB.ReaderQuery.PeerLink.RemoteRefID.Eq(fuTask.Task.ID)).First()
	if err != nil {
		t.Fatalf("load inbound followup link on B: %v", err)
	}
	fuTaskRowB, err := nodeB.App.DB.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(nodeB.App.DB.ReaderQuery.DelegationTask.ID.Eq(fuLinkOnB.LocalRefID)).First()
	if err != nil || fuTaskRowB.AssignedBotID == nil || *fuTaskRowB.AssignedBotID != botBAllowed {
		t.Fatalf("expected B task assigned_bot_id unchanged (%s), got %+v err=%v", botBAllowed, fuTaskRowB, err)
	}
	// Downgrading allowed-bot itself to deny MUST block continuation followup too.
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/rt-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"bot":    botBAllowed,
		"policy": "deny",
	})
	fuDowngradedResp, fuDowngradedBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/followup", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"task_id":         fuTask.Task.ID,
		"on_peer":         "beta",
		"instruction":     "Continue after bot downgraded to deny",
		"dispatch_run":    false,
	})
	if fuDowngradedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 continuing followup on bot downgraded to deny, got %d: %s", fuDowngradedResp.StatusCode, fuDowngradedBody)
	}
	// Restore allowed-bot & grant guarded-bot always_allow -> legal switch updates PeerLink.LocalBotID.
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/rt-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"bot":    botBAllowed,
		"policy": "always_allow",
	})
	_, _ = nodeB.DoJSON(t, http.MethodPost, "/v1/peers/rt-alpha/allowances", nodeB.App.APIToken, nil, map[string]any{
		"bot":    botBGuarded,
		"policy": "always_allow",
	})
	fuOKResp, fuOKBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/followup", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"task_id":         fuTask.Task.ID,
		"on_peer":         "beta",
		"to":              "guarded-bot",
		"instruction":     "Authorized switch to guarded-bot",
		"dispatch_run":    false,
	})
	if fuOKResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for authorized followup switch, got %d: %s", fuOKResp.StatusCode, fuOKBody)
	}
	reloadedLinkB, _ := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
		Where(nodeB.App.DB.ReaderQuery.PeerLink.ID.Eq(fuLinkOnB.ID)).First()
	if reloadedLinkB == nil || reloadedLinkB.LocalBotID == nil || *reloadedLinkB.LocalBotID != botBGuarded {
		t.Fatalf("expected PeerLink.LocalBotID updated to %s, got %+v", botBGuarded, reloadedLinkB)
	}

	// =========================================================================
	// 3. Blocker #3: Offline stop_owed=1 cancel vs offline remote completed
	// =========================================================================
	raceStartResp, raceStartBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"on_peer":         "beta",
		"to":              "allowed-bot",
		"title":           "Offline cancel vs complete race",
		"dispatch_run":    false,
	})
	if raceStartResp.StatusCode != http.StatusOK {
		t.Fatalf("start cancel-vs-complete task failed (%d): %s", raceStartResp.StatusCode, raceStartBody)
	}
	var raceTask struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(raceStartBody, &raceTask)

	var raceLinkOnB *model.PeerLink
	waitUntil(t, 3*time.Second, "inbound race link on B", func() bool {
		l, lErr := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
			Where(nodeB.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"), nodeB.App.DB.ReaderQuery.PeerLink.RemoteRefID.Eq(raceTask.Task.ID)).First()
		if lErr == nil && l != nil && l.LocalDispatchID != nil {
			raceLinkOnB = l
			return true
		}
		return false
	})

	// Simulate network partition between A and B.
	psAOnB, _ := nodeB.App.DB.ReaderQuery.PairedServer.WithContext(ctx).
		Where(nodeB.App.DB.ReaderQuery.PairedServer.Name.Eq("rt-alpha")).First()
	nodeA.App.Peers.Transport().StopPeerLoop(peerBOnA, constants.WSCloseGoingAway, "partition")
	nodeB.App.Peers.Transport().StopPeerLoop(psAOnB.ID, constants.WSCloseGoingAway, "partition")
	waitUntil(t, 3*time.Second, "A observes beta offline", func() bool {
		return !isPeerOnlineHTTP(t, nodeA, "beta")
	})

	// While partitioned: B completes with rich ResultJSON AND A issues offline cancel (stop_owed=1).
	raceDoneResp, raceDoneBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/done", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     botBAllowed,
		"from_session_id": *raceLinkOnB.LocalSessionID,
		"task_id":         raceLinkOnB.LocalRefID,
		"dispatch_id":     *raceLinkOnB.LocalDispatchID,
		"status":          "completed",
		"summary":         "Gold deliverable completed offline",
		"result":          map[string]any{"artifact": "gold-output", "score": 99},
	})
	if raceDoneResp.StatusCode != http.StatusOK {
		t.Fatalf("offline done on B failed (%d): %s", raceDoneResp.StatusCode, raceDoneBody)
	}
	raceCancelResp, raceCancelBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/cancel", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":      botA1,
		"from_session_id":  sessA1,
		"task_id":          raceTask.Task.ID,
		"on_peer":          "beta",
		"queue_if_offline": true,
		"reason":           "operator thought it stalled",
	})
	if raceCancelResp.StatusCode != http.StatusOK {
		t.Fatalf("offline cancel with queue_if_offline failed (%d): %s", raceCancelResp.StatusCode, raceCancelBody)
	}

	// Reconnect A <-> B and wait for BOTH outboxes to drain completely.
	nodeA.App.Peers.Transport().EnsurePeerLoop(peerBOnA)
	waitUntil(t, 5*time.Second, "A observes beta online again", func() bool {
		return isPeerOnlineHTTP(t, nodeA, "beta")
	})
	waitUntil(t, 5*time.Second, "A and B drain all outbox rows after reconnect", func() bool {
		var pendA, pendB int64
		_ = nodeA.App.DB.ReaderDB.WithContext(ctx).Model(&model.PeerOutbox{}).
			Where("peer_id = ? AND status IN ?", peerBOnA, []string{"pending", "sending"}).Count(&pendA)
		_ = nodeB.App.DB.ReaderDB.WithContext(ctx).Model(&model.PeerOutbox{}).
			Where("peer_id = ? AND status IN ?", psAOnB.ID, []string{"pending", "sending"}).Count(&pendB)
		tA, _ := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(ctx).
			Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(raceTask.Task.ID)).First()
		lA, _ := nodeA.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
			Where(nodeA.App.DB.ReaderQuery.PeerLink.LocalRefID.Eq(raceTask.Task.ID)).First()
		return pendA == 0 && pendB == 0 && tA != nil && tA.Status == "completed" && lA != nil && lA.StopOwed == 0
	})

	// Verify BOTH A and B converged monotonically to completed with intact ResultJSON and stop_owed==0!
	tA, _ := nodeA.App.DB.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(nodeA.App.DB.ReaderQuery.DelegationTask.ID.Eq(raceTask.Task.ID)).First()
	lA, _ := nodeA.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
		Where(nodeA.App.DB.ReaderQuery.PeerLink.LocalRefID.Eq(raceTask.Task.ID)).First()
	tB, _ := nodeB.App.DB.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(nodeB.App.DB.ReaderQuery.DelegationTask.ID.Eq(raceLinkOnB.LocalRefID)).First()
	lB, _ := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
		Where(nodeB.App.DB.ReaderQuery.PeerLink.ID.Eq(raceLinkOnB.ID)).First()
	if tA.Status != "completed" || lA.State != "completed" || lA.StopOwed != 0 ||
		tA.ResultJSON == nil || !strings.Contains(*tA.ResultJSON, "gold-output") {
		t.Fatalf("node A lost completed result during stop_owed cancel race: task=%+v link=%+v", tA, lA)
	}
	if tB.Status != "completed" || lB.State != "completed" || lB.StopOwed != 0 ||
		tB.ResultJSON == nil || !strings.Contains(*tB.ResultJSON, "gold-output") {
		t.Fatalf("node B lost completed result during stop_owed cancel race: task=%+v link=%+v", tB, lB)
	}

	// =========================================================================
	// 4. Blocker #4: StatusDelegateOnPeer SQL-pushed pagination for RoleAgentRun
	// =========================================================================
	// Bot A2 creates 1 task, then Bot A1 creates 4 newer tasks. Querying
	// status(limit=3) as Bot A2's RoleAgentRun MUST return A2's exact 1 task!
	a2StartResp, a2StartBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA2,
		"from_session_id": sessA2,
		"on_peer":         "beta",
		"to":              "allowed-bot",
		"title":           "Bot A2 owned federated task",
		"dispatch_run":    false,
	})
	if a2StartResp.StatusCode != http.StatusOK {
		t.Fatalf("bot A2 start failed (%d): %s", a2StartResp.StatusCode, a2StartBody)
	}
	var a2Task struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(a2StartBody, &a2Task)

	var lastA1TaskID string
	for i := range 4 {
		r, b := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
			"from_bot_id":     botA1,
			"from_session_id": sessA1,
			"on_peer":         "beta",
			"to":              "allowed-bot",
			"title":           fmt.Sprintf("Bot A1 newer task #%d", i+1),
			"dispatch_run":    false,
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("bot A1 task #%d start failed (%d): %s", i+1, r.StatusCode, b)
		}
		var out struct {
			Task struct {
				ID string `json:"id"`
			} `json:"task"`
		}
		_ = json.Unmarshal(b, &out)
		lastA1TaskID = out.Task.ID
	}

	a2AgentTok, err := nodeA.App.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_a2_page_test",
		SessionID: sessA2,
		BotID:     botA2,
	}, time.Hour)
	if err != nil {
		t.Fatalf("issue bot A2 agent token: %v", err)
	}
	pageResp, pageBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/status", a2AgentTok, nil, map[string]any{
		"on_peer": "beta",
		"limit":   3,
	})
	if pageResp.StatusCode != http.StatusOK {
		t.Fatalf("bot A2 paginated status failed (%d): %s", pageResp.StatusCode, pageBody)
	}
	var pageOut struct {
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	_ = json.Unmarshal(pageBody, &pageOut)
	if len(pageOut.Tasks) != 1 || pageOut.Tasks[0].ID != a2Task.Task.ID {
		t.Fatalf("expected bot A2 status(limit=3) to return exact 1 owned task %s, got %s", a2Task.Task.ID, pageBody)
	}
	// Explicit IDOR lookup of Bot A1's task by Bot A2 -> 403 auth.forbidden.
	idorResp, idorBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/status", a2AgentTok, nil, map[string]any{
		"on_peer": "beta",
		"task_id": lastA1TaskID,
	})
	if idorResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for explicit cross-bot task_id status lookup, got %d: %s", idorResp.StatusCode, idorBody)
	}

	// =========================================================================
	// 5. Blocker #5: Triple-server A -> B(S1) -> mail --new-session(S2) -> --on C
	// =========================================================================
	hopStartResp, hopStartBody := nodeA.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeA.App.APIToken, nil, map[string]any{
		"from_bot_id":     botA1,
		"from_session_id": sessA1,
		"on_peer":         "beta",
		"to":              "allowed-bot",
		"title":           "Inbound delegated session S1 on B",
		"dispatch_run":    false,
	})
	if hopStartResp.StatusCode != http.StatusOK {
		t.Fatalf("A->B hop start failed (%d): %s", hopStartResp.StatusCode, hopStartBody)
	}
	var hopTask struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(hopStartBody, &hopTask)

	var s1Link *model.PeerLink
	waitUntil(t, 3*time.Second, "S1 inbound link on B", func() bool {
		l, lErr := nodeB.App.DB.ReaderQuery.PeerLink.WithContext(ctx).
			Where(nodeB.App.DB.ReaderQuery.PeerLink.Direction.Eq("inbound"), nodeB.App.DB.ReaderQuery.PeerLink.RemoteRefID.Eq(hopTask.Task.ID)).First()
		if lErr == nil && l != nil && l.LocalSessionID != nil && *l.LocalSessionID != "" {
			s1Link = l
			return true
		}
		return false
	})
	s1Tok, err := nodeB.App.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:      "run_s1_trampoline",
		SessionID:  *s1Link.LocalSessionID,
		BotID:      botBAllowed,
		DispatchID: s1Link.LocalDispatchID,
	}, time.Hour)
	if err != nil {
		t.Fatalf("issue S1 token on B: %v", err)
	}
	// From S1, spawn a brand-new local non-home session S2 via local mail send --new-session!
	trampResp, trampBody := nodeB.DoJSON(t, http.MethodPost, "/v1/mail/send", s1Tok, nil, map[string]any{
		"to":          "beta-local2",
		"new_session": true,
		"kind":        "handoff",
		"body":        "Forward this to gamma for me",
	})
	if trampResp.StatusCode != http.StatusOK {
		t.Fatalf("local mail --new-session from S1 failed (%d): %s", trampResp.StatusCode, trampBody)
	}
	var trampOut struct {
		Message struct {
			ToSessionID string `json:"to_session_id"`
		} `json:"message"`
	}
	_ = json.Unmarshal(trampBody, &trampOut)
	s2SessionID := strings.TrimSpace(trampOut.Message.ToSessionID)
	if s2SessionID == "" {
		t.Fatalf("expected non-empty S2 session_id from local mail --new-session, got %s", trampBody)
	}

	s2Tok, err := nodeB.App.RunTokens.Issue(workitem.InternalCallerScope{
		RunID:     "run_s2_trampoline",
		SessionID: s2SessionID,
		BotID:     botBLocal2,
	}, time.Hour)
	if err != nil {
		t.Fatalf("issue S2 token on B: %v", err)
	}
	// S2 attempts BOTH delegate --on gamma AND mail --on gamma -> BOTH MUST be 403 policy_blocked!
	hopDelResp, hopDelBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/start", s2Tok, nil, map[string]any{
		"on_peer":      "gamma",
		"to":           "gamma-bot",
		"title":        "Illegal 2nd hop via trampoline S2",
		"dispatch_run": false,
	})
	if hopDelResp.StatusCode != http.StatusForbidden || !strings.Contains(string(hopDelBody), "common.policy_blocked") {
		t.Fatalf("expected 403 common.policy_blocked on trampoline S2 delegate --on gamma, got %d: %s", hopDelResp.StatusCode, hopDelBody)
	}
	hopMailResp, hopMailBody := nodeB.DoJSON(t, http.MethodPost, "/v1/mail/send", s2Tok, nil, map[string]any{
		"on_peer": "gamma",
		"to":      "gamma-bot",
		"kind":    "handoff",
		"body":    "Illegal 2nd hop mail via trampoline S2",
	})
	if hopMailResp.StatusCode != http.StatusForbidden || !strings.Contains(string(hopMailBody), "common.policy_blocked") {
		t.Fatalf("expected 403 common.policy_blocked on trampoline S2 mail --on gamma, got %d: %s", hopMailResp.StatusCode, hopMailBody)
	}
	// Contrast: B's persistent Home Session can STILL send 1-hop mail to gamma.
	homeOKResp, homeOKBody := nodeB.DoJSON(t, http.MethodPost, "/v1/mail/send", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":     botBAllowed,
		"from_session_id": nodeB.SessionID,
		"on_peer":         "gamma",
		"to":              "gamma-bot",
		"kind":            "handoff",
		"body":            "Legitimate 1-hop from B Home Session",
	})
	if homeOKResp.StatusCode != http.StatusOK {
		t.Fatalf("expected B Home Session 1-hop mail to gamma to succeed, got %d: %s", homeOKResp.StatusCode, homeOKBody)
	}

	// =========================================================================
	// 6. Polish #4: Mixed batch atomic offline pre-check (zero dirty local rows)
	// =========================================================================
	psBOnC, _ := nodeC.App.DB.ReaderQuery.PairedServer.WithContext(ctx).
		Where(nodeC.App.DB.ReaderQuery.PairedServer.Name.Eq("rt-beta")).First()
	nodeB.App.Peers.Transport().StopPeerLoop(peerCOnB, constants.WSCloseGoingAway, "offline_batch_test")
	nodeC.App.Peers.Transport().StopPeerLoop(psBOnC.ID, constants.WSCloseGoingAway, "offline_batch_test")
	waitUntil(t, 3*time.Second, "B observes gamma offline", func() bool {
		return !isPeerOnlineHTTP(t, nodeB, "gamma")
	})

	const sentinelTitle = "AtomicBatchSentinelLocalItemNeverCreated"
	abResp, abBody := nodeB.DoJSON(t, http.MethodPost, "/v1/delegate/start", nodeB.App.APIToken, nil, map[string]any{
		"from_bot_id":      botBAllowed,
		"from_session_id":  nodeB.SessionID,
		"dispatch_run":     false,
		"queue_if_offline": false,
		"items": []map[string]any{
			{"to": "beta-local2", "title": sentinelTitle},
			{"on_peer": "gamma", "to": "gamma-bot", "title": "Offline remote item"},
		},
	})
	if abResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(abBody), "host.unavailable") {
		t.Fatalf("expected atomic 503 host.unavailable on mixed batch with offline peer, got %d: %s", abResp.StatusCode, abBody)
	}
	var dirtyCnt int64
	if err := nodeB.App.DB.ReaderDB.WithContext(ctx).Model(&model.DelegationTask{}).
		Where("title = ?", sentinelTitle).Count(&dirtyCnt).Error; err != nil {
		t.Fatalf("query dirty batch task: %v", err)
	}
	if dirtyCnt != 0 {
		t.Fatalf("expected 0 dirty local tasks created when mixed batch fails offline pre-check, got %d", dirtyCnt)
	}
}
