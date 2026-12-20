package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	sessionjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const maxBranchAncestorHops = 64

// --- Fork & branch lineage ---

type forkPlan struct {
	mode       ForkMode
	strategy   sessionjournal.HandoffStrategy
	harness    sse.HarnessID
	kind       Kind
	ephemeral  bool
	forkPoint  *string
	title      string
	useHandoff bool
}

// ForkSession creates a new session forked from sessionID in btw, handoff,
// branch, standalone, or edit_fork mode while holding the source session lock.
func (s *Service) ForkSession(ctx context.Context, sessionID string, req ForkRequest) (*ForkResponse, error) {
	unlock := s.scheduler.LockSession(sessionID)
	defer unlock()
	return s.forkSessionLocked(ctx, sessionID, req)
}

func (s *Service) forkSessionLocked(ctx context.Context, sessionID string, req ForkRequest) (*ForkResponse, error) {
	source, targetBot, err := s.validateForkInputs(ctx, sessionID, req)
	if err != nil {
		return nil, err
	}
	plan := buildForkPlan(source, targetBot, req)
	newRow, err := s.insertForkedSessionRow(ctx, source, targetBot, plan.harness, plan.kind, plan.ephemeral, plan.forkPoint, plan.title, plan.useHandoff)
	if err != nil {
		return nil, err
	}
	cwd := s.resolveSessionCWD(ctx, source.WorktreeID, targetBot.ID)
	effModel := resolveEffectiveModel(source.ModelOverride, targetBot.DefaultModel)
	return s.finalizeForkedJournal(ctx, source, targetBot, newRow, plan, cwd, effModel)
}

func (s *Service) validateForkInputs(ctx context.Context, sessionID string, req ForkRequest) (*model.Session, *model.Bot, error) {
	source, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	targetBotID := source.BotID
	if req.TargetBotID != nil && strings.TrimSpace(*req.TargetBotID) != "" {
		targetBotID = strings.TrimSpace(*req.TargetBotID)
	}
	targetBot, err := s.requireBot(ctx, targetBotID)
	if err != nil {
		return nil, nil, err
	}
	if req.UpToNodeID != nil && strings.TrimSpace(*req.UpToNodeID) != "" {
		if err := s.verifyNodeBelongsToSession(ctx, sessionID, *req.UpToNodeID); err != nil {
			return nil, nil, err
		}
	}
	return source, targetBot, nil
}

func buildForkPlan(source *model.Session, targetBot *model.Bot, req ForkRequest) forkPlan {
	mode := req.Mode
	if mode == "" {
		mode = ForkModeBranch
	}
	strategy := req.HandoffStrategy
	if strategy == "" {
		strategy = sessionjournal.HandoffLatestStatus
	}
	targetHarness := resolveForkHarness(source, targetBot, req)
	kind := KindProject
	ephemeral := false
	if mode == ForkModeBtw {
		kind = KindBtw
		ephemeral = true
	}
	forkPoint := sse.CloneStringPtr(source.ActiveHeadNodeID)
	if req.UpToNodeID != nil && strings.TrimSpace(*req.UpToNodeID) != "" {
		v := strings.TrimSpace(*req.UpToNodeID)
		forkPoint = &v
	}
	title := defaultForkTitle(source, mode)
	if req.Title != nil {
		title = strings.TrimSpace(*req.Title)
	}
	return forkPlan{
		mode:       mode,
		strategy:   strategy,
		harness:    targetHarness,
		kind:       kind,
		ephemeral:  ephemeral,
		forkPoint:  forkPoint,
		title:      title,
		useHandoff: mode == ForkModeHandoff || (mode != ForkModeEditFork && string(targetHarness) != source.HarnessID),
	}
}

func (s *Service) finalizeForkedJournal(
	ctx context.Context,
	source *model.Session,
	targetBot *model.Bot,
	newRow *model.Session,
	plan forkPlan,
	cwd, effModel string,
) (*ForkResponse, error) {
	if plan.useHandoff {
		summary, copied, err := s.initHandoffSession(ctx, source, newRow, plan.forkPoint, plan.strategy, cwd, targetBot.Name, effModel)
		if err != nil {
			return nil, err
		}
		hydrated, err := s.GetSession(ctx, newRow.ID)
		if err != nil {
			return nil, err
		}
		strat := plan.strategy
		return &ForkResponse{
			Session:             *hydrated,
			ForkedFromSessionID: source.ID,
			ForkedAtNodeID:      plan.forkPoint,
			CopiedNodes:         copied,
			HandoffStrategy:     &strat,
			HandoffSummary:      &summary,
		}, nil
	}
	copied, _, err := s.journal.ForkJournal(ctx, source.ID, newRow.ID, plan.forkPoint, cwd, targetBot.Name, effModel)
	if err != nil {
		return nil, err
	}
	hydrated, err := s.GetSession(ctx, newRow.ID)
	if err != nil {
		return nil, err
	}
	return &ForkResponse{
		Session:             *hydrated,
		ForkedFromSessionID: source.ID,
		ForkedAtNodeID:      plan.forkPoint,
		CopiedNodes:         copied,
	}, nil
}

// ListBranches walks the ancestor chain up to the true root session (bounded
// with cycle detection) and groups sibling branches by forked_at_node_id.
func (s *Service) ListBranches(ctx context.Context, sessionID string) (*BranchesResponse, error) {
	current, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	lineage := s.resolveAncestorLineage(ctx, current)
	seen := make(map[string]struct{})
	groups, err := s.collectLineageBranchGroups(ctx, lineage, current.ID, seen)
	if err != nil {
		return nil, err
	}
	directGroups, err := s.collectDirectBranchGroups(ctx, current, seen)
	if err != nil {
		return nil, err
	}
	groups = append(groups, directGroups...)
	return &BranchesResponse{
		SessionID:     current.ID,
		RootSessionID: lineage[0].ID,
		Groups:        groups,
	}, nil
}

func (s *Service) collectLineageBranchGroups(
	ctx context.Context,
	lineage []*model.Session,
	currentID string,
	seen map[string]struct{},
) ([]BranchGroup, error) {
	groups := make([]BranchGroup, 0)
	for i := 0; i+1 < len(lineage); i++ {
		parentRow := lineage[i]
		childRow := lineage[i+1]
		if childRow.ForkedAtNodeID == nil || *childRow.ForkedAtNodeID == "" {
			continue
		}
		anchor := *childRow.ForkedAtNodeID
		key := parentRow.ID + "|" + anchor
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rows, err := s.collectSiblingsAtAnchor(ctx, parentRow, childRow, anchor)
		if err != nil {
			return nil, err
		}
		groups = append(groups, buildBranchGroup(anchor, rows, currentID, childRow.ID))
	}
	return groups, nil
}

func (s *Service) collectSiblingsAtAnchor(ctx context.Context, parentRow, childRow *model.Session, anchor string) ([]*model.Session, error) {
	siblings, err := s.listForkedFrom(ctx, parentRow.ID)
	if err != nil {
		return nil, err
	}
	rows := make([]*model.Session, 0, len(siblings)+1)
	rows = append(rows, parentRow)
	hasChild := false
	for _, sib := range siblings {
		if sib.ForkedAtNodeID != nil && *sib.ForkedAtNodeID == anchor {
			rows = append(rows, sib)
			if sib.ID == childRow.ID {
				hasChild = true
			}
		}
	}
	if !hasChild {
		rows = append(rows, childRow)
	}
	return rows, nil
}

func (s *Service) collectDirectBranchGroups(ctx context.Context, current *model.Session, seen map[string]struct{}) ([]BranchGroup, error) {
	directChildren, err := s.listForkedFrom(ctx, current.ID)
	if err != nil {
		return nil, err
	}
	byAnchor := make(map[string][]*model.Session)
	anchorOrder := make([]string, 0)
	for _, ch := range directChildren {
		if ch.ForkedAtNodeID == nil || *ch.ForkedAtNodeID == "" {
			continue
		}
		anchor := *ch.ForkedAtNodeID
		if _, ok := byAnchor[anchor]; !ok {
			anchorOrder = append(anchorOrder, anchor)
		}
		byAnchor[anchor] = append(byAnchor[anchor], ch)
	}
	groups := make([]BranchGroup, 0, len(anchorOrder))
	for _, anchor := range anchorOrder {
		key := current.ID + "|" + anchor
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rows := append([]*model.Session{current}, byAnchor[anchor]...)
		groups = append(groups, buildBranchGroup(anchor, rows, current.ID, current.ID))
	}
	return groups, nil
}

func (s *Service) resolveAncestorLineage(ctx context.Context, current *model.Session) []*model.Session {
	chain := []*model.Session{current}
	visited := map[string]struct{}{current.ID: {}}
	cursor := current
	for range maxBranchAncestorHops {
		if cursor.ForkedFromSessionID == nil || *cursor.ForkedFromSessionID == "" {
			break
		}
		pid := *cursor.ForkedFromSessionID
		if _, dup := visited[pid]; dup {
			break
		}
		parent, err := s.db.ReaderQuery.Session.WithContext(ctx).Where(s.db.ReaderQuery.Session.ID.Eq(pid)).First()
		if err != nil {
			break
		}
		visited[parent.ID] = struct{}{}
		chain = append(chain, parent)
		cursor = parent
	}
	for l, r := 0, len(chain)-1; l < r; l, r = l+1, r-1 {
		chain[l], chain[r] = chain[r], chain[l]
	}
	return chain
}

func (s *Service) listForkedFrom(ctx context.Context, parentSessionID string) ([]*model.Session, error) {
	sess := s.db.ReaderQuery.Session
	return sess.WithContext(ctx).
		Where(sess.ForkedFromSessionID.Eq(parentSessionID)).
		Order(sess.CreatedAt.Asc(), sess.ID.Asc()).
		Find()
}

func buildBranchGroup(anchorNodeID string, rows []*model.Session, currentID, activeBranchID string) BranchGroup {
	summaries := make([]BranchSummary, 0, len(rows))
	activeIdx := 0
	for idx, r := range rows {
		if r.ID == activeBranchID {
			activeIdx = idx
		}
		summaries = append(summaries, BranchSummary{
			SessionID:           r.ID,
			Title:               r.Title,
			ForkedFromSessionID: sse.CloneStringPtr(r.ForkedFromSessionID),
			ForkedAtNodeID:      sse.CloneStringPtr(r.ForkedAtNodeID),
			IsCurrent:           r.ID == currentID,
			LatestSeq:           r.LatestSeq,
			CreatedAt:           r.CreatedAt,
			UpdatedAt:           r.UpdatedAt,
		})
	}
	return BranchGroup{
		ForkedAtNodeID: anchorNodeID,
		Branches:       summaries,
		Total:          len(summaries),
		CurrentIndex:   activeIdx,
	}
}

func resolveForkHarness(source *model.Session, targetBot *model.Bot, req ForkRequest) sse.HarnessID {
	if req.TargetHarness != nil && sse.IsValidHarnessID(string(*req.TargetHarness)) {
		return *req.TargetHarness
	}
	if req.TargetBotID != nil && strings.TrimSpace(*req.TargetBotID) != "" {
		return sse.NormalizeHarnessID(targetBot.DefaultHarnessID)
	}
	return sse.NormalizeHarnessID(source.HarnessID)
}

func defaultForkTitle(source *model.Session, mode ForkMode) string {
	base := strings.TrimSpace(source.Title)
	if base == "" {
		base = source.ID
	}
	var out string
	switch mode {
	case ForkModeBtw:
		out = "btw: " + base
	case ForkModeHandoff:
		out = "Handoff: " + base
	default:
		out = "Branch: " + base
	}
	return sessionjournal.TruncateRunes(out, 200)
}

// --- Non-destructive DAG Rewind & atomic Restore ---

type rewindAppliedRecordData struct {
	RewindID           string  `json:"rewind_id"`
	BeforeNodeID       string  `json:"before_node_id"`
	PrevHeadNodeID     string  `json:"prev_head_node_id"`
	NewHeadNodeID      *string `json:"new_head_node_id"`
	DiscardedCount     int     `json:"discarded_count"`
	DiscardedUserTurns int     `json:"discarded_user_turns"`
	RevertFiles        bool    `json:"revert_files"`
	PreRewindGitRef    *string `json:"pre_rewind_git_ref"`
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
	Item *sessionjournal.StoredJournalItem `json:"item"`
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
	unlock := s.scheduler.LockSession(sessionID)
	defer unlock()
	return s.rewindSessionLocked(ctx, sessionID, req)
}

func (s *Service) rewindSessionLocked(ctx context.Context, sessionID string, req RewindRequest) (*RewindResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.scheduler.AssertNoActiveRun(ctx, sessionID); err != nil {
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
	discardedIDs, discardedRuns, prevHead, discardedUserTurns, err := s.collectRewindDiscardSet(ctx, sessRow, targetNode)
	if err != nil {
		return nil, err
	}
	remainingNodes, err := s.listActiveNodesBeforeSeq(ctx, sessionID, targetNode.Seq)
	if err != nil {
		return nil, err
	}
	remainingUserTurns := countUserTurnNodes(remainingNodes)
	tokensAfter := estimateActiveBranchContextTokens(remainingNodes)
	breakdown := buildCompactedContextBreakdown(sessRow, tokensAfter)

	newHead := sse.CloneStringPtr(targetNode.ParentNodeID)
	rewindID := constants.MustNewPrefixedID(constants.PrefixSessionRewind)
	harnessID := sse.NormalizeHarnessID(sessRow.HarnessID)
	harnessReset := s.requiresHarnessResetOnRewind(sessRow)
	if !harnessReset && harnessID == sse.HarnessCodex && remainingUserTurns == 0 &&
		sessRow.HarnessRef != nil && strings.TrimSpace(*sessRow.HarnessRef) != "" {
		harnessReset = true
	}

	if _, err := s.journal.AppendControlRecord(ctx, sessionID, daljournal.KindRewindApplied, nil, rewindAppliedRecordData{
		RewindID:           rewindID,
		BeforeNodeID:       targetNode.NodeID,
		PrevHeadNodeID:     prevHead,
		NewHeadNodeID:      newHead,
		DiscardedCount:     len(discardedIDs),
		DiscardedUserTurns: discardedUserTurns,
		RevertFiles:        req.RevertFiles,
		PreRewindGitRef:    preRewindGitRef,
	}); err != nil {
		return nil, err
	}
	if err := s.commitRewindTx(ctx, sessRow, rewindID, prevHead, newHead, discardedIDs, prefillText, preRewindGitRef, !req.RevertFiles, harnessReset, tokensAfter, breakdown); err != nil {
		return nil, err
	}

	if _, qErr := s.scheduler.CancelPendingQueueLocked(ctx, sessionID); qErr != nil {
		s.logger.WarnContext(ctx, "failed to cancel pending queue after rewind", "session_id", sessionID, "rewind_id", rewindID, "error", qErr)
	}
	s.ignorePendingInboxForRewind(ctx, sessionID, discardedRuns, targetNode.CreatedAt)
	if s.bus != nil && !s.bus.IsClosed() {
		prev := sessRow.ContextTokens
		_, _ = s.bus.Publish(sessionID, sse.EventContextUpdated, harnessID, nil, sse.ContextUpdatedEventPayload{
			Tokens:        tokensAfter,
			PrevTokens:    &prev,
			Window:        sessRow.ContextWindow,
			ContextTokens: tokensAfter,
			ContextWindow: sessRow.ContextWindow,
			Breakdown:     breakdown,
		})
	}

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

func (s *Service) collectRewindDiscardSet(
	ctx context.Context,
	sessRow *model.Session,
	targetNode *model.SessionNode,
) ([]string, []string, string, int, error) {
	discardedNodes, err := s.listActiveNodesFromSeq(ctx, sessRow.ID, targetNode.Seq)
	if err != nil {
		return nil, nil, "", 0, err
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
	return ids, mapKeys(runSet), prevHead, countUserTurnNodes(discardedNodes), nil
}

func countUserTurnNodes(nodes []*model.SessionNode) int {
	count := 0
	for _, n := range nodes {
		if n != nil && n.Kind == daljournal.KindItem && n.Role != nil && *n.Role == "user" {
			count++
		}
	}
	return count
}

func estimateActiveBranchContextTokens(nodes []*model.SessionNode) int64 {
	if len(nodes) == 0 {
		return 0
	}
	startIdx := 0
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i] != nil && nodes[i].Kind == daljournal.KindCompaction {
			startIdx = i
			break
		}
	}
	var total int64
	for i := startIdx; i < len(nodes); i++ {
		n := nodes[i]
		if n == nil {
			continue
		}
		if n.Kind == daljournal.KindItem || n.Kind == daljournal.KindSystemNotice || n.Kind == daljournal.KindCompaction {
			total += max(int64(0), n.TokenEstimate)
		}
	}
	return total
}

func (s *Service) listActiveNodesBeforeSeq(ctx context.Context, sessionID string, beforeSeq int64) ([]*model.SessionNode, error) {
	sn := s.db.ReaderQuery.SessionNode
	return sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID), sn.IsOnActiveBranch.Eq(1), sn.Seq.Lt(beforeSeq)).
		Order(sn.Seq.Asc()).
		Find()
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
	tokensAfter int64,
	breakdown *sse.ContextBreakdown,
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
			PrevHarnessRef:   sse.CloneStringPtr(sessRow.HarnessRef),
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
			tx.Session.ContextPrevTokens.Value(live.ContextTokens),
			tx.Session.ContextTokens.Value(tokensAfter),
			tx.Session.Revision.Value(rev),
			tx.Session.UpdatedAt.Value(now),
		}
		if breakdown != nil {
			if raw, mErr := json.Marshal(breakdown); mErr == nil {
				assigns = append(assigns, tx.Session.ContextBreakdownJSON.Value(string(raw)))
			}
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
	unlock := s.scheduler.LockSession(sessionID)
	defer unlock()
	return s.restoreSessionLocked(ctx, sessionID, req)
}

func (s *Service) restoreSessionLocked(ctx context.Context, sessionID string, req RestoreRequest) (*RestoreResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.scheduler.AssertNoActiveRun(ctx, sessionID); err != nil {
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
	chainNodes, _, err := s.journal.ReadChainToNode(ctx, sessionID, &prevHead)
	if err != nil {
		return nil, err
	}
	activeIDs := make([]string, 0, len(chainNodes))
	for _, n := range chainNodes {
		activeIDs = append(activeIDs, n.NodeID)
	}
	restoredTokens := estimateActiveBranchContextTokens(chainNodes)
	restoredBreakdown := buildCompactedContextBreakdown(sessRow, restoredTokens)
	if _, err := s.journal.AppendControlRecord(ctx, sessionID, daljournal.KindRewindRestored, nil, rewindRestoredRecordData{
		RewindID:           rwRow.RewindID,
		RestoredHeadNodeID: prevHead,
		RestoredGitRef:     rwRow.GitCheckpointRef,
	}); err != nil {
		return nil, err
	}

	newRev, harnessRefRestored, err := s.commitRestoreTx(ctx, sessionID, rwRow, prevHead, activeIDs, restoredTokens, restoredBreakdown)
	if err != nil {
		return nil, err
	}
	if s.bus != nil && !s.bus.IsClosed() {
		prev := sessRow.ContextTokens
		_, _ = s.bus.Publish(sessionID, sse.EventContextUpdated, sse.NormalizeHarnessID(sessRow.HarnessID), nil, sse.ContextUpdatedEventPayload{
			Tokens:        restoredTokens,
			PrevTokens:    &prev,
			Window:        sessRow.ContextWindow,
			ContextTokens: restoredTokens,
			ContextWindow: sessRow.ContextWindow,
			Breakdown:     restoredBreakdown,
		})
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
	if rwRow.GitCheckpointRef == nil || *rwRow.GitCheckpointRef == "" {
		return false, nil
	}
	if sessRow.WorktreeID == nil || s.gitCheckpoint == nil {
		return false, errno.InvalidRequest.WithMessage("Cannot restore git checkpoint because the session worktree or GitCheckpointPort is unavailable.")
	}
	wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*sessRow.WorktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree %q required to restore git checkpoint was not found.", *sessRow.WorktreeID))
		}
		return false, fmt.Errorf("load worktree %q for checkpoint restore: %w", *sessRow.WorktreeID, err)
	}
	if err := s.gitCheckpoint.RestoreCheckpoint(ctx, wt.Path, *rwRow.GitCheckpointRef); err != nil {
		return false, fmt.Errorf("restore git checkpoint %q: %w", *rwRow.GitCheckpointRef, err)
	}
	return true, nil
}

func (s *Service) commitRestoreTx(
	ctx context.Context,
	sessionID string,
	rwRow *model.SessionRewind,
	prevHead string,
	activeIDs []string,
	restoredTokens int64,
	restoredBreakdown *sse.ContextBreakdown,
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
			tx.Session.ContextPrevTokens.Value(live.ContextTokens),
			tx.Session.ContextTokens.Value(restoredTokens),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		}
		if restoredBreakdown != nil {
			if raw, mErr := json.Marshal(restoredBreakdown); mErr == nil {
				assigns = append(assigns, tx.Session.ContextBreakdownJSON.Value(string(raw)))
			}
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
	return !s.runner.Capabilities(sse.NormalizeHarnessID(sessRow.HarnessID)).NativeRewindAnyNode
}

func (s *Service) extractPrefillFromNode(ctx context.Context, sessionID string, targetNode *model.SessionNode) (string, []json.RawMessage, []json.RawMessage) {
	recs, err := s.journal.Store().ReadNodes(ctx, sessionID, []*model.SessionNode{targetNode})
	if err != nil || len(recs) == 0 || recs[0] == nil || recs[0].Kind != daljournal.KindItem {
		return "", []json.RawMessage{}, []json.RawMessage{}
	}
	var payload storedRewindItemEnvelope
	if err := json.Unmarshal(recs[0].Data, &payload); err != nil || payload.Item == nil {
		return "", []json.RawMessage{}, []json.RawMessage{}
	}
	text := strings.TrimSpace(sessionjournal.ExtractContentText(payload.Item.Content))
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
			out = append(out, sse.CloneRawJSON(elemTrimmed))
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

type inboxIgnoredRewindPatch struct {
	State      string `json:"state"`
	Outcome    string `json:"outcome"`
	DecidedVia string `json:"decided_via"`
}

func (s *Service) ignorePendingInboxForRewind(ctx context.Context, sessionID string, runIDs []string, createdAtGte string) {
	now := s.db.NowISO()
	const resolutionJSON = `{"outcome":"ignored","reason":"session_rewound"}`
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ib := tx.InboxItem
		q := ib.WithContext(ctx).Where(ib.SessionID.Eq(sessionID), ib.State.Eq("pending"))
		if len(runIDs) > 0 {
			q = q.Where(ib.RunID.In(runIDs...))
		} else if createdAtGte != "" {
			q = q.Where(ib.CreatedAt.Gte(createdAtGte))
		}
		rows, fErr := q.Find()
		if fErr != nil {
			return nil, fErr
		}
		if len(rows) == 0 {
			return nil, nil
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, row := range rows {
			if row == nil {
				continue
			}
			nextRev := row.Revision + 1
			if _, uErr := ib.WithContext(ctx).
				Where(ib.ID.Eq(row.ID), ib.State.Eq("pending")).
				UpdateSimple(
					ib.State.Value("ignored"),
					ib.DecidedVia.Value("system"),
					ib.ResolutionJSON.Value(resolutionJSON),
					ib.ResolvedAt.Value(now),
					ib.Revision.Value(nextRev),
				); uErr != nil {
				return nil, uErr
			}
			scope := map[string]string{"bot_id": row.BotID}
			if row.SessionID != nil && *row.SessionID != "" {
				scope["session_id"] = *row.SessionID
			}
			revCopy := nextRev
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    scope,
				Revision: &revCopy,
				Patch: inboxIgnoredRewindPatch{
					State:      "ignored",
					Outcome:    "ignored",
					DecidedVia: "system",
				},
			})
		}
		return events, nil
	}); err != nil {
		s.logger.WarnContext(ctx, "failed to mark pending inbox items ignored after rewind", "session_id", sessionID, "error", err)
	}
}

// --- Session Handover ---

type sessionHandoverNoticeMeta struct {
	FromBotID            string  `json:"from_bot_id"`
	ToBotID              string  `json:"to_bot_id"`
	ToBotName            string  `json:"to_bot_name"`
	HarnessPolicy        string  `json:"harness_policy"`
	PendingHarnessSwitch *string `json:"pending_harness_switch"`
}

type handoffNoticeMeta struct {
	SourceSessionID string  `json:"source_session_id"`
	SourceBotID     string  `json:"source_bot_id"`
	SourceBotName   string  `json:"source_bot_name"`
	TargetSessionID string  `json:"target_session_id"`
	TargetBotID     string  `json:"target_bot_id"`
	TargetBotName   string  `json:"target_bot_name"`
	ForkedAtNodeID  *string `json:"forked_at_node_id"`
	Strategy        string  `json:"strategy"`
	Note            string  `json:"note"`
}

type handoffPackNoticeMeta struct {
	SourceSessionID string  `json:"source_session_id"`
	ForkedAtNodeID  *string `json:"forked_at_node_id"`
	Strategy        string  `json:"strategy"`
}

type handoverForkResult struct {
	newSessionID  string
	prevBotID     string
	sourceBotName string
	wtUpdated     bool
	summary       string
	note          string
}

// HandoverSession hands session ownership to target_bot_id via fork_new_session
// (default) or zero-interrupt in-place ownership transfer (keep_current /
// switch_on_next_turn).
func (s *Service) HandoverSession(ctx context.Context, sessionID string, req HandoverRequest) (*HandoverResponse, error) {
	if strings.TrimSpace(req.TargetBotID) == "" {
		return nil, errno.ValidationError.WithMessage("target_bot_id is required.")
	}
	source, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	targetBot, err := s.requireBot(ctx, req.TargetBotID)
	if err != nil {
		return nil, err
	}
	policy := req.HarnessPolicy
	if policy == "" {
		policy = HandoverForkNewSession
	}
	if policy == HandoverForkNewSession {
		return s.handoverViaFork(ctx, source, targetBot, req)
	}
	return s.handoverInPlace(ctx, source, targetBot, policy, req)
}

func (s *Service) handoverInPlace(
	ctx context.Context,
	source *model.Session,
	targetBot *model.Bot,
	policy HandoverHarnessPolicy,
	req HandoverRequest,
) (*HandoverResponse, error) {
	prevBotID := source.BotID
	var pendingSwitch *string
	if policy == HandoverSwitchOnNextTurn && targetBot.DefaultHarnessID != source.HarnessID {
		h := targetBot.DefaultHarnessID
		pendingSwitch = &h
	}
	wtUpdated, err := s.commitInPlaceHandoverTx(ctx, source.ID, targetBot.ID, pendingSwitch, req)
	if err != nil {
		return nil, err
	}
	if err := s.appendInPlaceHandoverNotice(ctx, source.ID, prevBotID, targetBot, policy, pendingSwitch, req.Instruction); err != nil {
		s.logger.WarnContext(ctx, "failed to append in-place handover notice", "session_id", source.ID, "error", err)
	}
	instRunID, instQID, err := s.submitOptionalInstruction(ctx, source.ID, req.Instruction)
	if err != nil {
		return nil, err
	}
	hydrated, err := s.GetSession(ctx, source.ID)
	if err != nil {
		return nil, err
	}
	return &HandoverResponse{
		Mode:                   policy,
		Session:                *hydrated,
		SourceSessionID:        source.ID,
		PreviousBotID:          prevBotID,
		TargetBotID:            targetBot.ID,
		WorktreeOwnerUpdated:   wtUpdated,
		PendingHarnessSwitch:   pendingSwitch,
		InstructionRunID:       instRunID,
		InstructionQueueItemID: instQID,
		ActiveRunInterrupted:   false,
	}, nil
}

func (s *Service) commitInPlaceHandoverTx(
	ctx context.Context,
	sessionID, targetBotID string,
	pendingSwitch *string,
	req HandoverRequest,
) (bool, error) {
	transferWT := req.TransferWorktree == nil || *req.TransferWorktree
	now := s.db.NowISO()
	wtUpdated := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session for handover: %w", lErr)
		}
		if req.ExpectedRevision != nil && live.Revision != *req.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Session %q revision mismatch.", sessionID))
		}
		newRev := live.Revision + 1
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(
			tx.Session.BotID.Value(targetBotID),
			nullableStringAssign(tx.Session.PendingHarnessSwitch, pendingSwitch),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("update session bot ownership: %w", uErr)
		}
		events := []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": targetBotID, "session_id": sessionID},
			Revision: &newRev,
			Patch:    sessionHandoverPatch{BotID: targetBotID, PendingHarnessSwitch: pendingSwitch},
		}}
		if transferWT && live.WorktreeID != nil {
			ev, updated, wErr := transferWorktreeOwnerTx(ctx, tx, *live.WorktreeID, targetBotID, now)
			if wErr != nil {
				return nil, wErr
			}
			if updated {
				wtUpdated = true
				events = append(events, ev)
			}
		}
		return events, nil
	})
	return wtUpdated, err
}

func (s *Service) appendInPlaceHandoverNotice(
	ctx context.Context,
	sessionID, prevBotID string,
	targetBot *model.Bot,
	policy HandoverHarnessPolicy,
	pendingSwitch, instruction *string,
) error {
	noticeText := fmt.Sprintf("Handed session ownership to %s.", targetBot.Name)
	if instruction != nil && strings.TrimSpace(*instruction) != "" {
		noticeText += " Instruction: " + strings.TrimSpace(*instruction)
	}
	_, err := s.journal.AppendNotice(ctx, sessionID, "session.handover", noticeText, sessionHandoverNoticeMeta{
		FromBotID:            prevBotID,
		ToBotID:              targetBot.ID,
		ToBotName:            targetBot.Name,
		HarnessPolicy:        string(policy),
		PendingHarnessSwitch: pendingSwitch,
	}, nil)
	return err
}

func (s *Service) submitOptionalInstruction(ctx context.Context, sessionID string, instruction *string) (*string, *string, error) {
	if instruction == nil || strings.TrimSpace(*instruction) == "" {
		return nil, nil, nil
	}
	sub, err := s.scheduler.SubmitMessage(ctx, sessionID, scheduler.RunInputItem{
		InputID:    constants.MustNewPrefixedID("inp_"),
		Text:       strings.TrimSpace(*instruction),
		SourceKind: "app",
	}, scheduler.DeliveryAuto, "user", nil)
	if err != nil {
		return nil, nil, err
	}
	return sub.RunID, sub.QueueItemID, nil
}

func (s *Service) handoverViaFork(
	ctx context.Context,
	source *model.Session,
	targetBot *model.Bot,
	req HandoverRequest,
) (*HandoverResponse, error) {
	if req.ExpectedRevision != nil && source.Revision != *req.ExpectedRevision {
		return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Session %q revision mismatch.", source.ID))
	}
	res, err := s.createHandoverForkLocked(ctx, source.ID, targetBot, req)
	if err != nil {
		return nil, err
	}

	var instRunID, instQID *string
	if req.AutoStartRun == nil || *req.AutoStartRun {
		kickoff := res.note
		if kickoff == "" {
			kickoff = fmt.Sprintf("Took over session from %s. Summarize completed work and next steps.", res.sourceBotName)
		}
		instRunID, instQID, err = s.submitOptionalInstruction(ctx, res.newSessionID, &kickoff)
		if err != nil {
			return nil, err
		}
	}

	hydrated, err := s.GetSession(ctx, res.newSessionID)
	if err != nil {
		return nil, err
	}
	return &HandoverResponse{
		Mode:                   HandoverForkNewSession,
		Session:                *hydrated,
		SourceSessionID:        source.ID,
		PreviousBotID:          res.prevBotID,
		TargetBotID:            targetBot.ID,
		WorktreeOwnerUpdated:   res.wtUpdated,
		InstructionRunID:       instRunID,
		InstructionQueueItemID: instQID,
		HandoffSummary:         &res.summary,
		ActiveRunInterrupted:   false,
	}, nil
}

func (s *Service) createHandoverForkLocked(
	ctx context.Context,
	sourceID string,
	targetBot *model.Bot,
	req HandoverRequest,
) (*handoverForkResult, error) {
	unlock := s.scheduler.LockSession(sourceID)
	defer unlock()

	liveSource, err := s.requireSession(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	sourceBot, err := s.requireBot(ctx, liveSource.BotID)
	if err != nil {
		return nil, err
	}
	strategy := req.HandoffStrategy
	if strategy == "" {
		strategy = sessionjournal.HandoffLatestStatus
	}
	forkPoint := sse.CloneStringPtr(liveSource.ActiveHeadNodeID)
	title := buildHandoverTitle(liveSource, sourceBot, targetBot)
	newRow, err := s.insertForkedSessionRow(ctx, liveSource, targetBot, sse.NormalizeHarnessID(targetBot.DefaultHarnessID), KindProject, false, forkPoint, title, true)
	if err != nil {
		return nil, err
	}
	wtUpdated, err := s.maybeTransferWorktreeOwner(ctx, liveSource.WorktreeID, targetBot.ID, req.TransferWorktree)
	if err != nil {
		return nil, err
	}
	note := ""
	if req.Instruction != nil {
		note = strings.TrimSpace(*req.Instruction)
	}
	cwd := s.resolveSessionCWD(ctx, liveSource.WorktreeID, targetBot.ID)
	effModel := resolveEffectiveModel(nil, targetBot.DefaultModel)
	summary, err := s.writeBidirectionalHandoverNotices(ctx, liveSource, sourceBot, newRow, targetBot, forkPoint, strategy, cwd, effModel, note)
	if err != nil {
		return nil, err
	}
	return &handoverForkResult{
		newSessionID:  newRow.ID,
		prevBotID:     liveSource.BotID,
		sourceBotName: sourceBot.Name,
		wtUpdated:     wtUpdated,
		summary:       summary,
		note:          note,
	}, nil
}

func (s *Service) maybeTransferWorktreeOwner(ctx context.Context, worktreeID *string, targetBotID string, transferFlag *bool) (bool, error) {
	if (transferFlag != nil && !*transferFlag) || worktreeID == nil {
		return false, nil
	}
	now := s.db.NowISO()
	updated := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ev, ok, err := transferWorktreeOwnerTx(ctx, tx, *worktreeID, targetBotID, now)
		if err != nil || !ok {
			return nil, err
		}
		updated = true
		return []dal.OutboxEvent{ev}, nil
	})
	return updated, err
}

func (s *Service) writeBidirectionalHandoverNotices(
	ctx context.Context,
	source *model.Session,
	sourceBot *model.Bot,
	target *model.Session,
	targetBot *model.Bot,
	forkPoint *string,
	strategy sessionjournal.HandoffStrategy,
	cwd, effModel, note string,
) (string, error) {
	if _, err := s.journal.InitSession(ctx, target.ID, cwd, targetBot.Name, effModel, &source.ID, forkPoint); err != nil {
		return "", err
	}
	_, srcRecs, err := s.journal.ReadChainToNode(ctx, source.ID, forkPoint)
	if err != nil {
		return "", err
	}
	summary := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:           strategy,
		SourceSessionID:    source.ID,
		ForkedAtNodeID:     forkPoint,
		SourceBotName:      sourceBot.Name,
		SourceSessionTitle: strings.TrimSpace(source.Title),
		Note:               note,
		Records:            srcRecs,
	})
	meta := handoffNoticeMeta{
		SourceSessionID: source.ID,
		SourceBotID:     sourceBot.ID,
		SourceBotName:   sourceBot.Name,
		TargetSessionID: target.ID,
		TargetBotID:     targetBot.ID,
		TargetBotName:   targetBot.Name,
		ForkedAtNodeID:  forkPoint,
		Strategy:        string(strategy),
		Note:            note,
	}
	if _, err := s.journal.AppendNotice(ctx, target.ID, "handoff.received", summary, meta, nil); err != nil {
		return "", err
	}
	sentText := fmt.Sprintf("Handed over to %s.", targetBot.Name)
	if note != "" {
		sentText = fmt.Sprintf("Handed over to %s: %s", targetBot.Name, note)
	}
	if _, err := s.journal.AppendNotice(ctx, source.ID, "handoff.sent", sentText, meta, nil); err != nil {
		return "", err
	}
	return summary, nil
}

func (s *Service) initHandoffSession(
	ctx context.Context,
	source, target *model.Session,
	forkPoint *string,
	strategy sessionjournal.HandoffStrategy,
	cwd, agent, effModel string,
) (string, int, error) {
	if _, err := s.journal.InitSession(ctx, target.ID, cwd, agent, effModel, &source.ID, forkPoint); err != nil {
		return "", 0, err
	}
	_, srcRecs, err := s.journal.ReadChainToNode(ctx, source.ID, forkPoint)
	if err != nil {
		return "", 0, err
	}
	summary := sessionjournal.CompileHandoffPack(sessionjournal.HandoffPackInput{
		Strategy:        strategy,
		SourceSessionID: source.ID,
		ForkedAtNodeID:  forkPoint,
		Records:         srcRecs,
	})
	if _, err := s.journal.AppendNotice(ctx, target.ID, "handoff.pack", summary, handoffPackNoticeMeta{
		SourceSessionID: source.ID,
		ForkedAtNodeID:  forkPoint,
		Strategy:        string(strategy),
	}, nil); err != nil {
		return "", 0, err
	}
	return summary, 1, nil
}

func (s *Service) insertForkedSessionRow(
	ctx context.Context,
	source *model.Session,
	targetBot *model.Bot,
	targetHarness sse.HarnessID,
	kind Kind,
	ephemeral bool,
	forkPoint *string,
	title string,
	clearModelOverride bool,
) (*model.Session, error) {
	now := s.db.NowISO()
	newID := constants.MustNewPrefixedID(constants.PrefixSession)
	var modelOverride *string
	if !clearModelOverride {
		modelOverride = sse.CloneStringPtr(source.ModelOverride)
	}
	var fastOverride *int64
	if source.FastOverride != nil {
		v := *source.FastOverride
		fastOverride = &v
	}
	srcID := source.ID
	row := &model.Session{
		ID:                     newID,
		SessionKind:            string(kind),
		BotID:                  targetBot.ID,
		ProjectID:              sse.CloneStringPtr(source.ProjectID),
		WorktreeID:             sse.CloneStringPtr(source.WorktreeID),
		HarnessID:              string(targetHarness),
		ForkedFromSessionID:    &srcID,
		ForkedAtNodeID:         sse.CloneStringPtr(forkPoint),
		Ephemeral:              boolToInt64(ephemeral),
		Title:                  title,
		ModelOverride:          modelOverride,
		EffortOverride:         sse.CloneStringPtr(source.EffortOverride),
		FastOverride:           fastOverride,
		PermissionModeOverride: sse.CloneStringPtr(source.PermissionModeOverride),
		ComputerTargetOverride: sse.CloneStringPtr(source.ComputerTargetOverride),
		ContextWindow:          source.ContextWindow,
		Revision:               1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.Session.WithContext(ctx).Create(row); cErr != nil {
			return nil, fmt.Errorf("create forked session %q: %w", newID, cErr)
		}
		rev := int64(1)
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionCreated,
			EntityID: newID,
			Scope:    map[string]string{"bot_id": targetBot.ID, "session_id": newID},
			Revision: &rev,
			Patch:    sessionForkedPatch{ForkedFromSessionID: source.ID, SessionKind: string(kind)},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

func transferWorktreeOwnerTx(
	ctx context.Context,
	tx *query.Query,
	worktreeID, targetBotID, now string,
) (dal.OutboxEvent, bool, error) {
	wt, err := tx.Worktree.WithContext(ctx).Where(tx.Worktree.ID.Eq(worktreeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return dal.OutboxEvent{}, false, nil
		}
		return dal.OutboxEvent{}, false, fmt.Errorf("load worktree %q for handover: %w", worktreeID, err)
	}
	if wt.OwnerBotID != nil && *wt.OwnerBotID == targetBotID {
		return dal.OutboxEvent{}, false, nil
	}
	nextRev := wt.Revision + 1
	if _, uErr := tx.Worktree.WithContext(ctx).Where(tx.Worktree.ID.Eq(worktreeID)).UpdateSimple(
		tx.Worktree.OwnerBotID.Value(targetBotID),
		tx.Worktree.Revision.Value(nextRev),
		tx.Worktree.UpdatedAt.Value(now),
	); uErr != nil {
		return dal.OutboxEvent{}, false, fmt.Errorf("update worktree %q owner: %w", worktreeID, uErr)
	}
	return dal.OutboxEvent{
		Entity:   "worktree",
		Action:   dal.ChangeActionUpdated,
		EntityID: wt.ID,
		Scope:    map[string]string{"project_id": wt.ProjectID, "worktree_id": wt.ID},
		Revision: &nextRev,
		Patch:    worktreeOwnerPatch{OwnerBotID: targetBotID},
	}, true, nil
}

func buildHandoverTitle(source *model.Session, sourceBot, targetBot *model.Bot) string {
	base := strings.TrimSpace(source.Title)
	if base == "" {
		base = sourceBot.Name
	}
	return sessionjournal.TruncateRunes(base+" → "+targetBot.Name, 200)
}

func (s *Service) resolveSessionCWD(ctx context.Context, worktreeID *string, botID string) string {
	if worktreeID != nil && *worktreeID != "" {
		if wt, err := s.db.ReaderQuery.Worktree.WithContext(ctx).Where(s.db.ReaderQuery.Worktree.ID.Eq(*worktreeID)).First(); err == nil && wt.Path != "" {
			return wt.Path
		}
	}
	return filepath.Join(s.elloHome, "bots", botID, "workspace")
}

func resolveEffectiveModel(modelOverride, botDefault *string) string {
	if modelOverride != nil && strings.TrimSpace(*modelOverride) != "" {
		return strings.TrimSpace(*modelOverride)
	}
	if botDefault != nil && strings.TrimSpace(*botDefault) != "" {
		return strings.TrimSpace(*botDefault)
	}
	return "default"
}

func (s *Service) verifyNodeBelongsToSession(ctx context.Context, sessionID, nodeID string) error {
	sn := s.db.ReaderQuery.SessionNode
	node, err := sn.WithContext(ctx).Where(sn.NodeID.Eq(nodeID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session node %q not found.", nodeID))
		}
		return fmt.Errorf("load session node %q: %w", nodeID, err)
	}
	if node.SessionID != sessionID {
		return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session node %q not found in session %q.", nodeID, sessionID))
	}
	return nil
}

// --- Side-chat promote & merge ---

type sideChatMergedNoticeMeta struct {
	SideChatSessionID string `json:"side_chat_session_id"`
	Mode              string `json:"mode"`
	TurnsMerged       int    `json:"turns_merged"`
}

type sessionUpdatedAtPatch struct {
	UpdatedAt string `json:"updated_at"`
}

type storedHandoffNoticeEnvelope struct {
	Code     string `json:"code"`
	Metadata struct {
		SourceSessionID string `json:"source_session_id"`
	} `json:"metadata"`
}

// PromoteSession losslessly promotes a btw/ephemeral side-chat to a standalone
// project session.
func (s *Service) PromoteSession(ctx context.Context, sessionID string, req PromoteSessionRequest) (*Response, error) {
	existing, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if existing.SessionKind != string(KindBtw) && existing.Ephemeral == 0 {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Session %q is already a standalone session.", sessionID))
	}
	expectedRev := existing.Revision
	if req.ExpectedRevision != nil {
		expectedRev = *req.ExpectedRevision
	}
	now := s.db.NowISO()
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session %q for promote: %w", sessionID, lErr)
		}
		if live.Revision != expectedRev {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Session %q revision mismatch.", sessionID))
		}
		rev := live.Revision + 1
		assigns := []field.AssignExpr{
			tx.Session.SessionKind.Value(string(KindProject)),
			tx.Session.Ephemeral.Value(0),
			tx.Session.Revision.Value(rev),
			tx.Session.UpdatedAt.Value(now),
		}
		if req.Title != nil {
			assigns = append(assigns, tx.Session.Title.Value(strings.TrimSpace(*req.Title)))
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("promote session %q: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &rev,
			Patch:    sessionPromotedPatch{SessionKind: string(KindProject), Ephemeral: false},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sessionID)
}

// MergeSideChat appends a structured summary (or verbatim tail) from a btw
// side-chat to the tail of its parent session (preserving parent KV cache)
// and archives the side-chat while holding both session locks in deterministic
// lexicographical ID order.
func (s *Service) MergeSideChat(
	ctx context.Context,
	mainSessionID, sideChatID string,
	req MergeSideChatRequest,
) (*MergeSideChatResponse, error) {
	if strings.TrimSpace(mainSessionID) == "" || strings.TrimSpace(sideChatID) == "" || mainSessionID == sideChatID {
		return nil, errno.InvalidRequest.WithMessage("mainSessionID and sideChatID must be distinct non-empty session IDs.")
	}
	unlockBoth := lockSessionPair(s.scheduler, mainSessionID, sideChatID)
	defer unlockBoth()

	mainRow, err := s.requireSession(ctx, mainSessionID)
	if err != nil {
		return nil, err
	}
	sideRow, err := s.requireSession(ctx, sideChatID)
	if err != nil {
		return nil, err
	}
	if sideRow.ForkedFromSessionID == nil || *sideRow.ForkedFromSessionID != mainRow.ID || sideRow.SessionKind != string(KindBtw) {
		return nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Session %q is not a btw side-chat forked from %q.", sideChatID, mainSessionID),
		)
	}
	if sideRow.ArchivedAt != nil {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Side-chat session %q has already been merged or archived.", sideChatID))
	}
	if err := s.scheduler.AssertNoActiveRun(ctx, sideRow.ID); err != nil {
		return nil, err
	}

	mode := req.Mode
	if mode == "" {
		mode = sessionjournal.SideChatMergeSummary
	}
	_, sideRecs, err := s.journal.ReadActiveRecords(ctx, sideRow.ID)
	if err != nil {
		return nil, err
	}
	prefixCount, err := s.resolveSideChatPrefixCount(ctx, mainRow, sideRow, sideRecs)
	if err != nil {
		return nil, err
	}
	summary, turnsMerged := sessionjournal.CompileSideChatMerge(sideRecs, sideRow.ID, prefixCount, mode, req.Conclusion)

	mergedNode, err := s.journal.AppendNotice(ctx, mainRow.ID, "side_chat.merged", summary, sideChatMergedNoticeMeta{
		SideChatSessionID: sideRow.ID,
		Mode:              string(mode),
		TurnsMerged:       turnsMerged,
	}, nil)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	if archErr := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		var events []dal.OutboxEvent
		if liveSide, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sideRow.ID)).First(); lErr == nil && liveSide != nil && liveSide.ArchivedAt == nil {
			sideRev := liveSide.Revision + 1
			if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sideRow.ID)).UpdateSimple(
				tx.Session.ArchivedAt.Value(now),
				tx.Session.Revision.Value(sideRev),
				tx.Session.UpdatedAt.Value(now),
			); uErr != nil {
				return nil, uErr
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "session",
				Action:   dal.ChangeActionUpdated,
				EntityID: sideRow.ID,
				Scope:    map[string]string{"bot_id": liveSide.BotID, "session_id": sideRow.ID},
				Revision: &sideRev,
				Patch:    sessionArchivedPatch{ArchivedAt: now},
			})
		} else if lErr != nil && !errors.Is(lErr, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("reload side-chat %q for archive: %w", sideRow.ID, lErr)
		}
		if liveMain, mErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(mainRow.ID)).First(); mErr == nil && liveMain != nil {
			mainRev := liveMain.Revision + 1
			if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(mainRow.ID)).UpdateSimple(
				tx.Session.Revision.Value(mainRev),
				tx.Session.UpdatedAt.Value(now),
			); uErr != nil {
				return nil, uErr
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "session",
				Action:   dal.ChangeActionUpdated,
				EntityID: mainRow.ID,
				Scope:    map[string]string{"bot_id": liveMain.BotID, "session_id": mainRow.ID},
				Revision: &mainRev,
				Patch:    sessionUpdatedAtPatch{UpdatedAt: now},
			})
		}
		return events, nil
	}); archErr != nil {
		s.logger.WarnContext(ctx, "failed to archive merged side-chat session", "side_chat_id", sideRow.ID, "error", archErr)
	}

	return &MergeSideChatResponse{
		MainSessionID:    mainRow.ID,
		SideChatID:       sideRow.ID,
		MergedNodeID:     mergedNode.NodeID,
		MergedSeq:        mergedNode.Seq,
		Summary:          summary,
		TurnsMerged:      turnsMerged,
		KVCachePreserved: true,
	}, nil
}

func lockSessionPair(sched *scheduler.RunScheduler, idA, idB string) func() {
	if sched == nil {
		return func() {}
	}
	first, second := idA, idB
	if first > second {
		first, second = second, first
	}
	unlockFirst := sched.LockSession(first)
	if first == second {
		return unlockFirst
	}
	unlockSecond := sched.LockSession(second)
	return func() {
		unlockSecond()
		unlockFirst()
	}
}

func (s *Service) resolveSideChatPrefixCount(
	ctx context.Context,
	mainRow, sideRow *model.Session,
	sideRecs []*daljournal.Record,
) (int, error) {
	for i, rec := range sideRecs {
		if rec != nil && rec.Kind == daljournal.KindSystemNotice && isHandoffPackFrom(rec.Data, mainRow.ID) {
			return i + 1, nil
		}
	}
	if sideRow.ForkedAtNodeID == nil || *sideRow.ForkedAtNodeID == "" {
		return 0, nil
	}
	chain, _, err := s.journal.ReadChainToNode(ctx, mainRow.ID, sideRow.ForkedAtNodeID)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("resolve parent chain prefix for side-chat %q: %w", sideRow.ID, err)
	}
	return len(chain), nil
}

func isHandoffPackFrom(raw json.RawMessage, mainSessionID string) bool {
	var notice storedHandoffNoticeEnvelope
	if err := json.Unmarshal(raw, &notice); err != nil {
		return false
	}
	if notice.Code != "handoff.pack" && notice.Code != "handoff.received" {
		return false
	}
	return notice.Metadata.SourceSessionID == mainSessionID
}

// --- Inline bot creation offers ---

type botCreateOfferNoticeMeta struct {
	OfferID         string                 `json:"offer_id"`
	ProposerBotID   string                 `json:"proposer_bot_id"`
	ProposerBotName string                 `json:"proposer_bot_name"`
	Proposal        BotCreateOfferProposal `json:"proposal"`
	Status          string                 `json:"status"`
	CreatedBotID    *string                `json:"created_bot_id"`
	OfferedAt       string                 `json:"offered_at"`
}

type botOfferResolvedNoticeMeta struct {
	OfferID             string  `json:"offer_id"`
	Status              string  `json:"status"`
	CreatedBotID        *string `json:"created_bot_id"`
	CreatedBotName      *string `json:"created_bot_name"`
	CreatedBotAvatarRef *string `json:"created_bot_avatar_ref"`
	ResolvedAt          string  `json:"resolved_at"`
}

const (
	maxOfferRoleRunes         = 500
	maxOfferAvatarRefRunes    = 256
	maxOfferInitialSoulRunes  = 8000
	maxOfferDefaultModelRunes = 128
)

var (
	validOfferEfforts = map[string]struct{}{
		"none": {}, "minimal": {}, "low": {}, "medium": {},
		"high": {}, "xhigh": {}, "max": {}, "ultra": {},
	}
	validOfferPermissionModes = map[string]struct{}{
		"inherit": {}, "ask": {}, "accept_edits": {}, "smart_auto": {}, "full_access": {},
	}
)

type validatedOfferFields struct {
	name           string
	harness        *sse.HarnessID
	effort         string
	permissionMode string
}

func validateBotCreateOfferRequest(req BotCreateOfferRequest) (validatedOfferFields, error) {
	cleanName, err := constants.ValidateBotName(req.Name)
	if err != nil {
		return validatedOfferFields{}, err
	}
	if utf8.RuneCountInString(req.Role) > maxOfferRoleRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("role length must be <= %d characters.", maxOfferRoleRunes))
	}
	if req.AvatarRef != nil && utf8.RuneCountInString(*req.AvatarRef) > maxOfferAvatarRefRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("avatar_ref length must be <= %d characters.", maxOfferAvatarRefRunes))
	}
	if utf8.RuneCountInString(req.InitialSoul) > maxOfferInitialSoulRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("initial_soul length must be <= %d characters.", maxOfferInitialSoulRunes))
	}
	if req.DefaultModel != nil && utf8.RuneCountInString(*req.DefaultModel) > maxOfferDefaultModelRunes {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("default_model length must be <= %d characters.", maxOfferDefaultModelRunes))
	}
	var harnessPtr *sse.HarnessID
	if req.DefaultHarnessID != nil {
		trimmed := strings.TrimSpace(string(*req.DefaultHarnessID))
		if trimmed == "antigravity" {
			h := sse.HarnessAgy
			harnessPtr = &h
		} else if sse.IsValidHarnessID(trimmed) {
			h := sse.HarnessID(trimmed)
			harnessPtr = &h
		} else {
			return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_harness_id %q.", string(*req.DefaultHarnessID)))
		}
	}
	effort := strings.TrimSpace(req.DefaultEffort)
	if effort == "" {
		effort = "medium"
	} else if _, ok := validOfferEfforts[effort]; !ok {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_effort %q.", req.DefaultEffort))
	}
	permMode := strings.TrimSpace(req.DefaultPermissionMode)
	if permMode == "" {
		permMode = "accept_edits"
	} else if _, ok := validOfferPermissionModes[permMode]; !ok {
		return validatedOfferFields{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid default_permission_mode %q.", req.DefaultPermissionMode))
	}
	return validatedOfferFields{
		name:           cleanName,
		harness:        harnessPtr,
		effort:         effort,
		permissionMode: permMode,
	}, nil
}

// CreateBotOffer persists a pending inline bot creation proposal into the
// session's JSONL v4 journal without silently creating any bot entity, and
// broadcasts a system.notice event on EventBus.
func (s *Service) CreateBotOffer(
	ctx context.Context,
	sessionID, proposerBotID string,
	runID *string,
	req BotCreateOfferRequest,
) (*BotCreateOfferResponse, error) {
	validated, err := validateBotCreateOfferRequest(req)
	if err != nil {
		return nil, err
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	proposerName, proposal, err := s.buildOfferProposal(ctx, proposerBotID, sessRow.HarnessID, validated, req)
	if err != nil {
		return nil, err
	}

	offerID := constants.MustNewPrefixedID("offer_")
	offeredAt := s.db.NowISO()
	node, err := s.journal.AppendNotice(ctx, sessionID, BotCreateOfferCode, fmt.Sprintf("Proposed creating bot %s.", proposal.Name), botCreateOfferNoticeMeta{
		OfferID:         offerID,
		ProposerBotID:   proposerBotID,
		ProposerBotName: proposerName,
		Proposal:        proposal,
		Status:          string(BotOfferPending),
		CreatedBotID:    nil,
		OfferedAt:       offeredAt,
	}, runID)
	if err != nil {
		return nil, err
	}

	if s.bus != nil && !s.bus.IsClosed() {
		_, _ = s.bus.Publish(sessionID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), runID, sse.BotOfferNoticeEventPayload{
			Code:    BotCreateOfferCode,
			OfferID: offerID,
			NodeID:  node.NodeID,
			Seq:     node.Seq,
		})
	}
	return &BotCreateOfferResponse{
		OfferID:         offerID,
		SessionID:       sessionID,
		NodeID:          node.NodeID,
		Seq:             node.Seq,
		ProposerBotID:   proposerBotID,
		ProposerBotName: proposerName,
		Proposal:        proposal,
		Status:          BotOfferPending,
		OfferedAt:       offeredAt,
	}, nil
}

func (s *Service) buildOfferProposal(
	ctx context.Context,
	proposerBotID, sessionHarness string,
	validated validatedOfferFields,
	req BotCreateOfferRequest,
) (string, BotCreateOfferProposal, error) {
	proposerName := proposerBotID
	var botDefaultHarness, botDefaultModel *string
	if botRow, bErr := s.requireBot(ctx, proposerBotID); bErr == nil {
		proposerName = botRow.Name
		dh := botRow.DefaultHarnessID
		botDefaultHarness = &dh
		botDefaultModel = botRow.DefaultModel
	}
	inheritedHarness := resolveOfferHarness(validated.harness, botDefaultHarness, sessionHarness)
	inheritedModel := req.DefaultModel
	if inheritedModel == nil && validated.harness == nil {
		inheritedModel = botDefaultModel
	}
	tools := BotOfferToolsConfig{Web: true, Browser: true, Terminal: true}
	if req.ToolsConfig != nil {
		tools = *req.ToolsConfig
	}
	projectIDs, err := s.resolveProjectRefs(ctx, req.ProjectIDs)
	if err != nil {
		return "", BotCreateOfferProposal{}, err
	}
	return proposerName, BotCreateOfferProposal{
		Name:                  validated.name,
		Role:                  strings.TrimSpace(req.Role),
		AvatarRef:             trimOptionalPtr(req.AvatarRef),
		InitialSoul:           strings.TrimSpace(req.InitialSoul),
		DefaultHarnessID:      inheritedHarness,
		DefaultModel:          trimOptionalPtr(inheritedModel),
		DefaultEffort:         validated.effort,
		DefaultFast:           req.DefaultFast,
		DefaultPermissionMode: validated.permissionMode,
		ProjectIDs:            projectIDs,
		ToolsConfig:           tools,
		ConnectorIDs:          dedupeTrimmed(req.ConnectorIDs),
	}, nil
}

// ResolveBotOffer persists the user's resolution (created / dismissed / pending)
// for an inline bot offer card (POST /v1/sessions/{sid}/bot-offers/{offer_id}).
func (s *Service) ResolveBotOffer(
	ctx context.Context,
	sessionID, offerID string,
	req ResolveBotOfferRequest,
) (*ResolveBotOfferResponse, error) {
	cleanOfferID := strings.TrimSpace(offerID)
	if cleanOfferID == "" {
		return nil, errno.InvalidRequest.WithMessage("offer_id must not be empty.")
	}
	if req.Status != BotOfferPending && req.Status != BotOfferCreated && req.Status != BotOfferDismissed {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsupported bot offer status %q.", req.Status))
	}
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	resolvedAt := s.db.NowISO()
	createdBotID := trimOptionalPtr(req.CreatedBotID)
	createdBotName := trimOptionalPtr(req.CreatedBotName)
	createdBotAvatar := trimOptionalPtr(req.CreatedBotAvatarRef)

	node, err := s.journal.AppendNotice(ctx, sessionID, BotCreateOfferResolvedCode, fmt.Sprintf("Bot offer %s updated to %s.", cleanOfferID, req.Status), botOfferResolvedNoticeMeta{
		OfferID:             cleanOfferID,
		Status:              string(req.Status),
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil)
	if err != nil {
		return nil, err
	}

	if s.bus != nil && !s.bus.IsClosed() {
		_, _ = s.bus.Publish(sessionID, sse.EventSystemNotice, sse.NormalizeHarnessID(sessRow.HarnessID), nil, sse.BotOfferResolvedEventPayload{
			Code:         BotCreateOfferResolvedCode,
			OfferID:      cleanOfferID,
			Status:       string(req.Status),
			CreatedBotID: createdBotID,
			NodeID:       node.NodeID,
			Seq:          node.Seq,
		})
	}
	if s.onBotOfferResolved != nil && (req.Status == BotOfferCreated || req.Status == BotOfferDismissed) {
		proposerBotID := s.findOfferProposerBotID(ctx, sessionID, cleanOfferID, sessRow.BotID)
		s.invokeBotOfferResolvedHook(ctx, BotOfferResolvedEvent{
			OfferID:        cleanOfferID,
			SessionID:      sessionID,
			ProposerBotID:  proposerBotID,
			Status:         req.Status,
			CreatedBotID:   createdBotID,
			CreatedBotName: createdBotName,
			ResolvedAt:     resolvedAt,
		})
	}
	return &ResolveBotOfferResponse{
		OfferID:             cleanOfferID,
		SessionID:           sessionID,
		NodeID:              node.NodeID,
		Seq:                 node.Seq,
		Status:              req.Status,
		CreatedBotID:        createdBotID,
		CreatedBotName:      createdBotName,
		CreatedBotAvatarRef: createdBotAvatar,
		ResolvedAt:          resolvedAt,
	}, nil
}

func (s *Service) invokeBotOfferResolvedHook(ctx context.Context, ev BotOfferResolvedEvent) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.WarnContext(ctx, "bot offer resolved hook panicked; ignoring best-effort notification",
				"offer_id", ev.OfferID, "session_id", ev.SessionID, "panic", r)
		}
	}()
	s.onBotOfferResolved(ctx, ev)
}

func (s *Service) findOfferProposerBotID(ctx context.Context, sessionID, offerID, fallbackBotID string) string {
	_, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil {
		return fallbackBotID
	}
	for i := len(recs) - 1; i >= 0; i-- {
		rec := recs[i]
		if rec == nil || rec.Kind != daljournal.KindSystemNotice {
			continue
		}
		var env struct {
			Code     string `json:"code"`
			Metadata struct {
				OfferID       string `json:"offer_id"`
				ProposerBotID string `json:"proposer_bot_id"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(rec.Data, &env); err != nil {
			continue
		}
		if env.Code == BotCreateOfferCode && env.Metadata.OfferID == offerID {
			if pid := strings.TrimSpace(env.Metadata.ProposerBotID); pid != "" {
				return pid
			}
		}
	}
	return fallbackBotID
}

func resolveOfferHarness(reqHarness *sse.HarnessID, botDefault *string, sessionHarness string) sse.HarnessID {
	if reqHarness != nil && sse.IsValidHarnessID(string(*reqHarness)) {
		return *reqHarness
	}
	if botDefault != nil && sse.IsValidHarnessID(*botDefault) {
		return sse.HarnessID(*botDefault)
	}
	return sse.NormalizeHarnessID(sessionHarness)
}

// resolveProjectRefs resolves caller-supplied project IDs or case-insensitive
// project names via a targeted WHERE query (avoiding a full projects table scan).
func (s *Service) resolveProjectRefs(ctx context.Context, rawRefs []string) ([]string, error) {
	cleaned := dedupeTrimmed(rawRefs)
	if len(cleaned) == 0 {
		return []string{}, nil
	}
	lowerRefs := make([]string, len(cleaned))
	for i, r := range cleaned {
		lowerRefs[i] = strings.ToLower(r)
	}
	var rows []struct {
		ID   string
		Name string
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.Project{}).
		Select("id, name").
		Where("id IN ? OR LOWER(name) IN ?", cleaned, lowerRefs).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]struct{}, len(rows))
	byName := make(map[string]string, len(rows))
	for _, p := range rows {
		byID[p.ID] = struct{}{}
		byName[strings.ToLower(p.Name)] = p.ID
	}
	out := make([]string, 0, len(cleaned))
	seen := make(map[string]struct{}, len(cleaned))
	for _, ref := range cleaned {
		target := ref
		if _, ok := byID[ref]; !ok {
			if mapped, ok2 := byName[strings.ToLower(ref)]; ok2 {
				target = mapped
			}
		}
		if _, dup := seen[target]; !dup {
			seen[target] = struct{}{}
			out = append(out, target)
		}
	}
	return out, nil
}

func dedupeTrimmed(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		t := strings.TrimSpace(item)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

func trimOptionalPtr(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	if t == "" {
		return nil
	}
	return &t
}
