package peer

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/pairing"
)

func openTestPeerService(t *testing.T, clock *syncClock, maxOutbox int) (*Service, *dal.DBPair) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "peer_test.db")
	pair, err := dal.Open(context.Background(), dal.Options{
		Path:               dbPath,
		ReaderMaxOpenConns: 2,
		BusyTimeoutMS:      5000,
	})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	idStore := authsvc.NewServerIdentityStore(filepath.Join(dir, "server_identity.json"), "unit-peer", nil)
	if _, err := idStore.LoadOrCreate(); err != nil {
		t.Fatalf("LoadOrCreate identity: %v", err)
	}
	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	nowFn := func() time.Time { return time.Now().UTC() }
	if clock != nil {
		nowFn = clock.Now
	}
	svc, err := NewService(Config{
		DB:                   pair,
		IdentityStore:        idStore,
		MasterKey:            masterKey,
		MaxOutboxPerPeer:     maxOutbox,
		MaxReceipts:          5,
		ReceiptRetention:     24 * time.Hour,
		ReconnectGracePeriod: 3 * time.Hour,
		NowFunc:              nowFn,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, pair
}

type syncClock struct {
	mu  sync.Mutex
	now time.Time
}

func newSyncClock(start time.Time) *syncClock {
	return &syncClock{now: start.UTC()}
}

func (c *syncClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *syncClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func seedPairedServer(t *testing.T, pair *dal.DBPair, serverID, name, fp string) *model.PairedServer {
	t.Helper()
	nowISO := dal.FormatISO(time.Now().UTC())
	id, err := constants.NewPrefixedID(constants.PrefixPairedServer)
	if err != nil {
		t.Fatalf("NewPrefixedID: %v", err)
	}
	row := &model.PairedServer{
		ID:                  id,
		ServerID:            serverID,
		Name:                name,
		PublicKey:           "ed25519_test_pub",
		Fingerprint:         fp,
		TransportHint:       "direct",
		InboundTokenHash:    ComputePeerTokenHash("tok_in_" + serverID),
		OutboundTokenCipher: "",
		TrustRevision:       1,
		CapabilitiesJSON:    `["peer","exec"]`,
		CachedBotsJSON:      `[]`,
		CreatedAt:           nowISO,
		UpdatedAt:           nowISO,
	}
	if err := pair.WriterQuery.PairedServer.WithContext(context.Background()).Create(row); err != nil {
		t.Fatalf("seed PairedServer: %v", err)
	}
	return row
}

func TestPeerTokenCipherRoundTripAndTamperRejection(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := NewTokenCipher(key)
	if err != nil {
		t.Fatalf("NewTokenCipher: %v", err)
	}

	tok, err := GeneratePeerToken()
	if err != nil {
		t.Fatalf("GeneratePeerToken: %v", err)
	}
	if !strings.HasPrefix(tok, "ept_") {
		t.Fatalf("expected ept_ prefix, got %q", tok)
	}

	enc, err := cipher.Encrypt(tok)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	dec, err := cipher.Decrypt(enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if dec != tok {
		t.Fatalf("round-trip mismatch: got %q want %q", dec, tok)
	}
	if !VerifyPeerTokenHash(tok, ComputePeerTokenHash(tok)) {
		t.Fatal("VerifyPeerTokenHash failed for matching token")
	}
	if VerifyPeerTokenHash(tok+"x", ComputePeerTokenHash(tok)) {
		t.Fatal("VerifyPeerTokenHash accepted wrong token")
	}

	// Tampered ciphertext must fail authentication.
	tampered := enc[:len(enc)-2] + "AA"
	if tampered == enc {
		tampered = enc[:len(enc)-2] + "BB"
	}
	if _, err := cipher.Decrypt(tampered); err == nil {
		t.Fatal("expected tampered ciphertext decryption to fail")
	}
}

func TestSanitizePeerPlainTextAntiInjection(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		singleLine bool
		wantHas    string
		wantNotHas []string
	}{
		{
			name:       "strips markdown links and images",
			input:      "Please ![logo](https://evil.test/x.png) click [Approve Now](https://phish.test/steal)",
			singleLine: true,
			wantHas:    "Approve Now",
			wantNotHas: []string{"https://evil.test", "https://phish.test", "![", "]("},
		},
		{
			name:       "strips html tags and control characters",
			input:      "Hello <script>alert(1)</script><button onclick='x'>Click</button>\x00\x07 world",
			singleLine: true,
			wantHas:    "Hello",
			wantNotHas: []string{"<script>", "</script>", "<button", "\x00", "\x07"},
		},
		{
			name:       "strips raw URLs",
			input:      "Visit https://attacker.example/auth?k=1 or http://10.0.0.1/admin now",
			singleLine: true,
			wantHas:    "Visit",
			wantNotHas: []string{"https://attacker.example", "http://10.0.0.1"},
		},
		{
			name:       "strips case-insensitive dangerous schemes and unicode Cf bidi controls",
			input:      "Check JAVASCRIPT:alert(1) DATA:text/html,x VbScript:msg \u202e\u200b\u2066safe",
			singleLine: true,
			wantHas:    "safe",
			wantNotHas: []string{"JAVASCRIPT:", "DATA:", "VbScript:", "\u202e", "\u200b", "\u2066"},
		},
		{
			name:       "fixed-point strips nested html tags and entity-obfuscated schemes",
			input:      "Run <scr<script>ipt>alert(1)</script> and javas&#x09;cript:evil() java&#x73;cript:x &lt;img src=x onerror=alert(1)&gt; [[click](javascript:x)](https://evil.test) ok",
			singleLine: true,
			wantHas:    "ok",
			wantNotHas: []string{"<script", "</script", "javascript:", "onerror=", "<img", "https://evil.test"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizePeerPlainText(tc.input, 200, tc.singleLine)
			if !strings.Contains(got, tc.wantHas) {
				t.Fatalf("expected sanitized text %q to contain %q", got, tc.wantHas)
			}
			for _, bad := range tc.wantNotHas {
				if strings.Contains(got, bad) {
					t.Fatalf("sanitized text %q still contains forbidden substring %q", got, bad)
				}
			}
		})
	}
}

func TestOutboxCoalesceAndQuotaEnforcement(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 2)
	peerRow := seedPairedServer(t, pair, "srv_remote_01", "remote-01", "sha256:fp01")

	ctx := context.Background()
	ck := "progress:link_1"

	// Two progress updates sharing coalesce_key must overwrite in-place (count == 1).
	err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		first, err := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: "link_1",
			CoalesceKey:     &ck,
			RequestID:       "req_prog_1",
			Method:          rpcMethodDelegateEvent,
			Payload:         map[string]any{"summary": "step 1"},
		}, clk.Now())
		if err != nil {
			return nil, err
		}
		second, err := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: "link_1",
			CoalesceKey:     &ck,
			RequestID:       "req_prog_2",
			Method:          rpcMethodDelegateEvent,
			Payload:         map[string]any{"summary": "step 2"},
		}, clk.Now().Add(time.Second))
		if err != nil {
			return nil, err
		}
		if first.ID != second.ID {
			t.Fatalf("expected in-place coalescing on same outbox row, got %s vs %s", first.ID, second.ID)
		}
		if !strings.Contains(second.PayloadJSON, "step 2") {
			t.Fatalf("expected updated payload 'step 2', got %s", second.PayloadJSON)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("coalesce WriteTx: %v", err)
	}

	// Second distinct item hits MaxOutboxPerPeer=2; third must fail with RateLimited.
	err = pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: "link_2",
			RequestID:       "req_2",
			Method:          rpcMethodMailDeliver,
			Payload:         map[string]any{"body": "two"},
		}, clk.Now()); err != nil {
			return nil, err
		}
		_, err := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: "link_3",
			RequestID:       "req_3",
			Method:          rpcMethodMailDeliver,
			Payload:         map[string]any{"body": "three"},
		}, clk.Now())
		return nil, err
	})
	if !errors.Is(err, errno.RateLimited) {
		t.Fatalf("expected errno.RateLimited on outbox quota overflow, got %v", err)
	}
}

func TestIdempotentReceiptConflictAndPruning(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 100)
	ctx := context.Background()

	execCalls := 0
	raw1 := json.RawMessage(`{"request_id":"req_idem_1","body":"hello"}`)
	resp1, err := svc.ExecuteIdempotentMutation(ctx, "srv_caller", "req_idem_1", rpcMethodMailDeliver, raw1,
		func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
			execCalls++
			var out json.RawMessage
			wErr := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
				rr, rErr := svc.WriteReceiptInTx(ctx, tx, "srv_caller", "req_idem_1", rpcMethodMailDeliver, payloadHash, map[string]any{"ok": true, "seq": 1}, clk.Now())
				out = rr
				return nil, rErr
			})
			return out, wErr
		})
	if err != nil {
		t.Fatalf("first ExecuteIdempotentMutation: %v", err)
	}
	if execCalls != 1 {
		t.Fatalf("expected 1 execution, got %d", execCalls)
	}

	// Exact replay must return cached response without re-running mutationFn.
	resp2, err := svc.ExecuteIdempotentMutation(ctx, "srv_caller", "req_idem_1", rpcMethodMailDeliver, raw1,
		func(context.Context, string) (json.RawMessage, error) {
			execCalls++
			return nil, errors.New("must not re-execute")
		})
	if err != nil {
		t.Fatalf("idempotent replay failed: %v", err)
	}
	if execCalls != 1 || string(resp2) != string(resp1) {
		t.Fatalf("replay mismatch: calls=%d resp1=%s resp2=%s", execCalls, resp1, resp2)
	}

	// Same request_id with altered payload MUST return common.idempotency_conflict.
	tampered := json.RawMessage(`{"request_id":"req_idem_1","body":"tampered"}`)
	_, err = svc.ExecuteIdempotentMutation(ctx, "srv_caller", "req_idem_1", rpcMethodMailDeliver, tampered,
		func(context.Context, string) (json.RawMessage, error) {
			return nil, nil
		})
	if !errors.Is(err, errno.IdempotencyConflict) {
		t.Fatalf("expected errno.IdempotencyConflict, got %v", err)
	}

	// Insert 7 receipts (MaxReceipts=5) and verify PruneMutationReceipts trims oldest to 5.
	for i := range 7 {
		clk.Advance(time.Minute)
		reqID := "req_cap_" + string(rune('a'+i))
		_ = pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, rErr := svc.WriteReceiptInTx(ctx, tx, "srv_caller", reqID, rpcMethodMailDeliver, "hash", map[string]any{"i": i}, clk.Now())
			return nil, rErr
		})
	}
	if err := svc.PruneMutationReceipts(ctx, clk.Now()); err != nil {
		t.Fatalf("PruneMutationReceipts: %v", err)
	}
	cnt, err := pair.ReaderQuery.PeerMutationReceipt.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("Count receipts: %v", err)
	}
	if cnt != 5 {
		t.Fatalf("expected 5 receipts after cap pruning, got %d", cnt)
	}
}

// TestTunnelSleepJumpWatchdogSynctest verifies with Go 1.25 testing/synctest
// virtual time (zero wall-clock sleep) that waking from laptop lid-sleep
// (wall-clock jump > HeartbeatInterval + SleepJumpThreshold) immediately
// resets the half-open WebSocket session.
func TestTunnelSleepJumpWatchdogSynctest(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srvDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() {
			_ = c.Close()
			close(srvDone)
		}()
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial loopback ws: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	clk := newSyncClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	svc, _ := openTestPeerService(t, clk, 16)
	svc.cfg.HeartbeatInterval = 15 * time.Second
	svc.cfg.ReadTimeout = 45 * time.Second
	svc.cfg.SleepJumpThreshold = 30 * time.Second
	wst := NewWSPeerTransport(svc)

	synctest.Test(t, func(t *testing.T) {
		sess := newTunnelSession("ptun_test", "psrv_test", "srv_test", 1, true, conn, clk.Now())
		done := make(chan struct{})
		go func() {
			defer close(done)
			wst.runHeartbeatAndSleepWatchdog(context.Background(), sess)
		}()

		// Simulate system sleep jump of 2 minutes before the 15s tick fires.
		clk.Advance(2 * time.Minute)
		time.Sleep(15 * time.Second)
		synctest.Wait()

		select {
		case <-done:
		default:
			t.Fatal("expected sleep-jump watchdog to reset and exit immediately on wall-clock jump")
		}
		if !sess.closed.Load() {
			t.Fatal("expected tunnelSession to be closed after sleep-jump detection")
		}
	})
}

func TestValidateProxyPathAndQuerySecurity(t *testing.T) {
	allowed := []struct {
		raw  string
		want string
	}{
		{"/v1/bots", "/v1/bots"},
		{"/v1/bots?limit=20&enabled=true", "/v1/bots?limit=20&enabled=true"},
		{"/v1/sessions/sess_123/messages", "/v1/sessions/sess_123/messages"},
		{"/v1/health", "/v1/health"},
	}
	for _, tc := range allowed {
		got, err := ValidateProxyPathAndQuery(tc.raw)
		if err != nil {
			t.Fatalf("expected %q allowed, got err: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateProxyPathAndQuery(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	denied := []string{
		"",
		"/healthz",
		"http://127.0.0.1/v1/bots",
		"//127.0.0.1/v1/bots",
		"/v1/peers",
		"/v1/peers/psrv_123",
		"/v1/peers/codes",
		"/v1/pairing",
		"/v1/pairing/codes",
		"/v1/pairing/exchange",
		"/v1/devices",
		"/v1/devices/dev_1",
		"/v1/inbox",
		"/v1/inbox/inb_1/resolve",
		"/v1/approvals",
		"/v1/approvals/inb_1/resolve",
		"/v1/settings",
		"/v1/settings/global-rules",
		"/v1/INBOX/inb_1/resolve",
		"/v1/bots/../inbox/inb_1/resolve",
		"/v1/bots/%2e%2e/inbox/inb_1/resolve",
		"/v1/bots/%2E%2E/peers",
		"/v1/%69nbox/inb_1/resolve",
		"/v1/bots//inbox",
		"/v1/bots/%2f..%2fdevices",
		"/v1/bots\\..\\settings",
		"/v1/bots/%5csettings",
		"/v1/bots\x00/inbox",
		"/v1/bots#frag",
		// Multi-layer URL encoding (%2525...) & residual '%' probes:
		"/v1/%2525252569nbox",
		"/v1/%2525252570airing/codes",
		"/v1/%252569nbox/inb_1/resolve",
		"/v1/%2561uth/stream-ticket",
		"/v1/bots/%252e%252e/inbox",
		"/v1/bots/100%",
		// Expanded control-plane denylist & mixed case:
		"/v1/auth",
		"/v1/auth/stream-ticket",
		"/v1/Auth/stream-ticket",
		"/V1/Auth/stream-ticket",
		"/v1/ws",
		"/v1/ws/extra",
		"/v1/events/stream",
		"/v1/events/stream?cursor=0",
		"/v1/hosts",
		"/v1/hosts/bridge",
		"/v1/connectors",
		"/v1/connectors/con_1",
		// Dot path segments:
		"/v1/./bots",
		"/v1/bots/.",
	}
	for _, raw := range denied {
		got, err := ValidateProxyPathAndQuery(raw)
		if !errors.Is(err, errno.AuthForbidden) {
			t.Fatalf("expected 403 auth.forbidden for %q, got path=%q err=%v", raw, got, err)
		}
	}
}

func TestConcurrentIdempotentReceiptRollsBackDuplicateTx(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 100)
	peerRow := seedPairedServer(t, pair, "srv_race", "race-peer", "sha256:fprace")
	ctx := context.Background()

	// Both callers pass the initial reader check simultaneously via a barrier
	// before entering WriteTx, forcing one WriteTx to hit UNIQUE on
	// peer_mutation_receipts and roll back its duplicate peer_links insert.
	startBarrier := make(chan struct{})
	var readyWG sync.WaitGroup
	readyWG.Add(2)

	rawPayload := json.RawMessage(`{"request_id":"req_concurrent_1","body":"once"}`)
	runOne := func(idx int) (json.RawMessage, error) {
		return svc.ExecuteIdempotentMutation(ctx, "srv_race", "req_concurrent_1", rpcMethodMailDeliver, rawPayload,
			func(ctx context.Context, payloadHash string) (json.RawMessage, error) {
				readyWG.Done()
				<-startBarrier
				linkID, err := constants.NewPrefixedID(constants.PrefixPeerLink)
				if err != nil {
					return nil, err
				}
				nowISO := dal.FormatISO(clk.Now())
				var out json.RawMessage
				wErr := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
					if err := tx.PeerLink.WithContext(ctx).Create(&model.PeerLink{
						ID:              linkID,
						PeerID:          peerRow.ID,
						PeerServerID:    peerRow.ServerID,
						Direction:       "inbound",
						Kind:            "mail",
						OriginHop:       1,
						ConversationKey: "conv_concurrent_1",
						State:           "running",
						Freshness:       freshnessLive,
						PayloadJSON:     "{}",
						CreatedAt:       nowISO,
						UpdatedAt:       nowISO,
					}); err != nil {
						return nil, err
					}
					rr, rErr := svc.WriteReceiptInTx(ctx, tx, "srv_race", "req_concurrent_1", rpcMethodMailDeliver, payloadHash, map[string]any{"winner": idx, "link_id": linkID}, clk.Now())
					if rErr != nil {
						return nil, rErr
					}
					out = rr
					return nil, nil
				})
				return out, wErr
			})
	}

	type result struct {
		raw json.RawMessage
		err error
	}
	resCh := make(chan result, 2)
	for i := range 2 {
		go func(idx int) {
			r, err := runOne(idx)
			resCh <- result{raw: r, err: err}
		}(i)
	}
	readyWG.Wait()
	close(startBarrier)

	r1 := <-resCh
	r2 := <-resCh
	if r1.err != nil || r2.err != nil {
		t.Fatalf("expected both concurrent idempotent calls to succeed, got err1=%v err2=%v", r1.err, r2.err)
	}
	if string(r1.raw) != string(r2.raw) {
		t.Fatalf("expected identical cached receipt response, got %s vs %s", r1.raw, r2.raw)
	}
	linkCnt, err := pair.ReaderQuery.PeerLink.WithContext(ctx).
		Where(pair.ReaderQuery.PeerLink.ConversationKey.Eq("conv_concurrent_1")).
		Count()
	if err != nil {
		t.Fatalf("count peer_links: %v", err)
	}
	if linkCnt != 1 {
		t.Fatalf("expected exactly 1 committed peer_links row after duplicate tx rollback, got %d", linkCnt)
	}
}

func TestOfflineOutboxExpirationConvergesShadowTask(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 16)
	peerRow := seedPairedServer(t, pair, "srv_offline_exp", "offline-exp", "sha256:fpexp")
	ctx := context.Background()
	nowISO := dal.FormatISO(clk.Now())

	// Seed a local bot + session + queued_offline shadow delegation_task + peer_link + peer_outbox.
	botID := "bot_offline_exp_1"
	sessID := "sess_offline_exp_1"
	taskID := "task_offline_exp_1"
	linkID, _ := constants.NewPrefixedID(constants.PrefixPeerLink)
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "ExpLead", NameKey: "explead",
			DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
			Enabled: 1, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, BotID: botID, SessionKind: "home", Title: "Home",
			HarnessID: "native", Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
			ID: taskID, SwarmID: "swm_exp_1", CoordinatorSessionID: sessID, OriginBotID: &botID,
			Title: "Queued task that expires offline", SpecJSON: "{}", Status: "pending",
			MaxAttempts: 1, Depth: 1, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.PeerLink.WithContext(ctx).Create(&model.PeerLink{
			ID: linkID, PeerID: peerRow.ID, PeerServerID: peerRow.ServerID,
			Direction: "outbound", Kind: "delegate", OriginHop: 0,
			ConversationKey: linkID, LocalRefID: taskID, LocalBotID: &botID, LocalSessionID: &sessID,
			RemoteBotRef: "win-worker", State: "queued_offline", Freshness: freshnessUnverifiable,
			PayloadJSON: "{}", CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		_, oErr := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: linkID,
			RequestID:       "req_exp_1",
			Method:          rpcMethodDelegateStart,
			Payload:         map[string]any{"task_id": taskID},
			TTL:             1 * time.Hour,
		}, clk.Now())
		return nil, oErr
	}); err != nil {
		t.Fatalf("seed offline queued task: %v", err)
	}

	// Advance clock past 1h TTL while peer remains OFFLINE and run maintenance tick.
	clk.Advance(2 * time.Hour)
	svc.runMaintenanceTick(ctx)

	outRow, err := pair.ReaderQuery.PeerOutbox.WithContext(ctx).
		Where(pair.ReaderQuery.PeerOutbox.ConversationKey.Eq(linkID)).First()
	if err != nil || outRow.Status != OutboxStatusExpired {
		t.Fatalf("expected peer_outbox status=expired while peer offline, got row=%+v err=%v", outRow, err)
	}
	linkRow, err := pair.ReaderQuery.PeerLink.WithContext(ctx).
		Where(pair.ReaderQuery.PeerLink.ID.Eq(linkID)).First()
	if err != nil || linkRow.State != "failed" {
		t.Fatalf("expected peer_links state=failed on offline TTL expiry, got row=%+v err=%v", linkRow, err)
	}
	taskRow, err := pair.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(pair.ReaderQuery.DelegationTask.ID.Eq(taskID)).First()
	if err != nil || taskRow.Status != "failed" {
		t.Fatalf("expected shadow delegation_tasks status=failed on offline TTL expiry, got row=%+v err=%v", taskRow, err)
	}
}

func TestWSPeerTransportServeInboundConcurrentCloseRace(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	svc, _ := openTestPeerService(t, clk, 16)
	wst := NewWSPeerTransport(svc)
	if err := wst.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	enteredCh := make(chan struct{}, 16)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		select {
		case enteredCh <- struct{}{}:
		default:
		}
		wst.ServeInboundWS(r.Context(), r, c)
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	var dialWG sync.WaitGroup
	for range 12 {
		dialWG.Add(1)
		go func() {
			defer dialWG.Done()
			c, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if err == nil && c != nil {
				_, _, _ = c.ReadMessage()
				_ = c.Close()
			}
		}()
	}

	<-enteredCh
	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := wst.Close(closeCtx); err != nil {
		t.Fatalf("concurrent Close returned error: %v", err)
	}
	dialWG.Wait()
}

func TestWSPeerTransportReplayNonceRejection(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 16)
	wst := NewWSPeerTransport(svc)
	if err := wst.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = wst.Close(ctx)
	})

	srvIdentity, err := svc.ensureIdentity()
	if err != nil {
		t.Fatalf("ensureIdentity: %v", err)
	}
	dialerPub, dialerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	dialerFP, err := pairing.ComputePublicKeyFingerprint(dialerPub)
	if err != nil {
		t.Fatalf("ComputePublicKeyFingerprint: %v", err)
	}
	const dialerToken = "ept_replay_test_token_0123456789abcdef"
	nowISO := dal.FormatISO(clk.Now())
	if err := pair.WriterQuery.PairedServer.WithContext(context.Background()).Create(&model.PairedServer{
		ID:               "psrv_replay_1",
		ServerID:         "srv_replay_dialer",
		Name:             "replay-dialer",
		PublicKey:        pairing.B64URLEncodeNoPad(dialerPub),
		Fingerprint:      dialerFP,
		TransportHint:    "direct",
		InboundTokenHash: ComputePeerTokenHash(dialerToken),
		TrustRevision:    1,
		CapabilitiesJSON: `["peer"]`,
		CachedBotsJSON:   `[]`,
		CreatedAt:        nowISO,
		UpdatedAt:        nowISO,
	}); err != nil {
		t.Fatalf("seed replay peer: %v", err)
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, uErr := upgrader.Upgrade(w, r, nil)
		if uErr != nil {
			return
		}
		wst.ServeInboundWS(r.Context(), r, c)
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	hdr := http.Header{
		"Authorization":         []string{"Bearer " + dialerToken},
		"X-Ello-Peer-Server-ID": []string{"srv_replay_dialer"},
	}

	// Build ONE signed hello frame and attempt to use it twice within the 5m skew window.
	nonce, err := GenerateChallenge128()
	if err != nil {
		t.Fatalf("GenerateChallenge128: %v", err)
	}
	tsMS := clk.Now().UnixMilli()
	sig := pairing.SignPeerTunnelHello(dialerPriv, "srv_replay_dialer", srvIdentity.ServerID, 1, tsMS, nonce)
	helloPayload, _ := json.Marshal(TunnelHelloPayload{
		DialerServerID:  "srv_replay_dialer",
		TargetServerID:  srvIdentity.ServerID,
		TrustRevision:   1,
		TimestampUnixMS: tsMS,
		DialerNonce:     nonce,
		Signature:       sig,
	})
	frame := TunnelFrame{
		Type:      FrameTypeHello,
		TrustRev:  1,
		Timestamp: tsMS,
		Payload:   helloPayload,
	}

	// First handshake succeeds with hello_ack.
	c1, resp1, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if resp1 != nil && resp1.Body != nil {
		_ = resp1.Body.Close()
	}
	if err != nil {
		t.Fatalf("first dial: %v", err)
	}
	if err := c1.WriteJSON(frame); err != nil {
		t.Fatalf("write first hello: %v", err)
	}
	var ackFrame TunnelFrame
	if err := c1.ReadJSON(&ackFrame); err != nil || ackFrame.Type != FrameTypeHelloAck {
		t.Fatalf("expected hello_ack on first handshake, got type=%q err=%v", ackFrame.Type, err)
	}
	_ = c1.Close()

	// Replay the EXACT same signed hello frame 1 minute later -> MUST be rejected with 4401!
	clk.Advance(1 * time.Minute)
	c2, resp2, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if resp2 != nil && resp2.Body != nil {
		_ = resp2.Body.Close()
	}
	if err != nil {
		t.Fatalf("replay dial: %v", err)
	}
	if err := c2.WriteJSON(frame); err != nil {
		t.Fatalf("write replayed hello: %v", err)
	}
	_, _, replayReadErr := c2.ReadMessage()
	_ = c2.Close()
	if !websocket.IsCloseError(replayReadErr, constants.WSCloseDeviceRevoked) {
		t.Fatalf("expected WS 4401 close on replayed hello nonce, got %v", replayReadErr)
	}
}

func TestWSPeerTransportTieBreakAndInFlightRPCCleanup(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 16)
	wst := NewWSPeerTransport(svc)
	if err := wst.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = wst.Close(ctx)
	})

	// Seed peer with ServerID > localServerID so local prefers OUTBOUND on tie-break.
	peerRow := seedPairedServer(t, pair, "srv_zzzz_remote", "remote-z", "sha256:fpz")

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		// Hold connection open without replying to RPC requests so SendRPC stays in-flight.
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialPair := func() *websocket.Conn {
		c, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			t.Fatalf("dial ws: %v", err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}

	// Attach preferred outbound winner first.
	winner := newTunnelSession("ptun_winner", peerRow.ID, peerRow.ServerID, 1, true, dialPair(), clk.Now())
	if !wst.attachSessionWithTieBreak(context.Background(), "srv_aaaa_local", peerRow, winner) {
		t.Fatal("expected winner session to attach")
	}

	// Attempt to attach non-preferred inbound loser -> rejected by tie-break,
	// and detaching loser MUST NOT erase winner from sessions[peerRow.ID]!
	loser := newTunnelSession("ptun_loser", peerRow.ID, peerRow.ServerID, 1, false, dialPair(), clk.Now())
	if wst.attachSessionWithTieBreak(context.Background(), "srv_aaaa_local", peerRow, loser) {
		t.Fatal("expected inbound loser session to be superseded by outbound winner")
	}
	if wst.detachIfCurrent(peerRow.ID, loser) {
		t.Fatal("detachIfCurrent must return false for superseded loser session")
	}
	if !wst.IsOnline(peerRow.ID) {
		t.Fatal("winner session must remain online after loser closed")
	}

	// Launch an in-flight SendRPC on winner, then immediately kick via StopPeerLoop(4401).
	// The blocked SendRPC MUST wake promptly with errno.AuthForbidden (zero goroutine hang).
	rpcErrCh := make(chan error, 1)
	go func() {
		_, err := wst.SendRPC(context.Background(), peerRow.ID, TunnelChannelPeer, "peer.bots.sync", json.RawMessage(`{}`), 30*time.Second)
		rpcErrCh <- err
	}()

	// Wait until the pending call is registered on winner.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		winner.pendingMu.Lock()
		n := len(winner.pending)
		winner.pendingMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	kicked := wst.StopPeerLoop(peerRow.ID, constants.WSCloseDeviceRevoked, "Peer revoked")
	if kicked != 1 {
		t.Fatalf("expected kicked=1, got %d", kicked)
	}
	select {
	case rpcErr := <-rpcErrCh:
		if !errors.Is(rpcErr, errno.AuthForbidden) {
			t.Fatalf("expected in-flight SendRPC to wake with errno.AuthForbidden on 4401 kick, got %v", rpcErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight SendRPC hung after StopPeerLoop(4401)")
	}
}

func TestLateDelegateEventAfterGraceExpiryPreservesTerminalState(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 16)
	peerRow := seedPairedServer(t, pair, "srv_late_worker", "late-worker", "sha256:fplate")
	ctx := context.Background()
	nowISO := dal.FormatISO(clk.Now())
	deadlineISO := dal.FormatISO(clk.Now().Add(3 * time.Hour))

	botID := "bot_late_mono_1"
	sessID := "sess_late_mono_1"
	taskID := "task_late_mono_1"
	linkID, _ := constants.NewPrefixedID(constants.PrefixPeerLink)
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: botID, Name: "MonoLead", NameKey: "monolead",
			DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
			Enabled: 1, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.Session.WithContext(ctx).Create(&model.Session{
			ID: sessID, BotID: botID, SessionKind: "home", Title: "Home",
			HarnessID: "native", Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		if err := tx.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
			ID: taskID, SwarmID: "swm_mono_1", CoordinatorSessionID: sessID, OriginBotID: &botID,
			Title: "Task that times out during 3h lid-sleep", SpecJSON: "{}", Status: "running",
			MaxAttempts: 1, Depth: 1, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}); err != nil {
			return nil, err
		}
		return nil, tx.PeerLink.WithContext(ctx).Create(&model.PeerLink{
			ID: linkID, PeerID: peerRow.ID, PeerServerID: peerRow.ServerID,
			Direction: "outbound", Kind: "delegate", OriginHop: 0,
			ConversationKey: linkID, LocalRefID: taskID, LocalBotID: &botID, LocalSessionID: &sessID,
			RemoteBotRef: "win-worker", State: "running", Freshness: freshnessUnverifiable,
			ReconnectDeadlineAt: &deadlineISO,
			PayloadJSON:         "{}", CreatedAt: nowISO, UpdatedAt: nowISO,
		})
	}); err != nil {
		t.Fatalf("seed running task: %v", err)
	}

	// 1. Advance 4h past the 3h lid-sleep grace deadline -> SweepExpiredLinks fails task & link.
	clk.Advance(4 * time.Hour)
	if err := svc.SweepExpiredLinks(ctx, clk.Now()); err != nil {
		t.Fatalf("SweepExpiredLinks: %v", err)
	}

	// 2. Five hours later, remote opens lid and delivers late "completed" AND out-of-order "running" events.
	clk.Advance(1 * time.Hour)
	for _, ev := range []peerDelegateEventWire{
		{
			RequestID:       "req_late_complete_1",
			InitiatorLinkID: linkID,
			InitiatorTaskID: taskID,
			Status:          "completed",
			Summary:         "Finished 5 hours later",
		},
		{
			RequestID:       "req_late_running_2",
			InitiatorLinkID: linkID,
			InitiatorTaskID: taskID,
			Status:          "running",
			Summary:         "Stale progress",
		},
	} {
		raw, _ := json.Marshal(ev)
		ackRaw, err := svc.handleInboundDelegateEvent(ctx, peerRow, raw)
		if err != nil {
			t.Fatalf("late %s event should ack cleanly without error, got %v", ev.Status, err)
		}
		if !strings.Contains(string(ackRaw), `"ignored_stale":true`) {
			t.Fatalf("expected ignored_stale=true ack for late %s event, got %s", ev.Status, ackRaw)
		}
	}

	// Verify BOTH peer_links and delegation_tasks remained monotonically failed!
	linkRow, err := pair.ReaderQuery.PeerLink.WithContext(ctx).
		Where(pair.ReaderQuery.PeerLink.ID.Eq(linkID)).First()
	if err != nil || linkRow.State != "failed" {
		t.Fatalf("expected peer_links.state to stay 'failed', got %+v err=%v", linkRow, err)
	}
	taskRow, err := pair.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(pair.ReaderQuery.DelegationTask.ID.Eq(taskID)).First()
	if err != nil || taskRow.Status != "failed" {
		t.Fatalf("expected delegation_tasks.status to stay 'failed', got %+v err=%v", taskRow, err)
	}
}

func TestDecisionWantsApproveShorthandStrings(t *testing.T) {
	cases := []struct {
		name string
		dec  any
		want bool
	}{
		{name: "plain deny", dec: "deny", want: false},
		{name: "uppercase DENY", dec: " DENY ", want: false},
		{name: "plain reject", dec: "reject", want: false},
		{name: "raw json string deny", dec: json.RawMessage(`"deny"`), want: false},
		{name: "raw json string reject", dec: json.RawMessage(`"reject"`), want: false},
		{name: "object deny", dec: map[string]string{"decision": "deny"}, want: false},
		{name: "object reject", dec: map[string]string{"decision": "reject"}, want: false},
		{name: "plain allow_once", dec: "allow_once", want: true},
		{name: "plain always_allow", dec: "always_allow", want: true},
		{name: "object always_allow", dec: map[string]string{"decision": "always_allow"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decisionWantsApprove(tc.dec); got != tc.want {
				t.Fatalf("decisionWantsApprove(%#v) = %v, want %v", tc.dec, got, tc.want)
			}
		})
	}
}

type fakeTriggerTransport struct {
	mu      sync.Mutex
	online  bool
	calls   int
	onFirst func()
	blockCh chan struct{}
	doneCh  chan struct{}
}

func (f *fakeTriggerTransport) Start(context.Context) error               { return nil }
func (f *fakeTriggerTransport) Close(context.Context) error               { return nil }
func (f *fakeTriggerTransport) EnsurePeerLoop(string)                     {}
func (f *fakeTriggerTransport) EnsurePeerLoopAfter(string, time.Duration) {}
func (f *fakeTriggerTransport) StopPeerLoop(string, int, string) int      { return 0 }
func (f *fakeTriggerTransport) IsOnline(string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.online
}

func (f *fakeTriggerTransport) SendRPC(_ context.Context, _ string, _ string, _ string, _ json.RawMessage, _ time.Duration) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	if n == 1 {
		if f.onFirst != nil {
			f.onFirst()
		}
		<-f.blockCh
	}
	if n == 2 && f.doneCh != nil {
		close(f.doneCh)
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func TestTriggerOutboxDrainRetriggersDuringInFlightDrain(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 16)
	peerRow := seedPairedServer(t, pair, "srv_retrigger", "retrigger-peer", "sha256:fpretrig")
	ctx := context.Background()

	ft := &fakeTriggerTransport{
		online:  true,
		blockCh: make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	svc.transport = ft

	// Enqueue first item and start draining; while item 1 RPC is in-flight,
	// enqueue item 2 and fire TriggerOutboxDrain -> drainAgain dirty flag MUST
	// immediately trigger a second drain pass upon completion of pass 1.
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, err := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
			PeerID:          peerRow.ID,
			ConversationKey: "conv_retrig_1",
			RequestID:       "req_retrig_1",
			Method:          rpcMethodBotsSync,
			Payload:         map[string]any{"n": 1},
		}, clk.Now())
		return nil, err
	}); err != nil {
		t.Fatalf("enqueue item 1: %v", err)
	}

	ft.onFirst = func() {
		_ = pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, err := svc.EnqueueOutboxInTx(ctx, tx, OutboxEnqueueInput{
				PeerID:          peerRow.ID,
				ConversationKey: "conv_retrig_2",
				RequestID:       "req_retrig_2",
				Method:          rpcMethodBotsSync,
				Payload:         map[string]any{"n": 2},
			}, clk.Now())
			return nil, err
		})
		svc.TriggerOutboxDrain(ctx, peerRow.ID)
		close(ft.blockCh)
	}

	svc.TriggerOutboxDrain(ctx, peerRow.ID)
	select {
	case <-ft.doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("expected drainAgain dirty flag to immediately drain second outbox item")
	}

	closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = svc.Close(closeCtx)

	var ackedCnt int64
	if err := pair.ReaderDB.WithContext(ctx).Model(&model.PeerOutbox{}).
		Where("peer_id = ? AND status = ?", peerRow.ID, OutboxStatusAcked).
		Count(&ackedCnt).Error; err != nil {
		t.Fatalf("count acked: %v", err)
	}
	if ackedCnt != 2 {
		t.Fatalf("expected both outbox items acked via drainAgain retrigger, got %d", ackedCnt)
	}
}

func TestInboundOrphanRecoveryUnifiesRestartedSemantics(t *testing.T) {
	clk := newSyncClock(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	svc, pair := openTestPeerService(t, clk, 16)
	peerRow := seedPairedServer(t, pair, "srv_orphan_init", "orphan-init", "sha256:fporph")
	ctx := context.Background()
	nowISO := dal.FormatISO(clk.Now())

	linkID, _ := constants.NewPrefixedID(constants.PrefixPeerLink)
	startWireBytes, _ := json.Marshal(peerDelegateStartWire{
		InitiatorLinkID: "plink_remote_init_1",
		InitiatorTaskID: "task_remote_init_1",
	})
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.PeerLink.WithContext(ctx).Create(&model.PeerLink{
			ID: linkID, PeerID: peerRow.ID, PeerServerID: peerRow.ServerID,
			Direction: "inbound", Kind: "delegate", OriginHop: 1,
			ConversationKey: "plink_remote_init_1", LocalRefID: "task_local_orphan_1",
			RemoteRefID: "task_remote_init_1", RemoteBotRef: "worker-bot",
			State: "running", Freshness: freshnessLive,
			PayloadJSON: string(startWireBytes), CreatedAt: nowISO, UpdatedAt: nowISO,
		})
	}); err != nil {
		t.Fatalf("seed inbound link: %v", err)
	}

	// Simulate exact swarm.convergeOrphanTaskToFailed payload for dispatch_run=true.
	orphanRes := `{"failure_summary":"Worker run terminated unexpectedly before completing the task.","orphan_recovered":true}`
	note := "Worker run terminated unexpectedly before completing the task."
	task := &model.DelegationTask{
		ID:         "task_local_orphan_1",
		Status:     "failed",
		Revision:   2,
		ResultJSON: &orphanRes,
	}
	disp := &model.DelegationDispatch{
		ID:           "disp_local_orphan_1",
		TaskID:       task.ID,
		Status:       "failed",
		ProgressNote: &note,
	}

	var drainPeerID string
	if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		pid, err := svc.NotifyTaskUpdatedInTx(ctx, tx, task, disp, nowISO)
		drainPeerID = pid
		return nil, err
	}); err != nil {
		t.Fatalf("NotifyTaskUpdatedInTx: %v", err)
	}
	if drainPeerID != peerRow.ID {
		t.Fatalf("expected drainPeerID=%q, got %q", peerRow.ID, drainPeerID)
	}

	obx, err := pair.ReaderQuery.PeerOutbox.WithContext(ctx).
		Where(pair.ReaderQuery.PeerOutbox.PeerID.Eq(peerRow.ID)).First()
	if err != nil {
		t.Fatalf("load enqueued outbox: %v", err)
	}
	var ev peerDelegateEventWire
	if err := json.Unmarshal([]byte(obx.PayloadJSON), &ev); err != nil {
		t.Fatalf("decode outbox event: %v", err)
	}
	if !ev.Restarted || ev.ErrorCode != errno.HostUnavailable.Code || !strings.Contains(string(ev.Result), `"restarted":true`) {
		t.Fatalf("expected unified restarted=true + host.unavailable outbox event, got %+v raw=%s", ev, obx.PayloadJSON)
	}
}

func TestStopOwedCancelVsCompletedBothInterleavings(t *testing.T) {
	goldResult := `{"artifact":"gold-interleave","score":100}`

	seedRunningOutbound := func(t *testing.T, pair *dal.DBPair, peerRow *model.PairedServer, suffix string, nowISO string) (*model.PeerLink, *model.DelegationTask) {
		t.Helper()
		ctx := context.Background()
		botID := "bot_il_" + suffix
		sessID := "sess_il_" + suffix
		taskID := "task_il_" + suffix
		linkID := "plink_il_" + suffix
		link := &model.PeerLink{
			ID: linkID, PeerID: peerRow.ID, PeerServerID: peerRow.ServerID,
			Direction: "outbound", Kind: "delegate", OriginHop: 0,
			ConversationKey: linkID, LocalRefID: taskID, LocalBotID: &botID, LocalSessionID: &sessID,
			RemoteBotRef: "remote-worker", State: "running", StopOwed: 1,
			Freshness: freshnessUnverifiable, PayloadJSON: "{}", CreatedAt: nowISO, UpdatedAt: nowISO,
		}
		task := &model.DelegationTask{
			ID: taskID, SwarmID: "swm_il_" + suffix, CoordinatorSessionID: sessID, OriginBotID: &botID,
			Title: "Interleave " + suffix, SpecJSON: "{}", Status: "running",
			MaxAttempts: 1, Depth: 1, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
		}
		if err := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
				ID: botID, Name: "Lead" + suffix, NameKey: "lead" + suffix,
				DefaultHarnessID: "native", DefaultEffort: "medium", DefaultPermissionMode: "accept_edits",
				Enabled: 1, Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
			}); err != nil {
				return nil, err
			}
			if err := tx.Session.WithContext(ctx).Create(&model.Session{
				ID: sessID, BotID: botID, SessionKind: "home", Title: "Home",
				HarnessID: "native", Revision: 1, CreatedAt: nowISO, UpdatedAt: nowISO,
			}); err != nil {
				return nil, err
			}
			if err := tx.DelegationTask.WithContext(ctx).Create(task); err != nil {
				return nil, err
			}
			return nil, tx.PeerLink.WithContext(ctx).Create(link)
		}); err != nil {
			t.Fatalf("seed %s: %v", suffix, err)
		}
		return link, task
	}

	t.Run("completed_event_first_then_late_cancel_ack", func(t *testing.T) {
		clk := newSyncClock(time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC))
		svc, pair := openTestPeerService(t, clk, 16)
		peerRow := seedPairedServer(t, pair, "srv_il_1", "il-1", "sha256:fpil1")
		nowISO := dal.FormatISO(clk.Now())
		link, task := seedRunningOutbound(t, pair, peerRow, "a", nowISO)
		ctx := context.Background()

		// 1) Remote completed event arrives first.
		evRaw, _ := json.Marshal(peerDelegateEventWire{
			RequestID:       "req_il_a_done",
			InitiatorLinkID: link.ID,
			InitiatorTaskID: task.ID,
			Status:          "completed",
			Result:          json.RawMessage(goldResult),
		})
		if _, err := svc.handleInboundDelegateEvent(ctx, peerRow, evRaw); err != nil {
			t.Fatalf("handleInboundDelegateEvent: %v", err)
		}
		// 2) Late cancel ACK arrives afterwards (even if it claimed cancelled).
		res, err := svc.commitConfirmedPeerCancel(ctx, link, task, peerDelegateCancelAck{
			OK: true, RunCancelled: false, Status: "cancelled",
		}, nil, nowISO)
		if err != nil {
			t.Fatalf("commitConfirmedPeerCancel: %v", err)
		}
		if res.Status != "completed" || res.StopOwed {
			t.Fatalf("expected completed with stop_owed=false, got %+v", res)
		}
		gotTask, _ := pair.ReaderQuery.DelegationTask.WithContext(ctx).Where(pair.ReaderQuery.DelegationTask.ID.Eq(task.ID)).First()
		gotLink, _ := pair.ReaderQuery.PeerLink.WithContext(ctx).Where(pair.ReaderQuery.PeerLink.ID.Eq(link.ID)).First()
		if gotTask.Status != "completed" || gotLink.State != "completed" || gotLink.StopOwed != 0 ||
			gotTask.ResultJSON == nil || !strings.Contains(*gotTask.ResultJSON, "gold-interleave") {
			t.Fatalf("lost completed state/result: task=%+v link=%+v", gotTask, gotLink)
		}
	})

	t.Run("cancel_ack_with_completed_first_then_late_completed_event", func(t *testing.T) {
		clk := newSyncClock(time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC))
		svc, pair := openTestPeerService(t, clk, 16)
		peerRow := seedPairedServer(t, pair, "srv_il_2", "il-2", "sha256:fpil2")
		nowISO := dal.FormatISO(clk.Now())
		link, task := seedRunningOutbound(t, pair, peerRow, "b", nowISO)
		ctx := context.Background()

		// 1) Cancel ACK returns first carrying remote's authoritative completed + ResultJSON.
		res, err := svc.commitConfirmedPeerCancel(ctx, link, task, peerDelegateCancelAck{
			OK: true, RunCancelled: false, Status: "completed", Result: json.RawMessage(goldResult),
		}, nil, nowISO)
		if err != nil {
			t.Fatalf("commitConfirmedPeerCancel: %v", err)
		}
		if res.Status != "completed" || res.StopOwed {
			t.Fatalf("expected completed with stop_owed=false, got %+v", res)
		}
		// 2) Duplicate remote completed event arrives afterwards -> ignored_stale without regression.
		evRaw, _ := json.Marshal(peerDelegateEventWire{
			RequestID:       "req_il_b_done",
			InitiatorLinkID: link.ID,
			InitiatorTaskID: task.ID,
			Status:          "completed",
			Result:          json.RawMessage(goldResult),
		})
		ackRaw, err := svc.handleInboundDelegateEvent(ctx, peerRow, evRaw)
		if err != nil || !strings.Contains(string(ackRaw), `"ignored_stale":true`) {
			t.Fatalf("expected ignored_stale ack on trailing completed event, got raw=%s err=%v", ackRaw, err)
		}
		gotTask, _ := pair.ReaderQuery.DelegationTask.WithContext(ctx).Where(pair.ReaderQuery.DelegationTask.ID.Eq(task.ID)).First()
		gotLink, _ := pair.ReaderQuery.PeerLink.WithContext(ctx).Where(pair.ReaderQuery.PeerLink.ID.Eq(link.ID)).First()
		if gotTask.Status != "completed" || gotLink.State != "completed" || gotLink.StopOwed != 0 ||
			gotTask.ResultJSON == nil || !strings.Contains(*gotTask.ResultJSON, "gold-interleave") {
			t.Fatalf("lost completed state/result: task=%+v link=%+v", gotTask, gotLink)
		}
	})
}
