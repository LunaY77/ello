package connector_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/connector/core"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type stubAdapter struct {
	kind       string
	connectErr error
	probeRes   core.AdapterProbeResult
	sendFn     func(ctx context.Context, peerID string, payload core.OutboundPayload) (core.DeliveryReceipt, error)

	mu         sync.Mutex
	state      core.ConnectionState
	connectCnt int
	discCnt    int
}

func (a *stubAdapter) Kind() string                { return a.kind }
func (a *stubAdapter) ChunkLimit() int             { return 20 }
func (a *stubAdapter) DedupeWindow() time.Duration { return time.Minute }

func (a *stubAdapter) Connect(_ context.Context, _ core.RuntimeContext) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.connectCnt++
	if a.connectErr != nil {
		a.state = core.StateError
		return a.connectErr
	}
	a.state = core.StateConnected
	return nil
}

func (a *stubAdapter) Disconnect(_ context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.discCnt++
	a.state = core.StateDisconnected
	return nil
}

func (a *stubAdapter) Health(_ context.Context) core.AdapterHealth {
	a.mu.Lock()
	defer a.mu.Unlock()
	return core.AdapterHealth{State: a.state, Ready: a.state == core.StateConnected}
}

func (a *stubAdapter) Send(ctx context.Context, peerID string, payload core.OutboundPayload) (core.DeliveryReceipt, error) {
	if a.sendFn != nil {
		return a.sendFn(ctx, peerID, payload)
	}
	id := "ext_" + payload.IdemKey
	return core.DeliveryReceipt{ExternalMessageID: &id, DeliveredAt: dal.FormatISO(time.Now().UTC())}, nil
}

func (a *stubAdapter) Probe(_ context.Context) core.AdapterProbeResult {
	if a.probeRes.Kind != "" {
		return a.probeRes
	}
	return core.AdapterProbeResult{OK: true, Kind: a.kind, Capabilities: []string{"dm"}}
}

type stubFactory struct {
	kind  string
	build func(cfg core.RuntimeConfig, secrets core.SecretStore) *stubAdapter
}

func (f *stubFactory) Kind() string { return f.kind }
func (f *stubFactory) Create(cfg core.RuntimeConfig, secrets core.SecretStore) (core.Adapter, error) {
	if f.build != nil {
		return f.build(cfg, secrets), nil
	}
	return &stubAdapter{kind: f.kind, state: core.StateDisconnected}, nil
}

func openTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	db, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedTestBot(t *testing.T, db *dal.DBPair, name, harnessID, whoCanAsk string) *model.Bot {
	t.Helper()
	id := constants.MustNewPrefixedID(constants.PrefixBot)
	now := db.NowISO()
	b := &model.Bot{
		ID:               id,
		Name:             name,
		NameKey:          strings.ToLower(name),
		Enabled:          1,
		DefaultHarnessID: harnessID,
		WhoCanAsk:        whoCanAsk,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := db.WriteTx(context.Background(), func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(context.Background()).Create(b)
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	return b
}

func strPtr(s string) *string { return &s }

func TestAESGCMVaultEncryptionAndTamperRejection(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	var outboxCount atomic.Int32
	db.SetOnCommittedChange(func(*model.ChangeEvent) { outboxCount.Add(1) })

	// Persistent vault must fail closed when masterKey is empty; in-memory vault succeeds.
	if _, err := core.NewAESGCMVault(db, nil); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("NewAESGCMVault(db, nil) err = %v, want ConnectorAuthError", err)
	}
	if _, err := core.NewAESGCMVault(nil, nil); err != nil {
		t.Fatalf("NewAESGCMVault(nil, nil) err = %v, want nil", err)
	}

	vault, err := core.NewAESGCMVault(db, []byte("master-key-alpha"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	const secretVal = "feishu-super-secret-token-98765"
	if err := vault.Set(ctx, "con_1:app_secret", secretVal); err != nil {
		t.Fatalf("vault.Set: %v", err)
	}
	// Secret writes must never emit global change_events.
	if outboxCount.Load() != 0 {
		t.Fatalf("expected 0 change_events for encrypted secret write, got %d", outboxCount.Load())
	}

	// Verify ciphertext at rest in SQLite does not contain plaintext.
	row, err := db.ReaderQuery.AppSetting.WithContext(ctx).
		Where(db.ReaderQuery.AppSetting.Key.Eq("connector_secret:con_1:app_secret")).First()
	if err != nil {
		t.Fatalf("query stored secret: %v", err)
	}
	if strings.Contains(row.ValueJSON, secretVal) {
		t.Fatalf("stored app_settings row leaked plaintext secret")
	}

	got, ok, err := vault.Get(ctx, "con_1:app_secret")
	if err != nil || !ok || got != secretVal {
		t.Fatalf("vault.Get = (%q, %v, %v), want (%q, true, nil)", got, ok, err, secretVal)
	}

	// Wrong master key must fail with ConnectorAuthError.
	wrongVault, err := core.NewAESGCMVault(db, []byte("different-master-key"))
	if err != nil {
		t.Fatalf("NewAESGCMVault wrong key: %v", err)
	}
	if _, _, err := wrongVault.Get(ctx, "con_1:app_secret"); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("wrong key decrypt err = %v, want ConnectorAuthError", err)
	}

	// Tampered ciphertext must fail with ConnectorAuthError.
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		_, uErr := tx.AppSetting.WithContext(ctx).
			Where(tx.AppSetting.Key.Eq("connector_secret:con_1:app_secret")).
			UpdateSimple(tx.AppSetting.ValueJSON.Value(`{"v":1,"alg":"AES-256-GCM","nonce":"AAAAAAAAAAAAAAAA","ct":"AAAA"}`))
		return nil, uErr
	}); err != nil {
		t.Fatalf("tamper row: %v", err)
	}
	if _, _, err := vault.Get(ctx, "con_1:app_secret"); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("tampered decrypt err = %v, want ConnectorAuthError", err)
	}
}

func TestManagerCRUDLifecycleOutboxAndSecrets(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	var mu sync.Mutex
	var committed []*model.ChangeEvent
	db.SetOnCommittedChange(func(ev *model.ChangeEvent) {
		mu.Lock()
		committed = append(committed, ev)
		mu.Unlock()
	})

	reg := eventbus.NewInMemorySecretRegistry(128, 6)
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))
	adapters := core.NewAdapterRegistry()
	const plainSecret = "sk-secret-connector-val-42"
	errWithSecret := "upstream failed using " + plainSecret
	if err := adapters.Register(&stubFactory{
		kind: "mock",
		build: func(_ core.RuntimeConfig, _ core.SecretStore) *stubAdapter {
			return &stubAdapter{
				kind:  "mock",
				state: core.StateDisconnected,
				probeRes: core.AdapterProbeResult{
					OK:           false,
					Kind:         "mock",
					Error:        &errWithSecret,
					Capabilities: []string{"dm"},
				},
			}
		},
	}, false); err != nil {
		t.Fatalf("register adapter: %v", err)
	}

	mgr, err := core.NewManager(db, adapters, core.WithMasterKey([]byte("unit-test-key")), core.WithRedactor(redactor), core.WithSecretRegistrar(&testRegistrar{reg: reg}))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	// Unregistered adapter must return ConnectorAdapterNotRegistered.
	if _, err := mgr.Create(ctx, core.CreateInput{Kind: "unknown", Name: "bad", Enabled: true}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("unregistered adapter err = %v, want ConnectorAdapterNotRegistered", err)
	}

	// Plaintext secret key in config must return ConnectorSecretError.
	if _, err := mgr.Create(ctx, core.CreateInput{
		Kind: "mock", Name: "leak", Enabled: true,
		Config: json.RawMessage(`{"app_secret":"oops"}`),
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("plaintext config err = %v, want ConnectorSecretError", err)
	}

	bot := seedTestBot(t, db, "dev-bot", "native", "any_connector_peer")
	tm := core.TransportWebsocket
	created, err := mgr.Create(ctx, core.CreateInput{
		Kind:          "mock",
		Name:          "Primary Mock",
		Enabled:       true,
		TransportMode: &tm,
		Endpoint:      strPtr("https://example.test"),
		AppID:         strPtr("cli_123"),
		AppSecret:     strPtr(plainSecret),
		DefaultBotID:  &bot.ID,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !created.HasSecret || created.SecretSource != core.SecretSourceVault {
		t.Fatalf("secret view = (%v, %s), want (true, keyring)", created.HasSecret, created.SecretSource)
	}
	rawView, _ := json.Marshal(created)
	if strings.Contains(string(rawView), plainSecret) {
		t.Fatalf("ConnectorView leaked plaintext secret: %s", string(rawView))
	}

	// Probe error must redact registered plaintext secret.
	probeRes, err := mgr.Probe(ctx, created.ID)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if probeRes.Error == nil || strings.Contains(*probeRes.Error, plainSecret) {
		t.Fatalf("Probe error leaked plaintext secret: %v", probeRes.Error)
	}

	// Lifecycle state transitions: Stop on disconnected -> 409 ConnectorStateError.
	if _, err := mgr.Stop(ctx, created.ID); !errors.Is(err, errno.ResourceBusy) {
		t.Fatalf("Stop when disconnected err = %v, want ConnectorStateError", err)
	}
	started, err := mgr.Start(ctx, created.ID)
	if err != nil || started.ConnectionState != core.StateConnected {
		t.Fatalf("Start = (%+v, %v), want connected", started, err)
	}
	// Duplicate Start -> 409 ConnectorStateError.
	if _, err := mgr.Start(ctx, created.ID); !errors.Is(err, errno.ResourceBusy) {
		t.Fatalf("duplicate Start err = %v, want ConnectorStateError", err)
	}
	reconnected, err := mgr.Reconnect(ctx, created.ID)
	if err != nil || reconnected.ConnectionState != core.StateConnected {
		t.Fatalf("Reconnect = (%+v, %v), want connected", reconnected, err)
	}
	stopped, err := mgr.Stop(ctx, created.ID)
	if err != nil || stopped.ConnectionState != core.StateDisconnected {
		t.Fatalf("Stop = (%+v, %v), want disconnected", stopped, err)
	}

	// PATCH SQL NULL clearing with optimistic lock check.
	if _, err := mgr.Update(ctx, created.ID, core.UpdateInput{ExpectedRevision: 1}); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("stale revision err = %v, want RevisionConflict", err)
	}
	patched, err := mgr.Update(ctx, created.ID, core.UpdateInput{
		ExpectedRevision: stopped.Revision,
		HasEndpoint:      true,
		Endpoint:         nil,
		HasAppID:         true,
		AppID:            nil,
		HasTransportMode: true,
		TransportMode:    nil,
		HasDefaultBotID:  true,
		DefaultBotID:     nil,
	})
	if err != nil {
		t.Fatalf("Update clear NULL: %v", err)
	}
	if patched.Endpoint != nil || patched.AppID != nil || patched.TransportMode != nil || patched.DefaultBotID != nil {
		t.Fatalf("PATCH SQL NULL clear failed: %+v", patched)
	}

	// Probe must still scrub app_secret even when external WithRedactor has no WithSecretRegistrar.
	noRegMgr, err := core.NewManager(db, adapters, core.WithMasterKey([]byte("unit-test-key")), core.WithRedactor(eventbus.NewSecretRedactor()))
	if err != nil {
		t.Fatalf("NewManager without registrar: %v", err)
	}
	t.Cleanup(func() { _ = noRegMgr.Close(ctx) })
	probeNoReg, err := noRegMgr.Probe(ctx, created.ID)
	if err != nil || probeNoReg.Error == nil || strings.Contains(*probeNoReg.Error, plainSecret) {
		t.Fatalf("Probe without registrar leaked secret: (%+v, %v)", probeNoReg, err)
	}

	// Single-point Outbox broadcast monotonicity check.
	mu.Lock()
	defer mu.Unlock()
	if len(committed) == 0 {
		t.Fatalf("expected committed outbox events")
	}
	for i := 1; i < len(committed); i++ {
		if committed[i].Seq <= committed[i-1].Seq {
			t.Fatalf("outbox seq not strictly monotonic: %d <= %d", committed[i].Seq, committed[i-1].Seq)
		}
	}
}

func TestComplianceACLWhitelistAndOutbox(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	reg := eventbus.NewInMemorySecretRegistry(64, 6)
	reg.Register("top-secret-token-xyz")
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(reg))

	var sentTexts []string
	adapters := core.NewAdapterRegistry()
	_ = adapters.Register(&stubFactory{
		kind: "mock",
		build: func(_ core.RuntimeConfig, _ core.SecretStore) *stubAdapter {
			return &stubAdapter{
				kind:  "mock",
				state: core.StateDisconnected,
				sendFn: func(_ context.Context, _ string, payload core.OutboundPayload) (core.DeliveryReceipt, error) {
					if strings.Contains(payload.Text, "FAIL_NOW") {
						return core.DeliveryReceipt{}, &core.DeliveryError{
							Outcome:   core.DeliveryOutcomeRejected,
							Retryable: false,
							ErrorCode: "MOCK_REFUSED",
							Message:   "refused with top-secret-token-xyz",
						}
					}
					sentTexts = append(sentTexts, payload.Text)
					id := "m_" + payload.IdemKey
					return core.DeliveryReceipt{ExternalMessageID: &id, DeliveredAt: dal.FormatISO(time.Now().UTC())}, nil
				},
			}
		},
	}, false)

	mgr, err := core.NewManager(db, adapters, core.WithMasterKey([]byte("compliance-test-key")), core.WithRedactor(redactor))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	created, err := mgr.Create(ctx, core.CreateInput{Kind: "mock", Name: "ACL Test", Enabled: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Personal subscription CLI bot with who_can_ask != owner_only must fail TosViolation.
	nonOwnerCLIBot := seedTestBot(t, db, "claude-team", "claude", "any_connector_peer")
	if _, err := mgr.GrantBotACL(ctx, created.ID, nonOwnerCLIBot.ID); !errors.Is(err, errno.HarnessPolicyViolation) {
		t.Fatalf("non-owner personal CLI bot ACL err = %v, want TosViolation", err)
	}

	// Personal subscription CLI bot with owner_only succeeds, but group peer or 2nd peer fails TosViolation.
	ownerCLIBot := seedTestBot(t, db, "claude-owner", "claude", "owner_only")
	if _, err := mgr.GrantBotACL(ctx, created.ID, ownerCLIBot.ID); err != nil {
		t.Fatalf("GrantBotACL owner CLI bot: %v", err)
	}
	// Idempotent grant succeeds.
	if _, err := mgr.GrantBotACL(ctx, created.ID, ownerCLIBot.ID); err != nil {
		t.Fatalf("idempotent GrantBotACL: %v", err)
	}
	if _, err := mgr.UpsertWhitelistMember(ctx, created.ID, core.WhitelistMemberInput{
		PeerID: "grp_1", PeerKind: core.PeerKindGroup,
	}); !errors.Is(err, errno.HarnessPolicyViolation) {
		t.Fatalf("group whitelist on personal CLI err = %v, want TosViolation", err)
	}
	if _, err := mgr.UpsertWhitelistMember(ctx, created.ID, core.WhitelistMemberInput{
		PeerID: "ou_owner", PeerKind: core.PeerKindDM, DisplayName: "Owner",
	}); err != nil {
		t.Fatalf("UpsertWhitelistMember owner DM: %v", err)
	}
	if _, err := mgr.UpsertWhitelistMember(ctx, created.ID, core.WhitelistMemberInput{
		PeerID: "ou_other", PeerKind: core.PeerKindDM,
	}); !errors.Is(err, errno.HarnessPolicyViolation) {
		t.Fatalf("second DM whitelist on personal CLI err = %v, want TosViolation", err)
	}

	// Outbox redacts secrets, chunks messages, and maps terminal errors to DeliveryFailed.
	if _, err := mgr.Start(ctx, created.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	outbox := core.NewOutbox(db, mgr, core.OutboxConfig{MaxAttempts: 2}, redactor)
	row, err := outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: created.ID,
		PeerID:      "ou_owner",
		Text:        "hello top-secret-token-xyz world",
		IdemKey:     "idem_redacted_1",
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	res, err := outbox.DeliverItem(ctx, row.ID)
	if err != nil || res.Status != core.OutboxStatusSent {
		t.Fatalf("DeliverItem = (%+v, %v), want sent", res, err)
	}
	joined := strings.Join(sentTexts, "")
	if strings.Contains(joined, "top-secret-token-xyz") || !strings.Contains(joined, "[REDACTED]") {
		t.Fatalf("outbox text not properly redacted: %q", joined)
	}

	failRow, err := outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: created.ID,
		PeerID:      "ou_owner",
		Text:        "FAIL_NOW",
		IdemKey:     "idem_fail_1",
	})
	if err != nil {
		t.Fatalf("Enqueue fail: %v", err)
	}
	failRes, err := outbox.DeliverItem(ctx, failRow.ID)
	if !errors.Is(err, errno.UpstreamError) || failRes.Status != core.OutboxStatusDead {
		t.Fatalf("DeliverItem failure = (%+v, %v), want DeliveryFailed + dead", failRes, err)
	}
	if failRes.LastError == nil || strings.Contains(*failRes.LastError, "top-secret-token-xyz") {
		t.Fatalf("outbox failure error leaked secret: %v", failRes.LastError)
	}
}

type testRegistrar struct {
	reg *eventbus.InMemorySecretRegistry
}

func (r *testRegistrar) RegisterSecret(secret string) {
	r.reg.Register(secret)
}

func TestManagerCreateDuplicateGitHubReturnsConflict(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	adapters := core.NewAdapterRegistry()
	if err := adapters.Register(&stubFactory{
		kind: "github",
		build: func(_ core.RuntimeConfig, _ core.SecretStore) *stubAdapter {
			return &stubAdapter{kind: "github", state: core.StateDisconnected}
		},
	}, false); err != nil {
		t.Fatalf("register github adapter: %v", err)
	}
	mgr, err := core.NewManager(db, adapters, core.WithMasterKey([]byte("unit-test-key")))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })

	first, err := mgr.Create(ctx, core.CreateInput{
		Kind:      "github",
		Name:      "Primary GitHub",
		Enabled:   true,
		AppSecret: strPtr("ghs_first_secret_value"),
		Config:    json.RawMessage(`{"account":"LunaY77"}`),
	})
	if err != nil {
		t.Fatalf("Create first github connector: %v", err)
	}

	// Duplicate kind="github" must map uq_connectors_singleton_github to 409 errno.Conflict
	// and must not persist extra connector rows or leak secrets.
	_, dupErr := mgr.Create(ctx, core.CreateInput{
		Kind:      "github",
		Name:      "Duplicate GitHub",
		Enabled:   true,
		AppSecret: strPtr("ghs_second_secret_value"),
		Config:    json.RawMessage(`{"account":"Other"}`),
	})
	if !errors.Is(dupErr, errno.Conflict) {
		t.Fatalf("duplicate github Create err = %v, want errno.Conflict (409)", dupErr)
	}
	cnt, err := db.ReaderQuery.Connector.WithContext(ctx).Where(db.ReaderQuery.Connector.Kind.Eq("github")).Count()
	if err != nil || cnt != 1 {
		t.Fatalf("expected 1 github connector row after rejected duplicate, got count=%d err=%v", cnt, err)
	}
	secretCnt, err := db.ReaderQuery.AppSetting.WithContext(ctx).
		Where(db.ReaderQuery.AppSetting.Key.Like("connector_secret:%")).
		Count()
	if err != nil || secretCnt != 1 {
		t.Fatalf("expected failed duplicate create not to leak secrets, got count=%d err=%v", secretCnt, err)
	}

	// Deleting the singleton allows recreating a new GitHub connector cleanly.
	if err := mgr.Delete(ctx, first.ID); err != nil {
		t.Fatalf("Delete first github connector: %v", err)
	}
	recreated, err := mgr.Create(ctx, core.CreateInput{
		Kind:    "github",
		Name:    "Recreated GitHub",
		Enabled: true,
		Config:  json.RawMessage(`{"account":"LunaY77"}`),
	})
	if err != nil || recreated.ID == first.ID {
		t.Fatalf("expected recreating github connector after delete to succeed, got (%+v, %v)", recreated, err)
	}
}
