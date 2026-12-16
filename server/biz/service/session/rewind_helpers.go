package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func setActiveBranchNodesTx(ctx context.Context, tx *query.Query, sessionID string, activeIDs []string) error {
	if _, uErr := tx.SessionNode.WithContext(ctx).
		Where(tx.SessionNode.SessionID.Eq(sessionID)).
		Update(tx.SessionNode.IsOnActiveBranch, 0); uErr != nil {
		return fmt.Errorf("clear active branch flags for restore: %w", uErr)
	}
	if len(activeIDs) == 0 {
		return nil
	}
	if _, uErr := tx.SessionNode.WithContext(ctx).
		Where(tx.SessionNode.SessionID.Eq(sessionID), tx.SessionNode.NodeID.In(activeIDs...)).
		Update(tx.SessionNode.IsOnActiveBranch, 1); uErr != nil {
		return fmt.Errorf("restore active branch flags: %w", uErr)
	}
	return nil
}

func (s *Service) requireActiveNode(ctx context.Context, sessionID, nodeID string) (*model.SessionNode, error) {
	sn := s.db.ReaderQuery.SessionNode
	node, err := sn.WithContext(ctx).Where(sn.NodeID.Eq(nodeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Node %q is not on the active branch of session %q.", nodeID, sessionID))
		}
		return nil, fmt.Errorf("load session node %q: %w", nodeID, err)
	}
	if node.SessionID != sessionID || node.IsOnActiveBranch == 0 {
		return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Node %q is not on the active branch of session %q.", nodeID, sessionID))
	}
	return node, nil
}

func (s *Service) requireRewindRow(ctx context.Context, sessionID, rewindID string) (*model.SessionRewind, error) {
	sr := s.db.ReaderQuery.SessionRewind
	row, err := sr.WithContext(ctx).Where(sr.RewindID.Eq(rewindID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session rewind %q not found.", rewindID))
		}
		return nil, fmt.Errorf("load session_rewind %q: %w", rewindID, err)
	}
	if row.SessionID != sessionID {
		return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session rewind %q not found in session %q.", rewindID, sessionID))
	}
	return row, nil
}

func (s *Service) revertWorkspaceForRewind(ctx context.Context, sessRow *model.Session, targetNode *model.SessionNode) (*string, error) {
	if targetNode.GitCheckpointRef == nil || *targetNode.GitCheckpointRef == "" {
		return nil, errno.InvalidRequest.WithMessage(fmt.Sprintf("Node %q has no recorded git checkpoint to revert files.", targetNode.NodeID))
	}
	if sessRow.WorktreeID == nil || s.gitCheckpoint == nil {
		return nil, errno.InvalidRequest.WithMessage("File rollback requires a worktree-bound session with GitCheckpointPort configured.")
	}
	wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q not found.", *sessRow.WorktreeID))
		}
		return nil, fmt.Errorf("load worktree for rewind: %w", err)
	}
	preRef, err := s.gitCheckpoint.CreateCheckpoint(ctx, wt.Path, fmt.Sprintf("pre-rewind:%s:%s", sessRow.ID, targetNode.NodeID))
	if err != nil {
		return nil, fmt.Errorf("create pre-rewind git checkpoint: %w", err)
	}
	if err := s.gitCheckpoint.RestoreCheckpoint(ctx, wt.Path, *targetNode.GitCheckpointRef); err != nil {
		return nil, fmt.Errorf("restore target git checkpoint %q: %w", *targetNode.GitCheckpointRef, err)
	}
	return &preRef, nil
}

func (s *Service) listActiveNodesFromSeq(ctx context.Context, sessionID string, minSeq int64) ([]*model.SessionNode, error) {
	sn := s.db.ReaderQuery.SessionNode
	return sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID), sn.IsOnActiveBranch.Eq(1), sn.Seq.Gte(minSeq)).
		Order(sn.Seq.Asc()).
		Find()
}

func (s *Service) requiresHarnessResetOnRewind(sessRow *model.Session) bool {
	if sessRow.HarnessRef == nil || *sessRow.HarnessRef == "" || sessRow.HarnessRefStale != 0 {
		return false
	}
	if s.runner == nil {
		return true
	}
	return !s.runner.Capabilities(NormalizeHarnessID(sessRow.HarnessID)).NativeRewindAnyNode
}

func (s *Service) extractPrefillFromNode(ctx context.Context, sessionID string, targetNode *model.SessionNode) (string, []json.RawMessage, []json.RawMessage) {
	recs, err := s.journal.Store().ReadNodes(ctx, sessionID, []*model.SessionNode{targetNode})
	if err != nil || len(recs) == 0 || recs[0] == nil || recs[0].Kind != journal.KindItem {
		return "", []json.RawMessage{}, []json.RawMessage{}
	}
	var payload storedRewindItemEnvelope
	if err := json.Unmarshal(recs[0].Data, &payload); err != nil || payload.Item == nil {
		return "", []json.RawMessage{}, []json.RawMessage{}
	}
	text := strings.TrimSpace(extractContentText(payload.Item.Content))
	if payload.Meta.Metadata == nil {
		return text, []json.RawMessage{}, []json.RawMessage{}
	}
	segs := extractRawJSONObjectSlice(payload.Meta.Metadata.Segments)
	atts := extractImageRawParts(payload.Meta.Metadata.Parts)
	return text, segs, atts
}

func extractRawJSONObjectSlice(raw json.RawMessage) []json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return []json.RawMessage{}
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return []json.RawMessage{}
	}
	out := make([]json.RawMessage, 0, len(items))
	for _, elem := range items {
		elemTrimmed := bytes.TrimSpace(elem)
		if len(elemTrimmed) > 0 && elemTrimmed[0] == '{' {
			out = append(out, cloneRawJSON(elemTrimmed))
		}
	}
	return out
}

func extractImageRawParts(raw json.RawMessage) []json.RawMessage {
	parts := extractRawJSONObjectSlice(raw)
	out := make([]json.RawMessage, 0)
	for _, p := range parts {
		if partTypeOfRaw(p) == "input_image" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Service) ignorePendingInboxForRewind(ctx context.Context, sessionID string, runIDs []string, createdAtGte string) {
	now := s.db.NowISO()
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ib := tx.InboxItem
		q := ib.WithContext(ctx).Where(ib.SessionID.Eq(sessionID), ib.State.Eq("pending"))
		if len(runIDs) > 0 {
			q = q.Where(ib.RunID.In(runIDs...))
		} else if createdAtGte != "" {
			q = q.Where(ib.CreatedAt.Gte(createdAtGte))
		}
		_, err := q.UpdateSimple(
			ib.State.Value("ignored"),
			ib.ResolvedAt.Value(now),
		)
		return nil, err
	})
}
