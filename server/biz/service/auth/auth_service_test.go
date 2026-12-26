package auth_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/app"
	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/handler/realtime"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func openAuthTestDB(t *testing.T, clock func() time.Time) *dal.DBPair {
	t.Helper()
	pair, err := dal.Open(context.Background(), dal.Options{
		Path:  ":memory:",
		Clock: clock,
	})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })
	return pair
}

func ptrInt32(v int32) *int32    { return &v }
func ptrString(s string) *string { return &s }

type recordingNotifier struct {
	mu     sync.Mutex
	kicks  []kickCall
	active map[string]bool
}

type kickCall struct {
	deviceID  string
	closeCode int
	reason    string
}

func (n *recordingNotifier) KickDevice(deviceID string, closeCode int, reason string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.kicks = append(n.kicks, kickCall{deviceID: deviceID, closeCode: closeCode, reason: reason})
	delete(n.active, deviceID)
	return 1
}

func (n *recordingNotifier) HasDeviceConnections(deviceID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.active[deviceID]
}

func TestCrossLanguageEd25519PairingVectorAndURI(t *testing.T) {
	seedHex := "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		t.Fatalf("decode seed: %v", err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	const wantPubHex = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	if got := hex.EncodeToString(pub); got != wantPubHex {
		t.Fatalf("derived pubkey hex = %s, want %s", got, wantPubHex)
	}

	pubHash := sha256.Sum256(pub)
	wantFP := authsvc.B64URLEncodeNoPad(pubHash[:8])
	gotFP, err := authsvc.ComputePublicKeyFingerprint(pub)
	if err != nil {
		t.Fatalf("ComputePublicKeyFingerprint: %v", err)
	}
	if gotFP != wantFP || len(gotFP) != 11 {
		t.Fatalf("fp = %q (len=%d), want %q (len=11)", gotFP, len(gotFP), wantFP)
	}

	idPath := filepath.Join(t.TempDir(), "server_identity.json")
	pepper := make([]byte, 32)
	for i := range pepper {
		pepper[i] = byte(i + 1)
	}
	compatJSON := `{
  "version": 1,
  "server_id": "srv_01JFAKE0000000000000000001",
  "server_name": "Windows Main Brain",
  "server_pepper_b64": "` + authsvc.B64URLEncodeNoPad(pepper) + `",
  "ed25519_private_key_b64": "` + authsvc.B64URLEncodeNoPad(seed) + `",
  "ed25519_public_key_b64": "` + authsvc.B64URLEncodeNoPad(pub) + `",
  "created_at": "2026-12-15T00:00:00.000Z"
}
`
	if err := os.WriteFile(idPath, []byte(compatJSON), 0o600); err != nil {
		t.Fatalf("write server_identity.json: %v", err)
	}
	store := authsvc.NewServerIdentityStore(idPath, "", nil)
	identity, err := store.LoadOrCreate()
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if identity.ServerFingerprint != wantFP {
		t.Fatalf("loaded fp = %q, want %q", identity.ServerFingerprint, wantFP)
	}

	codeBytes := make([]byte, 16)
	chalBytes := make([]byte, 16)
	for i := 0; i < 16; i++ {
		codeBytes[i] = byte(i + 9)
		chalBytes[i] = byte(i + 1)
	}
	code := authsvc.B64URLEncodeNoPad(codeBytes)
	challenge := authsvc.B64URLEncodeNoPad(chalBytes)
	deviceID := "dev_01JFAKE0000000000000000002"
	codeHash := authsvc.ComputeCodeHash(code)

	wantMsg := "pairing_exchange_v1|" + challenge + "|" + identity.ServerID + "|" + deviceID + "|" + codeHash
	gotMsg := string(authsvc.BuildPairingExchangeMessage(challenge, identity.ServerID, deviceID, codeHash))
	if gotMsg != wantMsg {
		t.Fatalf("signing payload mismatch:\n got: %q\nwant: %q", gotMsg, wantMsg)
	}

	sig := identity.SignPairingExchange(challenge, deviceID, codeHash)
	if !authsvc.VerifyPairingExchangeSignature(identity.ServerPublicKey, wantFP, challenge, identity.ServerID, deviceID, codeHash, sig) {
		t.Fatal("VerifyPairingExchangeSignature failed on valid cross-language vector")
	}
	if authsvc.VerifyPairingExchangeSignature(identity.ServerPublicKey, "AAAAAAAAAAA", challenge, identity.ServerID, deviceID, codeHash, sig) {
		t.Fatal("VerifyPairingExchangeSignature accepted mismatched fingerprint")
	}
	if authsvc.VerifyPairingExchangeSignature(identity.ServerPublicKey, wantFP, code, identity.ServerID, deviceID, codeHash, sig) {
		t.Fatal("VerifyPairingExchangeSignature accepted tampered challenge")
	}

	uri, err := authsvc.FormatPairingURI("http://100.84.12.9:8765", code, wantFP, "ui_client", 2000000000, "direct")
	if err != nil {
		t.Fatalf("FormatPairingURI: %v", err)
	}
	parsed, err := authsvc.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	if parsed.Endpoint != "http://100.84.12.9:8765" || parsed.Role != "ui_client" || parsed.Fingerprint != wantFP || parsed.Code != code {
		t.Fatalf("unexpected parsed URI: %+v", parsed)
	}

	badURIs := []string{
		"ello://attacker@pair?v=1&e=aHR0cDovLzEwMC44NC4xMi45Ojg3NjU&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
		"ello://pair:9999?v=1&e=aHR0cDovLzEwMC44NC4xMi45Ojg3NjU&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
		uri + "#evil",
		uri + "&r=n",
		"ello://pair?v=1&e=aHR0cDovLzEwMC44NC4xMi45Ojg3NjU&c=AAAAAAAAAAAAAAAAAAAAAB&fp=" + wantFP + "&r=u&x=2000000000",
		"ello://pair?v=1&e=" + authsvc.B64URLEncodeNoPad([]byte("http://8.8.8.8:8765")) + "&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
		"ello://pair?v=1&e=" + authsvc.B64URLEncodeNoPad([]byte("http://evil.ts.net.attacker.com:8765")) + "&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
		"ello://pair?v=1&e=" + authsvc.B64URLEncodeNoPad([]byte("http://100.64.1.1:8765/injected")) + "&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
	}
	for _, bad := range badURIs {
		if _, err := authsvc.ParsePairingURI(bad); err == nil {
			t.Fatalf("expected ParsePairingURI to reject smuggled URI: %s", bad)
		}
	}
}

func TestServerIdentityConcurrentFirstBootAndPathSafety(t *testing.T) {
	unsafePaths := []string{
		`\\?\C:\temp\id.json`,
		`\\.\C:\temp\id.json`,
		filepath.Join(t.TempDir(), "identity.json:stream"),
		filepath.Join(t.TempDir(), "identity.json."),
		filepath.Join(t.TempDir(), "NUL.json"),
	}
	for _, p := range unsafePaths {
		s := authsvc.NewServerIdentityStore(p, "", nil)
		if _, err := s.LoadOrCreate(); err == nil {
			t.Fatalf("expected LoadOrCreate to reject unsafe path %q", p)
		}
	}

	sharedPath := filepath.Join(t.TempDir(), "server_identity.json")
	const workers = 16
	results := make([]*authsvc.ServerIdentity, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			st := authsvc.NewServerIdentityStore(sharedPath, "Brain", nil)
			results[idx], errs[idx] = st.LoadOrCreate()
		}(i)
	}
	close(start)
	wg.Wait()

	var winnerID, winnerPub string
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker[%d] LoadOrCreate failed: %v", i, errs[i])
		}
		if winnerID == "" {
			winnerID = results[i].ServerID
			winnerPub = results[i].ServerPublicKey
			continue
		}
		if results[i].ServerID != winnerID || results[i].ServerPublicKey != winnerPub {
			t.Fatalf("concurrent first boot diverged: worker[%d] got (%s,%s), want (%s,%s)", i, results[i].ServerID, results[i].ServerPublicKey, winnerID, winnerPub)
		}
	}
}

func TestPairingSingleConsumeAntiEnumerationAndRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	pair := openAuthTestDB(t, clock)
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "TestBrain", nil)
	notifier := &recordingNotifier{active: make(map[string]bool)}
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:           "local-secret-token",
		DB:                 pair,
		IdentityStore:      idStore,
		RevocationNotifier: notifier,
		EndpointProvider:   func() string { return "http://100.84.12.9:8765" },
		NowFunc:            clock,
	})

	ctx := context.Background()
	codeResp, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{
		Role:          "ui_client",
		TtlSeconds:    ptrInt32(300),
		TransportHint: ptrString("direct"),
	})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsedURI, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}

	challenge := authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef"))
	var okCount atomic.Int32
	var invalidCount atomic.Int32
	var issued *authmodel.PairingExchangeResponse
	var issuedMu sync.Mutex
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			resp, exErr := svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
				Code:       parsedURI.Code,
				Challenge:  challenge,
				DeviceName: "Pixel 9 Pro",
				Platform:   "android",
			}, "100.64.0."+string(rune('1'+idx)))
			if exErr == nil {
				okCount.Add(1)
				issuedMu.Lock()
				issued = resp
				issuedMu.Unlock()
				return
			}
			if errors.Is(exErr, errno.AuthPairingInvalid) {
				invalidCount.Add(1)
				return
			}
			t.Errorf("unexpected error in concurrent exchange: %v", exErr)
		}(i)
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 || invalidCount.Load() != 11 {
		t.Fatalf("expected 1 success and 11 PAIRING_CODE_INVALID, got ok=%d invalid=%d", okCount.Load(), invalidCount.Load())
	}

	if !authsvc.VerifyPairingExchangeSignature(
		issued.GetServerPublicKey(),
		parsedURI.Fingerprint,
		challenge,
		issued.GetServerId(),
		issued.GetDeviceId(),
		authsvc.ComputeCodeHash(parsedURI.Code),
		issued.GetChallengeSignature(),
	) {
		t.Fatal("issued pairing exchange challenge signature failed verification")
	}

	principal, err := svc.VerifyBearerToken(ctx, issued.GetDeviceToken(), "100.64.0.1")
	if err != nil || principal == nil || principal.DeviceID != issued.GetDeviceId() {
		t.Fatalf("VerifyBearerToken failed: principal=%+v err=%v", principal, err)
	}

	expCode, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client", TtlSeconds: ptrInt32(60)})
	if err != nil {
		t.Fatalf("CreatePairingCode(exp): %v", err)
	}
	expParsed, _ := authsvc.ParsePairingURI(expCode.GetUri())
	nowMu.Lock()
	now = now.Add(61 * time.Second)
	nowMu.Unlock()

	_, err = svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       expParsed.Code,
		Challenge:  challenge,
		DeviceName: "Late Phone",
		Platform:   "android",
	}, "100.64.1.1")
	if !errors.Is(err, errno.AuthPairingInvalid) {
		t.Fatalf("expired code error = %v, want PAIRING_CODE_INVALID", err)
	}

	for attempt := range 5 {
		_, err = svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
			Code:       "not-a-valid-code",
			Challenge:  challenge,
			DeviceName: "Brute",
			Platform:   "android",
		}, "100.64.9.9")
		if !errors.Is(err, errno.AuthPairingInvalid) {
			t.Fatalf("attempt %d err = %v, want PAIRING_CODE_INVALID", attempt, err)
		}
	}
	_, err = svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       "not-a-valid-code",
		Challenge:  challenge,
		DeviceName: "Brute",
		Platform:   "android",
	}, "100.64.9.9")
	if !errors.Is(err, errno.RateLimited) {
		t.Fatalf("6th attempt err = %v, want RATE_LIMITED", err)
	}
}

func TestRenameDeviceRejectsBlankAndControlChars(t *testing.T) {
	ctx := context.Background()
	pair := openAuthTestDB(t, nil)
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "Brain", nil)
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		DB:            pair,
		IdentityStore: idStore,
	})
	codeResp, _ := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client", TtlSeconds: ptrInt32(300)})
	parsed, _ := authsvc.ParsePairingURI(codeResp.GetUri())
	exResp, _ := svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef")),
		DeviceName: "My Laptop",
		Platform:   "windows",
	}, "127.0.0.1")

	badNames := []string{"", "   ", "\t\n  ", "bad\x00name", "bad\r\nname", string(make([]rune, 129))}
	for _, bad := range badNames {
		_, err := svc.RenameDevice(ctx, exResp.GetDeviceId(), bad)
		e, ok := errno.AsError(err)
		if !ok || (e.HTTPStatus() != http.StatusBadRequest && e.HTTPStatus() != http.StatusUnprocessableEntity) {
			t.Fatalf("RenameDevice(%q) err = %v, want 400 or 422 *errno.Error", bad, err)
		}
	}

	renamed, err := svc.RenameDevice(ctx, exResp.GetDeviceId(), "  Workstation Pro  ")
	if err != nil || renamed.GetName() != "Workstation Pro" {
		t.Fatalf("RenameDevice valid = (%+v, %v), want Workstation Pro", renamed, err)
	}
}

func TestSettingsOptimisticLockEventsAndBootstrap(t *testing.T) {
	ctx := context.Background()
	pair := openAuthTestDB(t, nil)
	settingsSvc := authsvc.NewSettingsService(pair, nil)
	eventsSvc := authsvc.NewEventsService(pair)
	bootSvc := authsvc.NewBootstrapService("0.2.0", pair, settingsSvc, nil, nil, nil)

	initial, err := settingsSvc.GetSettings(ctx)
	if err != nil || initial.GetRevision() != 1 {
		t.Fatalf("GetSettings = (%+v, %v), want revision=1", initial, err)
	}

	keepAwake := true
	_, err = settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{
		ExpectedRevision: 99,
		KeepAwake:        &keepAwake,
	}, false)
	if !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("stale revision err = %v, want REVISION_CONFLICT", err)
	}

	updated, err := settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{
		ExpectedRevision: 1,
		KeepAwake:        &keepAwake,
	}, false)
	if err != nil || updated.GetRevision() != 2 || !updated.GetKeepAwake() {
		t.Fatalf("PatchSettings = (%+v, %v), want revision=2 keep_awake=true", updated, err)
	}

	page, err := eventsSvc.ListChanges(ctx, 0, 50)
	if err != nil || len(page.GetItems()) != 1 || page.GetResyncRequired() {
		t.Fatalf("ListChanges(after=0) = (%+v, %v)", page, err)
	}
	if err := pair.WriteTx(ctx, func(_ *query.Query) ([]dal.OutboxEvent, error) {
		return []dal.OutboxEvent{
			{Entity: "device", Action: dal.ChangeActionCreated, EntityID: "dev_1"},
			{Entity: "device", Action: dal.ChangeActionUpdated, EntityID: "dev_1"},
		}, nil
	}); err != nil {
		t.Fatalf("seed change_events: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Where("seq <= ?", 2).Delete(&model.ChangeEvent{}).Error; err != nil {
		t.Fatalf("prune change_events: %v", err)
	}
	prunedPage, err := eventsSvc.ListChanges(ctx, 1, 50)
	if err != nil || !prunedPage.GetResyncRequired() {
		t.Fatalf("expected resync_required=true after pruning seq<=2 with after=1, got (%+v, %v)", prunedPage, err)
	}

	health, err := bootSvc.GetHealth(ctx)
	if err != nil || health.GetStatus() != "ok" || health.GetApiSchemaVersion() != 2 {
		t.Fatalf("GetHealth = (%+v, %v)", health, err)
	}
	boot, err := bootSvc.GetBootstrap(ctx)
	if err != nil || boot.GetApiSchemaVersion() != 2 || boot.GetSettings().GetRevision() != 2 {
		t.Fatalf("GetBootstrap = (%+v, %v)", boot, err)
	}
}

func TestAuthServicesDirectDALSingleOutboxAndConcurrency(t *testing.T) {
	ctx := context.Background()
	pair := openAuthTestDB(t, nil)
	hub := realtime.NewHub(50 * time.Millisecond)
	defer hub.CancelAllStreams()

	var (
		mu        sync.Mutex
		published []*model.ChangeEvent
	)
	pair.SetOnCommittedChange(func(row *model.ChangeEvent) {
		mu.Lock()
		published = append(published, row)
		mu.Unlock()
		evName := "entity.changed"
		if row.Entity == "device" && row.Action == dal.ChangeActionDeleted {
			evName = "device.revoked"
		}
		hub.Bus().PublishNamed(evName, row.Entity, row.EntityID, row.Action, row.Revision, map[string]any{"db_seq": row.Seq}, nil, row.Seq)
	})

	redactor := app.NewSecretRedactorAdapter()
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "DirectBrain", redactor)
	deviceSvc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:        "admin-seq-test",
		DB:              pair,
		IdentityStore:   idStore,
		SecretRegistrar: redactor,
	})
	settingsSvc := authsvc.NewSettingsService(pair, nil)

	id, err := deviceSvc.EnsureIdentity()
	if err != nil {
		t.Fatalf("EnsureIdentity: %v", err)
	}
	pepperB64 := authsvc.B64URLEncodeNoPad(id.ServerPepper)
	if got := redactor.RedactText("leak=" + pepperB64); strings.Contains(got, pepperB64) {
		t.Fatalf("SecretRedactorAdapter failed to redact registered server_pepper: %q", got)
	}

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
			t.Fatalf("concurrent RevokeDevice error: %v", revErr)
		}
	}

	maxDBSeq, err := pair.ChangeEvents().LatestSeq(ctx)
	if err != nil || maxDBSeq != 2 || hub.Bus().LatestSeq() != 2 {
		t.Fatalf("after create+concurrent revoke: dbSeq=%d busSeq=%d err=%v, want 2", maxDBSeq, hub.Bus().LatestSeq(), err)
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

	sub := hub.Bus().Subscribe("", "")
	defer sub.Close("test_done")
	keepTrue := true
	if _, err := settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{ExpectedRevision: 1, KeepAwake: &keepTrue}, false); err != nil {
		t.Fatalf("PatchSettings(1->2): %v", err)
	}
	keepFalse := false
	if _, err := settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{ExpectedRevision: 2, KeepAwake: &keepFalse}, false); err != nil {
		t.Fatalf("PatchSettings(2->3): %v", err)
	}
	f1 := <-sub.Events()
	f2 := <-sub.Events()
	if f1.Delta == nil || f1.Delta.Seq != 3 || f1.Delta.Revision == nil || *f1.Delta.Revision != 2 {
		t.Fatalf("first settings event = %+v, want seq=3 rev=2", f1.Delta)
	}
	if f2.Delta == nil || f2.Delta.Seq != 4 || f2.Delta.Revision == nil || *f2.Delta.Revision != 3 {
		t.Fatalf("second settings event = %+v, want seq=4 rev=3", f2.Delta)
	}
}

func TestBootstrapAndHealthRealSQLiteTables(t *testing.T) {
	ctx := context.Background()
	pair := openAuthTestDB(t, nil)
	settingsSvc := authsvc.NewSettingsService(pair, nil)
	bootSvc := authsvc.NewBootstrapService("0.1.0-test", pair, settingsSvc, nil, nil, nil)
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
	for _, s := range []model.Session{
		{ID: "ses_unread", SessionKind: "home", BotID: "bot_active", HarnessID: "native", LatestSeq: 5, LastReadSeq: 2, Title: "Unread", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "ses_read", SessionKind: "project", BotID: "bot_active", ProjectID: ptrString("prj_01"), HarnessID: "native", LatestSeq: 3, LastReadSeq: 3, Title: "Read", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "ses_wait_user", SessionKind: "project", BotID: "bot_active", ProjectID: ptrString("prj_01"), HarnessID: "native", LatestSeq: 1, LastReadSeq: 1, Title: "WaitUser", Revision: 1, CreatedAt: now, UpdatedAt: now},
		{ID: "ses_wait_peer", SessionKind: "project", BotID: "bot_active", ProjectID: ptrString("prj_01"), HarnessID: "native", LatestSeq: 1, LastReadSeq: 1, Title: "WaitPeer", Revision: 1, CreatedAt: now, UpdatedAt: now},
	} {
		if err := pair.WriterDB.WithContext(ctx).Create(&s).Error; err != nil {
			t.Fatalf("seed session %s: %v", s.ID, err)
		}
	}
	for _, rs := range []struct{ id, sid, status string }{
		{"run_1", "ses_unread", "queued"},
		{"run_2", "ses_read", "running"},
		{"run_3", "ses_wait_user", "waiting_for_user"},
		{"run_4", "ses_wait_peer", "waiting_for_peer"},
		{"run_5", "ses_unread", "completed"},
	} {
		if err := pair.WriterDB.WithContext(ctx).Create(&model.Run{
			ID: rs.id, SessionID: rs.sid, BotID: "bot_active", HarnessID: "native",
			Status: rs.status, TriggerKind: "user", CreatedAt: now,
		}).Error; err != nil {
			t.Fatalf("seed run %s: %v", rs.id, err)
		}
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.InboxItem{
		ID: "ib_1", Kind: "cmd", State: "pending", BotID: "bot_active",
		Title: "Approve", Summary: "run tests", PayloadJSON: "{}", Revision: 1, CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed inbox_item: %v", err)
	}
	if err := pair.WriterDB.WithContext(ctx).Create(&model.Connector{
		ID: "conn_1", Kind: "slack", Name: "Team Slack", ConnectionState: "connected",
		ConfigJSON: "{}", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed connector: %v", err)
	}

	health, err := bootSvc.GetHealth(ctx)
	if err != nil || !health.GetDbOk() || health.GetActiveRuns() != 4 || health.GetConnectorsConnected() != 1 {
		t.Fatalf("GetHealth = (%+v, %v), want db_ok=true active_runs=4 connectors=1", health, err)
	}
	boot, err := bootSvc.GetBootstrap(ctx)
	if err != nil || len(boot.GetBots()) != 1 || boot.GetBots()[0].GetActiveRunCount() != 4 || boot.GetBots()[0].GetPendingInboxCount() != 1 || boot.GetBots()[0].GetUnreadSessionCount() != 1 {
		t.Fatalf("GetBootstrap bots = (%+v, %v)", boot, err)
	}
	if len(boot.GetBotFolders()) != 1 || len(boot.GetProjects()) != 1 || len(boot.GetProjects()[0].GetWorktrees()) != 1 || boot.GetInboxPendingCount() != 1 {
		t.Fatalf("GetBootstrap aggregates mismatch: %+v", boot)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if degraded, _ := bootSvc.GetHealth(canceledCtx); degraded.GetDbOk() || degraded.GetStatus() != "degraded" {
		t.Fatalf("expected canceled GetHealth to report degraded/db_ok=false, got %+v", degraded)
	}
}

// TestEventsServiceListChangesWireJSONPatchNeverOmitted verifies that a
// change_events row with NULL patch_json always serializes "patch":{} on the
// wire (never omitted and never null).
func TestEventsServiceListChangesWireJSONPatchNeverOmitted(t *testing.T) {
	ctx := context.Background()
	pair := openAuthTestDB(t, func() time.Time { return time.Date(2026, 4, 20, 12, 0, 0, 0, time.UTC) })
	now := pair.NowISO()

	if err := pair.WriterDB.WithContext(ctx).Create(&model.ChangeEvent{
		Entity:    "bot",
		Action:    "updated",
		EntityID:  "bot_wire_patch",
		ScopeJSON: "{}",
		PatchJSON: nil,
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed change_event: %v", err)
	}

	svc := authsvc.NewEventsService(pair)
	resp, err := svc.ListChanges(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}

	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal ChangeEventsResponse: %v", err)
	}

	var decoded struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal raw wire JSON: %v (%s)", err, string(raw))
	}
	if len(decoded.Items) != 1 {
		t.Fatalf("items len = %d, want 1 (%s)", len(decoded.Items), string(raw))
	}
	patchRaw, ok := decoded.Items[0]["patch"]
	if !ok {
		t.Fatalf("wire JSON omitted patch field: %s", string(raw))
	}
	if got := strings.TrimSpace(string(patchRaw)); got != "{}" {
		t.Fatalf("wire JSON patch = %s, want {} (%s)", got, string(raw))
	}
}

type fakeBootstrapObservability struct {
	summary *authmodel.BootstrapObservabilitySummary
}

func (f fakeBootstrapObservability) ObservabilitySummary() *authmodel.BootstrapObservabilitySummary {
	return f.summary
}

type fakeBootstrapHarnesses struct {
	items []*authmodel.BootstrapHarnessSummary
}

func (f fakeBootstrapHarnesses) ListBootstrapHarnesses(_ context.Context) ([]*authmodel.BootstrapHarnessSummary, error) {
	return f.items, nil
}

// TestStreamTicketPreservesHostIDAndCustomScopes verifies that VerifyStreamTicket
// hydrates the full active device record (including HostID and persisted Scopes)
// so execution_node stream tickets cannot bypass cross-host isolation or forge
// default scopes.
func TestStreamTicketPreservesHostIDAndCustomScopes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	pair := openAuthTestDB(t, func() time.Time { return now })
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "Brain", nil)
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		DB:            pair,
		IdentityStore: idStore,
		NowFunc:       func() time.Time { return now },
	})

	// Default endpoint must use port 18421 (not obsolete 8765).
	codeResp, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "execution_node"})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsedURI, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}
	if parsedURI.Endpoint != "http://127.0.0.1:18421" {
		t.Fatalf("default pairing endpoint = %q, want http://127.0.0.1:18421", parsedURI.Endpoint)
	}

	var chalBytes [16]byte
	chalBytes[0] = 0x55
	exch, err := svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsedURI.Code,
		Challenge:  authsvc.B64URLEncodeNoPad(chalBytes[:]),
		DeviceName: "Node Worker",
		Platform:   "linux",
		HostId:     ptrString("host_real_worker_01"),
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}

	// Override persisted scopes in SQLite to a narrower custom scope set and clear cache.
	if err := pair.WriterDB.WithContext(ctx).
		Model(&model.PairedDevice{}).
		Where("id = ?", exch.GetDeviceId()).
		Update("scopes_json", `["host:bridge"]`).Error; err != nil {
		t.Fatalf("update custom scopes: %v", err)
	}
	svc.ClearCache()

	principal, err := svc.VerifyBearerToken(ctx, exch.GetDeviceToken(), "127.0.0.1")
	if err != nil {
		t.Fatalf("VerifyBearerToken: %v", err)
	}
	if principal.HostID != "host_real_worker_01" {
		t.Fatalf("bearer principal.HostID = %q, want host_real_worker_01", principal.HostID)
	}

	ticketResp, err := svc.IssueStreamTicket(ctx, principal, "host_bridge")
	if err != nil {
		t.Fatalf("IssueStreamTicket: %v", err)
	}
	ticketPrincipal, err := svc.VerifyStreamTicket(ctx, ticketResp.GetTicket(), "host_bridge")
	if err != nil {
		t.Fatalf("VerifyStreamTicket: %v", err)
	}
	if ticketPrincipal.HostID != "host_real_worker_01" {
		t.Fatalf("stream ticket principal.HostID = %q, want host_real_worker_01", ticketPrincipal.HostID)
	}
	if len(ticketPrincipal.Scopes) != 1 || ticketPrincipal.Scopes[0] != "host:bridge" {
		t.Fatalf("stream ticket principal.Scopes = %v, want [host:bridge]", ticketPrincipal.Scopes)
	}
}

// TestBootstrapNilDBDegradedAndOptionalProviders verifies that BootstrapService
// reports db_ok=false / status=degraded when db is nil and reflects injected
// observability and harness providers in GetHealth and GetBootstrap.
func TestBootstrapNilDBDegradedAndOptionalProviders(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	nilDBBoot := authsvc.NewBootstrapService(
		"1.2.3",
		nil,
		nil,
		nil,
		nil,
		func() time.Time { return now },
		authsvc.WithObservabilityProvider(fakeBootstrapObservability{
			summary: &authmodel.BootstrapObservabilitySummary{
				Enabled:            true,
				Exporter:           "otlp",
				ContentPolicy:      "full",
				LangfuseConfigured: true,
			},
		}),
		authsvc.WithHarnessProvider(fakeBootstrapHarnesses{
			items: []*authmodel.BootstrapHarnessSummary{
				{HarnessId: "native", Installed: true, Healthy: true, ModelCount: 2},
			},
		}),
	)

	health, err := nilDBBoot.GetHealth(ctx)
	if err != nil {
		t.Fatalf("GetHealth(nil db): %v", err)
	}
	if health.GetDbOk() || health.GetStatus() != "degraded" {
		t.Fatalf("GetHealth(nil db) = (db_ok=%v, status=%q), want (false, degraded)", health.GetDbOk(), health.GetStatus())
	}
	if health.GetObservability() == nil || !health.GetObservability().GetEnabled() || health.GetObservability().GetExporter() != "otlp" {
		t.Fatalf("expected injected observability summary in health, got %+v", health.GetObservability())
	}

	boot, err := nilDBBoot.GetBootstrap(ctx)
	if err != nil {
		t.Fatalf("GetBootstrap(nil db): %v", err)
	}
	if len(boot.GetHarnesses()) != 1 || boot.GetHarnesses()[0].GetHarnessId() != "native" || !boot.GetHarnesses()[0].GetHealthy() {
		t.Fatalf("expected injected harness summary in bootstrap, got %+v", boot.GetHarnesses())
	}
	if boot.GetObservability() == nil || !boot.GetObservability().GetLangfuseConfigured() {
		t.Fatalf("expected injected observability summary in bootstrap, got %+v", boot.GetObservability())
	}
}

// TestDeviceAuthBoundedCachesRespectCapacity verifies that pairing, verifying,
// and revoking more devices than MaxCacheEntries remains functionally correct
// without unbounded cache growth.
func TestDeviceAuthBoundedCachesRespectCapacity(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	pair := openAuthTestDB(t, func() time.Time { return now })
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "Brain", nil)
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		DB:              pair,
		IdentityStore:   idStore,
		RateLimiter:     authsvc.NewPairingExchangeRateLimiter(20, time.Minute, 16, func() time.Time { return now }),
		NowFunc:         func() time.Time { return now },
		MaxCacheEntries: 3,
	})

	type paired struct {
		id    string
		token string
	}
	var all []paired
	for i := range 6 {
		codeResp, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client"})
		if err != nil {
			t.Fatalf("CreatePairingCode[%d]: %v", i, err)
		}
		uri, err := authsvc.ParsePairingURI(codeResp.GetUri())
		if err != nil {
			t.Fatalf("ParsePairingURI[%d]: %v", i, err)
		}
		var chal [16]byte
		chal[0] = byte(i + 1)
		exch, err := svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
			Code:       uri.Code,
			Challenge:  authsvc.B64URLEncodeNoPad(chal[:]),
			DeviceName: "Device",
			Platform:   "macos",
		}, "127.0.0.1")
		if err != nil {
			t.Fatalf("ExchangePairingCode[%d]: %v", i, err)
		}
		all = append(all, paired{id: exch.GetDeviceId(), token: exch.GetDeviceToken()})
	}

	// All 6 devices must still authenticate (evicted ones transparently reload from DB).
	for i, d := range all {
		if _, err := svc.VerifyBearerToken(ctx, d.token, "127.0.0.1"); err != nil {
			t.Fatalf("VerifyBearerToken[%d] failed: %v", i, err)
		}
	}
	// Revoking all 6 devices must reject all of them (even when tombstones roll over cap).
	for i, d := range all {
		if _, err := svc.RevokeDevice(ctx, d.id); err != nil {
			t.Fatalf("RevokeDevice[%d] failed: %v", i, err)
		}
	}
	for i, d := range all {
		if _, err := svc.VerifyBearerToken(ctx, d.token, "127.0.0.1"); err == nil {
			t.Fatalf("revoked device[%d] unexpectedly verified after tombstone rollover", i)
		}
	}
}

type stubGUISubscriberCounter struct {
	count int
}

func (s *stubGUISubscriberCounter) ActiveGUISubscriberCount() int {
	return s.count
}

func TestBootstrapGetHealthDesktopOnline(t *testing.T) {
	ctx := context.Background()
	pair := openAuthTestDB(t, func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) })
	counter := &stubGUISubscriberCounter{count: 0}
	bootSvc := authsvc.NewBootstrapService(
		"1.0.0",
		pair,
		authsvc.NewSettingsService(pair, nil),
		nil,
		nil,
		nil,
		authsvc.WithGUISubscriberCounter(counter),
	)

	h0, err := bootSvc.GetHealth(ctx)
	if err != nil {
		t.Fatalf("GetHealth(0): %v", err)
	}
	if h0.GetDesktopOnline() {
		t.Fatalf("expected desktop_online=false with 0 GUI subscribers, got true")
	}

	counter.count = 2
	h1, err := bootSvc.GetHealth(ctx)
	if err != nil {
		t.Fatalf("GetHealth(2): %v", err)
	}
	if !h1.GetDesktopOnline() {
		t.Fatalf("expected desktop_online=true with 2 GUI subscribers, got false")
	}
}
