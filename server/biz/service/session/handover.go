package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const maxBranchAncestorHops = 64

// ForkSession creates a new session forked from sessionID in btw, handoff,
// branch, standalone, or edit_fork mode while holding the source session lock.
func (s *Service) ForkSession(ctx context.Context, sessionID string, req ForkRequest) (*ForkResponse, error) {
	mu := s.scheduler.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()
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

type forkPlan struct {
	mode       ForkMode
	strategy   HandoffStrategy
	harness    HarnessID
	kind       Kind
	ephemeral  bool
	forkPoint  *string
	title      string
	useHandoff bool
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
		strategy = HandoffLatestStatus
	}
	targetHarness := resolveForkHarness(source, targetBot, req)
	kind := KindProject
	ephemeral := false
	if mode == ForkModeBtw {
		kind = KindBtw
		ephemeral = true
	}
	forkPoint := cloneStringPtr(source.ActiveHeadNodeID)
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
		updates := map[string]any{
			"session_kind": string(KindProject),
			"ephemeral":    int64(0),
			"revision":     live.Revision + 1,
			"updated_at":   now,
		}
		if req.Title != nil {
			updates["title"] = strings.TrimSpace(*req.Title)
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).Updates(updates); uErr != nil {
			return nil, fmt.Errorf("promote session %q: %w", sessionID, uErr)
		}
		rev := live.Revision + 1
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]any{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &rev,
			Patch:    map[string]any{"session_kind": string(KindProject), "ephemeral": false},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sessionID)
}

// MergeSideChat appends a structured summary (or verbatim tail) from a btw
// side-chat to the tail of its parent session (preserving parent KV cache)
// and archives the side-chat.
func (s *Service) MergeSideChat(
	ctx context.Context,
	mainSessionID, sideChatID string,
	req MergeSideChatRequest,
) (*MergeSideChatResponse, error) {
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

	mode := req.Mode
	if mode == "" {
		mode = SideChatMergeSummary
	}
	_, sideRecs, err := s.journal.ReadActiveRecords(ctx, sideRow.ID)
	if err != nil {
		return nil, err
	}
	prefixCount := s.resolveSideChatPrefixCount(ctx, mainRow, sideRow, sideRecs)
	summary, turnsMerged := CompileSideChatMerge(sideRecs, sideRow.ID, prefixCount, mode, req.Conclusion)

	mergedNode, err := s.journal.AppendNotice(ctx, mainRow.ID, "side_chat.merged", summary, map[string]any{
		"side_chat_session_id": sideRow.ID,
		"mode":                 string(mode),
		"turns_merged":         turnsMerged,
	}, nil)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sideRow.ID)).First()
		if lErr != nil || live.ArchivedAt != nil {
			return nil, nil
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sideRow.ID)).Updates(map[string]any{
			"archived_at": now,
			"revision":    live.Revision + 1,
			"updated_at":  now,
		}); uErr != nil {
			return nil, uErr
		}
		rev := live.Revision + 1
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sideRow.ID,
			Scope:    map[string]any{"bot_id": live.BotID, "session_id": sideRow.ID},
			Revision: &rev,
			Patch:    map[string]any{"archived_at": now},
		}}, nil
	})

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
	s.appendInPlaceHandoverNotice(ctx, source.ID, prevBotID, targetBot, policy, pendingSwitch, req.Instruction)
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
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).Updates(map[string]any{
			"bot_id":                 targetBotID,
			"pending_harness_switch": pendingSwitch,
			"revision":               newRev,
			"updated_at":             now,
		}); uErr != nil {
			return nil, fmt.Errorf("update session bot ownership: %w", uErr)
		}
		events := []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]any{"bot_id": targetBotID, "session_id": sessionID},
			Revision: &newRev,
			Patch:    map[string]any{"bot_id": targetBotID, "pending_harness_switch": pendingSwitch},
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
) {
	noticeText := fmt.Sprintf("Handed session ownership to %s.", targetBot.Name)
	if instruction != nil && strings.TrimSpace(*instruction) != "" {
		noticeText += " Instruction: " + strings.TrimSpace(*instruction)
	}
	_, _ = s.journal.AppendNotice(ctx, sessionID, "session.handover", noticeText, map[string]any{
		"from_bot_id":            prevBotID,
		"to_bot_id":              targetBot.ID,
		"to_bot_name":            targetBot.Name,
		"harness_policy":         string(policy),
		"pending_harness_switch": pendingSwitch,
	}, nil)
}

func (s *Service) submitOptionalInstruction(ctx context.Context, sessionID string, instruction *string) (*string, *string, error) {
	if instruction == nil || strings.TrimSpace(*instruction) == "" {
		return nil, nil, nil
	}
	sub, err := s.scheduler.SubmitMessage(ctx, sessionID, RunInputItem{
		InputID:    constants.MustNewPrefixedID("inp_"),
		Text:       strings.TrimSpace(*instruction),
		SourceKind: "app",
	}, DeliveryAuto, "user", nil)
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

type handoverForkResult struct {
	newSessionID  string
	prevBotID     string
	sourceBotName string
	wtUpdated     bool
	summary       string
	note          string
}

func (s *Service) createHandoverForkLocked(
	ctx context.Context,
	sourceID string,
	targetBot *model.Bot,
	req HandoverRequest,
) (*handoverForkResult, error) {
	mu := s.scheduler.SessionLock(sourceID)
	mu.Lock()
	defer mu.Unlock()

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
		strategy = HandoffLatestStatus
	}
	forkPoint := cloneStringPtr(liveSource.ActiveHeadNodeID)
	title := buildHandoverTitle(liveSource, sourceBot, targetBot)
	newRow, err := s.insertForkedSessionRow(ctx, liveSource, targetBot, NormalizeHarnessID(targetBot.DefaultHarnessID), KindProject, false, forkPoint, title, true)
	if err != nil {
		return nil, err
	}
	wtUpdated := s.maybeTransferWorktreeOwner(ctx, liveSource.WorktreeID, targetBot.ID, req.TransferWorktree)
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

func (s *Service) maybeTransferWorktreeOwner(ctx context.Context, worktreeID *string, targetBotID string, transferFlag *bool) bool {
	if (transferFlag != nil && !*transferFlag) || worktreeID == nil {
		return false
	}
	now := s.db.NowISO()
	updated := false
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		ev, ok, err := transferWorktreeOwnerTx(ctx, tx, *worktreeID, targetBotID, now)
		if err != nil || !ok {
			return nil, err
		}
		updated = true
		return []dal.OutboxEvent{ev}, nil
	})
	return updated
}

func (s *Service) writeBidirectionalHandoverNotices(
	ctx context.Context,
	source *model.Session,
	sourceBot *model.Bot,
	target *model.Session,
	targetBot *model.Bot,
	forkPoint *string,
	strategy HandoffStrategy,
	cwd, effModel, note string,
) (string, error) {
	if _, err := s.journal.InitSession(ctx, target.ID, cwd, targetBot.Name, effModel, &source.ID, forkPoint); err != nil {
		return "", err
	}
	_, srcRecs, err := s.journal.ReadChainToNode(ctx, source.ID, forkPoint)
	if err != nil {
		return "", err
	}
	summary := CompileHandoffPack(HandoffPackInput{
		Strategy:           strategy,
		SourceSessionID:    source.ID,
		ForkedAtNodeID:     forkPoint,
		SourceBotName:      sourceBot.Name,
		SourceSessionTitle: strings.TrimSpace(source.Title),
		Note:               note,
		Records:            srcRecs,
	})
	meta := map[string]any{
		"source_session_id": source.ID,
		"source_bot_id":     sourceBot.ID,
		"source_bot_name":   sourceBot.Name,
		"target_session_id": target.ID,
		"target_bot_id":     targetBot.ID,
		"target_bot_name":   targetBot.Name,
		"forked_at_node_id": forkPoint,
		"strategy":          string(strategy),
		"note":              note,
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
	strategy HandoffStrategy,
	cwd, agent, effModel string,
) (string, int, error) {
	if _, err := s.journal.InitSession(ctx, target.ID, cwd, agent, effModel, &source.ID, forkPoint); err != nil {
		return "", 0, err
	}
	_, srcRecs, err := s.journal.ReadChainToNode(ctx, source.ID, forkPoint)
	if err != nil {
		return "", 0, err
	}
	summary := CompileHandoffPack(HandoffPackInput{
		Strategy:        strategy,
		SourceSessionID: source.ID,
		ForkedAtNodeID:  forkPoint,
		Records:         srcRecs,
	})
	if _, err := s.journal.AppendNotice(ctx, target.ID, "handoff.pack", summary, map[string]any{
		"source_session_id": source.ID,
		"forked_at_node_id": forkPoint,
		"strategy":          string(strategy),
	}, nil); err != nil {
		return "", 0, err
	}
	return summary, 1, nil
}

func (s *Service) insertForkedSessionRow(
	ctx context.Context,
	source *model.Session,
	targetBot *model.Bot,
	targetHarness HarnessID,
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
		modelOverride = cloneStringPtr(source.ModelOverride)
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
		ProjectID:              cloneStringPtr(source.ProjectID),
		WorktreeID:             cloneStringPtr(source.WorktreeID),
		HarnessID:              string(targetHarness),
		ForkedFromSessionID:    &srcID,
		ForkedAtNodeID:         cloneStringPtr(forkPoint),
		Ephemeral:              boolToInt64(ephemeral),
		Title:                  title,
		ModelOverride:          modelOverride,
		EffortOverride:         cloneStringPtr(source.EffortOverride),
		FastOverride:           fastOverride,
		PermissionModeOverride: cloneStringPtr(source.PermissionModeOverride),
		ComputerTargetOverride: cloneStringPtr(source.ComputerTargetOverride),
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
			Scope:    map[string]any{"bot_id": targetBot.ID, "session_id": newID},
			Revision: &rev,
			Patch:    map[string]any{"forked_from_session_id": source.ID, "session_kind": string(kind)},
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
	if _, uErr := tx.Worktree.WithContext(ctx).Where(tx.Worktree.ID.Eq(worktreeID)).Updates(map[string]any{
		"owner_bot_id": targetBotID,
		"revision":     nextRev,
		"updated_at":   now,
	}); uErr != nil {
		return dal.OutboxEvent{}, false, fmt.Errorf("update worktree %q owner: %w", worktreeID, uErr)
	}
	return dal.OutboxEvent{
		Entity:   "worktree",
		Action:   dal.ChangeActionUpdated,
		EntityID: wt.ID,
		Scope:    map[string]any{"project_id": wt.ProjectID, "worktree_id": wt.ID},
		Revision: &nextRev,
		Patch:    map[string]any{"owner_bot_id": targetBotID},
	}, true, nil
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
			ForkedFromSessionID: cloneStringPtr(r.ForkedFromSessionID),
			ForkedAtNodeID:      cloneStringPtr(r.ForkedAtNodeID),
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

func (s *Service) resolveSideChatPrefixCount(
	ctx context.Context,
	mainRow, sideRow *model.Session,
	sideRecs []*journal.Record,
) int {
	for i, rec := range sideRecs {
		if rec != nil && rec.Kind == journal.KindSystemNotice && isHandoffPackFrom(rec.Data, mainRow.ID) {
			return i + 1
		}
	}
	if sideRow.ForkedAtNodeID == nil || *sideRow.ForkedAtNodeID == "" {
		return 0
	}
	chain, _, err := s.journal.ReadChainToNode(ctx, mainRow.ID, sideRow.ForkedAtNodeID)
	if err != nil {
		return 0
	}
	return len(chain)
}

func isHandoffPackFrom(raw json.RawMessage, mainSessionID string) bool {
	var notice struct {
		Code     string         `json:"code"`
		Metadata map[string]any `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &notice); err != nil {
		return false
	}
	if notice.Code != "handoff.pack" && notice.Code != "handoff.received" {
		return false
	}
	src, _ := notice.Metadata["source_session_id"].(string)
	return src == mainSessionID
}

func resolveForkHarness(source *model.Session, targetBot *model.Bot, req ForkRequest) HarnessID {
	if req.TargetHarness != nil && IsValidHarnessID(string(*req.TargetHarness)) {
		return *req.TargetHarness
	}
	if req.TargetBotID != nil && strings.TrimSpace(*req.TargetBotID) != "" {
		return NormalizeHarnessID(targetBot.DefaultHarnessID)
	}
	return NormalizeHarnessID(source.HarnessID)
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
	return truncateRunes(out, 200)
}

func buildHandoverTitle(source *model.Session, sourceBot, targetBot *model.Bot) string {
	base := strings.TrimSpace(source.Title)
	if base == "" {
		base = sourceBot.Name
	}
	return truncateRunes(base+" → "+targetBot.Name, 200)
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
