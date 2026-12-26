package core_test

import (
	"context"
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
)

func openCoreTestDB(t *testing.T) *dal.DBPair {
	t.Helper()
	pair, err := dal.Open(context.Background(), dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })
	return pair
}

type failingConnectAdapter struct {
	kind       string
	connectErr error
	sendCalls  atomic.Int32
}

func (a *failingConnectAdapter) Kind() string { return a.kind }

func (a *failingConnectAdapter) Connect(_ context.Context, _ core.RuntimeContext) error {
	return a.connectErr
}

func (a *failingConnectAdapter) Disconnect(_ context.Context) error { return nil }

func (a *failingConnectAdapter) Health(_ context.Context) core.AdapterHealth {
	return core.AdapterHealth{State: core.StateError, Ready: false}
}

func (a *failingConnectAdapter) Probe(_ context.Context) core.AdapterProbeResult {
	return core.AdapterProbeResult{OK: false, Kind: a.kind}
}

func (a *failingConnectAdapter) Send(_ context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
	a.sendCalls.Add(1)
	return core.DeliveryReceipt{DeliveredAt: dal.FormatISO(time.Now().UTC())}, nil
}
func (a *failingConnectAdapter) ChunkLimit() int             { return 4000 }
func (a *failingConnectAdapter) DedupeWindow() time.Duration { return time.Hour }

type stubFactory struct {
	kind    string
	adapter core.Adapter
}

func (f *stubFactory) Kind() string { return f.kind }
func (f *stubFactory) Create(_ core.RuntimeConfig, _ core.SecretStore) (core.Adapter, error) {
	return f.adapter, nil
}

type redactorFunc func(text string, extra ...string) string

func (f redactorFunc) RedactText(text string, extra ...string) string { return f(text, extra...) }

func TestAESGCMVaultHKDFRoundtripAndAADBinding(t *testing.T) {
	ctx := context.Background()
	db := openCoreTestDB(t)
	vault, err := core.NewAESGCMVault(db, []byte("test-master-key-material"))
	if err != nil {
		t.Fatalf("NewAESGCMVault: %v", err)
	}
	if err := vault.Set(ctx, "connector:alpha", "top-secret-value"); err != nil {
		t.Fatalf("vault.Set: %v", err)
	}
	got, ok, err := vault.Get(ctx, "connector:alpha")
	if err != nil || !ok || got != "top-secret-value" {
		t.Fatalf("vault.Get = (%q, %v, %v), want (top-secret-value, true, nil)", got, ok, err)
	}

	// Copy ciphertext from connector:alpha under connector:beta to prove AAD key binding rejects swaps.
	s := db.ReaderQuery.AppSetting
	row, err := s.WithContext(ctx).Where(s.Key.Eq("connector_secret:connector:alpha")).First()
	if err != nil {
		t.Fatalf("read app_settings row: %v", err)
	}
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.AppSetting.WithContext(ctx).Create(&model.AppSetting{
			Key:       "connector_secret:connector:beta",
			ValueJSON: row.ValueJSON,
			Revision:  1,
			UpdatedAt: db.NowISO(),
		})
	}); err != nil {
		t.Fatalf("insert swapped ciphertext: %v", err)
	}
	if _, _, err := vault.Get(ctx, "connector:beta"); !errors.Is(err, errno.ConnectorAuthError) {
		t.Fatalf("swapped-AAD Get err = %v, want ConnectorAuthError", err)
	}
}

func TestManagerStartReturnsScrubbedErrorOnNonErrNoConnectFailure(t *testing.T) {
	ctx := context.Background()
	db := openCoreTestDB(t)
	reg := core.NewAdapterRegistry()
	adapter := &failingConnectAdapter{
		kind:       "custom_test",
		connectErr: errors.New("dial tcp failed with raw-secret-token-999"),
	}
	if err := reg.Register(&stubFactory{kind: "custom_test", adapter: adapter}, true); err != nil {
		t.Fatalf("Register: %v", err)
	}
	mgr, err := core.NewManager(db, reg,
		core.WithMasterKey([]byte("mgr-test-master-key")),
		core.WithRedactor(redactorFunc(func(text string, _ ...string) string {
			return strings.ReplaceAll(text, "raw-secret-token-999", "[REDACTED]")
		})),
	)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	created, err := mgr.Create(ctx, core.CreateInput{
		Kind:    "custom_test",
		Name:    "FailStart",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, startErr := mgr.Start(ctx, created.ID)
	if !errors.Is(startErr, errno.ServiceUnavailable) {
		t.Fatalf("Start err = %v, want ServiceUnavailable (must not return nil)", startErr)
	}
	if strings.Contains(startErr.Error(), "raw-secret-token-999") {
		t.Fatalf("Start error leaked raw secret: %v", startErr)
	}

	view, err := mgr.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if view.ConnectionState != core.StateError {
		t.Fatalf("ConnectionState = %q, want error", view.ConnectionState)
	}
	if view.LastError == nil || strings.Contains(*view.LastError, "raw-secret-token-999") || !strings.Contains(*view.LastError, "[REDACTED]") {
		t.Fatalf("LastError = %v, want scrubbed message", view.LastError)
	}
}

type lookupAdapterFunc func(connectorID string) core.Adapter

func (f lookupAdapterFunc) GetAdapter(connectorID string) core.Adapter { return f(connectorID) }

func TestOutboxAbortsCorruptPayloadAndProcessesDueRetries(t *testing.T) {
	ctx := context.Background()
	db := openCoreTestDB(t)
	adapter := &failingConnectAdapter{kind: "feishu"}
	outbox := core.NewOutbox(db, lookupAdapterFunc(func(string) core.Adapter { return adapter }), core.OutboxConfig{}, nil)

	// Seed parent connector row for FK integrity.
	now := db.NowISO()
	cid := constants.MustNewPrefixedID(constants.PrefixConnector)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Connector.WithContext(ctx).Create(&model.Connector{
			ID: cid, Kind: "feishu", Name: "OutboxConn", Enabled: 1,
			ConfigJSON: "{}", ConnectionState: "connected", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed connector: %v", err)
	}

	// Corrupt PayloadJSON must immediately transition to dead without calling adapter.Send.
	corruptID := constants.MustNewPrefixedID(constants.PrefixOutboxItem)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.OutboxItem.WithContext(ctx).Create(&model.OutboxItem{
			ID: corruptID, ConnectorID: cid, PeerID: "ou_1", Kind: "reply",
			IdemKey: "idem-corrupt-1", PayloadJSON: "{corrupt-json",
			Status: string(core.OutboxStatusPending), CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed corrupt outbox item: %v", err)
	}
	res, err := outbox.DeliverItem(ctx, corruptID)
	if !errors.Is(err, errno.InternalError) {
		t.Fatalf("DeliverItem(corrupt) err = %v, want InternalError", err)
	}
	if res.Status != core.OutboxStatusDead || res.LastError == nil || !strings.Contains(*res.LastError, "corrupted") {
		t.Fatalf("corrupt item result = %+v, want status=dead with corrupted last_error", res)
	}
	if adapter.sendCalls.Load() != 0 {
		t.Fatalf("adapter.Send called %d times on corrupt payload, want 0", adapter.sendCalls.Load())
	}

	// Enqueue two items, schedule one in the past and one in the future, then run ProcessDueRetries.
	dueRow, err := outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: cid, PeerID: "ou_1", Text: "retry hello", IdemKey: "idem-due-1", Kind: core.OutboxKindReply,
	})
	if err != nil {
		t.Fatalf("Enqueue due: %v", err)
	}
	futureRow, err := outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: cid, PeerID: "ou_1", Text: "future hello", IdemKey: "idem-future-1", Kind: core.OutboxKindReply,
	})
	if err != nil {
		t.Fatalf("Enqueue future: %v", err)
	}
	past := dal.FormatISO(time.Now().UTC().Add(-time.Minute))
	future := dal.FormatISO(time.Now().UTC().Add(time.Hour))
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		tbl := tx.OutboxItem
		if _, uErr := tbl.WithContext(ctx).Where(tbl.ID.Eq(dueRow.ID)).UpdateSimple(tbl.NextRetryAt.Value(past)); uErr != nil {
			return nil, uErr
		}
		if _, uErr := tbl.WithContext(ctx).Where(tbl.ID.Eq(futureRow.ID)).UpdateSimple(tbl.NextRetryAt.Value(future)); uErr != nil {
			return nil, uErr
		}
		return nil, nil
	}); err != nil {
		t.Fatalf("update next_retry_at: %v", err)
	}

	processed, err := outbox.ProcessDueRetries(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessDueRetries: %v", err)
	}
	if processed != 1 {
		t.Fatalf("ProcessDueRetries = %d, want 1", processed)
	}
	if adapter.sendCalls.Load() != 1 {
		t.Fatalf("adapter.Send calls = %d, want 1", adapter.sendCalls.Load())
	}
	gotDue, err := db.ReaderQuery.OutboxItem.WithContext(ctx).Where(db.ReaderQuery.OutboxItem.ID.Eq(dueRow.ID)).First()
	if err != nil || gotDue.Status != string(core.OutboxStatusSent) {
		t.Fatalf("due item after ProcessDueRetries = (%+v, %v), want status=sent", gotDue, err)
	}
	gotFuture, err := db.ReaderQuery.OutboxItem.WithContext(ctx).Where(db.ReaderQuery.OutboxItem.ID.Eq(futureRow.ID)).First()
	if err != nil || gotFuture.Status != string(core.OutboxStatusPending) {
		t.Fatalf("future item after ProcessDueRetries = (%+v, %v), want status=pending", gotFuture, err)
	}
}

func TestRevokeDefaultBotACLClearsDefaultBotIDAndStartEnabled(t *testing.T) {
	ctx := context.Background()
	db := openCoreTestDB(t)
	reg := core.NewAdapterRegistry()
	okAdapter := &failingConnectAdapter{kind: "ok_kind", connectErr: nil}
	badAdapter := &failingConnectAdapter{kind: "bad_kind", connectErr: errors.New("offline")}
	if err := reg.Register(&stubFactory{kind: "ok_kind", adapter: okAdapter}, true); err != nil {
		t.Fatalf("Register ok_kind: %v", err)
	}
	if err := reg.Register(&stubFactory{kind: "bad_kind", adapter: badAdapter}, true); err != nil {
		t.Fatalf("Register bad_kind: %v", err)
	}
	mgr, err := core.NewManager(db, reg, core.WithMasterKey([]byte("acl-revoke-test-key")))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	now := db.NowISO()
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID: "bot_def_1", Name: "DefBot", NameKey: "defbot", DefaultHarnessID: "native",
			WhoCanAsk: "owner_only", Enabled: 1, Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	defBot := "bot_def_1"
	connOK, err := mgr.Create(ctx, core.CreateInput{
		Kind:         "ok_kind",
		Name:         "EnabledOK",
		Enabled:      true,
		DefaultBotID: &defBot,
	})
	if err != nil {
		t.Fatalf("Create connOK: %v", err)
	}
	if _, err := mgr.GrantBotACL(ctx, connOK.ID, defBot); err != nil {
		t.Fatalf("GrantBotACL: %v", err)
	}
	if _, err := mgr.Create(ctx, core.CreateInput{
		Kind:    "bad_kind",
		Name:    "EnabledBad",
		Enabled: true,
	}); err != nil {
		t.Fatalf("Create EnabledBad: %v", err)
	}
	if _, err := mgr.Create(ctx, core.CreateInput{
		Kind:    "ok_kind",
		Name:    "DisabledSkip",
		Enabled: false,
	}); err != nil {
		t.Fatalf("Create DisabledSkip: %v", err)
	}

	// Revoking ACL for the active DefaultBotID must atomically clear default_bot_id.
	if err := mgr.RevokeBotACL(ctx, connOK.ID, defBot); err != nil {
		t.Fatalf("RevokeBotACL: %v", err)
	}
	afterRevoke, err := mgr.Get(ctx, connOK.ID)
	if err != nil {
		t.Fatalf("Get after RevokeBotACL: %v", err)
	}
	if afterRevoke.DefaultBotID != nil {
		t.Fatalf("expected DefaultBotID cleared to nil after revoking its ACL, got %v", *afterRevoke.DefaultBotID)
	}

	// StartEnabled must start enabled healthy connectors while isolating failing ones.
	if started := mgr.StartEnabled(ctx); started != 1 {
		t.Fatalf("StartEnabled = %d, want 1", started)
	}
}

type blockingSendAdapter struct {
	failingConnectAdapter
	inSend  chan struct{}
	release chan struct{}
}

func (a *blockingSendAdapter) Send(_ context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
	a.sendCalls.Add(1)
	select {
	case a.inSend <- struct{}{}:
	default:
	}
	<-a.release
	extID := "ext_msg_1"
	return core.DeliveryReceipt{
		ExternalMessageID: &extID,
		DeliveredAt:       dal.FormatISO(time.Now().UTC()),
	}, nil
}

func TestOutboxConcurrentDeliverSingleFlightAndNoTerminalResurrection(t *testing.T) {
	ctx := context.Background()
	db := openCoreTestDB(t)
	adapter := &blockingSendAdapter{
		failingConnectAdapter: failingConnectAdapter{kind: "feishu"},
		inSend:                make(chan struct{}, 1),
		release:               make(chan struct{}),
	}
	outbox := core.NewOutbox(db, lookupAdapterFunc(func(string) core.Adapter { return adapter }), core.OutboxConfig{}, nil)

	now := db.NowISO()
	cid := constants.MustNewPrefixedID(constants.PrefixConnector)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Connector.WithContext(ctx).Create(&model.Connector{
			ID: cid, Kind: "feishu", Name: "RaceConn", Enabled: 1,
			ConfigJSON: "{}", ConnectionState: "connected", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed connector: %v", err)
	}

	row, err := outbox.Enqueue(ctx, core.OutboxEnqueueInput{
		ConnectorID: cid, PeerID: "ou_race", Text: "single delivery", IdemKey: "idem-race-1", Kind: core.OutboxKindReply,
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	statuses := make(chan core.OutboxStatus, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, dErr := outbox.DeliverItem(ctx, row.ID)
			errs <- dErr
			statuses <- res.Status
		}()
	}

	// Wait until the winning worker enters adapter.Send, then release it.
	<-adapter.inSend
	close(adapter.release)
	wg.Wait()
	close(errs)
	close(statuses)

	for dErr := range errs {
		if dErr != nil {
			t.Fatalf("concurrent DeliverItem returned error: %v", dErr)
		}
	}
	for st := range statuses {
		if st != core.OutboxStatusSent {
			t.Fatalf("concurrent DeliverItem status = %q, want sent", st)
		}
	}
	if calls := adapter.sendCalls.Load(); calls != 1 {
		t.Fatalf("adapter.Send called %d times under %d concurrent workers, want 1", calls, workers)
	}

	// Non-pending items (sending, dead, uncertain, cancelled, sent) MUST return
	// idempotently with zero outbound sends and zero status resurrection.
	adapter.sendCalls.Store(0)
	for _, st := range []core.OutboxStatus{
		core.OutboxStatusSending,
		core.OutboxStatusDead,
		core.OutboxStatusUncertain,
		core.OutboxStatusCancelled,
		core.OutboxStatusSent,
	} {
		id := constants.MustNewPrefixedID(constants.PrefixOutboxItem)
		if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			return nil, tx.OutboxItem.WithContext(ctx).Create(&model.OutboxItem{
				ID: id, ConnectorID: cid, PeerID: "ou_term", Kind: "reply",
				IdemKey: "idem-term-" + string(st), PayloadJSON: `{"text":"hello","chunks":["hello"]}`,
				Status: string(st), CreatedAt: now, UpdatedAt: now,
			})
		}); err != nil {
			t.Fatalf("seed %s row: %v", st, err)
		}
		res, dErr := outbox.DeliverItem(ctx, id)
		if dErr != nil {
			t.Fatalf("DeliverItem(%s) returned error: %v", st, dErr)
		}
		if res.Status != st {
			t.Fatalf("DeliverItem(%s) mutated status to %q", st, res.Status)
		}
	}
	if calls := adapter.sendCalls.Load(); calls != 0 {
		t.Fatalf("adapter.Send called %d times for non-pending rows, want 0", calls)
	}
}
