package workitem

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

type sourceRef struct {
	sessionID string
	nodeID    string
	runID     *string
}

type workItemSourceBackfillPatch struct {
	SourceSessionID string `json:"source_session_id"`
	SourceNodeID    string `json:"source_node_id"`
}

type workItemCommentSourceBackfillPatch struct {
	CommentID       string  `json:"comment_id"`
	SourceSessionID string  `json:"source_session_id"`
	SourceNodeID    string  `json:"source_node_id"`
	SourceRunID     *string `json:"source_run_id,omitempty"`
}

func sourceRefKey(sessionID, nodeID string) string {
	return sessionID + "\x00" + nodeID
}

func sourceViewFromNode(node *model.SessionNode, fallbackRunID *string) *SourceView {
	if node == nil || strings.TrimSpace(node.SessionID) == "" || strings.TrimSpace(node.NodeID) == "" {
		return nil
	}
	runID := node.RunID
	if runID == nil || strings.TrimSpace(*runID) == "" {
		runID = fallbackRunID
	}
	return &SourceView{
		SessionID: node.SessionID,
		NodeID:    node.NodeID,
		Seq:       node.Seq,
		RunID:     runID,
		Reachable: node.IsOnActiveBranch != 0,
	}
}

// backfillWorkItemSource persists (source_session_id, source_node_id) on itemID
// inside a minimal write transaction that NEVER increments work_items.revision,
// preventing immediate 409 REVISION_CONFLICT on subsequent optimistic updates.
// Errors are logged with WarnContext and never abort the caller's main action.
func (s *Service) backfillWorkItemSource(ctx context.Context, itemID, sessionID, nodeID string) bool {
	cleanItem := strings.TrimSpace(itemID)
	cleanSID := strings.TrimSpace(sessionID)
	cleanNID := strings.TrimSpace(nodeID)
	if s == nil || s.db == nil || cleanItem == "" || cleanSID == "" || cleanNID == "" {
		return false
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(cleanItem)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(cleanItem)).
			UpdateSimple(
				tx.WorkItem.SourceSessionID.Value(cleanSID),
				tx.WorkItem.SourceNodeID.Value(cleanNID),
			); err != nil {
			return nil, err
		}
		curRev := item.Revision
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionUpdated,
			EntityID: item.ID,
			Scope:    workItemScope(item),
			Revision: &curRev,
			Patch: workItemSourceBackfillPatch{
				SourceSessionID: cleanSID,
				SourceNodeID:    cleanNID,
			},
		}}, nil
	}); err != nil {
		s.logger.WarnContext(ctx, "workitem: failed to backfill work_item source anchor",
			"item_id", cleanItem, "session_id", cleanSID, "node_id", cleanNID, "error", err)
		return false
	}
	return true
}

// backfillCommentSource persists (source_session_id, source_node_id, source_run_id)
// on commentID inside a minimal write transaction that NEVER increments
// work_items.revision and emits a work_item refresh Outbox event on success.
func (s *Service) backfillCommentSource(
	ctx context.Context,
	itemID, commentID, sessionID, nodeID string,
	runID *string,
) bool {
	cleanItem := strings.TrimSpace(itemID)
	cleanCmt := strings.TrimSpace(commentID)
	cleanSID := strings.TrimSpace(sessionID)
	cleanNID := strings.TrimSpace(nodeID)
	if s == nil || s.db == nil || cleanItem == "" || cleanCmt == "" || cleanSID == "" || cleanNID == "" {
		return false
	}
	var cleanRunID *string
	if runID != nil && strings.TrimSpace(*runID) != "" {
		r := strings.TrimSpace(*runID)
		cleanRunID = &r
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cmt, err := tx.WorkItemComment.WithContext(ctx).Where(tx.WorkItemComment.ID.Eq(cleanCmt)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, err
		}
		// Skip idempotent duplicate backfills (e.g. live-steer sync + async hook).
		if cmt.SourceSessionID != nil && *cmt.SourceSessionID == cleanSID &&
			cmt.SourceNodeID != nil && *cmt.SourceNodeID == cleanNID &&
			equalStrPtr(cmt.SourceRunID, cleanRunID) {
			return nil, nil
		}
		if _, err := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(cleanCmt)).
			UpdateSimple(
				tx.WorkItemComment.SourceSessionID.Value(cleanSID),
				tx.WorkItemComment.SourceNodeID.Value(cleanNID),
				dalfield.NullableString(tx.WorkItemComment.SourceRunID, cleanRunID),
			); err != nil {
			return nil, err
		}
		item, iErr := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(cleanItem)).First()
		if iErr != nil {
			if errors.Is(iErr, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, iErr
		}
		curRev := item.Revision
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionUpdated,
			EntityID: item.ID,
			Scope:    workItemScope(item),
			Revision: &curRev,
			Patch: workItemCommentSourceBackfillPatch{
				CommentID:       cleanCmt,
				SourceSessionID: cleanSID,
				SourceNodeID:    cleanNID,
				SourceRunID:     cleanRunID,
			},
		}}, nil
	}); err != nil {
		s.logger.WarnContext(ctx, "workitem: failed to backfill comment source anchor",
			"item_id", cleanItem, "comment_id", cleanCmt, "session_id", cleanSID, "node_id", cleanNID, "error", err)
		return false
	}
	return true
}

// backfillItemAndCommentSource atomically writes source anchors onto both a
// newly auto-created work_items row and its initial ask comment without
// incrementing work_items.revision.
func (s *Service) backfillItemAndCommentSource(
	ctx context.Context,
	itemID, commentID, sessionID, nodeID string,
	runID *string,
) bool {
	cleanItem := strings.TrimSpace(itemID)
	cleanCmt := strings.TrimSpace(commentID)
	cleanSID := strings.TrimSpace(sessionID)
	cleanNID := strings.TrimSpace(nodeID)
	if s == nil || s.db == nil || cleanItem == "" || cleanCmt == "" || cleanSID == "" || cleanNID == "" {
		return false
	}
	var cleanRunID *string
	if runID != nil && strings.TrimSpace(*runID) != "" {
		r := strings.TrimSpace(*runID)
		cleanRunID = &r
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(cleanItem)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(cleanItem)).
			UpdateSimple(
				tx.WorkItem.SourceSessionID.Value(cleanSID),
				tx.WorkItem.SourceNodeID.Value(cleanNID),
			); err != nil {
			return nil, err
		}
		if _, err := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(cleanCmt)).
			UpdateSimple(
				tx.WorkItemComment.SourceSessionID.Value(cleanSID),
				tx.WorkItemComment.SourceNodeID.Value(cleanNID),
				dalfield.NullableString(tx.WorkItemComment.SourceRunID, cleanRunID),
			); err != nil {
			return nil, err
		}
		curRev := item.Revision
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionUpdated,
			EntityID: item.ID,
			Scope:    workItemScope(item),
			Revision: &curRev,
			Patch: workItemCommentSourceBackfillPatch{
				CommentID:       cleanCmt,
				SourceSessionID: cleanSID,
				SourceNodeID:    cleanNID,
				SourceRunID:     cleanRunID,
			},
		}}, nil
	}); err != nil {
		s.logger.WarnContext(ctx, "workitem: failed to backfill item and comment source anchors",
			"item_id", cleanItem, "comment_id", cleanCmt, "session_id", cleanSID, "node_id", cleanNID, "error", err)
		return false
	}
	return true
}

// AttachCommentSourceFromWake is invoked asynchronously by RunScheduler once a
// queued work item wake turn (`wiask:<comment_id>` or `wicmt:<comment_id>`) is
// persisted into session_nodes and dispatched into a managed Run.
func (s *Service) AttachCommentSourceFromWake(
	ctx context.Context,
	commentID, sessionID, nodeID string,
	runID *string,
) {
	cleanCmt := strings.TrimSpace(commentID)
	cleanSID := strings.TrimSpace(sessionID)
	cleanNID := strings.TrimSpace(nodeID)
	if s == nil || s.db == nil || cleanCmt == "" || cleanSID == "" || cleanNID == "" {
		return
	}
	cmt, err := s.db.ReaderQuery.WorkItemComment.WithContext(ctx).
		Select(s.db.ReaderQuery.WorkItemComment.ID, s.db.ReaderQuery.WorkItemComment.ItemID).
		Where(s.db.ReaderQuery.WorkItemComment.ID.Eq(cleanCmt)).
		First()
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			s.logger.WarnContext(ctx, "workitem: failed to locate comment for async wake anchor backfill",
				"comment_id", cleanCmt, "session_id", cleanSID, "node_id", cleanNID, "error", err)
		}
		return
	}
	s.backfillCommentSource(ctx, cmt.ItemID, cmt.ID, cleanSID, cleanNID, runID)
}

// hydrateSources batch-resolves session_nodes metadata (seq, run_id, reachable)
// for all requested (session_id, node_id) anchors in ONE SQL query. Deleted
// sessions or missing nodes omit entries from the returned map so callers leave
// source=nil cleanly.
func (s *Service) hydrateSources(ctx context.Context, refs []sourceRef) (map[string]*SourceView, error) {
	if len(refs) == 0 {
		return map[string]*SourceView{}, nil
	}
	nodeIDSet := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if strings.TrimSpace(ref.sessionID) != "" && strings.TrimSpace(ref.nodeID) != "" {
			nodeIDSet[strings.TrimSpace(ref.nodeID)] = struct{}{}
		}
	}
	if len(nodeIDSet) == 0 {
		return map[string]*SourceView{}, nil
	}
	sn := s.db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Select(sn.NodeID, sn.SessionID, sn.Seq, sn.RunID, sn.IsOnActiveBranch).
		Where(sn.NodeID.In(mapKeys(nodeIDSet)...)).
		Find()
	if err != nil {
		return nil, err
	}
	byNodeID := make(map[string]*model.SessionNode, len(nodes))
	for _, n := range nodes {
		byNodeID[n.NodeID] = n
	}

	out := make(map[string]*SourceView, len(refs))
	for _, ref := range refs {
		sid := strings.TrimSpace(ref.sessionID)
		nid := strings.TrimSpace(ref.nodeID)
		if sid == "" || nid == "" {
			continue
		}
		node := byNodeID[nid]
		if node == nil || node.SessionID != sid {
			continue
		}
		out[sourceRefKey(sid, nid)] = sourceViewFromNode(node, ref.runID)
	}
	return out, nil
}

func (s *Service) hydrateSingleSource(ctx context.Context, sessionID, nodeID string, runID *string) *SourceView {
	resolved, err := s.hydrateSources(ctx, []sourceRef{{
		sessionID: sessionID,
		nodeID:    nodeID,
		runID:     runID,
	}})
	if err != nil {
		return nil
	}
	return resolved[sourceRefKey(strings.TrimSpace(sessionID), strings.TrimSpace(nodeID))]
}

func (s *Service) hydrateCommentViews(ctx context.Context, rows []*model.WorkItemComment) ([]CommentView, error) {
	if len(rows) == 0 {
		return []CommentView{}, nil
	}
	refs := make([]sourceRef, 0, len(rows))
	for _, c := range rows {
		if c.SourceSessionID != nil && c.SourceNodeID != nil &&
			strings.TrimSpace(*c.SourceSessionID) != "" && strings.TrimSpace(*c.SourceNodeID) != "" {
			refs = append(refs, sourceRef{
				sessionID: *c.SourceSessionID,
				nodeID:    *c.SourceNodeID,
				runID:     c.SourceRunID,
			})
		}
	}
	srcMap, err := s.hydrateSources(ctx, refs)
	if err != nil {
		return nil, err
	}
	out := make([]CommentView, len(rows))
	for i, c := range rows {
		cv := rowToCommentView(c)
		if c.SourceSessionID != nil && c.SourceNodeID != nil {
			cv.Source = srcMap[sourceRefKey(strings.TrimSpace(*c.SourceSessionID), strings.TrimSpace(*c.SourceNodeID))]
		}
		out[i] = cv
	}
	return out, nil
}

// filterInternalSources strips Source from work items and comments whenever
// source.SessionID is outside the caller's authorization boundary (must match
// caller.SessionID, belong to caller.BotID, or participate in caller's Swarm).
func (s *Service) filterInternalSources(
	ctx context.Context,
	caller InternalCallerScope,
	knownSwarmID string,
	views []*View,
	comments []*CommentView,
) {
	sessionIDSet := make(map[string]struct{})
	for _, v := range views {
		if v != nil && v.Source != nil && strings.TrimSpace(v.Source.SessionID) != "" {
			sessionIDSet[strings.TrimSpace(v.Source.SessionID)] = struct{}{}
		}
	}
	for _, c := range comments {
		if c != nil && c.Source != nil && strings.TrimSpace(c.Source.SessionID) != "" {
			sessionIDSet[strings.TrimSpace(c.Source.SessionID)] = struct{}{}
		}
	}
	if len(sessionIDSet) == 0 {
		return
	}

	allowed := s.resolveAuthorizedSourceSessions(ctx, caller, knownSwarmID, mapKeys(sessionIDSet))
	for _, v := range views {
		if v != nil && v.Source != nil && !allowed[strings.TrimSpace(v.Source.SessionID)] {
			v.Source = nil
		}
	}
	for _, c := range comments {
		if c != nil && c.Source != nil && !allowed[strings.TrimSpace(c.Source.SessionID)] {
			c.Source = nil
		}
	}
}

func (s *Service) resolveAuthorizedSourceSessions(
	ctx context.Context,
	caller InternalCallerScope,
	knownSwarmID string,
	sessionIDs []string,
) map[string]bool {
	allowed := make(map[string]bool, len(sessionIDs))
	callerSID := strings.TrimSpace(caller.SessionID)
	unresolved := make([]string, 0, len(sessionIDs))
	for _, sid := range sessionIDs {
		if callerSID != "" && sid == callerSID {
			allowed[sid] = true
			continue
		}
		unresolved = append(unresolved, sid)
	}
	if len(unresolved) == 0 {
		return allowed
	}

	callerSwarm := strings.TrimSpace(knownSwarmID)
	if callerSwarm == "" {
		if sw, err := s.resolveCallerSwarmID(ctx, caller); err == nil {
			callerSwarm = sw
		}
	}
	swarmPrefix := ""
	if callerSwarm != "" {
		swarmPrefix = "swarm:" + callerSwarm + ":"
	}

	sessRows, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Select(s.db.ReaderQuery.Session.ID, s.db.ReaderQuery.Session.BotID, s.db.ReaderQuery.Session.ParentCallID).
		Where(s.db.ReaderQuery.Session.ID.In(unresolved...)).
		Find()
	if err != nil {
		return allowed
	}
	needSwarmCheck := make([]string, 0, len(sessRows))
	for _, sr := range sessRows {
		if sr.BotID == caller.BotID {
			allowed[sr.ID] = true
			continue
		}
		if swarmPrefix != "" && sr.ParentCallID != nil && strings.HasPrefix(*sr.ParentCallID, swarmPrefix) {
			allowed[sr.ID] = true
			continue
		}
		if callerSwarm != "" {
			needSwarmCheck = append(needSwarmCheck, sr.ID)
		}
	}
	if callerSwarm == "" || len(needSwarmCheck) == 0 {
		return allowed
	}

	s.markSwarmAuthorizedSessions(ctx, callerSwarm, needSwarmCheck, allowed)
	return allowed
}

func (s *Service) markSwarmAuthorizedSessions(
	ctx context.Context,
	swarmID string,
	candidateIDs []string,
	allowed map[string]bool,
) {
	// 1. delegation_tasks coordinator_session_id or assigned_session_id
	var taskPairs []struct {
		CoordinatorSessionID string
		AssignedSessionID    *string
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("delegation_tasks").
		Select("coordinator_session_id, assigned_session_id").
		Where("swarm_id = ? AND (coordinator_session_id IN ? OR assigned_session_id IN ?)", swarmID, candidateIDs, candidateIDs).
		Scan(&taskPairs).Error; err == nil {
		for _, p := range taskPairs {
			if p.CoordinatorSessionID != "" {
				allowed[p.CoordinatorSessionID] = true
			}
			if p.AssignedSessionID != nil && *p.AssignedSessionID != "" {
				allowed[*p.AssignedSessionID] = true
			}
		}
	}

	// 2. delegation_dispatches.session_id joined to delegation_tasks
	var dispSIDs []string
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("delegation_dispatches AS d").
		Select("d.session_id").
		Joins("JOIN delegation_tasks AS t ON t.id = d.task_id").
		Where("t.swarm_id = ? AND d.session_id IN ?", swarmID, candidateIDs).
		Pluck("d.session_id", &dispSIDs).Error; err == nil {
		for _, sid := range dispSIDs {
			if sid != "" {
				allowed[sid] = true
			}
		}
	}

	// 3. bot_messages within the same swarm
	var msgPairs []struct {
		FromSessionID *string
		ToSessionID   *string
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("bot_messages").
		Select("from_session_id, to_session_id").
		Where("swarm_id = ? AND (from_session_id IN ? OR to_session_id IN ?)", swarmID, candidateIDs, candidateIDs).
		Scan(&msgPairs).Error; err == nil {
		for _, p := range msgPairs {
			if p.FromSessionID != nil && *p.FromSessionID != "" {
				allowed[*p.FromSessionID] = true
			}
			if p.ToSessionID != nil && *p.ToSessionID != "" {
				allowed[*p.ToSessionID] = true
			}
		}
	}
}

// backfillInlineAskAnswerSource anchors an answer comment resolved on the
// `ello ask --wait` inline hot path (`resumedVia == "inline"`) back to the
// ask's originating session activity node (or the active run's latest node / a
// lightweight receipt node when the ask itself had no source anchor).
func (s *Service) backfillInlineAskAnswerSource(ctx context.Context, execRes *askAnswerExecution) {
	if s == nil || execRes == nil || execRes.isDismissed || execRes.commentView == nil || execRes.itemSnapshot == nil {
		return
	}
	var anchorSID, anchorNID string
	var anchorRunID *string
	if execRes.inbRowSnapshot != nil && execRes.inbRowSnapshot.RunID != nil && strings.TrimSpace(*execRes.inbRowSnapshot.RunID) != "" {
		r := strings.TrimSpace(*execRes.inbRowSnapshot.RunID)
		anchorRunID = &r
	}
	if execRes.askRowSnapshot != nil {
		if anchorRunID == nil && execRes.askRowSnapshot.SourceRunID != nil && strings.TrimSpace(*execRes.askRowSnapshot.SourceRunID) != "" {
			r := strings.TrimSpace(*execRes.askRowSnapshot.SourceRunID)
			anchorRunID = &r
		}
		if execRes.askRowSnapshot.SourceSessionID != nil && execRes.askRowSnapshot.SourceNodeID != nil &&
			strings.TrimSpace(*execRes.askRowSnapshot.SourceSessionID) != "" &&
			strings.TrimSpace(*execRes.askRowSnapshot.SourceNodeID) != "" {
			anchorSID = strings.TrimSpace(*execRes.askRowSnapshot.SourceSessionID)
			anchorNID = strings.TrimSpace(*execRes.askRowSnapshot.SourceNodeID)
		}
	}

	if anchorSID == "" || anchorNID == "" {
		targetSID := ""
		if execRes.inbRowSnapshot != nil && execRes.inbRowSnapshot.SessionID != nil {
			targetSID = strings.TrimSpace(*execRes.inbRowSnapshot.SessionID)
		}
		if targetSID == "" && execRes.itemSnapshot.SessionID != nil {
			targetSID = strings.TrimSpace(*execRes.itemSnapshot.SessionID)
		}
		if targetSID != "" {
			sn := s.db.ReaderQuery.SessionNode
			if anchorRunID != nil {
				if row, err := sn.WithContext(ctx).
					Where(sn.SessionID.Eq(targetSID), sn.RunID.Eq(*anchorRunID), sn.IsOnActiveBranch.Eq(1)).
					Order(sn.Seq.Desc()).
					First(); err == nil && row != nil {
					anchorSID = row.SessionID
					anchorNID = row.NodeID
				}
			}
			if anchorNID == "" {
				if row, err := sn.WithContext(ctx).
					Where(sn.SessionID.Eq(targetSID), sn.IsOnActiveBranch.Eq(1)).
					Order(sn.Seq.Desc()).
					First(); err == nil && row != nil {
					anchorSID = row.SessionID
					anchorNID = row.NodeID
				}
			}
			if anchorNID == "" {
				if node := s.emitWorkItemCommentActivity(
					ctx,
					targetSID,
					anchorRunID,
					execRes.itemSnapshot.ID,
					execRes.itemSnapshot.Title,
					Status(execRes.itemSnapshot.Status),
					execRes.commentView.Body,
				); node != nil {
					anchorSID = node.SessionID
					anchorNID = node.NodeID
				}
			}
		}
	}

	if anchorSID == "" || anchorNID == "" {
		return
	}
	if s.backfillCommentSource(ctx, execRes.itemSnapshot.ID, execRes.commentView.ID, anchorSID, anchorNID, anchorRunID) {
		execRes.commentView.Source = s.hydrateSingleSource(ctx, anchorSID, anchorNID, anchorRunID)
	}
}
