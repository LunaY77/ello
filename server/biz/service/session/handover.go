package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
) {
	noticeText := fmt.Sprintf("Handed session ownership to %s.", targetBot.Name)
	if instruction != nil && strings.TrimSpace(*instruction) != "" {
		noticeText += " Instruction: " + strings.TrimSpace(*instruction)
	}
	_, _ = s.journal.AppendNotice(ctx, sessionID, "session.handover", noticeText, sessionHandoverNoticeMeta{
		FromBotID:            prevBotID,
		ToBotID:              targetBot.ID,
		ToBotName:            targetBot.Name,
		HarnessPolicy:        string(policy),
		PendingHarnessSwitch: pendingSwitch,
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
