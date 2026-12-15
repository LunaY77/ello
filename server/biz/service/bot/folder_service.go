package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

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

func validateFolderName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(trimmed)
	if n < 1 || n > FolderNameMaxLength {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Folder name length must be between 1 and %d characters.", FolderNameMaxLength),
		)
	}
	return trimmed, nil
}

func folderRowToView(r *model.BotFolder) FolderView {
	return FolderView{
		ID:        r.ID,
		Name:      r.Name,
		Position:  r.Position,
		Revision:  r.Revision,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func loadOrderedFolders(ctx context.Context, q *query.Query) ([]*model.BotFolder, error) {
	return q.BotFolder.WithContext(ctx).
		Order(q.BotFolder.Position.Asc(), q.BotFolder.CreatedAt.Asc(), q.BotFolder.ID.Asc()).
		Find()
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
			Patch:    map[string]any{"name": folder.Name, "position": folder.Position},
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

func validateOptionalFolderUpdate(in UpdateBotFolderInput) (*string, error) {
	var cleanName *string
	if in.Name != nil {
		n, err := validateFolderName(*in.Name)
		if err != nil {
			return nil, err
		}
		cleanName = &n
	}
	if in.Position != nil && *in.Position < 0 {
		return nil, errno.ValidationError.WithMessage("Folder position must be >= 0.")
	}
	return cleanName, nil
}

func applyFolderUpdateInTx(
	ctx context.Context,
	tx *query.Query,
	folderID string,
	cleanName *string,
	targetPos *int64,
	expectedRev *int64,
	now string,
) (*model.BotFolder, []dal.OutboxEvent, error) {
	folder, err := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(folderID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", folderID))
		}
		return nil, nil, err
	}
	if expectedRev != nil && folder.Revision != *expectedRev {
		return nil, nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Bot folder %q revision mismatch: expected %d, current %d.", folderID, *expectedRev, folder.Revision),
		)
	}
	patch := make(map[string]any)
	if cleanName != nil && *cleanName != folder.Name {
		folder.Name = *cleanName
		patch["name"] = *cleanName
	}
	var shifted []*model.BotFolder
	if targetPos != nil {
		shifted, err = repositionFolderInTx(ctx, tx, folder, int(*targetPos), now)
		if err != nil {
			return nil, nil, err
		}
		if folderInSlice(shifted, folderID) {
			patch["position"] = folder.Position
		}
	}
	events, err := persistFolderUpdatePatchInTx(ctx, tx, folder, patch, shifted, now)
	return folder, events, err
}

func folderInSlice(rows []*model.BotFolder, id string) bool {
	for _, r := range rows {
		if r.ID == id {
			return true
		}
	}
	return false
}

func persistFolderUpdatePatchInTx(
	ctx context.Context,
	tx *query.Query,
	folder *model.BotFolder,
	patch map[string]any,
	shifted []*model.BotFolder,
	now string,
) ([]dal.OutboxEvent, error) {
	var events []dal.OutboxEvent
	if len(patch) > 0 {
		folder.Revision++
		folder.UpdatedAt = now
		if _, err := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(folder.ID)).Updates(map[string]any{
			"name":       folder.Name,
			"position":   folder.Position,
			"revision":   folder.Revision,
			"updated_at": now,
		}); err != nil {
			return nil, err
		}
		rev := folder.Revision
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_folder",
			Action:   dal.ChangeActionUpdated,
			EntityID: folder.ID,
			Scope:    map[string]string{"folder_id": folder.ID},
			Revision: &rev,
			Patch:    patch,
		})
	}
	events = append(events, folderShiftEvents(shifted, folder.ID)...)
	return events, nil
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

func checkUniqueFolderIDs(orderedIDs []string) (map[string]struct{}, error) {
	seen := make(map[string]struct{}, len(orderedIDs))
	for _, fid := range orderedIDs {
		if _, dup := seen[fid]; dup {
			return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Duplicate folder id %q in ordered_ids.", fid))
		}
		seen[fid] = struct{}{}
	}
	return seen, nil
}

func buildReorderedFolders(existing []*model.BotFolder, orderedIDs []string, seen map[string]struct{}) ([]*model.BotFolder, error) {
	byID := make(map[string]*model.BotFolder, len(existing))
	for _, r := range existing {
		byID[r.ID] = r
	}
	reordered := make([]*model.BotFolder, 0, len(existing))
	for _, fid := range orderedIDs {
		r, ok := byID[fid]
		if !ok {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot folder %q was not found.", fid))
		}
		reordered = append(reordered, r)
	}
	for _, r := range existing {
		if _, ok := seen[r.ID]; !ok {
			reordered = append(reordered, r)
		}
	}
	return reordered, nil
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
			if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(b.ID)).Updates(map[string]any{
				"folder_id":       nil,
				"folder_position": int64(0),
				"revision":        nextRev,
				"updated_at":      now,
			}); err != nil {
				return nil, err
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "bot",
				Action:   dal.ChangeActionUpdated,
				EntityID: b.ID,
				Scope:    map[string]string{"bot_id": b.ID},
				Revision: &nextRev,
				Patch:    map[string]any{"folder_id": nil, "folder_position": 0},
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
			if _, err := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sess.ID)).Updates(map[string]any{
				"last_read_seq": sess.LatestSeq,
				"revision":      nextRev,
				"updated_at":    now,
			}); err != nil {
				return nil, err
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "session",
				Action:   dal.ChangeActionUpdated,
				EntityID: sess.ID,
				Scope:    map[string]string{"bot_id": sess.BotID, "session_id": sess.ID},
				Revision: &nextRev,
				Patch:    map[string]any{"last_read_seq": sess.LatestSeq, "unread_count": 0},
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
			Patch:    map[string]any{"marked_session_count": marked},
		})
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	return &MarkBotFolderReadResult{FolderID: folderID, MarkedSessionCount: marked}, nil
}

func loadActiveBotsExactInTx(ctx context.Context, tx *query.Query, botIDs []string) ([]*model.Bot, error) {
	if len(botIDs) == 0 {
		return nil, nil
	}
	rows, err := tx.Bot.WithContext(ctx).
		Where(tx.Bot.ID.In(botIDs...), tx.Bot.ArchivedAt.IsNull()).
		Find()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*model.Bot, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	ordered := make([]*model.Bot, 0, len(botIDs))
	for _, bid := range botIDs {
		r, ok := byID[bid]
		if !ok {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Active bot %q was not found.", bid))
		}
		ordered = append(ordered, r)
	}
	return ordered, nil
}

func assignBotsToFolderInTx(
	ctx context.Context,
	tx *query.Query,
	bots []*model.Bot,
	folderID, now string,
) ([]dal.OutboxEvent, error) {
	events := make([]dal.OutboxEvent, 0, len(bots))
	for idx, b := range bots {
		nextRev := b.Revision + 1
		pos := int64(idx)
		if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(b.ID)).Updates(map[string]any{
			"folder_id":       folderID,
			"folder_position": pos,
			"revision":        nextRev,
			"updated_at":      now,
		}); err != nil {
			return nil, err
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: b.ID,
			Scope:    map[string]string{"bot_id": b.ID},
			Revision: &nextRev,
			Patch:    map[string]any{"folder_id": folderID, "folder_position": pos},
		})
	}
	return events, nil
}

func repositionFolderInTx(
	ctx context.Context,
	tx *query.Query,
	folder *model.BotFolder,
	targetPos int,
	now string,
) ([]*model.BotFolder, error) {
	ordered, err := loadOrderedFolders(ctx, tx)
	if err != nil {
		return nil, err
	}
	others := make([]*model.BotFolder, 0, len(ordered))
	for _, r := range ordered {
		if r.ID != folder.ID {
			others = append(others, r)
		}
	}
	if targetPos > len(others) {
		targetPos = len(others)
	}
	reordered := make([]*model.BotFolder, 0, len(ordered))
	reordered = append(reordered, others[:targetPos]...)
	reordered = append(reordered, folder)
	reordered = append(reordered, others[targetPos:]...)
	return renumberFoldersInTx(ctx, tx, reordered, now, folder.ID)
}

func renumberFoldersInTx(
	ctx context.Context,
	tx *query.Query,
	ordered []*model.BotFolder,
	now, skipRevisionID string,
) ([]*model.BotFolder, error) {
	var changed []*model.BotFolder
	for idx, r := range ordered {
		pos := int64(idx)
		if r.Position == pos {
			continue
		}
		r.Position = pos
		r.UpdatedAt = now
		if r.ID != skipRevisionID {
			r.Revision++
		}
		if _, err := tx.BotFolder.WithContext(ctx).Where(tx.BotFolder.ID.Eq(r.ID)).Updates(map[string]any{
			"position":   r.Position,
			"revision":   r.Revision,
			"updated_at": now,
		}); err != nil {
			return nil, err
		}
		changed = append(changed, r)
	}
	return changed, nil
}

func folderShiftEvents(shifted []*model.BotFolder, skipID string) []dal.OutboxEvent {
	var events []dal.OutboxEvent
	for _, r := range shifted {
		if r.ID == skipID {
			continue
		}
		rev := r.Revision
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_folder",
			Action:   dal.ChangeActionUpdated,
			EntityID: r.ID,
			Scope:    map[string]string{"folder_id": r.ID},
			Revision: &rev,
			Patch:    map[string]any{"position": r.Position},
		})
	}
	return events
}
