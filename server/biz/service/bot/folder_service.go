package bot

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// FolderNameMaxLength is the maximum rune length for a BotFolder name.
const FolderNameMaxLength = 64

// FolderService manages single-level sidebar Bot folders, ordering,
// optimistic concurrency, safe dissolution, and bulk mark-read.
type FolderService struct {
	db *dal.DBPair
}

// NewFolderService constructs a FolderService over db.
func NewFolderService(db *dal.DBPair) (*FolderService, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	return &FolderService{db: db}, nil
}

// ListFolders returns all Bot folders ordered by (position ASC, created_at ASC, id ASC).
func (s *FolderService) ListFolders(ctx context.Context) ([]FolderView, error) {
	rows, err := loadOrderedFolders(ctx, s.db.ReaderQuery)
	if err != nil {
		return nil, fmt.Errorf("list bot folders: %w", err)
	}
	out := make([]FolderView, len(rows))
	for i, r := range rows {
		out[i] = folderRowToView(r)
	}
	return out, nil
}

// CreateFolder creates a folder at an optional position and atomically assigns
// the requested active bots into it while compactly renumbering folder positions.
func (s *FolderService) CreateFolder(ctx context.Context, in CreateBotFolderInput) (*FolderView, error) {
	name, err := validateFolderName(in.Name)
	if err != nil {
		return nil, err
	}
	if in.Position != nil && *in.Position < 0 {
		return nil, errno.ValidationError.WithMessage("Folder position must be >= 0.")
	}
	folderID, err := constants.NewPrefixedID(constants.PrefixBotFolder)
	if err != nil {
		return nil, fmt.Errorf("generate folder id: %w", err)
	}
	now := s.db.NowISO()
	uniqueBotIDs := dedupeIDs(in.BotIDs)

	var created *model.BotFolder
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, txErr := loadOrderedFolders(ctx, tx)
		if txErr != nil {
			return nil, txErr
		}
		botsToAssign, txErr := loadActiveBotsExactInTx(ctx, tx, uniqueBotIDs)
		if txErr != nil {
			return nil, txErr
		}

		insertAt := len(existing)
		if in.Position != nil && int(*in.Position) < insertAt {
			insertAt = int(*in.Position)
		}
		folder := &model.BotFolder{
			ID:        folderID,
			Name:      name,
			Position:  int64(insertAt),
			Revision:  1,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := tx.BotFolder.WithContext(ctx).Create(folder); err != nil {
			return nil, err
		}

		reordered := make([]*model.BotFolder, 0, len(existing)+1)
		reordered = append(reordered, existing[:insertAt]...)
		reordered = append(reordered, folder)
		reordered = append(reordered, existing[insertAt:]...)

		shifted, err := renumberFoldersInTx(ctx, tx, reordered, now, folderID)
		if err != nil {
			return nil, err
		}

		events := make([]dal.OutboxEvent, 0, 1+len(shifted)+len(botsToAssign))
		rev := folder.Revision
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_folder",
			Action:   dal.ChangeActionCreated,
			EntityID: folder.ID,
			Scope:    map[string]string{"folder_id": folder.ID},
			Revision: &rev,
			Patch:    folderCreatedPatch{Name: folder.Name, Position: folder.Position},
		})
		events = append(events, folderShiftEvents(shifted, folderID)...)

		botEvents, err := assignBotsToFolderInTx(ctx, tx, botsToAssign, folder.ID, now)
		if err != nil {
			return nil, err
		}
		events = append(events, botEvents...)
		created = folder
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	v := folderRowToView(created)
	return &v, nil
}

// UpdateFolder renames or repositions a folder with optional optimistic locking.
func (s *FolderService) UpdateFolder(ctx context.Context, folderID string, in UpdateBotFolderInput) (*FolderView, error) {
	cleanName, err := validateOptionalFolderUpdate(in)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	var updated *model.BotFolder
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		folder, events, txErr := applyFolderUpdateInTx(ctx, tx, folderID, cleanName, in.Position, in.ExpectedRevision, now)
		if txErr != nil {
			return nil, txErr
		}
		updated = folder
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	v := folderRowToView(updated)
	return &v, nil
}

// ReorderFolders rewrites folder positions according to orderedIDs, keeping any
// omitted folders in their existing relative order at the end.
func (s *FolderService) ReorderFolders(ctx context.Context, orderedIDs []string) ([]FolderView, error) {
	seen, err := checkUniqueFolderIDs(orderedIDs)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	var finalOrder []*model.BotFolder
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, txErr := loadOrderedFolders(ctx, tx)
		if txErr != nil {
			return nil, txErr
		}
		reordered, txErr := buildReorderedFolders(existing, orderedIDs, seen)
		if txErr != nil {
			return nil, txErr
		}
		shifted, txErr := renumberFoldersInTx(ctx, tx, reordered, now, "")
		if txErr != nil {
			return nil, txErr
		}
		finalOrder = reordered
		return folderShiftEvents(shifted, ""), nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]FolderView, len(finalOrder))
	for i, r := range finalOrder {
		out[i] = folderRowToView(r)
	}
	return out, nil
}

// DeleteFolder safely dissolves a folder by releasing all member bots (setting
// folder_id=NULL, folder_position=0) and never deleting any Bot.
func (s *FolderService) DeleteFolder(ctx context.Context, folderID string) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(folderID)).First(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", folderID))
			}
			return nil, err
		}
		affectedBots, err := tx.Bot.WithContext(ctx).Where(tx.Bot.FolderID.Eq(folderID)).Find()
		if err != nil {
			return nil, err
		}
		if _, err := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(folderID)).Delete(); err != nil {
			return nil, err
		}

		events := make([]dal.OutboxEvent, 0, len(affectedBots)+2)
		for _, b := range affectedBots {
			nextRev := b.Revision + 1
			if _, err := tx.Bot.WithContext(ctx).
				Where(tx.Bot.ID.Eq(b.ID)).
				UpdateSimple(
					tx.Bot.FolderID.Null(),
					tx.Bot.FolderPosition.Value(0),
					tx.Bot.Revision.Value(nextRev),
					tx.Bot.UpdatedAt.Value(now),
				); err != nil {
				return nil, err
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot",
				Action:   dal.ChangeActionUpdated,
				EntityID: b.ID,
				Scope:    map[string]string{"bot_id": b.ID},
				Revision: &nextRev,
				Patch:    botFolderReleasePatch{FolderID: nil, FolderPosition: 0},
			})
		}

		remaining, err := loadOrderedFolders(ctx, tx)
		if err != nil {
			return nil, err
		}
		shifted, err := renumberFoldersInTx(ctx, tx, remaining, now, "")
		if err != nil {
			return nil, err
		}
		events = append(events, folderShiftEvents(shifted, "")...)
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_folder",
			Action:   dal.ChangeActionDeleted,
			EntityID: folderID,
			Scope:    map[string]string{"folder_id": folderID},
		})
		return events, nil
	})
}

// MarkAllRead marks all unread non-ephemeral sessions belonging to unarchived
// bots in folderID as read.
func (s *FolderService) MarkAllRead(ctx context.Context, folderID string) (*MarkBotFolderReadResult, error) {
	now := s.db.NowISO()
	marked := 0
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		folder, err := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(folderID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", folderID))
			}
			return nil, err
		}
		bots, err := tx.Bot.WithContext(ctx).
			Select(tx.Bot.ID).
			Where(tx.Bot.FolderID.Eq(folderID), tx.Bot.ArchivedAt.IsNull()).
			Find()
		if err != nil || len(bots) == 0 {
			return nil, err
		}
		botIDs := make([]string, len(bots))
		for i, b := range bots {
			botIDs[i] = b.ID
		}
		unread, err := tx.Session.WithContext(ctx).
			Where(
				tx.Session.BotID.In(botIDs...),
				tx.Session.ArchivedAt.IsNull(),
				tx.Session.Ephemeral.Eq(0),
				tx.Session.LatestSeq.GtCol(tx.Session.LastReadSeq),
			).
			Find()
		if err != nil || len(unread) == 0 {
			return nil, err
		}
		events := make([]dal.OutboxEvent, 0, len(unread)+1)
		for _, sess := range unread {
			nextRev := sess.Revision + 1
			if _, err := tx.Session.WithContext(ctx).
				Where(tx.Session.ID.Eq(sess.ID)).
				UpdateSimple(
					tx.Session.LastReadSeq.Value(sess.LatestSeq),
					tx.Session.Revision.Value(nextRev),
					tx.Session.UpdatedAt.Value(now),
				); err != nil {
				return nil, err
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "session",
				Action:   dal.ChangeActionUpdated,
				EntityID: sess.ID,
				Scope:    map[string]string{"bot_id": sess.BotID, "session_id": sess.ID},
				Revision: &nextRev,
				Patch:    sessionMarkReadPatch{LastReadSeq: sess.LatestSeq, UnreadCount: 0},
			})
		}
		marked = len(unread)
		fRev := folder.Revision
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_folder",
			Action:   dal.ChangeActionUpdated,
			EntityID: folderID,
			Scope:    map[string]string{"folder_id": folderID},
			Revision: &fRev,
			Patch:    folderMarkReadPatch{MarkedSessionCount: marked},
		})
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	return &MarkBotFolderReadResult{FolderID: folderID, MarkedSessionCount: marked}, nil
}
