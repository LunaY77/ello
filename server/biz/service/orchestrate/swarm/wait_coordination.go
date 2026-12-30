package swarm

// In-process synchronous delegation waiter registry, inline coordinator wake
// consumption, and O(1) batch task hydration.

import (
	"context"
	"errors"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/pkg/constants"
)

type swarmTaskWakeEvent struct {
	status          TaskStatus
	inlineMessageID string
}

type swarmTaskWaiter struct {
	ctx             context.Context
	taskID          string
	callerSessionID string
	callerRunID     *string
	until           WaitUntilMode
	ch              chan swarmTaskWakeEvent
}

type swarmTaskWaiterRegistry struct {
	mu       sync.Mutex
	waiters  map[string][]*swarmTaskWaiter
	closed   bool
	closedCh chan struct{}
}

func newSwarmTaskWaiterRegistry() *swarmTaskWaiterRegistry {
	return &swarmTaskWaiterRegistry{
		waiters:  make(map[string][]*swarmTaskWaiter),
		closedCh: make(chan struct{}),
	}
}

func (r *swarmTaskWaiterRegistry) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	clear(r.waiters)
	close(r.closedCh)
	r.mu.Unlock()
}

func (r *swarmTaskWaiterRegistry) count() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	total := 0
	for _, list := range r.waiters {
		total += len(list)
	}
	return total
}

func (r *swarmTaskWaiterRegistry) register(w *swarmTaskWaiter) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.waiters[w.taskID] = append(r.waiters[w.taskID], w)
	return true
}

func (r *swarmTaskWaiterRegistry) unregisterAndDrain(w *swarmTaskWaiter) (swarmTaskWakeEvent, bool) {
	r.mu.Lock()
	list := r.waiters[w.taskID]
	for i, cand := range list {
		if cand == w {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(r.waiters, w.taskID)
	} else {
		r.waiters[w.taskID] = list
	}
	select {
	case ev := <-w.ch:
		r.mu.Unlock()
		return ev, true
	default:
		r.mu.Unlock()
		return swarmTaskWakeEvent{}, false
	}
}

func (r *swarmTaskWaiterRegistry) wake(taskID, coordinatorSessionID string, ev swarmTaskWakeEvent) (bool, string) {
	if r == nil || strings.TrimSpace(taskID) == "" {
		return false, ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false, ""
	}
	list := r.waiters[taskID]
	if len(list) == 0 {
		return false, ""
	}
	var (
		coordinatorWokenInline bool
		wokenRunID             string
	)
	kept := make([]*swarmTaskWaiter, 0, len(list))
	for _, w := range list {
		done, _ := evaluateWaitCondition(ev.status, w.until)
		if !done {
			kept = append(kept, w)
			continue
		}
		if w.ctx != nil && w.ctx.Err() != nil {
			continue
		}
		deliverEv := ev
		if w.callerSessionID != coordinatorSessionID {
			deliverEv.inlineMessageID = ""
		}
		select {
		case w.ch <- deliverEv:
			if w.callerSessionID == coordinatorSessionID && coordinatorSessionID != "" {
				coordinatorWokenInline = true
				if w.callerRunID != nil && strings.TrimSpace(*w.callerRunID) != "" {
					wokenRunID = strings.TrimSpace(*w.callerRunID)
				}
			}
		default:
		}
	}
	if len(kept) == 0 {
		delete(r.waiters, taskID)
	} else {
		r.waiters[taskID] = kept
	}
	return coordinatorWokenInline, wokenRunID
}

// Close cancels all active synchronous task waiters during server shutdown.
func (s *Service) Close() {
	if s != nil && s.taskWaiters != nil {
		s.taskWaiters.close()
	}
}

// PendingTaskWaiterCount returns the number of active synchronous task waiters.
func (s *Service) PendingTaskWaiterCount() int {
	if s == nil || s.taskWaiters == nil {
		return 0
	}
	return s.taskWaiters.count()
}

func (s *Service) wakeTaskWaiters(task *model.DelegationTask, status TaskStatus, inlineMessageID string) (bool, string) {
	if s == nil || s.taskWaiters == nil || task == nil {
		return false, ""
	}
	return s.taskWaiters.wake(task.ID, strings.TrimSpace(task.CoordinatorSessionID), swarmTaskWakeEvent{
		status:          status,
		inlineMessageID: inlineMessageID,
	})
}

func (s *Service) consumeCoordinatorWakeIfApplicable(
	ctx context.Context,
	row *model.DelegationTask,
	callerSessionID, callerRunID, alreadyConsumedMsgID string,
) string {
	if strings.TrimSpace(alreadyConsumedMsgID) != "" {
		return strings.TrimSpace(alreadyConsumedMsgID)
	}
	if s == nil || s.db == nil || row == nil || row.ActiveDispatchID == nil {
		return ""
	}
	coordSID := strings.TrimSpace(row.CoordinatorSessionID)
	cleanCaller := strings.TrimSpace(callerSessionID)
	dispID := strings.TrimSpace(*row.ActiveDispatchID)
	if coordSID == "" || cleanCaller == "" || cleanCaller != coordSID || dispID == "" {
		return ""
	}
	compCtx := context.WithoutCancel(ctx)
	bm := s.db.ReaderQuery.BotMessage
	msg, err := bm.WithContext(compCtx).
		Where(bm.ToSessionID.Eq(coordSID), bm.DispatchID.Eq(dispID), bm.Status.In("pending", "delivered")).
		Order(bm.CreatedAt.Desc(), bm.ID.Desc()).
		First()
	if err != nil || msg == nil {
		return ""
	}
	now := s.db.NowISO()
	deliveredAt := now
	if msg.DeliveredAt != nil && strings.TrimSpace(*msg.DeliveredAt) != "" {
		deliveredAt = strings.TrimSpace(*msg.DeliveredAt)
	}
	opID := "swarm_wait:" + msg.ID
	if cleanRun := strings.TrimSpace(callerRunID); cleanRun != "" {
		opID = cleanRun
	}
	var (
		boundQueueItemID string
		consumed         bool
	)
	if wErr := s.db.WriteTx(compCtx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if delRow, dErr := tx.MailboxDelivery.WithContext(compCtx).
			Where(tx.MailboxDelivery.SessionID.Eq(coordSID), tx.MailboxDelivery.MessageID.Eq(msg.ID)).
			First(); dErr == nil && delRow != nil {
			if qid := strings.TrimSpace(delRow.OperationID); strings.HasPrefix(qid, constants.PrefixRunQueue) {
				boundQueueItemID = qid
			}
			_, _ = tx.MailboxDelivery.WithContext(compCtx).
				Where(tx.MailboxDelivery.SessionID.Eq(coordSID), tx.MailboxDelivery.MessageID.Eq(msg.ID)).
				UpdateSimple(tx.MailboxDelivery.OperationID.Value(opID), tx.MailboxDelivery.DeliveredAt.Value(deliveredAt))
		} else if errors.Is(dErr, gorm.ErrRecordNotFound) {
			_ = tx.MailboxDelivery.WithContext(compCtx).Create(&model.MailboxDelivery{
				SessionID: coordSID, MessageID: msg.ID, OperationID: opID, DeliveredAt: deliveredAt,
			})
		}
		res, uErr := tx.BotMessage.WithContext(compCtx).
			Where(tx.BotMessage.ID.Eq(msg.ID), tx.BotMessage.Status.In("pending", "delivered")).
			UpdateSimple(
				tx.BotMessage.Status.Value("consumed"),
				tx.BotMessage.DeliveredAt.Value(deliveredAt),
				tx.BotMessage.ConsumedAt.Value(now),
			)
		if uErr != nil || res.RowsAffected == 0 {
			return nil, uErr
		}
		consumed = true
		return []dal.OutboxEvent{{
			Entity: "bot_message", Action: dal.ChangeActionStateChanged, EntityID: msg.ID,
			Scope: routing.BotMessageOutboxScope(msg, coordSID),
			Patch: botMessageOutboxPatch{Kind: msg.Kind, Status: "consumed"},
		}}, nil
	}); wErr != nil || !consumed {
		return ""
	}
	if boundQueueItemID != "" {
		if qCanceller, ok := s.scheduler.(ports.QueueCancelPort); ok {
			var remaining int64
			_ = s.db.ReaderDB.WithContext(compCtx).
				Table("mailbox_deliveries AS md").
				Joins("JOIN bot_messages AS bm ON bm.id = md.message_id").
				Where("md.session_id = ? AND md.operation_id = ? AND bm.status NOT IN ('consumed', 'expired')", coordSID, boundQueueItemID).
				Count(&remaining).Error
			if remaining == 0 {
				_ = qCanceller.CancelQueueItem(compCtx, coordSID, boundQueueItemID)
			}
		}
	}
	return msg.ID
}

func (s *Service) hydrateSingleTask(ctx context.Context, row *model.DelegationTask) (TaskView, error) {
	views, err := s.hydrateTasks(ctx, []*model.DelegationTask{row})
	if err != nil {
		return TaskView{}, err
	}
	return views[0], nil
}

func (s *Service) hydrateTasks(ctx context.Context, rows []*model.DelegationTask) ([]TaskView, error) {
	if len(rows) == 0 {
		return []TaskView{}, nil
	}
	maps := taskHydrationMaps{
		sessionBotIDs:         make(map[string]string),
		botNames:              make(map[string]string),
		worktreeBranches:      make(map[string]string),
		dispatchProgressNotes: make(map[string]string),
		dispatchRunStatus:     make(map[string]string),
		queuedDispatchIDs:     make(map[string]bool),
		activeRunStatus:       make(map[string]string),
		queuedSessionIDs:      make(map[string]bool),
		pendingApprovalCounts: make(map[string]int),
		pendingApprovals:      make(map[string][]PendingApprovalSummary),
		pendingChildAsksCount: make(map[string]int),
		sessionLastActivity:   make(map[string]string),
		coordinatorWakes:      make(map[string]*CoordinatorWakeView),
	}
	missingOriginSIDs := make([]string, 0)
	botIDSet := make(map[string]struct{})
	wtIDSet := make(map[string]struct{})
	activeDispIDSet := make(map[string]struct{})
	assignedSIDSet := make(map[string]struct{})
	for _, r := range rows {
		if r.OriginBotID == nil {
			missingOriginSIDs = append(missingOriginSIDs, r.CoordinatorSessionID)
		} else {
			botIDSet[*r.OriginBotID] = struct{}{}
		}
		if r.AssignedBotID != nil {
			botIDSet[*r.AssignedBotID] = struct{}{}
		}
		if r.WorktreeID != nil {
			wtIDSet[*r.WorktreeID] = struct{}{}
		}
		if r.ActiveDispatchID != nil && strings.TrimSpace(*r.ActiveDispatchID) != "" {
			activeDispIDSet[strings.TrimSpace(*r.ActiveDispatchID)] = struct{}{}
		}
		if r.AssignedSessionID != nil && strings.TrimSpace(*r.AssignedSessionID) != "" {
			assignedSIDSet[strings.TrimSpace(*r.AssignedSessionID)] = struct{}{}
		}
	}
	if len(missingOriginSIDs) > 0 {
		if sessRows, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.BotID).
			Where(s.db.ReaderQuery.Session.ID.In(missingOriginSIDs...)).Find(); err == nil {
			for _, sr := range sessRows {
				maps.sessionBotIDs[sr.ID] = sr.BotID
				botIDSet[sr.BotID] = struct{}{}
			}
		}
	}
	if len(botIDSet) > 0 {
		if botRows, err := s.db.ReaderQuery.Bot.WithContext(ctx).
			Select(s.db.ReaderQuery.Bot.ID, s.db.ReaderQuery.Bot.Name).
			Where(s.db.ReaderQuery.Bot.ID.In(mapKeys(botIDSet)...)).Find(); err == nil {
			for _, br := range botRows {
				maps.botNames[br.ID] = br.Name
			}
		}
	}
	if len(wtIDSet) > 0 {
		if wtRows, err := s.db.ReaderQuery.Worktree.WithContext(ctx).
			Select(s.db.ReaderQuery.Worktree.ID, s.db.ReaderQuery.Worktree.Branch).
			Where(s.db.ReaderQuery.Worktree.ID.In(mapKeys(wtIDSet)...)).Find(); err == nil {
			for _, wr := range wtRows {
				maps.worktreeBranches[wr.ID] = wr.Branch
			}
		}
	}
	if len(activeDispIDSet) > 0 {
		if dispRows, err := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Select(s.db.ReaderQuery.DelegationDispatch.ID, s.db.ReaderQuery.DelegationDispatch.ProgressNote).
			Where(s.db.ReaderQuery.DelegationDispatch.ID.In(mapKeys(activeDispIDSet)...)).Find(); err == nil {
			for _, dr := range dispRows {
				if dr.ProgressNote != nil && strings.TrimSpace(*dr.ProgressNote) != "" {
					maps.dispatchProgressNotes[dr.ID] = strings.TrimSpace(*dr.ProgressNote)
				}
			}
		}
	}
	if len(assignedSIDSet) > 0 || len(activeDispIDSet) > 0 {
		if err := s.hydrateAssignedSessionDiagnostics(ctx, mapKeys(assignedSIDSet), mapKeys(activeDispIDSet), &maps); err != nil {
			return nil, err
		}
	}
	if err := s.hydrateCoordinatorWakes(ctx, rows, &maps); err != nil {
		return nil, err
	}
	views := make([]TaskView, len(rows))
	for i, row := range rows {
		originID, originName, assignedName, wtBranch := maps.resolve(row)
		var dispProgress *string
		if row.ActiveDispatchID != nil {
			if note, ok := maps.dispatchProgressNotes[*row.ActiveDispatchID]; ok {
				n := note
				dispProgress = &n
			}
		}
		coordWake := maps.coordinatorWakes[row.ID]
		if coordWake == nil {
			coordWake = &CoordinatorWakeView{State: "none"}
		}
		views[i] = rowToSwarmTaskView(row, s.redactor, originID, originName, assignedName, wtBranch, dispProgress, maps.resolveRuntime(row), coordWake)
	}
	return views, nil
}

func (s *Service) hydrateAssignedSessionDiagnostics(ctx context.Context, sessionIDs, activeDispatchIDs []string, maps *taskHydrationMaps) error {
	recordActivity := func(sid, ts string) {
		if t := strings.TrimSpace(ts); t != "" && t > maps.sessionLastActivity[sid] {
			maps.sessionLastActivity[sid] = t
		}
	}
	activeStatuses := []string{"waiting_for_user", "running", "waiting_for_peer", "queued"}
	if len(sessionIDs) > 0 {
		var activeRuns []*model.Run
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).
			Select("session_id, dispatch_id, status").
			Where("session_id IN ? AND status IN ?", sessionIDs, activeStatuses).
			Find(&activeRuns).Error; err != nil {
			return err
		}
		for _, r := range activeRuns {
			if ports.ActiveRunStatusPriority(r.Status) > ports.ActiveRunStatusPriority(maps.activeRunStatus[r.SessionID]) {
				maps.activeRunStatus[r.SessionID] = r.Status
			}
			if r.DispatchID != nil && strings.TrimSpace(*r.DispatchID) != "" {
				did := strings.TrimSpace(*r.DispatchID)
				if ports.ActiveRunStatusPriority(r.Status) > ports.ActiveRunStatusPriority(maps.dispatchRunStatus[did]) {
					maps.dispatchRunStatus[did] = r.Status
				}
			}
		}
		var qRows []*model.RunQueueItem
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.RunQueueItem{}).
			Select("session_id, dispatch_id").
			Where("session_id IN ? AND status IN ?", sessionIDs, []string{"queued", "steering"}).
			Find(&qRows).Error; err != nil {
			return err
		}
		for _, qr := range qRows {
			maps.queuedSessionIDs[qr.SessionID] = true
			if qr.DispatchID != nil && strings.TrimSpace(*qr.DispatchID) != "" {
				maps.queuedDispatchIDs[strings.TrimSpace(*qr.DispatchID)] = true
			}
		}
		var pendingInboxes []*model.InboxItem
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.InboxItem{}).
			Select("id, session_id, kind, title, summary, created_at").
			Where("session_id IN ? AND state = ? AND kind IN ?", sessionIDs, "pending", ports.BlockingApprovalInboxKinds()).
			Order("created_at ASC, id ASC").Find(&pendingInboxes).Error; err != nil {
			return err
		}
		for _, item := range pendingInboxes {
			if item.SessionID == nil || *item.SessionID == "" {
				continue
			}
			sid := *item.SessionID
			maps.pendingApprovalCounts[sid]++
			if len(maps.pendingApprovals[sid]) < ports.MaxPendingApprovalSummaries {
				title := item.Title
				if s.redactor != nil {
					title = s.redactor.RedactText(title)
				}
				maps.pendingApprovals[sid] = append(maps.pendingApprovals[sid], PendingApprovalSummary{
					ID: item.ID, Kind: item.Kind, Title: title,
					Summary:   ports.SanitizePendingApprovalSummary(item.Summary, s.redactor),
					CreatedAt: item.CreatedAt,
				})
			}
			recordActivity(sid, item.CreatedAt)
		}
		var sessUpdated []struct {
			ID        string `gorm:"column:id"`
			UpdatedAt string `gorm:"column:updated_at"`
		}
		if err := s.db.ReaderDB.WithContext(ctx).Table("sessions").Select("id, updated_at").
			Where("id IN ?", sessionIDs).Find(&sessUpdated).Error; err == nil {
			for _, r := range sessUpdated {
				recordActivity(r.ID, r.UpdatedAt)
			}
		}
		var nodeMaxes []struct {
			SessionID string `gorm:"column:session_id"`
			MaxTS     string `gorm:"column:max_ts"`
		}
		if err := s.db.ReaderDB.WithContext(ctx).Table("session_nodes").
			Select("session_id, MAX(created_at) AS max_ts").
			Where("session_id IN ?", sessionIDs).
			Group("session_id").Find(&nodeMaxes).Error; err == nil {
			for _, r := range nodeMaxes {
				recordActivity(r.SessionID, r.MaxTS)
			}
		}
		if childCounts, cErr := s.countPendingChildAsksByRootSession(ctx, sessionIDs); cErr == nil {
			maps.pendingChildAsksCount = childCounts
		}
	}
	if len(activeDispatchIDs) > 0 {
		var dispRuns []*model.Run
		if err := s.db.ReaderDB.WithContext(ctx).Model(&model.Run{}).
			Select("dispatch_id, status").
			Where("dispatch_id IN ? AND status IN ?", activeDispatchIDs, activeStatuses).
			Find(&dispRuns).Error; err == nil {
			for _, r := range dispRuns {
				if r.DispatchID != nil && strings.TrimSpace(*r.DispatchID) != "" {
					did := strings.TrimSpace(*r.DispatchID)
					if ports.ActiveRunStatusPriority(r.Status) > ports.ActiveRunStatusPriority(maps.dispatchRunStatus[did]) {
						maps.dispatchRunStatus[did] = r.Status
					}
				}
			}
		}
	}
	return nil
}

func (s *Service) hydrateCoordinatorWakes(ctx context.Context, rows []*model.DelegationTask, maps *taskHydrationMaps) error {
	coordSIDSet := make(map[string]struct{}, len(rows))
	dispIDSet := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		if r == nil || strings.TrimSpace(r.CoordinatorSessionID) == "" || r.ActiveDispatchID == nil || strings.TrimSpace(*r.ActiveDispatchID) == "" {
			continue
		}
		coordSIDSet[strings.TrimSpace(r.CoordinatorSessionID)] = struct{}{}
		dispIDSet[strings.TrimSpace(*r.ActiveDispatchID)] = struct{}{}
	}
	if len(coordSIDSet) == 0 || len(dispIDSet) == 0 {
		return nil
	}
	var msgs []*model.BotMessage
	if err := s.db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Select("id, to_session_id, dispatch_id, status, queued_at, delivered_at, created_at").
		Where("to_session_id IN ? AND dispatch_id IN ?", mapKeys(coordSIDSet), mapKeys(dispIDSet)).
		Order("created_at DESC, id DESC").Find(&msgs).Error; err != nil {
		return err
	}
	type wakePairKey struct{ coordSID, dispID string }
	latest := make(map[wakePairKey]*model.BotMessage, len(msgs))
	for _, m := range msgs {
		if m == nil || m.ToSessionID == nil || m.DispatchID == nil {
			continue
		}
		k := wakePairKey{strings.TrimSpace(*m.ToSessionID), strings.TrimSpace(*m.DispatchID)}
		if _, exists := latest[k]; !exists {
			latest[k] = m
		}
	}
	for _, r := range rows {
		if r == nil || strings.TrimSpace(r.CoordinatorSessionID) == "" || r.ActiveDispatchID == nil {
			continue
		}
		k := wakePairKey{strings.TrimSpace(r.CoordinatorSessionID), strings.TrimSpace(*r.ActiveDispatchID)}
		msg, ok := latest[k]
		if !ok || msg == nil {
			continue
		}
		state := "pending"
		switch {
		case msg.Status == "consumed" || msg.DeliveredAt != nil:
			state = "delivered"
		case msg.QueuedAt != nil && strings.TrimSpace(*msg.QueuedAt) != "":
			state = "queued"
		}
		idCopy := msg.ID
		maps.coordinatorWakes[r.ID] = &CoordinatorWakeView{
			MessageID: &idCopy, State: state, QueuedAt: msg.QueuedAt, DeliveredAt: msg.DeliveredAt,
		}
	}
	return nil
}

// countPendingChildAsksByRootSession performs a bounded batched BFS over
// descendant sessions (sessions.parent_session_id and delegation_tasks child
// edges) and counts pending choice inbox items owned by descendant sessions
// for each root task session without mutating terminal parent task status.
func (s *Service) countPendingChildAsksByRootSession(ctx context.Context, rootSessionIDs []string) (map[string]int, error) {
	out := make(map[string]int, len(rootSessionIDs))
	if len(rootSessionIDs) == 0 {
		return out, nil
	}
	childrenByParent := make(map[string][]string)
	allDescendants := make(map[string]struct{})
	visited := make(map[string]struct{}, len(rootSessionIDs))
	frontier := make([]string, 0, len(rootSessionIDs))
	for _, sid := range rootSessionIDs {
		if sid == "" {
			continue
		}
		visited[sid] = struct{}{}
		frontier = append(frontier, sid)
	}
	const batchSize = 500
	for depth := 0; depth < NestedWorkerMaxDepth && len(frontier) > 0; depth++ {
		nextSet := make(map[string]struct{})
		for start := 0; start < len(frontier); start += batchSize {
			batch := frontier[start:min(start+batchSize, len(frontier))]
			var childSessions []struct {
				ID              string  `gorm:"column:id"`
				ParentSessionID *string `gorm:"column:parent_session_id"`
			}
			if err := s.db.ReaderDB.WithContext(ctx).Table("sessions").
				Select("id, parent_session_id").
				Where("parent_session_id IN ? AND archived_at IS NULL", batch).
				Find(&childSessions).Error; err != nil {
				return nil, err
			}
			for _, cs := range childSessions {
				if cs.ParentSessionID == nil || *cs.ParentSessionID == "" {
					continue
				}
				childrenByParent[*cs.ParentSessionID] = append(childrenByParent[*cs.ParentSessionID], cs.ID)
				allDescendants[cs.ID] = struct{}{}
				if _, seen := visited[cs.ID]; !seen {
					visited[cs.ID] = struct{}{}
					nextSet[cs.ID] = struct{}{}
				}
			}
			var childTasks []struct {
				CoordinatorSessionID string  `gorm:"column:coordinator_session_id"`
				AssignedSessionID    *string `gorm:"column:assigned_session_id"`
			}
			if err := s.db.ReaderDB.WithContext(ctx).Table("delegation_tasks").
				Select("coordinator_session_id, assigned_session_id").
				Where("coordinator_session_id IN ? AND assigned_session_id IS NOT NULL", batch).
				Find(&childTasks).Error; err != nil {
				return nil, err
			}
			for _, ct := range childTasks {
				if ct.AssignedSessionID == nil || strings.TrimSpace(*ct.AssignedSessionID) == "" {
					continue
				}
				csid := strings.TrimSpace(*ct.AssignedSessionID)
				childrenByParent[ct.CoordinatorSessionID] = append(childrenByParent[ct.CoordinatorSessionID], csid)
				allDescendants[csid] = struct{}{}
				if _, seen := visited[csid]; !seen {
					visited[csid] = struct{}{}
					nextSet[csid] = struct{}{}
				}
			}
		}
		frontier = mapKeys(nextSet)
	}
	if len(allDescendants) == 0 {
		return out, nil
	}
	descendantIDs := mapKeys(allDescendants)
	asksBySession := make(map[string][]string)
	for start := 0; start < len(descendantIDs); start += batchSize {
		batch := descendantIDs[start:min(start+batchSize, len(descendantIDs))]
		var askRows []struct {
			ID        string  `gorm:"column:id"`
			SessionID *string `gorm:"column:session_id"`
		}
		if err := s.db.ReaderDB.WithContext(ctx).Table("inbox_items").
			Select("id, session_id").
			Where("session_id IN ? AND kind = ? AND state = ?", batch, "choice", "pending").
			Find(&askRows).Error; err != nil {
			return nil, err
		}
		for _, ar := range askRows {
			if ar.SessionID == nil || *ar.SessionID == "" {
				continue
			}
			asksBySession[*ar.SessionID] = append(asksBySession[*ar.SessionID], ar.ID)
		}
	}
	for _, root := range rootSessionIDs {
		seenSess := map[string]struct{}{root: {}}
		seenAsks := make(map[string]struct{})
		q := []string{root}
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, child := range childrenByParent[cur] {
				for _, askID := range asksBySession[child] {
					seenAsks[askID] = struct{}{}
				}
				if _, ok := seenSess[child]; !ok {
					seenSess[child] = struct{}{}
					q = append(q, child)
				}
			}
		}
		out[root] = len(seenAsks)
	}
	return out, nil
}
