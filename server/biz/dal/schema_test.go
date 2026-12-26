package dal_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/migrations"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
)

// expectedTables lists all 45 canonical Ello control-plane SQLite tables
// including event_waits added in migration 00011.
var expectedTables = []string{
	"app_settings",
	"automation_runs",
	"automations",
	"bot_folders",
	"bot_messages",
	"bot_projects",
	"bots",
	"browser_profiles",
	"browser_tabs",
	"change_events",
	"code_comments",
	"connector_audit_logs",
	"connector_bot_acl",
	"connector_routes",
	"connector_whitelist",
	"connectors",
	"event_waits",
	"github_object_snapshots",
	"idempotency_keys",
	"inbox_items",
	"item_dependencies",
	"mailbox_deliveries",
	"memory_tidy_runs",
	"once_waits",
	"outbox_items",
	"paired_devices",
	"pairing_sessions",
	"projects",
	"retired_worktree_names",
	"run_queue_items",
	"runs",
	"session_harness_threads",
	"session_nodes",
	"session_rewinds",
	"sessions",
	"swarm_dispatches",
	"swarm_tasks",
	"swarm_telemetry_summaries",
	"verification_receipts",
	"work_item_comments",
	"work_item_links",
	"work_item_shares",
	"work_items",
	"worktree_leases",
	"worktrees",
}

// TestMigrationTablesUpDownRoundTripAndColumnAlignment validates:
// 1. Exactly the 45 canonical tables exist (including event_waits).
// 2. Every GORM entity in model.AllModels() matches SQLite PRAGMA table_info columns 1:1.
// 3. PRAGMA foreign_key_check reports 0 violations.
// 4. goose Down cleanly drops all tables and goose Up cleanly restores the 45 tables.
func TestMigrationTablesUpDownRoundTripAndColumnAlignment(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	gotTables := listUserTables(ctx, t, pair.WriterSQL())
	if len(gotTables) != 45 {
		t.Fatalf("expected exactly 45 tables, got %d: %v", len(gotTables), gotTables)
	}
	if strings.Join(gotTables, ",") != strings.Join(expectedTables, ",") {
		t.Fatalf("table set mismatch:\ngot:  %v\nwant: %v", gotTables, expectedTables)
	}

	// Verify 1:1 column alignment between model.AllModels() and SQLite PRAGMA table_info.
	allModels := model.AllModels()
	if len(allModels) != 45 {
		t.Fatalf("expected 45 models in model.AllModels(), got %d", len(allModels))
	}
	for _, m := range allModels {
		tabler, ok := m.(schema.Tabler)
		if !ok {
			t.Fatalf("model %T does not implement schema.Tabler", m)
		}
		tableName := tabler.TableName()
		sqlCols := listTableColumns(ctx, t, pair.WriterSQL(), tableName)
		modelCols := listModelColumns(m)
		if strings.Join(modelCols, ",") != strings.Join(sqlCols, ",") {
			t.Fatalf("column mismatch for table %q:\nmodel: %v\nsql:   %v", tableName, modelCols, sqlCols)
		}
	}

	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed after initial Up: %v", err)
	}

	// Verify all 45 tables enforce NOT NULL on every primary key column
	// (preventing SQLite's default nullable TEXT PRIMARY KEY footgun) and
	// reject inserting NULL into app_settings.key.
	for _, tbl := range expectedTables {
		assertPrimaryKeysNotNull(ctx, t, pair.WriterSQL(), tbl)
	}
	if _, nullErr := pair.WriterSQL().ExecContext(
		ctx,
		`INSERT INTO app_settings (key, value_json, revision, updated_at) VALUES (NULL, '"bad"', 1, '2026-12-15T00:00:00.000Z')`,
	); nullErr == nil {
		t.Fatal("expected SQLite NOT NULL constraint error when inserting NULL primary key into app_settings, got nil")
	}

	// Verify goose Down drops all tables cleanly.
	if err := dal.MigrateDown(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("MigrateDown failed: %v", err)
	}
	afterDown := listUserTables(ctx, t, pair.WriterSQL())
	if len(afterDown) != 0 {
		t.Fatalf("expected 0 user tables after MigrateDown, got %v", afterDown)
	}

	// Verify goose Up restores all 45 tables cleanly.
	if err := dal.MigrateUp(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("re-MigrateUp failed: %v", err)
	}
	afterReUp := listUserTables(ctx, t, pair.WriterSQL())
	if strings.Join(afterReUp, ",") != strings.Join(expectedTables, ",") {
		t.Fatalf("table set mismatch after Down->Up round-trip: %v", afterReUp)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed after re-Up: %v", err)
	}
}

// TestMigration00007BotMessageQueuedAtRoundTrip validates single-step Up -> Down -> Up
// reversibility of migration 00007 (`bot_messages.queued_at`) while keeping 44 tables
// and preserving existing bot_messages rows.
func TestMigration00007BotMessageQueuedAtRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	hasQueuedAt := func() bool {
		for _, col := range listTableColumns(ctx, t, pair.WriterSQL(), "bot_messages") {
			if col == "queued_at" {
				return true
			}
		}
		return false
	}
	if !hasQueuedAt() {
		t.Fatal("expected bot_messages.queued_at column after initial Up")
	}

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	msgID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	swarmID := constants.MustNewPrefixedID(constants.PrefixSwarm)
	queuedAt := now
	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "M007", NameKey: "m007", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: msgID, SwarmID: &swarmID, FromBotID: botID, ToBotID: botID,
		Kind: "handoff", Status: "pending", QueuedAt: &queuedAt, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot_message with queued_at: %v", err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 6); err != nil {
		t.Fatalf("goose DownTo(6): %v", err)
	}
	if hasQueuedAt() {
		t.Fatal("expected bot_messages.queued_at to be dropped after DownTo(6)")
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 44 {
		t.Fatalf("expected 44 tables at version 6, got %d", got)
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to latest: %v", err)
	}
	if !hasQueuedAt() {
		t.Fatal("expected bot_messages.queued_at to be restored after re-Up")
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 45 {
		t.Fatalf("expected 45 tables after re-Up, got %d", got)
	}
	row, err := pair.ReaderQuery.BotMessage.WithContext(ctx).Where(pair.ReaderQuery.BotMessage.ID.Eq(msgID)).First()
	if err != nil {
		t.Fatalf("read surviving bot_message after 00007 Down->Up: %v", err)
	}
	if row.QueuedAt != nil {
		t.Fatalf("expected restored nullable queued_at to be nil for prior row, got %v", *row.QueuedAt)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00007 round-trip: %v", err)
	}
}

// TestMigration00008ObservabilityRoundTrip validates Up -> Down (7) -> Up (latest)
// reversibility of migration 00008 (`last_run_at`, `delivery_reason`,
// and `output_summary`) while preserving all 45 tables and surviving rows.
func TestMigration00008ObservabilityRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	hasCol := func(table, colName string) bool {
		for _, col := range listTableColumns(ctx, t, pair.WriterSQL(), table) {
			if col == colName {
				return true
			}
		}
		return false
	}
	if !hasCol("automations", "last_run_at") ||
		!hasCol("automation_runs", "delivery_reason") ||
		!hasCol("automation_runs", "output_summary") {
		t.Fatal("expected migration 00008 columns after initial Up")
	}

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	autoID := constants.MustNewPrefixedID(constants.PrefixAutomation)
	arunID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	lastRunAt := now
	delivStatus := "skipped"
	delivReason := "no_target"
	summary := "Patrol finished with 0 alerts."

	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "M008", NameKey: "m008", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.Automation.WithContext(ctx).Create(&model.Automation{
		ID: autoID, Name: "Obs Auto", BotID: botID, TriggerKind: "manual", Prompt: "check",
		Enabled: 1, LastRunAt: &lastRunAt, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed automation: %v", err)
	}
	if err := pair.WriterQuery.AutomationRun.WithContext(ctx).Create(&model.AutomationRun{
		ID: arunID, AutomationID: autoID, TriggerSource: "manual", Status: "completed",
		DeliveryStatus: &delivStatus, DeliveryReason: &delivReason, OutputSummary: &summary,
		StartedAt: now, EndedAt: &lastRunAt,
	}); err != nil {
		t.Fatalf("seed automation_run: %v", err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 7); err != nil {
		t.Fatalf("goose DownTo(7): %v", err)
	}
	if hasCol("workflows", "last_run_at") ||
		hasCol("workflow_runs", "delivery_reason") ||
		hasCol("workflow_runs", "output_summary") {
		t.Fatal("expected migration 00008 columns dropped after DownTo(7)")
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 44 {
		t.Fatalf("expected 44 tables at version 7, got %d", got)
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to latest: %v", err)
	}
	if !hasCol("automations", "last_run_at") ||
		!hasCol("automation_runs", "delivery_reason") ||
		!hasCol("automation_runs", "output_summary") {
		t.Fatal("expected migration 00008 columns restored after re-Up")
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 45 {
		t.Fatalf("expected 45 tables after re-Up, got %d", got)
	}
	autoRow, err := pair.ReaderQuery.Automation.WithContext(ctx).Where(pair.ReaderQuery.Automation.ID.Eq(autoID)).First()
	if err != nil {
		t.Fatalf("read surviving automation after 00008 Down->Up: %v", err)
	}
	if autoRow.LastRunAt != nil {
		t.Fatalf("expected restored nullable automations.last_run_at to be nil, got %q", *autoRow.LastRunAt)
	}
	arunRow, err := pair.ReaderQuery.AutomationRun.WithContext(ctx).Where(pair.ReaderQuery.AutomationRun.ID.Eq(arunID)).First()
	if err != nil {
		t.Fatalf("read surviving automation_run after 00008 Down->Up: %v", err)
	}
	if arunRow.DeliveryReason != nil || arunRow.OutputSummary != nil {
		t.Fatalf("expected restored nullable automation_runs columns to be nil, got reason=%v summary=%v", arunRow.DeliveryReason, arunRow.OutputSummary)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00008 round-trip: %v", err)
	}
}

// TestMigration00009DesktopContractsRoundTripAndBackfill validates migration
// 00009 Up/Down/Up reversibility, schema/index additions, one-time SQL backfill
// of sessions.origin_bot_id (from parent_session_id and forked_from_session_id)
// and sessions.origin_automation_id (after 00014), and leaving pre-existing
// work_items source columns NULL.
func TestMigration00009DesktopContractsRoundTripAndBackfill(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	hasCol := func(table, colName string) bool {
		for _, col := range listTableColumns(ctx, t, pair.WriterSQL(), table) {
			if col == colName {
				return true
			}
		}
		return false
	}
	hasIndex := func(indexName string) bool {
		var name string
		err := pair.WriterSQL().QueryRowContext(
			ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`,
			indexName,
		).Scan(&name)
		return err == nil && name == indexName
	}

	// Verify 00009+00014 columns & indexes exist after initial Up.
	for _, tc := range [][2]string{
		{"work_items", "source_session_id"},
		{"work_items", "source_node_id"},
		{"work_item_comments", "source_session_id"},
		{"work_item_comments", "source_node_id"},
		{"work_item_comments", "source_run_id"},
		{"sessions", "last_message_preview"},
		{"sessions", "origin_bot_id"},
		{"sessions", "origin_automation_id"},
	} {
		if !hasCol(tc[0], tc[1]) {
			t.Fatalf("expected column %s.%s after initial Up", tc[0], tc[1])
		}
	}
	for _, idx := range []string{"idx_sessions_bot_origin", "idx_automation_runs_session_id"} {
		if !hasIndex(idx) {
			t.Fatalf("expected index %s after initial Up", idx)
		}
	}

	// Roll back to version 8, seed pre-00009 rows, then migrate Up to latest to test
	// the one-time SQL backfill against real pre-00009 schema rows.
	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 8); err != nil {
		t.Fatalf("goose DownTo(8): %v", err)
	}
	for _, tc := range [][2]string{
		{"work_items", "source_session_id"},
		{"work_item_comments", "source_run_id"},
		{"sessions", "last_message_preview"},
		{"sessions", "origin_bot_id"},
		{"sessions", "origin_workflow_id"},
	} {
		if hasCol(tc[0], tc[1]) {
			t.Fatalf("expected column %s.%s dropped after DownTo(8)", tc[0], tc[1])
		}
	}

	now := pair.NowISO()
	botLead := constants.MustNewPrefixedID(constants.PrefixBot)
	botWorker := constants.MustNewPrefixedID(constants.PrefixBot)
	sessLead := constants.MustNewPrefixedID(constants.PrefixSession)
	sessDelegated := constants.MustNewPrefixedID(constants.PrefixSession)
	sessForked := constants.MustNewPrefixedID(constants.PrefixSession)
	sessAuto := constants.MustNewPrefixedID(constants.PrefixSession)
	autoID := constants.MustNewPrefixedID(constants.PrefixAutomation)
	arunID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	wiPre00009 := constants.MustNewPrefixedID(constants.PrefixWorkItem)

	execSQL := func(q string, args ...any) {
		t.Helper()
		if _, e := pair.WriterSQL().ExecContext(ctx, q, args...); e != nil {
			t.Fatalf("exec %q: %v", q, e)
		}
	}
	execSQL(`INSERT INTO bots (id, name, name_key, enabled, revision, created_at, updated_at) VALUES (?, 'Lead', 'lead', 1, 1, ?, ?)`, botLead, now, now)
	execSQL(`INSERT INTO bots (id, name, name_key, enabled, revision, created_at, updated_at) VALUES (?, 'Worker', 'worker', 1, 1, ?, ?)`, botWorker, now, now)
	execSQL(`INSERT INTO sessions (id, session_kind, bot_id, harness_id, title, revision, created_at, updated_at) VALUES (?, 'home', ?, 'native', 'Lead Home', 1, ?, ?)`, sessLead, botLead, now, now)
	execSQL(`INSERT INTO sessions (id, session_kind, bot_id, harness_id, parent_session_id, title, revision, created_at, updated_at) VALUES (?, 'delegation', ?, 'native', ?, 'Delegated Task', 1, ?, ?)`, sessDelegated, botWorker, sessLead, now, now)
	execSQL(`INSERT INTO sessions (id, session_kind, bot_id, harness_id, forked_from_session_id, title, revision, created_at, updated_at) VALUES (?, 'project', ?, 'native', ?, 'Forked Task', 1, ?, ?)`, sessForked, botWorker, sessLead, now, now)
	execSQL(`INSERT INTO sessions (id, session_kind, bot_id, harness_id, title, revision, created_at, updated_at) VALUES (?, 'workflow', ?, 'native', 'Auto Exec', 1, ?, ?)`, sessAuto, botWorker, now, now)
	execSQL(`INSERT INTO workflows (id, name, bot_id, trigger_kind, prompt, enabled, revision, created_at, updated_at) VALUES (?, 'Nightly', ?, 'manual', 'check', 1, 1, ?, ?)`, autoID, botWorker, now, now)
	execSQL(`INSERT INTO workflow_runs (id, workflow_id, trigger_source, session_id, status, started_at) VALUES (?, ?, 'manual', ?, 'completed', ?)`, arunID, autoID, sessAuto, now)
	execSQL(`INSERT INTO work_items (id, owner_bot_id, session_id, title, status, priority, revision, created_at, updated_at) VALUES (?, ?, ?, 'Pre-00009 Item', 'in_progress', 'p2', 1, ?, ?)`, wiPre00009, botLead, sessLead, now, now)

	// Re-apply migrations and verify SQL backfill + NULL preservation.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to latest: %v", err)
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 45 {
		t.Fatalf("expected 45 tables after Up, got %d", got)
	}

	sDel, err := pair.ReaderQuery.Session.WithContext(ctx).Where(pair.ReaderQuery.Session.ID.Eq(sessDelegated)).First()
	if err != nil || sDel.OriginBotID == nil || *sDel.OriginBotID != botLead {
		t.Fatalf("expected delegated session origin_bot_id=%q, got %+v err=%v", botLead, sDel, err)
	}
	sFork, err := pair.ReaderQuery.Session.WithContext(ctx).Where(pair.ReaderQuery.Session.ID.Eq(sessForked)).First()
	if err != nil || sFork.OriginBotID == nil || *sFork.OriginBotID != botLead {
		t.Fatalf("expected forked session origin_bot_id=%q, got %+v err=%v", botLead, sFork, err)
	}
	sAuto, err := pair.ReaderQuery.Session.WithContext(ctx).Where(pair.ReaderQuery.Session.ID.Eq(sessAuto)).First()
	if err != nil || sAuto.OriginAutomationID == nil || *sAuto.OriginAutomationID != autoID || sAuto.SessionKind != "automation" {
		t.Fatalf("expected automation session origin_automation_id=%q kind=automation, got %+v err=%v", autoID, sAuto, err)
	}
	wiRow, err := pair.ReaderQuery.WorkItem.WithContext(ctx).Where(pair.ReaderQuery.WorkItem.ID.Eq(wiPre00009)).First()
	if err != nil || wiRow.SourceSessionID != nil || wiRow.SourceNodeID != nil {
		t.Fatalf("expected pre-00009 work_item source columns to remain nil, got %+v err=%v", wiRow, err)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00009 round-trip: %v", err)
	}
}

// TestMigration00011MultiBotCollabAndEventWaitsRoundTrip validates migration
// 00011 Up -> DownTo(9) -> Up(11) reversibility, nullable bot_messages.swarm_id,
// and event_waits table/index creation.
func TestMigration00011MultiBotCollabAndEventWaitsRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	msgNullSwarm := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	ewID := constants.MustNewPrefixedID(constants.PrefixEventWait)

	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "M011", NameKey: "m011", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	// Verify bot_messages accepts NULL swarm_id cleanly.
	if err := pair.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: msgNullSwarm, SwarmID: nil, FromSessionID: &sessID, FromBotID: botID,
		ToSessionID: &sessID, ToBotID: botID, Kind: "question", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot_message with NULL swarm_id: %v", err)
	}
	deadline := "2099-01-01T00:00:00.000Z"
	if err := pair.WriterQuery.EventWait.WithContext(ctx).Create(&model.EventWait{
		ID: ewID, TargetBotID: botID, TargetSessionID: sessID,
		WaitKind: "delegate_settled", MatchRefID: "sdsp_test",
		DeadlineAt: &deadline, PromptNote: "wake me", State: "active", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed event_wait: %v", err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 9); err != nil {
		t.Fatalf("goose DownTo(9): %v", err)
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 44 {
		t.Fatalf("expected 44 tables after DownTo(9), got %d", got)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to 11: %v", err)
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 45 {
		t.Fatalf("expected 45 tables after re-Up to 11, got %d", got)
	}
	gotMsg, err := pair.ReaderQuery.BotMessage.WithContext(ctx).Where(pair.ReaderQuery.BotMessage.ID.Eq(msgNullSwarm)).First()
	if err != nil {
		t.Fatalf("read surviving bot_message after 00011 round-trip: %v", err)
	}
	if gotMsg.SwarmID != nil {
		t.Fatalf("expected NULL swarm_id preserved across 00011 Down->Up, got %q", *gotMsg.SwarmID)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00011 round-trip: %v", err)
	}
}

// TestAll44TablesCRUDAndConstraints inserts valid rows into all 44 tables via
// generated gorm/gen DAOs, checks PRAGMA foreign_key_check == 0, and verifies
// critical CHECK, UNIQUE, partial unique index, and FK ON DELETE constraints.
func TestAll44TablesCRUDAndConstraints(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	now := pair.NowISO()
	q := pair.WriterQuery
	rq := pair.ReaderQuery

	folderID := constants.MustNewPrefixedID(constants.PrefixBotFolder)
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	bot2ID := constants.MustNewPrefixedID(constants.PrefixBot)
	projID := constants.MustNewPrefixedID(constants.PrefixProject)
	wtID := constants.MustNewPrefixedID(constants.PrefixWorktree)
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	nodeID := constants.MustNewPrefixedID(constants.PrefixSessionNode)
	rewindID := constants.MustNewPrefixedID(constants.PrefixSessionRewind)
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	rqID := constants.MustNewPrefixedID(constants.PrefixRunQueue)
	tidyID := constants.MustNewPrefixedID(constants.PrefixMemoryTidyRun)
	cmtID := constants.MustNewPrefixedID(constants.PrefixCodeComment)
	inbID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	swarmID := constants.MustNewPrefixedID(constants.PrefixSwarm)
	taskID := constants.MustNewPrefixedID(constants.PrefixSwarmTask)
	dispID := constants.MustNewPrefixedID(constants.PrefixSwarmDispatch)
	receiptID := constants.MustNewPrefixedID(constants.PrefixVerificationReceipt)
	msgID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	item1ID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	item2ID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	itemCmtID := constants.MustNewPrefixedID(constants.PrefixWorkItemComment)
	itemLnkID := constants.MustNewPrefixedID(constants.PrefixWorkItemLink)
	connID := constants.MustNewPrefixedID(constants.PrefixConnector)
	obxID := constants.MustNewPrefixedID(constants.PrefixOutboxItem)
	autoID := constants.MustNewPrefixedID(constants.PrefixAutomation)
	arunID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	waitID := constants.MustNewPrefixedID(constants.PrefixOnceWait)
	profID := constants.MustNewPrefixedID(constants.PrefixBrowserProfile)
	tabID := constants.MustNewPrefixedID(constants.PrefixBrowserTab)
	ghID := constants.MustNewPrefixedID(constants.PrefixGitHubSnapshot)
	devID := constants.MustNewPrefixedID(constants.PrefixDevice)
	pairID := constants.MustNewPrefixedID(constants.PrefixPairingSession)

	must := func(table string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("insert into %s failed: %v", table, err)
		}
	}

	// 1. bot_folders & bots
	must("bot_folders", q.BotFolder.WithContext(ctx).Create(&model.BotFolder{
		ID: folderID, Name: "Core Team", Position: 0, CreatedAt: now, UpdatedAt: now,
	}))
	must("bots", q.Bot.WithContext(ctx).Create(
		&model.Bot{ID: botID, Name: "Developer", NameKey: "developer", Enabled: 1, FolderID: &folderID, CreatedAt: now, UpdatedAt: now},
		&model.Bot{ID: bot2ID, Name: "Reviewer", NameKey: "reviewer", Enabled: 1, CreatedAt: now, UpdatedAt: now},
	))

	// 2. projects, bot_projects, worktrees, retired_worktree_names
	must("projects", q.Project.WithContext(ctx).Create(&model.Project{
		ID: projID, Name: "ello", RootPath: "/repos/ello", DefaultBotID: &botID, CreatedAt: now, UpdatedAt: now,
	}))
	must("bot_projects", q.BotProject.WithContext(ctx).Create(&model.BotProject{
		BotID: botID, ProjectID: projID, CreatedAt: now,
	}))
	must("worktrees", q.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: wtID, ProjectID: projID, Path: "/repos/ello-wt1", Branch: "feat/dal", OwnerBotID: &botID, CreatedAt: now, UpdatedAt: now,
	}))
	must("retired_worktree_names", q.RetiredWorktreeName.WithContext(ctx).Create(&model.RetiredWorktreeName{
		ProjectID: projID, DirBasename: "old-wt", RetiredAt: now,
	}))

	// 3. sessions, session_nodes, session_rewinds, session_harness_threads, runs, run_queue_items, memory_tidy_runs, code_comments
	must("sessions", q.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, ProjectID: &projID, WorktreeID: &wtID,
		HarnessID: "native", CreatedAt: now, UpdatedAt: now,
	}))
	must("session_nodes", q.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID: nodeID, SessionID: sessID, Seq: 0, Kind: "session.created",
		ByteOffset: 0, ByteLength: 64, IsOnActiveBranch: 1, CreatedAt: now,
	}))
	must("session_rewinds", q.SessionRewind.WithContext(ctx).Create(&model.SessionRewind{
		RewindID: rewindID, SessionID: sessID, PrevHeadNodeID: nodeID, DiscardedCount: 0, CreatedAt: now,
	}))
	must("session_harness_threads", q.SessionHarnessThread.WithContext(ctx).Create(&model.SessionHarnessThread{
		SessionID: sessID, HarnessID: "native", NativeRef: "thr_1", UpdatedAt: now,
	}))
	must("runs", q.Run.WithContext(ctx).Create(&model.Run{
		ID: runID, SessionID: sessID, BotID: botID, HarnessID: "native",
		Status: "running", TriggerKind: "user", Priority: 100, CreatedAt: now,
	}))
	must("run_queue_items", q.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
		ID: rqID, SessionID: sessID, InputID: "inp_1", PayloadJSON: `{"text":"hi"}`,
		Position: 0, Priority: 100, CreatedAt: now, UpdatedAt: now,
	}))
	must("memory_tidy_runs", q.MemoryTidyRun.WithContext(ctx).Create(&model.MemoryTidyRun{
		ID: tidyID, BotID: botID, SessionID: &sessID, Status: "completed",
		SnapshotDir: "/tmp/snap", CreatedAt: now,
	}))
	must("code_comments", q.CodeComment.WithContext(ctx).Create(&model.CodeComment{
		ID: cmtID, SessionID: sessID, ProjectID: projID, WorktreeID: wtID,
		FilePath: "server/biz/dal/init.go", StartLine: 1, EndLine: 5, Body: "LGTM",
		CreatedAt: now, UpdatedAt: now,
	}))

	// 4. inbox_items (cmd, soul_edit, bot_offer, and unified states)
	must("inbox_items", q.InboxItem.WithContext(ctx).Create(
		&model.InboxItem{
			ID: inbID, Kind: "cmd", BotID: botID, SessionID: &sessID, RunID: &runID,
			Title: "Approve command", PayloadJSON: `{"cmd":"go test"}`, CreatedAt: now,
		},
		&model.InboxItem{
			ID: constants.MustNewPrefixedID(constants.PrefixInboxItem), Kind: "soul_edit", State: "cancelled", BotID: botID, SessionID: &sessID, RunID: &runID,
			Title: "Approve SOUL.md edit", PayloadJSON: `{"bot_id":"` + botID + `"}`, CreatedAt: now,
		},
		&model.InboxItem{
			ID: constants.MustNewPrefixedID("offer_"), Kind: "bot_offer", State: "approved", BotID: botID, SessionID: &sessID, RunID: &runID,
			Title: "Create Bot QA", PayloadJSON: `{"offer_id":"offer_1"}`, CreatedAt: now,
		},
		&model.InboxItem{
			ID: constants.MustNewPrefixedID(constants.PrefixInboxItem), Kind: "choice", State: "superseded", BotID: botID, SessionID: &sessID, RunID: &runID,
			Title: "Superseded ask", PayloadJSON: `{"question":"which?"}`, CreatedAt: now,
		},
	))

	// 5. swarm & work_items & worktree_leases
	must("swarm_tasks", q.SwarmTask.WithContext(ctx).Create(&model.SwarmTask{
		ID: taskID, SwarmID: swarmID, CoordinatorSessionID: sessID, Title: "Build DAL",
		AssignedBotID: &botID, AssignedSessionID: &sessID, WorktreeID: &wtID, OriginBotID: &botID,
		CreatedAt: now, UpdatedAt: now,
	}))
	must("work_items", q.WorkItem.WithContext(ctx).Create(
		&model.WorkItem{
			ID: item1ID, OwnerBotID: botID, OriginBotID: &bot2ID, ProjectID: &projID,
			WorktreeID: &wtID, SessionID: &sessID, SwarmTaskID: &taskID, Title: "DAL Schema Check",
			CreatedAt: now, UpdatedAt: now,
		},
		&model.WorkItem{
			ID: item2ID, ParentItemID: &item1ID, Depth: 2, OwnerBotID: botID,
			Title: "Subtask Journal", CreatedAt: now, UpdatedAt: now,
		},
	))
	must("work_item_comments", q.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID: itemCmtID, ItemID: item1ID, AuthorKind: "bot", AuthorBotID: &botID, Body: "Started", CreatedAt: now,
	}))
	must("work_item_links", q.WorkItemLink.WithContext(ctx).Create(&model.WorkItemLink{
		ID: itemLnkID, ItemID: item1ID, LinkKind: "inbox_item", TargetRef: inbID, InboxItemID: &inbID, CreatedAt: now,
	}))
	must("item_dependencies", q.ItemDependency.WithContext(ctx).Create(&model.ItemDependency{
		ItemID: item2ID, DependsOnItemID: item1ID, CreatedAt: now,
	}))
	must("work_item_shares", q.WorkItemShare.WithContext(ctx).Create(&model.WorkItemShare{
		ItemID: item1ID, BotID: bot2ID, AccessLevel: "read", GrantedByBotID: &botID, CreatedAt: now,
	}))
	must("swarm_dispatches", q.SwarmDispatch.WithContext(ctx).Create(&model.SwarmDispatch{
		ID: dispID, TaskID: taskID, RunID: &runID, SessionID: sessID, BotID: botID, Attempt: 1, StartedAt: now,
	}))
	must("worktree_leases", q.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID: wtID, HolderKey: "holder-1", HolderDispatchID: &dispID, HolderSessionID: &sessID,
		Mode: "exclusive", AcquiredAt: now,
	}))
	must("verification_receipts", q.VerificationReceipt.WithContext(ctx).Create(&model.VerificationReceipt{
		ID: receiptID, TaskID: taskID, DispatchID: dispID, HeadSHA: "abc123",
		Command: "go test ./...", ExitCode: 0, ReviewerBotID: &bot2ID, VerifiedAt: now,
	}))
	must("swarm_telemetry_summaries", q.SwarmTelemetrySummary.WithContext(ctx).Create(&model.SwarmTelemetrySummary{
		SwarmID: swarmID, ServerVersion: "0.1.0", ServerGitSHA: "abc123",
		ConfigHash: "cfg1", PlanHash: "plan1", UpdatedAt: now,
	}))
	must("bot_messages", q.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: msgID, SwarmID: &swarmID, FromSessionID: &sessID, FromBotID: botID,
		ToSessionID: &sessID, ToBotID: bot2ID, Kind: "handoff", DispatchID: &dispID, CreatedAt: now,
	}))
	must("mailbox_deliveries", q.MailboxDelivery.WithContext(ctx).Create(&model.MailboxDelivery{
		SessionID: sessID, MessageID: msgID, OperationID: "op-1", DeliveredAt: now,
	}))
	ewDeadline := "2099-01-01T00:00:00.000Z"
	must("event_waits", q.EventWait.WithContext(ctx).Create(&model.EventWait{
		ID: constants.MustNewPrefixedID(constants.PrefixEventWait), TargetBotID: botID, TargetSessionID: sessID,
		WorkItemID: &item1ID, WaitKind: "delegate_settled", MatchRefID: dispID,
		DeadlineAt: &ewDeadline, PromptNote: "notify on settlement", State: "active", CreatedAt: now,
	}))

	// 6. connectors & outbox_items
	must("connectors", q.Connector.WithContext(ctx).Create(&model.Connector{
		ID: connID, Kind: "slack", Name: "Workspace", Enabled: 1, DefaultBotID: &botID, CreatedAt: now, UpdatedAt: now,
	}))
	must("connector_whitelist", q.ConnectorWhitelist.WithContext(ctx).Create(&model.ConnectorWhitelist{
		ConnectorID: connID, PeerID: "U123", CreatedAt: now,
	}))
	must("connector_bot_acl", q.ConnectorBotACL.WithContext(ctx).Create(&model.ConnectorBotACL{
		ConnectorID: connID, BotID: botID,
	}))
	must("connector_routes", q.ConnectorRoute.WithContext(ctx).Create(&model.ConnectorRoute{
		ConnectorID: connID, PeerID: "U123", BotID: botID, ActiveSessionID: sessID, UpdatedAt: now,
	}))
	must("outbox_items", q.OutboxItem.WithContext(ctx).Create(&model.OutboxItem{
		ID: obxID, ConnectorID: connID, PeerID: "U123", SessionID: &sessID, RunID: &runID,
		Kind: "reply", IdemKey: "obx-idem-1", PayloadJSON: `{"text":"ok"}`, CreatedAt: now, UpdatedAt: now,
	}))
	auditTarget := "LunaY77/ello#354"
	must("connector_audit_logs", q.ConnectorAuditLog.WithContext(ctx).Create(&model.ConnectorAuditLog{
		ID: constants.MustNewPrefixedID("caud_"), ConnectorID: &connID, ConnectorKind: "github",
		BotID: botID, BotName: "Developer", SessionID: &sessID, RunID: &runID,
		Operation: "pr.view", TargetRef: &auditTarget, Outcome: "allowed", Detail: "ok", CreatedAt: now,
	}))

	// 7. automations, automation_runs, once_waits
	must("automations", q.Automation.WithContext(ctx).Create(&model.Automation{
		ID: autoID, Name: "Nightly", BotID: botID, ProjectID: &projID, WorktreeID: &wtID,
		TriggerKind: "manual", Prompt: "run patrol", TargetConnectorID: &connID, Enabled: 1,
		WorkItemID: &item1ID, CreatedAt: now, UpdatedAt: now,
	}))
	must("automation_runs", q.AutomationRun.WithContext(ctx).Create(&model.AutomationRun{
		ID: arunID, AutomationID: autoID, SessionID: &sessID, RunID: &runID,
		TriggerSource: "manual", Status: "completed", StartedAt: now,
	}))
	must("once_waits", q.OnceWait.WithContext(ctx).Create(&model.OnceWait{
		ID: waitID, OwnerBotID: botID, OwnerSessionID: &sessID, WorkItemID: &item1ID,
		EventType: "github.pr_merged", DeadlineAt: "2099-01-01T00:00:00.000Z", CreatedAt: now,
	}))

	// 8. browser_profiles, browser_tabs
	must("browser_profiles", q.BrowserProfile.WithContext(ctx).Create(&model.BrowserProfile{
		ID: profID, Name: "Global", ScopeKind: "global", PartitionKey: "persist:global", CreatedAt: now,
	}))
	must("browser_tabs", q.BrowserTab.WithContext(ctx).Create(&model.BrowserTab{
		ID: tabID, SessionID: &sessID, ProjectID: &projID, ProfileID: profID,
		LastActiveAt: now, CreatedAt: now,
	}))

	// 9. github_object_snapshots
	must("github_object_snapshots", q.GitHubObjectSnapshot.WithContext(ctx).Create(&model.GitHubObjectSnapshot{
		ID: ghID, Owner: "LunaY77", Repo: "ello", Kind: "pr", Number: 171, SyncedAt: now, UpdatedAt: now,
	}))

	// 10. paired_devices & pairing_sessions
	must("paired_devices", q.PairedDevice.WithContext(ctx).Create(&model.PairedDevice{
		ID: devID, Name: "MacBook", Role: "ui_client", TokenHash: "hash1", TokenPrefix: "dev_01",
		Platform: "macos", CreatedAt: now,
	}))
	must("pairing_sessions", q.PairingSession.WithContext(ctx).Create(&model.PairingSession{
		ID: pairID, CodeHash: "codehash1", Role: "ui_client", ExpiresAt: "2099-01-01T00:00:00.000Z",
		ConsumedByDeviceID: &devID, CreatedAt: now,
	}))

	// 11. change_events, idempotency_keys, app_settings
	must("change_events", q.ChangeEvent.WithContext(ctx).Create(&model.ChangeEvent{
		Entity: "bot", Action: dal.ChangeActionCreated, EntityID: botID, CreatedAt: now,
	}))
	must("idempotency_keys", q.IdempotencyKey.WithContext(ctx).Create(&model.IdempotencyKey{
		IdemKey: "idem-1", Method: "POST", Route: "/v1/bots", RequestHash: "reqhash",
		StatusCode: 201, ResponseJSON: `{}`, CreatedAt: now, ExpiresAt: "2099-01-01T00:00:00.000Z",
	}))
	must("app_settings", q.AppSetting.WithContext(ctx).Create(&model.AppSetting{
		Key: "theme", ValueJSON: `"dark"`, Revision: 1, UpdatedAt: now,
	}))

	// Verify every single one of the 45 tables has >= 1 row via ReaderDB and 0 FK violations.
	for _, tbl := range expectedTables {
		var count int64
		if err := pair.ReaderDB.WithContext(ctx).Raw(fmt.Sprintf("SELECT COUNT(*) FROM %s", tbl)).Scan(&count).Error; err != nil {
			t.Fatalf("count rows in %s: %v", tbl, err)
		}
		if count < 1 {
			t.Fatalf("expected >= 1 row in table %s, got %d", tbl, count)
		}
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed with populated 45 tables: %v", err)
	}

	// Verify partial unique index uq_sessions_bot_home blocks a second unarchived home session for botID.
	err = q.Session.WithContext(ctx).Create(&model.Session{
		ID: constants.MustNewPrefixedID(constants.PrefixSession), SessionKind: "home", BotID: botID,
		HarnessID: "native", CreatedAt: now, UpdatedAt: now,
	})
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_sessions_bot_home, got: %v", err)
	}

	// Verify partial unique index uq_runs_one_active_per_session blocks a second active run on sessID.
	err = q.Run.WithContext(ctx).Create(&model.Run{
		ID: constants.MustNewPrefixedID(constants.PrefixRun), SessionID: sessID, BotID: botID,
		HarnessID: "native", Status: "waiting_for_user", TriggerKind: "user", Priority: 100, CreatedAt: now,
	})
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_runs_one_active_per_session, got: %v", err)
	}

	// Verify partial unique index idx_worktree_leases_exclusive blocks a second exclusive lease on wtID,
	// while allowing multiple shared_readonly leases.
	err = q.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID: wtID, HolderKey: "holder-2", Mode: "exclusive", AcquiredAt: now,
	})
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from idx_worktree_leases_exclusive, got: %v", err)
	}
	must("worktree_leases shared_readonly #1", q.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID: wtID, HolderKey: "reader-1", Mode: "shared_readonly", AcquiredAt: now,
	}))
	must("worktree_leases shared_readonly #2", q.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID: wtID, HolderKey: "reader-2", Mode: "shared_readonly", AcquiredAt: now,
	}))

	// Verify CHECK constraints fail cleanly on invalid inputs.
	checkViolations := []struct {
		name string
		fn   func() error
	}{
		{
			name: "bot_folders blank name",
			fn: func() error {
				return q.BotFolder.WithContext(ctx).Create(&model.BotFolder{
					ID: constants.MustNewPrefixedID(constants.PrefixBotFolder), Name: "   ", CreatedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "item_dependencies self-loop",
			fn: func() error {
				return q.ItemDependency.WithContext(ctx).Create(&model.ItemDependency{
					ItemID: item1ID, DependsOnItemID: item1ID, CreatedAt: now,
				})
			},
		},
		{
			name: "work_item_shares invalid access_level",
			fn: func() error {
				return q.WorkItemShare.WithContext(ctx).Create(&model.WorkItemShare{
					ItemID: item2ID, BotID: bot2ID, AccessLevel: "admin", GrantedByBotID: &botID, CreatedAt: now,
				})
			},
		},
		{
			name: "work_items depth out of range",
			fn: func() error {
				return q.WorkItem.WithContext(ctx).Create(&model.WorkItem{
					ID: constants.MustNewPrefixedID(constants.PrefixWorkItem), Depth: 4, OwnerBotID: botID,
					Title: "Too deep", CreatedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "change_events invalid action",
			fn: func() error {
				return q.ChangeEvent.WithContext(ctx).Create(&model.ChangeEvent{
					Entity: "bot", Action: "exploded", EntityID: botID, CreatedAt: now,
				})
			},
		},
		{
			name: "paired_devices invalid platform",
			fn: func() error {
				return q.PairedDevice.WithContext(ctx).Create(&model.PairedDevice{
					ID: constants.MustNewPrefixedID(constants.PrefixDevice), Name: "Bad", Role: "ui_client",
					TokenHash: "h", TokenPrefix: "p", Platform: "solaris", CreatedAt: now,
				})
			},
		},
		{
			name: "github_object_snapshots number < 1",
			fn: func() error {
				return q.GitHubObjectSnapshot.WithContext(ctx).Create(&model.GitHubObjectSnapshot{
					ID: constants.MustNewPrefixedID(constants.PrefixGitHubSnapshot), Owner: "o", Repo: "r",
					Number: 0, SyncedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "connector_audit_logs invalid outcome",
			fn: func() error {
				return q.ConnectorAuditLog.WithContext(ctx).Create(&model.ConnectorAuditLog{
					ID: constants.MustNewPrefixedID("caud_"), ConnectorKind: "github",
					BotID: botID, BotName: "Developer", Operation: "status", Outcome: "unknown", CreatedAt: now,
				})
			},
		},
	}
	for _, tc := range checkViolations {
		if err := tc.fn(); err == nil {
			t.Fatalf("expected CHECK constraint failure for %s, got nil", tc.name)
		}
	}

	// Verify ON DELETE SET NULL: deleting bot_folders clears bots.folder_id without deleting bot.
	if _, err := q.BotFolder.WithContext(ctx).Where(q.BotFolder.ID.Eq(folderID)).Delete(); err != nil {
		t.Fatalf("delete bot_folder failed: %v", err)
	}
	botAfter, err := rq.Bot.WithContext(ctx).Where(rq.Bot.ID.Eq(botID)).First()
	if err != nil {
		t.Fatalf("bot unexpectedly deleted when folder removed: %v", err)
	}
	if botAfter.FolderID != nil {
		t.Fatalf("expected bots.folder_id == nil after folder delete, got %q", *botAfter.FolderID)
	}
}

func listUserTables(ctx context.Context, t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(
		ctx,
		`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version' ORDER BY name ASC`,
	)
	if err != nil {
		t.Fatalf("query sqlite_master tables: %v", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master tables: %v", err)
	}
	return tables
}

func listTableColumns(ctx context.Context, t *testing.T, db *sql.DB, tableName string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", tableName))
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", tableName, err)
	}
	defer func() {
		_ = rows.Close()
	}()
	var cols []string
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			t.Fatalf("scan table_info(%s): %v", tableName, err)
		}
		cols = append(cols, name)
	}
	sort.Strings(cols)
	return cols
}

func assertPrimaryKeysNotNull(ctx context.Context, t *testing.T, db *sql.DB, tableName string) {
	t.Helper()
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", tableName))
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", tableName, err)
	}
	defer func() {
		_ = rows.Close()
	}()
	pkCount := 0
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			t.Fatalf("scan table_info(%s): %v", tableName, err)
		}
		if pk > 0 {
			pkCount++
			if notNull != 1 {
				t.Fatalf("table %s primary key column %q has notnull=%d, want 1", tableName, name, notNull)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info(%s): %v", tableName, err)
	}
	if pkCount == 0 {
		t.Fatalf("table %s has no primary key column", tableName)
	}
}

func listModelColumns(m any) []string {
	rt := reflect.TypeOf(m)
	if rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	cols := make([]string, 0, rt.NumField())
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("gorm")
		for _, part := range strings.Split(tag, ";") {
			if strings.HasPrefix(part, "column:") {
				cols = append(cols, strings.TrimPrefix(part, "column:"))
				break
			}
		}
	}
	sort.Strings(cols)
	return cols
}

// Verify that generated query.Query exposes all 45 table accessors via compilation.
var _ = func(q *query.Query) {
	_ = q.AppSetting
	_ = q.AutomationRun
	_ = q.Automation
	_ = q.BotFolder
	_ = q.BotMessage
	_ = q.BotProject
	_ = q.Bot
	_ = q.BrowserProfile
	_ = q.BrowserTab
	_ = q.ChangeEvent
	_ = q.CodeComment
	_ = q.ConnectorAuditLog
	_ = q.ConnectorBotACL
	_ = q.ConnectorRoute
	_ = q.ConnectorWhitelist
	_ = q.Connector
	_ = q.EventWait
	_ = q.GitHubObjectSnapshot
	_ = q.IdempotencyKey
	_ = q.InboxItem
	_ = q.ItemDependency
	_ = q.MailboxDelivery
	_ = q.MemoryTidyRun
	_ = q.OnceWait
	_ = q.OutboxItem
	_ = q.PairedDevice
	_ = q.PairingSession
	_ = q.Project
	_ = q.RetiredWorktreeName
	_ = q.RunQueueItem
	_ = q.Run
	_ = q.SessionHarnessThread
	_ = q.SessionNode
	_ = q.SessionRewind
	_ = q.Session
	_ = q.SwarmDispatch
	_ = q.SwarmTask
	_ = q.SwarmTelemetrySummary
	_ = q.VerificationReceipt
	_ = q.WorkItemComment
	_ = q.WorkItemLink
	_ = q.WorkItem
	_ = q.WorktreeLease
	_ = q.Worktree
}

// TestMigration00010UnifiedAtomicApprovalsRoundTrip validates migration 00010
// Up -> DownTo(9) -> Up reversibility, inbox_items bot_offer kind and unified
// terminal states (approved, cancelled, superseded), and idx_inbox_session_kind_state.
func TestMigration00010UnifiedAtomicApprovalsRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	hasIndex := func(indexName string) bool {
		var name string
		qErr := pair.WriterSQL().QueryRowContext(
			ctx,
			`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`,
			indexName,
		).Scan(&name)
		return qErr == nil && name == indexName
	}
	if !hasIndex("idx_inbox_session_kind_state") {
		t.Fatal("expected idx_inbox_session_kind_state after initial Up")
	}

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	offerID := constants.MustNewPrefixedID("offer_")
	choiceID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "M010", NameKey: "m010", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := pair.WriterQuery.InboxItem.WithContext(ctx).Create(
		&model.InboxItem{
			ID: offerID, Kind: "bot_offer", State: "approved", BotID: botID, SessionID: &sessID,
			Title: "Offer Bot", PayloadJSON: `{"offer_id":"` + offerID + `"}`, CreatedAt: now,
		},
		&model.InboxItem{
			ID: choiceID, Kind: "choice", State: "cancelled", BotID: botID, SessionID: &sessID,
			Title: "Cancelled choice", PayloadJSON: `{"question":"ok?"}`, CreatedAt: now,
		},
	); err != nil {
		t.Fatalf("seed 00010 inbox_items: %v", err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 9); err != nil {
		t.Fatalf("goose DownTo(9): %v", err)
	}
	if hasIndex("idx_inbox_session_kind_state") {
		t.Fatal("expected idx_inbox_session_kind_state dropped after DownTo(9)")
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 44 {
		t.Fatalf("expected 44 tables at version 9, got %d", got)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to latest: %v", err)
	}
	if !hasIndex("idx_inbox_session_kind_state") {
		t.Fatal("expected idx_inbox_session_kind_state restored after re-Up")
	}
	if got := len(listUserTables(ctx, t, pair.WriterSQL())); got != 45 {
		t.Fatalf("expected 45 tables after re-Up, got %d", got)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00010 round-trip: %v", err)
	}
}

// TestOutOfOrderMigrationGap00010After00011 verifies that an existing database
// that already applied 00001..00009, 00011, and 00012 cleanly backfills
// 00010_unified_atomic_approvals.sql via goose.WithAllowOutofOrder(true)
// without ErrMissingMigrations or foreign-key regressions.
func TestOutOfOrderMigrationGap00010After00011(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	if err := dal.MigrateDown(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("MigrateDown: %v", err)
	}

	// Apply all embedded migrations EXCEPT 00010 to simulate an existing DB
	// upgraded through 00011/00012 before 00010 landed.
	without00010 := fstest.MapFS{}
	if err := fs.WalkDir(migrations.FS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(p, ".sql") {
			return walkErr
		}
		if strings.HasPrefix(p, "00010_") {
			return nil
		}
		raw, rErr := fs.ReadFile(migrations.FS, p)
		if rErr != nil {
			return rErr
		}
		without00010[p] = &fstest.MapFile{Data: raw}
		return nil
	}); err != nil {
		t.Fatalf("walk migrations.FS: %v", err)
	}

	preProvider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), without00010, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider(without00010): %v", err)
	}
	if _, err := preProvider.Up(ctx); err != nil {
		t.Fatalf("preProvider.Up(without00010): %v", err)
	}

	// Now apply full migrations.FS (including 00010) and verify only 00010 runs.
	fullProvider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider(full): %v", err)
	}
	results, err := fullProvider.Up(ctx)
	if err != nil {
		t.Fatalf("fullProvider.Up with backfilled 00010 failed: %v", err)
	}
	if len(results) != 1 || results[0].Source.Version != 10 {
		t.Fatalf("expected exactly backfilled version 10 applied, got %+v", results)
	}
	if err := dal.MigrateUp(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("dal.MigrateUp on DB with applied 00010+00011+00012 failed: %v", err)
	}

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "GapBot", NameKey: "gapbot", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID: constants.MustNewPrefixedID("offer_"), Kind: "bot_offer", State: "approved",
		BotID: botID, Title: "Backfilled Offer", PayloadJSON: `{}`, CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert bot_offer after out-of-order 00010 backfill failed: %v", err)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after out-of-order 00010 backfill: %v", err)
	}
}

// TestMigration00012WorkItemProgressCommentsRoundTrip verifies that migration
// 00012 adds progress_json and permits kind='progress' in work_item_comments,
// rolls back cleanly to version 11, and re-applies cleanly with intact FK checks.
func TestMigration00012WorkItemProgressCommentsRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	hasCol := func(colName string) bool {
		for _, col := range listTableColumns(ctx, t, pair.WriterSQL(), "work_item_comments") {
			if col == colName {
				return true
			}
		}
		return false
	}
	if !hasCol("progress_json") {
		t.Fatal("expected work_item_comments.progress_json after initial Up")
	}

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	itemID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	commentID := constants.MustNewPrefixedID(constants.PrefixWorkItemComment)
	progJSON := `{"percent":45,"note":"midway"}`

	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "ProgBot", NameKey: "progbot", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID: itemID, Depth: 1, OwnerBotID: botID, Title: "Track progress",
		Status: "in_progress", Priority: "p2", Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed work item: %v", err)
	}
	if err := pair.WriterQuery.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID: commentID, ItemID: itemID, AuthorKind: "bot", AuthorBotID: &botID,
		Kind: "progress", Body: "[progress: 45%] midway", AttachmentsJSON: "[]",
		ProgressJSON: &progJSON, CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert kind='progress' comment: %v", err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 11); err != nil {
		t.Fatalf("goose DownTo(11): %v", err)
	}
	if hasCol("progress_json") {
		t.Fatal("expected work_item_comments.progress_json dropped after DownTo(11)")
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to 12: %v", err)
	}
	if !hasCol("progress_json") {
		t.Fatal("expected work_item_comments.progress_json restored after re-Up")
	}
	row, err := pair.ReaderQuery.WorkItemComment.WithContext(ctx).
		Where(pair.ReaderQuery.WorkItemComment.ID.Eq(commentID)).First()
	if err != nil {
		t.Fatalf("read surviving comment after 00012 Down->Up: %v", err)
	}
	if row.Kind != "comment" {
		t.Fatalf("expected rolled-back progress comment downgraded to 'comment', got %q", row.Kind)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00012 round-trip: %v", err)
	}
}

// TestMigration00013EventWaitsTraceparentRoundTrip validates migration 00013
// Up -> DownTo(12) -> Up(13) reversibility and event_waits traceparent/tracestate
// column persistence.
func TestMigration00013EventWaitsTraceparentRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	ewID := constants.MustNewPrefixedID(constants.PrefixEventWait)
	wantTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	wantTS := "vendor=ello"

	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "M013", NameKey: "m013", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, HarnessID: "native", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if err := pair.WriterQuery.EventWait.WithContext(ctx).Create(&model.EventWait{
		ID: ewID, TargetBotID: botID, TargetSessionID: sessID,
		WaitKind: "mail_reply", MatchRefID: "bmsg_013",
		PromptNote: "check reply", State: "active",
		Traceparent: wantTP, Tracestate: wantTS, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed event_wait with traceparent: %v", err)
	}

	got, err := pair.ReaderQuery.EventWait.WithContext(ctx).Where(pair.ReaderQuery.EventWait.ID.Eq(ewID)).First()
	if err != nil || got.Traceparent != wantTP || got.Tracestate != wantTS {
		t.Fatalf("read event_wait trace columns: got=%+v err=%v", got, err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 12); err != nil {
		t.Fatalf("goose DownTo(12): %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up back to 13: %v", err)
	}
	ewID2 := constants.MustNewPrefixedID(constants.PrefixEventWait)
	if err := pair.WriterQuery.EventWait.WithContext(ctx).Create(&model.EventWait{
		ID: ewID2, TargetBotID: botID, TargetSessionID: sessID,
		WaitKind: "timer", MatchRefID: ewID2,
		PromptNote: "re-up check", State: "active",
		Traceparent: wantTP, Tracestate: wantTS, CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert event_wait after 00013 round-trip: %v", err)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00013 round-trip: %v", err)
	}
}

// TestMigration00014AutomationsSchemaRoundTrip validates migration 00014
// Up -> DownTo(13) -> Up(14) reversibility and full data migration across
// automations, automation_runs, sessions, runs, outbox_items, run_queue_items,
// and change_events with intact foreign key checks.
func TestMigration00014AutomationsSchemaRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	defer func() { _ = pair.Close() }()

	provider, err := goose.NewProvider(goose.DialectSQLite3, pair.WriterSQL(), migrations.FS, goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.DownTo(ctx, 13); err != nil {
		t.Fatalf("goose DownTo(13): %v", err)
	}

	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	connID := constants.MustNewPrefixedID(constants.PrefixConnector)
	autoID := constants.MustNewPrefixedID(constants.PrefixAutomation)
	arunID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	sessID := constants.MustNewPrefixedID(constants.PrefixSession)
	// Seed a second pre-00014 record whose primary key does not use the auto_
	// prefix to assert 00013 -> 00014 preserves arbitrary existing primary keys
	// and keeps all linked session / run / change_event references intact.
	retainedID := "patrol_01J_existing_014"
	retainedRunID := "patrol_run_01J_existing_014"
	retainedSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	runID := constants.MustNewPrefixedID(constants.PrefixRun)
	rqID := constants.MustNewPrefixedID(constants.PrefixRunQueue)
	obxID := constants.MustNewPrefixedID(constants.PrefixOutboxItem)

	execSQL := func(q string, args ...any) {
		t.Helper()
		if _, e := pair.WriterSQL().ExecContext(ctx, q, args...); e != nil {
			t.Fatalf("exec %q: %v", q, e)
		}
	}
	execSQL(`INSERT INTO bots (id, name, name_key, enabled, revision, created_at, updated_at) VALUES (?, 'M014', 'm014', 1, 1, ?, ?)`, botID, now, now)
	execSQL(`INSERT INTO connectors (id, kind, name, enabled, revision, created_at, updated_at) VALUES (?, 'feishu', 'Feishu014', 1, 1, ?, ?)`, connID, now, now)
	execSQL(`INSERT INTO workflows (id, name, bot_id, trigger_kind, prompt, enabled, revision, created_at, updated_at) VALUES (?, 'Patrol 014', ?, 'manual', 'check', 1, 1, ?, ?)`, autoID, botID, now, now)
	execSQL(`INSERT INTO workflows (id, name, bot_id, trigger_kind, schedule_expr, timezone, overlap_policy, prompt, delivery_policy, enabled, revision, created_at, updated_at) VALUES (?, 'Retained Patrol 014', ?, 'cron', '*/15 * * * *', 'Asia/Shanghai', 'queue', 'retained check', 'on_alert', 1, 3, ?, ?)`, retainedID, botID, now, now)
	execSQL(`INSERT INTO sessions (id, session_kind, bot_id, harness_id, origin_workflow_id, title, revision, created_at, updated_at) VALUES (?, 'workflow', ?, 'native', ?, 'Auto Session', 1, ?, ?)`, sessID, botID, autoID, now, now)
	execSQL(`INSERT INTO sessions (id, session_kind, bot_id, harness_id, origin_workflow_id, title, revision, created_at, updated_at) VALUES (?, 'workflow', ?, 'native', ?, 'Retained Session', 2, ?, ?)`, retainedSessID, botID, retainedID, now, now)
	execSQL(`INSERT INTO runs (id, session_id, bot_id, harness_id, status, trigger_kind, priority, created_at) VALUES (?, ?, ?, 'native', 'completed', 'workflow', 10, ?)`, runID, sessID, botID, now)
	execSQL(`INSERT INTO run_queue_items (id, session_id, input_id, payload_json, position, priority, trigger_kind, created_at, updated_at) VALUES (?, ?, 'inp_014', '{}', 0, 10, 'workflow', ?, ?)`, rqID, sessID, now, now)
	execSQL(`INSERT INTO outbox_items (id, connector_id, peer_id, session_id, run_id, kind, idem_key, payload_json, created_at, updated_at) VALUES (?, ?, 'ou_1', ?, ?, 'workflow', 'idem_014', '{}', ?, ?)`, obxID, connID, sessID, runID, now, now)
	execSQL(`INSERT INTO workflow_runs (id, workflow_id, session_id, run_id, trigger_source, status, started_at) VALUES (?, ?, ?, ?, 'manual', 'completed', ?)`, arunID, autoID, sessID, runID, now)
	execSQL(`INSERT INTO workflow_runs (id, workflow_id, session_id, trigger_source, status, started_at) VALUES (?, ?, ?, 'schedule', 'completed', ?)`, retainedRunID, retainedID, retainedSessID, now)
	execSQL(`INSERT INTO change_events (entity, action, entity_id, created_at) VALUES ('workflow', 'created', ?, ?), ('workflow_run', 'created', ?, ?), ('workflow', 'updated', ?, ?), ('workflow_run', 'created', ?, ?)`, autoID, now, arunID, now, retainedID, now, retainedRunID, now)

	assertMigratedState := func(phaseLabel string) {
		t.Helper()
		autoRow, err := pair.ReaderQuery.Automation.WithContext(ctx).Where(pair.ReaderQuery.Automation.ID.Eq(autoID)).First()
		if err != nil || autoRow.Name != "Patrol 014" {
			t.Fatalf("%s: read migrated automation: row=%+v err=%v", phaseLabel, autoRow, err)
		}
		retainedRow, err := pair.ReaderQuery.Automation.WithContext(ctx).Where(pair.ReaderQuery.Automation.ID.Eq(retainedID)).First()
		if err != nil || retainedRow.ID != retainedID || retainedRow.Name != "Retained Patrol 014" || retainedRow.BotID != botID || retainedRow.TriggerKind != "cron" || retainedRow.Timezone != "Asia/Shanghai" || retainedRow.OverlapPolicy != "queue" || retainedRow.DeliveryPolicy != "on_alert" || retainedRow.Revision != 3 {
			t.Fatalf("%s: read retained primary-key automation: row=%+v err=%v", phaseLabel, retainedRow, err)
		}
		arunRow, err := pair.ReaderQuery.AutomationRun.WithContext(ctx).Where(pair.ReaderQuery.AutomationRun.ID.Eq(arunID)).First()
		if err != nil || arunRow.AutomationID != autoID {
			t.Fatalf("%s: read migrated automation_run: row=%+v err=%v", phaseLabel, arunRow, err)
		}
		retainedRunRow, err := pair.ReaderQuery.AutomationRun.WithContext(ctx).Where(pair.ReaderQuery.AutomationRun.ID.Eq(retainedRunID)).First()
		if err != nil || retainedRunRow.AutomationID != retainedID || retainedRunRow.SessionID == nil || *retainedRunRow.SessionID != retainedSessID {
			t.Fatalf("%s: read retained automation_run: row=%+v err=%v", phaseLabel, retainedRunRow, err)
		}
		sessRow, err := pair.ReaderQuery.Session.WithContext(ctx).Where(pair.ReaderQuery.Session.ID.Eq(sessID)).First()
		if err != nil || sessRow.SessionKind != "automation" || sessRow.OriginAutomationID == nil || *sessRow.OriginAutomationID != autoID {
			t.Fatalf("%s: read migrated session: row=%+v err=%v", phaseLabel, sessRow, err)
		}
		retainedSessRow, err := pair.ReaderQuery.Session.WithContext(ctx).Where(pair.ReaderQuery.Session.ID.Eq(retainedSessID)).First()
		if err != nil || retainedSessRow.SessionKind != "automation" || retainedSessRow.OriginAutomationID == nil || *retainedSessRow.OriginAutomationID != retainedID || retainedSessRow.Title != "Retained Session" || retainedSessRow.Revision != 2 {
			t.Fatalf("%s: read retained linked session: row=%+v err=%v", phaseLabel, retainedSessRow, err)
		}
		runRow, err := pair.ReaderQuery.Run.WithContext(ctx).Where(pair.ReaderQuery.Run.ID.Eq(runID)).First()
		if err != nil || runRow.TriggerKind != "automation" {
			t.Fatalf("%s: read migrated run: row=%+v err=%v", phaseLabel, runRow, err)
		}
		rqRow, err := pair.ReaderQuery.RunQueueItem.WithContext(ctx).Where(pair.ReaderQuery.RunQueueItem.ID.Eq(rqID)).First()
		if err != nil || rqRow.TriggerKind != "automation" {
			t.Fatalf("%s: read migrated run_queue_item: row=%+v err=%v", phaseLabel, rqRow, err)
		}
		obxRow, err := pair.ReaderQuery.OutboxItem.WithContext(ctx).Where(pair.ReaderQuery.OutboxItem.ID.Eq(obxID)).First()
		if err != nil || obxRow.Kind != "automation" {
			t.Fatalf("%s: read migrated outbox_item: row=%+v err=%v", phaseLabel, obxRow, err)
		}
		evRows, err := pair.ReaderQuery.ChangeEvent.WithContext(ctx).Where(pair.ReaderQuery.ChangeEvent.EntityID.In(autoID, arunID, retainedID, retainedRunID)).Find()
		if err != nil || len(evRows) != 4 {
			t.Fatalf("%s: read migrated change_events: len=%d err=%v", phaseLabel, len(evRows), err)
		}
		for _, ev := range evRows {
			if ev.Entity != "automation" && ev.Entity != "automation_run" {
				t.Fatalf("%s: unexpected migrated change_event entity %q", phaseLabel, ev.Entity)
			}
		}
	}

	// Migrate Up to 14 and verify all tables & values migrated cleanly.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up to 14: %v", err)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after Up to 14: %v", err)
	}
	assertMigratedState("up-14")

	// Verify DownTo(13) -> Up(14) reversibility preserves all rows and FK integrity.
	if _, err := provider.DownTo(ctx, 13); err != nil {
		t.Fatalf("goose DownTo(13) round-trip: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose re-Up to 14: %v", err)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("VerifyForeignKeys after 00014 round-trip: %v", err)
	}
	assertMigratedState("round-trip-14")
}
