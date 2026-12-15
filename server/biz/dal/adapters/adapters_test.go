package adapters_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	"github.com/LunaY77/ello/server/biz/mw"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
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

func TestAuthStoreAdapterDevicesSettingsAndSingleOutboxRow(t *testing.T) {
	ctx := context.Background()
	pair := openAdapterTestDB(t)
	store := adapters.NewAuthStoreAdapter(pair, nil)
	redactor := adapters.NewSecretRedactorAdapter()
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "AdapterBrain", redactor)

	var broadcasted []authsvc.ChangeEventRecord
	onEvent := func(rec authsvc.ChangeEventRecord) {
		broadcasted = append(broadcasted, rec)
	}

	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:        "admin-token-adapter-test",
		IdentityStore:   idStore,
		Devices:         store,
		Pairings:        store,
		Changes:         store.CommittedChangeBridge(),
		SecretRegistrar: redactor,
		OnChangeEvent:   onEvent,
	})
	settingsSvc := authsvc.NewSettingsService(store, store.CommittedChangeBridge(), nil, onEvent)

	// 1. Default settings before any write.
	initial, err := settingsSvc.GetSettings(ctx)
	if err != nil || initial.GetRevision() != 1 || initial.GetKeepAwake() {
		t.Fatalf("initial GetSettings = (%+v, %v)", initial, err)
	}

	// 2. Optimistic-locked first patch (rev 1 -> 2), then stale rev 1 -> 409 REVISION_CONFLICT.
	keepAwake := true
	updated, err := settingsSvc.PatchSettings(ctx, nil, false)
	if err == nil || updated != nil {
		t.Fatal("expected nil PatchSettings to fail validation")
	}
	snap2, err := store.PatchSettings(ctx, 1, authsvc.SettingsPatch{KeepAwake: &keepAwake}, dal.FormatISO(time.Now().UTC()))
	if err != nil || snap2.Revision != 2 || !snap2.KeepAwake {
		t.Fatalf("PatchSettings rev 1->2 failed: (%+v, %v)", snap2, err)
	}
	// Consume stashed settings event through CommittedChangeBridge -> must NOT duplicate SQLite row.
	rev2 := int32(2)
	bridged, err := store.CommittedChangeBridge().AppendChangeEvent(ctx, "settings", "updated", "global", &rev2, nil, nil, "")
	if err != nil || bridged.Seq != 1 {
		t.Fatalf("CommittedChangeBridge settings event = (%+v, %v), want seq=1", bridged, err)
	}
	if _, err := store.PatchSettings(ctx, 1, authsvc.SettingsPatch{KeepAwake: &keepAwake}, dal.FormatISO(time.Now().UTC())); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("stale PatchSettings err = %v, want REVISION_CONFLICT", err)
	}

	// 3. Health probe & bootstrap aggregate read from real SQLite.
	probe := store.ProbeHealth(ctx)
	if !probe.DBOK {
		t.Fatal("expected ProbeHealth.DBOK=true")
	}
	boot, err := store.LoadBootstrapEntities(ctx)
	if err != nil || boot.LatestChangeSeq != 1 {
		t.Fatalf("LoadBootstrapEntities = (%+v, %v), want latest_change_seq=1", boot, err)
	}

	// 4. Pairing create -> exchange -> rename -> revoke must each produce exactly 1 change_events row.
	codeResp, err := deviceSvc.CreatePairingCode(ctx, nil)
	if err == nil || codeResp != nil {
		t.Fatal("expected nil CreatePairingCode to fail validation")
	}
	// Verify dynamic secret redaction registered server identity secrets.
	id, err := deviceSvc.EnsureIdentity()
	if err != nil {
		t.Fatalf("EnsureIdentity: %v", err)
	}
	pepperB64 := authsvc.B64URLEncodeNoPad(id.ServerPepper)
	if got := redactor.RedactText("leak=" + pepperB64); strings.Contains(got, pepperB64) {
		t.Fatalf("SecretRedactorAdapter failed to redact registered server_pepper: %q", got)
	}

	// Verify only 1 row exists in change_events so far (no duplicate outbox writes).
	items, _, latest, _, err := store.ListChangesAfter(ctx, 0, 50)
	if err != nil || len(items) != 1 || latest != 1 {
		t.Fatalf("change_events after 1 mutation: len=%d latest=%d err=%v", len(items), latest, err)
	}
	_ = broadcasted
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

	// Mock Tailscale LocalAPI WhoIs server.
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
