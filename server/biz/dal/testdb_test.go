package dal_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func listSchemaObjects(t *testing.T, pair *dal.DBPair) []string {
	t.Helper()
	var objs []string
	err := pair.ReaderDB.WithContext(context.Background()).Raw(`
		SELECT type || ':' || name || ':' || COALESCE(sql, '')
		FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%'
		ORDER BY type, name
	`).Scan(&objs).Error
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	return objs
}

func TestOpenMigratedMemoryAndFileDBParityAndIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	refMem, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open reference: %v", err)
	}
	defer func() { _ = refMem.Close() }()
	wantSchema := listSchemaObjects(t, refMem)

	mem1 := dal.OpenMigratedMemoryDB(t)
	mem2 := dal.OpenMigratedMemoryDB(t)
	filePath := filepath.Join(t.TempDir(), "migrated.db")
	fileDB := dal.OpenMigratedFileDB(t, filePath)

	// 1. Schema parity across Open, OpenMigratedMemoryDB, and OpenMigratedFileDB.
	for name, pair := range map[string]*dal.DBPair{
		"memory": mem1,
		"file":   fileDB,
	} {
		gotSchema := listSchemaObjects(t, pair)
		if !slices.Equal(gotSchema, wantSchema) {
			t.Fatalf("%s migrated DB schema differs from dal.Open (got %d objects, want %d)", name, len(gotSchema), len(wantSchema))
		}
		if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
			t.Fatalf("%s VerifyForeignKeys: %v", name, err)
		}

		var fkEnabled int
		if err := pair.WriterDB.WithContext(ctx).Raw("PRAGMA foreign_keys").Scan(&fkEnabled).Error; err != nil || fkEnabled != 1 {
			t.Fatalf("%s WriterDB PRAGMA foreign_keys = (%d, %v), want 1", name, fkEnabled, err)
		}
		var queryOnly int
		if err := pair.ReaderDB.WithContext(ctx).Raw("PRAGMA query_only").Scan(&queryOnly).Error; err != nil || queryOnly != 1 {
			t.Fatalf("%s ReaderDB PRAGMA query_only = (%d, %v), want 1", name, queryOnly, err)
		}
		// ReaderDB must reject writes.
		now := pair.NowISO()
		if wErr := pair.ReaderQuery.AppSetting.WithContext(ctx).Create(&model.AppSetting{
			Key: "ro.blocked", ValueJSON: `"x"`, Revision: 1, UpdatedAt: now,
		}); wErr == nil {
			t.Fatalf("%s ReaderDB unexpectedly permitted write", name)
		}
	}

	// File DB must enable WAL mode just like dal.Open on disk.
	var journalMode string
	if err := fileDB.WriterDB.WithContext(ctx).Raw("PRAGMA journal_mode").Scan(&journalMode).Error; err != nil {
		t.Fatalf("fileDB PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("fileDB journal_mode = %q, want wal", journalMode)
	}

	// 2. Complete write/read isolation across cloned memdb instances.
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	now := mem1.NowISO()
	if err := mem1.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.Bot.WithContext(ctx).Create(&model.Bot{
			ID:        botID,
			Name:      "IsolatedBot",
			NameKey:   "isolatedbot",
			Enabled:   1,
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		})
	}); err != nil {
		t.Fatalf("mem1 WriteTx: %v", err)
	}

	cnt1, err := mem1.ReaderQuery.Bot.WithContext(ctx).Count()
	if err != nil || cnt1 != 1 {
		t.Fatalf("mem1 bot count = (%d, %v), want 1", cnt1, err)
	}
	cnt2, err := mem2.ReaderQuery.Bot.WithContext(ctx).Count()
	if err != nil || cnt2 != 0 {
		t.Fatalf("mem2 bot count = (%d, %v), want 0 (cross-test isolation broken)", cnt2, err)
	}
	cntFile, err := fileDB.ReaderQuery.Bot.WithContext(ctx).Count()
	if err != nil || cntFile != 0 {
		t.Fatalf("fileDB bot count = (%d, %v), want 0", cntFile, err)
	}
}
