package bot

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
)

// SQLiteBundleConfig configures a self-contained SQLite-backed Bot domain bundle.
type SQLiteBundleConfig struct {
	DBPath         string
	HomeDir        string
	AttachmentsDir string
	Logger         *slog.Logger
}

// SQLiteBundle groups the SQLite DBPair and all M1-B2 domain services so HTTP
// handlers and integration tests can wire them without importing biz/dal.
type SQLiteBundle struct {
	db      *dal.DBPair
	Bots    *Service
	Folders *FolderService
	Memory  *MemoryService
	Items   *WorkItemService
	Inbox   *InboxService
	Waiters *AskWaiterRegistry
}

// OpenSQLiteBundle opens a real SQLite WAL DBPair (supporting ":memory:") and
// constructs the full Bot/Folder/Memory/WorkItem/Inbox domain service set.
func OpenSQLiteBundle(ctx context.Context, cfg SQLiteBundleConfig) (*SQLiteBundle, error) {
	dbPath := cfg.DBPath
	if dbPath == "" {
		dbPath = ":memory:"
	}
	pair, err := dal.Open(ctx, dal.Options{Path: dbPath})
	if err != nil {
		return nil, fmt.Errorf("open bot sqlite db: %w", err)
	}
	memSvc, err := NewMemoryService(pair, cfg.HomeDir, cfg.Logger)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	botSvc, err := NewService(pair, cfg.HomeDir, memSvc, cfg.Logger)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	folderSvc, err := NewFolderService(pair)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	itemSvc, err := NewWorkItemService(pair, cfg.AttachmentsDir, cfg.Logger)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	inboxSvc, err := NewInboxService(pair, cfg.Logger)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	waiters := NewAskWaiterRegistry()
	botSvc.SetAskWaiters(waiters)
	return &SQLiteBundle{
		db:      pair,
		Bots:    botSvc,
		Folders: folderSvc,
		Memory:  memSvc,
		Items:   itemSvc,
		Inbox:   inboxSvc,
		Waiters: waiters,
	}, nil
}

// Close closes the underlying SQLite WriterDB/ReaderDB pools.
func (b *SQLiteBundle) Close() error {
	if b == nil || b.db == nil {
		return nil
	}
	return b.db.Close()
}

// SeedProject inserts a Project row for cross-domain authorization and shared
// project memory tests without requiring callers to import biz/dal.
func (b *SQLiteBundle) SeedProject(ctx context.Context, id, name, rootPath string) error {
	now := b.db.NowISO()
	return b.db.WriterQuery.Project.WithContext(ctx).Create(&model.Project{
		ID:        id,
		Name:      name,
		RootPath:  rootPath,
		HostID:    "local",
		Revision:  1,
		CreatedAt: now,
		UpdatedAt: now,
	})
}

// SeedRun inserts a Run row for internal Agent Bridge tests referencing runs(id).
func (b *SQLiteBundle) SeedRun(ctx context.Context, id, sessionID, botID string) error {
	now := b.db.NowISO()
	return b.db.WriterQuery.Run.WithContext(ctx).Create(&model.Run{
		ID:          id,
		SessionID:   sessionID,
		BotID:       botID,
		HarnessID:   "native",
		Status:      "running",
		TriggerKind: "user",
		Priority:    0,
		CreatedAt:   now,
	})
}
