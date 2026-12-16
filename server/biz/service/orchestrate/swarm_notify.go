package orchestrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func (s *SwarmService) dispatchToScheduler(
	ctx context.Context,
	task *model.SwarmTask,
	dispatch *model.SwarmDispatch,
	dispatchRun bool,
	msgID string,
) (*string, *string, *model.SwarmDispatch) {
	if !dispatchRun || s.scheduler == nil {
		d := "skipped"
		return nil, &d, dispatch
	}
	text := fmt.Sprintf(
		"[swarm:task] task_id=%s dispatch_id=%s attempt=%d swarm_id=%s\nTitle: %s\nSpec: %s",
		task.ID, dispatch.ID, dispatch.Attempt, task.SwarmID, task.Title, task.SpecJSON,
	)
	sub, err := s.scheduler.SubmitMessage(ctx, RunSubmissionRequest{
		SessionID:    dispatch.SessionID,
		InputID:      "sdsp:" + dispatch.ID,
		Text:         text,
		SourceKind:   "swarm",
		TriggerKind:  "delegation",
		DeliveryMode: "auto",
		SwarmID:      &task.SwarmID,
		DispatchID:   &dispatch.ID,
		Traceparent:  dispatch.Traceparent,
		Tracestate:   dispatch.Tracestate,
	})
	if err != nil {
		if errors.Is(err, errno.ServerDraining) {
			d := "deferred_draining"
			return nil, &d, dispatch
		}
		d := "failed"
		return nil, &d, dispatch
	}
	if sub.Disposition == "started" && sub.RunID != nil && *sub.RunID != "" {
		_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, uErr := tx.SwarmDispatch.WithContext(ctx).
				Where(tx.SwarmDispatch.ID.Eq(dispatch.ID)).
				UpdateSimple(tx.SwarmDispatch.RunID.Value(*sub.RunID))
			return nil, uErr
		})
		dispatch.RunID = sub.RunID
	}
	if sub.RunID != nil && msgID != "" {
		now := s.db.NowISO()
		_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			_, uErr := tx.BotMessage.WithContext(ctx).
				Where(tx.BotMessage.ID.Eq(msgID), tx.BotMessage.Status.Eq(string(BotMessageStatusPending))).
				UpdateSimple(
					tx.BotMessage.Status.Value(string(BotMessageStatusDelivered)),
					tx.BotMessage.DeliveredAt.Value(now),
				)
			return nil, uErr
		})
	}
	disp := sub.Disposition
	return sub.RunID, &disp, dispatch
}

func (s *SwarmService) notifyCoordinatorSettled(
	ctx context.Context,
	task *model.SwarmTask,
	dispatchID, workerSID, workerBotID string,
	status SwarmTaskStatus,
	resultJSON *string,
) error {
	if task.CoordinatorSessionID == "" || task.CoordinatorSessionID == workerSID {
		return nil
	}
	coordSess, err := s.db.ReaderQuery.Session.WithContext(ctx).
		Where(s.db.ReaderQuery.Session.ID.Eq(task.CoordinatorSessionID)).
		First()
	if err != nil || coordSess.ArchivedAt != nil {
		return nil
	}
	coordBotID := coordSess.BotID
	if task.OriginBotID != nil && *task.OriginBotID != "" {
		coordBotID = *task.OriginBotID
	}
	summary := fmt.Sprintf("Swarm task %q (task_id=%s, dispatch_id=%s) settled with status=%s.", task.Title, task.ID, dispatchID, status)
	resRaw := json.RawMessage("{}")
	if resultJSON != nil && json.Valid([]byte(*resultJSON)) {
		resRaw = json.RawMessage(*resultJSON)
	}
	payloadBytes, err := marshalJSONNoEscape(struct {
		TaskID     string          `json:"task_id"`
		DispatchID string          `json:"dispatch_id"`
		Title      string          `json:"title"`
		Status     string          `json:"status"`
		Result     json.RawMessage `json:"result"`
		Body       string          `json:"body"`
	}{
		TaskID:     task.ID,
		DispatchID: dispatchID,
		Title:      task.Title,
		Status:     string(status),
		Result:     resRaw,
		Body:       summary,
	})
	if err != nil {
		return err
	}
	msgID, err := constants.NewPrefixedID(constants.PrefixBotMessage)
	if err != nil {
		return err
	}
	now := s.db.NowISO()
	msgRow := &model.BotMessage{
		ID:            msgID,
		SwarmID:       task.SwarmID,
		FromSessionID: &workerSID,
		FromBotID:     workerBotID,
		ToSessionID:   &task.CoordinatorSessionID,
		ToBotID:       coordBotID,
		Kind:          string(BotMessageKindReply),
		PayloadJSON:   string(payloadBytes),
		Status:        string(BotMessageStatusPending),
		DispatchID:    &dispatchID,
		AwaitsAnswer:  0,
		CreatedAt:     now,
	}
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := tx.BotMessage.WithContext(ctx).Create(msgRow); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot_message",
			Action:   dal.ChangeActionCreated,
			EntityID: msgID,
			Scope:    map[string]string{"swarm_id": task.SwarmID, "bot_id": coordBotID, "session_id": task.CoordinatorSessionID},
			Patch:    botMessageOutboxPatch{Kind: string(BotMessageKindReply), Status: string(BotMessageStatusPending)},
		}}, nil
	}); err != nil {
		return err
	}
	publishBotMessageEvent(s.events, s.redactor, msgRow, true)
	return nil
}
