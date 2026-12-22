package session

import (
	"context"

	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
)

// PromoteQueueItemResponse embeds QueueItemResponse for 100% wire backward
// compatibility while surfacing honest live-steer and interrupt-dispatch
// outcome fields for POST /v1/sessions/:sid/queue/:qid/promote.
type PromoteQueueItemResponse struct {
	scheduler.QueueItemResponse
	PromoteOutcome       scheduler.PromoteOutcome `json:"promote_outcome,omitempty"`
	LiveSteerSupported   *bool                    `json:"live_steer_supported,omitempty"`
	ActiveRunInterrupted bool                     `json:"active_run_interrupted,omitempty"`
}

// PromoteQueueItemWithOptions promotes a queued item to the front of the queue
// with optional active-run interruption (`interrupt=true`), returning honest
// outcome metadata (`live_steered`, `promoted_to_front`,
// `interrupted_and_dispatched`, or `dispatched_immediately`).
func (s *Service) PromoteQueueItemWithOptions(
	ctx context.Context,
	sessionID, queueItemID string,
	opts scheduler.PromoteQueueOptions,
) (*PromoteQueueItemResponse, error) {
	res, err := s.scheduler.PromoteQueueItemWithOptions(ctx, sessionID, queueItemID, opts)
	if err != nil {
		return nil, err
	}
	return &PromoteQueueItemResponse{
		QueueItemResponse:    scheduler.FormatQueueItemResponse(res.Item),
		PromoteOutcome:       res.Outcome,
		LiveSteerSupported:   res.LiveSteerSupported,
		ActiveRunInterrupted: res.ActiveRunInterrupted,
	}, nil
}
