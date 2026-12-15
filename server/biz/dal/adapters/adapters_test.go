package adapters_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	"github.com/LunaY77/ello/server/biz/mw"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

func openAdapterTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "adapters.db")
	pair, err := dal.Open(context.Background(), dal.Options{
		Path:               dbPath,
		ReaderMaxOpenConns: 4,
		BusyTimeoutMS:      5000,
	})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair
}

func TestIdempotencyStoreAdapterSQLitePersistence(t *testing.T) {
	ctx := context.Background()
	pair := openAdapterTestDB(t)
	store := adapters.NewIdempotencyStoreAdapter(pair, time.Hour)

	rec := mw.IdempotencyRecord{
		Key:         "idem-key-1",
		Method:      http.MethodPatch,
		Route:       "/v1/settings",
		BodySHA256:  mw.CanonicalBodySHA256([]byte(`{"expected_revision":1,"keep_awake":true}`)),
		StatusCode:  http.StatusOK,
		ContentType: "application/json; charset=utf-8",
		Response:    []byte(`{"revision":2,"keep_awake":true}`),
	}
	if err := store.Save(ctx, rec); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, found, err := store.Get(ctx, "idem-key-1")
	if err != nil || !found || got == nil {
		t.Fatalf("Get = (%+v, %v, %v)", got, found, err)
	}
	if got.StatusCode != rec.StatusCode || got.ContentType != rec.ContentType || string(got.Response) != string(rec.Response) {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", got, rec)
	}
}

func TestNetGuardPeerClassifierAndTailscaleWhoIs(t *testing.T) {
	ctx := context.Background()

	tsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/whois" || r.Header.Get("Sec-Tailscale") != "localapi" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("addr") == "100.64.1.10" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Node":        map[string]any{"ID": 1, "Name": "phone.ts.net."},
				"UserProfile": map[string]any{"LoginName": "owner@example.com"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer tsSrv.Close()

	tsClient := netguard.NewTailscaleClient(netguard.TailscaleConfig{
		BaseURL: tsSrv.URL,
		Timeout: 2 * time.Second,
	})
	classifier := adapters.NewNetGuardPeerClassifier(adapters.PeerClassifierConfig{
		Policy:                netguard.SourcePolicy{AllowPublic: false, RefusePublic: true},
		TailscaleClient:       tsClient,
		RequireTailscaleWhoIs: true,
	})

	cases := []struct {
		name       string
		ip         string
		wantAllow  bool
		wantReason string
	}{
		{name: "loopback_allowed", ip: "127.0.0.1", wantAllow: true},
		{name: "lan_allowed", ip: "192.168.1.50", wantAllow: true},
		{name: "tailscale_known_peer_allowed", ip: "100.64.1.10", wantAllow: true},
		{name: "tailscale_unknown_peer_denied", ip: "100.64.1.99", wantAllow: false, wantReason: "tailscale_whois_denied"},
		{name: "public_ip_denied", ip: "203.0.113.10", wantAllow: false, wantReason: "network_boundary_denied"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := netip.MustParseAddr(tc.ip)
			allowed, reason := classifier.IsAllowedPeer(ctx, addr)
			if allowed != tc.wantAllow || reason != tc.wantReason {
				t.Fatalf("IsAllowedPeer(%s) = (%v, %q), want (%v, %q)", tc.ip, allowed, reason, tc.wantAllow, tc.wantReason)
			}
		})
	}
}
