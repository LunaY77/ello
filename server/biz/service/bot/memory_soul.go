package bot

import (
	"context"
	"fmt"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// EnsureBotLayout creates $ELLO_HOME/bots/<bot_id>/{memory,memory/inferred,snapshots,workspace}
// and initializes missing SOUL.md / MEMORY.md strictly inside os.OpenRoot, returning the SOUL ETag.
func (s *MemoryService) EnsureBotLayout(ctx context.Context, botID, initialSoul string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return "", err
	}
	for _, dir := range []string{
		rootRel + "/memory/inferred",
		rootRel + "/snapshots",
		rootRel + "/workspace",
	} {
		if err := s.sandbox.ensureDir(dir); err != nil {
			return "", err
		}
	}

	soulRel := rootRel + "/" + SoulFilename
	existingSoul, _, soulExists, err := s.sandbox.readRegularFile(soulRel)
	if err != nil {
		return "", err
	}
	var soulETag string
	if !soulExists {
		soulBytes := []byte(initialSoul)
		if _, err := s.sandbox.writeFileAtomic(soulRel, soulBytes); err != nil {
			return "", err
		}
		soulETag = ComputeETag(soulBytes)
	} else {
		soulETag = ComputeETag(existingSoul)
	}

	indexRel := rootRel + "/" + MemoryIndexFilename
	_, _, indexExists, err := s.sandbox.readRegularFile(indexRel)
	if err != nil {
		return "", err
	}
	if !indexExists {
		if _, err := s.sandbox.writeFileAtomic(indexRel, []byte(DefaultMemoryIndexContent)); err != nil {
			return "", err
		}
	}
	return soulETag, nil
}

// ReadSoul reads a Bot's SOUL.md document and 16-hex strong ETag through os.OpenRoot.
func (s *MemoryService) ReadSoul(ctx context.Context, botID string) (*SoulDocument, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	raw, updatedAt, exists, err := s.sandbox.readRegularFile(rootRel + "/" + SoulFilename)
	if err != nil {
		return nil, err
	}
	if !exists {
		emptyETag := ComputeETag(nil)
		return &SoulDocument{
			BotID:     botID,
			Content:   "",
			ETag:      emptyETag,
			Revision:  emptyETag,
			UpdatedAt: botRow.UpdatedAt,
		}, nil
	}
	etag := ComputeETag(raw)
	return &SoulDocument{
		BotID:     botID,
		Content:   string(raw),
		ETag:      etag,
		Revision:  etag,
		UpdatedAt: updatedAt,
	}, nil
}

// WriteSoul atomically updates SOUL.md under strong ETag optimistic locking
// (returning errno.EtagConflict 409 on mismatch) and updates bots.soul_revision.
func (s *MemoryService) WriteSoul(ctx context.Context, botID, content, expectedETag string) (*SoulDocument, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}

	mu := s.botLock(botID)
	mu.Lock()
	newETag, updatedAt, changed, writeErr := s.writeSoulLocked(rootRel, content, expectedETag)
	mu.Unlock()
	if writeErr != nil {
		return nil, writeErr
	}

	if changed || botRow.SoulRevision != newETag {
		now := s.db.NowISO()
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			cur, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
			if err != nil {
				return nil, err
			}
			nextRev := cur.Revision + 1
			if _, err := tx.Bot.WithContext(ctx).
				Where(tx.Bot.ID.Eq(botID)).
				UpdateSimple(
					tx.Bot.SoulRevision.Value(newETag),
					tx.Bot.Revision.Value(nextRev),
					tx.Bot.UpdatedAt.Value(now),
				); err != nil {
				return nil, err
			}
			return []dal.OutboxEvent{{
				Entity:   "bot",
				Action:   dal.ChangeActionUpdated,
				EntityID: botID,
				Scope:    map[string]string{"bot_id": botID},
				Revision: &nextRev,
				Patch:    botSoulPatch{SoulRevision: newETag, ETag: newETag},
			}}, nil
		}); err != nil {
			return nil, err
		}
	}

	return &SoulDocument{
		BotID:     botID,
		Content:   content,
		ETag:      newETag,
		Revision:  newETag,
		UpdatedAt: updatedAt,
	}, nil
}

func (s *MemoryService) writeSoulLocked(rootRel, content, expectedETag string) (newETag, updatedAt string, changed bool, err error) {
	soulRel := rootRel + "/" + SoulFilename
	currentBytes, currentUpdatedAt, exists, err := s.sandbox.readRegularFile(soulRel)
	if err != nil {
		return "", "", false, err
	}
	currentETag := ComputeETag(currentBytes)
	if currentETag != expectedETag {
		return "", "", false, errno.EtagConflict.WithMessage(
			fmt.Sprintf("SOUL.md ETag mismatch: expected %q, current %q.", expectedETag, currentETag),
		).WithDetails(map[string]string{
			"expected_etag": expectedETag,
			"current_etag":  currentETag,
		})
	}
	newBytes := []byte(content)
	newETag = ComputeETag(newBytes)
	if exists && string(newBytes) == string(currentBytes) {
		return newETag, currentUpdatedAt, false, nil
	}
	updatedAt, err = s.sandbox.writeFileAtomic(soulRel, newBytes)
	if err != nil {
		return "", "", false, err
	}
	return newETag, updatedAt, true, nil
}
