// Package dal manages explicit dual-pool SQLite WAL connections (WriterDB with
// MaxOpenConns=1 + _txlock=immediate, ReaderDB with MaxOpenConns=4 +
// query_only=1) using pure-Go ncruces/go-sqlite3/gormlite (CGO_ENABLED=0).
package dal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/ncruces/go-sqlite3/vfs/memdb"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/LunaY77/ello/server/biz/dal/migrations"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	applogger "github.com/LunaY77/ello/server/pkg/logger"
)

const (
	defaultReaderMaxOpenConns = 4
	defaultBusyTimeoutMS      = 5000
	defaultSlowTxWarn         = 100 * time.Millisecond
	isoMillisLayout           = "2006-01-02T15:04:05.000Z"
)

// Options configures dual-pool SQLite WAL initialization.
type Options struct {
	Path               string
	ReaderMaxOpenConns int
	BusyTimeoutMS      int
	SlowTxWarn         time.Duration
	OnSlowTx           func(elapsed time.Duration)
	Logger             *slog.Logger
	// GormLogger optionally overrides the GORM SQL logger adapter. When nil,
	// Open mounts pkg/logger.NewGormLogger over the installed process default
	// logger if present, or stays silent in isolated unit tests and offline tools.
	GormLogger gormlogger.Interface
	Clock      func() time.Time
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
	memDBName  string
	slowTxWarn time.Duration
	onSlowTx   func(elapsed time.Duration)
	logger     *slog.Logger
	clock      func() time.Time

	writePublishMu    sync.Mutex
	onCommittedChange func(*model.ChangeEvent)
}

var memDBCounter atomic.Uint64

// Open initializes explicit WriterDB (MaxOpenConns=1, _txlock=immediate, WAL)
// and ReaderDB (MaxOpenConns=4, query_only=1) pools, applies embedded goose
// SQL migrations against WriterDB, and verifies foreign-key integrity.
func Open(ctx context.Context, opts Options) (*DBPair, error) {
	if opts.Path == "" {
		return nil, errors.New("sqlite database path is required")
	}
	opts = normalizeOptions(opts)

	isMemory := opts.Path == ":memory:"
	targetPath, memDBName, err := prepareTargetPath(opts.Path, isMemory)
	if err != nil {
		return nil, err
	}
	cleanupMemDB := func() {
		if memDBName != "" {
			memdb.Delete(memDBName)
		}
	}

	gormCfg := &gorm.Config{
		TranslateError: true,
		Logger:         resolveGormLogger(opts),
	}

	writerDB, writerSQL, err := openPool(buildWriterDSN(targetPath, opts.BusyTimeoutMS, isMemory), 1, gormCfg)
	if err != nil {
		cleanupMemDB()
		return nil, fmt.Errorf("open sqlite WriterDB: %w", err)
	}
	if err := MigrateUp(ctx, writerSQL); err != nil {
		_ = writerSQL.Close()
		cleanupMemDB()
		return nil, err
	}
	if err := VerifyForeignKeys(ctx, writerSQL); err != nil {
		_ = writerSQL.Close()
		cleanupMemDB()
		return nil, err
	}

	readerDB, readerSQL, err := openPool(buildReaderDSN(targetPath, opts.BusyTimeoutMS, isMemory), opts.ReaderMaxOpenConns, gormCfg)
	if err != nil {
		_ = writerSQL.Close()
		cleanupMemDB()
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

// Close closes both ReaderDB and WriterDB connection pools and releases any
// named in-memory memdb backing store.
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
	if p.memDBName != "" {
		memdb.Delete(p.memDBName)
	}
	return firstErr
}

// Now returns the current UTC time from the configured clock.
func (p *DBPair) Now() time.Time {
	return p.clock().UTC()
}

// NowISO returns the current UTC timestamp formatted in canonical millisecond
// ISO-8601 format (matching control-plane storage conventions).
func (p *DBPair) NowISO() string {
	return FormatISO(p.Now())
}

// FormatISO formats t as a canonical UTC millisecond ISO-8601 string.
func FormatISO(t time.Time) string {
	return t.UTC().Format(isoMillisLayout)
}

// ParseISO parses an RFC3339 / RFC3339Nano timestamp string and normalizes it
// to UTC. Callers comparing expiration timestamps must use ParseISO instead of
// raw lexicographical string comparison because RFC3339 strings with and without
// fractional seconds do not sort chronologically (e.g. 'Z' > '.').
func ParseISO(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// WriterSQL exposes the underlying *sql.DB for low-level diagnostics and
// migration round-trip verification.
func (p *DBPair) WriterSQL() *sql.DB {
	return p.writerSQL
}

// Devices returns a typed repository for paired_devices.
func (p *DBPair) Devices() *PairedDeviceRepo {
	return NewPairedDeviceRepo(p)
}

// PairingSessions returns a typed repository for pairing_sessions.
func (p *DBPair) PairingSessions() *PairingSessionRepo {
	return NewPairingSessionRepo(p)
}

// Settings returns a typed repository for app_settings.
func (p *DBPair) Settings() *AppSettingRepo {
	return NewAppSettingRepo(p)
}

// Idempotency returns a typed repository for idempotency_keys.
func (p *DBPair) Idempotency() *IdempotencyKeyRepo {
	return NewIdempotencyKeyRepo(p)
}

// ChangeEvents returns a typed repository for change_events.
func (p *DBPair) ChangeEvents() *ChangeEventRepo {
	return NewChangeEventRepo(p)
}

// MigrateUp applies all embedded goose SQL migrations up to the latest version.
func MigrateUp(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations.FS)
	if err != nil {
		return fmt.Errorf("initialize goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply goose migrations: %w", err)
	}
	return nil
}

// MigrateDown rolls back all embedded goose SQL migrations down to version 0.
func MigrateDown(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations.FS)
	if err != nil {
		return fmt.Errorf("initialize goose provider: %w", err)
	}
	if _, err := provider.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("rollback goose migrations: %w", err)
	}
	return nil
}

// VerifyForeignKeys runs SQLite PRAGMA foreign_key_check and returns an error
// if any foreign-key violation is detected.
func VerifyForeignKeys(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("run PRAGMA foreign_key_check: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var violations []string
	for rows.Next() {
		var (
			table  string
			rowid  sql.NullInt64
			parent string
			fkid   int64
		)
		if scanErr := rows.Scan(&table, &rowid, &parent, &fkid); scanErr != nil {
			return fmt.Errorf("scan PRAGMA foreign_key_check row: %w", scanErr)
		}
		violations = append(violations, fmt.Sprintf("%s(rowid=%d)->%s(fkid=%d)", table, rowid.Int64, parent, fkid))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate PRAGMA foreign_key_check: %w", err)
	}
	if len(violations) > 0 {
		return fmt.Errorf("foreign key check violations: %v", violations)
	}
	return nil
}

func normalizeOptions(opts Options) Options {
	if opts.ReaderMaxOpenConns < 1 {
		opts.ReaderMaxOpenConns = defaultReaderMaxOpenConns
	}
	if opts.BusyTimeoutMS <= 0 {
		opts.BusyTimeoutMS = defaultBusyTimeoutMS
	}
	if opts.SlowTxWarn <= 0 {
		opts.SlowTxWarn = defaultSlowTxWarn
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Clock == nil {
		opts.Clock = func() time.Time { return time.Now().UTC() }
	}
	return opts
}

// resolveGormLogger chooses the GORM logger attached to both WriterDB and
// ReaderDB. An explicit opts.GormLogger wins first; otherwise, if the host
// process installed a default structured logger via logger.SetDefault (such as
// ello-server serve), GORM is wired through logger.NewGormLogger with
// source="sqlite", SlowThreshold=200ms, IgnoreRecordNotFoundError=true, and
// ParameterizedQueries=true. Isolated unit tests and offline CLI tools that do
// not install a global logger remain silent with zero stderr side effects.
func resolveGormLogger(opts Options) gormlogger.Interface {
	if opts.GormLogger != nil {
		return opts.GormLogger
	}
	if installed, ok := applogger.InstalledDefault(); ok {
		return applogger.NewGormLogger(installed)
	}
	return gormlogger.Default.LogMode(gormlogger.Silent)
}

func prepareTargetPath(rawPath string, isMemory bool) (string, string, error) {
	if isMemory {
		// Assign a unique named memdb VFS path (leading "/" required by
		// ncruces/go-sqlite3/vfs/memdb) so WriterDB and ReaderDB share the same
		// in-memory database while parallel tests remain isolated.
		name := fmt.Sprintf("/memdb_%d", memDBCounter.Add(1))
		return name, name, nil
	}
	if err := os.MkdirAll(filepath.Dir(rawPath), 0o755); err != nil {
		return "", "", fmt.Errorf("create sqlite parent directory: %w", err)
	}
	return rawPath, "", nil
}

// sqliteDialector wraps gormlite's Dialector so Explain formats bound string
// values with standard SQL single quotes (') instead of double quotes (").
// Keeping string literals strictly single-quoted lets pkg/logger's SQL lexer
// scrub bound string parameters while preserving ANSI double-quoted table and
// column identifiers in slow-query and error logs. Optional GORM dialector
// interfaces are forwarded explicitly so TranslateError and nested-transaction
// SavePoints remain intact.
type sqliteDialector struct {
	gorm.Dialector
}

var (
	_ gorm.Dialector                     = (*sqliteDialector)(nil)
	_ gorm.ErrorTranslator               = (*sqliteDialector)(nil)
	_ gorm.SavePointerDialectorInterface = (*sqliteDialector)(nil)
)

// Explain delegates to gorm/logger.ExplainSQL using standard SQL single-quote
// string escaping.
func (*sqliteDialector) Explain(sql string, vars ...any) string {
	return gormlogger.ExplainSQL(sql, nil, "'", vars...)
}

// Translate forwards SQLite error translation to the wrapped gormlite dialector.
func (d *sqliteDialector) Translate(err error) error {
	if tr, ok := d.Dialector.(gorm.ErrorTranslator); ok {
		return tr.Translate(err)
	}
	return err
}

// SavePoint forwards nested-transaction savepoint creation to the wrapped dialector.
func (d *sqliteDialector) SavePoint(tx *gorm.DB, name string) error {
	if sp, ok := d.Dialector.(gorm.SavePointerDialectorInterface); ok {
		return sp.SavePoint(tx, name)
	}
	return tx.Exec("SAVEPOINT " + name).Error
}

// RollbackTo forwards nested-transaction savepoint rollback to the wrapped dialector.
func (d *sqliteDialector) RollbackTo(tx *gorm.DB, name string) error {
	if sp, ok := d.Dialector.(gorm.SavePointerDialectorInterface); ok {
		return sp.RollbackTo(tx, name)
	}
	return tx.Exec("ROLLBACK TO SAVEPOINT " + name).Error
}

func openPool(dsn string, maxOpen int, cfg *gorm.Config) (*gorm.DB, *sql.DB, error) {
	sqlDB, err := driver.Open(dsn, fts5.Register)
	if err != nil {
		return nil, nil, err
	}
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxOpen)
	db, err := gorm.Open(&sqliteDialector{Dialector: gormlite.OpenDB(sqlDB)}, cfg)
	if err != nil {
		_ = sqlDB.Close()
		return nil, nil, err
	}
	return db, sqlDB, nil
}

func buildWriterDSN(dbPath string, busyTimeoutMS int, isMemory bool) string {
	params := url.Values{}
	if isMemory {
		params.Add("vfs", "memdb")
	} else {
		params.Add("_pragma", "journal_mode(WAL)")
		params.Add("_pragma", "journal_size_limit(67108864)")
	}
	params.Add("_txlock", "immediate")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	params.Add("_pragma", "synchronous(NORMAL)")
	params.Add("_pragma", "foreign_keys(ON)")
	params.Add("_pragma", "cache_size(-64000)")
	params.Add("_pragma", "temp_store(MEMORY)")
	return formatSQLiteURI(dbPath, params)
}

func buildReaderDSN(dbPath string, busyTimeoutMS int, isMemory bool) string {
	params := url.Values{}
	if isMemory {
		params.Add("vfs", "memdb")
	}
	params.Add("_pragma", "query_only(ON)")
	params.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	params.Add("_pragma", "foreign_keys(ON)")
	params.Add("_pragma", "cache_size(-64000)")
	params.Add("_pragma", "temp_store(MEMORY)")
	return formatSQLiteURI(dbPath, params)
}

// sqliteURIPathEscaper percent-encodes URI-reserved characters per the SQLite
// URI filename specification so path segments containing '%', '?', or '#' never
// truncate query parameters (such as WAL, _txlock=immediate, or query_only).
var sqliteURIPathEscaper = strings.NewReplacer(
	"%", "%25",
	"?", "%3F",
	"#", "%23",
)

func formatSQLiteURI(dbPath string, params url.Values) string {
	escaped := sqliteURIPathEscaper.Replace(filepath.ToSlash(dbPath))
	return "file:" + escaped + "?" + params.Encode()
}
