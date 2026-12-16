package session

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

const maxBranchAncestorHops = 64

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
