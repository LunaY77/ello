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
