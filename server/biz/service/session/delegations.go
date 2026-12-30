package session

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

const (
	maxDelegationSubWorkerDepth = 8
	maxDelegationBriefRunes     = 480
	maxDelegationActivityRunes  = 140
	delegationLookupBatchSize   = 500
)

func forEachIDBatch(ids []string, fn func(batch []string) error) error {
	for start := 0; start < len(ids); start += delegationLookupBatchSize {
		end := min(start+delegationLookupBatchSize, len(ids))
		if err := fn(ids[start:end]); err != nil {
			return err
		}
	}
	return nil
}

type delegationCandidate struct {
	key     string
	session *model.Session
	task    *model.DelegationTask
}

type delegationHydrateData struct {
	bots                  map[string]*model.Bot
	worktrees             map[string]*model.Worktree
	activeRuns            map[string]*model.Run
	latestRuns            map[string]*model.Run
	dispatches            map[string]*model.DelegationDispatch
	pendingBySession      map[string]*model.InboxItem
	subWorkerCountMap     map[string]int32
	pendingChildAsksCount map[string]int32
}

// IsSessionOrDescendant reports whether targetSessionID is equal to
// ancestorSessionID or is reachable as a delegated child session (via
// sessions.parent_session_id or delegation_tasks.coordinator_session_id) within the
// bounded delegation hierarchy depth.
func (s *Service) IsSessionOrDescendant(ctx context.Context, ancestorSessionID, targetSessionID string) (bool, error) {
	ancestor := strings.TrimSpace(ancestorSessionID)
	cur := strings.TrimSpace(targetSessionID)
	if ancestor == "" || cur == "" {
		return false, nil
	}
	if cur == ancestor {
		return true, nil
	}
	visited := map[string]struct{}{cur: {}}
	for depth := 0; depth < maxDelegationSubWorkerDepth; depth++ {
		sessRow, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.ParentSessionID).
			Where(s.db.ReaderQuery.Session.ID.Eq(cur)).
			First()
		if err != nil {
			return false, nil
		}
		next := ""
		if sessRow.ParentSessionID != nil {
			next = strings.TrimSpace(*sessRow.ParentSessionID)
		}
		if next == "" {
			taskRow, tErr := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
				Select(s.db.ReaderQuery.DelegationTask.CoordinatorSessionID).
				Where(s.db.ReaderQuery.DelegationTask.AssignedSessionID.Eq(cur)).
				Order(s.db.ReaderQuery.DelegationTask.UpdatedAt.Desc()).
				First()
			if tErr == nil && taskRow != nil {
				next = strings.TrimSpace(taskRow.CoordinatorSessionID)
			}
		}
		if next == "" {
			return false, nil
		}
		if next == ancestor {
			return true, nil
		}
		if _, seen := visited[next]; seen {
			return false, nil
		}
		visited[next] = struct{}{}
		cur = next
	}
	return false, nil
}

// ListSessionDelegations aggregates all child delegation sessions
// (sessions.parent_session_id = sid) and associated Swarm tasks
// (delegation_tasks.coordinator_session_id = sid), deduplicating and merging rows
// sharing the same worker session_id without N+1 queries.
func (s *Service) ListSessionDelegations(ctx context.Context, sessionID string) (*DelegationsResponse, error) {
	parentSess, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	childSessions, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(
			s.db.ReaderQuery.Session.ParentSessionID.Eq(sessionID),
			s.db.ReaderQuery.Session.ArchivedAt.IsNull(),
		).
		Order(s.db.ReaderQuery.Session.UpdatedAt.Desc(), s.db.ReaderQuery.Session.ID.Desc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list child delegation sessions for %q: %w", sessionID, err)
	}

	swarmTasks, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Where(s.db.ReaderQuery.DelegationTask.CoordinatorSessionID.Eq(sessionID)).
		Order(s.db.ReaderQuery.DelegationTask.UpdatedAt.Desc(), s.db.ReaderQuery.DelegationTask.ID.Desc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list swarm tasks for coordinator session %q: %w", sessionID, err)
	}

	candidates, err := s.mergeDelegationCandidates(ctx, childSessions, swarmTasks)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return &DelegationsResponse{Items: []DelegationItem{}}, nil
	}

	data, err := s.loadDelegationHydrateData(ctx, parentSess, candidates)
	if err != nil {
		return nil, err
	}

	now := s.db.Now()
	items := make([]DelegationItem, 0, len(candidates))
	for _, cand := range candidates {
		items = append(items, s.buildDelegationItem(parentSess, cand, data, now))
	}
	slices.SortStableFunc(items, compareDelegationItems)
	return &DelegationsResponse{Items: items}, nil
}

func (s *Service) mergeDelegationCandidates(
	ctx context.Context,
	childSessions []*model.Session,
	swarmTasks []*model.DelegationTask,
) ([]*delegationCandidate, error) {
	byKey := make(map[string]*delegationCandidate, len(childSessions)+len(swarmTasks))
	order := make([]*delegationCandidate, 0, len(childSessions)+len(swarmTasks))

	for _, sess := range childSessions {
		if sess == nil {
			continue
		}
		cand := &delegationCandidate{key: sess.ID, session: sess}
		byKey[sess.ID] = cand
		order = append(order, cand)
	}

	// Prefer active tasks over terminal tasks when multiple Swarm tasks target
	// the same worker session_id.
	sortedTasks := make([]*model.DelegationTask, 0, len(swarmTasks))
	for _, t := range swarmTasks {
		if t != nil {
			sortedTasks = append(sortedTasks, t)
		}
	}
	slices.SortStableFunc(sortedTasks, func(a, b *model.DelegationTask) int {
		aActive := isActiveSwarmTaskStatus(a.Status)
		bActive := isActiveSwarmTaskStatus(b.Status)
		if aActive != bActive {
			if aActive {
				return -1
			}
			return 1
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	missingSessionIDs := make(map[string]struct{})
	for _, task := range sortedTasks {
		key := "task:" + task.ID
		if task.AssignedSessionID != nil && strings.TrimSpace(*task.AssignedSessionID) != "" {
			key = strings.TrimSpace(*task.AssignedSessionID)
		}
		if existing, ok := byKey[key]; ok {
			if existing.task == nil {
				existing.task = task
			}
			continue
		}
		cand := &delegationCandidate{key: key, task: task}
		byKey[key] = cand
		order = append(order, cand)
		if task.AssignedSessionID != nil && strings.TrimSpace(*task.AssignedSessionID) != "" {
			missingSessionIDs[strings.TrimSpace(*task.AssignedSessionID)] = struct{}{}
		}
	}

	if len(missingSessionIDs) > 0 {
		if err := forEachIDBatch(mapKeys(missingSessionIDs), func(batch []string) error {
			extraSessions, qErr := s.db.ReaderQuery.Session.WithContext(ctx).
				Where(s.db.ReaderQuery.Session.ID.In(batch...)).
				Find()
			if qErr != nil {
				return fmt.Errorf("batch load assigned delegation sessions: %w", qErr)
			}
			for _, sess := range extraSessions {
				if cand, ok := byKey[sess.ID]; ok && cand.session == nil {
					cand.session = sess
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func (s *Service) loadDelegationHydrateData(
	ctx context.Context,
	parentSess *model.Session,
	candidates []*delegationCandidate,
) (*delegationHydrateData, error) {
	botIDSet := map[string]struct{}{parentSess.BotID: {}}
	wtIDSet := make(map[string]struct{})
	sessIDSet := make(map[string]struct{}, len(candidates))
	dispatchIDSet := make(map[string]struct{})

	for _, cand := range candidates {
		if cand.session != nil {
			sessIDSet[cand.session.ID] = struct{}{}
			botIDSet[cand.session.BotID] = struct{}{}
			if cand.session.OriginBotID != nil && strings.TrimSpace(*cand.session.OriginBotID) != "" {
				botIDSet[strings.TrimSpace(*cand.session.OriginBotID)] = struct{}{}
			}
			if cand.session.WorktreeID != nil && strings.TrimSpace(*cand.session.WorktreeID) != "" {
				wtIDSet[strings.TrimSpace(*cand.session.WorktreeID)] = struct{}{}
			}
		}
		if cand.task != nil {
			if cand.task.AssignedSessionID != nil && strings.TrimSpace(*cand.task.AssignedSessionID) != "" {
				sessIDSet[strings.TrimSpace(*cand.task.AssignedSessionID)] = struct{}{}
			}
			if cand.task.AssignedBotID != nil && strings.TrimSpace(*cand.task.AssignedBotID) != "" {
				botIDSet[strings.TrimSpace(*cand.task.AssignedBotID)] = struct{}{}
			}
			if cand.task.OriginBotID != nil && strings.TrimSpace(*cand.task.OriginBotID) != "" {
				botIDSet[strings.TrimSpace(*cand.task.OriginBotID)] = struct{}{}
			}
			if cand.task.WorktreeID != nil && strings.TrimSpace(*cand.task.WorktreeID) != "" {
				wtIDSet[strings.TrimSpace(*cand.task.WorktreeID)] = struct{}{}
			}
			if cand.task.ActiveDispatchID != nil && strings.TrimSpace(*cand.task.ActiveDispatchID) != "" {
				dispatchIDSet[strings.TrimSpace(*cand.task.ActiveDispatchID)] = struct{}{}
			}
		}
	}

	data := &delegationHydrateData{
		bots:                  make(map[string]*model.Bot, len(botIDSet)),
		worktrees:             make(map[string]*model.Worktree, len(wtIDSet)),
		activeRuns:            make(map[string]*model.Run),
		latestRuns:            make(map[string]*model.Run),
		dispatches:            make(map[string]*model.DelegationDispatch, len(dispatchIDSet)),
		pendingBySession:      make(map[string]*model.InboxItem),
		subWorkerCountMap:     make(map[string]int32, len(sessIDSet)),
		pendingChildAsksCount: make(map[string]int32, len(sessIDSet)),
	}

	if len(botIDSet) > 0 {
		if err := forEachIDBatch(mapKeys(botIDSet), func(batch []string) error {
			bots, qErr := s.db.ReaderQuery.Bot.WithContext(ctx).
				Where(s.db.ReaderQuery.Bot.ID.In(batch...)).
				Find()
			if qErr != nil {
				return fmt.Errorf("batch load bots for delegations: %w", qErr)
			}
			for _, b := range bots {
				data.bots[b.ID] = b
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if len(wtIDSet) > 0 {
		if err := forEachIDBatch(mapKeys(wtIDSet), func(batch []string) error {
			wts, qErr := s.db.ReaderQuery.Worktree.WithContext(ctx).
				Where(s.db.ReaderQuery.Worktree.ID.In(batch...)).
				Find()
			if qErr != nil {
				return fmt.Errorf("batch load worktrees for delegations: %w", qErr)
			}
			for _, w := range wts {
				data.worktrees[w.ID] = w
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if len(dispatchIDSet) > 0 {
		if err := forEachIDBatch(mapKeys(dispatchIDSet), func(batch []string) error {
			disps, qErr := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
				Where(s.db.ReaderQuery.DelegationDispatch.ID.In(batch...)).
				Find()
			if qErr != nil {
				return fmt.Errorf("batch load swarm dispatches for delegations: %w", qErr)
			}
			for _, d := range disps {
				data.dispatches[d.ID] = d
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}

	sessIDs := mapKeys(sessIDSet)
	if len(sessIDs) > 0 {
		if err := s.loadDelegationRuns(ctx, sessIDs, data); err != nil {
			return nil, err
		}
		if err := s.loadDelegationPendingInbox(ctx, sessIDs, data); err != nil {
			return nil, err
		}
		counts, childAskCounts, err := s.countRecursiveActiveSubWorkers(ctx, sessIDs)
		if err != nil {
			return nil, err
		}
		data.subWorkerCountMap = counts
		data.pendingChildAsksCount = childAskCounts
	}
	return data, nil
}

func (s *Service) loadDelegationRuns(ctx context.Context, sessIDs []string, data *delegationHydrateData) error {
	r := s.db.ReaderQuery.Run
	return forEachIDBatch(sessIDs, func(batch []string) error {
		runs, err := r.WithContext(ctx).
			Where(r.SessionID.In(batch...)).
			Order(r.CreatedAt.Desc(), r.ID.Desc()).
			Find()
		if err != nil {
			return fmt.Errorf("batch load runs for delegations: %w", err)
		}
		for _, run := range runs {
			if _, hasLatest := data.latestRuns[run.SessionID]; !hasLatest {
				data.latestRuns[run.SessionID] = run
			}
			if isActiveRunStatus(run.Status) {
				if _, hasActive := data.activeRuns[run.SessionID]; !hasActive {
					data.activeRuns[run.SessionID] = run
				}
			}
		}
		return nil
	})
}

func (s *Service) loadDelegationPendingInbox(ctx context.Context, sessIDs []string, data *delegationHydrateData) error {
	inb := s.db.ReaderQuery.InboxItem
	if err := forEachIDBatch(sessIDs, func(batch []string) error {
		directRows, err := inb.WithContext(ctx).
			Where(inb.SessionID.In(batch...), inb.State.Eq("pending")).
			Order(inb.CreatedAt.Asc(), inb.ID.Asc()).
			Find()
		if err != nil {
			return fmt.Errorf("batch load pending inbox items for delegations: %w", err)
		}
		for _, row := range directRows {
			if row.SessionID == nil || *row.SessionID == "" {
				continue
			}
			if _, exists := data.pendingBySession[*row.SessionID]; !exists {
				data.pendingBySession[*row.SessionID] = row
			}
		}
		return nil
	}); err != nil {
		return err
	}

	// Also catch pending inbox items linked to needs_you work items bound to
	// a delegated session even when inbox_items.session_id was omitted.
	missingInboxIDs := make(map[string]struct{})
	sessByMissingInbox := make(map[string]string)
	if err := forEachIDBatch(sessIDs, func(batch []string) error {
		var linked []struct {
			SessionID   string
			InboxItemID string
		}
		if err := s.db.ReaderDB.WithContext(ctx).
			Table("work_items AS w").
			Select("w.session_id AS session_id, l.inbox_item_id AS inbox_item_id").
			Joins("JOIN work_item_links AS l ON l.item_id = w.id").
			Joins("JOIN inbox_items AS i ON i.id = l.inbox_item_id").
			Where("w.session_id IN ? AND i.state = ?", batch, "pending").
			Order("i.created_at ASC, i.id ASC").
			Scan(&linked).Error; err != nil {
			return fmt.Errorf("batch load work item pending inbox links for delegations: %w", err)
		}
		for _, row := range linked {
			if row.SessionID == "" || row.InboxItemID == "" {
				continue
			}
			if _, exists := data.pendingBySession[row.SessionID]; exists {
				continue
			}
			missingInboxIDs[row.InboxItemID] = struct{}{}
			if _, seen := sessByMissingInbox[row.InboxItemID]; !seen {
				sessByMissingInbox[row.InboxItemID] = row.SessionID
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(missingInboxIDs) > 0 {
		if err := forEachIDBatch(mapKeys(missingInboxIDs), func(batch []string) error {
			extraRows, err := inb.WithContext(ctx).
				Where(inb.ID.In(batch...)).
				Order(inb.CreatedAt.Asc(), inb.ID.Asc()).
				Find()
			if err != nil {
				return fmt.Errorf("batch load linked pending inbox items for delegations: %w", err)
			}
			for _, row := range extraRows {
				sid := sessByMissingInbox[row.ID]
				if sid != "" {
					if _, exists := data.pendingBySession[sid]; !exists {
						data.pendingBySession[sid] = row
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// countRecursiveActiveSubWorkers performs a bounded, cycle-safe batched BFS
// starting from each direct child session to count both unique active
// descendant delegations and pending choice inbox asks owned by descendants.
func (s *Service) countRecursiveActiveSubWorkers(ctx context.Context, rootSessionIDs []string) (map[string]int32, map[string]int32, error) {
	counts := make(map[string]int32, len(rootSessionIDs))
	childAsks := make(map[string]int32, len(rootSessionIDs))
	if len(rootSessionIDs) == 0 {
		return counts, childAsks, nil
	}

	type childEdge struct {
		parentSessionID string
		dedupeKey       string
		childSessionID  string
		activeFromTask  bool
	}
	edgesByParent := make(map[string][]childEdge)
	allDescSessions := make(map[string]struct{})
	visitedParents := make(map[string]struct{}, len(rootSessionIDs))
	frontier := make([]string, 0, len(rootSessionIDs))
	for _, sid := range rootSessionIDs {
		visitedParents[sid] = struct{}{}
		frontier = append(frontier, sid)
	}

	for depth := 0; depth < maxDelegationSubWorkerDepth && len(frontier) > 0; depth++ {
		nextSet := make(map[string]struct{})

		if err := forEachIDBatch(frontier, func(batch []string) error {
			childSessRows, err := s.db.ReaderQuery.Session.WithContext(ctx).
				Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.ParentSessionID).
				Where(
					s.db.ReaderQuery.Session.ParentSessionID.In(batch...),
					s.db.ReaderQuery.Session.ArchivedAt.IsNull(),
				).
				Find()
			if err != nil {
				return fmt.Errorf("bfs child sessions at depth %d: %w", depth, err)
			}
			for _, cs := range childSessRows {
				if cs.ParentSessionID == nil || *cs.ParentSessionID == "" {
					continue
				}
				edgesByParent[*cs.ParentSessionID] = append(edgesByParent[*cs.ParentSessionID], childEdge{
					parentSessionID: *cs.ParentSessionID,
					dedupeKey:       cs.ID,
					childSessionID:  cs.ID,
				})
				allDescSessions[cs.ID] = struct{}{}
				if _, seen := visitedParents[cs.ID]; !seen {
					visitedParents[cs.ID] = struct{}{}
					nextSet[cs.ID] = struct{}{}
				}
			}

			childTaskRows, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
				Select(
					s.db.ReaderQuery.DelegationTask.ID,
					s.db.ReaderQuery.DelegationTask.CoordinatorSessionID,
					s.db.ReaderQuery.DelegationTask.AssignedSessionID,
					s.db.ReaderQuery.DelegationTask.Status,
				).
				Where(s.db.ReaderQuery.DelegationTask.CoordinatorSessionID.In(batch...)).
				Find()
			if err != nil {
				return fmt.Errorf("bfs child swarm tasks at depth %d: %w", depth, err)
			}
			for _, ct := range childTaskRows {
				key := "task:" + ct.ID
				childSID := ""
				if ct.AssignedSessionID != nil && strings.TrimSpace(*ct.AssignedSessionID) != "" {
					childSID = strings.TrimSpace(*ct.AssignedSessionID)
					key = childSID
					allDescSessions[childSID] = struct{}{}
					if _, seen := visitedParents[childSID]; !seen {
						visitedParents[childSID] = struct{}{}
						nextSet[childSID] = struct{}{}
					}
				}
				edgesByParent[ct.CoordinatorSessionID] = append(edgesByParent[ct.CoordinatorSessionID], childEdge{
					parentSessionID: ct.CoordinatorSessionID,
					dedupeKey:       key,
					childSessionID:  childSID,
					activeFromTask:  isActiveSwarmTaskStatus(ct.Status),
				})
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
		frontier = mapKeys(nextSet)
	}

	activeSessionSet := make(map[string]struct{})
	pendingChoiceIDsBySession := make(map[string][]string)
	if len(allDescSessions) > 0 {
		descIDs := mapKeys(allDescSessions)
		r := s.db.ReaderQuery.Run
		inb := s.db.ReaderQuery.InboxItem
		if err := forEachIDBatch(descIDs, func(batch []string) error {
			activeRunRows, err := r.WithContext(ctx).
				Select(r.SessionID).
				Where(
					r.SessionID.In(batch...),
					r.Status.In(
						string(scheduler.RunStatusQueued),
						string(scheduler.RunStatusRunning),
						string(scheduler.RunStatusWaitingForUser),
						string(scheduler.RunStatusWaitingForPeer),
					),
				).
				Find()
			if err != nil {
				return fmt.Errorf("load active runs for sub-worker count: %w", err)
			}
			for _, ar := range activeRunRows {
				activeSessionSet[ar.SessionID] = struct{}{}
			}
			pendingRows, err := inb.WithContext(ctx).
				Select(inb.ID, inb.Kind, inb.SessionID).
				Where(inb.SessionID.In(batch...), inb.State.Eq("pending")).
				Find()
			if err != nil {
				return fmt.Errorf("load pending inbox items for sub-worker count: %w", err)
			}
			for _, pr := range pendingRows {
				if pr.SessionID != nil && *pr.SessionID != "" {
					activeSessionSet[*pr.SessionID] = struct{}{}
					if pr.Kind == "choice" {
						pendingChoiceIDsBySession[*pr.SessionID] = append(pendingChoiceIDsBySession[*pr.SessionID], pr.ID)
					}
				}
			}
			return nil
		}); err != nil {
			return nil, nil, err
		}
	}

	for _, rootSID := range rootSessionIDs {
		activeKeys := make(map[string]struct{})
		descAskIDs := make(map[string]struct{})
		seenNodes := map[string]struct{}{rootSID: {}}
		queue := []string{rootSID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, e := range edgesByParent[cur] {
				if e.activeFromTask {
					activeKeys[e.dedupeKey] = struct{}{}
				} else if e.childSessionID != "" {
					if _, active := activeSessionSet[e.childSessionID]; active {
						activeKeys[e.dedupeKey] = struct{}{}
					}
				}
				if e.childSessionID != "" {
					for _, askID := range pendingChoiceIDsBySession[e.childSessionID] {
						descAskIDs[askID] = struct{}{}
					}
					if _, visited := seenNodes[e.childSessionID]; !visited {
						seenNodes[e.childSessionID] = struct{}{}
						queue = append(queue, e.childSessionID)
					}
				}
			}
		}
		counts[rootSID] = int32(len(activeKeys))
		childAsks[rootSID] = int32(len(descAskIDs))
	}
	return counts, childAsks, nil
}

func (s *Service) buildDelegationItem(
	parentSess *model.Session,
	cand *delegationCandidate,
	data *delegationHydrateData,
	now time.Time,
) DelegationItem {
	var (
		id        string
		sessionID string
		taskID    *string
		botID     string
		wtID      *string
		title     string
		brief     *string
		disp      *model.DelegationDispatch
	)
	if cand.session != nil {
		sessionID = cand.session.ID
		id = cand.session.ID
		botID = cand.session.BotID
		wtID = cand.session.WorktreeID
		title = strings.TrimSpace(cand.session.Title)
	}
	if cand.task != nil {
		tID := cand.task.ID
		taskID = &tID
		id = cand.task.ID
		if sessionID == "" && cand.task.AssignedSessionID != nil {
			sessionID = strings.TrimSpace(*cand.task.AssignedSessionID)
		}
		if botID == "" && cand.task.AssignedBotID != nil {
			botID = strings.TrimSpace(*cand.task.AssignedBotID)
		}
		if cand.task.WorktreeID != nil && strings.TrimSpace(*cand.task.WorktreeID) != "" {
			wtID = cand.task.WorktreeID
		}
		if t := strings.TrimSpace(cand.task.Title); t != "" {
			title = t
		}
		brief = extractDelegationBrief(cand.task.SpecJSON, s.redactor)
		if cand.task.ActiveDispatchID != nil {
			disp = data.dispatches[strings.TrimSpace(*cand.task.ActiveDispatchID)]
		}
	}

	botName := botID
	var botAvatarRef *string
	if b := data.bots[botID]; b != nil {
		if pure := strings.TrimLeft(strings.TrimSpace(b.Name), "@"); pure != "" {
			botName = pure
		}
		botAvatarRef = sse.CloneStringPtr(b.AvatarRef)
	}
	if title == "" {
		title = botName
	}

	var originBotID string
	switch {
	case cand.task != nil && cand.task.OriginBotID != nil && strings.TrimSpace(*cand.task.OriginBotID) != "":
		originBotID = strings.TrimSpace(*cand.task.OriginBotID)
	case cand.session != nil && cand.session.OriginBotID != nil && strings.TrimSpace(*cand.session.OriginBotID) != "":
		originBotID = strings.TrimSpace(*cand.session.OriginBotID)
	default:
		originBotID = parentSess.BotID
	}
	var originBotName *string
	if ob := data.bots[originBotID]; ob != nil {
		if pure := strings.TrimLeft(strings.TrimSpace(ob.Name), "@"); pure != "" {
			originBotName = &pure
		}
	}

	var branch *string
	if wtID != nil {
		if wt := data.worktrees[strings.TrimSpace(*wtID)]; wt != nil && strings.TrimSpace(wt.Branch) != "" {
			br := strings.TrimSpace(wt.Branch)
			branch = &br
		}
	}

	activeRun := data.activeRuns[sessionID]
	latestRun := data.latestRuns[sessionID]
	pendingInb := data.pendingBySession[sessionID]
	pendingDecision := buildDelegationPendingDecision(pendingInb, s.redactor)

	status := resolveDelegationStatus(cand, activeRun, latestRun, pendingDecision)
	currentActivity := s.resolveDelegationActivity(sessionID, activeRun, disp, pendingDecision)
	startedAt, elapsedSec := resolveDelegationTiming(cand, activeRun, latestRun, disp, status, now)

	return DelegationItem{
		ID:                    id,
		SessionID:             sessionID,
		TaskID:                taskID,
		BotID:                 botID,
		BotName:               botName,
		BotAvatarRef:          botAvatarRef,
		OriginBotName:         originBotName,
		Title:                 title,
		Status:                status,
		CurrentActivity:       currentActivity,
		StartedAt:             startedAt,
		ElapsedSeconds:        elapsedSec,
		Branch:                branch,
		SubWorkerCount:        data.subWorkerCountMap[sessionID],
		Brief:                 brief,
		PendingDecision:       pendingDecision,
		PendingChildAsksCount: data.pendingChildAsksCount[sessionID],
	}
}

func resolveDelegationStatus(
	cand *delegationCandidate,
	activeRun, latestRun *model.Run,
	pendingDecision *DelegationPendingDecision,
) DelegationStatus {
	// Hard invariant: once a delegation task reaches a terminal status
	// (completed/failed/cancelled), child asks or linked pending cards MUST
	// NEVER overwrite its status back to needs_you; pending_child_asks_count
	// surfaces descendant asks separately.
	if cand.task != nil {
		switch strings.TrimSpace(cand.task.Status) {
		case "completed":
			return DelegationStatusCompleted
		case "failed", "cancelled":
			return DelegationStatusFailed
		}
	}
	if pendingDecision != nil {
		return DelegationStatusNeedsYou
	}
	if activeRun != nil {
		if activeRun.Status == string(scheduler.RunStatusWaitingForUser) {
			return DelegationStatusNeedsYou
		}
		return DelegationStatusRunning
	}
	if cand.task != nil {
		return DelegationStatusRunning
	}
	if latestRun != nil {
		switch latestRun.Status {
		case string(scheduler.RunStatusCompleted):
			return DelegationStatusCompleted
		case string(scheduler.RunStatusFailed), string(scheduler.RunStatusCancelled), string(scheduler.RunStatusInterrupted):
			return DelegationStatusFailed
		case string(scheduler.RunStatusWaitingForUser):
			return DelegationStatusNeedsYou
		default:
			return DelegationStatusRunning
		}
	}
	if cand.session != nil && cand.session.LatestSeq > 0 {
		return DelegationStatusCompleted
	}
	return DelegationStatusRunning
}

func (s *Service) resolveDelegationActivity(
	sessionID string,
	activeRun *model.Run,
	disp *model.DelegationDispatch,
	pendingDecision *DelegationPendingDecision,
) *string {
	if s.scheduler != nil {
		if activeRun != nil {
			if phrase := s.scheduler.CurrentActivityForRun(activeRun.ID); phrase != nil {
				return phrase
			}
		}
		if sessionID != "" {
			if phrase := s.scheduler.CurrentActivityForSession(sessionID); phrase != nil {
				return phrase
			}
		}
	}
	if pendingDecision != nil && strings.TrimSpace(pendingDecision.Question) != "" {
		phrase := s.redactor.RedactAndTruncate("Waiting for approval: "+pendingDecision.Question, maxDelegationActivityRunes)
		return &phrase
	}
	if disp != nil && disp.ProgressNote != nil && strings.TrimSpace(*disp.ProgressNote) != "" {
		phrase := s.redactor.RedactAndTruncate(strings.Join(strings.Fields(*disp.ProgressNote), " "), maxDelegationActivityRunes)
		return &phrase
	}
	return nil
}

func resolveDelegationTiming(
	cand *delegationCandidate,
	activeRun, latestRun *model.Run,
	disp *model.DelegationDispatch,
	status DelegationStatus,
	now time.Time,
) (startedAt string, elapsedSeconds int64) {
	candidates := make([]string, 0, 4)
	if disp != nil && strings.TrimSpace(disp.StartedAt) != "" {
		candidates = append(candidates, disp.StartedAt)
	}
	if cand.task != nil && strings.TrimSpace(cand.task.CreatedAt) != "" {
		candidates = append(candidates, cand.task.CreatedAt)
	}
	if cand.session != nil && strings.TrimSpace(cand.session.CreatedAt) != "" {
		candidates = append(candidates, cand.session.CreatedAt)
	}
	if activeRun != nil {
		if activeRun.StartedAt != nil && strings.TrimSpace(*activeRun.StartedAt) != "" {
			candidates = append(candidates, *activeRun.StartedAt)
		} else if strings.TrimSpace(activeRun.CreatedAt) != "" {
			candidates = append(candidates, activeRun.CreatedAt)
		}
	} else if latestRun != nil {
		if latestRun.StartedAt != nil && strings.TrimSpace(*latestRun.StartedAt) != "" {
			candidates = append(candidates, *latestRun.StartedAt)
		} else if strings.TrimSpace(latestRun.CreatedAt) != "" {
			candidates = append(candidates, latestRun.CreatedAt)
		}
	}
	if len(candidates) > 0 {
		startedAt = candidates[0]
		for _, c := range candidates[1:] {
			if c < startedAt {
				startedAt = c
			}
		}
	} else {
		startedAt = dal.FormatISO(now)
	}

	startTime, err := dal.ParseISO(startedAt)
	if err != nil {
		return startedAt, 0
	}
	endTime := now.UTC()
	if status == DelegationStatusCompleted || status == DelegationStatusFailed {
		var endStr string
		switch {
		case disp != nil && disp.EndedAt != nil && strings.TrimSpace(*disp.EndedAt) != "":
			endStr = *disp.EndedAt
		case latestRun != nil && latestRun.EndedAt != nil && strings.TrimSpace(*latestRun.EndedAt) != "":
			endStr = *latestRun.EndedAt
		case cand.task != nil && strings.TrimSpace(cand.task.UpdatedAt) != "":
			endStr = cand.task.UpdatedAt
		case cand.session != nil && strings.TrimSpace(cand.session.UpdatedAt) != "":
			endStr = cand.session.UpdatedAt
		}
		if endStr != "" {
			if parsedEnd, pErr := dal.ParseISO(endStr); pErr == nil {
				endTime = parsedEnd
			}
		}
	}
	secs := int64(endTime.Sub(startTime).Seconds())
	if secs < 0 {
		secs = 0
	}
	return startedAt, secs
}

func buildDelegationPendingDecision(inb *model.InboxItem, redactor *eventbus.SecretRedactor) *DelegationPendingDecision {
	if inb == nil {
		return nil
	}
	askID := inb.ID
	question := strings.TrimSpace(inb.Title)
	options := []string{}

	switch inb.Kind {
	case "choice":
		var cp struct {
			CommentID string `json:"comment_id"`
			Question  string `json:"question"`
			Options   []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			} `json:"options"`
		}
		if json.Unmarshal([]byte(inb.PayloadJSON), &cp) == nil {
			if strings.TrimSpace(cp.CommentID) != "" {
				askID = strings.TrimSpace(cp.CommentID)
			}
			if strings.TrimSpace(cp.Question) != "" {
				question = strings.TrimSpace(cp.Question)
			}
			for _, opt := range cp.Options {
				label := strings.TrimSpace(opt.Label)
				if label == "" {
					label = strings.TrimSpace(opt.ID)
				}
				if label != "" {
					options = append(options, redactor.RedactText(label))
				}
			}
		}
	case "cmd", "soul_edit":
		if inb.CallID != nil && strings.TrimSpace(*inb.CallID) != "" {
			askID = strings.TrimSpace(*inb.CallID)
		}
		if s := strings.TrimSpace(inb.Summary); s != "" {
			question = s
		}
		options = []string{"allow", "deny"}
	default:
		if s := strings.TrimSpace(inb.Summary); s != "" {
			question = s
		}
	}

	if question == "" {
		question = inb.ID
	}
	return &DelegationPendingDecision{
		InboxItemID: inb.ID,
		AskID:       askID,
		Question:    redactor.RedactText(question),
		Options:     options,
		ArgsHash:    sse.CloneStringPtr(inb.ArgsHash),
		Revision:    inb.Revision,
	}
}

func extractDelegationBrief(rawSpec string, redactor *eventbus.SecretRedactor) *string {
	trimmed := strings.TrimSpace(rawSpec)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil && len(obj) > 0 {
		for _, key := range []string{"brief", "instructions", "prompt", "description", "spec", "goal", "summary", "body"} {
			if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
				out := redactor.RedactAndTruncate(strings.TrimSpace(s), maxDelegationBriefRunes)
				return &out
			}
		}
		scrubbed := sse.RedactEventPayload(redactor, json.RawMessage(trimmed))
		out := redactor.RedactAndTruncate(string(scrubbed), maxDelegationBriefRunes)
		return &out
	}
	var strVal string
	if err := json.Unmarshal([]byte(trimmed), &strVal); err == nil && strings.TrimSpace(strVal) != "" {
		out := redactor.RedactAndTruncate(strings.TrimSpace(strVal), maxDelegationBriefRunes)
		return &out
	}
	out := redactor.RedactAndTruncate(trimmed, maxDelegationBriefRunes)
	return &out
}

func isActiveRunStatus(status string) bool {
	switch scheduler.RunStatus(status) {
	case scheduler.RunStatusQueued,
		scheduler.RunStatusRunning,
		scheduler.RunStatusWaitingForUser,
		scheduler.RunStatusWaitingForPeer:
		return true
	default:
		return false
	}
}

func isActiveSwarmTaskStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case "pending", "running", "blocked":
		return true
	default:
		return false
	}
}

func delegationStatusRank(st DelegationStatus) int {
	switch st {
	case DelegationStatusNeedsYou:
		return 0
	case DelegationStatusRunning:
		return 1
	case DelegationStatusFailed:
		return 2
	default:
		return 3
	}
}

func compareDelegationItems(a, b DelegationItem) int {
	if ra, rb := delegationStatusRank(a.Status), delegationStatusRank(b.Status); ra != rb {
		if ra < rb {
			return -1
		}
		return 1
	}
	if a.StartedAt != b.StartedAt {
		if a.StartedAt > b.StartedAt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}
