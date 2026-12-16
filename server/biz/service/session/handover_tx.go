package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
