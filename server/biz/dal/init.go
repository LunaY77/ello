// Package dal manages explicit dual-pool SQLite WAL connections (WriterDB with
// MaxOpenConns=1 + _txlock=immediate, ReaderDB with MaxOpenConns=4 +
// query_only=1) using pure-Go ncruces/go-sqlite3/gormlite (CGO_ENABLED=0).
package dal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/LunaY77/ello/server/biz/dal/migrations"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

// Options configures dual-pool SQLite WAL initialization.
type Options struct {
	Path               string
	ReaderMaxOpenConns int
	BusyTimeoutMS      int
	SlowTxWarn         time.Duration
	OnSlowTx           func(elapsed time.Duration)
}

// DBPair holds physically separated WriterDB and ReaderDB pools alongside
// their generated gorm.io/gen Query instances.
type DBPair struct {
	WriterDB    *gorm.DB
	ReaderDB    *gorm.DB
	WriterQuery *query.Query
	ReaderQuery *query.Query

	writerSQL  *sql.DB
	readerSQL  *sql.DB
	slowTxWarn time.Duration
	onSlowTx   func(elapsed time.Duration)
}

// Open initializes explicit WriterDB (MaxOpenConns=1, _txlock=immediate, WAL)
// and ReaderDB (MaxOpenConns=4, query_only=1) pools and runs embedded goose
// SQL migrations against WriterDB.
func Open(ctx context.Context, opts Options) (*DBPair, error) {
	if opts.Path == "" {
		return nil, errors.New("sqlite database path is required")
	}
	if opts.ReaderMaxOpenConns < 1 {
		opts.ReaderMaxOpenConns = 4
	}
	if opts.BusyTimeoutMS <= 0 {
		opts.BusyTimeoutMS = 5000
	}
	if opts.SlowTxWarn <= 0 {
		opts.SlowTxWarn = 100 * time.Millisecond
	}

	if opts.Path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(opts.Path), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite parent directory: %w", err)
		}
	}

	writerDSN := buildWriterDSN(opts.Path, opts.BusyTimeoutMS)
	readerDSN := buildReaderDSN(opts.Path, opts.BusyTimeoutMS)

	gormCfg := &gorm.Config{
		TranslateError: true,
		Logger:         logger.Default.LogMode(logger.Silent),
	}

	writerDB, err := gorm.Open(gormlite.Open(writerDSN), gormCfg)
	if err != nil {
		return nil, fmt.Errorf("open sqlite WriterDB: %w", err)
	}
	writerSQL, err := writerDB.DB()
	if err != nil {
		return nil, fmt.Errorf("unwrap WriterDB sql.DB: %w", err)
	}
	writerSQL.SetMaxOpenConns(1)
	writerSQL.SetMaxIdleConns(1)

	if err := runMigrations(ctx, writerSQL); err != nil {
		_ = writerSQL.Close()
		return nil, err
	}

	readerDB, err := gorm.Open(gormlite.Open(readerDSN), gormCfg)
	if err != nil {
		_ = writerSQL.Close()
		return nil, fmt.Errorf("open sqlite ReaderDB: %w", err)
	}
	readerSQL, err := readerDB.DB()
	if err != nil {
		_ = writerSQL.Close()
		return nil, fmt.Errorf("unwrap ReaderDB sql.DB: %w", err)
	}
	readerSQL.SetMaxOpenConns(opts.ReaderMaxOpenConns)
	readerSQL.SetMaxIdleConns(opts.ReaderMaxOpenConns)

	return &DBPair{
		WriterDB:    writerDB,
		ReaderDB:    readerDB,
		WriterQuery: query.Use(writerDB),
		ReaderQuery: query.Use(readerDB),
		writerSQL:   writerSQL,
		readerSQL:   readerSQL,
		slowTxWarn:  opts.SlowTxWarn,
		onSlowTx:    opts.OnSlowTx,
	}, nil
}

// Close closes both ReaderDB and WriterDB connection pools.
func (p *DBPair) Close() error {
	var firstErr error
	if p.readerSQL != nil {
		if err := p.readerSQL.Close(); err != nil {
			firstErr = err
		}
	}
	if p.writerSQL != nil {
		if err := p.writerSQL.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func buildWriterDSN(dbPath string, busyTimeoutMS int) string {
	params := url.Values{}
	params.Add("_txlock", "immediate")
	params.Add("_pragma", "journal_mode(WAL)")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	params.Add("_pragma", "synchronous(NORMAL)")
	params.Add("_pragma", "foreign_keys(ON)")
	return formatSQLiteURI(dbPath, params)
}

func buildReaderDSN(dbPath string, busyTimeoutMS int) string {
	params := url.Values{}
	params.Add("_pragma", "query_only(ON)")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	params.Add("_pragma", "foreign_keys(ON)")
	return formatSQLiteURI(dbPath, params)
}

func formatSQLiteURI(dbPath string, params url.Values) string {
	slashed := filepath.ToSlash(dbPath)
	return "file:" + slashed + "?" + params.Encode()
}

func runMigrations(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations.FS)
	if err != nil {
		return fmt.Errorf("initialize goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply goose migrations: %w", err)
	}
	return nil
}
