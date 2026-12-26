package core_test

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

type configurableSendAdapter struct {
	failingConnectAdapter
	dedupeWindow time.Duration
	sendFn       func(ctx context.Context, peerID string, payload core.OutboundPayload) (core.DeliveryReceipt, error)
}

func (a *configurableSendAdapter) DedupeWindow() time.Duration { return a.dedupeWindow }

func (a *configurableSendAdapter) Send(ctx context.Context, peerID string, payload core.OutboundPayload) (core.DeliveryReceipt, error) {
	a.sendCalls.Add(1)
	if a.sendFn != nil {
		return a.sendFn(ctx, peerID, payload)
	}
	extID := "ext_cfg_1"
	return core.DeliveryReceipt{ExternalMessageID: &extID, DeliveredAt: dal.FormatISO(time.Now().UTC())}, nil
}

func seedTestConnector(ctx context.Context, t *testing.T, db *dal.DBPair, name string) string {
	t.Helper()
	now := db.NowISO()
	cid := constants.MustNewPrefixedID(constants.PrefixConnector)
	if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Connector.WithContext(ctx).Create(&model.Connector{
			ID: cid, Kind: "feishu", Name: name, Enabled: 1,
			ConfigJSON: "{}", ConnectionState: "connected", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("seed connector %s: %v", name, err)
	}
	return cid
}

func TestOutboxContextCancelDuringSendConvergesWithoutStrandingSending(t *testing.T) {
	baseCtx := context.Background()
	db := openCoreTestDB(t)

	cidDedupe := seedTestConnector(baseCtx, t, db, "CancelDedupeConn")
	cidNoDedupe := seedTestConnector(baseCtx, t, db, "CancelNoDedupeConn")
	cidRaceSent := seedTestConnector(baseCtx, t, db, "CancelRaceSentConn")

	inSendDedupe := make(chan struct{}, 1)
	adapterDedupe := &configurableSendAdapter{
		failingConnectAdapter: failingConnectAdapter{kind: "feishu"},
		dedupeWindow:          time.Hour,
		sendFn: func(ctx context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
			inSendDedupe <- struct{}{}
			<-ctx.Done()
			return core.DeliveryReceipt{}, ctx.Err()
		},
	}

	inSendNoDedupe := make(chan struct{}, 1)
	adapterNoDedupe := &configurableSendAdapter{
		failingConnectAdapter: failingConnectAdapter{kind: "feishu"},
		dedupeWindow:          0,
		sendFn: func(ctx context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
			inSendNoDedupe <- struct{}{}
			<-ctx.Done()
			return core.DeliveryReceipt{}, ctx.Err()
		},
	}

	inSendRaceSent := make(chan struct{}, 1)
	adapterRaceSent := &configurableSendAdapter{
		failingConnectAdapter: failingConnectAdapter{kind: "feishu"},
		dedupeWindow:          time.Hour,
		sendFn: func(ctx context.Context, _ string, _ core.OutboundPayload) (core.DeliveryReceipt, error) {
			inSendRaceSent <- struct{}{}
			<-ctx.Done()
			// Simulate remote provider accepting the request just as caller ctx cancels.
			extID := "ext_sent_on_cancel"
			return core.DeliveryReceipt{ExternalMessageID: &extID, DeliveredAt: dal.FormatISO(time.Now().UTC())}, nil
		},
	}

	adapters := map[string]core.Adapter{
		cidDedupe:   adapterDedupe,
		cidNoDedupe: adapterNoDedupe,
		cidRaceSent: adapterRaceSent,
	}
	outbox := core.NewOutbox(db, lookupAdapterFunc(func(cid string) core.Adapter { return adapters[cid] }), core.OutboxConfig{
		MaxAttempts:      3,
		BackoffDurations: []time.Duration{time.Second},
	}, nil)

	// 1. Cancel during adapter.Send with positive DedupeWindow -> converges to pending + next_retry_at (never stuck sending).
	itemDedupe, err := outbox.Enqueue(baseCtx, core.OutboxEnqueueInput{
		ConnectorID: cidDedupe, PeerID: "ou_c1", Text: "cancel with dedupe", IdemKey: "idem-cancel-dedupe", Kind: core.OutboxKindReply,
	})
	if err != nil {
		t.Fatalf("Enqueue itemDedupe: %v", err)
	}
	ctx1, cancel1 := context.WithCancel(baseCtx)
	done1 := make(chan error, 1)
	go func() {
		_, dErr := outbox.DeliverItem(ctx1, itemDedupe.ID)
		done1 <- dErr
	}()
	<-inSendDedupe
	cancel1()
	if dErr := <-done1; dErr == nil {
		t.Fatal("expected delivery error when ctx cancelled during adapter.Send")
	}
	got1, err := db.ReaderQuery.OutboxItem.WithContext(baseCtx).Where(db.ReaderQuery.OutboxItem.ID.Eq(itemDedupe.ID)).First()
	if err != nil {
		t.Fatalf("read itemDedupe: %v", err)
	}
	if got1.Status != string(core.OutboxStatusPending) || got1.NextRetryAt == nil || got1.Attempts != 1 {
		t.Fatalf("itemDedupe after cancel = (status=%q next_retry_at=%v attempts=%d), want pending + non-nil next_retry_at + attempts=1",
			got1.Status, got1.NextRetryAt, got1.Attempts)
	}

	// 2. Cancel during adapter.Send with zero DedupeWindow -> converges to uncertain (never stuck sending).
	itemNoDedupe, err := outbox.Enqueue(baseCtx, core.OutboxEnqueueInput{
		ConnectorID: cidNoDedupe, PeerID: "ou_c2", Text: "cancel no dedupe", IdemKey: "idem-cancel-nodedupe", Kind: core.OutboxKindReply,
	})
	if err != nil {
		t.Fatalf("Enqueue itemNoDedupe: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(baseCtx)
	done2 := make(chan error, 1)
	go func() {
		_, dErr := outbox.DeliverItem(ctx2, itemNoDedupe.ID)
		done2 <- dErr
	}()
	<-inSendNoDedupe
	cancel2()
	if dErr := <-done2; dErr == nil {
		t.Fatal("expected delivery error when ctx cancelled on zero-dedupe adapter")
	}
	got2, err := db.ReaderQuery.OutboxItem.WithContext(baseCtx).Where(db.ReaderQuery.OutboxItem.ID.Eq(itemNoDedupe.ID)).First()
	if err != nil {
		t.Fatalf("read itemNoDedupe: %v", err)
	}
	if got2.Status != string(core.OutboxStatusUncertain) || got2.NextRetryAt != nil || got2.Attempts != 1 {
		t.Fatalf("itemNoDedupe after cancel = (status=%q next_retry_at=%v attempts=%d), want uncertain + nil next_retry_at + attempts=1",
			got2.Status, got2.NextRetryAt, got2.Attempts)
	}

	// 3. Cancel just before adapter.Send returns success -> OutboxStatusSent still commits via detached persist ctx.
	itemSent, err := outbox.Enqueue(baseCtx, core.OutboxEnqueueInput{
		ConnectorID: cidRaceSent, PeerID: "ou_c3", Text: "sent on cancel", IdemKey: "idem-cancel-sent", Kind: core.OutboxKindReply,
	})
	if err != nil {
		t.Fatalf("Enqueue itemSent: %v", err)
	}
	ctx3, cancel3 := context.WithCancel(baseCtx)
	done3 := make(chan error, 1)
	go func() {
		_, dErr := outbox.DeliverItem(ctx3, itemSent.ID)
		done3 <- dErr
	}()
	<-inSendRaceSent
	cancel3()
	if dErr := <-done3; dErr != nil {
		t.Fatalf("expected nil error when adapter.Send succeeded as ctx cancelled, got %v", dErr)
	}
	got3, err := db.ReaderQuery.OutboxItem.WithContext(baseCtx).Where(db.ReaderQuery.OutboxItem.ID.Eq(itemSent.ID)).First()
	if err != nil {
		t.Fatalf("read itemSent: %v", err)
	}
	if got3.Status != string(core.OutboxStatusSent) {
		t.Fatalf("itemSent status = %q, want sent", got3.Status)
	}
}

func TestOutboxRecoverOrphanSendingAndZeroDedupeWindowGuard(t *testing.T) {
	ctx := context.Background()
	db := openCoreTestDB(t)

	cidWithWindow := seedTestConnector(ctx, t, db, "RecoverWindowConn")
	cidZeroWindow := seedTestConnector(ctx, t, db, "RecoverZeroWindowConn")

	adapterWithWindow := &configurableSendAdapter{
		failingConnectAdapter: failingConnectAdapter{kind: "feishu"},
		dedupeWindow:          time.Hour,
	}
	adapterZeroWindow := &configurableSendAdapter{
		failingConnectAdapter: failingConnectAdapter{kind: "feishu"},
		dedupeWindow:          0,
	}
	adapters := map[string]core.Adapter{
		cidWithWindow: adapterWithWindow,
		cidZeroWindow: adapterZeroWindow,
	}
	outbox := core.NewOutbox(db, lookupAdapterFunc(func(cid string) core.Adapter { return adapters[cid] }), core.OutboxConfig{
		MaxAttempts:      3,
		BackoffDurations: []time.Duration{time.Second},
	}, nil)

	now := db.Now()
	nowISO := dal.FormatISO(now)
	recentSendingAt := dal.FormatISO(now.Add(-10 * time.Second))
	expiredSendingAt := dal.FormatISO(now.Add(-2 * time.Hour))

	seedRow := func(cid, idem, status, payloadJSON string, attempts int64) string {
		t.Helper()
		id := constants.MustNewPrefixedID(constants.PrefixOutboxItem)
		if err := db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			return nil, tx.OutboxItem.WithContext(ctx).Create(&model.OutboxItem{
				ID: id, ConnectorID: cid, PeerID: "ou_rec", Kind: "reply",
				IdemKey: idem, PayloadJSON: payloadJSON, Status: status,
				Attempts: attempts, CreatedAt: nowISO, UpdatedAt: nowISO,
			})
		}); err != nil {
			t.Fatalf("seed row %s: %v", idem, err)
		}
		return id
	}

	// 1. Orphan sending with SendingAt==nil -> direct revert to pending + next_retry_at=now, attempts unchanged.
	idNoSendingAt := seedRow(cidZeroWindow, "idem-rec-nosending", string(core.OutboxStatusSending),
		`{"text":"pre-send crash","chunks":["pre-send crash"],"sent_count":0,"external_ids":[]}`, 0)

	// 2. Orphan sending with SendingAt within positive DedupeWindow and attempts<MaxAttempts -> pending + attempts=1.
	idWithinWindow := seedRow(cidWithWindow, "idem-rec-window-ok", string(core.OutboxStatusSending),
		`{"text":"in-flight crash ok","chunks":["in-flight crash ok"],"sent_count":0,"external_ids":[],"sending_at":"`+recentSendingAt+`"}`, 0)

	// 3. Orphan sending with SendingAt != nil and adapter DedupeWindow <= 0 -> uncertain.
	idZeroWindow := seedRow(cidZeroWindow, "idem-rec-zero-window", string(core.OutboxStatusSending),
		`{"text":"no dedupe crash","chunks":["no dedupe crash"],"sent_count":0,"external_ids":[],"sending_at":"`+recentSendingAt+`"}`, 0)

	// 4. Orphan sending with SendingAt past positive DedupeWindow -> uncertain.
	idExpiredWindow := seedRow(cidWithWindow, "idem-rec-expired", string(core.OutboxStatusSending),
		`{"text":"expired crash","chunks":["expired crash"],"sent_count":0,"external_ids":[],"sending_at":"`+expiredSendingAt+`"}`, 0)

	// 5. Orphan sending with SendingAt within window but attempts+1 >= MaxAttempts -> uncertain.
	idExhausted := seedRow(cidWithWindow, "idem-rec-exhausted", string(core.OutboxStatusSending),
		`{"text":"exhausted crash","chunks":["exhausted crash"],"sent_count":0,"external_ids":[],"sending_at":"`+recentSendingAt+`"}`, 2)

	// 6. Orphan sending with corrupt payload -> dead.
	idCorrupt := seedRow(cidWithWindow, "idem-rec-corrupt", string(core.OutboxStatusSending), "{bad-json", 0)

	// 7. Pending row with SendingAt != nil on zero-window adapter (verifies dedupeWindowExpired guard directly in DeliverItem).
	idPendingZeroWindow := seedRow(cidZeroWindow, "idem-pending-zero-window", string(core.OutboxStatusPending),
		`{"text":"pending with sending_at","chunks":["pending with sending_at"],"sent_count":0,"external_ids":[],"sending_at":"`+recentSendingAt+`"}`, 0)

	recovered, err := outbox.RecoverOrphanSending(ctx)
	if err != nil {
		t.Fatalf("RecoverOrphanSending: %v", err)
	}
	if recovered != 6 {
		t.Fatalf("RecoverOrphanSending recovered = %d, want 6", recovered)
	}

	readRow := func(id string) *model.OutboxItem {
		t.Helper()
		row, rErr := db.ReaderQuery.OutboxItem.WithContext(ctx).Where(db.ReaderQuery.OutboxItem.ID.Eq(id)).First()
		if rErr != nil {
			t.Fatalf("read row %s: %v", id, rErr)
		}
		return row
	}

	r1 := readRow(idNoSendingAt)
	if r1.Status != string(core.OutboxStatusPending) || r1.NextRetryAt == nil || r1.Attempts != 0 {
		t.Fatalf("SendingAt==nil orphan = (status=%q next_retry_at=%v attempts=%d), want pending + next_retry_at + attempts=0",
			r1.Status, r1.NextRetryAt, r1.Attempts)
	}

	r2 := readRow(idWithinWindow)
	if r2.Status != string(core.OutboxStatusPending) || r2.NextRetryAt == nil || r2.Attempts != 1 {
		t.Fatalf("within-window orphan = (status=%q next_retry_at=%v attempts=%d), want pending + next_retry_at + attempts=1",
			r2.Status, r2.NextRetryAt, r2.Attempts)
	}
	var p2 map[string]any
	if err := json.Unmarshal([]byte(r2.PayloadJSON), &p2); err != nil || p2["sending_at"] != recentSendingAt {
		t.Fatalf("within-window orphan must preserve sending_at=%q, got %s", recentSendingAt, r2.PayloadJSON)
	}

	r3 := readRow(idZeroWindow)
	if r3.Status != string(core.OutboxStatusUncertain) || r3.NextRetryAt != nil || r3.Attempts != 1 {
		t.Fatalf("zero-window orphan = (status=%q next_retry_at=%v attempts=%d), want uncertain + nil next_retry_at + attempts=1",
			r3.Status, r3.NextRetryAt, r3.Attempts)
	}

	r4 := readRow(idExpiredWindow)
	if r4.Status != string(core.OutboxStatusUncertain) || r4.NextRetryAt != nil || r4.Attempts != 1 {
		t.Fatalf("expired-window orphan = (status=%q next_retry_at=%v attempts=%d), want uncertain + nil next_retry_at + attempts=1",
			r4.Status, r4.NextRetryAt, r4.Attempts)
	}

	r5 := readRow(idExhausted)
	if r5.Status != string(core.OutboxStatusUncertain) || r5.NextRetryAt != nil || r5.Attempts != 3 {
		t.Fatalf("exhausted orphan = (status=%q next_retry_at=%v attempts=%d), want uncertain + nil next_retry_at + attempts=3",
			r5.Status, r5.NextRetryAt, r5.Attempts)
	}

	r6 := readRow(idCorrupt)
	if r6.Status != string(core.OutboxStatusDead) || r6.NextRetryAt != nil || r6.Attempts != 1 {
		t.Fatalf("corrupt orphan = (status=%q next_retry_at=%v attempts=%d), want dead + nil next_retry_at + attempts=1",
			r6.Status, r6.NextRetryAt, r6.Attempts)
	}

	// DeliverItem on pending row with SendingAt != nil & window <= 0 must transition to uncertain without calling Send.
	res7, err7 := outbox.DeliverItem(ctx, idPendingZeroWindow)
	if err7 == nil || res7.Status != core.OutboxStatusUncertain {
		t.Fatalf("DeliverItem(pending+sending_at+zeroWindow) = (%+v, %v), want status=uncertain + error", res7, err7)
	}
	if adapterZeroWindow.sendCalls.Load() != 0 {
		t.Fatalf("zero-window adapter.Send called %d times on uncertain item, want 0", adapterZeroWindow.sendCalls.Load())
	}

	// ProcessDueRetries must pick up both recovered pending items (idNoSendingAt & idWithinWindow) and deliver them cleanly.
	processed, err := outbox.ProcessDueRetries(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessDueRetries after recovery: %v", err)
	}
	if processed != 2 {
		t.Fatalf("ProcessDueRetries processed = %d, want 2", processed)
	}
	if got := readRow(idNoSendingAt).Status; got != string(core.OutboxStatusSent) {
		t.Fatalf("idNoSendingAt status after retry = %q, want sent", got)
	}
	if got := readRow(idWithinWindow).Status; got != string(core.OutboxStatusSent) {
		t.Fatalf("idWithinWindow status after retry = %q, want sent", got)
	}
	if adapterZeroWindow.sendCalls.Load() != 1 || adapterWithWindow.sendCalls.Load() != 1 {
		t.Fatalf("send counts after recovery retry: zeroWindow=%d withWindow=%d, want 1 and 1",
			adapterZeroWindow.sendCalls.Load(), adapterWithWindow.sendCalls.Load())
	}
}
