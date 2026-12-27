package dal_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func expectedModelTables(t *testing.T) []string {
	t.Helper()
	allModels := model.AllModels()
	if len(allModels) == 0 {
		t.Fatal("model.AllModels() must not be empty")
	}
	tables := make([]string, 0, len(allModels))
	seen := make(map[string]struct{}, len(allModels))
	for _, m := range allModels {
		tabler, ok := m.(schema.Tabler)
		if !ok {
			t.Fatalf("model %T does not implement schema.Tabler", m)
		}
		name := tabler.TableName()
		if _, dup := seen[name]; dup {
			t.Fatalf("duplicate model table name %q in model.AllModels()", name)
		}
		seen[name] = struct{}{}
		tables = append(tables, name)
	}
	sort.Strings(tables)
	return tables
}

// TestSchemaDynamicModelAlignmentAndRoundTrip validates:
//  1. Bidirectional 1:1 table and column alignment between model.AllModels() and SQLite PRAGMA table_info.
//  2. Every table enforces NOT NULL on its primary key columns.
//  3. PRAGMA legacy_alter_table = ON + PRAGMA foreign_key_check reports 0 violations,
//     and bot_messages self-referential reply_to_msg_id resolves cleanly to bot_messages(id).
//  4. goose Down drops all user tables cleanly and goose Up restores the full schema.
func TestSchemaDynamicModelAlignmentAndRoundTrip(t *testing.T) {
	ctx := context.Background()
	pair, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open failed: %v", err)
	}
	defer func() {
		_ = pair.Close()
	}()

	wantTables := expectedModelTables(t)
	gotTables := listUserTables(ctx, t, pair.WriterSQL())
	if strings.Join(gotTables, ",") != strings.Join(wantTables, ",") {
		t.Fatalf("table set mismatch between SQLite schema and model.AllModels():\nsqlite: %v\nmodels: %v", gotTables, wantTables)
	}

	for _, m := range model.AllModels() {
		tableName := m.(schema.Tabler).TableName()
		sqlCols := listTableColumns(ctx, t, pair.WriterSQL(), tableName)
		modelCols := listModelColumns(m)
		if strings.Join(modelCols, ",") != strings.Join(sqlCols, ",") {
			t.Fatalf("column mismatch for table %q:\nmodel: %v\nsql:   %v", tableName, modelCols, sqlCols)
		}
	}

	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed after initial Up: %v", err)
	}

	for _, tbl := range wantTables {
		assertPrimaryKeysNotNull(ctx, t, pair.WriterSQL(), tbl)
	}
	if _, nullErr := pair.WriterSQL().ExecContext(
		ctx,
		`INSERT INTO app_settings (key, value_json, revision, updated_at) VALUES (NULL, '"bad"', 1, '2026-12-15T00:00:00.000Z')`,
	); nullErr == nil {
		t.Fatal("expected SQLite NOT NULL constraint error when inserting NULL primary key into app_settings, got nil")
	}

	// Verify Down -> Up round-trip under PRAGMA legacy_alter_table = ON so no
	// migration DDL can silently leave broken foreign key table references.
	if _, err := pair.WriterSQL().ExecContext(ctx, "PRAGMA legacy_alter_table = ON"); err != nil {
		t.Fatalf("enable PRAGMA legacy_alter_table = ON: %v", err)
	}
	defer func() {
		_, _ = pair.WriterSQL().ExecContext(ctx, "PRAGMA legacy_alter_table = OFF")
	}()

	if err := dal.MigrateDown(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("MigrateDown failed: %v", err)
	}
	afterDown := listUserTables(ctx, t, pair.WriterSQL())
	if len(afterDown) != 0 {
		t.Fatalf("expected 0 user tables after MigrateDown, got %v", afterDown)
	}

	if err := dal.MigrateUp(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("re-MigrateUp under legacy_alter_table=ON failed: %v", err)
	}
	afterReUp := listUserTables(ctx, t, pair.WriterSQL())
	if strings.Join(afterReUp, ",") != strings.Join(wantTables, ",") {
		t.Fatalf("table set mismatch after Down->Up round-trip:\ngot:  %v\nwant: %v", afterReUp, wantTables)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed under legacy_alter_table=ON: %v", err)
	}

	// Verify bot_messages self-FK points directly to bot_messages(id), never a
	// temporary rebuild table name.
	assertForeignKeyTargets(ctx, t, pair.WriterSQL(), "bot_messages", "reply_to_msg_id", "bot_messages")

	// Verify inserting a reply referencing an existing bot_messages row succeeds
	// under legacy_alter_table = ON and passes foreign_key_check.
	now := pair.NowISO()
	botID := constants.MustNewPrefixedID(constants.PrefixBot)
	msg1ID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	msg2ID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	if err := pair.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
		ID: botID, Name: "FKBot", NameKey: "fkbot", Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: msg1ID, FromBotID: botID, ToBotID: botID, Kind: "question", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed parent bot_message: %v", err)
	}
	if err := pair.WriterQuery.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: msg2ID, FromBotID: botID, ToBotID: botID, ReplyToMsgID: &msg1ID, Kind: "reply", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed reply bot_message with self-FK: %v", err)
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed after bot_messages self-FK insert: %v", err)
	}
}

// TestAllTablesCRUDConstraintsAndHotIndexes inserts valid rows into every table
// in model.AllModels(), verifies PRAGMA foreign_key_check == 0, validates CHECK,
// UNIQUE, partial unique, and ON DELETE SET NULL constraints, and asserts that
// hot indexes exist and dead indexes remain absent.
func TestAllTablesCRUDConstraintsAndHotIndexes(t *testing.T) {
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
	msgID := constants.MustNewPrefixedID(constants.PrefixBotMessage)
	item1ID := constants.MustNewPrefixedID(constants.PrefixWorkItem)
	itemCmtID := constants.MustNewPrefixedID(constants.PrefixWorkItemComment)
	itemLnkID := constants.MustNewPrefixedID(constants.PrefixWorkItemLink)
	connID := constants.MustNewPrefixedID(constants.PrefixConnector)
	ghConnID := constants.MustNewPrefixedID(constants.PrefixConnector)
	obxID := constants.MustNewPrefixedID(constants.PrefixOutboxItem)
	autoID := constants.MustNewPrefixedID(constants.PrefixAutomation)
	arunID := constants.MustNewPrefixedID(constants.PrefixAutomationRun)
	profID := constants.MustNewPrefixedID(constants.PrefixBrowserProfile)
	tabID := constants.MustNewPrefixedID(constants.PrefixBrowserTab)
	ghID := constants.MustNewPrefixedID(constants.PrefixGitHubSnapshot)
	devID := constants.MustNewPrefixedID(constants.PrefixDevice)
	pairID := constants.MustNewPrefixedID(constants.PrefixPairingSession)
	peerSrvID := constants.MustNewPrefixedID(constants.PrefixPairedServer)
	peerObxID := constants.MustNewPrefixedID(constants.PrefixPeerOutbox)
	peerLnkID := constants.MustNewPrefixedID(constants.PrefixPeerLink)
	peerAlwID := constants.MustNewPrefixedID(constants.PrefixPeerAllowance)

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
		ID: wtID, ProjectID: projID, Path: "/repos/ello", Branch: "dev", IsPrimary: 1, OwnerBotID: &botID, CreatedAt: now, UpdatedAt: now,
	}))
	must("retired_worktree_names", q.RetiredWorktreeName.WithContext(ctx).Create(&model.RetiredWorktreeName{
		ProjectID: projID, DirBasename: "old-wt", RetiredAt: now,
	}))

	// 3. sessions, session_nodes, session_rewinds, session_harness_threads, runs, run_queue_items, memory_tidy_runs, code_comments
	must("sessions", q.Session.WithContext(ctx).Create(&model.Session{
		ID: sessID, SessionKind: "home", BotID: botID, ProjectID: &projID, WorktreeID: &wtID,
		HarnessID: "native", OriginBotID: &bot2ID, CreatedAt: now, UpdatedAt: now,
	}))
	must("runs", q.Run.WithContext(ctx).Create(&model.Run{
		ID: runID, SessionID: sessID, BotID: botID, HarnessID: "native",
		Status: "running", TriggerKind: "swarm_critical_wake", Priority: 90, CreatedAt: now,
	}))
	must("session_nodes", q.SessionNode.WithContext(ctx).Create(&model.SessionNode{
		NodeID: nodeID, SessionID: sessID, RunID: &runID, Seq: 0, Kind: "session.created",
		ByteOffset: 0, ByteLength: 64, IsOnActiveBranch: 1, CreatedAt: now,
	}))
	must("session_rewinds", q.SessionRewind.WithContext(ctx).Create(&model.SessionRewind{
		RewindID: rewindID, SessionID: sessID, PrevHeadNodeID: nodeID, DiscardedCount: 0, CreatedAt: now,
	}))
	must("session_harness_threads", q.SessionHarnessThread.WithContext(ctx).Create(&model.SessionHarnessThread{
		SessionID: sessID, HarnessID: "native", NativeRef: "thr_1", UpdatedAt: now,
	}))
	must("run_queue_items", q.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
		ID: rqID, SessionID: sessID, InputID: "inp_1", PayloadJSON: `{"text":"hi"}`,
		Position: 0, TriggerKind: "swarm_critical_wake", Priority: 90, CreatedAt: now, UpdatedAt: now,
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

	// 4. inbox_items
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
	))

	// 5. delegation_tasks, delegation_dispatches, work_items, comments, links, shares, leases, bot_messages, mailbox_deliveries, event_waits
	must("delegation_tasks", q.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID: taskID, SwarmID: swarmID, CoordinatorSessionID: sessID, Title: "Build DAL",
		AssignedBotID: &botID, AssignedSessionID: &sessID, WorktreeID: &wtID, OriginBotID: &botID,
		CreatedAt: now, UpdatedAt: now,
	}))
	must("delegation_dispatches", q.DelegationDispatch.WithContext(ctx).Create(&model.DelegationDispatch{
		ID: dispID, TaskID: taskID, RunID: &runID, SessionID: sessID, BotID: botID, Attempt: 1, StartedAt: now,
	}))
	if _, err := q.DelegationTask.WithContext(ctx).Where(q.DelegationTask.ID.Eq(taskID)).Update(q.DelegationTask.ActiveDispatchID, dispID); err != nil {
		t.Fatalf("bind active_dispatch_id: %v", err)
	}
	must("work_items", q.WorkItem.WithContext(ctx).Create(&model.WorkItem{
		ID: item1ID, OwnerBotID: botID, OriginBotID: &bot2ID, ProjectID: &projID,
		WorktreeID: &wtID, SessionID: &sessID, SwarmTaskID: &taskID,
		SourceSessionID: &sessID, SourceNodeID: &nodeID,
		Title: "DAL Schema Check", CreatedAt: now, UpdatedAt: now,
	}))
	must("work_item_comments", q.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
		ID: itemCmtID, ItemID: item1ID, AuthorKind: "bot", AuthorBotID: &botID, Kind: "progress",
		Body: "Started", SourceSessionID: &sessID, SourceNodeID: &nodeID, SourceRunID: &runID, CreatedAt: now,
	}))
	must("work_item_links", q.WorkItemLink.WithContext(ctx).Create(&model.WorkItemLink{
		ID: itemLnkID, ItemID: item1ID, LinkKind: "inbox_item", TargetRef: inbID, InboxItemID: &inbID, CreatedAt: now,
	}))
	must("work_item_shares", q.WorkItemShare.WithContext(ctx).Create(&model.WorkItemShare{
		ItemID: item1ID, BotID: bot2ID, AccessLevel: "read", GrantedByBotID: &botID, CreatedAt: now,
	}))
	must("worktree_leases", q.WorktreeLease.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID: wtID, HolderKey: "holder-1", HolderDispatchID: &dispID, HolderSessionID: &sessID,
		Mode: "exclusive", AcquiredAt: now,
	}))
	must("bot_messages", q.BotMessage.WithContext(ctx).Create(&model.BotMessage{
		ID: msgID, FromSessionID: &sessID, FromBotID: botID,
		ToSessionID: &sessID, ToBotID: bot2ID, Kind: "handoff", DispatchID: &dispID, CreatedAt: now,
	}))
	must("mailbox_deliveries", q.MailboxDelivery.WithContext(ctx).Create(&model.MailboxDelivery{
		SessionID: sessID, MessageID: msgID, OperationID: "op-1", DeliveredAt: now,
	}))
	ewDeadline := "2099-01-01T00:00:00.000Z"
	must("event_waits", q.EventWait.WithContext(ctx).Create(
		&model.EventWait{
			ID: constants.MustNewPrefixedID(constants.PrefixEventWait), TargetBotID: botID, TargetSessionID: &sessID,
			WorkItemID: &item1ID, WaitKind: "delegate_settled", MatchRefID: dispID,
			DeadlineAt: &ewDeadline, PromptNote: "notify on settlement", State: "active", CreatedAt: now,
		},
		&model.EventWait{
			ID: constants.MustNewPrefixedID(constants.PrefixOnceWait), TargetBotID: botID, TargetSessionID: nil,
			WorkItemID: &item1ID, WaitKind: "external_event", MatchRefID: "github.*",
			EventFilterJSON: `{"host":"github.com","subject":"LunaY77/ello#1"}`,
			DeadlineAt:      &ewDeadline, PromptNote: "watch pr", State: "active", CreatedAt: now,
		},
	))

	// 6. connectors & outbox_items
	must("connectors", q.Connector.WithContext(ctx).Create(
		&model.Connector{
			ID: connID, Kind: "slack", Name: "Workspace", Enabled: 1, DefaultBotID: &botID, CreatedAt: now, UpdatedAt: now,
		},
		&model.Connector{
			ID: ghConnID, Kind: "github", Name: "GitHub", Enabled: 1, DefaultBotID: &botID, CreatedAt: now, UpdatedAt: now,
		},
	))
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
		Kind: "automation", IdemKey: "obx-idem-1", PayloadJSON: `{"text":"ok"}`, CreatedAt: now, UpdatedAt: now,
	}))
	auditTarget := "LunaY77/ello#354"
	must("connector_audit_logs", q.ConnectorAuditLog.WithContext(ctx).Create(&model.ConnectorAuditLog{
		ID: constants.MustNewPrefixedID(constants.PrefixConnectorAudit), ConnectorID: &ghConnID, ConnectorKind: "github",
		BotID: botID, BotName: "Developer", SessionID: &sessID, RunID: &runID,
		Operation: "pr.view", TargetRef: &auditTarget, Outcome: "allowed", Detail: "ok", CreatedAt: now,
	}))

	// 7. automations & automation_runs
	must("automations", q.Automation.WithContext(ctx).Create(&model.Automation{
		ID: autoID, Name: "Nightly", BotID: botID, ProjectID: &projID, WorktreeID: &wtID,
		TriggerKind: "manual", Prompt: "run patrol", TargetConnectorID: &connID, Enabled: 1,
		WorkItemID: &item1ID, CreatedAt: now, UpdatedAt: now,
	}))
	must("automation_runs", q.AutomationRun.WithContext(ctx).Create(&model.AutomationRun{
		ID: arunID, AutomationID: autoID, SessionID: &sessID, RunID: &runID,
		TriggerSource: "manual", Status: "completed", StartedAt: now,
	}))
	if _, err := q.Automation.WithContext(ctx).Where(q.Automation.ID.Eq(autoID)).Update(q.Automation.LastRunID, arunID); err != nil {
		t.Fatalf("bind automations.last_run_id: %v", err)
	}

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

	// 12. paired_servers, peer_outbox, peer_mutation_receipts, peer_links, peer_allowances
	peerInbID := constants.MustNewPrefixedID(constants.PrefixInboxItem)
	must("inbox_items(peer_ask)", q.InboxItem.WithContext(ctx).Create(&model.InboxItem{
		ID: peerInbID, Kind: "peer_ask", BotID: botID, Title: "Remote peer ask", PayloadJSON: `{}`, CreatedAt: now,
	}))
	must("paired_servers", q.PairedServer.WithContext(ctx).Create(&model.PairedServer{
		ID: peerSrvID, ServerID: "srv_remote_01", Name: "WinDesktop",
		PublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Fingerprint: "AAAAAAAAAAA",
		InboundTokenHash: "inb_hash_1", OutboundTokenCipher: "cipher_1",
		TrustRevision: 1, CreatedAt: now, UpdatedAt: now,
	}))
	must("peer_outbox", q.PeerOutbox.WithContext(ctx).Create(&model.PeerOutbox{
		ID: peerObxID, PeerID: peerSrvID, ConversationKey: "conv_1", RequestID: "req_1",
		Method: "peer.mail.deliver", PayloadJSON: `{"body":"hi"}`, Status: "pending",
		ExpiresAt: "2099-01-01T00:00:00.000Z", CreatedAt: now, UpdatedAt: now,
	}))
	must("peer_mutation_receipts", q.PeerMutationReceipt.WithContext(ctx).Create(&model.PeerMutationReceipt{
		CallerServerID: "srv_remote_01", RequestID: "req_1", Method: "peer.mail.deliver",
		PayloadHash: "sha256_1", StatusCode: 200, ResponseJSON: `{"ok":true}`,
		CreatedAt: now, ExpiresAt: "2099-01-01T00:00:00.000Z",
	}))
	must("peer_links", q.PeerLink.WithContext(ctx).Create(&model.PeerLink{
		ID: peerLnkID, PeerID: peerSrvID, PeerServerID: "srv_remote_01",
		Direction: "inbound", Kind: "delegate", OriginHop: 1, ConversationKey: "conv_1",
		LocalBotID: &botID, LocalSessionID: &sessID, WorkItemID: &item1ID, InboxItemID: &peerInbID,
		State: "pending_approval", Freshness: "live", StopOwed: 0,
		CreatedAt: now, UpdatedAt: now,
	}))
	must("peer_allowances", q.PeerAllowance.WithContext(ctx).Create(&model.PeerAllowance{
		ID: peerAlwID, PeerFingerprint: "AAAAAAAAAAA", LocalBotID: botID,
		Policy: "always_allow", CreatedAt: now, UpdatedAt: now,
	}))

	// Verify every table has >= 1 row via ReaderDB and 0 FK violations.
	for _, tbl := range expectedModelTables(t) {
		var count int64
		if err := pair.ReaderDB.WithContext(ctx).Raw(fmt.Sprintf("SELECT COUNT(*) FROM %s", tbl)).Scan(&count).Error; err != nil {
			t.Fatalf("count rows in %s: %v", tbl, err)
		}
		if count < 1 {
			t.Fatalf("expected >= 1 row in table %s, got %d", tbl, count)
		}
	}
	if err := dal.VerifyForeignKeys(ctx, pair.WriterSQL()); err != nil {
		t.Fatalf("PRAGMA foreign_key_check failed with populated tables: %v", err)
	}

	// Verify partial unique constraints.
	if err := q.Session.WithContext(ctx).Create(&model.Session{
		ID: constants.MustNewPrefixedID(constants.PrefixSession), SessionKind: "home", BotID: botID,
		HarnessID: "native", CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_sessions_bot_home, got: %v", err)
	}
	if err := q.Run.WithContext(ctx).Create(&model.Run{
		ID: constants.MustNewPrefixedID(constants.PrefixRun), SessionID: sessID, BotID: botID,
		HarnessID: "native", Status: "waiting_for_user", TriggerKind: "user", Priority: 100, CreatedAt: now,
	}); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_runs_one_active_per_session, got: %v", err)
	}
	if err := q.Worktree.WithContext(ctx).Create(&model.Worktree{
		ID: constants.MustNewPrefixedID(constants.PrefixWorktree), ProjectID: projID, RepoRelPath: "",
		Path: "/repos/ello-dup-primary", IsPrimary: 1, CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_worktrees_primary_per_repo, got: %v", err)
	}
	if err := q.WorkItemLink.WithContext(ctx).Create(&model.WorkItemLink{
		ID: constants.MustNewPrefixedID(constants.PrefixWorkItemLink), ItemID: item1ID,
		LinkKind: "inbox_item", TargetRef: inbID, CreatedAt: now,
	}); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_work_item_links_item_kind_target, got: %v", err)
	}
	if err := q.Connector.WithContext(ctx).Create(&model.Connector{
		ID: constants.MustNewPrefixedID(constants.PrefixConnector), Kind: "github", Name: "Second GH",
		Enabled: 1, CreatedAt: now, UpdatedAt: now,
	}); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected gorm.ErrDuplicatedKey from uq_connectors_singleton_github, got: %v", err)
	}

	// Verify active partial unique indexes allow reusing archived bot name_key and archived project root_path.
	archivedAt := now
	must("archived bot same name_key", q.Bot.WithContext(ctx).Create(&model.Bot{
		ID: constants.MustNewPrefixedID(constants.PrefixBot), Name: "Developer", NameKey: "developer",
		Enabled: 0, ArchivedAt: &archivedAt, CreatedAt: now, UpdatedAt: now,
	}))
	must("archived project same root_path", q.Project.WithContext(ctx).Create(&model.Project{
		ID: constants.MustNewPrefixedID(constants.PrefixProject), Name: "ello-old", RootPath: "/repos/ello",
		ArchivedAt: &archivedAt, CreatedAt: now, UpdatedAt: now,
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
			name: "event_waits rejects approval_resolved",
			fn: func() error {
				return q.EventWait.WithContext(ctx).Create(&model.EventWait{
					ID: constants.MustNewPrefixedID(constants.PrefixEventWait), TargetBotID: botID,
					WaitKind: "approval_resolved", MatchRefID: inbID, State: "active", CreatedAt: now,
				})
			},
		},
		{
			name: "delegation_tasks rejects dead status ready",
			fn: func() error {
				return q.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
					ID: constants.MustNewPrefixedID(constants.PrefixSwarmTask), SwarmID: swarmID,
					CoordinatorSessionID: sessID, Title: "Bad", Status: "ready", CreatedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "delegation_tasks rejects dead status awaiting_verification",
			fn: func() error {
				return q.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
					ID: constants.MustNewPrefixedID(constants.PrefixSwarmTask), SwarmID: swarmID,
					CoordinatorSessionID: sessID, Title: "Bad", Status: "awaiting_verification", CreatedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "delegation_dispatches rejects dead status circuit_broken",
			fn: func() error {
				return q.DelegationDispatch.WithContext(ctx).Create(&model.DelegationDispatch{
					ID: constants.MustNewPrefixedID(constants.PrefixSwarmDispatch), TaskID: taskID,
					SessionID: sessID, BotID: botID, Attempt: 2, Status: "circuit_broken", StartedAt: now,
				})
			},
		},
		{
			name: "run_queue_items enforces trigger_kind CHECK",
			fn: func() error {
				return q.RunQueueItem.WithContext(ctx).Create(&model.RunQueueItem{
					ID: constants.MustNewPrefixedID(constants.PrefixRunQueue), SessionID: sessID,
					InputID: "inp_bad_trig", PayloadJSON: `{}`, Position: 9, TriggerKind: "bogus_trigger",
					Priority: 100, CreatedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "work_item_shares invalid access_level",
			fn: func() error {
				return q.WorkItemShare.WithContext(ctx).Create(&model.WorkItemShare{
					ItemID: item1ID, BotID: botID, AccessLevel: "admin", GrantedByBotID: &botID, CreatedAt: now,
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
			name: "connector_audit_logs invalid outcome",
			fn: func() error {
				return q.ConnectorAuditLog.WithContext(ctx).Create(&model.ConnectorAuditLog{
					ID: constants.MustNewPrefixedID(constants.PrefixConnectorAudit), ConnectorKind: "github",
					BotID: botID, BotName: "Developer", Operation: "status", Outcome: "unknown", CreatedAt: now,
				})
			},
		},
		{
			name: "peer_links rejects origin_hop > 1",
			fn: func() error {
				return q.PeerLink.WithContext(ctx).Create(&model.PeerLink{
					ID: constants.MustNewPrefixedID(constants.PrefixPeerLink), PeerID: peerSrvID,
					PeerServerID: "srv_remote_01", Direction: "inbound", Kind: "mail",
					OriginHop: 2, State: "running", Freshness: "live", CreatedAt: now, UpdatedAt: now,
				})
			},
		},
		{
			name: "peer_allowances rejects invalid policy",
			fn: func() error {
				return q.PeerAllowance.WithContext(ctx).Create(&model.PeerAllowance{
					ID: constants.MustNewPrefixedID(constants.PrefixPeerAllowance), PeerFingerprint: "BBBBBBBBBBB",
					LocalBotID: "*", Policy: "super_trust", CreatedAt: now, UpdatedAt: now,
				})
			},
		},
	}
	for _, tc := range checkViolations {
		if err := tc.fn(); err == nil {
			t.Fatalf("expected CHECK constraint failure for %s, got nil", tc.name)
		}
	}

	// Verify ON DELETE SET NULL on bot_folders -> bots.folder_id and automations cascade with last_run_id.
	if _, err := q.BotFolder.WithContext(ctx).Where(q.BotFolder.ID.Eq(folderID)).Delete(); err != nil {
		t.Fatalf("delete bot_folder failed: %v", err)
	}
	botAfter, err := rq.Bot.WithContext(ctx).Where(rq.Bot.ID.Eq(botID)).First()
	if err != nil || botAfter.FolderID != nil {
		t.Fatalf("expected bots.folder_id == nil after folder delete, got row=%+v err=%v", botAfter, err)
	}
	if _, err := q.Automation.WithContext(ctx).Where(q.Automation.ID.Eq(autoID)).Delete(); err != nil {
		t.Fatalf("delete automation with last_run_id failed: %v", err)
	}

	// Verify required hot indexes exist and removed dead indexes do not exist.
	gotIndexes := listUserIndexes(ctx, t, pair.WriterSQL())
	requiredIndexes := []string{
		"uq_bots_active_name_key",
		"uq_projects_active_root_path",
		"uq_worktrees_primary_per_repo",
		"uq_work_item_links_item_kind_target",
		"uq_connectors_singleton_github",
		"idx_work_items_session_status",
		"idx_work_item_links_kind_target",
		"idx_inbox_session_state",
		"idx_inbox_bot_state_created",
		"idx_runs_session_active",
		"idx_runs_bot_created",
		"idx_runs_dispatch",
		"idx_sessions_bot_active_list",
		"idx_sessions_parent",
		"idx_sessions_worktree_updated",
		"idx_change_events_created_at",
		"idx_delegation_tasks_work_item",
		"idx_work_items_source_session",
		"idx_work_items_project_updated",
		"idx_automations_bot_updated",
		"idx_worktree_leases_holder_key",
		"idx_outbox_connector_peer_created",
		"idx_run_queue_session_pos_desc",
		"idx_code_comments_worktree_created",
		"idx_event_waits_target_bot_created",
		"idx_worktrees_project_primary_updated",
		"idx_session_nodes_session_input",
	}
	for _, idx := range requiredIndexes {
		if _, ok := gotIndexes[idx]; !ok {
			t.Fatalf("required index %q is missing from sqlite_master", idx)
		}
	}
	deadIndexes := []string{
		"idx_work_items_parent",
		"idx_item_dependencies_depends_on",
		"idx_verification_receipts_task",
		"idx_verification_receipts_dispatch",
		"idx_github_snapshots_synced_at",
		"idx_nodes_session_parent",
		"idx_session_harness_threads_updated",
		"idx_pairing_sessions_expires_at",
		"idx_pairing_sessions_consumed_at",
		"idx_bot_messages_swarm_created",
	}
	for _, idx := range deadIndexes {
		if _, ok := gotIndexes[idx]; ok {
			t.Fatalf("dead index %q should have been removed", idx)
		}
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
	defer func() { _ = rows.Close() }()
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

func listUserIndexes(ctx context.Context, t *testing.T, db *sql.DB) map[string]struct{} {
	t.Helper()
	rows, err := db.QueryContext(
		ctx,
		`SELECT name FROM sqlite_master WHERE type='index' AND name NOT LIKE 'sqlite_%'`,
	)
	if err != nil {
		t.Fatalf("query sqlite_master indexes: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]struct{})
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		out[name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master indexes: %v", err)
	}
	return out
}

func listTableColumns(ctx context.Context, t *testing.T, db *sql.DB, tableName string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", tableName))
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", tableName, err)
	}
	defer func() { _ = rows.Close() }()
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
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info(%s): %v", tableName, err)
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
	defer func() { _ = rows.Close() }()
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
			if notNull == 0 {
				t.Fatalf("primary key column %s.%s must declare NOT NULL", tableName, name)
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

func assertForeignKeyTargets(ctx context.Context, t *testing.T, db *sql.DB, tableName, fromCol, wantTargetTable string) {
	t.Helper()
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA foreign_key_list(%s)", tableName))
	if err != nil {
		t.Fatalf("PRAGMA foreign_key_list(%s): %v", tableName, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id, seq                   int
			table, from, to           string
			onUpdate, onDelete, match string
		)
		if err := rows.Scan(&id, &seq, &table, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			t.Fatalf("scan foreign_key_list(%s): %v", tableName, err)
		}
		if from == fromCol {
			if table != wantTargetTable {
				t.Fatalf("%s.%s foreign key targets %q, want %q", tableName, fromCol, table, wantTargetTable)
			}
			return
		}
	}
	t.Fatalf("foreign key on %s.%s not found", tableName, fromCol)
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

// Compile-time check that query.Query exposes all expected generated accessors.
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
	_ = q.DelegationDispatch
	_ = q.DelegationTask
	_ = q.EventWait
	_ = q.GitHubObjectSnapshot
	_ = q.IdempotencyKey
	_ = q.InboxItem
	_ = q.MailboxDelivery
	_ = q.MemoryTidyRun
	_ = q.OutboxItem
	_ = q.PairedDevice
	_ = q.PairedServer
	_ = q.PairingSession
	_ = q.PeerAllowance
	_ = q.PeerLink
	_ = q.PeerMutationReceipt
	_ = q.PeerOutbox
	_ = q.Project
	_ = q.RetiredWorktreeName
	_ = q.RunQueueItem
	_ = q.Run
	_ = q.SessionHarnessThread
	_ = q.SessionNode
	_ = q.SessionRewind
	_ = q.Session
	_ = q.WorkItemComment
	_ = q.WorkItemLink
	_ = q.WorkItemShare
	_ = q.WorkItem
	_ = q.WorktreeLease
	_ = q.Worktree
}
