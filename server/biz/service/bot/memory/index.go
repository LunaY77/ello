package memory

import (
	"context"
)

// IndexDocument represents a Bot's read-only derived MEMORY.md document and
// 16-hex SHA-256 strong ETag. MEMORY.md is strictly derived from active topic
// files under bots/<bot_id>/memory/*.md and cannot be edited directly.
type IndexDocument struct {
	BotID     string `json:"bot_id"`
	Content   string `json:"content"`
	ETag      string `json:"etag"`
	UpdatedAt string `json:"updated_at"`
}

// ReadMemoryIndex reads a Bot's derived top-level MEMORY.md document and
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
