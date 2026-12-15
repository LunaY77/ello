package dal_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
)

// TestDualPoolSQLiteWALConcurrencyAndErrorMapping verifies explicit WriterDB
// (MaxOpenConns=1, _txlock=immediate) + ReaderDB (MaxOpenConns=4, query_only=1)
// under 20x10 concurrent writers + 20x20 concurrent readers achieves 0
// SQLITE_BUSY, rejects writes on ReaderDB, and maps unique constraint
// violations to gorm.ErrDuplicatedKey.
func TestDualPoolSQLiteWALConcurrencyAndErrorMapping(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ello-dual-pool.db")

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
				id := constants.MustNewPrefixedID(constants.PrefixBot)
				name := fmt.Sprintf("worker-%02d-item-%02d", wIdx, i)
				now := pair.NowISO()
				txErr := pair.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
					row := &model.Bot{
						ID:        id,
						Name:      name,
						NameKey:   strings.ToLower(name),
						Role:      "worker",
						Enabled:   1,
						Revision:  1,
						CreatedAt: now,
						UpdatedAt: now,
					}
					if err := tx.Bot.WithContext(ctx).Create(row); err != nil {
						return nil, err
					}
					rev := int64(1)
					return []dal.OutboxEvent{{
						Entity:   "bot",
						Action:   dal.ChangeActionCreated,
						EntityID: id,
						Scope:    map[string]string{"bot_id": id},
						Revision: &rev,
						Patch:    map[string]string{"name": name},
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
				if _, readErr := pair.ReaderQuery.Bot.WithContext(ctx).Count(); readErr != nil {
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

	botCount, err := pair.ReaderQuery.Bot.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count bots: %v", err)
	}
	if botCount != writerWorkers*writesPerWork {
		t.Fatalf("expected %d bots, got %d", writerWorkers*writesPerWork, botCount)
	}

	evCount, err := pair.ReaderQuery.ChangeEvent.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("count change_events: %v", err)
	}
	if evCount != writerWorkers*writesPerWork {
		t.Fatalf("expected %d change_events, got %d", writerWorkers*writesPerWork, evCount)
	}

	// Verify ReaderDB (query_only=1) rejects write operations.
	now := pair.NowISO()
	readerWriteErr := pair.ReaderQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:        constants.MustNewPrefixedID(constants.PrefixBot),
		Name:      "should-fail-on-reader",
		NameKey:   "should-fail-on-reader",
		Role:      "blocked",
		Enabled:   1,
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if readerWriteErr == nil {
		t.Fatal("expected ReaderDB (query_only=1) to reject write operation, got nil")
	}

	// Verify TranslateError=true maps unique name_key collision to gorm.ErrDuplicatedKey.
	dupErr := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:        constants.MustNewPrefixedID(constants.PrefixBot),
		Name:      "Worker-00-Item-00",
		NameKey:   "worker-00-item-00",
		Role:      "dup",
		Enabled:   1,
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
		Path: ":memory:",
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

// TestWriteTxSlowTransactionStructuredWarning verifies using Go 1.25
// testing/synctest virtual time that WriteTx emits a structured warning log
// and invokes OnSlowTx when elapsed exceeds SlowTxWarn (100ms), without any
// real wall-clock sleep.
func TestWriteTxSlowTransactionStructuredWarning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

		var slowCalls atomic.Int64
		var lastElapsed atomic.Int64
		pair, err := dal.Open(context.Background(), dal.Options{
			Path:       ":memory:",
			SlowTxWarn: 100 * time.Millisecond,
			Logger:     logger,
			OnSlowTx: func(elapsed time.Duration) {
				slowCalls.Add(1)
				lastElapsed.Store(int64(elapsed))
			},
		})
		if err != nil {
			t.Fatalf("dal.Open failed: %v", err)
		}
		defer func() {
			_ = pair.Close()
		}()

		// Fast transaction: must not warn.
		if err := pair.WriteTx(context.Background(), func(_ *query.Query) ([]dal.OutboxEvent, error) {
			return nil, nil
		}); err != nil {
			t.Fatalf("fast WriteTx failed: %v", err)
		}
		if slowCalls.Load() != 0 || logBuf.Len() != 0 {
			t.Fatalf("expected no slow-tx warning for fast tx, got calls=%d log=%q", slowCalls.Load(), logBuf.String())
		}

		// Slow transaction (150ms in virtual time): must warn and fire callback.
		if err := pair.WriteTx(context.Background(), func(_ *query.Query) ([]dal.OutboxEvent, error) {
			time.Sleep(150 * time.Millisecond)
			return nil, nil
		}); err != nil {
			t.Fatalf("slow WriteTx failed: %v", err)
		}
		if slowCalls.Load() != 1 {
			t.Fatalf("expected 1 slow-tx callback, got %d", slowCalls.Load())
		}
		if time.Duration(lastElapsed.Load()) < 150*time.Millisecond {
			t.Fatalf("expected elapsed >= 150ms, got %v", time.Duration(lastElapsed.Load()))
		}
		logLine := logBuf.String()
		if !strings.Contains(logLine, `"event_name":"db_slow_transaction"`) ||
			!strings.Contains(logLine, `"threshold_ms":100`) {
			t.Fatalf("expected structured db_slow_transaction warning log, got: %s", logLine)
		}
	})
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

	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	now := pair1.NowISO()
	if err := pair1.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:        botID,
			Name:      "mem-worker",
			NameKey:   "mem-worker",
			Role:      "developer",
			Enabled:   1,
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionCreated,
			EntityID: botID,
			Patch:    map[string]string{"mode": "memory"},
		}}, nil
	}); err != nil {
		t.Fatalf("pair1 WriteTx failed: %v", err)
	}

	got, err := pair1.ReaderQuery.Bot.WithContext(ctx).Where(pair1.ReaderQuery.Bot.ID.Eq(botID)).First()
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

	if writeErr := pair1.ReaderQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID:        constants.MustNewPrefixedID(constants.PrefixBot),
		Name:      "blocked",
		NameKey:   "blocked",
		Role:      "ro",
		Enabled:   1,
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	}); writeErr == nil {
		t.Fatal("expected :memory: ReaderDB to reject writes")
	}

	pair2Count, err := pair2.ReaderQuery.Bot.WithContext(ctx).Count()
	if err != nil {
		t.Fatalf("pair2 ReaderDB count failed: %v", err)
	}
	if pair2Count != 0 {
		t.Fatalf("expected pair2 :memory: DB to be isolated with 0 rows, got %d", pair2Count)
	}
}
