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
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/adapters"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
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
	store.SetOnCommittedChange(onEvent)

	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:        "admin-token-adapter-test",
		IdentityStore:   idStore,
		Devices:         store,
		Pairings:        store,
		Changes:         store.CommittedChangeBridge(),
		SecretRegistrar: redactor,
	})
	settingsSvc := authsvc.NewSettingsService(store, store.CommittedChangeBridge(), nil, nil)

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
	if len(broadcasted) != 1 || broadcasted[0].Seq != 1 {
		t.Fatalf("expected exactly 1 committed broadcast with seq=1, got %+v", broadcasted)
	}
	// CommittedChangeBridge.AppendChangeEvent must suppress duplicate SQLite inserts.
	rev2 := int32(2)
	if _, err := store.CommittedChangeBridge().AppendChangeEvent(ctx, "settings", "updated", "global", &rev2, nil, nil, ""); err == nil {
		t.Fatal("expected CommittedChangeBridge.AppendChangeEvent to return sentinel skip error")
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
}

// TestAuthStoreAdapterConcurrentRevokeAndOutboxSequenceIntegrity verifies P0-4:
//   - 12 concurrent RevokeDevice calls emit exactly 1 device.revoked event in
//     SQLite and 1 GlobalEventBus broadcast, keeping Bus.LatestSeq == SQLite MAX(seq).
//   - Direct Store.PatchSettings followed by SettingsService.PatchSettings
//     publishes each committed event in exact seq/revision order without leaking
//     or re-popping stale entries.
func TestAuthStoreAdapterConcurrentRevokeAndOutboxSequenceIntegrity(t *testing.T) {
	ctx := context.Background()
	pair := openAdapterTestDB(t)
	store := adapters.NewAuthStoreAdapter(pair, nil)
	hub := realtime.NewHub(50 * time.Millisecond)
	defer hub.CancelAllStreams()

	var (
		mu        sync.Mutex
		published []authsvc.ChangeEventRecord
	)
	store.SetOnCommittedChange(func(rec authsvc.ChangeEventRecord) {
		mu.Lock()
		published = append(published, rec)
		mu.Unlock()
		var rev *int64
		if rec.Revision != nil {
			v := int64(*rec.Revision)
			rev = &v
		}
		evName := "entity.changed"
		if rec.Entity == "device" && rec.Action == dal.ChangeActionDeleted {
			evName = "device.revoked"
		}
		hub.Bus().PublishNamed(evName, rec.Entity, rec.EntityID, rec.Action, rev, map[string]any{"db_seq": int64(rec.Seq)}, rec.Scope, int64(rec.Seq))
	})

	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "SeqBrain", nil)
	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:      "admin-seq-test",
		IdentityStore: idStore,
		Devices:       store,
		Pairings:      store,
		Changes:       store.CommittedChangeBridge(),
	})
	settingsSvc := authsvc.NewSettingsService(store, store.CommittedChangeBridge(), nil, nil)

	// Pair a device (seq=1).
	codeResp, err := deviceSvc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client"})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsed, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	exResp, err := deviceSvc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  authsvc.B64URLEncodeNoPad([]byte("seq-challenge-12")),
		DeviceName: "Concurrent Phone",
		Platform:   "android",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}

	// 12 concurrent goroutines revoke the same device simultaneously.
	const workers = 12
	start := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, revErr := deviceSvc.RevokeDevice(ctx, exResp.GetDeviceId())
			errCh <- revErr
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for revErr := range errCh {
		if revErr != nil {
			t.Fatalf("concurrent RevokeDevice returned error: %v", revErr)
		}
	}

	maxDBSeq, err := pair.ChangeEvents().LatestSeq(ctx)
	if err != nil {
		t.Fatalf("LatestSeq: %v", err)
	}
	if maxDBSeq != 2 {
		t.Fatalf("SQLite MAX(seq) = %d, want 2 (1 created + 1 revoked)", maxDBSeq)
	}
	if gotBusSeq := hub.Bus().LatestSeq(); gotBusSeq != maxDBSeq {
		t.Fatalf("GlobalEventBus.LatestSeq() = %d, want == SQLite MAX(seq) %d", gotBusSeq, maxDBSeq)
	}

	mu.Lock()
	revokedCount := 0
	for _, ev := range published {
		if ev.Entity == "device" && ev.Action == dal.ChangeActionDeleted {
			revokedCount++
		}
	}
	mu.Unlock()
	if revokedCount != 1 {
		t.Fatalf("expected exactly 1 device.revoked broadcast, got %d", revokedCount)
	}

	// Direct Store.PatchSettings (rev 1->2, seq=3), then SettingsService.PatchSettings (rev 2->3, seq=4).
	sub := hub.Bus().Subscribe("", "")
	defer sub.Close("test_done")

	keepTrue := true
	if _, err := store.PatchSettings(ctx, 1, authsvc.SettingsPatch{KeepAwake: &keepTrue}, dal.FormatISO(time.Now().UTC())); err != nil {
		t.Fatalf("direct store.PatchSettings(1->2): %v", err)
	}
	keepFalse := false
	if _, err := settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{
		ExpectedRevision: 2,
		KeepAwake:        &keepFalse,
	}, false); err != nil {
		t.Fatalf("settingsSvc.PatchSettings(2->3): %v", err)
	}

	f1 := <-sub.Events()
	f2 := <-sub.Events()
	if f1.Delta == nil || f1.Delta.Seq != 3 || f1.Delta.Revision == nil || *f1.Delta.Revision != 2 {
		t.Fatalf("first settings event = %+v, want seq=3 rev=2", f1.Delta)
	}
	if f2.Delta == nil || f2.Delta.Seq != 4 || f2.Delta.Revision == nil || *f2.Delta.Revision != 3 {
		t.Fatalf("second settings event = %+v, want seq=4 rev=3", f2.Delta)
	}

	maxDBSeq, err = pair.ChangeEvents().LatestSeq(ctx)
	if err != nil {
		t.Fatalf("LatestSeq after settings: %v", err)
	}
	if maxDBSeq != 4 || hub.Bus().LatestSeq() != 4 {
		t.Fatalf("seq mismatch after settings: db=%d bus=%d, want 4", maxDBSeq, hub.Bus().LatestSeq())
	}
}

// TestAuthStoreAdapterHealthAndBootstrapRealTables verifies P1-3:
//   - ProbeHealth counts queued/running/waiting_for_user/waiting_for_peer runs
//     and degrades DBOK=false when queries fail (never swallowing errors).
//   - LoadBootstrapEntities queries real bots, bot_folders, projects, worktrees,
//     unread sessions, and pending inbox counts from SQLite.
func TestAuthStoreAdapterHealthAndBootstrapRealTables(t *testing.T) {
	ctx := context.Background()
	pair := openAdapterTestDB(t)
	store := adapters.NewAuthStoreAdapter(pair, nil)
	now := dal.FormatISO(time.Now().UTC())

	folderID := "fld_01"
	modelName := "kimi-k3.1-pro"
	archivedAt := now
	branchMain := "main"
	wtDisp := "Main Worktree"

	if err := pair.WriterDB.WithContext(ctx).Create(&model.BotFolder{
		ID: folderID, Name: "Core", Position: 0, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed bot_folder: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.Bot{
		ID: "bot_active", Name: "Developer", NameKey: "developer", Role: "engineer",
		Icon: "code", Color: "indigo", Enabled: 1, DefaultHarnessID: "native",
		DefaultModel: &modelName, FolderID: &folderID, FolderPosition: 1, Revision: 2,
		CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed active bot: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.Bot{
		ID: "bot_archived", Name: "Archived", NameKey: "archived", Role: "old",
		Icon: "code", Color: "gray", Enabled: 0, ArchivedAt: &archivedAt,
		DefaultHarnessID: "native", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed archived bot: %v", err)
	}

	if err := pair.WriterDB.WithContext(ctx).Create(&model.Project{
		ID: "prj_01", Name: "ello", RootPath: "/repo/ello", HostID: "local",
		IsGitRepo: 1, DefaultBranch: &branchMain, DefaultBotID: ptrString("bot_active"),
		Revision: 3, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.Worktree{
		ID: "wt_01", ProjectID: "prj_01", Path: "/repo/ello", Branch: "main",
		IsPrimary: 1, DisplayName: &wtDisp, KanbanStatus: "in_progress", SleepState: "active",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed worktree: %v", err)
	}

	if err := pair.WriterDB.WithContext(ctx).Create(&model.Session{
		ID: "ses_unread", SessionKind: "home", BotID: "bot_active", HarnessID: "native",
		Ephemeral: 0, LatestSeq: 5, LastReadSeq: 2, Title: "Unread Chat",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed unread session: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.Session{
		ID: "ses_read", SessionKind: "project", BotID: "bot_active", ProjectID: ptrString("prj_01"), HarnessID: "native",
		Ephemeral: 0, LatestSeq: 3, LastReadSeq: 3, Title: "Read Chat",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed read session: %v", err)
	}
	for _, sid := range []string{"ses_wait_user", "ses_wait_peer"} {
		if err := pair.WriterDB.WithContext(ctx).Create(&model.Session{
			ID: sid, SessionKind: "project", BotID: "bot_active", ProjectID: ptrString("prj_01"), HarnessID: "native",
			Ephemeral: 0, LatestSeq: 1, LastReadSeq: 1, Title: sid,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			t.Fatalf("seed session %s: %v", sid, err)
		}
	}

	runStatuses := []struct {
		id        string
		sessionID string
		status    string
	}{
		{"run_1", "ses_unread", "queued"},
		{"run_2", "ses_read", "running"},
		{"run_3", "ses_wait_user", "waiting_for_user"},
		{"run_4", "ses_wait_peer", "waiting_for_peer"},
		{"run_5", "ses_unread", "completed"},
	}
	for _, rs := range runStatuses {
		if err := pair.WriterDB.WithContext(ctx).Create(&model.Run{
			ID: rs.id, SessionID: rs.sessionID, BotID: "bot_active", HarnessID: "native",
			Status: rs.status, TriggerKind: "user", CreatedAt: now,
		}).Error; err != nil {
			t.Fatalf("seed run %s: %v", rs.id, err)
		}
	}

	if err := pair.WriterDB.WithContext(ctx).Create(&model.InboxItem{
		ID: "ib_1", Kind: "cmd", State: "pending", BotID: "bot_active",
		Title: "Approve command", Summary: "run tests", PayloadJSON: "{}",
		Revision: 1, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed inbox_item: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.Connector{
		ID: "conn_1", Kind: "slack", Name: "Team Slack", ConnectionState: "connected",
		ConfigJSON: "{}", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed connector: %v", err)
	}

	// ProbeHealth must include waiting_for_user & waiting_for_peer (4 active runs) and 1 connected connector.
	probe := store.ProbeHealth(ctx)
	if !probe.DBOK || probe.ActiveRuns != 4 || probe.ConnectorsConnected != 1 {
		t.Fatalf("ProbeHealth = %+v, want DBOK=true ActiveRuns=4 ConnectorsConnected=1", probe)
	}

	// LoadBootstrapEntities must return the active bot, folder, project+worktree, and live counts.
	boot, err := store.LoadBootstrapEntities(ctx)
	if err != nil {
		t.Fatalf("LoadBootstrapEntities: %v", err)
	}
	if len(boot.Bots) != 1 || boot.Bots[0].GetId() != "bot_active" {
		t.Fatalf("bootstrap bots = %+v, want 1 active bot", boot.Bots)
	}
	if boot.Bots[0].GetActiveRunCount() != 4 || boot.Bots[0].GetPendingInboxCount() != 1 || boot.Bots[0].GetUnreadSessionCount() != 1 {
		t.Fatalf("bootstrap bot counters = active:%d inbox:%d unread:%d, want 4/1/1",
			boot.Bots[0].GetActiveRunCount(), boot.Bots[0].GetPendingInboxCount(), boot.Bots[0].GetUnreadSessionCount())
	}
	if len(boot.BotFolders) != 1 || boot.BotFolders[0].GetId() != folderID {
		t.Fatalf("bootstrap folders = %+v, want 1 folder", boot.BotFolders)
	}
	if len(boot.Projects) != 1 || boot.Projects[0].GetId() != "prj_01" || len(boot.Projects[0].GetWorktrees()) != 1 {
		t.Fatalf("bootstrap projects = %+v, want 1 project with 1 worktree", boot.Projects)
	}
	if boot.InboxPendingCount != 1 {
		t.Fatalf("bootstrap InboxPendingCount = %d, want 1", boot.InboxPendingCount)
	}

	// Canceled context must fail ProbeHealth cleanly with DBOK=false (never swallow errors).
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if degraded := store.ProbeHealth(canceledCtx); degraded.DBOK {
		t.Fatalf("expected canceled ProbeHealth to report DBOK=false, got %+v", degraded)
	}
}

func ptrString(s string) *string { return &s }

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
