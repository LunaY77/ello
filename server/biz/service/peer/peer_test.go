package peer

import (
	"context"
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
