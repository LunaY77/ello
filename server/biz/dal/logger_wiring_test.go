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

	// Real SQL error must emit source="sqlite" at ERROR without leaking literal bind arguments.
	const sensitiveBind = "sql-bind-secret-never-appear-in-logs"
	var dummy int
	sqlErr := wiredPair.WriterDB.WithContext(ctx).Raw("SELECT * FROM nonexistent_table_for_test WHERE secret = ?", sensitiveBind).Scan(&dummy).Error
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

	// 3. Explicit Options.GormLogger allows custom deterministic slow-query threshold verification.
	buf.Reset()
	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	customGL := applogger.NewGormLogger(l, applogger.WithGormClock(func() time.Time { return now }))
	customPair, err := dal.Open(ctx, dal.Options{
		Path:       ":memory:",
		GormLogger: customGL,
	})
	if err != nil {
		t.Fatalf("dal.Open (explicit GormLogger): %v", err)
	}
	defer func() { _ = customPair.Close() }()

	customPair.ReaderDB.Logger.Trace(ctx, now.Add(-250*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM bots WHERE id = ?", 1
	}, nil)
	var slowRec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &slowRec); err != nil {
		t.Fatalf("unmarshal slow query log %q: %v", buf.String(), err)
	}
	if slowRec["level"] != "warn" || slowRec["source"] != "sqlite" || slowRec["msg"] != "slow sql query" {
		t.Fatalf("unexpected slow query log record: %v", slowRec)
	}
}
