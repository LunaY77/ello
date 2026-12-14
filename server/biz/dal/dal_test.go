package dal_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

// TestPoC4DualPoolSQLiteWALConcurrencyAndErrorMapping verifies PoC 4 part A:
// explicit WriterDB (MaxOpenConns=1, _txlock=immediate) + ReaderDB
// (MaxOpenConns=4, query_only=1) under 20x10 concurrent writers + 20x20
// concurrent readers achieves 0 SQLITE_BUSY, rejects writes on ReaderDB, and
// maps unique constraint violations to gorm.ErrDuplicatedKey.
func TestPoC4DualPoolSQLiteWALConcurrencyAndErrorMapping(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ello-poc.db")

	pair, err := dal.Open(ctx, dal.Options{
		Path:               dbPath,
		ReaderMaxOpenConns: 4,
		BusyTimeoutMS:      5000,
		SlowTxWarn:         100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	const (
		writerWorkers = 20
		writesPerWork = 10
		readerWorkers = 20
		readsPerWork  = 20
	)

	var wg sync.WaitGroup
	errCh := make(chan error, writerWorkers*writesPerWork+readerWorkers*readsPerWork)

	for w := 0; w < writerWorkers; w++ {
		wIdx := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < writesPerWork; i++ {
				id := fmt.Sprintf("bot_%02d_%02d", wIdx, i)
				name := fmt.Sprintf("worker-%02d-item-%02d", wIdx, i)
				now := time.Now().UTC().Format(time.RFC3339Nano)
				txErr := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
					row := &model.PocBot{
						ID:        id,
						Name:      name,
						Role:      "worker",
						Revision:  1,
						CreatedAt: now,
						UpdatedAt: now,
					}
					if err := tx.PocBot.WithContext(ctx).Create(row); err != nil {
						return nil, err
					}
					return []dal.OutboxEvent{{
						Entity:   "bot",
						Action:   "created",
						EntityID: id,
						Payload:  map[string]string{"name": name},
					}}, nil
				})
				if txErr != nil {
					errCh <- fmt.Errorf("writer %d/%d: %w", wIdx, i, txErr)
				}
			}
		}()
	}

	for r := 0; r < readerWorkers; r++ {
		rIdx := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < readsPerWork; i++ {
				if _, readErr := pair.ReaderQuery.PocBot.WithContext(ctx).Count(); readErr != nil {
					errCh <- fmt.Errorf("reader %d/%d: %w", rIdx, i, readErr)
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)

	for e := range errCh {
		t.Fatalf("concurrent dual-pool WAL error (expected 0 SQLITE_BUSY): %v", e)
	}

	// Verify exact row counts for both PocBot and atomic ChangeEvent Outbox.
	botCount, err := pair.ReaderQuery.PocBot.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count poc_bots: %v", err)
	}
	if botCount != writerWorkers*writesPerWork {
		t.Fatalf("expected %d poc_bots, got %d", writerWorkers*writesPerWork, botCount)
	}

	evCount, err := pair.ReaderQuery.ChangeEvent.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count change_events: %v", err)
	}
	if evCount != writerWorkers*writesPerWork {
		t.Fatalf("expected %d change_events, got %d", writerWorkers*writesPerWork, evCount)
	}

	// Verify ReaderDB (query_only=1) rejects write operations.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	readerWriteErr := pair.ReaderQuery.PocBot.WithContext(ctx).Create(&model.PocBot{
		ID:        "bot_reader_write",
		Name:      "should-fail-on-reader",
		Role:      "blocked",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if readerWriteErr == nil {
		t.Fatal("expected ReaderDB (query_only=1) to reject write operation, got nil")
	}

	// Verify TranslateError=true maps unique name collision to gorm.ErrDuplicatedKey.
	dupErr := pair.WriterQuery.PocBot.WithContext(ctx).Create(&model.PocBot{
		ID:        "bot_dup_id",
		Name:      "worker-00-item-00",
		Role:      "dup",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if !errors.Is(dupErr, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey on unique violation, got: %v", dupErr)
	}
}

// TestWriteTxCancelledContextShortCircuits verifies that WriteTx honors ctx
// cancellation immediately without executing the transaction callback.
func TestWriteTxCancelledContextShortCircuits(t *testing.T) {
	pair, err := dal.Open(context.Background(), dal.Options{
		Path: filepath.Join(t.TempDir(), "cancel.db"),
	})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	called := false
	txErr := pair.WriteTx(cancelledCtx, func(_ *query.Query) ([]dal.OutboxEvent, error) {
		called = true
		return nil, nil
	})
	if !errors.Is(txErr, context.Canceled) {
		t.Fatalf("expected context.Canceled from WriteTx, got: %v", txErr)
	}
	if called {
		t.Fatal("WriteTx executed callback despite already-cancelled context")
	}
}

// TestOpenInMemoryDualPoolSharedAndIsolated verifies that dal.Open(":memory:")
// connects WriterDB and ReaderDB to the same uniquely named shared-memory DB
// while isolating distinct DBPair instances from each other.
func TestOpenInMemoryDualPoolSharedAndIsolated(t *testing.T) {
	ctx := context.Background()
	pair1, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open pair1 (:memory:) failed: %v", err)
	}
	defer func() {
		_ = pair1.Close()
	}()

	pair2, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open pair2 (:memory:) failed: %v", err)
	}
	defer func() {
		_ = pair2.Close()
	}()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := pair1.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.PocBot.WithContext(ctx).Create(&model.PocBot{
			ID:        "mem_bot_1",
			Name:      "mem-worker",
			Role:      "developer",
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   "created",
			EntityID: "mem_bot_1",
			Payload:  map[string]string{"mode": "memory"},
		}}, nil
	}); err != nil {
		t.Fatalf("pair1 WriteTx failed: %v", err)
	}

	// ReaderDB on pair1 must see both the migrated schema and committed row.
	got, err := pair1.ReaderQuery.PocBot.WithContext(ctx).Where(pair1.ReaderQuery.PocBot.ID.Eq("mem_bot_1")).First()
	if err != nil {
		t.Fatalf("pair1 ReaderDB read-after-write failed: %v", err)
	}
	if got.Name != "mem-worker" {
		t.Fatalf("unexpected bot name from pair1 ReaderDB: %q", got.Name)
	}
	evCount, err := pair1.ReaderQuery.ChangeEvent.WithContext(ctx).Count()
	if err != nil || evCount != 1 {
		t.Fatalf("expected 1 outbox event on pair1 ReaderDB, got count=%d err=%v", evCount, err)
	}

	// ReaderDB on pair1 must still reject writes (query_only=ON).
	if writeErr := pair1.ReaderQuery.PocBot.WithContext(ctx).Create(&model.PocBot{
		ID:        "mem_bot_ro",
		Name:      "blocked",
		Role:      "ro",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}); writeErr == nil {
		t.Fatal("expected :memory: ReaderDB to reject writes")
	}

	// pair2 must have its own isolated in-memory DB with 0 bots.
	pair2Count, err := pair2.ReaderQuery.PocBot.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("pair2 ReaderDB count failed: %v", err)
	}
	if pair2Count != 0 {
		t.Fatalf("expected pair2 :memory: DB to be isolated with 0 rows, got %d", pair2Count)
	}
}
