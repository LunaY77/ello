package auth_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/biz/mw"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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

// TestCrossLanguageEd25519PairingVectorAndURI verifies byte-for-byte parity
// with legacy Python (services/auth/{identity,principal}.py) and Android PR #164
// (PairingUriAndCryptoTest.kt) for Ed25519 challenge signatures, 11-char fp,
// and ello://pair?v=1 anti-smuggling parsing.
func TestCrossLanguageEd25519PairingVectorAndURI(t *testing.T) {
	// Deterministic 32-byte Ed25519 seed (RFC 8032 test vector #1 seed).
	seedHex := "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		t.Fatalf("decode seed: %v", err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	// RFC 8032 test vector #1 expected public key hex.
	const wantPubHex = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	if got := hex.EncodeToString(pub); got != wantPubHex {
		t.Fatalf("derived pubkey hex = %s, want %s", got, wantPubHex)
	}

	// Verify 11-char base64url(SHA-256(pub)[:8]) fingerprint.
	pubHash := sha256.Sum256(pub)
	wantFP := authsvc.B64URLEncodeNoPad(pubHash[:8])
	gotFP, err := authsvc.ComputePublicKeyFingerprint(pub)
	if err != nil {
		t.Fatalf("ComputePublicKeyFingerprint: %v", err)
	}
	if gotFP != wantFP || len(gotFP) != 11 {
		t.Fatalf("fp = %q (len=%d), want %q (len=11)", gotFP, len(gotFP), wantFP)
	}

	// Load a legacy-Python-compatible server_identity.json directly from disk.
	idPath := filepath.Join(t.TempDir(), "server_identity.json")
	pepper := make([]byte, 32)
	for i := range pepper {
		pepper[i] = byte(i + 1)
	}
	pythonJSON := `{
  "version": 1,
  "server_id": "srv_01JFAKE0000000000000000001",
  "server_name": "Windows Main Brain",
  "server_pepper_b64": "` + authsvc.B64URLEncodeNoPad(pepper) + `",
  "ed25519_private_key_b64": "` + authsvc.B64URLEncodeNoPad(seed) + `",
  "ed25519_public_key_b64": "` + authsvc.B64URLEncodeNoPad(pub) + `",
  "created_at": "2026-12-15T00:00:00.000Z"
}
`
	if err := os.WriteFile(idPath, []byte(pythonJSON), 0o600); err != nil {
		t.Fatalf("write legacy server_identity.json: %v", err)
	}
	store := authsvc.NewServerIdentityStore(idPath, "", nil)
	identity, err := store.LoadOrCreate()
	if err != nil {
		t.Fatalf("LoadOrCreate: %v", err)
	}
	if identity.ServerFingerprint != wantFP {
		t.Fatalf("loaded fp = %q, want %q", identity.ServerFingerprint, wantFP)
	}

	// Build exact cross-language challenge message and verify signature.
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

	// Format and parse canonical ello://pair?v=1 URI.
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

	// Negative anti-smuggling URI cases (matching Android PR #164).
	badURIs := []string{
		"ello://attacker@pair?v=1&e=aHR0cDovLzEwMC44NC4xMi45Ojg3NjU&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
		"ello://pair:9999?v=1&e=aHR0cDovLzEwMC44NC4xMi45Ojg3NjU&c=" + code + "&fp=" + wantFP + "&r=u&x=2000000000",
		uri + "#evil",
		uri + "&r=n", // duplicate query param
		"ello://pair?v=1&e=aHR0cDovLzEwMC44NC4xMi45Ojg3NjU&c=AAAAAAAAAAAAAAAAAAAAAB&fp=" + wantFP + "&r=u&x=2000000000", // malleable b64url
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
	// Reject Windows-unsafe identity paths before touching the filesystem.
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

	// Concurrent first-boot convergence across 16 independent stores pointing to
	// the exact same file path must produce one single winning identity on disk.
	sharedPath := filepath.Join(t.TempDir(), "server_identity.json")
	const workers = 16
	results := make([]*authsvc.ServerIdentity, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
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
	for i := 0; i < workers; i++ {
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
	nowMu := sync.Mutex{}
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	memStore := authsvc.NewMemoryStore()
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "TestBrain", nil)
	notifier := &recordingNotifier{active: make(map[string]bool)}
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		APIToken:           "local-secret-token",
		IdentityStore:      idStore,
		Devices:            memStore,
		Pairings:           memStore,
		Changes:            memStore,
		RevocationNotifier: notifier,
		EndpointProvider:   func() string { return "http://100.84.12.9:8765" },
		NowFunc:            clock,
	})

	ctx := context.Background()
	codeResp, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{
		Role:          "ui_client",
		TtlSeconds:    300,
		TransportHint: "direct",
	})
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	parsedURI, err := authsvc.ParsePairingURI(codeResp.GetUri())
	if err != nil {
		t.Fatalf("ParsePairingURI: %v", err)
	}

	// Concurrent single-consume race: 12 callers race the exact same code (from
	// distinct client IPs so rate limiter does not mask the atomic consume test).
	challenge := authsvc.B64URLEncodeNoPad([]byte("0123456789abcdef"))
	var okCount atomic.Int32
	var invalidCount atomic.Int32
	var issued *authmodel.PairingExchangeResponse
	var issuedMu sync.Mutex
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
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
			if errors.Is(exErr, errno.PairingCodeInvalid) {
				invalidCount.Add(1)
				return
			}
			t.Errorf("unexpected error in concurrent exchange: %v", exErr)
		}(i)
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 || invalidCount.Load() != 11 {
		t.Fatalf("expected exactly 1 success and 11 PAIRING_CODE_INVALID, got ok=%d invalid=%d", okCount.Load(), invalidCount.Load())
	}

	// Verify issued signature & token authentication.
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
		t.Fatalf("VerifyBearerToken failed for newly paired device: principal=%+v err=%v", principal, err)
	}

	// Expired code and unknown code uniformly return 401 PAIRING_CODE_INVALID.
	expCode, err := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client", TtlSeconds: 60})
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
	if !errors.Is(err, errno.PairingCodeInvalid) {
		t.Fatalf("expired code error = %v, want PAIRING_CODE_INVALID", err)
	}

	// Rate limit: 5 attempts allowed per IP per 60s, 6th returns 429 RATE_LIMITED.
	for attempt := 0; attempt < 5; attempt++ {
		_, err = svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
			Code:       "not-a-valid-code",
			Challenge:  challenge,
			DeviceName: "Brute",
			Platform:   "android",
		}, "100.64.9.9")
		if !errors.Is(err, errno.PairingCodeInvalid) {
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

type blockingDeviceStore struct {
	authsvc.DeviceStore
	onGetFirstRead chan struct{}
	releaseRead    chan struct{}
	armed          atomic.Bool
}

func (b *blockingDeviceStore) GetDevice(ctx context.Context, deviceID string) (*authsvc.DeviceRecord, bool, error) {
	rec, found, err := b.DeviceStore.GetDevice(ctx, deviceID)
	if b.armed.CompareAndSwap(true, false) {
		close(b.onGetFirstRead)
		<-b.releaseRead
	}
	return rec, found, err
}

// TestRevocationPreventsCacheResurrectionRace reproduces the PR #158 Round-1
// race where an in-flight cold-cache GetDevice reads an active row just before
// RevokeDevice commits, then attempts to write the stale entry back to cache.
func TestRevocationPreventsCacheResurrectionRace(t *testing.T) {
	mem := authsvc.NewMemoryStore()
	blocker := &blockingDeviceStore{
		DeviceStore:    mem,
		onGetFirstRead: make(chan struct{}),
		releaseRead:    make(chan struct{}),
	}
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "RaceBrain", nil)
	notifier := &recordingNotifier{active: make(map[string]bool)}
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		IdentityStore:      idStore,
		Devices:            blocker,
		Pairings:           mem,
		Changes:            mem,
		RevocationNotifier: notifier,
	})

	ctx := context.Background()
	codeResp, _ := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client", TtlSeconds: 300})
	parsed, _ := authsvc.ParsePairingURI(codeResp.GetUri())
	exResp, err := svc.ExchangePairingCode(ctx, &authmodel.PairingExchangeRequest{
		Code:       parsed.Code,
		Challenge:  authsvc.B64URLEncodeNoPad([]byte("fedcba9876543210")),
		DeviceName: "iPad",
		Platform:   "macos",
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("ExchangePairingCode: %v", err)
	}

	// Issue a stream ticket before revocation; revocation must invalidate it too.
	ticketResp, err := svc.IssueStreamTicket(ctx, &mw.Principal{
		Kind:     "device",
		DeviceID: exResp.GetDeviceId(),
		Role:     mw.RoleUIClient,
	}, "events")
	if err != nil {
		t.Fatalf("IssueStreamTicket: %v", err)
	}

	// Clear cache and arm blocker so VerifyBearerToken reads active row then pauses.
	svc.ClearCache()
	blocker.armed.Store(true)

	verifyDone := make(chan error, 1)
	go func() {
		_, vErr := svc.VerifyBearerToken(ctx, exResp.GetDeviceToken(), "127.0.0.1")
		verifyDone <- vErr
	}()

	<-blocker.onGetFirstRead
	// Revoke device while VerifyBearerToken is suspended holding the stale active row!
	if _, err := svc.RevokeDevice(ctx, exResp.GetDeviceId()); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	close(blocker.releaseRead)

	// The suspended verification MUST observe revocation and return UNAUTHORIZED.
	if vErr := <-verifyDone; !errors.Is(vErr, errno.Unauthorized) {
		t.Fatalf("in-flight VerifyBearerToken after concurrent revocation = %v, want UNAUTHORIZED", vErr)
	}

	// Subsequent verification MUST ALSO fail (proving zero cache resurrection).
	if _, vErr := svc.VerifyBearerToken(ctx, exResp.GetDeviceToken(), "127.0.0.1"); !errors.Is(vErr, errno.Unauthorized) {
		t.Fatalf("post-revocation VerifyBearerToken = %v, want UNAUTHORIZED", vErr)
	}

	// Stream ticket issued prior to revocation must be rejected.
	if _, tErr := svc.VerifyStreamTicket(ctx, ticketResp.GetTicket(), "events"); !errors.Is(tErr, errno.Unauthorized) {
		t.Fatalf("revoked device stream ticket = %v, want UNAUTHORIZED", tErr)
	}

	// Revocation must have triggered KickDevice with WS 4401.
	notifier.mu.Lock()
	defer notifier.mu.Unlock()
	if len(notifier.kicks) != 1 || notifier.kicks[0].closeCode != constants.WSCloseDeviceRevoked || notifier.kicks[0].deviceID != exResp.GetDeviceId() {
		t.Fatalf("expected 4401 kick for %s, got %+v", exResp.GetDeviceId(), notifier.kicks)
	}
}

func TestRenameDeviceRejectsBlankAndControlChars(t *testing.T) {
	mem := authsvc.NewMemoryStore()
	idStore := authsvc.NewServerIdentityStore(filepath.Join(t.TempDir(), "server_identity.json"), "Brain", nil)
	svc := authsvc.NewDeviceAuthService(authsvc.DeviceAuthConfig{
		IdentityStore: idStore,
		Devices:       mem,
		Pairings:      mem,
		Changes:       mem,
	})
	ctx := context.Background()
	codeResp, _ := svc.CreatePairingCode(ctx, &authmodel.CreatePairingCodeRequest{Role: "ui_client", TtlSeconds: 300})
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
		var e errno.ErrNo
		if !errors.As(err, &e) || (e.HTTPStatus != http.StatusBadRequest && e.HTTPStatus != http.StatusUnprocessableEntity) {
			t.Fatalf("RenameDevice(%q) err = %v, want 400 or 422 ErrNo (never 500)", bad, err)
		}
	}

	renamed, err := svc.RenameDevice(ctx, exResp.GetDeviceId(), "  Workstation Pro  ")
	if err != nil || renamed.GetName() != "Workstation Pro" {
		t.Fatalf("RenameDevice valid = (%+v, %v), want Workstation Pro", renamed, err)
	}
}

func TestSettingsOptimisticLockEventsAndBootstrap(t *testing.T) {
	mem := authsvc.NewMemoryStore()
	settingsSvc := authsvc.NewSettingsService(mem, mem, nil, nil)
	eventsSvc := authsvc.NewEventsService(mem)
	bootSvc := authsvc.NewBootstrapService("0.2.0", nil, settingsSvc, nil, nil)
	ctx := context.Background()

	initial, err := settingsSvc.GetSettings(ctx)
	if err != nil || initial.GetRevision() != 1 {
		t.Fatalf("GetSettings = (%+v, %v), want revision=1", initial, err)
	}

	// Wrong expected_revision returns 409 REVISION_CONFLICT.
	keepAwake := true
	_, err = settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{
		ExpectedRevision: 99,
		KeepAwake:        &keepAwake,
	}, false)
	if !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("stale revision err = %v, want REVISION_CONFLICT", err)
	}

	// Valid patch bumps revision to 2 and appends a settings change event.
	updated, err := settingsSvc.PatchSettings(ctx, &authmodel.AppSettingsPatchRequest{
		ExpectedRevision: 1,
		KeepAwake:        &keepAwake,
	}, false)
	if err != nil || updated.GetRevision() != 2 || !updated.GetKeepAwake() {
		t.Fatalf("PatchSettings = (%+v, %v), want revision=2 keep_awake=true", updated, err)
	}

	// Poll /v1/events/changes and verify resync_required when window is pruned.
	page, err := eventsSvc.ListChanges(ctx, 0, 50)
	if err != nil || len(page.GetItems()) != 1 || page.GetResyncRequired() {
		t.Fatalf("ListChanges(after=0) = (%+v, %v)", page, err)
	}
	_, _ = mem.AppendChangeEvent(ctx, "device", "created", "dev_1", nil, nil, nil, "2026-12-15T00:00:01.000Z")
	_, _ = mem.AppendChangeEvent(ctx, "device", "updated", "dev_1", nil, nil, nil, "2026-12-15T00:00:02.000Z")
	mem.PruneChangesUpTo(2)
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
