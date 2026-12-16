package orchestrate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// Inbox returns unconsumed messages addressed to the caller's session or Bot,
// optionally marking them consumed atomically.
func (s *MailboxService) Inbox(ctx context.Context, in MailInboxInput) ([]BotMessageView, error) {
	effSwarm, err := s.resolveInboxSwarm(ctx, in.SessionID, in.SwarmID)
	if err != nil {
		return nil, err
	}
	statusStrs := inboxStatusStrings(in.Statuses)
	limit := clampLimit(in.Limit, 50, 200)

	db := s.db.ReaderDB.WithContext(ctx).Model(&model.BotMessage{}).
		Where("status IN ?", statusStrs).
		Where("(to_session_id = ? OR (to_session_id IS NULL AND to_bot_id = ?))", in.SessionID, in.BotID)
	if effSwarm != "" {
		db = db.Where("swarm_id = ?", effSwarm)
	}
	var rows []*model.BotMessage
	if err := db.Order("created_at ASC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	if in.MarkConsumed && len(rows) > 0 {
		if err := s.consumeAndPublishInbox(ctx, rows); err != nil {
			return nil, err
		}
	}
	views := make([]BotMessageView, len(rows))
	for i, r := range rows {
		views[i] = rowToBotMessageView(r, s.redactor)
	}
	return views, nil
}

// ListMessages returns an offset-paginated, redacted list of messages in a
// Swarm for GET /v1/swarms/:swarm_id/messages.
func (s *MailboxService) ListMessages(ctx context.Context, in ListSwarmMessagesInput) (*SwarmMessageListResponse, error) {
	swarmID := strings.TrimSpace(in.SwarmID)
	if swarmID == "" {
		return nil, errno.InvalidRequest.WithMessage("swarm_id must not be empty.")
	}
	offset, err := parseOffsetCursor(in.Cursor)
	if err != nil {
		return nil, err
	}
	limit := clampLimit(in.Limit, 50, 200)

	q := s.db.ReaderQuery.BotMessage.WithContext(ctx).
		Where(s.db.ReaderQuery.BotMessage.SwarmID.Eq(swarmID))
	if in.ThreadID != nil && strings.TrimSpace(*in.ThreadID) != "" {
		q = q.Where(s.db.ReaderQuery.BotMessage.ThreadID.Eq(strings.TrimSpace(*in.ThreadID)))
	}
	if in.Kind != nil && *in.Kind != "" {
		if !isValidBotMessageKind(*in.Kind) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid message kind %q.", *in.Kind))
		}
		q = q.Where(s.db.ReaderQuery.BotMessage.Kind.Eq(string(*in.Kind)))
	}
	if in.Status != nil && *in.Status != "" {
		if !isValidBotMessageStatus(*in.Status) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid message status %q.", *in.Status))
		}
		q = q.Where(s.db.ReaderQuery.BotMessage.Status.Eq(string(*in.Status)))
	}
	rows, err := q.Order(
		s.db.ReaderQuery.BotMessage.CreatedAt.Desc(),
		s.db.ReaderQuery.BotMessage.ID.Desc(),
	).Offset(offset).Limit(limit + 1).Find()
	if err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	views := make([]BotMessageView, len(rows))
	for i, r := range rows {
		views[i] = rowToBotMessageView(r, s.redactor)
	}
	var nextCursor *string
	if hasMore {
		nc := strconv.Itoa(offset + limit)
		nextCursor = &nc
	}
	return &SwarmMessageListResponse{
		Items:      views,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

func (s *MailboxService) resolveInboxSwarm(ctx context.Context, sessionID string, requested *string) (string, error) {
	boundSwarm, err := FindSwarmIDForSession(ctx, s.db, sessionID)
	if err != nil {
		return "", err
	}
	if requested == nil || strings.TrimSpace(*requested) == "" {
		return boundSwarm, nil
	}
	reqSwarm := strings.TrimSpace(*requested)
	if boundSwarm != "" && boundSwarm != reqSwarm {
		return "", errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Session %q belongs to swarm %q, cannot read inbox for %q.", sessionID, boundSwarm, reqSwarm),
		)
	}
	return reqSwarm, nil
}

func inboxStatusStrings(statuses []BotMessageStatus) []string {
	if len(statuses) == 0 {
		return []string{string(BotMessageStatusPending), string(BotMessageStatusDelivered)}
	}
	out := make([]string, len(statuses))
	for i, st := range statuses {
		out[i] = string(st)
	}
	return out
}

func (s *MailboxService) consumeAndPublishInbox(ctx context.Context, rows []*model.BotMessage) error {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	consumed, err := s.markMessagesConsumed(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[string]*model.BotMessage, len(consumed))
	for _, cr := range consumed {
		byID[cr.ID] = cr
		publishBotMessageEvent(s.events, s.redactor, cr, false)
	}
	for i, r := range rows {
		if updated, ok := byID[r.ID]; ok {
			rows[i] = updated
		}
	}
	return nil
}
