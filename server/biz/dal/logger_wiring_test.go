package dal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	applogger "github.com/LunaY77/ello/server/pkg/logger"
)

func TestOpenGormLoggerWiringAndSilentDefault(t *testing.T) {
	ctx := context.Background()

	// 1. Without an installed global logger, dal.Open stays silent with zero side effects.
	prevDefault, hadPrev := applogger.InstalledDefault()
	applogger.SetDefault(nil)
	t.Cleanup(func() {
		if hadPrev {
			applogger.SetDefault(prevDefault)
		} else {
			applogger.SetDefault(nil)
		}
	})

	silentPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open (silent default): %v", err)
	}
	defer func() { _ = silentPair.Close() }()

	// 2. When logger.SetDefault is installed (as in ello-server serve), dal.Open
	// wires WriterDB and ReaderDB onto pkg/logger.NewGormLogger with source="sqlite",
	// IgnoreRecordNotFoundError=true, and ParameterizedQueries=true.
	var buf bytes.Buffer
	l, err := applogger.New(applogger.Config{
		Level:         "info",
		Console:       true,
		ConsoleFormat: applogger.ConsoleFormatJSON,
		ConsoleWriter: &buf,
	})
	if err != nil {
		t.Fatalf("logger.New: %v", err)
	}
	defer func() { _ = l.Shutdown(ctx) }()
	applogger.SetDefault(l)

	// Confirm silentPair opened prior to SetDefault emits zero logs even on SQL error.
	var silentDummy int
	if err := silentPair.WriterDB.WithContext(ctx).Raw("SELECT * FROM nonexistent_silent_tbl").Scan(&silentDummy).Error; err == nil {
		t.Fatal("expected SQL error on nonexistent_silent_tbl")
	}
	if buf.Len() != 0 {
		t.Fatalf("expected silentPair to stay silent, got logs: %s", buf.String())
	}

	wiredPair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open (wired default): %v", err)
	}
	defer func() { _ = wiredPair.Close() }()

	if _, ok := wiredPair.WriterDB.Logger.(gorm.ParamsFilter); !ok {
		t.Fatalf("expected WriterDB logger to implement gorm.ParamsFilter, got %T", wiredPair.WriterDB.Logger)
	}
	if _, ok := wiredPair.ReaderDB.Logger.(gorm.ParamsFilter); !ok {
		t.Fatalf("expected ReaderDB logger to implement gorm.ParamsFilter, got %T", wiredPair.ReaderDB.Logger)
	}

	// gorm.ErrRecordNotFound must be ignored by default.
	var missing model.AppSetting
	findErr := wiredPair.ReaderDB.WithContext(ctx).Where("key = ?", "does-not-exist").First(&missing).Error
	if !errors.Is(findErr, gorm.ErrRecordNotFound) {
		t.Fatalf("expected gorm.ErrRecordNotFound, got %v", findErr)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected ErrRecordNotFound to be suppressed, got logs: %s", buf.String())
	}

	// Real SQL error via DB.Scan (which routes through gorm/logger.Recorder and
	// invokes sqliteDialector.Explain with single-quoted strings) must emit
	// source="sqlite" at ERROR, preserve ANSI double-quoted identifiers verbatim,
	// and scrub bound string arguments to '?'.
	const sensitiveBind = "sql-bind-secret-never-appear-in-logs"
	var dummy int
	sqlErr := wiredPair.WriterDB.WithContext(ctx).Raw(
		`-- check user's lookup
SELECT "nonexistent_table_for_test"."id", "nonexistent_table_for_test"."title" FROM "nonexistent_table_for_test" WHERE "nonexistent_table_for_test"."secret" = ?`,
		sensitiveBind,
	).Scan(&dummy).Error
	if sqlErr == nil {
		t.Fatal("expected SQL error on nonexistent table")
	}
	if strings.Contains(buf.String(), sensitiveBind) {
		t.Fatalf("GORM ParameterizedQueries leaked SQL bind parameter: %s", buf.String())
	}

	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("unmarshal gorm error log %q: %v", buf.String(), err)
	}
	if rec["level"] != "error" || rec["source"] != "sqlite" || rec["msg"] != "sql query error" {
		t.Fatalf("unexpected gorm error log record: %v", rec)
	}
	loggedSQL, _ := rec["sql"].(string)
	for _, wantIdent := range []string{`"nonexistent_table_for_test"."id"`, `"nonexistent_table_for_test"."title"`, `"nonexistent_table_for_test"."secret"`, `'?'`} {
		if !strings.Contains(loggedSQL, wantIdent) {
			t.Fatalf("expected SQL log to preserve %s, got: %s", wantIdent, loggedSQL)
		}
	}

	// Verify Windows trailing-backslash bind parameter before a subsequent secret
	// parameter in DB.Scan never flips SQLite single-quote state.
	buf.Reset()
	const winDesyncSecret = "TOP_SECRET_WIN_PATH_DESYNC_998877"
	var winDummy int
	_ = wiredPair.WriterDB.WithContext(ctx).Raw(
		`SELECT "app_settings"."key" FROM "missing_win_path_tbl" WHERE "path" = ? AND "secret" = ?`,
		`C:\Users\alice\`,
		winDesyncSecret,
	).Scan(&winDummy).Error
	if strings.Contains(buf.String(), winDesyncSecret) || strings.Contains(buf.String(), `C:\Users\alice\`) {
		t.Fatalf("Windows trailing backslash flipped quote state and leaked secret: %s", buf.String())
	}
	var winRec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &winRec); err != nil {
		t.Fatalf("unmarshal win path sql error log %q: %v", buf.String(), err)
	}
	if winSQL, _ := winRec["sql"].(string); winSQL != `SELECT "app_settings"."key" FROM "missing_win_path_tbl" WHERE "path" = '?' AND "secret" = '?'` {
		t.Fatalf("unexpected win path scrubbed SQL: %q", winSQL)
	}

	// Verify sqliteDialector preserves GORM ErrorTranslator (ErrDuplicatedKey)
	// and SavePointerDialectorInterface (nested Transaction savepoints).
	buf.Reset()
	setting := model.AppSetting{Key: "logger_wiring_dup_key", ValueJSON: `{"ok":true}`, UpdatedAt: wiredPair.NowISO()}
	if err := wiredPair.WriterDB.WithContext(ctx).Create(&setting).Error; err != nil {
		t.Fatalf("seed app_setting: %v", err)
	}
	dupErr := wiredPair.WriterDB.WithContext(ctx).Create(&setting).Error
	if !errors.Is(dupErr, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected sqliteDialector ErrorTranslator to return gorm.ErrDuplicatedKey, got %v", dupErr)
	}
	if err := wiredPair.WriterDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		innerErr := tx.Transaction(func(nested *gorm.DB) error {
			if err := nested.Create(&model.AppSetting{Key: "logger_wiring_savepoint", ValueJSON: `{"nested":true}`, UpdatedAt: wiredPair.NowISO()}).Error; err != nil {
				return err
			}
			return errors.New("rollback savepoint")
		})
		if innerErr == nil {
			t.Fatal("expected nested savepoint rollback error")
		}
		return nil
	}); err != nil {
		t.Fatalf("outer transaction with nested savepoint failed: %v", err)
	}
	var rolledBack model.AppSetting
	if err := wiredPair.ReaderDB.WithContext(ctx).Where("key = ?", "logger_wiring_savepoint").First(&rolledBack).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected nested savepoint row to be rolled back, got err=%v", err)
	}

	// 3. Explicit Options.GormLogger verifies deterministic slow-query WARN via
	// real DB.Scan while keeping ANSI double-quoted identifiers readable and
	// scrubbing bound string values.
	buf.Reset()
	customGL := applogger.NewGormLogger(l, applogger.WithGormClock(func() time.Time {
		return time.Now().Add(250 * time.Millisecond)
	}))
	customPair, err := dal.Open(ctx, dal.Options{
		Path:       ":memory:",
		GormLogger: customGL,
	})
	if err != nil {
		t.Fatalf("dal.Open (explicit GormLogger): %v", err)
	}
	defer func() { _ = customPair.Close() }()

	// Seed a row then run a slow DB.Scan with double-quoted identifiers and a secret bind param.
	var scannedKey string
	if err := customPair.ReaderDB.WithContext(ctx).Raw(
		`SELECT "app_settings"."key" FROM "app_settings" WHERE "app_settings"."key" = ?`,
		"slow-scan-secret-param",
	).Scan(&scannedKey).Error; err != nil {
		t.Fatalf("slow DB.Scan: %v", err)
	}
	if strings.Contains(buf.String(), "slow-scan-secret-param") {
		t.Fatalf("slow DB.Scan leaked bind parameter: %s", buf.String())
	}
	var slowRec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &slowRec); err != nil {
		t.Fatalf("unmarshal slow query log %q: %v", buf.String(), err)
	}
	if slowRec["level"] != "warn" || slowRec["source"] != "sqlite" || slowRec["msg"] != "slow sql query" {
		t.Fatalf("unexpected slow query log record: %v", slowRec)
	}
	slowSQL, _ := slowRec["sql"].(string)
	if !strings.Contains(slowSQL, `"app_settings"."key"`) || !strings.Contains(slowSQL, `'?'`) {
		t.Fatalf("expected slow DB.Scan log to preserve double-quoted identifiers and scrub param, got: %s", slowSQL)
	}
}
