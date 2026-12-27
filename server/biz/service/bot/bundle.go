package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/logger"
)

// SQLiteBundleConfig configures a self-contained SQLite-backed Bot domain bundle.
type SQLiteBundleConfig struct {
	DBPath         string
	HomeDir        string
	AttachmentsDir string
	Logger         *slog.Logger
}

// SQLiteBundle groups the SQLite DBPair and all Bot domain services so HTTP
// handlers and integration fixtures can wire them cleanly without manual
// cross-service initialization boilerplate.
type SQLiteBundle struct {
	db      *dal.DBPair
	Bots    *Service
	Folders *FolderService
	Memory  *memory.Service
	Items   *workitem.Service
	Inbox   *inbox.Service
	Waiters *inbox.AskWaiterRegistry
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
	inboxSvc, err := inbox.NewService(pair, cfg.Logger)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	memSvc, err := memory.NewService(pair, cfg.HomeDir, cfg.Logger,
		memory.WithCandidatePublisher(&inboxCandidatePublisher{inbox: inboxSvc}),
	)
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
	itemSvc, err := workitem.NewService(pair, cfg.AttachmentsDir, cfg.Logger,
		workitem.WithTerminalHook(NewWorkItemJournalHook(memSvc)),
	)
	if err != nil {
		_ = pair.Close()
		return nil, err
	}
	waiters := inbox.NewAskWaiterRegistry()
	botSvc.SetAskWaiters(waiters)
	itemSvc.SetAskWaiters(waiters)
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

// DB exposes the underlying SQLite DBPair for composition and fixture setup.
func (b *SQLiteBundle) DB() *dal.DBPair {
	if b == nil {
		return nil
	}
	return b.db
}

// Close closes the underlying SQLite WriterDB/ReaderDB pools.
func (b *SQLiteBundle) Close() error {
	if b == nil || b.db == nil {
		return nil
	}
	return b.db.Close()
}

// NewWorkItemJournalHook constructs a decoupled workitem.TerminalHook that
// appends zero-LLM monthly work item closure entries into the owning Bot's
// memory/journal/YYYY-MM.md and updates SQLite FTS5.
func NewWorkItemJournalHook(memSvc *memory.Service) workitem.TerminalHook {
	return func(ctx context.Context, v workitem.View) {
		if memSvc == nil || v.OwnerBotID == "" {
			return
		}
		closedAt := v.UpdatedAt
		if v.ClosedAt != nil && *v.ClosedAt != "" {
			closedAt = *v.ClosedAt
		}
		hookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := memSvc.AppendWorkItemJournal(hookCtx, v.OwnerBotID, v.ID, string(v.Status), v.Title, closedAt); err != nil {
			logger.WarnErr(hookCtx, "bot: failed to append work item closure journal", err,
				"owner_bot_id", v.OwnerBotID, "item_id", v.ID, "status", v.Status)
		}
	}
}

// NewInboxCandidatePublisher returns a memory.CandidatePublisher that creates
// pending memory_candidate approval cards in inboxSvc without introducing a
// direct package dependency from bot/memory to bot/inbox's service constructor.
func NewInboxCandidatePublisher(inboxSvc *inbox.Service) memory.CandidatePublisher {
	return &inboxCandidatePublisher{inbox: inboxSvc}
}

type inboxCandidatePublisher struct {
	inbox *inbox.Service
}

// PublishMemoryCandidate implements memory.CandidatePublisher by creating a
// pending memory_candidate Inbox approval card.
func (p *inboxCandidatePublisher) PublishMemoryCandidate(
	ctx context.Context,
	botID string,
	sessionID *string,
	c memory.InferredCandidate,
) error {
	sessID := c.SourceSessionID
	if sessID == nil {
		sessID = sessionID
	}
	conf := c.Confidence
	payloadBytes, err := inbox.MarshalCanonicalJSON(inbox.MemoryCandidatePayload{
		BotID:           botID,
		TopicName:       c.TopicName,
		ProposedDiff:    c.Body,
		Scope:           c.Scope,
		ProjectID:       c.ProjectID,
		MemoryType:      string(c.MemoryType),
		Description:     c.Description,
		Source:          c.Source,
		SourceSessionID: sessID,
		Confidence:      &conf,
	})
	if err != nil {
		return err
	}
	_, err = p.inbox.CreateItem(ctx, inbox.CreateItemInput{
		Kind:      inbox.KindMemoryCandidate,
		BotID:     botID,
		SessionID: sessID,
		Title:     fmt.Sprintf("Review memory candidate: %s", c.TopicName),
		Summary:   c.Description,
		Payload:   json.RawMessage(payloadBytes),
	})
	return err
}
