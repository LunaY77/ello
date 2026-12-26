package memory

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MaxMemoryIndexBytes enforces the 256 KiB single-file limit for Bot MEMORY.md
// index writes so prompt assembly stays bounded and predictable.
const MaxMemoryIndexBytes = 256 * 1024

// IndexDocument represents a Bot's authoritative MEMORY.md content and
// 16-hex SHA-256 strong ETag.
type IndexDocument struct {
	BotID     string `json:"bot_id"`
	Content   string `json:"content"`
	ETag      string `json:"etag"`
	UpdatedAt string `json:"updated_at"`
}

// ReadMemoryIndex reads a Bot's authoritative top-level MEMORY.md document and
// 16-hex strong ETag strictly through the Bot's os.OpenRoot sandbox.
func (s *Service) ReadMemoryIndex(ctx context.Context, botID string) (*IndexDocument, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	raw, updatedAt, exists, err := s.sandbox.ReadRegularFile(rootRel + "/" + MemoryIndexFilename)
	if err != nil {
		return nil, err
	}
	if !exists {
		return &IndexDocument{
			BotID:     botID,
			Content:   "",
			ETag:      ComputeETag(nil),
			UpdatedAt: botRow.UpdatedAt,
		}, nil
	}
	return &IndexDocument{
		BotID:     botID,
		Content:   string(raw),
		ETag:      ComputeETag(raw),
		UpdatedAt: updatedAt,
	}, nil
}

// WriteMemoryIndex atomically updates a Bot's authoritative top-level MEMORY.md
// under per-Bot keylock serialization and strong ETag optimistic locking
// (HTTP 409 ETAG_CONFLICT on mismatch).
func (s *Service) WriteMemoryIndex(
	ctx context.Context,
	botID, content, expectedETag string,
) (*IndexDocument, error) {
	if len(content) > MaxMemoryIndexBytes {
		return nil, errno.PayloadTooLarge.WithMessage(
			fmt.Sprintf("MEMORY.md exceeds maximum size of %d bytes.", MaxMemoryIndexBytes),
		)
	}
	if strings.TrimSpace(expectedETag) == "" {
		return nil, errno.ValidationError.WithMessage("expected_etag is required.")
	}
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("bot:" + botID)
	defer unlock()

	topRel := rootRel + "/" + MemoryIndexFilename

	currentBytes, _, _, err := s.sandbox.ReadRegularFile(topRel)
	if err != nil {
		return nil, err
	}
	currentETag := ComputeETag(currentBytes)
	if currentETag != expectedETag {
		return nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("MEMORY.md ETag mismatch: expected %q, current %q.", expectedETag, currentETag),
		).WithDetails(map[string]string{
			"expected_etag": expectedETag,
			"current_etag":  currentETag,
		})
	}

	newBytes := []byte(content)
	updatedAt, err := s.sandbox.WriteFileAtomic(topRel, newBytes)
	if err != nil {
		return nil, err
	}
	etag := ComputeETag(newBytes)
	s.emitMemoryChange(ctx, "ello://bots/"+botID+"/memory-index", dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    "MEMORY.md",
		URI:      "ello://bots/" + botID + "/memory-index",
		Revision: etag,
	})
	return &IndexDocument{
		BotID:     botID,
		Content:   content,
		ETag:      etag,
		UpdatedAt: updatedAt,
	}, nil
}
