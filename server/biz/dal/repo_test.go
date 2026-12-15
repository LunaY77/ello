package dal_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestChangeEventOutboxAtomicityAndPagination(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	pair, err := dal.Open(ctx, dal.Options{
		Path:  ":memory:",
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	latest, err := pair.LatestChangeEventSeq(ctx)
	if err != nil || latest != 0 {
		t.Fatalf("expected empty LatestChangeEventSeq == 0, got seq=%d err=%v", latest, err)
	}

	// Rolled-back transaction must NOT commit its change_events row.
	sentinelErr := errors.New("force rollback")
	err = pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, appendErr := pair.AppendChangeEvent(ctx, tx, dal.OutboxEvent{
			Entity:   "bot",
			Action:   dal.ChangeActionCreated,
			EntityID: "bot_rolled_back",
		}); appendErr != nil {
			return nil, appendErr
		}
		return nil, sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("expected sentinelErr, got %v", err)
	}
	latest, err = pair.LatestChangeEventSeq(ctx)
	if err != nil || latest != 0 {
		t.Fatalf("expected 0 committed events after rollback, got seq=%d err=%v", latest, err)
	}

	// Commit 5 events across 2 timestamps so we can test PruneBefore + ResyncRequired.
	for i := 1; i <= 5; i++ {
		ev, appendErr := pair.ChangeEvents().Append(ctx, dal.OutboxEvent{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: fmt.Sprintf("bot_%d", i),
			Scope:    map[string]any{"index": i},
			Patch:    map[string]any{"step": i},
		})
		if appendErr != nil {
			t.Fatalf("append event %d failed: %v", i, appendErr)
		}
		if ev.Seq != int64(i) {
			t.Fatalf("expected seq=%d, got %d", i, ev.Seq)
		}
		now = now.Add(time.Minute)
	}

	after2, err := pair.ListChangeEventsAfter(ctx, 2, 2)
	if err != nil {
		t.Fatalf("ListChangeEventsAfter failed: %v", err)
	}
	if len(after2) != 2 || after2[0].Seq != 3 || after2[1].Seq != 4 {
		t.Fatalf("unexpected ListChangeEventsAfter(2, 2): %+v", after2)
	}

	page, err := pair.ChangeEvents().ListPage(ctx, 1, 2)
	if err != nil {
		t.Fatalf("ListPage failed: %v", err)
	}
	if !page.HasMore || page.ResyncRequired || page.LatestSeq != 5 || len(page.Items) != 2 {
		t.Fatalf("unexpected ListPage result: %+v", page)
	}

	// Prune first 3 events (seq 1, 2, 3) and verify ResyncRequired triggers for after=1.
	cutoff := dal.FormatISO(time.Date(2026, 12, 15, 9, 3, 0, 0, time.UTC))
	pruned, err := pair.ChangeEvents().PruneBefore(ctx, cutoff)
	if err != nil || pruned != 3 {
		t.Fatalf("expected 3 pruned events, got pruned=%d err=%v", pruned, err)
	}
	pageAfterPrune, err := pair.ChangeEvents().ListPage(ctx, 1, 10)
	if err != nil {
		t.Fatalf("ListPage after prune failed: %v", err)
	}
	if !pageAfterPrune.ResyncRequired || len(pageAfterPrune.Items) != 2 || pageAfterPrune.Items[0].Seq != 4 {
		t.Fatalf("expected ResyncRequired=true and items [4,5], got %+v", pageAfterPrune)
	}
}

func TestPairedDeviceAndPairingSessionRepos(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	pair, err := dal.Open(ctx, dal.Options{
		Path:  ":memory:",
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	devRepo := pair.Devices()
	pairRepo := pair.PairingSessions()

	// Create pairing session and verify duplicate code_hash maps to errno.Conflict.
	ps := &model.PairingSession{
		ID:         constants.MustNewPrefixedID(constants.PrefixPairingSession),
		CodeHash:   "sha256_unique_code_1",
		Role:       "ui_client",
		ScopesJSON: `["control:read","control:write"]`,
		ExpiresAt:  dal.FormatISO(now.Add(5 * time.Minute)),
	}
	if err := pairRepo.Create(ctx, ps); err != nil {
		t.Fatalf("Create pairing session failed: %v", err)
	}
	dupErr := pairRepo.Create(ctx, &model.PairingSession{
		ID:        constants.MustNewPrefixedID(constants.PrefixPairingSession),
		CodeHash:  "sha256_unique_code_1",
		Role:      "ui_client",
		ExpiresAt: dal.FormatISO(now.Add(5 * time.Minute)),
	})
	if !errors.Is(dupErr, errno.Conflict) {
		t.Fatalf("expected errno.Conflict on duplicate code_hash, got: %v", dupErr)
	}

	// Race 10 goroutines trying to consume the exact same one-time pairing code:
	// strictly 1 must succeed and 9 must fail with errno.PairingCodeInvalid.
	var wins atomic.Int64
	var invalidCount atomic.Int64
	var winningDevID atomic.Value
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			dev := &model.PairedDevice{
				ID:          constants.MustNewPrefixedID(constants.PrefixDevice),
				Name:        fmt.Sprintf("Pixel-%d", idx),
				TokenHash:   fmt.Sprintf("hmac_%d", idx),
				TokenPrefix: "dev_01",
				Platform:    "android",
			}
			_, created, consumeErr := pairRepo.ConsumeAndCreateDevice(ctx, "sha256_unique_code_1", dev)
			switch {
			case consumeErr == nil:
				wins.Add(1)
				winningDevID.Store(created.ID)
			case errors.Is(consumeErr, errno.PairingCodeInvalid):
				invalidCount.Add(1)
			default:
				t.Errorf("unexpected error in pairing race: %v", consumeErr)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 || invalidCount.Load() != 9 {
		t.Fatalf("expected strictly 1 win and 9 PairingCodeInvalid, got wins=%d invalid=%d", wins.Load(), invalidCount.Load())
	}

	devID := winningDevID.Load().(string)
	// Rename must reject whitespace-only and control-character names.
	for _, badName := range []string{"", "   ", "\t\n", "bad\x00name", "bad\nline"} {
		if _, renameErr := devRepo.Rename(ctx, devID, badName); !errors.Is(renameErr, errno.ValidationError) {
			t.Fatalf("Rename(%q) err = %v, want errno.ValidationError", badName, renameErr)
		}
	}
	renamed, err := devRepo.Rename(ctx, devID, "  Pixel 9 Pro  ")
	if err != nil || renamed.Name != "Pixel 9 Pro" {
		t.Fatalf("Rename failed: row=%+v err=%v", renamed, err)
	}

	ip := "100.64.0.12"
	if err := devRepo.TouchLastSeen(ctx, devID, dal.FormatISO(now.Add(time.Minute)), &ip); err != nil {
		t.Fatalf("TouchLastSeen failed: %v", err)
	}

	active, err := devRepo.List(ctx, dal.DeviceFilter{Role: "ui_client"})
	if err != nil || len(active) != 1 || active[0].LastIP == nil || *active[0].LastIP != ip {
		t.Fatalf("unexpected active device list: %+v err=%v", active, err)
	}

	// Revoke device and confirm it disappears from active list unless IncludeRevoked=true.
	revoked, err := devRepo.Revoke(ctx, devID)
	if err != nil || revoked.RevokedAt == nil {
		t.Fatalf("Revoke failed: row=%+v err=%v", revoked, err)
	}
	// Verify Outbox events for Rename (updated + role) and Revoke (deleted + name/role/revoked_at).
	devEvents, err := pair.ListChangeEventsAfter(ctx, 0, 10)
	if err != nil || len(devEvents) != 3 {
		t.Fatalf("expected 3 device change_events (created, updated, deleted), got len=%d err=%v", len(devEvents), err)
	}
	if devEvents[1].Action != dal.ChangeActionUpdated || devEvents[1].PatchJSON == nil {
		t.Fatalf("expected rename event action=updated with patch, got %+v", devEvents[1])
	}
	var renamePatch map[string]any
	if err := json.Unmarshal([]byte(*devEvents[1].PatchJSON), &renamePatch); err != nil {
		t.Fatalf("unmarshal rename patch: %v", err)
	}
	if renamePatch["name"] != "Pixel 9 Pro" || renamePatch["role"] != "ui_client" {
		t.Fatalf("unexpected rename patch: %+v", renamePatch)
	}
	if devEvents[2].Action != dal.ChangeActionDeleted || devEvents[2].PatchJSON == nil {
		t.Fatalf("expected revoke event action=deleted (for device.revoked SSE) with patch, got %+v", devEvents[2])
	}
	var revokePatch map[string]any
	if err := json.Unmarshal([]byte(*devEvents[2].PatchJSON), &revokePatch); err != nil {
		t.Fatalf("unmarshal revoke patch: %v", err)
	}
	if revokePatch["name"] != "Pixel 9 Pro" || revokePatch["role"] != "ui_client" || revokePatch["revoked_at"] == "" {
		t.Fatalf("unexpected revoke patch: %+v", revokePatch)
	}

	activeAfter, err := devRepo.List(ctx, dal.DeviceFilter{})
	if err != nil || len(activeAfter) != 0 {
		t.Fatalf("expected 0 active devices after revoke, got %d err=%v", len(activeAfter), err)
	}
	allAfter, err := devRepo.List(ctx, dal.DeviceFilter{IncludeRevoked: true})
	if err != nil || len(allAfter) != 1 {
		t.Fatalf("expected 1 device with IncludeRevoked=true, got %d err=%v", len(allAfter), err)
	}

	// Expired pairing session must fail with errno.PairingCodeInvalid, including
	// when expires_at omits fractional seconds ("...T10:00:00Z") while clock has
	// milliseconds ("...T10:00:00.500Z"), where raw string compare ('Z' > '.')
	// previously bypassed expiration.
	now = time.Date(2026, 12, 15, 10, 0, 0, 500*int(time.Millisecond), time.UTC)
	if err := pair.WriterQuery.PairingSession.WithContext(ctx).Create(&model.PairingSession{
		ID:        constants.MustNewPrefixedID(constants.PrefixPairingSession),
		CodeHash:  "sha256_expired_rfc3339_no_millis",
		Role:      "execution_node",
		ExpiresAt: "2026-12-15T10:00:00Z",
		CreatedAt: "2026-12-15T09:55:00Z",
	}); err != nil {
		t.Fatalf("insert non-millis expired pairing session failed: %v", err)
	}
	_, _, noMillisErr := pairRepo.ConsumeAndCreateDevice(ctx, "sha256_expired_rfc3339_no_millis", &model.PairedDevice{
		ID:          constants.MustNewPrefixedID(constants.PrefixDevice),
		Name:        "NodeNoMillis",
		TokenHash:   "hmac_exp_nm",
		TokenPrefix: "dev_01",
		Platform:    "linux",
	})
	if !errors.Is(noMillisErr, errno.PairingCodeInvalid) {
		t.Fatalf("expected errno.PairingCodeInvalid for 500ms-expired non-millis RFC3339 code, got: %v", noMillisErr)
	}

	// PairingSessionRepo.Create must normalize RFC3339 offsets to canonical UTC
	// millis and reject malformed timestamps.
	normPS := &model.PairingSession{
		ID:        constants.MustNewPrefixedID(constants.PrefixPairingSession),
		CodeHash:  "sha256_normalized",
		Role:      "ui_client",
		ExpiresAt: "2026-12-15T10:05:00+00:00",
	}
	if err := pairRepo.Create(ctx, normPS); err != nil {
		t.Fatalf("Create normalized pairing session failed: %v", err)
	}
	if normPS.ExpiresAt != "2026-12-15T10:05:00.000Z" {
		t.Fatalf("expected normalized ExpiresAt, got %q", normPS.ExpiresAt)
	}
	if err := pairRepo.Create(ctx, &model.PairingSession{
		ID:        constants.MustNewPrefixedID(constants.PrefixPairingSession),
		CodeHash:  "sha256_bad_ts",
		Role:      "ui_client",
		ExpiresAt: "not-a-timestamp",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected errno.ValidationError for invalid ExpiresAt, got: %v", err)
	}
}

func TestAppSettingRepoOptimisticLockAndOutbox(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	repo := pair.Settings()
	if _, err := repo.Get(ctx, "missing"); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected errno.ResourceNotFound for missing setting, got: %v", err)
	}

	if _, err := repo.Set(ctx, "ui.bad", "{not-valid-json", nil); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected errno.ValidationError for invalid value_json, got: %v", err)
	}

	created, err := repo.Set(ctx, "ui.theme", `"dark"`, nil)
	if err != nil || created.Revision != 1 {
		t.Fatalf("Set create failed: row=%+v err=%v", created, err)
	}

	rev1 := int64(1)
	updated, err := repo.Set(ctx, "ui.theme", `{"mode":"light"}`, &rev1)
	if err != nil || updated.Revision != 2 || updated.ValueJSON != `{"mode":"light"}` {
		t.Fatalf("optimistic Set failed: row=%+v err=%v", updated, err)
	}

	// Stale revision 1 must now return errno.RevisionConflict.
	if _, err := repo.Set(ctx, "ui.theme", `"system"`, &rev1); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected errno.RevisionConflict on stale revision, got: %v", err)
	}

	// Expected revision on non-existent key must return errno.ResourceNotFound.
	if _, err := repo.Set(ctx, "ui.nonexistent", `"x"`, &rev1); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected errno.ResourceNotFound on missing optimistic key, got: %v", err)
	}

	if err := repo.Delete(ctx, "ui.theme"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := repo.Delete(ctx, "ui.theme"); !errors.Is(err, errno.ResourceNotFound) {
		t.Fatalf("expected errno.ResourceNotFound on double Delete, got: %v", err)
	}

	events, err := pair.ListChangeEventsAfter(ctx, 0, 10)
	if err != nil || len(events) != 3 {
		t.Fatalf("expected 3 change_events (created, updated, deleted), got len=%d err=%v", len(events), err)
	}
	// Verify Outbox patch aligns with legacy Python settings_repository.py ("value", not "value_json").
	var createdPatch map[string]any
	if events[0].PatchJSON == nil || json.Unmarshal([]byte(*events[0].PatchJSON), &createdPatch) != nil {
		t.Fatalf("expected valid created patch_json, got %+v", events[0])
	}
	if createdPatch["key"] != "ui.theme" || createdPatch["value"] != "dark" {
		t.Fatalf("unexpected settings created patch: %+v", createdPatch)
	}
	var updatedPatch map[string]any
	if events[1].PatchJSON == nil || json.Unmarshal([]byte(*events[1].PatchJSON), &updatedPatch) != nil {
		t.Fatalf("expected valid updated patch_json, got %+v", events[1])
	}
	valObj, ok := updatedPatch["value"].(map[string]any)
	if !ok || valObj["mode"] != "light" {
		t.Fatalf("expected decoded JSON object under patch.value, got %+v", updatedPatch)
	}
}

func TestIdempotencyKeyRepoConflictReservationAndExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	pair, err := dal.Open(ctx, dal.Options{
		Path:  ":memory:",
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	repo := pair.Idempotency()
	saved, err := repo.Save(ctx, &model.IdempotencyKey{
		IdemKey:      "req-1",
		Method:       "POST",
		Route:        "/v1/bots",
		RequestHash:  "hash-a",
		StatusCode:   201,
		ResponseJSON: `{"id":"bot_1"}`,
	}, time.Hour)
	if err != nil || saved.StatusCode != 201 {
		t.Fatalf("Save failed: row=%+v err=%v", saved, err)
	}

	hit, found, err := repo.Lookup(ctx, "req-1", "POST", "/v1/bots", "hash-a")
	if err != nil || !found || hit == nil || hit.ResponseJSON != `{"id":"bot_1"}` {
		t.Fatalf("Lookup hit failed: row=%+v found=%v err=%v", hit, found, err)
	}

	// Reusing same key with different request hash must return errno.IdempotencyConflict.
	if _, _, err := repo.Lookup(ctx, "req-1", "POST", "/v1/bots", "hash-b"); !errors.Is(err, errno.IdempotencyConflict) {
		t.Fatalf("expected errno.IdempotencyConflict on hash mismatch, got: %v", err)
	}

	// Concurrent TryReserve on a fresh key must award strictly 1 winner.
	var won atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, resErr := repo.TryReserve(ctx, &model.IdempotencyKey{
				IdemKey:     "reserve-1",
				Method:      "POST",
				Route:       "/v1/runs",
				RequestHash: "hash-run",
				StatusCode:  200,
			}, time.Hour)
			if resErr != nil {
				t.Errorf("TryReserve error: %v", resErr)
				return
			}
			if ok {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("expected strictly 1 TryReserve winner, got %d", won.Load())
	}

	// Advance clock past TTL and verify Lookup treats entry as expired and PurgeExpired removes both.
	now = now.Add(2 * time.Hour)
	// Also seed a non-millisecond RFC3339 row expired by 500ms to verify parsed comparison.
	nowWithMillis := now.Add(500 * time.Millisecond)
	now = nowWithMillis
	if err := pair.WriterQuery.IdempotencyKey.WithContext(ctx).Create(&model.IdempotencyKey{
		IdemKey:      "req-nomillis",
		Method:       "POST",
		Route:        "/v1/bots",
		RequestHash:  "hash-nm",
		StatusCode:   200,
		ResponseJSON: `{}`,
		CreatedAt:    "2026-12-15T11:00:00Z",
		ExpiresAt:    nowWithMillis.Truncate(time.Second).Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("seed non-millis idempotency_key failed: %v", err)
	}
	missNM, foundNM, err := repo.Lookup(ctx, "req-nomillis", "POST", "/v1/bots", "hash-nm")
	if err != nil || foundNM || missNM != nil {
		t.Fatalf("expected nil lookup for 500ms-expired non-millis key, got row=%+v found=%v err=%v", missNM, foundNM, err)
	}

	miss, found, err := repo.Lookup(ctx, "req-1", "POST", "/v1/bots", "hash-a")
	if err != nil || found || miss != nil {
		t.Fatalf("expected nil lookup after expiry, got row=%+v found=%v err=%v", miss, found, err)
	}
	purged, err := repo.PurgeExpired(ctx)
	if err != nil || purged != 3 {
		t.Fatalf("expected 3 purged keys, got purged=%d err=%v", purged, err)
	}
}
