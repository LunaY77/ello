package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type rewindAppliedRecordData struct {
	RewindID        string  `json:"rewind_id"`
	BeforeNodeID    string  `json:"before_node_id"`
	PrevHeadNodeID  string  `json:"prev_head_node_id"`
	NewHeadNodeID   *string `json:"new_head_node_id"`
	DiscardedCount  int     `json:"discarded_count"`
	RevertFiles     bool    `json:"revert_files"`
	PreRewindGitRef *string `json:"pre_rewind_git_ref"`
}

type rewindRestoredRecordData struct {
	RewindID           string  `json:"rewind_id"`
	RestoredHeadNodeID string  `json:"restored_head_node_id"`
	RestoredGitRef     *string `json:"restored_git_ref"`
}

type storedTurnMetadata struct {
	Segments json.RawMessage `json:"segments"`
	Parts    json.RawMessage `json:"parts"`
}

type storedRewindItemEnvelope struct {
	Item *storedJournalItem `json:"item"`
	Meta struct {
		Metadata *storedTurnMetadata `json:"metadata"`
	} `json:"meta"`
}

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

	if _, err := s.journal.AppendControlRecord(ctx, sessionID, journal.KindRewindApplied, nil, rewindAppliedRecordData{
		RewindID:        rewindID,
		BeforeNodeID:    targetNode.NodeID,
		PrevHeadNodeID:  prevHead,
		NewHeadNodeID:   newHead,
		DiscardedCount:  len(discardedIDs),
		RevertFiles:     req.RevertFiles,
		PreRewindGitRef: preRewindGitRef,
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
		rev := live.Revision + 1
		assigns := []field.AssignExpr{
			nullableStringAssign(tx.Session.ActiveHeadNodeID, newHead),
			tx.Session.Revision.Value(rev),
			tx.Session.UpdatedAt.Value(now),
		}
		if harnessReset {
			assigns = append(assigns, tx.Session.HarnessRefStale.Value(1))
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessRow.ID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session head after rewind: %w", uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionStateChanged,
			EntityID: sessRow.ID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessRow.ID},
			Revision: &rev,
			Patch: sessionRewindPatch{
				RewindID:        rewindID,
				NewHeadNodeID:   newHead,
				DiskChangesKept: diskKept,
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
	if _, err := s.journal.AppendControlRecord(ctx, sessionID, journal.KindRewindRestored, nil, rewindRestoredRecordData{
		RewindID:           rwRow.RewindID,
		RestoredHeadNodeID: prevHead,
		RestoredGitRef:     rwRow.GitCheckpointRef,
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
		assigns := []field.AssignExpr{
			tx.Session.ActiveHeadNodeID.Value(prevHead),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		}
		if rwRow.PrevHarnessRef != nil {
			assigns = append(assigns,
				tx.Session.HarnessRef.Value(*rwRow.PrevHarnessRef),
				tx.Session.HarnessRefStale.Value(0),
			)
			harnessRefRestored = true
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session %q after restore: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionStateChanged,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &newRev,
			Patch: sessionRestorePatch{
				RestoredRewindID:   rwRow.RewindID,
				RestoredHeadNodeID: prevHead,
			},
		}}, nil
	})
	return newRev, harnessRefRestored, err
}
