package mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Transactional invariants for Mailbox persistence:
//   - persistReplyAndConsumeOriginal marks the original question consumed,
//     creates the reply row, AND atomically resolves any active `mail_reply`
//     event_waits inside one SQLite IMMEDIATE write transaction so deadline
//     alarms are voided with zero double-wake.
//   - Pure point-to-point messages persist with swarm_id = NULL so mailing a
//     peer never mints virtual swarms or pollutes session scopes.

type createMessageParams struct {
	messageID     string
	fromSessionID *string
	fromBotID     string
	toSessionID   *string
	toBotID       string
	threadID      *string
	kind          BotMessageKind
	payloadJSON   string
	dispatchID    *string
	traceparent   *string
	tracestate    *string
	hopCount      int64
	awaitsAnswer  int64
}

func (s *Service) createMessageRow(ctx context.Context, p createMessageParams) (*model.BotMessage, error) {
	mid := p.messageID
	if mid == "" {
		var err error
		mid, err = constants.NewPrefixedID(constants.PrefixBotMessage)
		if err != nil {
			return nil, err
		}
	}
	now := s.db.NowISO()
	row := &model.BotMessage{
		ID:            mid,
		FromSessionID: p.fromSessionID,
		FromBotID:     p.fromBotID,
		ToSessionID:   p.toSessionID,
		ToBotID:       p.toBotID,
		ThreadID:      p.threadID,
		Kind:          string(p.kind),
		PayloadJSON:   p.payloadJSON,
		Status:        string(BotMessageStatusPending),
		DispatchID:    p.dispatchID,
		Traceparent:   p.traceparent,
		Tracestate:    p.tracestate,
		HopCount:      p.hopCount,
		AwaitsAnswer:  p.awaitsAnswer,
		CreatedAt:     now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(row); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: mid,
			Scope:    routing.BotMessageOutboxScope(row, ""),
			Patch: botMessageOutboxPatch{
				Kind:     string(p.kind),
				Status:   string(BotMessageStatusPending),
				ThreadID: p.threadID,
			},
		}}, nil
	}); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *Service) persistReplyAndConsumeOriginal(
	ctx context.Context,
	original *model.BotMessage,
	in MailReplyInput,
	payloadJSON string,
	hopCount int64,
) (*model.BotMessage, *model.BotMessage, []ports.ResolvedEventWait, error) {
	replyID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return nil, nil, nil, err
	}
	now := s.db.NowISO()
	var (
		replyRow      *model.BotMessage
		consumedOrig  *model.BotMessage
		resolvedWaits []ports.ResolvedEventWait
		drainPeerID   string
	)
	hook := s.peerSyncHook()
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		origRow, qErr := tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.ID.Eq(original.ID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot message %q was not found.", original.ID))
			}
			return nil, qErr
		}
		events := make([]dal.OutboxEvent, 0, 4)
		if origRow.Status != string(BotMessageStatusConsumed) {
			deliveredAt := origRow.DeliveredAt
			if deliveredAt == nil {
				deliveredAt = &now
			}
			if _, uErr := tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(origRow.ID)).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusConsumed)),
					tx.BotMessage.DeliveredAt.Value(*deliveredAt),
					tx.BotMessage.ConsumedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			origRow.Status = string(BotMessageStatusConsumed)
			origRow.DeliveredAt = deliveredAt
			origRow.ConsumedAt = &now
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionUpdated,
				EntityID: origRow.ID,
				Scope:    routing.BotMessageOutboxScope(origRow, ""),
				Patch:    botMessageOutboxPatch{Status: string(BotMessageStatusConsumed)},
			})
		}
		consumedOrig = origRow

		replyRow = &model.BotMessage{
			ID:            replyID,
			FromSessionID: &in.FromSessionID,
			FromBotID:     in.FromBotID,
			ToSessionID:   origRow.FromSessionID,
			ToBotID:       origRow.FromBotID,
			ThreadID:      origRow.ThreadID,
			ReplyToMsgID:  &origRow.ID,
			Kind:          string(BotMessageKindReply),
			PayloadJSON:   payloadJSON,
			Status:        string(BotMessageStatusPending),
			DispatchID:    ports.CleanOptionalText(in.DispatchID),
			Traceparent:   ports.CleanOptionalText(in.Traceparent),
			Tracestate:    ports.CleanOptionalText(in.Tracestate),
			HopCount:      hopCount,
			AwaitsAnswer:  0,
			CreatedAt:     now,
		}
		if err := tx.BotMessage.WithContext(ctx).Create(replyRow); err != nil {
			return nil, err
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: replyID,
			Scope:    routing.BotMessageOutboxScope(replyRow, ""),
			Patch: botMessageOutboxPatch{
				Kind:         string(BotMessageKindReply),
				Status:       string(BotMessageStatusPending),
				ThreadID:     replyRow.ThreadID,
				ReplyToMsgID: &origRow.ID,
			},
		})
		if s.eventWaits != nil {
			rw, ewEvs, ewErr := s.eventWaits.ResolveMatchingInTx(ctx, tx, "mail_reply", []string{origRow.ID}, now)
			if ewErr != nil {
				return nil, ewErr
			}
			resolvedWaits = rw
			events = append(events, ewEvs...)
		}
		if hook != nil {
			pID, hErr := hook.NotifyReplyPersistedInTx(ctx, tx, origRow, replyRow, now)
			if hErr != nil {
				return nil, hErr
			}
			drainPeerID = pID
		}
		return events, nil
	})
	if err == nil && drainPeerID != "" && hook != nil {
		hook.TriggerOutboxDrain(ctx, drainPeerID)
	}
	return replyRow, consumedOrig, resolvedWaits, err
}

func (s *Service) markMessagesConsumed(ctx context.Context, ids []string) ([]*model.BotMessage, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	now := s.db.NowISO()
	var updated []*model.BotMessage
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		rows, qErr := tx.BotMessage.WithContext(ctx).Where(tx.BotMessage.ID.In(ids...)).Find()
		if qErr != nil {
			return nil, qErr
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		for _, r := range rows {
			if r.Status == string(BotMessageStatusConsumed) {
				continue
			}
			deliv := now
			if r.DeliveredAt != nil {
				deliv = *r.DeliveredAt
			}
			if _, uErr := tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(r.ID)).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusConsumed)),
					tx.BotMessage.DeliveredAt.Value(deliv),
					tx.BotMessage.ConsumedAt.Value(now),
				); uErr != nil {
				return nil, uErr
			}
			r.Status = string(BotMessageStatusConsumed)
			r.DeliveredAt = &deliv
			r.ConsumedAt = &now
			updated = append(updated, r)
			events = append(events, dal.OutboxEvent{
				Entity:   "bot_message",
				Action:   dal.ChangeActionUpdated,
				EntityID: r.ID,
				Scope:    routing.BotMessageOutboxScope(r, ""),
				Patch:    botMessageOutboxPatch{Status: string(BotMessageStatusConsumed)},
			})
		}
		return events, nil
	})
	return updated, err
}

// findPendingIncomingRequest looks for an active, unanswered question or
// handoff sent by peerBotID to callerBotID so `send --kind status` can be
// rejected with an explicit hint to answer via `ello mail reply`.
func (s *Service) findPendingIncomingRequest(ctx context.Context, peerBotID, callerBotID string) (*model.BotMessage, bool, error) {
	var row model.BotMessage
	err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.BotMessage{}).
		Where("from_bot_id = ? AND to_bot_id = ? AND kind IN ? AND awaits_answer = 1", peerBotID, callerBotID, []string{
			string(BotMessageKindQuestion),
			string(BotMessageKindHandoff),
		}).
		Where("status <> ?", string(BotMessageStatusExpired)).
		Where("NOT EXISTS (SELECT 1 FROM bot_messages r WHERE r.reply_to_msg_id = bot_messages.id AND r.kind = ?)", string(BotMessageKindReply)).
		Order("created_at DESC, id DESC").
		Limit(1).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &row, true, nil
}

func (s *Service) findExistingReplyForMessage(ctx context.Context, origMsgID string) (*model.BotMessage, bool, error) {
	row, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(
			s.db.ReaderQuery.BotMessage.ReplyToMsgID.Eq(origMsgID),
			s.db.ReaderQuery.BotMessage.Kind.Eq(string(BotMessageKindReply)),
		).
		Order(s.db.ReaderQuery.BotMessage.CreatedAt.Desc(), s.db.ReaderQuery.BotMessage.ID.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

// CountUnreadMail returns the count of unread (pending/delivered, non-status)
// Bot mailbox messages addressed to sessionID (or bot-scoped for botID),
// kept strictly separate from human dialogue session.unread_count.
func (s *Service) CountUnreadMail(ctx context.Context, sessionID, botID string) (int64, error) {
	var cnt int64
	err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.BotMessage{}).
		Where("status IN ? AND kind <> ?", []string{string(BotMessageStatusPending), string(BotMessageStatusDelivered)}, string(BotMessageKindStatus)).
		Where("(to_session_id = ? OR (to_session_id IS NULL AND to_bot_id = ?))", sessionID, botID).
		Count(&cnt).Error
	return cnt, err
}

func (s *Service) recordStatusCommentFallback(ctx context.Context, itemID, authorBotID, callerSessionID, body string) (string, error) {
	cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return "", err
	}
	now := s.db.NowISO()
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		item, qErr := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(itemID)).First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", itemID))
			}
			return nil, qErr
		}
		if scopeErr := workitem.CheckBotWriteScopeInTx(ctx, tx, item, authorBotID, callerSessionID); scopeErr != nil {
			return nil, scopeErr
		}
		if err := tx.WorkItemComment.WithContext(ctx).Create(&model.WorkItemComment{
			ID:              cid,
			ItemID:          itemID,
			AuthorKind:      "bot",
			AuthorBotID:     &authorBotID,
			Kind:            "comment",
			Body:            body,
			AttachmentsJSON: "[]",
			CreatedAt:       now,
		}); err != nil {
			return nil, err
		}
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(itemID)).
			UpdateSimple(tx.WorkItem.UpdatedAt.Value(now)); err != nil {
			return nil, err
		}
		rev := item.Revision
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionUpdated,
			EntityID: itemID,
			Scope:    map[string]string{"bot_id": item.OwnerBotID, "item_id": itemID},
			Revision: &rev,
		}}, nil
	})
	return cid, err
}

func (s *Service) lookupTargetLastSummary(ctx context.Context, sessionID string) string {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	var sess struct {
		LastMessagePreview string `gorm:"column:last_message_preview"`
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("sessions").
		Select("last_message_preview").
		Where("id = ?", strings.TrimSpace(sessionID)).
		Take(&sess).Error; err != nil {
		return ""
	}
	return s.summarizeMailText(sess.LastMessagePreview, "")
}

func (s *Service) maxHopInThread(ctx context.Context, threadID string) (int64, error) {
	row, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Select(s.db.ReaderQuery.BotMessage.HopCount).
		Where(s.db.ReaderQuery.BotMessage.ThreadID.Eq(threadID)).
		Order(s.db.ReaderQuery.BotMessage.HopCount.Desc()).
		First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return row.HopCount, nil
}

func (s *Service) computeNextReplyHop(ctx context.Context, orig *model.BotMessage) (int64, error) {
	if orig.ThreadID != nil && *orig.ThreadID != "" {
		maxHop, err := s.maxHopInThread(ctx, *orig.ThreadID)
		if err != nil {
			return 0, err
		}
		return max(orig.HopCount, maxHop) + 1, nil
	}
	cnt, err := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.ReplyToMsgID.Eq(orig.ID)).
		Count()
	if err != nil {
		return 0, err
	}
	return orig.HopCount + cnt + 1, nil
}

// inspectTargetSessionState aggregates real-time execution and approval state
// for targetSID from SQLite runs, run_queue_items, inbox_items, session_nodes,
// and sessions so Ask callers know why a peer has not replied yet.
func (s *Service) inspectTargetSessionState(ctx context.Context, targetSID string) TargetSessionDiagnostics {
	diag := TargetSessionDiagnostics{State: "idle"}
	trimmedSID := strings.TrimSpace(targetSID)
	if trimmedSID == "" {
		return diag
	}

	var pendingInbox []*model.InboxItem
	if err := s.db.ReaderDB.WithContext(ctx).
		Model(&model.InboxItem{}).
		Select("id, kind, title, summary, created_at").
		Where("session_id = ? AND state = ? AND kind IN ?", trimmedSID, "pending", ports.BlockingApprovalInboxKinds()).
		Order("created_at ASC, id ASC").
		Find(&pendingInbox).Error; err == nil && len(pendingInbox) > 0 {
		diag.PendingApprovalCount = len(pendingInbox)
		capLen := min(len(pendingInbox), ports.MaxPendingApprovalSummaries)
		diag.PendingApprovals = make([]PendingApprovalSummary, capLen)
		for i := range capLen {
			title := pendingInbox[i].Title
			if s.redactor != nil {
				title = s.redactor.RedactText(title)
			}
			diag.PendingApprovals[i] = PendingApprovalSummary{
				ID:        pendingInbox[i].ID,
				Kind:      pendingInbox[i].Kind,
				Title:     title,
				Summary:   ports.SanitizePendingApprovalSummary(pendingInbox[i].Summary, s.redactor),
				CreatedAt: pendingInbox[i].CreatedAt,
			}
		}
	}

	var activeRuns []*model.Run
	_ = s.db.ReaderDB.WithContext(ctx).
		Model(&model.Run{}).
		Select("id, status, created_at, started_at, ended_at").
		Where("session_id = ? AND status IN ?", trimmedSID, []string{"waiting_for_user", "running", "waiting_for_peer", "queued"}).
		Order("created_at DESC, id DESC").
		Find(&activeRuns).Error

	activeRun := pickPrimaryActiveRun(activeRuns)
	if activeRun != nil {
		id := activeRun.ID
		diag.ActiveRunID = &id
	}

	var queuedCount int64
	_ = s.db.ReaderDB.WithContext(ctx).
		Model(&model.RunQueueItem{}).
		Where("session_id = ? AND status = ?", trimmedSID, "queued").
		Count(&queuedCount).Error

	switch {
	case diag.PendingApprovalCount > 0 || (activeRun != nil && activeRun.Status == "waiting_for_user"):
		diag.State = "waiting_for_user"
	case activeRun != nil && activeRun.Status == "running" && (activeRun.StartedAt == nil || strings.TrimSpace(*activeRun.StartedAt) == ""):
		diag.State = "starting"
	case activeRun != nil && (activeRun.Status == "running" || activeRun.Status == "waiting_for_peer"):
		diag.State = "running"
	case (activeRun != nil && activeRun.Status == "queued") || queuedCount > 0:
		diag.State = "queued"
	case s.scheduler != nil:
		if liveID := strings.TrimSpace(s.scheduler.ActiveRunID(trimmedSID)); liveID != "" {
			diag.ActiveRunID = &liveID
			diag.State = "running"
		}
	}

	lastActivity := s.querySessionLastActivityAt(ctx, trimmedSID)
	if lastActivity != "" {
		diag.LastActivityAt = &lastActivity
	}
	return diag
}

func (s *Service) lookupTerminalRunStatus(ctx context.Context, runID string) (string, bool) {
	if s == nil || s.db == nil || strings.TrimSpace(runID) == "" {
		return "", false
	}
	row, err := s.db.ReaderQuery.Run.WithContext(ctx).
		Select(s.db.ReaderQuery.Run.Status).
		Where(s.db.ReaderQuery.Run.ID.Eq(strings.TrimSpace(runID))).
		First()
	if err != nil || row == nil {
		return "", false
	}
	switch row.Status {
	case "completed", "failed", "cancelled", "interrupted":
		return row.Status, true
	default:
		return row.Status, false
	}
}

func pickPrimaryActiveRun(runs []*model.Run) *model.Run {
	var best *model.Run
	bestRank := -1
	for _, r := range runs {
		rank := ports.ActiveRunStatusPriority(r.Status)
		if rank > bestRank {
			bestRank = rank
			best = r
		}
	}
	return best
}

func (s *Service) querySessionLastActivityAt(ctx context.Context, sessionID string) string {
	var maxTS string
	pickMax := func(cand string) {
		if c := strings.TrimSpace(cand); c != "" && c > maxTS {
			maxTS = c
		}
	}

	var sessRow struct {
		UpdatedAt string `gorm:"column:updated_at"`
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("sessions").
		Select("updated_at").
		Where("id = ?", sessionID).
		Take(&sessRow).Error; err == nil {
		pickMax(sessRow.UpdatedAt)
	}

	var nodeMax struct {
		MaxTS *string `gorm:"column:max_ts"`
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("session_nodes").
		Select("MAX(created_at) AS max_ts").
		Where("session_id = ?", sessionID).
		Take(&nodeMax).Error; err == nil && nodeMax.MaxTS != nil {
		pickMax(*nodeMax.MaxTS)
	}

	var runMax struct {
		MaxTS *string `gorm:"column:max_ts"`
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("runs").
		Select("MAX(COALESCE(ended_at, started_at, created_at)) AS max_ts").
		Where("session_id = ?", sessionID).
		Take(&runMax).Error; err == nil && runMax.MaxTS != nil {
		pickMax(*runMax.MaxTS)
	}

	var inboxMax struct {
		MaxTS *string `gorm:"column:max_ts"`
	}
	if err := s.db.ReaderDB.WithContext(ctx).
		Table("inbox_items").
		Select("MAX(COALESCE(resolved_at, created_at)) AS max_ts").
		Where("session_id = ?", sessionID).
		Take(&inboxMax).Error; err == nil && inboxMax.MaxTS != nil {
		pickMax(*inboxMax.MaxTS)
	}

	return maxTS
}

func (s *Service) verifyReplyScope(ctx context.Context, original *model.BotMessage, fromBotID, fromSessionID string, expectedSwarmID *string) error {
	if expectedSwarmID != nil && strings.TrimSpace(*expectedSwarmID) != "" {
		wantSwarm := strings.TrimSpace(*expectedSwarmID)
		if origSwarm := s.resolveMessageSwarmScope(ctx, original); origSwarm != "" && origSwarm != wantSwarm {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Message %q belongs to scope %q, not %q.", original.ID, origSwarm, wantSwarm),
			)
		}
	}
	if original.ToBotID != fromBotID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Bot %q is not the recipient of message %q.", fromBotID, original.ID),
		)
	}
	if original.ToSessionID != nil && strings.TrimSpace(*original.ToSessionID) != "" &&
		strings.TrimSpace(fromSessionID) != "" && *original.ToSessionID != fromSessionID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Session %q is not the recipient session of message %q.", fromSessionID, original.ID),
		)
	}
	return nil
}

func (s *Service) resolveMessageSwarmScope(ctx context.Context, msg *model.BotMessage) string {
	if s == nil || s.db == nil || msg == nil {
		return ""
	}
	if msg.DispatchID != nil && strings.TrimSpace(*msg.DispatchID) != "" {
		var row struct {
			SwarmID string `gorm:"column:swarm_id"`
		}
		if err := s.db.ReaderDB.WithContext(ctx).
			Table("delegation_tasks").
			Select("delegation_tasks.swarm_id").
			Joins("JOIN delegation_dispatches ON delegation_dispatches.task_id = delegation_tasks.id").
			Where("delegation_dispatches.id = ?", strings.TrimSpace(*msg.DispatchID)).
			Limit(1).
			Take(&row).Error; err == nil && strings.TrimSpace(row.SwarmID) != "" {
			return strings.TrimSpace(row.SwarmID)
		}
	}
	for _, sidPtr := range []*string{msg.FromSessionID, msg.ToSessionID} {
		if sidPtr != nil && strings.TrimSpace(*sidPtr) != "" {
			if sw, err := routing.FindSwarmIDForSession(ctx, s.db, strings.TrimSpace(*sidPtr)); err == nil && sw != "" {
				return sw
			}
		}
	}
	return ""
}

func (s *Service) collectSwarmScopeIDs(ctx context.Context, swarmID string) (sessionIDs, dispatchIDs []string, err error) {
	cleanSwarm := strings.TrimSpace(swarmID)
	if cleanSwarm == "" {
		return nil, nil, nil
	}
	tasks, err := s.db.ReaderQuery.DelegationTask.WithContext(ctx).
		Select(
			s.db.ReaderQuery.DelegationTask.ID,
			s.db.ReaderQuery.DelegationTask.CoordinatorSessionID,
			s.db.ReaderQuery.DelegationTask.AssignedSessionID,
		).
		Where(s.db.ReaderQuery.DelegationTask.SwarmID.Eq(cleanSwarm)).
		Find()
	if err != nil {
		return nil, nil, err
	}
	sessSet := make(map[string]struct{}, len(tasks)*2)
	taskIDs := make([]string, 0, len(tasks))
	for _, t := range tasks {
		taskIDs = append(taskIDs, t.ID)
		if sid := strings.TrimSpace(t.CoordinatorSessionID); sid != "" {
			sessSet[sid] = struct{}{}
		}
		if t.AssignedSessionID != nil {
			if sid := strings.TrimSpace(*t.AssignedSessionID); sid != "" {
				sessSet[sid] = struct{}{}
			}
		}
	}
	if len(taskIDs) > 0 {
		disps, dErr := s.db.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Select(
				s.db.ReaderQuery.DelegationDispatch.ID,
				s.db.ReaderQuery.DelegationDispatch.SessionID,
			).
			Where(s.db.ReaderQuery.DelegationDispatch.TaskID.In(taskIDs...)).
			Find()
		if dErr != nil {
			return nil, nil, dErr
		}
		dispatchIDs = make([]string, 0, len(disps))
		for _, d := range disps {
			dispatchIDs = append(dispatchIDs, d.ID)
			if sid := strings.TrimSpace(d.SessionID); sid != "" {
				sessSet[sid] = struct{}{}
			}
		}
	}
	sessionIDs = make([]string, 0, len(sessSet))
	for sid := range sessSet {
		sessionIDs = append(sessionIDs, sid)
	}
	return sessionIDs, dispatchIDs, nil
}

func applySwarmScopeMessageFilter(db *gorm.DB, sessionIDs, dispatchIDs []string) *gorm.DB {
	switch {
	case len(sessionIDs) > 0 && len(dispatchIDs) > 0:
		return db.Where("(dispatch_id IN ? OR from_session_id IN ? OR to_session_id IN ?)", dispatchIDs, sessionIDs, sessionIDs)
	case len(dispatchIDs) > 0:
		return db.Where("dispatch_id IN ?", dispatchIDs)
	default:
		return db.Where("(from_session_id IN ? OR to_session_id IN ?)", sessionIDs, sessionIDs)
	}
}

func mergeBodyPayload(raw json.RawMessage, textKey, textVal string, requireNonEmpty bool) (json.RawMessage, error) {
	norm, err := ports.NormalizeJSONObject(raw, false)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(norm, &fields); err != nil {
		return nil, errno.ValidationError.WithMessage("payload must be a JSON object.")
	}
	if strings.TrimSpace(textVal) != "" {
		tb, err := ports.MarshalJSONNoEscape(textVal)
		if err != nil {
			return nil, err
		}
		fields[textKey] = json.RawMessage(tb)
	}
	if requireNonEmpty && len(fields) == 0 {
		return nil, errno.ValidationError.WithMessage("Provide non-empty 'body' or 'payload'.")
	}
	encoded, err := ports.MarshalJSONNoEscape(fields)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(encoded), nil
}
