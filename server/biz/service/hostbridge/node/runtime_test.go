package node

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func buildSignedPairingURI(t *testing.T, endpoint string, pub ed25519.PublicKey, roleShort string, expUnix int64) (string, string) {
	t.Helper()
	codeBytes := make([]byte, 16)
	if _, err := rand.Read(codeBytes); err != nil {
		t.Fatalf("rand code: %v", err)
	}
	code := base64.RawURLEncoding.EncodeToString(codeBytes)
	fpSum := sha256.Sum256(pub)
	fp := base64.RawURLEncoding.EncodeToString(fpSum[:8])
	encEndpoint := base64.RawURLEncoding.EncodeToString([]byte(endpoint))
	uri := fmt.Sprintf("ello://pair?v=1&e=%s&c=%s&fp=%s&r=%s&x=%d", encEndpoint, code, fp, roleShort, expUnix)
	return uri, fp
}

func TestJoinNode_Ed25519VerificationAndTamperRejections(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519: %v", err)
	}
	pubB64 := base64.RawURLEncoding.EncodeToString(pub)
	fpSum := sha256.Sum256(pub)
	fp := base64.RawURLEncoding.EncodeToString(fpSum[:8])

	tamperSig := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req pairingExchangeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		codeHash := sha256.Sum256([]byte(req.Code))
		msg := fmt.Sprintf("pairing_exchange_v1|%s|%s|%s|%s", req.Challenge, "srv_test1", "dev_node1", hex.EncodeToString(codeHash[:]))
		sig := ed25519.Sign(priv, []byte(msg))
		if tamperSig {
			sig[0] ^= 0xff
		}
		_ = json.NewEncoder(w).Encode(pairingExchangeResponse{
			DeviceID:           "dev_node1",
			DeviceToken:        "ello_dev_pub.secret_material_xyz",
			Role:               "execution_node",
			Scopes:             []string{"host_bridge"},
			ServerID:           "srv_test1",
			ServerName:         "test-brain",
			ServerPublicKey:    pubB64,
			ServerFingerprint:  fp,
			ChallengeSignature: base64.RawURLEncoding.EncodeToString(sig),
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	validURI, _ := buildSignedPairingURI(t, srv.URL, pub, "n", now.Add(5*time.Minute).Unix())

	// 1. Valid pairing succeeds and persists redacted-safe node.json.
	cfgPath := filepath.Join(tmp, "node.json")
	cfg, err := JoinNode(context.Background(), JoinNodeOptions{
		PairingURI: validURI,
		ConfigPath: cfgPath,
		HostID:     "node-edge-1",
		DeviceName: "edge-1",
		HTTPClient: srv.Client(),
		NowFunc:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("JoinNode valid: %v", err)
	}
	if cfg.HostID != "node-edge-1" || cfg.DeviceID != "dev_node1" {
		t.Fatalf("unexpected joined config: %+v", cfg)
	}
	summary := cfg.RedactedSummary(cfgPath)
	if strings.Contains(summary.DeviceTokenPreview, "secret_material_xyz") {
		t.Fatalf("device token secret leaked in RedactedSummary: %q", summary.DeviceTokenPreview)
	}
	loaded, err := LoadNodeConfig(cfgPath)
	if err != nil || loaded.HostID != "node-edge-1" {
		t.Fatalf("LoadNodeConfig roundtrip failed: %+v err=%v", loaded, err)
	}

	// 2. Tampered Ed25519 signature MUST fail with zero disk write.
	tamperSig = true
	tamperedPath := filepath.Join(tmp, "tampered.json")
	if _, err := JoinNode(context.Background(), JoinNodeOptions{
		PairingURI: validURI,
		ConfigPath: tamperedPath,
		HTTPClient: srv.Client(),
		NowFunc:    func() time.Time { return now },
	}); err == nil {
		t.Fatal("expected tampered Ed25519 signature to be rejected")
	}
	if _, statErr := os.Lstat(tamperedPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected zero disk write on signature failure, statErr=%v", statErr)
	}
	tamperSig = false

	// 3. Role r=u (ui_client) MUST be rejected with zero disk write.
	uiURI, _ := buildSignedPairingURI(t, srv.URL, pub, "u", now.Add(5*time.Minute).Unix())
	uiPath := filepath.Join(tmp, "ui-rejected.json")
	if _, err := JoinNode(context.Background(), JoinNodeOptions{
		PairingURI: uiURI,
		ConfigPath: uiPath,
		HTTPClient: srv.Client(),
		NowFunc:    func() time.Time { return now },
	}); err == nil {
		t.Fatal("expected r=u pairing URI to be rejected for execution node")
	}
	if _, statErr := os.Lstat(uiPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected zero disk write on r=u rejection, statErr=%v", statErr)
	}

	// 4. Expired URI and public cleartext HTTP MUST be rejected.
	expiredURI, _ := buildSignedPairingURI(t, srv.URL, pub, "n", now.Add(-time.Minute).Unix())
	if _, err := JoinNode(context.Background(), JoinNodeOptions{
		PairingURI: expiredURI,
		ConfigPath: filepath.Join(tmp, "expired.json"),
		HTTPClient: srv.Client(),
		NowFunc:    func() time.Time { return now },
	}); err == nil {
		t.Fatal("expected expired pairing URI to be rejected")
	}
	publicHTTPURI, _ := buildSignedPairingURI(t, "http://8.8.8.8:18765", pub, "n", now.Add(5*time.Minute).Unix())
	if _, err := ParsePairingURI(publicHTTPURI); err == nil {
		t.Fatal("expected public cleartext HTTP pairing URI to be rejected")
	}
}

func TestNodeExecutor_SpawnFailureRollbackAndConcurrentIdempotencyAliasReplay(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	exec := NewNodeExecutor(ExecutorConfig{
		EnabledCapabilities: []protocol.Capability{protocol.CapabilityLinuxShell},
		WorkspaceRoot:       tmp,
		LedgerPath:          filepath.Join(tmp, "node-jobs.json"),
	})

	// 1. Spawn failure (non-existent binary) MUST roll back active_job_count and idempotency_key.
	_, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
		CallID:         "call-fail-1",
		IdempotencyKey: "idem-rollback",
		Capability:     protocol.CapabilityLinuxShell,
		Action:         "run",
		Args:           protocol.ExecArgs{Argv: []string{"nonexistent-binary-ello-xyz-99999"}},
	}, 1, nil, nil)
	if err == nil {
		t.Fatal("expected spawn failure for nonexistent binary")
	}
	if got := exec.ActiveJobCount(); got != 0 {
		t.Fatalf("expected ActiveJobCount=0 after spawn rollback, got %d", got)
	}

	// Retry with SAME idempotency_key using a valid command MUST execute (not deduplicate against rolled-back attempt).
	finishCh := make(chan protocol.ExecFinishParams, 4)
	emitFinish := func(_ context.Context, f protocol.ExecFinishParams) error {
		finishCh <- f
		return nil
	}

	var slowCmd string
	if runtime.GOOS == "windows" {
		slowCmd = "ping -n 2 127.0.0.1 >NUL & echo hello-idem"
	} else {
		slowCmd = "sleep 0.25 && echo hello-idem"
	}

	resPrimary, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
		CallID:         "call-primary",
		IdempotencyKey: "idem-rollback",
		Capability:     protocol.CapabilityLinuxShell,
		Action:         "run",
		Args:           protocol.ExecArgs{Command: slowCmd},
		TimeoutSec:     10,
	}, 1, nil, emitFinish)
	if err != nil {
		t.Fatalf("primary StartExec failed: %v", err)
	}
	if resPrimary.Deduplicated {
		t.Fatal("expected primary retry after rollback NOT to be deduplicated")
	}

	// 2. Concurrent re-entry with SAME idempotency_key and new call_id while running MUST record alias and replay finish.
	resAlias, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
		CallID:         "call-alias-1",
		IdempotencyKey: "idem-rollback",
		Capability:     protocol.CapabilityLinuxShell,
		Action:         "run",
		Args:           protocol.ExecArgs{Command: slowCmd},
		TimeoutSec:     10,
	}, 1, nil, emitFinish)
	if err != nil {
		t.Fatalf("alias StartExec failed: %v", err)
	}
	if !resAlias.Deduplicated {
		t.Fatal("expected concurrent same-idempotency_key StartExec to return deduplicated=true")
	}

	seenFinish := make(map[string]protocol.ExecFinishParams)
	deadline := time.After(10 * time.Second)
	for len(seenFinish) < 2 {
		select {
		case f := <-finishCh:
			seenFinish[f.CallID] = f
		case <-deadline:
			t.Fatalf("timed out waiting for both primary and alias finish frames, got %v", seenFinish)
		}
	}
	if seenFinish["call-primary"].Status != protocol.ExecStatusOK || seenFinish["call-alias-1"].Status != protocol.ExecStatusOK {
		t.Fatalf("expected both primary and alias finish OK, got %+v", seenFinish)
	}

	// 3. Post-completion idempotent re-entry replays finish immediately for BOTH new and same call_id.
	resPost, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
		CallID:         "call-alias-post",
		IdempotencyKey: "idem-rollback",
		Capability:     protocol.CapabilityLinuxShell,
		Action:         "run",
		Args:           protocol.ExecArgs{Command: slowCmd},
		TimeoutSec:     10,
	}, 2, nil, emitFinish)
	if err != nil || !resPost.Deduplicated {
		t.Fatalf("expected post-finish deduplication, got res=%+v err=%v", resPost, err)
	}
	select {
	case f := <-finishCh:
		if f.CallID != "call-alias-post" || f.LeaseEpoch != 2 || f.Status != protocol.ExecStatusOK {
			t.Fatalf("unexpected post-finish replay: %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for post-finish replay")
	}

	// Same call_id + same idempotency_key retry after completion must also replay finish.
	resSameCall, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
		CallID:         "call-primary",
		IdempotencyKey: "idem-rollback",
		Capability:     protocol.CapabilityLinuxShell,
		Action:         "run",
		Args:           protocol.ExecArgs{Command: slowCmd},
		TimeoutSec:     10,
	}, 3, nil, emitFinish)
	if err != nil || !resSameCall.Deduplicated {
		t.Fatalf("expected same-call_id post-finish deduplication, got res=%+v err=%v", resSameCall, err)
	}
	select {
	case f := <-finishCh:
		if f.CallID != "call-primary" || f.LeaseEpoch != 3 || f.Status != protocol.ExecStatusOK {
			t.Fatalf("unexpected same-call_id post-finish replay: %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for same-call_id post-finish replay")
	}
}

type scriptTransport struct {
	connectErr error
	recvErr    error
	connected  bool
}

func (s *scriptTransport) TransportKind() protocol.TransportKind { return protocol.TransportDirect }
func (s *scriptTransport) IsConnected() bool                     { return s.connected }
func (s *scriptTransport) Connect(_ context.Context) error {
	if s.connectErr != nil {
		return s.connectErr
	}
	s.connected = true
	return nil
}
func (s *scriptTransport) SendText(_ context.Context, _ []byte) error { return nil }
func (s *scriptTransport) ReceiveText(_ context.Context) ([]byte, error) {
	if s.recvErr != nil {
		return nil, s.recvErr
	}
	return nil, &BridgeCloseError{Code: 1006, Reason: "drop"}
}

func (s *scriptTransport) Close(_ int, _ string) error {
	s.connected = false
	return nil
}

func TestNodeAgent_Fatal4401And4403StopReconnectImmediately(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		closeErr     *BridgeCloseError
		wantExitCode int
	}{
		{
			name:         "WS 4401 stops immediately without backoff",
			closeErr:     &BridgeCloseError{Code: constants.WSCloseDeviceRevoked, Reason: "revoked"},
			wantExitCode: 44,
		},
		{
			name:         "WS 4403 stops immediately without backoff",
			closeErr:     &BridgeCloseError{Code: constants.WSCloseForbidden, Reason: "forbidden"},
			wantExitCode: 43,
		},
		{
			name:         "HTTP 403 stops immediately without backoff",
			closeErr:     &BridgeCloseError{Code: http.StatusForbidden, Reason: "http 403"},
			wantExitCode: 43,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent := NewNodeAgent(AgentOptions{
				Config: Config{
					Version:           1,
					Endpoint:          "http://127.0.0.1:18765",
					DeviceID:          "dev_1",
					DeviceToken:       "tok_1",
					HostID:            "node-1",
					DisplayName:       "node-1",
					ServerID:          "srv_1",
					ServerPublicKey:   "pub",
					ServerFingerprint: "fp",
					Capabilities:      DefaultNodeCapabilities(),
					Transport:         protocol.TransportDirect,
				},
				TransportFactory: func(_ Config) (BridgeTransport, error) {
					return &scriptTransport{connectErr: tc.closeErr}, nil
				},
				SleepFn: func(_ context.Context, _ time.Duration) error { return nil },
			})

			exitCode, err := agent.Run(context.Background())
			if err == nil {
				t.Fatal("expected non-nil error on fatal auth rejection")
			}
			if exitCode != tc.wantExitCode {
				t.Fatalf("expected exitCode=%d, got %d", tc.wantExitCode, exitCode)
			}
			if !agent.IsRevoked() {
				t.Fatal("expected IsRevoked() == true")
			}
			if agent.ConnectAttempts() != 1 {
				t.Fatalf("expected exactly 1 connect attempt (no retry), got %d", agent.ConnectAttempts())
			}
			if len(agent.ReconnectDelays()) != 0 {
				t.Fatalf("expected zero reconnect delays on fatal auth, got %v", agent.ReconnectDelays())
			}
		})
	}
}

func TestNodeAgent_TransientDisconnectUsesExponentialBackoff(t *testing.T) {
	t.Parallel()

	var (
		mu     sync.Mutex
		sleeps []time.Duration
	)
	agent := NewNodeAgent(AgentOptions{
		Config: Config{
			Version:           1,
			Endpoint:          "http://127.0.0.1:18765",
			DeviceID:          "dev_1",
			DeviceToken:       "tok_1",
			HostID:            "node-backoff",
			DisplayName:       "node-backoff",
			ServerID:          "srv_1",
			ServerPublicKey:   "pub",
			ServerFingerprint: "fp",
			Capabilities:      DefaultNodeCapabilities(),
			Transport:         protocol.TransportDirect,
		},
		ReconnectBase: time.Second,
		ReconnectMax:  15 * time.Second,
		MaxAttempts:   6,
		TransportFactory: func(_ Config) (BridgeTransport, error) {
			return &scriptTransport{connectErr: errors.New("connection refused")}, nil
		},
		SleepFn: func(_ context.Context, d time.Duration) error {
			mu.Lock()
			sleeps = append(sleeps, d)
			mu.Unlock()
			return nil
		},
	})

	exitCode, err := agent.Run(context.Background())
	if err != nil || exitCode != 0 {
		t.Fatalf("expected clean exit after maxAttempts, got code=%d err=%v", exitCode, err)
	}
	wantBases := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		15 * time.Second,
	}
	if len(sleeps) != len(wantBases) {
		t.Fatalf("expected %d backoff delays, got %v", len(wantBases), sleeps)
	}
	for i, base := range wantBases {
		minBound := time.Duration(float64(base) * 0.8)
		maxBound := min(15*time.Second, time.Duration(float64(base)*1.2))
		if sleeps[i] < minBound || sleeps[i] > maxBound {
			t.Fatalf("backoff[%d]: got %v, want within [%v, %v]", i, sleeps[i], minBound, maxBound)
		}
	}
}

func TestNodeAgent_RelayTransportFailsExplicitlyWithoutSilentDirectFallback(t *testing.T) {
	t.Parallel()

	agent := NewNodeAgent(AgentOptions{
		Config: Config{
			Version:           1,
			Endpoint:          "http://127.0.0.1:18765",
			DeviceID:          "dev_relay",
			DeviceToken:       "tok_relay",
			HostID:            "node-relay",
			DisplayName:       "node-relay",
			ServerID:          "srv_1",
			ServerPublicKey:   "pub",
			ServerFingerprint: "fp",
			Capabilities:      DefaultNodeCapabilities(),
			Transport:         protocol.TransportRelay,
		},
		MaxAttempts: 3,
		SleepFn:     func(_ context.Context, _ time.Duration) error { return nil },
	})

	exitCode, err := agent.Run(context.Background())
	if !errors.Is(err, ErrRelayTransportUnsupported) {
		t.Fatalf("expected ErrRelayTransportUnsupported, got code=%d err=%v", exitCode, err)
	}
	if exitCode != 1 || agent.ConnectAttempts() != 1 || len(agent.ReconnectDelays()) != 0 {
		t.Fatalf("expected immediate failure (code=1 attempts=1 delays=0), got code=%d attempts=%d delays=%v",
			exitCode, agent.ConnectAttempts(), agent.ReconnectDelays())
	}
}

func TestDefaultNodeCapabilitiesForOS(t *testing.T) {
	t.Parallel()

	hasCap := func(caps []protocol.Capability, target protocol.Capability) bool {
		for _, c := range caps {
			if c == target {
				return true
			}
		}
		return false
	}
	if !hasCap(DefaultNodeCapabilitiesForOS("linux"), protocol.CapabilityLinuxShell) {
		t.Fatal("expected linux default capabilities to include linux_shell")
	}
	for _, nonLinux := range []string{"darwin", "windows"} {
		caps := DefaultNodeCapabilitiesForOS(nonLinux)
		if hasCap(caps, protocol.CapabilityLinuxShell) {
			t.Fatalf("expected %s default capabilities to omit linux_shell, got %v", nonLinux, caps)
		}
		if !hasCap(caps, protocol.CapabilityLocalFS) || !hasCap(caps, protocol.CapabilityLocalGit) {
			t.Fatalf("expected %s default capabilities to include local_fs and local_git, got %v", nonLinux, caps)
		}
	}
}

func TestNodeExecutor_EvictsCompletedJobsByCapAndTTL(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	if err := os.WriteFile(filepath.Join(tmp, "sample.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write sample: %v", err)
	}

	var nowMu sync.Mutex
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	exec := NewNodeExecutor(ExecutorConfig{
		EnabledCapabilities: []protocol.Capability{protocol.CapabilityLocalFS},
		WorkspaceRoot:       tmp,
		CompletedJobTTL:     30 * time.Second,
		MaxCompletedJobs:    2,
		NowFunc: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		},
	})

	runJob := func(id string) {
		done := make(chan struct{}, 1)
		if _, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
			CallID:         id,
			IdempotencyKey: "idem-" + id,
			Capability:     protocol.CapabilityLocalFS,
			Action:         "stat",
			Args:           protocol.ExecArgs{Path: "sample.txt"},
		}, 1, nil, func(_ context.Context, _ protocol.ExecFinishParams) error {
			done <- struct{}{}
			return nil
		}); err != nil {
			t.Fatalf("StartExec %s: %v", id, err)
		}
		<-done
	}

	runJob("c1")
	runJob("c2")
	runJob("c3")
	if got := exec.TrackedJobCount(); got > 2 {
		t.Fatalf("expected completed job map capped at 2, got %d", got)
	}

	// Advance past TTL and run one more job: prior expired entries are evicted.
	nowMu.Lock()
	now = now.Add(1 * time.Minute)
	nowMu.Unlock()
	runJob("c4")
	if got := exec.TrackedJobCount(); got != 1 {
		t.Fatalf("expected expired completed jobs to be pruned leaving only c4, got %d", got)
	}
}

func TestNodeExecutor_CleanupOrphansWithErrReportsCorruptLedger(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	ledgerPath := filepath.Join(tmp, "corrupt-ledger.json")
	if err := os.WriteFile(ledgerPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt ledger: %v", err)
	}
	exec := NewNodeExecutor(ExecutorConfig{
		EnabledCapabilities: []protocol.Capability{protocol.CapabilityLocalFS},
		WorkspaceRoot:       tmp,
		LedgerPath:          ledgerPath,
	})
	if _, err := exec.CleanupOrphansWithErr(context.Background()); err == nil {
		t.Fatal("expected CleanupOrphansWithErr to surface corrupt ledger JSON error")
	}
}

func TestNodeExecutor_CancelExecAndOrphanCleanupSafety(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	ledgerPath := filepath.Join(tmp, "node-jobs.json")
	exec := NewNodeExecutor(ExecutorConfig{
		EnabledCapabilities: []protocol.Capability{protocol.CapabilityLinuxShell},
		WorkspaceRoot:       tmp,
		LedgerPath:          ledgerPath,
	})

	finishCh := make(chan protocol.ExecFinishParams, 2)
	var longCmd string
	if runtime.GOOS == "windows" {
		longCmd = "ping -n 30 127.0.0.1 >NUL"
	} else {
		longCmd = "sleep 30"
	}

	res, err := exec.StartExec(context.Background(), protocol.ExecStartParams{
		CallID:         "call-cancel-1",
		IdempotencyKey: "idem-cancel-1",
		Capability:     protocol.CapabilityLinuxShell,
		Action:         "run",
		Args:           protocol.ExecArgs{Command: longCmd},
		TimeoutSec:     30,
	}, 1, nil, func(_ context.Context, f protocol.ExecFinishParams) error {
		finishCh <- f
		return nil
	})
	if err != nil || !res.Accepted {
		t.Fatalf("StartExec long command failed: res=%+v err=%v", res, err)
	}

	cancelRes := exec.CancelExec(context.Background(), protocol.ExecCancelParams{
		CallID: "call-cancel-1",
		Reason: "user_cancelled",
	})
	if cancelRes.Status != protocol.ExecCancelCancelled || cancelRes.AlreadyFinished {
		t.Fatalf("expected active cancellation result, got %+v", cancelRes)
	}

	select {
	case f := <-finishCh:
		if f.Status != protocol.ExecStatusCancelled {
			t.Fatalf("expected terminal cancelled status, got %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for cancelled job finish")
	}

	// Second cancel MUST be idempotent and report already_finished=true.
	again := exec.CancelExec(context.Background(), protocol.ExecCancelParams{CallID: "call-cancel-1"})
	if !again.AlreadyFinished || again.Status != protocol.ExecCancelCancelled {
		t.Fatalf("expected idempotent already_finished cancel result, got %+v", again)
	}

	// Orphan cleanup MUST never terminate current test process PID.
	ownLedger, _ := json.Marshal(nodeLedgerFile{
		Version: 1,
		Jobs: map[string]nodeLedgerEntry{
			"self": {PID: os.Getpid(), PGID: os.Getpid(), StartedAt: protocol.FormatUTCISO(time.Now().UTC())},
		},
	})
	if err := WriteSecretFileAtomic(ledgerPath, ownLedger); err != nil {
		t.Fatalf("write ledger: %v", err)
	}
	if cleaned := exec.CleanupOrphans(context.Background()); cleaned != 0 {
		t.Fatalf("expected CleanupOrphans to skip own PID (0 cleaned), got %d", cleaned)
	}
}

type hbRaceTransport struct {
	mu           sync.Mutex
	connected    bool
	regDone      chan struct{}
	recvGate     chan struct{}
	sendCount    int
	failHeartbet bool
}

func (t *hbRaceTransport) TransportKind() protocol.TransportKind { return protocol.TransportDirect }
func (t *hbRaceTransport) IsConnected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.connected
}

func (t *hbRaceTransport) Connect(_ context.Context) error {
	t.mu.Lock()
	t.connected = true
	t.mu.Unlock()
	return nil
}

func (t *hbRaceTransport) SendText(_ context.Context, data []byte) error {
	var frame protocol.RPCFrame
	_ = json.Unmarshal(data, &frame)
	t.mu.Lock()
	t.sendCount++
	t.mu.Unlock()
	if frame.Method == "host.register" {
		t.regDone <- struct{}{}
		return nil
	}
	if frame.Method == "host.heartbeat" && t.failHeartbet {
		close(t.recvGate)
		return errors.New("broken pipe during heartbeat")
	}
	return nil
}

func (t *hbRaceTransport) ReceiveText(_ context.Context) ([]byte, error) {
	select {
	case <-t.regDone:
		res, _ := json.Marshal(protocol.RPCFrame{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`"node-hb-race:1"`),
			Result:  json.RawMessage(`{"host_id":"node-hb-race","connection_id":"c1","capabilities":["local_fs"],"status":"registered","connected_at":"2026-12-16T00:00:00.000Z","lease_epoch":1,"node_kind":"headless_node","transport":"direct"}`),
		})
		return res, nil
	case <-t.recvGate:
		return nil, &BridgeCloseError{Code: constants.WSCloseDeviceRevoked, Reason: "revoked during heartbeat race"}
	}
}

func (t *hbRaceTransport) Close(_ int, _ string) error {
	t.mu.Lock()
	t.connected = false
	t.mu.Unlock()
	return nil
}

func TestNodeAgent_HeartbeatFailureRacePreservesFatal4401(t *testing.T) {
	t.Parallel()

	agent := NewNodeAgent(AgentOptions{
		Config: Config{
			Version:           1,
			Endpoint:          "http://127.0.0.1:18765",
			DeviceID:          "dev_race",
			DeviceToken:       "tok_race",
			HostID:            "node-hb-race",
			DisplayName:       "node-hb-race",
			ServerID:          "srv_1",
			ServerPublicKey:   "pub",
			ServerFingerprint: "fp",
			Capabilities:      []protocol.Capability{protocol.CapabilityLocalFS},
			Transport:         protocol.TransportDirect,
		},
		HeartbeatInterval: time.Millisecond,
		SleepFn:           func(_ context.Context, _ time.Duration) error { return nil },
		TransportFactory: func(_ Config) (BridgeTransport, error) {
			return &hbRaceTransport{
				regDone:      make(chan struct{}, 1),
				recvGate:     make(chan struct{}),
				failHeartbet: true,
			}, nil
		},
	})

	exitCode, err := agent.Run(context.Background())
	if err == nil || exitCode != 44 || !agent.IsRevoked() || agent.ConnectAttempts() != 1 {
		t.Fatalf("expected fatal 4401 preserved over heartbeat failure (code=44, attempts=1), got code=%d revoked=%v attempts=%d err=%v",
			exitCode, agent.IsRevoked(), agent.ConnectAttempts(), err)
	}
}

type registerRaceTransport struct {
	mu                  sync.Mutex
	connected           bool
	received            bool
	closedBeforeReceive bool
	sendFailed          chan struct{}
	closedCh            chan struct{}
	sendOnce            sync.Once
	closeOnce           sync.Once
	fatalErr            *BridgeCloseError
}

func (t *registerRaceTransport) TransportKind() protocol.TransportKind {
	return protocol.TransportDirect
}

func (t *registerRaceTransport) IsConnected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.connected
}

func (t *registerRaceTransport) Connect(_ context.Context) error {
	t.mu.Lock()
	t.connected = true
	t.mu.Unlock()
	return nil
}

func (t *registerRaceTransport) SendText(_ context.Context, _ []byte) error {
	t.sendOnce.Do(func() { close(t.sendFailed) })
	return errors.New("wsasend: connection aborted")
}

func (t *registerRaceTransport) ReceiveText(_ context.Context) ([]byte, error) {
	select {
	case <-t.closedCh:
		return nil, &BridgeCloseError{Code: 1006, Reason: "use of closed network connection"}
	case <-t.sendFailed:
		t.mu.Lock()
		closedEarly := t.closedBeforeReceive
		if !closedEarly {
			t.received = true
		}
		t.mu.Unlock()
		if closedEarly {
			return nil, &BridgeCloseError{Code: 1006, Reason: "use of closed network connection"}
		}
		return nil, t.fatalErr
	}
}

func (t *registerRaceTransport) Close(_ int, _ string) error {
	t.mu.Lock()
	t.connected = false
	if !t.received {
		t.closedBeforeReceive = true
	}
	t.mu.Unlock()
	t.closeOnce.Do(func() { close(t.closedCh) })
	return nil
}

func TestNodeAgent_RegisterSendFailureRacePreservesFatalCloseFrame(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		fatalCloseErr *BridgeCloseError
		wantExitCode  int
	}{
		{
			name:          "WS 4403 preserved when register SendText fails first",
			fatalCloseErr: &BridgeCloseError{Code: constants.WSCloseForbidden, Reason: "Caller role is not permitted on host bridge"},
			wantExitCode:  43,
		},
		{
			name:          "WS 4401 preserved when register SendText fails first",
			fatalCloseErr: &BridgeCloseError{Code: constants.WSCloseDeviceRevoked, Reason: "Unauthorized"},
			wantExitCode:  44,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu         sync.Mutex
				transports []*registerRaceTransport
			)
			agent := NewNodeAgent(AgentOptions{
				Config: Config{
					Version:           1,
					Endpoint:          "http://127.0.0.1:18765",
					DeviceID:          "dev_reg_race",
					DeviceToken:       "tok_reg_race",
					HostID:            "node-reg-race",
					DisplayName:       "node-reg-race",
					ServerID:          "srv_1",
					ServerPublicKey:   "pub",
					ServerFingerprint: "fp",
					Capabilities:      []protocol.Capability{protocol.CapabilityLocalFS},
					Transport:         protocol.TransportDirect,
				},
				MaxAttempts: 3,
				SleepFn:     func(_ context.Context, _ time.Duration) error { return nil },
				TransportFactory: func(_ Config) (BridgeTransport, error) {
					tr := &registerRaceTransport{
						sendFailed: make(chan struct{}),
						closedCh:   make(chan struct{}),
						fatalErr:   tc.fatalCloseErr,
					}
					mu.Lock()
					transports = append(transports, tr)
					mu.Unlock()
					return tr, nil
				},
			})

			exitCode, err := agent.Run(context.Background())
			if err == nil || exitCode != tc.wantExitCode || !agent.IsRevoked() || agent.FatalCloseCode() != tc.fatalCloseErr.Code || agent.ConnectAttempts() != 1 {
				t.Fatalf("expected immediate fatal stop (code=%d close=%d attempts=1), got code=%d close=%d revoked=%v attempts=%d err=%v",
					tc.wantExitCode, tc.fatalCloseErr.Code, exitCode, agent.FatalCloseCode(), agent.IsRevoked(), agent.ConnectAttempts(), err)
			}
			if len(agent.ReconnectDelays()) != 0 {
				t.Fatalf("expected zero reconnect delays, got %v", agent.ReconnectDelays())
			}
			mu.Lock()
			defer mu.Unlock()
			for i, tr := range transports {
				tr.mu.Lock()
				early := tr.closedBeforeReceive
				tr.mu.Unlock()
				if early {
					t.Fatalf("transport[%d] was closed before ReceiveText drained the peer close frame", i)
				}
			}
		})
	}
}

func TestLocalFSRead_RejectsNonRegularAndOversized(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	subDir := filepath.Join(tmp, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	exec := NewNodeExecutor(ExecutorConfig{
		EnabledCapabilities: []protocol.Capability{protocol.CapabilityLocalFS},
		WorkspaceRoot:       tmp,
	})

	// Directory is not a regular file.
	_, _, err := exec.executeLocalFSAction(context.Background(), protocol.ExecStartParams{
		CallID:         "fs-dir",
		IdempotencyKey: "fs-dir",
		Capability:     protocol.CapabilityLocalFS,
		Action:         "read",
		Args:           protocol.ExecArgs{Path: "subdir"},
	})
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("expected regular-file error for directory, got %v", err)
	}

	// Oversized (> 50 MiB) sparse file must be rejected before reading into memory.
	bigPath := filepath.Join(tmp, "oversized.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create oversized file: %v", err)
	}
	if err := f.Truncate(protocol.LocalFSReadMaxBytes + 1); err != nil {
		_ = f.Close()
		t.Fatalf("truncate oversized file: %v", err)
	}
	_ = f.Close()

	_, _, err = exec.executeLocalFSAction(context.Background(), protocol.ExecStartParams{
		CallID:         "fs-big",
		IdempotencyKey: "fs-big",
		Capability:     protocol.CapabilityLocalFS,
		Action:         "read",
		Args:           protocol.ExecArgs{Path: "oversized.bin"},
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum local_fs.read limit") {
		t.Fatalf("expected size limit error for >50MB file, got %v", err)
	}
}
