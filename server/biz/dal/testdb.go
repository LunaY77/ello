package dal

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ncruces/go-sqlite3/vfs/memdb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/LunaY77/ello/server/biz/dal/query"
)

var (
	migratedSnapshotOnce sync.Once
	migratedSnapshot     []byte
	migratedSnapshotErr  error
)

// OpenMigratedMemoryDB opens a freshly isolated dual-pool in-memory SQLite
// DBPair cloned from a process-wide pre-migrated schema snapshot (via
// ncruces/go-sqlite3/vfs/memdb) and registers DBPair.Close on t.Cleanup.
//
// Each call receives its own cloned byte backing store and unique memdb name
// with the exact WriterDB/ReaderDB PRAGMAs and GORM settings used by Open,
// ensuring 100% cross-test isolation while avoiding repeated goose migrations.
func OpenMigratedMemoryDB(t testing.TB, opts ...Options) *DBPair {
	t.Helper()

	snap, err := loadMigratedSnapshot()
	if err != nil {
		t.Fatalf("dal.OpenMigratedMemoryDB build template snapshot: %v", err)
	}

	var rawOpts Options
	if len(opts) > 0 {
		rawOpts = opts[0]
	}
	eff := normalizeOptions(rawOpts)

	// memdb.Create / memdb.Delete key the shared registry without a leading "/",
	// while the SQLite URI path must start with "/" so memVFS treats it as shared.
	memKey := fmt.Sprintf("memdb_%d", memDBCounter.Add(1))
	uriPath := "/" + memKey
	memdb.Create(memKey, bytes.Clone(snap))

	pair, err := openDualPoolFromTarget(uriPath, memKey, true, eff)
	if err != nil {
		memdb.Delete(memKey)
		t.Fatalf("dal.OpenMigratedMemoryDB open %s: %v", memKey, err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair
}

// OpenMigratedFileDB materializes the process-wide pre-migrated SQLite schema
// snapshot onto disk at path, opens a dual-pool WAL DBPair with identical
// WriterDB/ReaderDB PRAGMAs to Open, and registers DBPair.Close on t.Cleanup.
func OpenMigratedFileDB(t testing.TB, path string, opts ...Options) *DBPair {
	t.Helper()

	if path == "" {
		t.Fatal("dal.OpenMigratedFileDB requires a non-empty file path")
	}
	snap, err := loadMigratedSnapshot()
	if err != nil {
		t.Fatalf("dal.OpenMigratedFileDB build template snapshot: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("dal.OpenMigratedFileDB mkdir parent for %q: %v", path, err)
	}
	// Remove any stale WAL/SHM sidecars if path is reused inside a test.
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	if err := os.WriteFile(path, snap, 0o600); err != nil {
		t.Fatalf("dal.OpenMigratedFileDB write snapshot %q: %v", path, err)
	}

	var rawOpts Options
	if len(opts) > 0 {
		rawOpts = opts[0]
	}
	eff := normalizeOptions(rawOpts)

	pair, err := openDualPoolFromTarget(path, "", false, eff)
	if err != nil {
		t.Fatalf("dal.OpenMigratedFileDB open %q: %v", path, err)
	}
	t.Cleanup(func() {
		_ = pair.Close()
	})
	return pair
}

func openDualPoolFromTarget(targetPath, memDBName string, isMemory bool, opts Options) (*DBPair, error) {
	gormCfg := &gorm.Config{
		TranslateError: true,
		Logger:         logger.Default.LogMode(logger.Silent),
	}

	writerDB, writerSQL, err := openPool(buildWriterDSN(targetPath, opts.BusyTimeoutMS, isMemory), 1, gormCfg)
	if err != nil {
		return nil, fmt.Errorf("open sqlite WriterDB: %w", err)
	}
	readerDB, readerSQL, err := openPool(buildReaderDSN(targetPath, opts.BusyTimeoutMS, isMemory), opts.ReaderMaxOpenConns, gormCfg)
	if err != nil {
		_ = writerSQL.Close()
		return nil, fmt.Errorf("open sqlite ReaderDB: %w", err)
	}

	return &DBPair{
		WriterDB:    writerDB,
		ReaderDB:    readerDB,
		WriterQuery: query.Use(writerDB),
		ReaderQuery: query.Use(readerDB),
		writerSQL:   writerSQL,
		readerSQL:   readerSQL,
		memDBName:   memDBName,
		slowTxWarn:  opts.SlowTxWarn,
		onSlowTx:    opts.OnSlowTx,
		logger:      opts.Logger,
		clock:       opts.Clock,
	}, nil
}

func loadMigratedSnapshot() ([]byte, error) {
	migratedSnapshotOnce.Do(func() {
		migratedSnapshot, migratedSnapshotErr = buildMigratedSnapshot()
	})
	return migratedSnapshot, migratedSnapshotErr
}

func buildMigratedSnapshot() ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "ello-dal-template-*")
	if err != nil {
		return nil, fmt.Errorf("create template temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpPath := filepath.Join(tmpDir, "template.db")
	gormCfg := &gorm.Config{
		TranslateError: true,
		Logger:         logger.Default.LogMode(logger.Silent),
	}

	// Keep the template database in rollback-journal mode (DELETE) so the closed
	// file is a self-contained SQLite image that memdb.Create can mount directly
	// and OpenMigratedFileDB can promote to WAL on open.
	params := url.Values{}
	params.Add("_txlock", "immediate")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", defaultBusyTimeoutMS))
	params.Add("_pragma", "synchronous(OFF)")
	params.Add("_pragma", "foreign_keys(ON)")
	params.Add("_pragma", "temp_store(MEMORY)")

	_, sqlDB, err := openPool(formatSQLiteURI(tmpPath, params), 1, gormCfg)
	if err != nil {
		return nil, fmt.Errorf("open template sqlite db: %w", err)
	}

	ctx := context.Background()
	if err := MigrateUp(ctx, sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if err := VerifyForeignKeys(ctx, sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	if err := sqlDB.Close(); err != nil {
		return nil, fmt.Errorf("close template sqlite db: %w", err)
	}

	raw, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("read migrated template snapshot: %w", err)
	}
	return raw, nil
}
