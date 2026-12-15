package session

import (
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
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// RewindSession executes dual-mode non-destructive DAG rewind under the
// session lock, preserving all JSONL bytes on disk and optionally reverting
// worktree files to target_node.git_checkpoint_ref.
func (s *Service) RewindSession(ctx context.Context, sessionID string, req RewindRequest) (*RewindResponse, error) {
	if strings.TrimSpace(req.BeforeNodeID) == "" {
		return nil, errno.ValidationError.WithMessage("before_node_id is required.")
	}
	mu := s.scheduler.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()
	return s.rewindSessionLocked(ctx, sessionID, req)
}

func (s *Service) rewindSessionLocked(ctx context.Context, sessionID string, req RewindRequest) (*RewindResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.scheduler.assertNoActiveRun(ctx, sessionID); err != nil {
		return nil, err
	}
	targetNode, err := s.requireActiveNode(ctx, sessionID, req.BeforeNodeID)
	if err != nil {
		return nil, err
	}

	var preRewindGitRef *string
	if req.RevertFiles {
		ref, gErr := s.revertWorkspaceForRewind(ctx, sessRow, targetNode)
		if gErr != nil {
			return nil, gErr
		}
		preRewindGitRef = ref
	}

	prefillText, prefillSegs, prefillAtts := s.extractPrefillFromNode(ctx, sessionID, targetNode)
	discardedIDs, discardedRuns, prevHead, err := s.collectRewindDiscardSet(ctx, sessRow, targetNode)
	if err != nil {
		return nil, err
	}
	newHead := cloneStringPtr(targetNode.ParentNodeID)
	rewindID := constants.MustNewPrefixedID(constants.PrefixSessionRewind)
	harnessReset := s.requiresHarnessResetOnRewind(sessRow)

	if _, err := s.journal.AppendControlRecord(ctx, sessionID, journal.KindRewindApplied, nil, map[string]any{
		"rewind_id":          rewindID,
		"before_node_id":     targetNode.NodeID,
		"prev_head_node_id":  prevHead,
		"new_head_node_id":   newHead,
		"discarded_count":    len(discardedIDs),
		"revert_files":       req.RevertFiles,
		"pre_rewind_git_ref": preRewindGitRef,
	}); err != nil {
		return nil, err
	}
	if err := s.commitRewindTx(ctx, sessRow, rewindID, prevHead, newHead, discardedIDs, prefillText, preRewindGitRef, !req.RevertFiles, harnessReset); err != nil {
		return nil, err
	}

	_, _ = s.scheduler.CancelPendingQueueLocked(ctx, sessionID)
	s.ignorePendingInboxForRewind(ctx, sessionID, discardedRuns, targetNode.CreatedAt)

	return &RewindResponse{
		RewindID:                    rewindID,
		NewHeadNodeID:               newHead,
		DiscardedCount:              int64(len(discardedIDs)),
		PrefillText:                 prefillText,
		PrefillAttachments:          prefillAtts,
		PrefillSegments:             prefillSegs,
		DiskChangesKept:             !req.RevertFiles,
		HarnessContextResetRequired: harnessReset,
	}, nil
}

func (s *Service) collectRewindDiscardSet(ctx context.Context, sessRow *model.Session, targetNode *model.SessionNode) ([]string, []string, string, error) {
	discardedNodes, err := s.listActiveNodesFromSeq(ctx, sessRow.ID, targetNode.Seq)
	if err != nil {
		return nil, nil, "", err
	}
	ids := make([]string, 0, len(discardedNodes))
	runSet := make(map[string]struct{})
	for _, n := range discardedNodes {
		ids = append(ids, n.NodeID)
		if n.RunID != nil && *n.RunID != "" {
			runSet[*n.RunID] = struct{}{}
		}
	}
	prevHead := ""
	if sessRow.ActiveHeadNodeID != nil {
		prevHead = *sessRow.ActiveHeadNodeID
	} else if len(discardedNodes) > 0 {
		prevHead = discardedNodes[len(discardedNodes)-1].NodeID
	}
	return ids, mapKeys(runSet), prevHead, nil
}

func (s *Service) commitRewindTx(
	ctx context.Context,
	sessRow *model.Session,
	rewindID, prevHead string,
	newHead *string,
	discardedIDs []string,
	prefillText string,
	preRewindGitRef *string,
	diskKept, harnessReset bool,
) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if len(discardedIDs) > 0 {
			if _, uErr := tx.SessionNode.WithContext(ctx).
				Where(tx.SessionNode.SessionID.Eq(sessRow.ID), tx.SessionNode.NodeID.In(discardedIDs...)).
				Update(tx.SessionNode.IsOnActiveBranch, 0); uErr != nil {
				return nil, fmt.Errorf("deactivate rewound nodes: %w", uErr)
			}
		}
		rwRow := &model.SessionRewind{
			RewindID:         rewindID,
			SessionID:        sessRow.ID,
			PrevHeadNodeID:   prevHead,
			NewHeadNodeID:    newHead,
			PrevHarnessRef:   cloneStringPtr(sessRow.HarnessRef),
			DiscardedCount:   int64(len(discardedIDs)),
			PrefillText:      prefillText,
			GitCheckpointRef: preRewindGitRef,
			CreatedAt:        now,
		}
		if cErr := tx.SessionRewind.WithContext(ctx).Create(rwRow); cErr != nil {
			return nil, fmt.Errorf("insert session_rewind %q: %w", rewindID, cErr)
		}
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session for rewind: %w", lErr)
		}
		updates := map[string]any{
			"active_head_node_id": newHead,
			"revision":            live.Revision + 1,
			"updated_at":          now,
		}
		if harnessReset {
			updates["harness_ref_stale"] = int64(1)
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).Updates(updates); uErr != nil {
			return nil, fmt.Errorf("update session head after rewind: %w", uErr)
		}
		rev := live.Revision + 1
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionStateChanged,
			EntityID: sessRow.ID,
			Scope:    map[string]any{"bot_id": live.BotID, "session_id": sessRow.ID},
			Revision: &rev,
			Patch: map[string]any{
				"rewind_id":         rewindID,
				"new_head_node_id":  newHead,
				"disk_changes_kept": diskKept,
			},
		}}, nil
	})
}

// RestoreSession atomically restores the active DAG head, harness_ref, and
// optional workspace git checkpoint strictly by rewind_id.
func (s *Service) RestoreSession(ctx context.Context, sessionID string, req RestoreRequest) (*RestoreResponse, error) {
	if strings.TrimSpace(req.RewindID) == "" {
		return nil, errno.ValidationError.WithMessage("rewind_id is required.")
	}
	mu := s.scheduler.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()
	return s.restoreSessionLocked(ctx, sessionID, req)
}

func (s *Service) restoreSessionLocked(ctx context.Context, sessionID string, req RestoreRequest) (*RestoreResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.scheduler.assertNoActiveRun(ctx, sessionID); err != nil {
		return nil, err
	}
	rwRow, err := s.requireRewindRow(ctx, sessionID, req.RewindID)
	if err != nil {
		return nil, err
	}
	if rwRow.RestoredAt != nil {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Rewind %q has already been restored.", req.RewindID))
	}

	filesRestored, err := s.maybeRestoreGitCheckpoint(ctx, sessRow, rwRow)
	if err != nil {
		return nil, err
	}
	prevHead := rwRow.PrevHeadNodeID
	activeIDs, err := s.loadChainNodeIDs(ctx, sessionID, prevHead)
	if err != nil {
		return nil, err
	}
	if _, err := s.journal.AppendControlRecord(ctx, sessionID, journal.KindRewindRestored, nil, map[string]any{
		"rewind_id":             rwRow.RewindID,
		"restored_head_node_id": prevHead,
		"restored_git_ref":      rwRow.GitCheckpointRef,
	}); err != nil {
		return nil, err
	}

	newRev, harnessRefRestored, err := s.commitRestoreTx(ctx, sessionID, rwRow, prevHead, activeIDs)
	if err != nil {
		return nil, err
	}
	return &RestoreResponse{
		RewindID:           req.RewindID,
		RestoredHeadNodeID: prevHead,
		HarnessRefRestored: harnessRefRestored,
		FilesRestored:      filesRestored,
		Revision:           newRev,
	}, nil
}

func (s *Service) maybeRestoreGitCheckpoint(ctx context.Context, sessRow *model.Session, rwRow *model.SessionRewind) (bool, error) {
	if rwRow.GitCheckpointRef == nil || sessRow.WorktreeID == nil || s.gitCheckpoint == nil {
		return false, nil
	}
	wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First()
	if err != nil {
		return false, nil
	}
	if err := s.gitCheckpoint.RestoreCheckpoint(ctx, wt.Path, *rwRow.GitCheckpointRef); err != nil {
		return false, fmt.Errorf("restore git checkpoint %q: %w", *rwRow.GitCheckpointRef, err)
	}
	return true, nil
}

func (s *Service) loadChainNodeIDs(ctx context.Context, sessionID, headNodeID string) ([]string, error) {
	chainNodes, _, err := s.journal.ReadChainToNode(ctx, sessionID, &headNodeID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(chainNodes))
	for _, n := range chainNodes {
		ids = append(ids, n.NodeID)
	}
	return ids, nil
}

func (s *Service) commitRestoreTx(
	ctx context.Context,
	sessionID string,
	rwRow *model.SessionRewind,
	prevHead string,
	activeIDs []string,
) (int64, bool, error) {
	now := s.db.NowISO()
	var newRev int64
	harnessRefRestored := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		liveRw, gErr := tx.SessionRewind.WithContext(ctx).Where(tx.SessionRewind.RewindID.Eq(rwRow.RewindID)).First()
		if gErr != nil {
			return nil, fmt.Errorf("reload session_rewind %q: %w", rwRow.RewindID, gErr)
		}
		if liveRw.RestoredAt != nil {
			return nil, errno.Conflict.WithMessage(fmt.Sprintf("Rewind %q has already been restored.", rwRow.RewindID))
		}
		if err := setActiveBranchNodesTx(ctx, tx, sessionID, activeIDs); err != nil {
			return nil, err
		}
		if _, uErr := tx.SessionRewind.WithContext(ctx).
			Where(tx.SessionRewind.RewindID.Eq(rwRow.RewindID)).
			Update(tx.SessionRewind.RestoredAt, now); uErr != nil {
			return nil, fmt.Errorf("mark rewind %q restored: %w", rwRow.RewindID, uErr)
		}
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session %q for restore: %w", sessionID, lErr)
		}
		newRev = live.Revision + 1
		updates := map[string]any{
			"active_head_node_id": prevHead,
			"revision":            newRev,
			"updated_at":          now,
		}
		if rwRow.PrevHarnessRef != nil {
			updates["harness_ref"] = *rwRow.PrevHarnessRef
			updates["harness_ref_stale"] = int64(0)
			harnessRefRestored = true
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).Updates(updates); uErr != nil {
			return nil, fmt.Errorf("update session %q after restore: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionStateChanged,
			EntityID: sessionID,
			Scope:    map[string]any{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &newRev,
			Patch: map[string]any{
				"restored_rewind_id":    rwRow.RewindID,
				"restored_head_node_id": prevHead,
			},
		}}, nil
	})
	return newRev, harnessRefRestored, err
}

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

func (s *Service) extractPrefillFromNode(ctx context.Context, sessionID string, targetNode *model.SessionNode) (string, []map[string]any, []map[string]any) {
	recs, err := s.journal.Store().ReadNodes(ctx, sessionID, []*model.SessionNode{targetNode})
	if err != nil || len(recs) == 0 || recs[0] == nil || recs[0].Kind != journal.KindItem {
		return "", []map[string]any{}, []map[string]any{}
	}
	var payload struct {
		Item map[string]any `json:"item"`
		Meta struct {
			Metadata map[string]any `json:"metadata"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(recs[0].Data, &payload); err != nil {
		return "", []map[string]any{}, []map[string]any{}
	}
	text := strings.TrimSpace(extractContentText(payload.Item["content"]))
	segs := extractMapSlice(payload.Meta.Metadata["segments"])
	atts := extractImageParts(payload.Meta.Metadata["parts"])
	return text, segs, atts
}

func extractMapSlice(raw any) []map[string]any {
	slice, ok := raw.([]any)
	if !ok {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(slice))
	for _, elem := range slice {
		if m, ok := elem.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func extractImageParts(raw any) []map[string]any {
	parts := extractMapSlice(raw)
	out := make([]map[string]any, 0)
	for _, p := range parts {
		if t, _ := p["type"].(string); t == "input_image" {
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
		_, err := q.Updates(map[string]any{
			"state":       "ignored",
			"resolved_at": now,
		})
		return nil, err
	})
}
