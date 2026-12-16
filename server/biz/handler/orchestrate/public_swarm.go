package orchestrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/LunaY77/ello/server/biz/pack"
	svc "github.com/LunaY77/ello/server/biz/service/orchestrate"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// ListSwarmTasks handles GET /v1/swarms/:swarm_id/tasks.
func (h *Handler) ListSwarmTasks(ctx context.Context, c *app.RequestContext) {
	if h.swarm == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Swarm service is not configured."))
		return
	}
	var req ListSwarmTasksRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var statusPtr *svc.SwarmTaskStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := svc.SwarmTaskStatus(strings.TrimSpace(*req.Status))
		if !isValidPublicSwarmTaskStatus(st) {
			pack.Error(c, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid swarm task status %q.", *req.Status)))
			return
		}
		statusPtr = &st
	}
	resp, err := h.swarm.ListTasks(ctx, svc.ListSwarmTasksInput{
		SwarmID: req.SwarmID,
		Status:  statusPtr,
		Cursor:  req.Cursor,
		Limit:   limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// ListSwarmMessages handles GET /v1/swarms/:swarm_id/messages.
func (h *Handler) ListSwarmMessages(ctx context.Context, c *app.RequestContext) {
	if h.mailbox == nil {
		pack.Error(c, errno.ServiceUnavailable.WithMessage("Mailbox service is not configured."))
		return
	}
	var req ListSwarmMessagesRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	limit, err := validatePageLimit(req.Limit, 50, 200)
	if err != nil {
		pack.Error(c, err)
		return
	}
	var kindPtr *svc.BotMessageKind
	if req.Kind != nil && strings.TrimSpace(*req.Kind) != "" {
		k := svc.BotMessageKind(strings.TrimSpace(*req.Kind))
		kindPtr = &k
	}
	var statusPtr *svc.BotMessageStatus
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := svc.BotMessageStatus(strings.TrimSpace(*req.Status))
		statusPtr = &st
	}
	resp, err := h.mailbox.ListMessages(ctx, svc.ListSwarmMessagesInput{
		SwarmID:  req.SwarmID,
		ThreadID: req.ThreadID,
		Kind:     kindPtr,
		Status:   statusPtr,
		Cursor:   req.Cursor,
		Limit:    limit,
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func validatePageLimit(raw *int, defaultVal, maxVal int) (int, error) {
	if raw == nil {
		return defaultVal, nil
	}
	if *raw < 1 || *raw > maxVal {
		return 0, errno.ValidationError.WithMessage(fmt.Sprintf("limit must be between 1 and %d.", maxVal))
	}
	return *raw, nil
}

func isValidPublicSwarmTaskStatus(st svc.SwarmTaskStatus) bool {
	switch st {
	case svc.SwarmTaskPending, svc.SwarmTaskReady, svc.SwarmTaskRunning,
		svc.SwarmTaskAwaitingVerification, svc.SwarmTaskBlocked,
		svc.SwarmTaskCompleted, svc.SwarmTaskFailed, svc.SwarmTaskCancelled:
		return true
	default:
		return false
	}
}
