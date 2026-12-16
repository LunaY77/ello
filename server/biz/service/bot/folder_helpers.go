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
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
	var patch folderUpdatePatch
	if cleanName != nil && *cleanName != folder.Name {
		folder.Name = *cleanName
		patch.hasName = true
		patch.name = *cleanName
	}
	var shifted []*model.BotFolder
	if targetPos != nil {
		shifted, err = repositionFolderInTx(ctx, tx, folder, int(*targetPos), now)
		if err != nil {
			return nil, nil, err
		}
		if folderInSlice(shifted, folderID) {
			patch.hasPosition = true
			patch.position = folder.Position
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
	patch folderUpdatePatch,
	shifted []*model.BotFolder,
	now string,
) ([]dal.OutboxEvent, error) {
	var events []dal.OutboxEvent
	if !patch.isEmpty() {
		folder.Revision++
		folder.UpdatedAt = now
		if _, err := tx.BotFolder.WithContext(ctx).
			Where(tx.BotFolder.ID.Eq(folder.ID)).
			UpdateSimple(
				tx.BotFolder.Name.Value(folder.Name),
				tx.BotFolder.Position.Value(folder.Position),
				tx.BotFolder.Revision.Value(folder.Revision),
				tx.BotFolder.UpdatedAt.Value(now),
			); err != nil {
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
		if _, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(b.ID)).
			UpdateSimple(
				tx.Bot.FolderID.Value(folderID),
				tx.Bot.FolderPosition.Value(pos),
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
			Patch:    botFolderAssignPatch{FolderID: folderID, FolderPosition: pos},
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
		if _, err := tx.BotFolder.WithContext(ctx).
			Where(tx.BotFolder.ID.Eq(r.ID)).
			UpdateSimple(
				tx.BotFolder.Position.Value(r.Position),
				tx.BotFolder.Revision.Value(r.Revision),
				tx.BotFolder.UpdatedAt.Value(now),
			); err != nil {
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
			Patch:    folderPositionPatch{Position: r.Position},
		})
	}
	return events
}
